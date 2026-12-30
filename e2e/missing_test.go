package e2e

import (
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report/pushtest"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// These tests are the places where a source that could not be read must not
// make the report read clean (the design's "missing data never reads as
// clean"). Each column has three states: found, looked and found nothing, and
// not checked; a score with an unchecked factor is shown as "at least".

// pick returns the fixture org's jobs for the connectors named, with their
// own copies of settings and credential: a run clears the credential of every
// job it ran, so a job is given to one run only.
func pick(fake *fakeorg.Org, ids ...string) []connector.Job {
	var out []connector.Job
	for _, j := range fake.Jobs {
		if slices.Contains(ids, j.Connector.Info().ID) {
			j.Settings = maps.Clone(j.Settings)
			j.Credential = maps.Clone(j.Credential)
			out = append(out, j)
		}
	}
	return out
}

// revoked is the jobs with every credential value replaced, as when an
// administrator has revoked the token the tool holds.
func revoked(jobs []connector.Job) []connector.Job {
	for i := range jobs {
		for k := range jobs[i].Credential {
			jobs[i].Credential[k] = "revoked-credential-0001"
		}
	}
	return jobs
}

// base is a run at the bundle's day plus three days, with the fixture org
// started but no job, machine or repo chosen yet.
func base(t *testing.T) (org, *fakeorg.Org) {
	t.Helper()
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	fake := fakeorg.Start(t, now)
	return org{now: now, bundle: b, endpoints: fake.Endpoints, hosts: fake.Hosts, client: fake.Client, vendors: fake.Vendors}, fake
}

func sourceOf(r *schema.Report, id string) schema.SourceEntry {
	for _, s := range r.Sources {
		if s.ID == id {
			return s
		}
	}
	return schema.SourceEntry{}
}

func agentNamed(t *testing.T, r *schema.Report, name string) schema.Agent {
	t.Helper()
	for _, a := range r.Agents {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("no agent named %q", name)
	return schema.Agent{}
}

func points(a schema.Agent, factor string) (int, bool) {
	for _, f := range a.Factors {
		if f.Factor == factor {
			return f.Points, true
		}
	}
	return 0, false
}

func notCovered(r *schema.Report) []string {
	if r.NotCovered == nil {
		return nil
	}
	return *r.NotCovered
}

// An agent that only Fleet saw: touches, access, risks, owner and stage are
// not checked, owner and stage still score as unknown, and the score is a
// floor ("at least N").
func TestMissing_AgentSeenByOneSource(t *testing.T) {
	o, fake := base(t)
	o.jobs = pick(fake, "fleet")
	out := discover(t, o)
	if out.exit != 0 {
		t.Errorf("exit %d, want 0: Fleet was read in full", out.exit)
	}
	if len(out.report.Agents) == 0 {
		t.Fatal("Fleet found no agent")
	}
	for _, a := range out.report.Agents {
		for _, col := range []string{"touches", "risks", "owner", "stage",
			risk.FactorPrivileged, risk.FactorSensitiveReach, risk.FactorActiveRisk} {
			if !slices.Contains(a.NotChecked, col) {
				t.Errorf("%s: %s is not marked not checked (not_checked %v)", a.Name, col, a.NotChecked)
			}
		}
		if !a.ScorePartial {
			t.Errorf("%s: the score is not marked partial", a.Name)
		}
		if a.Owner != nil || a.Unowned || a.Stage != "" || a.Control != nil || len(a.Touches) > 0 || len(a.Risks) > 0 {
			t.Errorf("%s: a column reads as checked: owner %v unowned %v stage %q control %v touches %v risks %v",
				a.Name, a.Owner, a.Unowned, a.Stage, a.Control, a.Touches, a.Risks)
		}
		for _, f := range []string{risk.FactorNoOwner, risk.FactorNoContract} {
			if p, _ := points(a, f); p == 0 {
				t.Errorf("%s: %s scores nothing; an unknown owner or control still counts", a.Name, f)
			}
		}
		for _, f := range []string{risk.FactorPrivileged, risk.FactorSensitiveReach, risk.FactorActiveRisk} {
			if p, _ := points(a, f); p != 0 {
				t.Errorf("%s: unchecked %s scores %d", a.Name, f, p)
			}
		}
	}
	if !strings.Contains(out.summary, `Scores shown as "at least"`) {
		t.Errorf("the summary does not show the scores as floors:\n%s", out.summary)
	}
	var doc struct {
		Agents []struct {
			Name         string `json:"name"`
			ScorePartial bool   `json:"score_partial"`
		} `json:"agents"`
	}
	decodeWritten(t, out.written, ".json", &doc)
	for _, a := range doc.Agents {
		if !a.ScorePartial {
			t.Errorf("report.json: %s has no score_partial", a.Name)
		}
	}
}

// An Analyzer older than its rule pack skips the rules it cannot read, so
// the code scan is partly read. The run says why on stderr, and what to do.
func TestMissing_AnalyzerOlderThanItsRules(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(home, "testdata", "analyzer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var scan map[string]any
	if err := json.Unmarshal(raw, &scan); err != nil {
		t.Fatal(err)
	}
	// What Analyzer 0.1.17 writes over a pack of rule schema 60.
	scan["rules_skipped"] = []string{"ADK-022", "OAI-201"}
	scan["rules_schema_newer"] = true
	scan["rules_schema_version"] = 60
	b, err := json.Marshal(scan)
	if err != nil {
		t.Fatal(err)
	}
	o, _ := base(t)
	dir := copyRepo(t)
	setAnalyzer(t, dir, b)
	o.repos, o.analyzer = []string{dir}, useFakeAnalyzer(t)
	out := discover(t, o)

	if e := sourceOf(out.report, code.ConnectorID); e.Status != connector.StatusPartial ||
		!slices.Contains(e.Gaps, code.GapAnalyzerRulesSkipped) {
		t.Errorf("code source %+v, want partial with %s", e, code.GapAnalyzerRulesSkipped)
	}
	const note = "note: the Analyzer is older than its rule pack, so it skipped the rules it cannot read " +
		"and finding counts may be low; update the Analyzer (trustabl), then scan again.\n"
	if n := strings.Count(out.stderr, note); n != 1 {
		t.Errorf("stderr has the note %d times, want once:\n%s", n, out.stderr)
	}
}

// In this build only the Analyzer's findings can be checked. An agent with a
// finding has it as a risk; an agent with none still has its other risk
// signals unchecked, so its score is a floor. With no Analyzer the repo is
// only a candidate: no agent comes from it, and the run reads as partial.
func TestMissing_RisksOnlyFromTheAnalyzer(t *testing.T) {
	t.Run("with the Analyzer", func(t *testing.T) {
		o, _ := base(t)
		o.repos = []string{copyRepo(t)}
		o.analyzer = useFakeAnalyzer(t)
		out := discover(t, o)

		support := agentNamed(t, out.report, "support_agent")
		if len(support.Risks) != 1 || support.Risks[0].Signal != risk.SignalFinding || support.Risks[0].Severity != risk.SeverityHigh {
			t.Errorf("support_agent risks %+v, want its one high finding", support.Risks)
		}
		if p, _ := points(support, risk.FactorActiveRisk); p == 0 {
			t.Errorf("support_agent: the finding adds no %s points", risk.FactorActiveRisk)
		}
		if slices.Contains(support.NotChecked, "risks") || slices.Contains(support.NotChecked, risk.FactorActiveRisk) {
			t.Errorf("support_agent: not_checked %v, but a finding was found", support.NotChecked)
		}
		// The code scan judges its tools and its reach: this agent has no MCP
		// server, so it reaches nothing, and its one tool is a touch.
		if slices.Contains(support.NotChecked, risk.FactorPrivileged) || slices.Contains(support.NotChecked, risk.FactorSensitiveReach) ||
			slices.Contains(support.NotChecked, "touches") {
			t.Errorf("support_agent: not_checked %v, want privileged access, reach and touches checked", support.NotChecked)
		}
		if want := []schema.Touch{{Kind: "tool", Value: "lookup_order"}}; !slices.Equal(support.Touches, want) {
			t.Errorf("support_agent touches %+v, want %+v", support.Touches, want)
		}

		triage := agentNamed(t, out.report, "triage_agent")
		if len(triage.Risks) != 0 {
			t.Errorf("triage_agent risks %+v, want none", triage.Risks)
		}
		if !slices.Contains(triage.NotChecked, risk.FactorActiveRisk) || !triage.ScorePartial {
			t.Errorf("triage_agent: not_checked %v partial %v; signals other than findings cannot be checked, so active risk is not checked",
				triage.NotChecked, triage.ScorePartial)
		}
	})
	t.Run("with no Analyzer", func(t *testing.T) {
		o, _ := base(t)
		o.repos = []string{copyRepo(t)}
		out := discover(t, o)
		if len(out.report.Agents) != 0 {
			t.Errorf("%d agents from a repo no Analyzer read", len(out.report.Agents))
		}
		if s := sourceOf(out.report, code.ConnectorID); s.Status != connector.StatusPartial {
			t.Errorf("code source %q, want partial", s.Status)
		}
		if !slices.Contains(notCovered(out.report), code.GapAnalyzerSkipped) {
			t.Errorf("not_covered %v lacks %s", notCovered(out.report), code.GapAnalyzerSkipped)
		}
		if out.exit != 5 {
			t.Errorf("exit %d, want 5: no source was read in full", out.exit)
		}
		if !strings.Contains(out.summary, "none found in what was read") {
			t.Errorf("the summary does not say the view is partial:\n%s", out.summary)
		}
	})
	t.Run("in a repo that uses an agent framework and has no agent listed", func(t *testing.T) {
		o, _ := base(t)
		o.repos = []string{unlistedRepo(t)}
		o.analyzer = useFakeAnalyzer(t)
		out := discover(t, o)
		if len(out.report.Agents) != 0 {
			t.Errorf("%d agents, want none: the Analyzer listed none", len(out.report.Agents))
		}
		if want := "Repos that may hold agents not listed here: 1 (github.com/acme/desk)"; !strings.Contains(out.summary, want) {
			t.Errorf("the summary lacks %q:\n%s", want, out.summary)
		}
	})
}

// A run that read no source in full exits 5, a failed push exits 6, and 5
// comes before 6. The report is written in every case.
func TestMissing_ExitCodes(t *testing.T) {
	gone := unreachable(t)
	cases := []struct {
		name       string
		setup      func(t *testing.T, o *org, fake *fakeorg.Org, console *pushtest.Server)
		exit       int
		pushStatus int // the failed push's last status; -1 for a push that succeeded or none
	}{
		{"one source read in full", func(t *testing.T, o *org, fake *fakeorg.Org, _ *pushtest.Server) {
			o.jobs = pick(fake, "fleet")
		}, 0, -1},
		{"only a partial read", func(t *testing.T, o *org, fake *fakeorg.Org, _ *pushtest.Server) {
			o.jobs = pick(fake, "agent-365")
		}, 5, -1},
		{"every source failed", func(t *testing.T, o *org, fake *fakeorg.Org, _ *pushtest.Server) {
			o.jobs = revoked(pick(fake, "fleet", "okta"))
			o.machine = noHome(t)
		}, 5, -1},
		{"the Console refused the push", func(t *testing.T, o *org, fake *fakeorg.Org, console *pushtest.Server) {
			o.jobs = pick(fake, "fleet")
			o.push, o.token = console.URL, "not-the-collector-token"
		}, 6, 401},
		{"the Console could not be reached", func(t *testing.T, o *org, fake *fakeorg.Org, _ *pushtest.Server) {
			o.jobs = pick(fake, "fleet")
			o.push, o.token = gone, collectorToken
		}, 6, 0},
		{"nothing read and the push refused", func(t *testing.T, o *org, fake *fakeorg.Org, console *pushtest.Server) {
			o.jobs = revoked(pick(fake, "fleet"))
			o.push, o.token = console.URL, "not-the-collector-token"
		}, 5, 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, fake := base(t)
			console := pushtest.New(t, pushtest.Options{
				Tokens: map[string]string{runCollector: collectorToken},
				Now:    func() time.Time { return o.now },
			})
			tc.setup(t, &o, fake, console)
			out := discover(t, o)
			if out.exit != tc.exit {
				t.Errorf("exit %d, want %d\n%s", out.exit, tc.exit, out.summary)
			}
			if len(out.written.Paths) != 3 {
				t.Errorf("written %v, want the JSON, SARIF and HTML files", out.written.Paths)
			}
			accepted := strings.Contains(out.stdout, "The Console accepted the report")
			asked := console.Requests()
			switch {
			case tc.pushStatus < 0 && o.push != "" && !accepted:
				t.Errorf("the push did not succeed:\n%s", out.stderr)
			case tc.pushStatus >= 0 && accepted:
				t.Errorf("the run says the Console accepted a push that failed")
			case tc.pushStatus > 0 && (len(asked) == 0 || asked[len(asked)-1].Status != tc.pushStatus):
				t.Errorf("the Console's last answer %v, want status %d", asked, tc.pushStatus)
			case tc.pushStatus == 0 && len(asked) != 0:
				t.Errorf("the Console, which is gone, got %d requests", len(asked))
			}
			if tc.pushStatus >= 0 && strings.TrimSpace(out.stderr) == "" {
				t.Errorf("a failed push says nothing on stderr")
			}
			if tc.exit == 5 && !strings.Contains(out.summary, "Partial view") {
				t.Errorf("the summary does not say the view is partial:\n%s", out.summary)
			}
		})
	}
}

// unreachable returns an http address where no Console answers. A listener
// holds the port for the whole test and closes every connection it accepts,
// so no other test's server can take the port and answer in its place.
func unreachable(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

// An agent a failed source saw last time is not carried over into the report,
// and it is not called gone. The state keeps each agent's first seen, and each
// source says when it was last read in full.
func TestMissing_StateBetweenRuns(t *testing.T) {
	o, fake := base(t)
	first := o.now

	o.stateDir = t.TempDir()
	o.jobs = pick(fake, "fleet")
	o.machine = machineAt(t, hostname)
	run1 := discover(t, o)
	if run1.exit != 0 || sourceOf(run1.report, "fleet").Status != connector.StatusUsed {
		t.Fatalf("first run: exit %d, fleet %q", run1.exit, sourceOf(run1.report, "fleet").Status)
	}

	// Eight days on, the Fleet token has been revoked.
	later := first.AddDate(0, 0, 8)
	o.now = later
	o.jobs = revoked(pick(fake, "fleet"))
	o.machine = machineAt(t, hostname)
	run2 := discover(t, o)

	if run2.exit != 0 {
		t.Errorf("second run exit %d, want 0: this machine was read in full", run2.exit)
	}
	fleet := sourceOf(run2.report, "fleet")
	if fleet.Status != connector.StatusFailed || fleet.LastOK != first.Format(time.RFC3339) {
		t.Errorf("fleet: status %q last_ok %q, want failed, last read in full at %s", fleet.Status, fleet.LastOK, first.Format(time.RFC3339))
	}
	if ep := sourceOf(run2.report, "endpoint"); ep.LastOK != later.Format(time.RFC3339) {
		t.Errorf("endpoint last_ok %q, want %s", ep.LastOK, later.Format(time.RFC3339))
	}
	if !strings.Contains(run2.summary, "fleet") {
		t.Errorf("the summary does not name the failed source:\n%s", run2.summary)
	}
	wantChanges(t, run2.report, nil, nil, nil)
	if c := run2.report.Changes; !slices.ContainsFunc(c.NotChecked, func(n schema.NotCompared) bool {
		return n.Source == "fleet" && n.Why == schema.WhyFailed && n.Agents > 0
	}) {
		t.Errorf("the report does not say that fleet's agents were not checked: %+v", c.NotChecked)
	}

	// The same agent keeps its id, and its time ungoverned counts from the
	// first run, not from this one.
	was, now := agentNamed(t, run1.report, "Codex"), agentNamed(t, run2.report, "Codex")
	if was.ID != now.ID {
		t.Errorf("Codex id %s, then %s", was.ID, now.ID)
	}
	fresh := o
	fresh.stateDir = ""
	fresh.jobs = nil
	fresh.machine = machineAt(t, hostname)
	alone := agentNamed(t, discover(t, fresh).report, "Codex")
	kept, _ := points(now, risk.FactorTimeUngoverned)
	unkept, _ := points(alone, risk.FactorTimeUngoverned)
	if kept <= unkept {
		t.Errorf("%s with the state %d, without %d: the first seen was not kept", risk.FactorTimeUngoverned, kept, unkept)
	}
}

// Past 120 days the detection data is stale: the summary warns, and
// signatures_stale is named in not_covered. At 120 days it is not yet.
func TestMissing_OldDetectionData(t *testing.T) {
	for _, tc := range []struct {
		days  int
		stale bool
	}{{120, false}, {121, true}} {
		o, _ := base(t)
		o.now = bundleDay(t, o.bundle).AddDate(0, 0, tc.days)
		o.machine = machineAt(t, hostname)
		out := discover(t, o)
		age := "Detection data: " + o.bundle.Version + ", " + strconv.Itoa(tc.days) + " days old."
		if !strings.Contains(out.summary, age) {
			t.Errorf("%d days: the summary does not give the age (%q):\n%s", tc.days, age, out.summary)
		}
		warned := strings.Contains(out.summary, "Warning: the detection data is")
		named := slices.Contains(notCovered(out.report), schema.GapSignaturesStale)
		if warned != tc.stale || named != tc.stale {
			t.Errorf("%d days: warned %v, signatures_stale named %v; want %v", tc.days, warned, named, tc.stale)
		}
	}
}

// A machine scan that runs out of time is partial and says so; a machine
// with no home it can read is a failed source, never an empty machine.
func TestMissing_MachineScan(t *testing.T) {
	t.Run("out of time", func(t *testing.T) {
		o, _ := base(t)
		o.machine = machineAt(t, hostname)
		// The scan's clock moves an hour at each reading, so its limit has
		// passed by the first check, on any system and however late its
		// timers fire.
		o.deadline = time.Minute
		o.machineClock = steps(o.now)
		out := discover(t, o)
		ep := sourceOf(out.report, "endpoint")
		if ep.Status != connector.StatusPartial || !slices.Contains(notCovered(out.report), schema.GapScanDeadline) {
			t.Errorf("endpoint %q, not_covered %v; want partial with %s", ep.Status, notCovered(out.report), schema.GapScanDeadline)
		}
		if out.exit != 5 {
			t.Errorf("exit %d, want 5", out.exit)
		}
	})
	t.Run("no readable home", func(t *testing.T) {
		o, _ := base(t)
		o.machine = noHome(t)
		out := discover(t, o)
		ep := sourceOf(out.report, "endpoint")
		if ep.Status != connector.StatusFailed || ep.Problem != connector.CodeMissingPermission {
			t.Errorf("endpoint %+v, want failed for a missing permission", ep)
		}
		if out.exit != 5 || len(out.report.Agents) != 0 {
			t.Errorf("exit %d with %d agents, want 5 with none", out.exit, len(out.report.Agents))
		}
		if !strings.Contains(out.summary, "Partial view") || !strings.Contains(out.summary, "Sources failed: endpoint") {
			t.Errorf("the summary does not say the machine could not be read:\n%s", out.summary)
		}
	})
	t.Run("managed settings denied", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("a denied read is made with file modes")
		}
		if os.Geteuid() == 0 {
			t.Skip("root reads everything")
		}
		o, _ := base(t)
		m := machineAt(t, hostname)
		m.Root = copyTree(t, m.Root)
		managed := filepath.Join(m.Root, "Library", "Managed Preferences")
		if err := os.Chmod(managed, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(managed, 0o755) })
		o.machine = m
		out := discover(t, o)
		if !slices.Contains(notCovered(out.report), schema.GapReadDenied("managed")) {
			t.Errorf("not_covered %v lacks %s", notCovered(out.report), schema.GapReadDenied("managed"))
		}
		if ep := sourceOf(out.report, "endpoint"); ep.Status != connector.StatusPartial {
			t.Errorf("endpoint %q, want partial", ep.Status)
		}
		claude := agentNamed(t, out.report, "Claude Code")
		if !slices.Contains(claude.NotChecked, "stage") || claude.Stage != "" || claude.Control != nil {
			t.Errorf("Claude Code: stage %q control %v not_checked %v; its managed settings were not read, so its stage is not checked",
				claude.Stage, claude.Control, claude.NotChecked)
		}
	})
}

// Server-managed policy the machine cannot see is "not visible", never "none":
// an agent with no local control names server_managed_policy as not checked.
func TestMissing_ServerManagedPolicy(t *testing.T) {
	o, _ := base(t)
	o.machine = machineAt(t, hostname)
	out := discover(t, o)
	codex := agentNamed(t, out.report, "Codex")
	if !slices.Contains(codex.NotChecked, "server_managed_policy") || codex.Control != nil {
		t.Errorf("Codex: control %v not_checked %v; want server_managed_policy not checked", codex.Control, codex.NotChecked)
	}
	claude := agentNamed(t, out.report, "Claude Code")
	if claude.Control == nil || slices.Contains(claude.NotChecked, "server_managed_policy") {
		t.Errorf("Claude Code: control %v not_checked %v; its managed hooks are a control", claude.Control, claude.NotChecked)
	}
	// Nothing reads the controls of an MCP server, so its stage is unknown.
	mcp := agentNamed(t, out.report, "GitHub MCP server")
	if !slices.Contains(mcp.NotChecked, "stage") || mcp.Stage != "" || mcp.Control != nil {
		t.Errorf("GitHub MCP server: stage %q control %v not_checked %v; want its stage not checked", mcp.Stage, mcp.Control, mcp.NotChecked)
	}
}

// noHome is a macOS machine with no home on it at all.
func noHome(t *testing.T) *endpoint.Env {
	t.Helper()
	m := machineAt(t, hostname)
	m.Root = t.TempDir()
	return m
}
