package run

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

// options is a run over the given fakes, one day past the bundle's date.
func options(t *testing.T, fakes ...*connectortest.Fake) Options {
	t.Helper()
	b := embeddedBundle(t)
	var jobs []connector.Job
	var infos []connector.Info
	for _, f := range fakes {
		jobs = append(jobs, connector.Job{Connector: f})
		infos = append(infos, f.Info())
	}
	return Options{
		Now: bundleDay(t, b).AddDate(0, 0, 1), RunID: strings.Repeat("b", 32),
		Collector: "discover", ToolVersion: "0.0.0-dev",
		Bundle: b, State: state.New(), Catalog: catalogOf(infos...),
		Jobs: jobs, Client: connectortest.Options(),
	}
}

func entry(t *testing.T, r *schema.Report, id string) schema.SourceEntry {
	t.Helper()
	for _, s := range r.Sources {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no sources entry %q in %+v", id, r.Sources)
	return schema.SourceEntry{}
}

func TestDiscover_StampsCollector(t *testing.T) {
	f := connectortest.NewFake("acme")
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		return &connector.Output{Read: 1, Observations: []schema.Observation{agentObs("agt-1")}}, nil
	}
	o := options(t, f)
	o.Collector = "night"
	r, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Observations) != 1 {
		t.Fatalf("observations = %d", len(r.Report.Observations))
	}
	for _, obs := range r.Report.Observations {
		if obs.Collector != "night" {
			t.Fatalf("collector = %q", obs.Collector)
		}
	}
	if r.Report.Collector != "night" {
		t.Fatalf("report collector = %q", r.Report.Collector)
	}
	e := entry(t, r.Report, "acme")
	if want := o.Now.UTC().Format(time.RFC3339); e.Status != connector.StatusUsed || e.LastOK != want {
		t.Fatalf("entry = %+v, want last_ok %s", e, want)
	}
}

// A source can know what an agent runs in when the agent's record has no place for it, and
// that a platform which lists an agent does not say where it runs.
func TestDiscover_RuntimeOnlyTheSourceKnows(t *testing.T) {
	f := connectortest.NewFake("acme")
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		out := &connector.Output{Read: 4, RuntimeKnown: []string{"platform:acme:agt-1"}, RuntimeNotNamed: []string{"platform:acme:agt-3"}}
		for _, id := range []string{"agt-1", "agt-2", "agt-3", "agt-4"} {
			o := agentObs(id)
			o.Name = id
			if id < "agt-3" {
				o.Layer, o.AgentType = 2, "workload"
			}
			out.Observations = append(out.Observations, o)
		}
		return out, nil
	}
	r, err := Discover(context.Background(), options(t, f))
	if err != nil {
		t.Fatal(err)
	}
	levels := map[string]int{}
	for _, a := range r.Report.Agents {
		levels[a.Name] = a.Isolation.Level
	}
	if want := map[string]int{"agt-1": risk.ReadinessRuntime, "agt-2": risk.ReadinessFound,
		"agt-3": risk.ReadinessFound, "agt-4": risk.ReadinessRuntime}; !maps.Equal(levels, want) {
		t.Errorf("isolation levels = %v, want %v", levels, want)
	}
}

func TestDiscover_NoHostsIsSkipped(t *testing.T) {
	f := connectortest.NewFake("a2a")
	f.Meta.Needs = []string{connector.NeedHosts}
	f.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: "hosts", List: true}}}
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		t.Error("the connector was called with no host to read")
		return &connector.Output{Read: 1}, nil
	}
	r, err := Discover(context.Background(), options(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if e := entry(t, r.Report, "a2a"); e.Status != "skipped" {
		t.Fatalf("status = %q", e.Status)
	}
	if len(r.Passes) != 1 || r.Passes[0].Interactions != nil {
		t.Fatalf("passes = %+v", r.Passes)
	}
	if report.ReadInFull(r.Report.Sources) {
		t.Fatal("a run that read nothing reads as read in full")
	}
}

func TestDiscover_Skips(t *testing.T) {
	o := options(t)
	o.Catalog = catalogOf(connector.Info{ID: "a"}, connector.Info{ID: "b"}, connector.Info{ID: "c"})
	o.Skips = []Skip{
		{ID: "a", Status: "skipped"},
		{ID: "b", Status: connector.StatusNotConnected, Problem: connector.Problemf(connector.CodeNotConnected, "token is missing")},
		{ID: "c", Status: connector.StatusFailed, Problem: connector.Problemf(connector.CodeCredentialRefused, "the token was refused")},
	}
	r, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"a": "skipped", "b": connector.StatusNotConnected, "c": connector.StatusFailed} {
		if got := entry(t, r.Report, id).Status; got != want {
			t.Errorf("%s status = %q, want %q", id, got, want)
		}
	}
	// report.SourceEntry keeps a problem code only from the seven a failed
	// pass may carry, so a not connected entry has none to show.
	if p := entry(t, r.Report, "c").Problem; p != connector.CodeCredentialRefused {
		t.Errorf("c problem = %q", p)
	}
}

// machineWithoutHome is the machine of the endpoint package's fixture with a
// root that holds no home.
func machineWithoutHome(t *testing.T) *endpoint.Env {
	t.Helper()
	dir := filepath.Join("..", "endpoint", "testdata", "darwin")
	data, err := os.ReadFile(filepath.Join(dir, "processes.json"))
	if err != nil {
		t.Fatal(err)
	}
	var procs []endpoint.Process
	if err := json.Unmarshal(data, &procs); err != nil {
		t.Fatal(err)
	}
	return &endpoint.Env{
		OS: "darwin", Root: t.TempDir(), Elevated: true, Hostname: "Corp-Mac.local",
		Current:   endpoint.Home{Account: "dana", Path: "/Users/dana", Person: true},
		Processes: func() ([]endpoint.Process, error) { return procs, nil },
	}
}

func TestDiscover_MachineErrors(t *testing.T) {
	t.Run("describing failed", func(t *testing.T) {
		o := options(t)
		o.MachineErr = errors.New("x")
		r, err := Discover(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		e := entry(t, r.Report, "endpoint")
		if e.Status != connector.StatusFailed || e.Problem != connector.CodeProviderError {
			t.Fatalf("entry = %+v", e)
		}
	})
	t.Run("no readable home", func(t *testing.T) {
		o := options(t)
		o.Machine = machineWithoutHome(t)
		r, err := Discover(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		e := entry(t, r.Report, "endpoint")
		if e.Status != connector.StatusFailed || e.Problem != connector.CodeMissingPermission {
			t.Fatalf("entry = %+v", e)
		}
	})
	t.Run("not scanned", func(t *testing.T) {
		r, err := Discover(context.Background(), options(t))
		if err != nil {
			t.Fatal(err)
		}
		if got := entry(t, r.Report, "endpoint").Status; got != "skipped" {
			t.Fatalf("endpoint status = %q", got)
		}
		if got := entry(t, r.Report, "code").Status; got != "skipped" {
			t.Fatalf("code status = %q", got)
		}
	})
}

// fixtureMachine is the machine of the endpoint package's fixture, with its
// homes.
func fixtureMachine(t *testing.T) *endpoint.Env {
	t.Helper()
	m := machineWithoutHome(t)
	m.Root = filepath.Join("..", "endpoint", "testdata", "darwin", "root")
	return m
}

// steps is a clock that moves an hour at each reading, so a time limit set on
// it has passed by its first check, however coarse the real clock is.
func steps(from time.Time) func() time.Time {
	var mu sync.Mutex
	next := from
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now := next
		next = next.Add(time.Hour)
		return now
	}
}

// TestDiscover_MachineTimeLimit: the machine scan's time limit runs on the
// clock given for it, never on the run's start, which does not move. A scan
// past its limit stops, and the report says so.
func TestDiscover_MachineTimeLimit(t *testing.T) {
	o := options(t)
	o.Machine = fixtureMachine(t)
	o.MachineDeadline = time.Minute
	o.MachineClock = steps(o.Now)
	r, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if got := entry(t, r.Report, "endpoint").Status; got != connector.StatusPartial {
		t.Errorf("endpoint status = %q, want partial", got)
	}
	if r.Report.NotCovered == nil || !slices.Contains(*r.Report.NotCovered, schema.GapScanDeadline) {
		t.Errorf("not covered = %v, want %s", r.Report.NotCovered, schema.GapScanDeadline)
	}
}

// TestDiscover_ClientWaitsFromNow: a pass's client turns a rate-limit reset
// time into a wait from the time now, not from the run's start. The run here
// started an hour before the reset, so a client on the run's clock would wait
// the longest it may, a minute, instead of a few seconds.
func TestDiscover_ClientWaitsFromNow(t *testing.T) {
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if tries.Add(1) == 1 {
			w.Header().Set("Retry-After", time.Now().Add(3*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()

	f := connectortest.NewFake("a")
	f.SyncFunc = func(ctx context.Context, in connector.Input) (*connector.Output, error) {
		var out map[string]any
		if _, err := in.Client.GetJSON(ctx, connector.Request{URL: srv.URL + "/x", API: "x"}, &out); err != nil {
			return nil, err
		}
		return &connector.Output{Read: 1}, nil
	}
	o := options(t, f)
	o.Now = time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	var (
		mu    sync.Mutex
		waits []time.Duration
	)
	o.Client.Now = nil // a run's client has no clock of its own
	o.Client.Sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
		return ctx.Err()
	}
	r, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if got := entry(t, r.Report, "a").Status; got != connector.StatusUsed {
		t.Errorf("a status = %q, want used", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(waits) != 1 || waits[0] > 5*time.Second {
		t.Errorf("waits = %v, want one of a few seconds", waits)
	}
}

func TestDiscover_StaleBundle(t *testing.T) {
	o := options(t)
	o.Now = bundleDay(t, o.Bundle).AddDate(0, 0, 121)
	r, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Report.NotCovered == nil || !slices.Contains(*r.Report.NotCovered, schema.GapSignaturesStale) {
		t.Fatalf("not covered = %v", r.Report.NotCovered)
	}
}
