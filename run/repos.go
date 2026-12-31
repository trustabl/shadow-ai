package run

import (
	"context"
	"sync"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
)

// repoScan is the scan the repo connectors call for each clone. It runs the
// code scan, and keeps what the run needs besides the observations: who owns
// each one, the agents the Analyzer read, and the setups. Passes run in
// parallel, so every record is under the lock.
type repoScan struct {
	noAnalyze                               bool
	analyzer, collector, toolVersion, runID string
	heard                                   func(body []byte) // see code.Options

	mu      sync.Mutex
	claims  map[string]code.OwnerClaim // by observation fingerprint
	inCode  map[string]code.Agent      // agents by fingerprint
	setups  []schema.Setup
	results []*code.Result
}

// scan scans one cloned repo.
func (s *repoScan) scan(ctx context.Context, t repos.Target) (*repos.Found, error) {
	// A clone has no history worth reading, so the repo is not local.
	res, err := code.Scan(ctx, code.Options{
		Repos:        []code.RepoInput{{Path: t.Dir, Name: t.Repo}},
		Bundle:       t.Signatures,
		NoAnalyze:    s.noAnalyze,
		AnalyzerPath: s.analyzer,
		Now:          t.Now,
		Heard:        s.heard,
	})
	if err != nil {
		return nil, err
	}
	rep, err := code.BuildReport(res, code.ReportMeta{
		Collector: s.collector, ToolVersion: s.toolVersion, Signatures: t.Signatures.Version,
		RunID: s.runID, Now: t.Now,
	})
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims == nil {
		s.claims = map[string]code.OwnerClaim{}
		s.inCode = map[string]code.Agent{}
	}
	for _, rr := range res.Repos {
		for _, a := range rr.Agents {
			fp := "repo:" + rr.Name + ":" + a.Path + "#" + a.ID
			s.claims[fp] = a.Owner
			s.inCode[fp] = a
		}
		if c := rr.Candidate; c != nil {
			s.claims["repo:"+rr.Name+":"+c.Path] = c.Owner
		}
	}
	s.setups = append(s.setups, rep.Setups...)
	s.results = append(s.results, res)
	return &repos.Found{Observations: rep.Observations, Gaps: res.Gaps, InTests: res.InTests()}, nil
}

// swapRepos gives every repo connector the run's scan, and limits every other
// connector's pass to connector.DefaultTimeout. The runner's own limit is
// repos.PassTimeout, which only the repo passes need.
func swapRepos(jobs []connector.Job, s *repoScan) []connector.Job {
	mine := map[string]connector.Connector{}
	for _, c := range repos.All(s.scan) {
		mine[c.Info().ID] = c
	}
	theirs := map[string]bool{}
	for _, c := range repos.All(nil) {
		theirs[c.Info().ID] = true
	}
	out := make([]connector.Job, len(jobs))
	for i, j := range jobs {
		id := j.Connector.Info().ID
		if theirs[id] {
			j.Connector = mine[id]
		} else {
			j.Connector = limit(j.Connector, connector.DefaultTimeout)
		}
		out[i] = j
	}
	return out
}
