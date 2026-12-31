package repos

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func sesHeaders(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

func TestPacer(t *testing.T) {
	now := time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)
	reset := strconv.FormatInt(now.Add(30*time.Minute).Unix(), 10)
	past := strconv.FormatInt(now.Add(-time.Minute).Unix(), 10)
	tests := []struct {
		name  string
		h     http.Header
		known bool
		want  time.Duration
	}{
		{"github", sesHeaders("X-RateLimit-Remaining", "10", "X-RateLimit-Reset", reset), true, 30*time.Minute + time.Second},
		{"gitlab", sesHeaders("RateLimit-Remaining", "10", "RateLimit-Reset", reset), true, 30*time.Minute + time.Second},
		{"plenty left", sesHeaders("X-RateLimit-Remaining", "26", "X-RateLimit-Reset", reset), true, 0},
		{"reserve edge", sesHeaders("X-RateLimit-Remaining", "25", "X-RateLimit-Reset", reset), true, 30*time.Minute + time.Second},
		{"reset passed", sesHeaders("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", past), true, 0},
		{"no headers", http.Header{}, false, 0},
		{"junk", sesHeaders("X-RateLimit-Remaining", "x", "X-RateLimit-Reset", "y"), false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var p pacer
			p.observe(tc.h)
			if p.known != tc.known {
				t.Fatalf("known = %v, want %v", p.known, tc.known)
			}
			if got := p.wait(now); got != tc.want {
				t.Fatalf("wait = %v, want %v", got, tc.want)
			}
		})
	}
}

func sesStart() time.Time { return time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC) }

func sesGet(s *session) func() (*connector.Request, error) {
	return func() (*connector.Request, error) {
		return &connector.Request{URL: "https://api.corp.test/x", Template: "/x"}, nil
	}
}

func TestSession_WaitsForReset(t *testing.T) {
	clock := newFakeClock(sesStart())
	var calls atomic.Int32
	reset := strconv.FormatInt(clock.Now().Add(20*time.Minute).Unix(), 10)
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", reset)
		}
		w.Write([]byte(`{}`))
	}))
	in := passInput(t, nil, nil, nil, client)
	s := newSession(in, "corp", clock.Now, clock.Sleep)
	ctx := context.Background()
	if _, err := s.do(ctx, sesGet(s)); err != nil {
		t.Fatal(err)
	}
	before := clock.Now()
	if _, err := s.do(ctx, sesGet(s)); err != nil {
		t.Fatal(err)
	}
	if got := clock.Now().Sub(before); got != 20*time.Minute+time.Second {
		t.Fatalf("slept %v, want 20m1s", got)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestSession_WaitsAfterRefusal(t *testing.T) {
	t.Run("403 with remaining 0", func(t *testing.T) {
		clock := newFakeClock(sesStart())
		var calls atomic.Int32
		reset := strconv.FormatInt(clock.Now().Add(10*time.Minute).Unix(), 10)
		client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", reset)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Write([]byte(`{}`))
		}))
		s := newSession(passInput(t, nil, nil, nil, client), "corp", clock.Now, clock.Sleep)
		if _, err := s.do(context.Background(), sesGet(s)); err != nil {
			t.Fatal(err)
		}
		if got := clock.Now().Sub(sesStart()); got != 10*time.Minute+time.Second {
			t.Fatalf("slept %v", got)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls = %d", calls.Load())
		}
	})
	t.Run("429 with retry-after", func(t *testing.T) {
		clock := newFakeClock(sesStart())
		var calls atomic.Int32
		client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) <= 4 {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Write([]byte(`{}`))
		}))
		s := newSession(passInput(t, nil, nil, nil, client), "corp", clock.Now, clock.Sleep)
		if _, err := s.do(context.Background(), sesGet(s)); err != nil {
			t.Fatal(err)
		}
		if got := clock.Now().Sub(sesStart()); got != 2*time.Minute {
			t.Fatalf("slept %v", got)
		}
	})
	t.Run("plain 403 returns at once", func(t *testing.T) {
		clock := newFakeClock(sesStart())
		var calls atomic.Int32
		client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusForbidden)
		}))
		s := newSession(passInput(t, nil, nil, nil, client), "corp", clock.Now, clock.Sleep)
		_, err := s.do(context.Background(), sesGet(s))
		if !connector.IsStatus(err, 403) {
			t.Fatalf("err = %v", err)
		}
		if calls.Load() != 1 || !clock.Now().Equal(sesStart()) {
			t.Fatalf("calls %d, clock moved %v", calls.Load(), clock.Now().Sub(sesStart()))
		}
	})
	t.Run("gives up after three waits", func(t *testing.T) {
		clock := newFakeClock(sesStart())
		var calls atomic.Int32
		client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusForbidden)
		}))
		s := newSession(passInput(t, nil, nil, nil, client), "corp", clock.Now, clock.Sleep)
		_, err := s.do(context.Background(), sesGet(s))
		if !connector.IsStatus(err, 403) {
			t.Fatalf("err = %v", err)
		}
		if calls.Load() != maxLongWaits+1 {
			t.Fatalf("calls = %d", calls.Load())
		}
	})
}

func TestSession_NeverWaitsPastDeadline(t *testing.T) {
	clock := newFakeClock(sesStart())
	reset := strconv.FormatInt(clock.Now().Add(30*time.Minute).Unix(), 10)
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", reset)
		w.Write([]byte(`{}`))
	}))
	s := newSession(passInput(t, nil, nil, nil, client), "corp", clock.Now, clock.Sleep)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := s.do(ctx, sesGet(s)); err != nil {
		t.Fatal(err)
	}
	_, err := s.do(ctx, sesGet(s))
	var p *connector.Problem
	if !errors.As(err, &p) || p.Code != connector.CodeRateLimited {
		t.Fatalf("err = %v", err)
	}
	if !clock.Now().Equal(sesStart()) {
		t.Fatal("the clock moved")
	}
}

func TestSession_SetsAPIAndJSON(t *testing.T) {
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id": 7}`))
	}))
	in := passInput(t, nil, nil, nil, client)
	s := newSession(in, "corp", nil, nil)
	var out struct{ ID int }
	if _, err := s.getJSON(context.Background(), connector.Request{URL: "https://api.corp.test/x", Template: "/x"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.ID != 7 {
		t.Fatalf("out = %+v", out)
	}
	if s.now == nil || s.sleep == nil || s.log == nil {
		t.Fatal("defaults were not set")
	}
	if err := s.sleep(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.sleep(ctx, time.Hour); err == nil {
		t.Fatal("sleep ignored a cancelled context")
	}
}

func TestPassInputAndFakeRepo(t *testing.T) {
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": "x"}, nil, nil)
	if in.Now != connectortest.Now || in.Signatures == nil || in.Client == nil || in.Log == nil {
		t.Fatal("passInput left a field unset")
	}
	r := fakeRepo{Name: "tools", Files: map[string]string{"a.py": "x"}}
	if r.Branch != "" || r.Size != 0 {
		t.Fatal("zero values changed")
	}
}

func TestHelpers(t *testing.T) {
	if got := escapePath("a b/c%d"); got != "a%20b/c%25d" {
		t.Errorf("escapePath = %q", got)
	}
	if got := hostOf("https://GHE.corp.test:8443"); got != "ghe.corp.test" {
		t.Errorf("hostOf = %q", got)
	}
	for _, v := range []string{"https://ghe.corp.test", "https://ghe.corp.test/"} {
		if m := checkBaseURL(v); m != "" {
			t.Errorf("checkBaseURL(%q) = %q", v, m)
		}
	}
	for _, v := range []string{"http://x.test", "https://x.test/api", "https://u:p@x.test", "ghe.corp.test", "https://x.test?a=1", "https://x.test#f", ""} {
		if m := checkBaseURL(v); m != "must be an https address with no path" {
			t.Errorf("checkBaseURL(%q) = %q", v, m)
		}
	}
	for _, v := range []string{"1", "100000"} {
		if m := checkMaxRepos(v); m != "" {
			t.Errorf("checkMaxRepos(%q) = %q", v, m)
		}
	}
	for _, v := range []string{"0", "100001", "1.5", "x", "", "+5", "-1"} {
		if m := checkMaxRepos(v); m != "must be a whole number from 1 to 100000" {
			t.Errorf("checkMaxRepos(%q) = %q", v, m)
		}
	}
	if f := orgsField(nil); f.Name != "orgs" || !f.Required || !f.List {
		t.Errorf("orgsField = %+v", f)
	}
	if f := maxReposField(); f.Name != "max_repos" || f.Required || f.Check == nil {
		t.Errorf("maxReposField = %+v", f)
	}
	if f := urlField(githubDefaultGit, nil); f.Name != "url" || f.Check == nil || f.Default != githubDefaultGit {
		t.Errorf("urlField = %+v", f)
	}
	if got := bearer("abc"); got != "Bearer abc" {
		t.Errorf("bearer = %q", got)
	}
	if got := basicAuth("dana", "pw"); got != "Basic ZGFuYTpwdw==" {
		t.Errorf("basicAuth = %q", got)
	}

	env := connectortest.FakeEnv{Vars: map[string]string{"A": "has space", "B": "good-value", "C": "later"}}.Env()
	if v, name := firstVar(env, "MISSING", "A", "B", "C"); v != "good-value" || name != "B" {
		t.Errorf("firstVar = %q, %q", v, name)
	}
	if v, name := firstVar(env, "A"); v != "" || name != "" {
		t.Errorf("firstVar skipped nothing: %q, %q", v, name)
	}

	ran := false
	env = connectortest.FakeEnv{}.Env()
	env.Commands = func(context.Context, string, ...string) ([]byte, error) {
		ran = true
		return []byte("tok\n"), nil
	}
	if _, ok := commandToken(context.Background(), env, "gh", "auth", "token"); ok || ran {
		t.Error("commandToken ran a program that is not on PATH")
	}
	env = connectortest.FakeEnv{
		Path:   map[string]string{"gh": "/bin/gh"},
		Output: map[string][]byte{"gh auth token": []byte("tok123\n")},
	}.Env()
	if v, ok := commandToken(context.Background(), env, "gh", "auth", "token"); !ok || v != "tok123" {
		t.Errorf("commandToken = %q, %v", v, ok)
	}
	env = connectortest.FakeEnv{
		Path:   map[string]string{"gh": "/bin/gh"},
		Output: map[string][]byte{"gh auth token": []byte("two words")},
	}.Env()
	if _, ok := commandToken(context.Background(), env, "gh", "auth", "token"); ok {
		t.Error("commandToken accepted a value with a space")
	}
	if _, ok := commandToken(context.Background(), env, "gh", "other"); ok {
		t.Error("commandToken accepted a failed command")
	}
}

func TestSortRepos(t *testing.T) {
	in := []orgRepo{{Name: "h/b"}, {Name: "h/a"}, {Name: "h/b", Org: "dup"}, {Name: "h/c"}}
	got, dropped := sortRepos(in)
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "h/a,h/b,h/c" || dropped != 1 {
		t.Fatalf("got %v, dropped %d", names, dropped)
	}
	if got, dropped := sortRepos(nil); len(got) != 0 || dropped != 0 {
		t.Fatal("nil input")
	}
}

func TestCheckToken(t *testing.T) {
	const msg = "must be one line with no spaces"
	for _, v := range []string{"abc", "gh" + "p_" + strings.Repeat("A1b2", 9), strings.Repeat("a", 4096)} {
		if m := checkToken(v); m != "" {
			t.Errorf("checkToken(%.10q) = %q", v, m)
		}
	}
	for _, v := range []string{"a b", "a\nb", "a\tb", "", strings.Repeat("a", 4097), "a\x00b"} {
		m := checkToken(v)
		if m != msg {
			t.Errorf("checkToken(%.10q) = %q", v, m)
		}
		if v != "" && strings.Contains(m, v) {
			t.Error("the message repeats the value")
		}
	}
}

// sesHost is a host that answers from memory.
type sesHost struct{ found listing }

func (h sesHost) repos(context.Context, string) (listing, error) { return h.found, nil }
func (h sesHost) paths(context.Context, orgRepo) ([]string, bool, error) {
	return nil, true, nil
}
func (h sesHost) file(context.Context, orgRepo, string) ([]byte, error) { return nil, nil }
func (h sesHost) gitAuth(context.Context, orgRepo) (string, error)      { return "", nil }
func (h sesHost) forget()                                               {}

func TestProvider_OpensAHost(t *testing.T) {
	p := provider{
		id: "demo", name: "Demo",
		spec:   connector.Spec{Settings: []connector.Field{orgsField(nil), maxReposField(), urlField("", nil)}},
		probes: []connector.Probe{{Kind: "env", Name: "DEMO_TOKEN"}},
		gaps:   []string{"archived-repos"},
		detect: func(context.Context, connector.Env) (connector.Availability, error) {
			return connector.Availability{}, nil
		},
		open: func(in connector.Input, s *session) (host, error) {
			return sesHost{found: listing{Repos: []orgRepo{{Name: "demo.test/acme/tools", ref: "7"}}, Records: 1}}, nil
		},
	}
	if _, err := p.detect(context.Background(), connector.Env{}); err != nil || len(p.spec.Settings) != 3 || len(p.probes) != 1 || len(p.gaps) != 1 {
		t.Fatal("provider fields were not kept")
	}
	in := passInput(t, nil, nil, nil, nil)
	h, err := p.open(in, newSession(in, "demo", nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 || l.Repos[0].ref != "7" || l.Records != 1 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
}
