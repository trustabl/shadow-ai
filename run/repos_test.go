package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
)

// writeRepo makes a small repo of one agent in a new temporary folder.
func writeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"requirements.txt":   "openai-agents==0.6.1\n",
		"src/agents/main.py": "from agents import Agent\n\nsupport_agent = Agent(name=\"support_agent\", instructions=\"Help.\")\n",
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The repo connectors list the code scan's standing limits under names of their
// own, since repos does not import code. Each connector must list every limit
// the code scan holds, under the same word, or its pass is partial for it.
func TestReposAdapter_ConnectorsListEveryStandingLimit(t *testing.T) {
	limits := code.StandingLimits()
	if len(limits) == 0 {
		t.Fatal("the code scan holds no standing limit")
	}
	for _, c := range repos.All(nil) {
		info := c.Info()
		for _, name := range limits {
			if !slices.Contains(info.Gaps, name) {
				t.Errorf("%s does not list the standing limit %q: gaps %v", info.ID, name, info.Gaps)
			}
		}
		for _, name := range code.SideGaps() {
			if !slices.Contains(info.SideGaps, name) {
				t.Errorf("%s does not list the side gap %q: side gaps %v", info.ID, name, info.SideGaps)
			}
		}
	}
}

func TestReposAdapter_RecordsWhatTheRunNeeds(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	s := &repoScan{noAnalyze: true, collector: "discover", toolVersion: "0.0.0-dev", runID: strings.Repeat("a", 32)}

	var wg sync.WaitGroup
	founds := make([]*repos.Found, 2)
	errs := make([]error, 2)
	for i, repo := range []string{"github.com/acme/tools", "github.com/acme/other"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			founds[i], errs[i] = s.scan(context.Background(), repos.Target{
				Dir: writeRepo(t), Repo: repo, Signatures: b, Now: at,
			})
		}()
	}
	wg.Wait()
	for i := range founds {
		if errs[i] != nil {
			t.Fatalf("scan %d: %v", i, errs[i])
		}
	}

	var leads []schema.Observation
	for _, o := range founds[0].Observations {
		if o.Kind == schema.KindLead {
			leads = append(leads, o)
		}
	}
	if len(leads) != 1 || !strings.HasPrefix(leads[0].Fingerprint, "repo:github.com/acme/tools:") {
		t.Fatalf("leads = %+v of %d observations", leads, len(founds[0].Observations))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.claims[leads[0].Fingerprint]; !ok {
		t.Fatalf("no claim for %q in %v", leads[0].Fingerprint, s.claims)
	}
	if len(s.results) != 2 {
		t.Fatalf("results = %d", len(s.results))
	}
}

func TestSwapRepos_LimitsOnlyNonRepoJobs(t *testing.T) {
	other := connectortest.NewFake("platform:acme")
	jobs := swapRepos([]connector.Job{
		{Connector: other}, {Connector: repos.GitHub(nil)},
	}, &repoScan{})
	l, ok := jobs[0].Connector.(*limited)
	if !ok || l.d != connector.DefaultTimeout {
		t.Fatalf("a non-repo job is %T, limit %v", jobs[0].Connector, l)
	}
	if _, ok := jobs[1].Connector.(*limited); ok {
		t.Fatal("a repo job was limited")
	}
}

func TestNewRunner_PassTimeout(t *testing.T) {
	if r := newRunner(Options{}, connector.ClientOptions{}, time.Now); r.Timeout != repos.PassTimeout {
		t.Fatalf("Timeout = %v", r.Timeout)
	}
}
