package connector

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// answering is a server that gives each request the next status, the last one again and
// again. Zero hangs up instead of answering. asked counts the requests.
func answering(t *testing.T, statuses ...int) (url string, asked *atomic.Int32) {
	t.Helper()
	asked = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(asked.Add(1)) - 1
		status := statuses[min(n, len(statuses)-1)]
		if status == 0 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, asked
}

// tryRunner sends to test servers and does not wait.
func tryRunner() *Runner {
	return &Runner{Client: ClientOptions{
		AllowPlainHTTP: true,
		Sleep:          func(context.Context, time.Duration) error { return nil },
	}}
}

// asks is a source that asks for n pages, and ends at the first that fails.
func asks(url string, n int) func(context.Context, Input) (*Output, error) {
	return func(ctx context.Context, in Input) (*Output, error) {
		for range n {
			_, err := in.Client.Do(ctx, func() (*Request, error) { return &Request{URL: url, Template: "/x", API: "x"}, nil })
			if err != nil {
				return nil, err
			}
		}
		return &Output{Read: n}, nil
	}
}

func TestTry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []int
		pages    int
		asked    int32
		code     string // "" is a credential that works
	}{
		{"a short list", []int{200}, 2, 2, ""},
		{"a long list is cut and is no failure", []int{200}, 50, TryRequests, ""},
		{"refused", []int{401}, 50, 1, CodeCredentialRefused},
		{"refused after the first answer", []int{200, 401}, 50, 2, CodeCredentialRefused},
		{"not allowed", []int{403}, 50, 1, CodeMissingPermission},
		{"busy each time", []int{429}, 50, MaxRetries + 1, CodeRateLimited},
		{"busy, then an answer", []int{429, 200}, 50, TryRequests, ""},
		{"broken each time", []int{503}, 50, MaxRetries + 1, CodeProviderError},
		{"no answer", []int{0}, 50, 1, CodeUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, asked := answering(t, tc.statuses...)
			err := tryRunner().Try(context.Background(), jobOf("acme", asks(url, tc.pages)))
			if got := codeOf(err); got != tc.code || (err != nil) != (tc.code != "") {
				t.Errorf("err = %v, want code %q", err, tc.code)
			}
			if asked.Load() != tc.asked {
				t.Errorf("asked %d times, want %d", asked.Load(), tc.asked)
			}
		})
	}
}

func codeOf(err error) string {
	var p *Problem
	if errors.As(err, &p) {
		return p.Code
	}
	return ""
}

// A service that takes the login and then says nothing is not one that works.
func TestTry_SilentAfterTheLogin(t *testing.T) {
	login, _ := answering(t, 200)
	data, _ := answering(t, 0)
	err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
		if _, err := asks(login, 1)(ctx, in); err != nil {
			return nil, err
		}
		return asks(data, 1)(ctx, in)
	}))
	if codeOf(err) != CodeUnreachable {
		t.Errorf("err = %v, want %s", err, CodeUnreachable)
	}
}

// A token says that the service knows the login, and not that the login may read. So a
// trial goes on to what the pass reads, however many requests the token took.
func TestTry_GoesPastTheToken(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{200, ""}, {403, CodeMissingPermission}, {503, CodeProviderError}, {429, CodeRateLimited},
	} {
		login, _ := answering(t, 200)
		data, asked := answering(t, tc.status)
		err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
			for range TryRequests + 1 {
				if _, err := in.Client.Do(ctx, func() (*Request, error) {
					return &Request{Method: http.MethodPost, URL: login, Template: "/token", API: "x", SignIn: true}, nil
				}); err != nil {
					return nil, err
				}
			}
			// A source that notes what it may not read, and goes on.
			for err := error(nil); !errors.Is(err, ErrBudgetSpent); {
				_, err = asks(data, 1)(ctx, in)
			}
			return nil, ErrBudgetSpent
		}))
		if codeOf(err) != tc.code || (err != nil) != (tc.code != "") || asked.Load() != TryRequests {
			t.Errorf("%d: err = %v after %d requests, want code %q", tc.status, err, asked.Load(), tc.code)
		}
	}
}

// A source that reads several things notes each one that failed. The pass then says only
// that nothing could be read, and the trial says why.
func TestTry_EveryReadFailed(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		says   string
	}{
		{429, CodeRateLimited, "the provider asked to slow down (429)"},
		{404, CodeProviderError, "the provider refused a request (404)"},
		{302, CodeProviderError, "the provider answered with a redirect, which is not followed"},
		{200, CodeProviderError, "nothing could be read"}, // such as a page in place of data
	} {
		url, _ := answering(t, tc.status)
		err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
			out := &Output{}
			for _, what := range []string{"apps", "users"} {
				_, _ = asks(url, 1)(ctx, in)
				out.AddGap(what, CodePartial)
			}
			return out, nil
		}))
		if codeOf(err) != tc.code || err == nil || err.Error() != tc.says {
			t.Errorf("%d: err = %v, want %s: %s", tc.status, err, tc.code, tc.says)
		}
	}

	// Where even the sign-in failed, its answer is what there is to tell.
	url, _ := answering(t, 407)
	err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
		_, _ = in.Client.Do(ctx, func() (*Request, error) {
			return &Request{Method: http.MethodPost, URL: url, Template: "/token", API: "x", SignIn: true}, nil
		})
		out := &Output{}
		out.AddGap("apps", CodePartial)
		return out, nil
	}))
	if want := "the provider refused a request (407)"; err == nil || err.Error() != want {
		t.Errorf("the sign-in failed: err = %v, want %s", err, want)
	}
}

// One server that refuses, such as a region that a company keeps closed, does not speak
// for the others. A long list is still cut.
func TestTry_SeveralServers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []int // the answer of each server
		asked    int32
		code     string
	}{
		{"the last one answers", []int{403, 403, 200}, 3 * TryRequests, ""},
		{"all refuse", []int{403, 403, 403}, 3 * TryRequests, CodeMissingPermission},
		{"a long list", []int{403, 403, 403, 403, 403, 200}, MaxServers * TryRequests, CodeMissingPermission},
	} {
		var asked []*atomic.Int32
		var urls []string
		for _, status := range tc.statuses {
			url, n := answering(t, status)
			urls, asked = append(urls, url), append(asked, n)
		}
		err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
			out := &Output{}
			for _, url := range urls {
				for range TryRequests + 1 {
					if _, err := asks(url, 1)(ctx, in); err != nil {
						out.AddGap("regions", ProblemOf(err).Code)
					} else {
						out.Read++
					}
				}
			}
			return out, nil
		}))
		sum := int32(0)
		for _, n := range asked {
			sum += n.Load()
		}
		if codeOf(err) != tc.code || (err != nil) != (tc.code != "") || sum != tc.asked {
			t.Errorf("%s: err = %v after %d requests, want code %q after %d", tc.name, err, sum, tc.code, tc.asked)
		}
	}
}

// A source that may not read one thing goes on, and names it when the trial ends it. That is
// no failure when it could read another.
func TestTry_OneThingRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		rest int // the answer to all but the first thing
		code string
	}{
		{"the rest is read", 200, ""},
		{"the rest is refused too", 404, CodeMissingPermission},
	} {
		first, _ := answering(t, 403)
		rest, _ := answering(t, tc.rest)
		err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
			_, refused := asks(first, 1)(ctx, in)
			for range TryRequests + 1 {
				_, _ = asks(rest, 1)(ctx, in)
			}
			return nil, refused
		}))
		if codeOf(err) != tc.code || (err != nil) != (tc.code != "") {
			t.Errorf("%s: err = %v, want code %q", tc.name, err, tc.code)
		}
	}
}

// A source that says itself what to do, such as about a file it may not open, is heard.
func TestTry_TheSourceSaysWhy(t *testing.T) {
	err := tryRunner().Try(context.Background(), jobOf("acme", func(context.Context, Input) (*Output, error) {
		out := &Output{Notes: []string{"a.json: could not be opened.", "b.md: is no file of traces."}}
		out.AddGap("files", CodeMissingPermission)
		return out, nil
	}))
	if codeOf(err) != CodeMissingPermission || err.Error() != "a.json: could not be opened. b.md: is no file of traces." {
		t.Errorf("err = %v", err)
	}
}

// A source that counts a refusal as an answer, as one does that looks for a page on a list
// of hosts, works.
func TestTry_TheSourceReadSomething(t *testing.T) {
	url, _ := answering(t, 404)
	err := tryRunner().Try(context.Background(), jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
		_, _ = asks(url, 1)(ctx, in)
		for range TryRequests {
			_, _ = asks(url, 1)(ctx, in)
		}
		return &Output{Read: 1}, nil
	}))
	if err != nil {
		t.Errorf("err = %v", err)
	}
}

// A trial reads only what its own job names, keeps nothing, and clears the credential.
func TestTry_KeepsToTheJob(t *testing.T) {
	r := tryRunner()
	r.Hosts, r.Repos = []string{"found.corp.test"}, []string{"github.com/acme/bot"}
	var hosts, reposSeen []string
	job := jobOf("acme", func(_ context.Context, in Input) (*Output, error) {
		hosts, reposSeen = in.Run.HostsSeen(), in.Run.ReposWithAgents()
		return &Output{Read: 1}, nil
	}, needs(NeedHosts, NeedRepos), func(i *Info) {
		i.Spec = Spec{Credentials: []CredentialForm{{Name: "token", Fields: []Field{{Name: "token", Required: true}}}}}
	})
	job.Credential = map[string]string{"token": planted()}
	if err := r.Try(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 0 || len(reposSeen) != 0 {
		t.Errorf("the trial was given the hosts %v and the repos %v of the run", hosts, reposSeen)
	}
	if job.Credential["token"] != "" {
		t.Error("the credential is still in the job")
	}
	if len(r.Hosts) != 1 || len(r.Repos) != 1 || r.Client.MaxRequests != 0 {
		t.Error("the trial changed the runner")
	}
}

type trierFake struct{ syncFake }

func (trierFake) Try(context.Context, Input) (*Output, error) { return &Output{Read: 1}, nil }

// A source with a trial of its own is tried with that, and never synced.
func TestTry_AsksTheSourceThatHasATrialOfItsOwn(t *testing.T) {
	synced := false
	job := Job{Connector: trierFake{syncFake{info: infoOf("acme"), sync: func(context.Context, Input) (*Output, error) {
		synced = true
		return nil, errors.New("synced")
	}}}}
	if err := tryRunner().Try(context.Background(), job); err != nil || synced {
		t.Errorf("err = %v, synced = %v", err, synced)
	}
}

func TestTry_OtherEnds(t *testing.T) {
	r := tryRunner()
	// Settings that a run would refuse before it asks anybody.
	bad := jobOf("acme", nil, settingsSpec)
	bad.Settings = map[string]string{"nobody": "knows"}
	if err := r.Try(context.Background(), bad); codeOf(err) != CodeNotConnected {
		t.Errorf("bad settings: %v", err)
	}
	// A source that panics.
	if err := r.Try(context.Background(), jobOf("acme", func(context.Context, Input) (*Output, error) { panic("x") })); codeOf(err) != CodeProviderError {
		t.Errorf("a panic: %v", err)
	}
	// Records that read in full with a gap still show that the credential works.
	partial := jobOf("acme", func(context.Context, Input) (*Output, error) {
		return &Output{Read: 1, Gaps: []Gap{{Name: "x-not-read", Reason: CodeMissingPermission}}}, nil
	})
	if err := r.Try(context.Background(), partial); err != nil {
		t.Errorf("a gap beside records: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Try(ctx, jobOf("acme", nil)); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped trial: %v", err)
	}
}

func TestClient_MaxRequests(t *testing.T) {
	url, asked := answering(t, 200)
	for _, tc := range []struct {
		name string
		o    ClientOptions
		want int32
	}{
		{"below the budget", ClientOptions{MaxRequests: 2, Budgets: []Budget{{API: "x", Requests: 5}}}, 2},
		{"above the budget", ClientOptions{MaxRequests: 9, Budgets: []Budget{{API: "x", Requests: 3}}}, 3},
		{"an API with no budget", ClientOptions{MaxRequests: 4}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked.Store(0)
			c := plainClient(tc.o)
			var err error
			for range 12 {
				_, err = c.Do(context.Background(), func() (*Request, error) { return &Request{URL: url, Template: "/x", API: "x"}, nil })
			}
			if !errors.Is(err, ErrBudgetSpent) || asked.Load() != tc.want {
				t.Errorf("sent %d, want %d (last: %v)", asked.Load(), tc.want, err)
			}
		})
	}
}

// What a trial says is shown to people, so it holds no address and no credential.
func TestTry_SaysNoSecret(t *testing.T) {
	url, _ := answering(t, 0)
	err := tryRunner().Try(context.Background(), jobOf("acme", asks(url+"/"+planted(), 5)))
	if err == nil || strings.Contains(err.Error(), planted()) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("err = %v", err)
	}
}
