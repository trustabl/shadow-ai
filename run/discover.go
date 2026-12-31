package run

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// Skip is a source the run does not read, and why.
type Skip struct {
	ID      string
	Status  string             // "skipped", connector.StatusNotConnected or connector.StatusFailed
	Problem *connector.Problem // nil for skipped
}

// Options is what one run reads.
type Options struct {
	Now             time.Time // the run's start, truncated to the second: reported_at and the time each source reads as now
	RunID           string
	Collector       string
	ToolVersion     string
	Bundle          *signatures.Bundle
	State           *state.State
	Catalog         []connector.Info // every source this build knows, id order
	Jobs            []connector.Job  // the connected sources
	Skips           []Skip           // every other connector
	Client          connector.ClientOptions
	Endpoints       map[string]string
	Hosts           []string
	Machine         *endpoint.Env    // nil: not scanned (listed as skipped) unless MachineErr is set
	MachineErr      error            // describing the machine failed: a failed source
	MachineDeadline time.Duration    // zero: the scan's own 5 minutes
	MachineClock    func() time.Time // the clock the scan's time limit runs on; nil: the real one
	Repos           []code.RepoInput // local repos; none: code is skipped
	NoAnalyze       bool
	AnalyzerPath    string // empty: the Analyzer on PATH
	Log             *slog.Logger
	Lap             func(step string)
	ForGate         bool // score every agent for the pull request gate
	Interactive     bool // a person could be asked for what the run needs
}

// Result is what one run found. Nothing is written or pushed.
type Result struct {
	Report *schema.Report
	Passes []connector.Result // every connector pass, job order; a no-hosts pass has Interactions nil
	Code   *code.Result       // the local code scan, nil when none ran
	// Gate and HeadShapes are set when Options.ForGate is: every agent scored
	// for the gate, and the shapes of what the local code scan found.
	Gate       []GateAgent
	HeadShapes map[string]string
	// Machine is the scan of this machine, nil when none ran or it failed.
	Machine *endpoint.Result
	// Took is how long the machine scan and the code scan took, by source
	// id, on the real clock. The connectors' times are in Passes.
	Took map[string]time.Duration
	// DeviceAliases are the other names of an agent's machines, by agent id:
	// the report has one name for a machine.
	DeviceAliases map[string][]string
	// Apps are the apps that people sign in to: those on the scanned machine, then those
	// that a source saw on other machines.
	Apps []report.PageApp
	// Setups are the setups for coding agents in the repos that were read, and SetupsNoName
	// how many repos more have one and no name.
	Setups       []report.PageSetup
	SetupsNoName int
	// Seen is what the next run compares with.
	Seen compare.Run
}

// Discover does steps 4 to 8 of a run, in order: the local repos, the connectors
// (both phases), the machine, then correlation, the score and the finished
// report. It writes nothing and pushes nothing.
func Discover(ctx context.Context, o Options) (*Result, error) {
	at := o.Now.UTC().Truncate(time.Second)
	clock := func() time.Time { return at }
	stamp := at.Format(time.RFC3339)
	st := o.State
	if st == nil {
		st = state.New()
	}
	lastOK := func(id string, used bool) string {
		if used {
			return stamp
		}
		if when, ok := st.LastOK(id); ok {
			return when.UTC().Format(time.RFC3339)
		}
		return ""
	}

	var (
		observations []schema.Observation
		from         []Source
		sources      []schema.SourceEntry
		notCovered   []string
		setups       []schema.Setup
		areas        = map[string]area{} // what was read of each source
		took         = map[string]time.Duration{}
	)

	// 1. The local repos, first: a source that reads workloads asks which repos have
	// an agent.
	var codeRes *code.Result
	if len(o.Repos) > 0 {
		began := time.Now()
		var err error
		codeRes, err = code.Scan(ctx, code.Options{
			Repos: o.Repos, Bundle: o.Bundle, NoAnalyze: o.NoAnalyze, AnalyzerPath: o.AnalyzerPath, Now: at,
			Heard: o.Client.Heard,
		})
		if err != nil {
			return nil, fmt.Errorf("code scan: %w", err)
		}
		took[code.ConnectorID] = time.Since(began)
	}

	// 2. The connectors, both phases in one call.
	scan := &repoScan{
		noAnalyze: o.NoAnalyze, analyzer: o.AnalyzerPath,
		collector: o.Collector, toolVersion: o.ToolVersion, runID: o.RunID,
		heard: o.Client.Heard,
	}
	jobs := swapRepos(o.Jobs, scan)
	var results []connector.Result
	if len(jobs) > 0 {
		client := o.Client
		// The client turns a rate-limit reset time into a wait, so it needs
		// the time now. The runner gives a client with no clock its own, the
		// run's start, which would stretch every wait by the run's length.
		if client.Now == nil {
			client.Now = time.Now
		}
		runner := newRunner(o, client, clock)
		runner.Repos = reposWithAgents(codeRes)
		var err error
		results, err = runner.Run(ctx, jobs)
		if err != nil {
			return nil, err
		}
	}
	leakedKeys, leakedFrom := map[string]string{}, map[string]Source{}
	isRepo := map[string]bool{}
	for _, c := range repos.All(nil) {
		isRepo[c.Info().ID] = true
	}
	scan.mu.Lock()
	claims, scans := scan.claims, scan.results
	scan.mu.Unlock()
	for i, res := range results {
		info := infoOf(o.Catalog, res.ID)
		var told seenRun
		if l, ok := jobs[i].Connector.(*limited); ok {
			if l.noHosts.Load() {
				// Nothing to read: the entry says so, and the pass sent nothing.
				res.Interactions = nil
				results[i] = res
				sources = append(sources, report.SkippedEntry(info, lastOK(res.ID, false)))
				continue
			}
			if s := l.seen.Load(); s != nil {
				told = *s
			}
		}
		read := connectorArea(info, jobs[i].Settings, res, told, scans)
		areas[res.ID] = read
		used := res.Status == connector.StatusUsed
		sources = append(sources, report.SourceEntry(info, res, lastOK(res.ID, used)))
		if res.Output == nil {
			continue
		}
		maps.Copy(leakedKeys, res.Output.LeakedKeys)
		for repo := range res.Output.LeakedKeys {
			leakedFrom[repo] = Source{ID: res.ID, Places: leakPlaces(read, repo)}
		}
		looked := used && hasRole(info.Roles, connector.RoleIdentity)
		for _, obs := range res.Output.Observations {
			// A connector leaves the collector blank: the run names it.
			obs.Collector = o.Collector
			// The keys tie an agent's grant to it: a grant has no fingerprint.
			notRead := slices.ContainsFunc(obs.Keys, func(k string) bool {
				return slices.Contains(res.Output.OwnerNotRead, k)
			})
			src := Source{ID: res.ID, Looked: looked && !notRead,
				RuntimeKnown:    slices.Contains(res.Output.RuntimeKnown, obs.Fingerprint),
				RuntimeNotNamed: slices.Contains(res.Output.RuntimeNotNamed, obs.Fingerprint)}
			if isRepo[res.ID] {
				src = fromRepo(src, obs, claims, used)
			}
			src.Places, src.Way = read.of(obs)
			observations = append(observations, obs)
			from = append(from, src)
		}
	}
	for _, s := range o.Skips {
		info := infoOf(o.Catalog, s.ID)
		if s.Status == "skipped" {
			sources = append(sources, report.SkippedEntry(info, lastOK(s.ID, false)))
			continue
		}
		sources = append(sources, report.SourceEntry(info, connector.Result{
			ID: s.ID, Status: s.Status, Problem: s.Problem,
		}, lastOK(s.ID, false)))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 3. This machine.
	var machine *endpoint.Result
	endpointInfo := infoOf(o.Catalog, "endpoint")
	failedMachine := func(reason, why string) {
		sources = append(sources, report.SourceEntry(endpointInfo, connector.Result{
			ID: "endpoint", Status: connector.StatusFailed, Problem: connector.Problemf(reason, "%s", why),
		}, lastOK("endpoint", false)))
	}
	switch {
	case o.MachineErr != nil:
		failedMachine(connector.CodeProviderError, "this machine could not be scanned")
	case o.Machine == nil:
		sources = append(sources, report.SkippedEntry(endpointInfo, lastOK("endpoint", false)))
	default:
		// The time limit runs on a clock that moves (MachineClock in tests).
		// On the run's start, which does not, it could never pass.
		began := time.Now()
		res, err := endpoint.Scan(ctx, endpoint.Options{
			Bundle: o.Bundle, Env: *o.Machine, Deadline: o.MachineDeadline, Now: o.MachineClock,
		})
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, endpoint.ErrNoReadableHome):
			failedMachine(connector.CodeMissingPermission, "no home on this machine could be read")
		case err != nil:
			failedMachine(connector.CodeProviderError, "this machine could not be scanned")
		default:
			out, err := endpoint.BuildReport(res, endpoint.ReportOptions{
				Collector: o.Collector, At: at,
				Tool:   schema.Tool{Name: code.ToolName, Version: o.ToolVersion, Signatures: o.Bundle.Version},
				Stale:  o.Bundle.Stale(at),
				Now:    at,
				Tested: endpointInfo.Tested.Status(),
			})
			if err != nil {
				return nil, fmt.Errorf("endpoint report: %w", err)
			}
			machine = res
			took["endpoint"] = time.Since(began)
			entry := out.Report.Sources[0]
			entry.LastOK = lastOK("endpoint", entry.Status == connector.StatusUsed)
			sources = append(sources, entry)
			if out.Report.NotCovered != nil {
				notCovered = append(notCovered, *out.Report.NotCovered...)
			}
			read := machineArea(res, o.Machine.Elevated)
			areas["endpoint"] = read
			for i, obs := range out.Report.Observations {
				c := out.Owners[i]
				src := Source{
					ID: "endpoint", Claim: correlate.Claim{Via: c.Via, Person: c.Person, Account: c.Account},
					Looked: c.OwnerLooked,
				}
				src.Places, src.Way = read.of(obs)
				observations = append(observations, obs)
				from = append(from, src)
			}
		}
	}

	// 4. What the local repos hold.
	agentsInCode := map[string]code.Agent{}
	var headShapes map[string]string
	codeInfo := infoOf(o.Catalog, code.ConnectorID)
	if codeRes == nil {
		sources = append(sources, report.SkippedEntry(codeInfo, lastOK(code.ConnectorID, false)))
	} else {
		meta := code.ReportMeta{
			Collector: o.Collector, ToolVersion: o.ToolVersion, Signatures: o.Bundle.Version,
			RunID: o.RunID, Now: at, Tested: codeInfo.Tested.Status(),
		}
		if o.Bundle.Stale(at) {
			meta.Gaps = []string{schema.GapSignaturesStale}
		}
		rep, err := code.BuildReport(codeRes, meta)
		if err != nil {
			return nil, fmt.Errorf("code report: %w", err)
		}
		localClaims := map[string]code.OwnerClaim{}
		for _, rr := range codeRes.Repos {
			for _, a := range rr.Agents {
				fp := "repo:" + rr.Name + ":" + a.Path + "#" + a.ID
				localClaims[fp] = a.Owner
				agentsInCode[fp] = a
			}
			if c := rr.Candidate; c != nil {
				localClaims["repo:"+rr.Name+":"+c.Path] = c.Owner
			}
		}
		entry := rep.Sources[0]
		entry.LastOK = lastOK(code.ConnectorID, entry.Status == connector.StatusUsed)
		sources = append(sources, entry)
		if rep.NotCovered != nil {
			notCovered = append(notCovered, *rep.NotCovered...)
		}
		setups = append(setups, rep.Setups...)
		read := codeArea(codeRes)
		areas[code.ConnectorID] = read
		for _, obs := range rep.Observations {
			c := localClaims[obs.Fingerprint]
			src := Source{
				ID:     code.ConnectorID,
				Claim:  correlate.Claim{Via: c.Via, Person: c.Person, Account: c.Account},
				Looked: c.OwnerLooked,
			}
			src.Places, src.Way = read.of(obs)
			observations = append(observations, obs)
			from = append(from, src)
		}
		if o.ForGate {
			headShapes = Shapes(rep.Observations, localAgents(codeRes))
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// What the repo connectors' scans found joins the build's.
	scan.mu.Lock()
	for fp, a := range scan.inCode {
		agentsInCode[fp] = a
	}
	setups = append(setups, scan.setups...)
	seen, noName := setupsSeen(append([]*code.Result{codeRes}, scan.results...), o.Bundle)
	scan.mu.Unlock()

	if o.Bundle.Stale(at) {
		notCovered = append(notCovered, schema.GapSignaturesStale)
	}

	// 5. Correlation, the score and the report.
	built, err := Build(Gathered{
		At: at, RunID: o.RunID, Collector: o.Collector, ToolVersion: o.ToolVersion,
		Bundle: o.Bundle, State: st, Catalog: o.Catalog,
		Observations: observations, From: from, Sources: sources,
		NotCovered: notCovered, Setups: setups, Machine: machine, InCode: agentsInCode, LeakedKeys: leakedKeys, LeakedFrom: leakedFrom,
		ForGate: o.ForGate, Interactive: o.Interactive,
	}, o.Lap)
	if err != nil {
		return nil, err
	}
	apps := appsOf(machine, built.Report.Agents)
	apps = append(apps, appsElsewhere(results, o.Bundle, built.Report.Agents, built.DeviceAliases)...)
	return &Result{
		Report: built.Report, Passes: results, Code: codeRes, Gate: built.Gate, HeadShapes: headShapes,
		Machine: machine, Took: took, DeviceAliases: built.DeviceAliases, Apps: apps,
		Setups: seen, SetupsNoName: noName,
		Seen: compare.Run{At: at, Rules: rulesOf(o.ToolVersion, o.Bundle), Reads: readsOf(sources, areas), Agents: built.Seen},
	}, nil
}

// fromRepo adds what the code scan of a repo connector says of the owner of an
// observation. A control says nothing of one: the row of its agent does.
func fromRepo(src Source, obs schema.Observation, claims map[string]code.OwnerClaim, used bool) Source {
	if c, ok := claims[obs.Fingerprint]; ok {
		src.Claim = correlate.Claim{Via: c.Via, Person: c.Person, Account: c.Account}
		src.Looked = used && c.OwnerLooked
	}
	if obs.Kind == schema.KindControl {
		src.Looked = false
	}
	return src
}

// reposWithAgents names the scanned repos that have an agent in their code. One that a
// workflow starts runs in CI, not in what the repo builds.
func reposWithAgents(res *code.Result) []string {
	if res == nil {
		return nil
	}
	var out []string
	for _, rr := range res.Repos {
		if rr.Name != "" && slices.ContainsFunc(rr.Agents, func(a code.Agent) bool { return a.Workflow == nil }) {
			out = append(out, rr.Name)
		}
	}
	return out
}

// newRunner builds the connector runner of a run. Its pass limit is
// repos.PassTimeout, which the repo passes need; every other connector is
// limited to connector.DefaultTimeout by swapRepos.
func newRunner(o Options, client connector.ClientOptions, clock func() time.Time) *connector.Runner {
	return &connector.Runner{
		Client: client, Endpoints: o.Endpoints, Hosts: o.Hosts,
		Signatures: o.Bundle, Now: clock, Timeout: repos.PassTimeout, Log: o.Log,
	}
}
