package connector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// syncFake is a connector whose Sync is a function.
type syncFake struct {
	info Info
	sync func(ctx context.Context, in Input) (*Output, error)
}

func (f syncFake) Info() Info { return f.info }

func (f syncFake) Detect(context.Context, Env) (Availability, error) { return Availability{}, nil }

func (f syncFake) Sync(ctx context.Context, in Input) (*Output, error) {
	if f.sync == nil {
		return &Output{Read: 1}, nil
	}
	return f.sync(ctx, in)
}

// infoOf is a small valid Info.
func infoOf(id string, mod ...func(*Info)) Info {
	info := Info{
		ID:       id,
		Name:     "Source " + id,
		Roles:    []Role{RoleFound},
		Category: CategoryCode,
		Mode:     ModeSnapshot,
		Tested:   Tested{Date: "2026-12-01", Tenant: TenantDeveloper},
	}
	for _, m := range mod {
		m(&info)
	}
	return info
}

func jobOf(id string, sync func(ctx context.Context, in Input) (*Output, error), mod ...func(*Info)) Job {
	return Job{Connector: syncFake{info: infoOf(id, mod...), sync: sync}}
}

func needs(n ...string) func(*Info) { return func(i *Info) { i.Needs = n } }

func runOne(t *testing.T, r *Runner, jobs ...Job) []Result {
	t.Helper()
	res, err := r.Run(context.Background(), jobs)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res) != len(jobs) {
		t.Fatalf("got %d results for %d jobs", len(res), len(jobs))
	}
	return res
}

func TestRun_PhaseOneInParallelThenPhaseTwo(t *testing.T) {
	var ended atomic.Int32
	wait := func(mine, theirs chan struct{}, host string) func(context.Context, Input) (*Output, error) {
		return func(ctx context.Context, in Input) (*Output, error) {
			if len(in.Run.HostsSeen()) != 0 || in.Run.Synced("one") {
				t.Error("a phase 1 pass saw a run view that was not empty")
			}
			close(mine)
			select {
			case <-theirs:
			case <-time.After(5 * time.Second):
				return nil, errors.New("the other phase 1 pass never started")
			}
			ended.Add(1)
			return &Output{Read: 1, Observations: []schema.Observation{hostObs(host)}}, nil
		}
	}
	a, b := make(chan struct{}), make(chan struct{})
	var phase2Saw []string
	var endedBefore int32
	two := jobOf("two", func(ctx context.Context, in Input) (*Output, error) {
		endedBefore = ended.Load()
		phase2Saw = in.Run.HostsSeen()
		return &Output{Read: 1}, nil
	}, needs(NeedHosts))
	one := jobOf("one", wait(a, b, "agents.corp.test"), func(i *Info) { i.Category = CategoryIdentity })
	uno := jobOf("uno", wait(b, a, "other.corp.test"), func(i *Info) { i.Category = CategoryCloud })

	res := runOne(t, &Runner{Timeout: 10 * time.Second}, two, one, uno)
	if endedBefore != 2 {
		t.Errorf("phase 2 started when %d of 2 phase 1 passes had ended", endedBefore)
	}
	wantStrings(t, phase2Saw, []string{"agents.corp.test", "other.corp.test"})
	for i, want := range []struct {
		id    string
		phase int
	}{{"two", 2}, {"one", 1}, {"uno", 1}} {
		if res[i].ID != want.id || res[i].Phase != want.phase || res[i].Status != StatusUsed {
			t.Errorf("result %d = %s phase %d %s, want %s phase %d used", i, res[i].ID, res[i].Phase, res[i].Status, want.id, want.phase)
		}
	}
}

func TestRun_AFailingConnectorNeverStopsTheOthers(t *testing.T) {
	var logs bytes.Buffer
	secret := "super" + "secret" + "-value"
	res := runOne(t, &Runner{Log: slog.New(slog.NewTextHandler(&logs, nil))},
		jobOf("down", func(context.Context, Input) (*Output, error) {
			return nil, Problemf(CodeUnreachable, "the provider could not be reached")
		}),
		jobOf("boom", func(context.Context, Input) (*Output, error) { panic(errors.New(secret)) }),
		jobOf("blind", func(context.Context, Input) (*Output, error) {
			return &Output{Gaps: []Gap{{Name: "audit-log", Reason: CodeMissingPermission}}}, nil
		}),
		jobOf("fine", nil),
	)
	for i, want := range []struct{ status, code string }{
		{StatusFailed, CodeUnreachable},
		{StatusFailed, CodeProviderError},
		{StatusFailed, CodeMissingPermission},
		{StatusUsed, ""},
	} {
		r := res[i]
		if r.Status != want.status {
			t.Errorf("%s: status %s, want %s", r.ID, r.Status, want.status)
		}
		switch {
		case want.code == "" && r.Problem != nil:
			t.Errorf("%s: unexpected problem %v", r.ID, r.Problem)
		case want.code != "" && (r.Problem == nil || r.Problem.Code != want.code):
			t.Errorf("%s: problem %v, want code %s", r.ID, r.Problem, want.code)
		}
	}
	if strings.Contains(logs.String(), secret) {
		t.Error("the log holds the panic value")
	}
	if !strings.Contains(logs.String(), "*errors.errorString") {
		t.Errorf("the log does not name the panic's type: %s", logs.String())
	}
}

func TestRun_ASyncWithNoCredentialIsNotConnected(t *testing.T) {
	res := runOne(t, &Runner{},
		jobOf("bare", func(context.Context, Input) (*Output, error) {
			return nil, Problemf(CodeNotConnected, "no credential was found")
		}),
		jobOf("wrapped", func(context.Context, Input) (*Output, error) {
			return nil, fmt.Errorf("reading the account: %w", Problemf(CodeNotConnected, "no credential was found"))
		}),
		jobOf("down", func(context.Context, Input) (*Output, error) {
			return nil, Problemf(CodeUnreachable, "the provider could not be reached")
		}),
	)
	for i, want := range []struct{ status, code string }{
		{StatusNotConnected, CodeNotConnected},
		{StatusNotConnected, CodeNotConnected},
		{StatusFailed, CodeUnreachable},
	} {
		r := res[i]
		if r.Status != want.status || r.Problem == nil || r.Problem.Code != want.code {
			t.Errorf("%s: got %s %v, want %s with %s", r.ID, r.Status, r.Problem, want.status, want.code)
		}
	}
}

func TestRun_ATimedOutPassFails(t *testing.T) {
	res := runOne(t, &Runner{Timeout: 50 * time.Millisecond},
		jobOf("slow", func(ctx context.Context, in Input) (*Output, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}))
	if res[0].Status != StatusFailed || res[0].Problem == nil || res[0].Problem.Code != CodeTimeout {
		t.Errorf("got %s %v, want failed with timeout", res[0].Status, res[0].Problem)
	}
}

func TestRun_OutputPastTheDeadlineIsPartial(t *testing.T) {
	res := runOne(t, &Runner{Timeout: 50 * time.Millisecond},
		jobOf("late", func(ctx context.Context, in Input) (*Output, error) {
			time.Sleep(150 * time.Millisecond)
			return &Output{Read: 1}, nil
		}))
	r := res[0]
	if r.Status != StatusPartial {
		t.Fatalf("status %s, want partial", r.Status)
	}
	if len(r.Gaps) != 1 || r.Gaps[0] != (Gap{Name: "pass-timeout", Reason: CodeTimeout}) {
		t.Errorf("gaps %v, want pass-timeout with reason timeout", r.Gaps)
	}
}

func TestRun_NothingReadPastTheDeadlineIsATimeout(t *testing.T) {
	res := runOne(t, &Runner{Timeout: 50 * time.Millisecond},
		jobOf("slow", func(ctx context.Context, in Input) (*Output, error) {
			<-ctx.Done()
			return &Output{}, nil
		}))
	r := res[0]
	if r.Status != StatusFailed || r.Problem == nil || r.Problem.Code != CodeTimeout {
		t.Fatalf("status %s, problem %v, want failed with timeout", r.Status, r.Problem)
	}
}

func TestRun_ConcurrencyIsBounded(t *testing.T) {
	check := func(concurrency, jobs, bound int) {
		var now, most atomic.Int32
		var list []Job
		for i := 0; i < jobs; i++ {
			list = append(list, jobOf("c"+string(rune('a'+i)), func(context.Context, Input) (*Output, error) {
				n := now.Add(1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				now.Add(-1)
				return &Output{Read: 1}, nil
			}))
		}
		runOne(t, &Runner{Concurrency: concurrency}, list...)
		if got := int(most.Load()); got > bound || got < 1 {
			t.Errorf("concurrency %d: %d at once, want 1 to %d", concurrency, got, bound)
		}
	}
	check(2, 6, 2)
	check(0, 8, DefaultConcurrency)
}

func TestRun_StatusFromGaps(t *testing.T) {
	known := func(i *Info) { i.Gaps = []string{"audit-log"} }
	res := runOne(t, &Runner{},
		jobOf("clean", nil, known),
		jobOf("own", func(context.Context, Input) (*Output, error) {
			return &Output{Read: 1, Gaps: []Gap{{Name: "extra", Reason: CodeLimitReached}}}, nil
		}, known),
		jobOf("reason", func(context.Context, Input) (*Output, error) {
			return &Output{Read: 1, Gaps: []Gap{{Name: "audit-log", Reason: CodeBudgetSpent}}}, nil
		}, known),
	)
	want := [][]Gap{
		{{Name: "audit-log", Reason: CodeNotVisible}},
		{{Name: "audit-log", Reason: CodeNotVisible}, {Name: "extra", Reason: CodeLimitReached}},
		{{Name: "audit-log", Reason: CodeBudgetSpent}},
	}
	for i, status := range []string{StatusUsed, StatusPartial, StatusUsed} {
		if res[i].Status != status {
			t.Errorf("%s: status %s, want %s", res[i].ID, res[i].Status, status)
		}
		if len(res[i].Gaps) != len(want[i]) {
			t.Errorf("%s: gaps %v, want %v", res[i].ID, res[i].Gaps, want[i])
			continue
		}
		for j := range want[i] {
			if res[i].Gaps[j] != want[i][j] {
				t.Errorf("%s: gaps %v, want %v", res[i].ID, res[i].Gaps, want[i])
			}
		}
	}
}

func settingsSpec(i *Info) {
	i.Spec = Spec{
		Settings:    []Field{{Name: "domain", Required: true}},
		Credentials: []CredentialForm{{Name: "api-token", Fields: []Field{{Name: "api_token", Required: true}}}},
	}
}

func TestRun_SettingsCheckedFirst(t *testing.T) {
	var called atomic.Bool
	job := jobOf("acme", func(context.Context, Input) (*Output, error) {
		called.Store(true)
		return &Output{Read: 1}, nil
	}, settingsSpec)
	job.Settings = map[string]string{}
	job.Credential = map[string]string{"api_token": planted()}
	res := runOne(t, &Runner{}, job)
	r := res[0]
	if called.Load() {
		t.Error("Sync ran with settings that miss a required field")
	}
	if r.Status != StatusNotConnected || r.Problem == nil || r.Problem.Code != CodeNotConnected {
		t.Errorf("got %s %v, want not_connected", r.Status, r.Problem)
	}
	if r.Problem != nil && !strings.HasPrefix(r.Problem.Message, "settings.domain ") {
		t.Errorf("message %q does not start with the field", r.Problem.Message)
	}
	if r.Interactions != nil {
		t.Error("a job that never reached Sync has an interaction log")
	}
	if len(job.Credential) != 0 {
		t.Error("the credential was not cleared")
	}
}

func TestRun_CredentialClearedAfterThePass(t *testing.T) {
	token := planted()
	var held map[string]string
	var during string
	job := jobOf("acme", func(_ context.Context, in Input) (*Output, error) {
		held = in.Credential
		during = in.Credential["api_token"]
		return &Output{Read: 1}, nil
	}, settingsSpec)
	job.Settings = map[string]string{"domain": "corp.test"}
	job.Credential = map[string]string{"api_token": token}
	runOne(t, &Runner{}, job)
	if during != token {
		t.Error("the pass did not see the credential")
	}
	if len(job.Credential) != 0 || len(held) != 0 {
		t.Error("the credential is still open after the pass")
	}
}

func TestRun_StampsConnectorAndVersion(t *testing.T) {
	stamped, blank := hostObs("agents.corp.test"), hostObs("other.corp.test")
	stamped.Connector, stamped.SchemaVersion = "other", "1"
	res := runOne(t, &Runner{}, jobOf("acme", func(context.Context, Input) (*Output, error) {
		return &Output{Read: 2, Observations: []schema.Observation{stamped, blank}}, nil
	}))
	if len(res[0].Output.Observations) != 2 {
		t.Fatalf("%d observations, want 2", len(res[0].Output.Observations))
	}
	for _, o := range res[0].Output.Observations {
		if o.Connector != "acme" || o.SchemaVersion != schema.Version2 {
			t.Errorf("observation stamped %q %q", o.Connector, o.SchemaVersion)
		}
	}
}

func TestRun_RefusesBadJobs(t *testing.T) {
	var called atomic.Bool
	ok := func(id string) Job {
		return jobOf(id, func(context.Context, Input) (*Output, error) {
			called.Store(true)
			return &Output{Read: 1}, nil
		})
	}
	for name, jobs := range map[string][]Job{
		"nil connector": {ok("a"), {}},
		"bad info":      {ok("a"), jobOf("B!", nil)},
		"duplicate":     {ok("a"), ok("b"), ok("a")},
	} {
		res, err := (&Runner{}).Run(context.Background(), jobs)
		if err == nil || res != nil {
			t.Errorf("%s: got %v and %v, want an error and no results", name, res, err)
		}
	}
	if called.Load() {
		t.Error("a pass ran although a job was refused")
	}
}

func TestRun_ParentCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := (&Runner{}).Run(ctx, []Job{jobOf("a", nil), jobOf("b", nil, needs(NeedRepos))})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want context.Canceled", err)
	}
	for _, r := range res {
		if r.Status != StatusFailed || r.Problem == nil || r.Problem.Code != CodeTimeout ||
			r.Problem.Message != "the run was stopped before this source was read" {
			t.Errorf("%s: got %s %v", r.ID, r.Status, r.Problem)
		}
	}
	if len(res) != 2 {
		t.Fatalf("got %d results", len(res))
	}

	// Stopped in the middle, with the second job still waiting for a place.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	var secondRan atomic.Bool
	go func() { <-started; cancel() }()
	res, err = (&Runner{Concurrency: 1}).Run(ctx, []Job{
		jobOf("first", func(ctx context.Context, in Input) (*Output, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}),
		jobOf("second", func(context.Context, Input) (*Output, error) {
			secondRan.Store(true)
			return &Output{Read: 1}, nil
		}),
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want context.Canceled", err)
	}
	if secondRan.Load() || res[0].Status != StatusFailed || res[1].Status != StatusFailed {
		t.Errorf("got %s and %s, second ran: %v", res[0].Status, res[1].Status, secondRan.Load())
	}
}

func TestRun_EachPassHasItsOwnClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	var mu sync.Mutex
	var spent error
	fetch := func(n int) func(context.Context, Input) (*Output, error) {
		return func(ctx context.Context, in Input) (*Output, error) {
			for i := 0; i < n; i++ {
				_, err := in.Client.Do(ctx, func() (*Request, error) {
					return &Request{URL: srv.URL + "/items", Template: "/items", API: "api"}, nil
				})
				if err != nil {
					mu.Lock()
					spent = err
					mu.Unlock()
					break
				}
			}
			return &Output{Read: 1}, nil
		}
	}
	res := runOne(t, &Runner{Client: ClientOptions{AllowPlainHTTP: true}},
		jobOf("one", fetch(1)),
		jobOf("two", fetch(3)),
		jobOf("capped", fetch(2), func(i *Info) { i.Budgets = []Budget{{API: "api", Requests: 1}} }),
	)
	requests := func(r Result) int {
		n := 0
		for _, e := range r.Interactions.Endpoints() {
			n += e.Requests
		}
		return n
	}
	if got := [3]int{requests(res[0]), requests(res[1]), requests(res[2])}; got != [3]int{1, 3, 1} {
		t.Errorf("requests per pass %v, want [1 3 1]", got)
	}
	if !errors.Is(spent, ErrBudgetSpent) {
		t.Errorf("the capped pass got %v, want ErrBudgetSpent", spent)
	}
}

func TestRun_PassesTheSignatures(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	var seen []*signatures.Bundle
	var mu sync.Mutex
	note := func(_ context.Context, in Input) (*Output, error) {
		mu.Lock()
		seen = append(seen, in.Signatures)
		mu.Unlock()
		return &Output{Read: 1}, nil
	}
	runOne(t, &Runner{Signatures: b}, jobOf("one", note), jobOf("two", note, needs(NeedRepos)))
	if len(seen) != 2 || seen[0] != b || seen[1] != b {
		t.Errorf("the passes saw %v, want the runner's bundle twice", seen)
	}
}

func TestRun_DurationIsSet(t *testing.T) {
	res := runOne(t, &Runner{}, jobOf("slow", func(context.Context, Input) (*Output, error) {
		time.Sleep(20 * time.Millisecond)
		return &Output{Read: 1}, nil
	}))
	if res[0].Duration < 20*time.Millisecond {
		t.Errorf("duration %v, want at least 20ms", res[0].Duration)
	}
}

func TestRun_NoCredentialNeverReachesSync(t *testing.T) {
	var called atomic.Bool
	job := jobOf("acme", func(context.Context, Input) (*Output, error) {
		called.Store(true)
		return &Output{Read: 1}, nil
	}, settingsSpec)
	job.Settings = map[string]string{"domain": "corp.test"}
	res := runOne(t, &Runner{}, job)
	if called.Load() {
		t.Error("Sync ran with no credential")
	}
	r := res[0]
	if r.Status != StatusNotConnected || r.Problem == nil || !strings.HasPrefix(r.Problem.Message, "credential.api_token ") {
		t.Errorf("got %s %v, want not_connected naming the credential", r.Status, r.Problem)
	}
}

func TestRun_AnEmptyCredentialIsFineWithoutForms(t *testing.T) {
	job := jobOf("acme", nil)
	job.Credential = map[string]string{}
	if res := runOne(t, &Runner{}, job); res[0].Status != StatusUsed {
		t.Errorf("got %s %v", res[0].Status, res[0].Problem)
	}
}

func TestRun_ARefusedListClearsEveryCredential(t *testing.T) {
	good := jobOf("acme", nil, settingsSpec)
	good.Credential = map[string]string{"api_token": planted()}
	bad := Job{Credential: map[string]string{"api_token": planted()}}
	if _, err := (&Runner{}).Run(context.Background(), []Job{good, bad}); err == nil {
		t.Fatal("a job with no connector was accepted")
	}
	if len(good.Credential) != 0 || len(bad.Credential) != 0 {
		t.Error("a credential was left after the list was refused")
	}
}

func TestRun_AStoppedRunClearsCredentials(t *testing.T) {
	var called atomic.Bool
	job := jobOf("acme", func(context.Context, Input) (*Output, error) {
		called.Store(true)
		return &Output{Read: 1}, nil
	}, settingsSpec)
	job.Settings = map[string]string{"domain": "corp.test"}
	job.Credential = map[string]string{"api_token": planted()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := (&Runner{}).Run(ctx, []Job{job})
	if err == nil {
		t.Fatal("Run did not report the stop")
	}
	if called.Load() || res[0].Status != StatusFailed {
		t.Errorf("a stopped run started a job: %s", res[0].Status)
	}
	if len(job.Credential) != 0 {
		t.Error("a job that never started kept its credential")
	}
}

// A side gap is listed with its reason, and only when the pass names it. It does
// not make the pass partial. Any other gap beside it still does.
func TestRun_SideGaps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		own    []string
		status string
		want   []Gap
	}{
		{"none", nil, StatusUsed, []Gap{{"known", CodeNotVisible}}},
		{"side", []string{"beside"}, StatusUsed, []Gap{{"beside", CodeMissingPermission}, {"known", CodeNotVisible}}},
		{"side and own", []string{"beside", "own"}, StatusPartial,
			[]Gap{{"beside", CodeMissingPermission}, {"known", CodeNotVisible}, {"own", CodeMissingPermission}}},
	} {
		job := jobOf("acme", func(context.Context, Input) (*Output, error) {
			out := &Output{Read: 1}
			for _, g := range tc.own {
				out.AddGap(g, CodeMissingPermission)
			}
			return out, nil
		}, func(i *Info) { i.Gaps, i.SideGaps = []string{"known"}, []string{"beside"} })
		r := runOne(t, &Runner{}, job)[0]
		if r.Status != tc.status || !slices.Equal(r.Gaps, tc.want) {
			t.Errorf("%s: status %s, gaps %v, want %s, %v", tc.name, r.Status, r.Gaps, tc.status, tc.want)
		}
	}
}

func TestRun_OwnGapsAreCleaned(t *testing.T) {
	leaky := "s" + "k-" + strings.Repeat("a", 20)
	res := runOne(t, &Runner{}, jobOf("acme", func(context.Context, Input) (*Output, error) {
		return &Output{Read: 1, Gaps: []Gap{
			{Name: "Bad Name!", Reason: CodeNotVisible},
			{Name: leaky, Reason: "Not A Code"},
		}}, nil
	}))
	r := res[0]
	if r.Status != StatusPartial {
		t.Errorf("status %s, want partial", r.Status)
	}
	if len(r.Gaps) != 1 || r.Gaps[0] != (Gap{Name: "unnamed-gap", Reason: CodePartial}) {
		t.Errorf("gaps %v", r.Gaps)
	}
	for _, g := range append(r.Gaps, r.Output.Gaps...) {
		if strings.Contains(g.Name, leaky) {
			t.Error("a credential-like gap name was kept")
		}
	}
}

// A note may hold a file's name, which on Unix can hold any byte but a slash,
// and it is printed as it is.
func TestRun_CountsAndNotesAreCleaned(t *testing.T) {
	long := strings.Repeat("n", 500)
	res := runOne(t, &Runner{}, jobOf("a", func(context.Context, Input) (*Output, error) {
		out := &Output{Read: 1,
			Counts: []Count{{What: "spans read", N: 1200}, {What: "Key: hunter2", N: 1}, {What: "", N: 1}, {What: "spans of an agent", N: -1}},
			Notes:  []string{"red\x1b[31m\nfile\u202e.json is compressed", "", long}}
		for range 40 {
			out.Notes = append(out.Notes, "one more")
		}
		return out, nil
	}))[0]
	if want := []Count{{What: "spans read", N: 1200}}; !slices.Equal(res.Output.Counts, want) {
		t.Errorf("counts %v, want %v", res.Output.Counts, want)
	}
	notes := res.Output.Notes
	if len(notes) != 20 {
		t.Fatalf("%d notes, want 20", len(notes))
	}
	if want := "red?[31m?file?.json is compressed"; notes[0] != want {
		t.Errorf("note %q, want %q", notes[0], want)
	}
	if n := len([]rune(notes[1])); n != 300 {
		t.Errorf("a long note keeps %d characters, want 300", n)
	}
	if res.Status != StatusUsed {
		t.Errorf("status %q: a note or a count alone does not make a pass partial", res.Status)
	}
}

// A value the report does not take is left out of its record, a record that is
// none without it is left out whole, and both are named. Whatever a provider
// sends, a strict reader takes every record that is left.
func TestRun_KeepsOnlyRecordsThatFitTheReport(t *testing.T) {
	now := time.Date(2026, time.December, 31, 6, 0, 0, 0, time.UTC)
	record := func(evidence schema.Evidence) schema.Observation {
		return schema.Observation{Kind: schema.KindAgent, Role: schema.RoleFound, Source: "aws-ecs:123456789012/us-east-1", ObservedAt: now.Format(time.RFC3339),
			Layer: 2, AgentType: "workload", Name: "support", Fingerprint: "image:sha256:" + strings.Repeat("1f", 32), Confidence: 70, Evidence: evidence}
	}
	good := record(schema.Evidence{"kind": "workload", "workload": "service/support", "cluster": "agents"})
	long := record(schema.Evidence{"kind": "workload", "workload": "service/support", "cluster": strings.Repeat("a", 200)})
	broken := good
	broken.Fingerprint = "image:latest"
	unwritable := record(schema.Evidence{"kind": "workload", "workload": "service/support", "cluster": func() {}})

	for _, tc := range []struct {
		name   string
		in     []schema.Observation
		want   int
		status string
		gaps   []string
	}{
		{"all fit", slices.Repeat([]schema.Observation{good}, schema.MaxObservations+1), schema.MaxObservations + 1, StatusUsed, nil},
		{"a value too long", []schema.Observation{good, long}, 2, StatusPartial, []string{GapValuesLeftOut}},
		{"no such fingerprint", []schema.Observation{broken, good}, 1, StatusPartial, []string{GapRecordsInvalid}},
		{"both, past the first report", append(slices.Repeat([]schema.Observation{good}, schema.MaxObservations), broken, long), schema.MaxObservations + 1, StatusPartial, []string{GapRecordsInvalid, GapValuesLeftOut}},
		{"a value that cannot be written", []schema.Observation{good, unwritable}, 1, StatusPartial, []string{GapRecordsInvalid}},
	} {
		r := &Runner{Now: func() time.Time { return now }}
		res := runOne(t, r, jobOf("ecs", func(context.Context, Input) (*Output, error) {
			return &Output{Read: 1, Observations: tc.in}, nil
		}))[0]
		var gaps []string
		for _, g := range res.Gaps {
			gaps = append(gaps, g.Name)
		}
		if res.Status != tc.status || !slices.Equal(gaps, tc.gaps) || len(res.Output.Observations) != tc.want {
			t.Errorf("%s: %s, gaps %v, %d records, want %s, %v, %d", tc.name, res.Status, gaps, len(res.Output.Observations), tc.status, tc.gaps, tc.want)
		}
		for i, o := range res.Output.Observations {
			if o.Collector != "" || o.Connector != "ecs" {
				t.Fatalf("%s: record %d: collector %q, connector %q", tc.name, i, o.Collector, o.Connector)
			}
			o.Collector = "discover"
			if _, removed, ok := schema.Fit(o, "", now); !ok || removed > 0 {
				t.Fatalf("%s: record %d does not fit the report", tc.name, i)
			}
		}
	}
	if long.Evidence["cluster"] == nil {
		t.Error("the connector's own record was changed")
	}
}

func TestRun_RunnerNowFeedsTheClient(t *testing.T) {
	date := fixedNow.Add(30 * time.Second).UTC().Format(http.TimeFormat)
	srv, _ := scripted(step{429, map[string]string{"Retry-After": date}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	s := &sleeper{}
	r := &Runner{
		Now:    func() time.Time { return fixedNow },
		Client: ClientOptions{AllowPlainHTTP: true, Sleep: s.sleep},
	}
	runOne(t, r, jobOf("acme", func(ctx context.Context, in Input) (*Output, error) {
		if _, err := get(in.Client, srv.URL+"/x"); err != nil {
			return nil, err
		}
		return &Output{Read: 1}, nil
	}))
	wantWaits(t, s, 30*time.Second)
}
