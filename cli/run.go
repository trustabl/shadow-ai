package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/compare"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/feedback"
	"github.com/trustabl/shadow-ai/internal/lastreport"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	discover "github.com/trustabl/shadow-ai/run"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

// runRule says when an unattended run uses a credential borrowed from the
// machine: under --yes or in CI, for a source named with --only or --org. It
// ends the --yes help and the CI line, so the two cannot differ. Doctor has no
// --org and keeps a rule of its own.
const runRule = "a borrowed credential is used only for a source named with --only or --org"

// discoverFlags are the flags of the root command, which runs the discovery.
type discoverFlags struct {
	src        sourceFlags
	out        string
	format     string
	schema     int
	repos      []string
	orgs       []string
	noEndpoint bool
	noAnalyze  bool
	push       string
	collector  string
	failOn     string
	base       string
	baseSet    bool // --base was given, even when empty
	newOnly    bool
	noCompare  bool
}

func addDiscoverFlags(cmd *cobra.Command, f *discoverFlags) {
	fl := cmd.Flags()
	fl.StringVar(&f.out, "out", report.DefaultDir, "write the report files to folder `DIR`")
	fl.StringVar(&f.format, "format", "json,sarif,html", "report files to write, as a comma list of `FORMATS`: json, sarif, html")
	fl.IntVar(&f.schema, "schema", 2, "JSON schema version `N` to write, 1 or 2")
	fl.StringArrayVar(&f.repos, "repo", nil, "scan the local repo at `PATH` (repeatable; default: the current folder when it is in a git work tree)")
	fl.StringArrayVar(&f.orgs, "org", nil, "scan every repo of an organization, as `PROVIDER:NAME` such as github:acme (repeatable)")
	addSourceFlags(cmd, &f.src)
	// In a run, --org names its code host as --only does.
	fl.Lookup("yes").Usage = "no prompts; " + runRule
	fl.BoolVar(&f.noEndpoint, "no-endpoint", false, "do not scan this machine")
	fl.BoolVar(&f.noAnalyze, "no-analyze", false, "do not run the Analyzer; repos are then reported as candidates")
	fl.StringVar(&f.push, "push", "", "send the report to the Trustabl Console at `URL` (token in "+report.TokenVariable+")")
	fl.StringVar(&f.collector, "collector", "discover", "collector `NAME` to put in the report and push under")
	fl.Bool(pseudonymFlag, false, pseudonymUsage)
	fl.StringVar(&f.failOn, "fail-on", "", "exit 4 when an agent scores at or above `BAND`: high or medium; the score leaves out the time an agent has gone without governance")
	fl.StringVar(&f.base, "base", "", "with --fail-on, count only agents in local repos that are new or changed since `REF`")
	fl.BoolVar(&f.newOnly, "new-only", false, "with --fail-on, count only agents that no earlier run with this state folder saw; with --base too, --base decides for the local repos")
	fl.BoolVar(&f.noCompare, "no-compare", false, "do not say what is new, changed or gone, keep nothing that a later run could compare with, and delete what earlier runs kept for that")
}

// leftOut says why a flag leaves a built-in scan out of the run, or is empty when
// the scan runs.
func (f *discoverFlags) leftOut(scan string) string {
	if f.noEndpoint && scan == endpointID {
		return "left out with --no-endpoint"
	}
	return f.src.scanLeftOut(scan)
}

// runDiscovery is the whole run: it checks the flags, detects the sources,
// reads them, writes the report and sends it. With --pseudonymize, the report
// that leaves the run is the one n gives; the state keeps the real one's ids.
func runDiscovery(cmd *cobra.Command, f *discoverFlags, now func() time.Time, d deps, n *names) error {
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()

	// 1. Every flag, before anything is read or written.
	formats, err := report.ParseFormats(f.format)
	if err != nil {
		return usageError("--format: %v", err)
	}
	if f.schema != 1 && f.schema != 2 {
		return usageError("--schema must be 1 or 2")
	}
	if err := checkCollector(f.collector); err != nil {
		return err
	}
	orgs, orgIDs, err := parseOrgs(f.orgs)
	if err != nil {
		return err
	}
	for _, p := range f.repos {
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			return usageError("--repo %s is not a folder", p)
		}
	}
	if f.failOn != "" && f.failOn != "high" && f.failOn != "medium" {
		return usageError("--fail-on must be high or medium")
	}
	f.baseSet = cmd.Flags().Changed("base")
	if f.baseSet && f.failOn == "" {
		return usageError("--base needs --fail-on")
	}
	switch {
	case f.newOnly && f.failOn == "":
		return usageError("--new-only needs --fail-on")
	case f.newOnly && f.noCompare:
		return usageError("--new-only needs what the last run saw, and --no-compare keeps nothing")
	}
	local := localRepoInputs(f, d)
	if f.leftOut(code.ConnectorID) != "" {
		if f.baseSet {
			return usageError("--base needs the code scan, which --only or --skip leaves out")
		}
		local = nil
	}
	var commits []string
	if f.baseSet {
		if len(local) == 0 {
			return usageError("--base needs a local repo: run in a git work tree or pass --repo")
		}
		for _, in := range local {
			commit, err := discover.ResolveBase(cmd.Context(), in.Path, f.base)
			switch {
			case errors.Is(err, discover.ErrBaseMissing):
				return usageError("the base %s is not in the local clone of %s; the tool never fetches. Fetch it first, for example: git fetch origin %s",
					f.base, in.Path, f.base)
			case err != nil:
				return usageError("--base: %v", err)
			}
			commits = append(commits, commit)
		}
	}
	var target pushTarget
	if f.push != "" {
		if target, err = checkPush("--push", f.push); err != nil {
			return err
		}
		target.sleep = d.sleep
	}

	// 2. Signatures, state and detection. The HTML report says how long the
	// run took from here, on the real clock.
	runStart := time.Now()
	bundle, err := loadSignatures(cmd)
	if err != nil {
		return err
	}
	at := now()
	warnIfStale(stderr, bundle, at)
	reg, err := d.registry()
	if err != nil {
		return err
	}
	runID, err := d.runID()
	if err != nil {
		return err
	}
	st, err := openState(cmd, d)
	if err != nil {
		return err
	}
	defer st.Close()
	stateDir, err := stateFolder(cmd, d)
	if err != nil {
		return err
	}
	kept, err := loadSeen(st, stateDir, f.noCompare)
	if err != nil {
		return err
	}
	var clientOpts connector.ClientOptions
	if d.client != nil {
		clientOpts = *d.client
	}
	if n != nil {
		clientOpts.Heard = n.r.Hear
	}
	term := d.terminal(stderr)
	ring := d.keyring(!f.src.yes && term.Interactive())
	known := catalog(reg)
	n.keep(bundle, known)
	if err := n.findKey(stderr, ring, stateDir, st); err != nil {
		return err
	}
	plan, err := detect.Prepare(cmd.Context(), detect.Options{
		Registry: reg,
		Machine:  withOrgs(d.machine(), orgs),
		Keyring:  ring,
		Store:    st,
		Terminal: term,
		Yes:      f.src.yes,
		Only:     f.src.only,
		Skip:     f.src.skip,
		Named:    append(slices.Clone(f.src.only), orgIDs...),
		Builtin:  scanIDs,
		Hosts:    d.hosts,
		Client:   connector.NewClient(clientOpts),
	})
	if err != nil {
		return err
	}
	if plan.CI != "" {
		// On stdout, with the summary's own warnings. It names the variable,
		// never its value.
		fmt.Fprintf(stdout, "CI detected (%s). No prompts; %s.\n", plan.CI, runRule)
	}
	if err := st.Save(); err != nil {
		fmt.Fprintf(stderr, "warning: the state could not be saved: %v\n", err)
	}

	// 3. The run.
	opts := discover.Options{
		Now: at, RunID: runID, Collector: f.collector, ToolVersion: toolVersion(),
		Bundle: bundle, State: st, Catalog: known,
		Jobs: plan.Jobs(), Skips: planSkips(plan),
		Client: clientOpts, Endpoints: d.endpoints, Hosts: d.hosts,
		MachineDeadline: d.machineDeadline, MachineClock: d.machineClock,
		NoAnalyze: f.noAnalyze, AnalyzerPath: d.analyzer,
		ForGate: f.failOn != "", Repos: local, Interactive: plan.Interactive,
	}
	if f.leftOut(endpointID) == "" {
		env, err := d.endpoint()
		if err != nil {
			opts.MachineErr = err
		} else {
			opts.Machine = &env
			n.learnEnv(env)
		}
	}
	res, err := discover.Discover(cmd.Context(), opts)
	if err != nil {
		return err
	}
	// What an earlier run saw is kept with the real names, so it is compared before
	// any is replaced.
	var unseen map[string]compare.Unseen
	var next *compare.Set
	if f.noCompare {
		res.Report.Changes = &schema.Changes{Status: schema.ChangesOff}
	} else {
		res.Report.Changes, unseen, next = compare.Compare(kept, res.Seen)
	}
	// The run joined and scored with the real names. From here on, everything
	// that is written, printed or sent comes from final.
	n.learnRun(res)
	final := n.report(res.Report)

	// What each pass sent is kept for the feedback command.
	version := toolVersion()
	warned := false
	for _, pass := range res.Passes {
		if pass.Interactions == nil {
			continue
		}
		if err := feedback.Save(stateDir, feedback.FromResult(pass, version, at)); err != nil && !warned {
			warned = true
			fmt.Fprintf(stderr, "warning: feedback for %s could not be saved\n", pass.ID)
		}
	}

	// The gate is worked out before anything is written, so a base that cannot
	// be read leaves no files behind.
	var met []schema.Agent
	var scope report.GateScope
	if f.failOn != "" {
		counted, err := gateCounted(cmd, f, res, unseen, commits, discover.BaseOptions{
			Bundle: bundle, NoAnalyze: f.noAnalyze, AnalyzerPath: d.analyzer,
			Now: at, Collector: f.collector, ToolVersion: toolVersion(), RunID: runID,
		})
		if err != nil {
			return err
		}
		if met, err = report.FailOn(f.failOn, counted); err != nil {
			return err
		}
		scope = gateScope(f, res, unseen, met)
		met = n.agents(met, final)
	}

	// 4. Write, summarize and send.
	page := n.page(pageFacts{
		res: res, plan: plan, catalog: opts.Catalog, bundle: bundle, env: opts.Machine,
		took: time.Since(runStart), push: f.push, leftOut: f.leftOut, powershell: onPowerShell(d.machine()),
	}.page())
	written, err := report.Write(final, report.Options{Dir: f.out, Formats: formats, Schema: f.schema, Now: at, Page: page})
	if err != nil {
		return usageError("the report could not be written: %v", err)
	}
	// The mcp command finds the newest report by this note.
	if f.schema == 2 && slices.Contains(formats, report.FormatJSON) {
		if err := lastreport.Save(stateDir, filepath.Join(f.out, report.FileJSON)); err != nil {
			fmt.Fprintf(stderr, "warning: the mcp command will not find this report by itself, and can still answer from an older one: %v\n", err)
		}
	}
	if err := report.Summary(stdout, final, page, written, opts.Catalog); err != nil {
		return err
	}
	for _, line := range countLines(res.Passes) {
		fmt.Fprintln(stdout, line)
	}
	for _, line := range plan.NotAllowed() {
		fmt.Fprintln(stderr, "note: "+line)
	}
	for _, note := range planNotes(plan) {
		fmt.Fprintln(stderr, note)
	}
	for _, note := range passNotes(res.Passes) {
		fmt.Fprintln(stderr, note)
	}
	if len(f.repos) > 0 && f.leftOut(code.ConnectorID) != "" {
		fmt.Fprintln(stderr, noteRepoUnused)
	}
	if res.Code != nil {
		for _, note := range stderrNotes(res.Code, f.noAnalyze) {
			fmt.Fprintln(stderr, note)
		}
	}
	gateBlind := false
	if f.failOn != "" {
		if err := report.Gate(stdout, f.failOn, met, scope); err != nil {
			return err
		}
		if !codeUsed(final.Sources) {
			switch {
			case f.baseSet:
				gateBlind = true
				fmt.Fprintln(stderr, "trustabl-discover: the code scan was not read in full, so the gate cannot pass; install the Analyzer and run without --no-analyze")
			case report.ReadInFull(final.Sources):
				fmt.Fprintln(stderr, "note: the code scan was not read in full, so the gate did not judge agents in code")
			}
		}
	}
	pushFailed := false
	if f.push != "" {
		// Under the name as given: the Console knows the collector by it.
		line, err := sendReport(cmd, final, target, f.collector, at)
		if err != nil {
			pushFailed = true
			fmt.Fprintln(stderr, err)
		} else {
			fmt.Fprintln(stdout, line)
		}
		// The HTML report was written before the push ended: it now says how
		// the push went. Only that file is written again.
		if slices.Contains(formats, report.FormatHTML) && page.Push != nil {
			page.Push.Outcome = report.PushSent
			if pushFailed {
				page.Push.Outcome = report.PushFailed
			}
			if _, err := report.Write(final, report.Options{Dir: f.out, Formats: []report.Format{report.FormatHTML}, Now: at, Page: page}); err != nil {
				fmt.Fprintf(stderr, "warning: the HTML report could not say how the push went: %v\n", err)
			}
		}
	}

	// 5. State, then the exit code.
	for _, s := range final.Sources {
		if s.Status == connector.StatusUsed {
			if err := st.SetLastOK(s.ID, at); err != nil {
				fmt.Fprintf(stderr, "warning: the state could not be updated: %v\n", err)
				break
			}
		}
	}
	if err := st.Save(); err != nil {
		fmt.Fprintf(stderr, "warning: the state could not be saved: %v\n", err)
	} else if next != nil {
		// The very last step. The report that tells the news is out, so a run that
		// stops before this leaves it for the next one to tell again.
		if err := saveSeen(st, next); err != nil {
			fmt.Fprintf(stderr, "warning: what this run saw could not be kept, so the next run compares with what was kept before: %v\n", err)
		}
	}
	if code := report.ExitCode(report.Outcome{
		NoneInFull: gateBlind || !report.ReadInFull(final.Sources),
		PushFailed: pushFailed,
		FailOnMet:  len(met) > 0,
	}); code != report.ExitOK {
		return &exitError{code: code}
	}
	return nil
}

// loadSeen is what earlier runs kept to compare with, nil when nothing is kept. One
// that cannot be read ends the run: it is never taken for an empty one. With off it
// is deleted unread.
func loadSeen(st *state.State, dir string, off bool) (*compare.Set, error) {
	if off {
		if err := st.DropSeen(); err != nil {
			return nil, usageError("what earlier runs saw could not be deleted: %v", err)
		}
		return nil, nil
	}
	data, err := st.LoadSeen()
	if err == nil && data == nil {
		return nil, nil
	}
	var kept *compare.Set
	if err == nil {
		if kept, err = compare.Decode(data); err != nil {
			err = fmt.Errorf("%s %w", filepath.Join(dir, state.SeenName), err)
		}
	}
	if err != nil {
		return nil, usageError("what earlier runs saw cannot be read: %v. Delete that file, or run once with --no-compare, to start over with nothing to compare with", err)
	}
	return kept, nil
}

func saveSeen(st *state.State, next *compare.Set) error {
	data, err := next.Encode()
	if err != nil {
		return err
	}
	return st.SaveSeen(data)
}

// codeUsed reports whether the code scan's entry was read in full.
func codeUsed(sources []schema.SourceEntry) bool {
	for _, s := range sources {
		if s.ID == code.ConnectorID {
			return s.Status == connector.StatusUsed
		}
	}
	return false
}

// localRepoInputs is the repos the code scan reads from this machine: the
// --repo folders, or else the current folder when it is in a git work tree.
func localRepoInputs(f *discoverFlags, d deps) []code.RepoInput {
	var out []code.RepoInput
	switch {
	case len(f.repos) > 0:
		for _, p := range f.repos {
			out = append(out, code.RepoInput{Path: p, Local: true})
		}
	case d.inWorkTree("."):
		out = []code.RepoInput{{Path: ".", Local: true}}
	}
	return out
}

// gateCounted is the agents the gate judges: every one, unless a flag says less.
// With --new-only an agent counts when no earlier run saw it. With --base, one in a
// local repo counts when something the local code scan found for it is new or
// changed since the base, and any other only by --new-only. Where the base could not
// be scanned in full, every agent of that repo counts.
func gateCounted(cmd *cobra.Command, f *discoverFlags, res *discover.Result, unseen map[string]compare.Unseen,
	commits []string, bo discover.BaseOptions) ([]schema.Agent, error) {
	var changed map[string]bool
	if f.baseSet {
		var err error
		if changed, err = changedSince(cmd, res, commits, bo); err != nil {
			return nil, err
		}
	}
	var all []schema.Agent
	for _, g := range res.Gate {
		counts := true
		if f.newOnly {
			_, counts = unseen[g.Agent.ID]
		}
		if f.baseSet && (len(g.Anchors) > 0 || !f.newOnly) {
			counts = slices.ContainsFunc(g.Anchors, func(a string) bool { return changed[a] })
		}
		if counts {
			all = append(all, g.Agent)
		}
	}
	return all, nil
}

// gateScope is what the gate says of the agents it counted. An agent that --base
// decided on needs no word on whether an earlier run could have seen it.
func gateScope(f *discoverFlags, res *discover.Result, unseen map[string]compare.Unseen, met []schema.Agent) report.GateScope {
	s := report.GateScope{NewOnly: f.newOnly, Base: f.baseSet, FirstRun: res.Report.Changes.Status == schema.ChangesFirstRun}
	byBase := map[string]bool{}
	for _, g := range res.Gate {
		byBase[g.Agent.ID] = f.baseSet && len(g.Anchors) > 0
	}
	for _, a := range met {
		switch {
		case byBase[a.ID]:
		case unseen[a.ID] == compare.FirstRead:
			s.FirstRead++
		case unseen[a.ID] == compare.Updated:
			s.Updated++
		}
	}
	return s
}

// changedSince is the anchors that are new or changed since the base of each local
// repo.
func changedSince(cmd *cobra.Command, res *discover.Result, commits []string, bo discover.BaseOptions) (map[string]bool, error) {
	if res.Code == nil {
		return nil, usageError("--base needs a local repo that was scanned")
	}
	for i, rr := range res.Code.Repos {
		bo.Repos = append(bo.Repos, discover.BaseRepo{
			Path: rr.Path, Name: rr.Name, Commit: commits[i], HeadAnalyzer: rr.Analyzer,
		})
	}
	shapes, incomplete, err := discover.BaseShapes(cmd.Context(), bo)
	if err != nil {
		if cmd.Context().Err() != nil {
			return nil, cmd.Context().Err()
		}
		return nil, usageError("--base: %v", err)
	}
	changed := discover.Changed(res.HeadShapes, shapes)
	for _, name := range incomplete {
		fmt.Fprintf(cmd.ErrOrStderr(), "the base of %s could not be scanned in full, so every agent there counts\n", name)
		for anchor := range res.HeadShapes {
			if strings.HasPrefix(anchor, "repo:"+name+":") || strings.HasPrefix(anchor, "part:repo:"+name+":") {
				changed[anchor] = true
			}
		}
	}
	return changed, nil
}

// parseOrgs reads every --org. It returns the names of each provider, in the
// order given, and the providers in id order.
func parseOrgs(values []string) (map[string][]string, []string, error) {
	orgs := map[string][]string{}
	for _, v := range values {
		id, name, err := repos.ParseOrg(v)
		if err != nil {
			return nil, nil, usageError("--org: %v", err)
		}
		if !slices.Contains(orgs[id], name) {
			orgs[id] = append(orgs[id], name)
		}
	}
	ids := make([]string, 0, len(orgs))
	for id := range orgs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return orgs, ids, nil
}

// withOrgs gives detection the organizations named with --org as each
// provider's orgs setting, ahead of a variable of the same name.
func withOrgs(m detect.Machine, orgs map[string][]string) detect.Machine {
	if len(orgs) == 0 {
		return m
	}
	vars := make(map[string]string, len(orgs))
	for id, names := range orgs {
		vars[detect.VarName(id, repos.OrgsSetting)] = strings.Join(names, ",")
	}
	base := m.Getenv
	m.Getenv = func(name string) (string, bool) {
		if v, ok := vars[name]; ok {
			return v, true
		}
		if base == nil {
			return "", false
		}
		return base(name)
	}
	return m
}

// countLines says how much of what each source read it could use, for the
// sources that count it.
func countLines(passes []connector.Result) []string {
	var out []string
	for _, pass := range passes {
		if pass.Output == nil || len(pass.Output.Counts) == 0 {
			continue
		}
		var parts []string
		for _, c := range pass.Output.Counts {
			parts = append(parts, fmt.Sprintf("%s %d", c.What, c.N))
		}
		out = append(out, "Read by "+pass.ID+": "+strings.Join(parts, ", "))
	}
	return out
}

// passNotes are what the sources have to say to the person at the terminal, in
// their own words: why each one that was tried could not be read, such as which role
// to use, and what one that ran could not use, such as a file. A report never holds
// them, only a code. A Problem's message is safe to show, and the runner made the
// notes of an Output safe. A source with no host to read was not tried, and its pass
// has no Interactions.
func passNotes(passes []connector.Result) []string {
	var out []string
	for _, pass := range passes {
		switch {
		case pass.Problem == nil || pass.Interactions == nil:
		case pass.Status == connector.StatusNotConnected:
			out = append(out, "note: "+pass.ID+" is not connected: "+pass.Problem.Message)
		case pass.Status == connector.StatusFailed:
			out = append(out, "note: "+pass.ID+" failed: "+pass.Problem.Message)
		}
		if pass.Output == nil {
			continue
		}
		for _, note := range pass.Output.Notes {
			out = append(out, "note: "+pass.ID+": "+note)
		}
	}
	return out
}

// planNotes say in words why the run did not try a source: one that failed
// while it was detected, and one that is not connected though somebody asked for
// it, or though it is set up here in a way its connector does not read with. A tool
// that is only installed has no note, so a run with nothing set up stays quiet. They
// say too why a source reads with a credential it found, and not with the one that
// somebody stored for it.
func planNotes(p *detect.Plan) []string {
	var out []string
	for _, s := range p.Sources {
		why := whyNot(s)
		switch s.Status {
		case detect.StatusRefused, detect.StatusFailed:
			out = append(out, "note: "+s.ID+" failed: "+why)
		case detect.StatusIncomplete, detect.StatusMissing, detect.StatusNotDetected, detect.StatusNotNamed, detect.StatusNoHosts:
			if (s.Asked || s.Unusable) && why != "" {
				out = append(out, "note: "+s.ID+" is not connected: "+why)
			}
		case detect.StatusReady:
			if s.Borrowed() && why != "" {
				out = append(out, "note: "+s.ID+": "+why)
			}
		}
	}
	return out
}

// whyNot joins the notes of a source and its Why. Neither holds a value.
func whyNot(s detect.Source) string {
	why := slices.Clone(s.Notes)
	switch {
	case s.Why == "":
	case s.Status == detect.StatusFailed:
		why = append(why, "detection failed ("+s.Why+")")
	default:
		why = append(why, s.Why)
	}
	return strings.Join(why, "; ")
}

// planSkips turns the sources detection did not connect into the entries the
// report shows for them.
func planSkips(p *detect.Plan) []discover.Skip {
	var out []discover.Skip
	for _, s := range p.Sources {
		switch s.Status {
		case detect.StatusReady:
		case detect.StatusMissing, detect.StatusIncomplete:
			out = append(out, discover.Skip{ID: s.ID, Status: connector.StatusNotConnected,
				Problem: connector.Problemf(connector.CodeNotConnected, "no credential or setting is set for this source")})
		case detect.StatusNotAllowed:
			out = append(out, discover.Skip{ID: s.ID, Status: connector.StatusNotConnected,
				Problem: connector.Problemf(connector.CodeNotConnected, "this source was given a credential it does not use")})
		case detect.StatusRefused:
			out = append(out, discover.Skip{ID: s.ID, Status: connector.StatusFailed,
				Problem: connector.Problemf(connector.CodeCredentialRefused, "the provider refused the credential")})
		case detect.StatusFailed:
			out = append(out, discover.Skip{ID: s.ID, Status: connector.StatusFailed,
				Problem: connector.Problemf(connector.CodeProviderError, "detection failed")})
		default: // not detected, left out, not named, no hosts
			skip := discover.Skip{ID: s.ID, Status: "skipped"}
			if s.Status == detect.StatusNoHosts && s.Asked {
				skip.Status = connector.StatusNotConnected
				skip.Problem = connector.Problemf(connector.CodeNotConnected, "no host is set for this source")
			}
			out = append(out, skip)
		}
	}
	return out
}
