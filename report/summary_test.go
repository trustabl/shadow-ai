package report

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

const wantSummary = `Partial view: 1 of 3 sources read in full.
Detection data: 2026-11-30, 15 days old.
Agents: 4 (High 1, Medium 1, Low 1)
  Scores shown as "at least" (some factors not checked): Medium 1
  Low confidence, no id: 1
Not checked: owner 1, risks 1, touches 1
Owners: 1 unowned, 1 not checked, 1 suggested only
Sources used: code
Sources partly read: endpoint
Sources failed: okta (credential_refused)
Sources not connected: entra
Untested, use at your own risk: endpoint, okta (never run against a real account)
Owner is blank or only suggested for 3 of 4 agents. Fix: endpoint (partly read).
Touches is blank for 2 of 4 agents. Fix: endpoint (partly read).
Report: out/report.json
Report: out/report.sarif
Warning: the report folder is inside a git work tree. The report names people and devices: keep it out of commits.
`

func summaryOf(t *testing.T, r *schema.Report, out Written) string {
	t.Helper()
	return summaryWith(t, r, Page{}, out)
}

func summaryWith(t *testing.T, r *schema.Report, page Page, out Written) string {
	t.Helper()
	var b bytes.Buffer
	if err := Summary(&b, r, page, out, sampleCatalog()); err != nil {
		t.Fatalf("Summary: %v", err)
	}
	return b.String()
}

func TestSummary_Sample(t *testing.T) {
	r := Finish(sampleReport(), sampleCatalog())
	got := summaryOf(t, r, Written{Paths: []string{"out/report.json", "out/report.sarif"}, InWorkTree: true})
	if got != wantSummary {
		t.Errorf("summary differs.\n--- got ---\n%s--- want ---\n%s", got, wantSummary)
	}
}

func TestSummary_Pseudonymized(t *testing.T) {
	r := sampleReport()
	r.Run = &schema.Run{ID: strings.Repeat("ab", 16), Part: 1, Parts: 1, Pseudonymized: true}
	got := summaryOf(t, r, Written{Paths: []string{"out/report.json"}, InWorkTree: true})
	if !strings.Contains(got, "Pseudonymized: the names of people, accounts and machines in the report are stand-ins.\n") {
		t.Errorf("the summary does not say so:\n%s", got)
	}
	if strings.Contains(got, "names people") || !strings.Contains(got, "keep it out of commits") {
		t.Errorf("the warning is wrong for a pseudonymized report:\n%s", got)
	}
}

func TestSummary_AllRead(t *testing.T) {
	r := sampleReport()
	for i := range r.Sources {
		r.Sources[i].Status = "used"
	}
	if got := summaryOf(t, r, Written{}); strings.Contains(got, "Partial view") {
		t.Errorf("all sources read, but got:\n%s", got)
	}
}

func TestSummary_NoFullDiskAccess(t *testing.T) {
	r := sampleReport()
	if got := summaryOf(t, r, Written{}); strings.Contains(got, "Full Disk Access") {
		t.Errorf("nothing was kept from the scan, but got:\n%s", got)
	}
	r.Sources[0].Gaps = []string{schema.GapNoFullDiskAccess, schema.GapReadDenied("browser_extensions")}
	if got := summaryOf(t, r, Written{}); strings.Count(got, NoFullDiskAccess+"\n") != 1 {
		t.Errorf("the summary does not say what to do:\n%s", got)
	}
}

func TestSummary_NothingRead(t *testing.T) {
	got := summaryOf(t, &schema.Report{}, Written{})
	if !strings.HasPrefix(got, "Partial view: no source was read.\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestSummary_NoAgents(t *testing.T) {
	r := Finish(&schema.Report{}, sampleCatalog())
	got := summaryOf(t, r, Written{})
	for _, want := range []string{
		"Agents: none found in what was read.\n",
		"No agents found. To look further, scan a repo with --repo, scan this machine too, or connect: fleet (free), github (free), google-workspace.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// The two scans are part of this program, so no line says to connect them.
func TestSummary_HowToReadMore(t *testing.T) {
	var many []string
	for i := range 11 {
		many = append(many, fmt.Sprintf("s%02d", i))
	}
	for _, c := range []struct {
		column     string
		agents     int
		connectors []string
		want       string
	}{
		{"found", 0, []string{"code"}, "No agents found. To look further, scan a repo with --repo.\n"},
		{"found", 0, []string{"code", "endpoint"}, "No agents found. To look further, scan a repo with --repo or scan this machine too.\n"},
		{"found", 0, []string{"code", "okta"}, "No agents found. To look further, scan a repo with --repo, or connect: okta.\n"},
		{"found", 0, []string{"fleet", "okta"}, "No agents found. To look further, connect: fleet (free), okta.\n"},
		{"found", 0, many, "No agents found. To look further, connect: s00, s01, s02, s03, s04, s05, s06, s07 and 3 more (trustabl-discover sources lists them).\n"},
		{"owner", 2, []string{"code", "github"}, "Owner is blank for 2 of 4 agents. Scan their repos with --repo, or connect: github (free).\n"},
		{"found", 2, []string{"endpoint"}, "Found is blank for 2 of 4 agents. Run \"trustabl-discover endpoint\" on their machines, for a report of each.\n"},
		{"owner", 2, []string{"okta"}, "Owner is blank for 2 of 4 agents. Connect: okta.\n"},
	} {
		r := &schema.Report{Recommendations: []schema.Recommendation{{Column: c.column, Agents: c.agents, Connectors: c.connectors}}}
		if c.agents > 0 {
			r.Agents = blankOwners(4, 0).Agents
		}
		if got := summaryOf(t, r, Written{}); !strings.Contains(got, "\n"+c.want) {
			t.Errorf("%v: missing %q in:\n%s", c.connectors, c.want, got)
		}
	}
}

// A lead from a repo is a repo that may hold agents. Any other lead is a person's app.
func TestSummary_ReposThatMayHoldAgents(t *testing.T) {
	r := &schema.Report{Observations: []schema.Observation{{Kind: schema.KindLead, Source: "device:ws-0142"}}}
	if got := summaryOf(t, r, Written{}); strings.Contains(got, "may hold agents") {
		t.Errorf("an app is taken for a repo:\n%s", got)
	}
	for _, name := range []string{"d", "a", "c", "b", "a"} {
		r.Observations = append(r.Observations, schema.Observation{Kind: schema.KindLead, Source: "repo:github.com/acme/" + name})
	}
	want := "Repos that may hold agents not listed here: 4 (github.com/acme/a, github.com/acme/b, github.com/acme/c and 1 more)\n"
	if got := summaryOf(t, r, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
}

// An app that another source lists as an agent is listed.
func TestSummary_AppsThatMayBeAgents(t *testing.T) {
	page := Page{Apps: []PageApp{{Name: "ChatGPT desktop app", Listed: true}}}
	if got := summaryWith(t, &schema.Report{}, page, Written{}); strings.Contains(got, "may be agents") {
		t.Errorf("an app that is listed is named:\n%s", got)
	}
	page.Apps = append(page.Apps, PageApp{Name: "Claude desktop app", Servers: []string{"crm"}}, PageApp{Name: "WorkBuddy"})
	page.Apps = append(page.Apps, PageApp{Name: "ChatGPT desktop app", Source: "fleet", Machines: 214}, PageApp{Name: "WorkBuddy", Source: "fleet", Machines: 1},
		PageApp{Name: "Claude desktop app", Source: "fleet", Machines: 3, Listed: true})
	page.Sources = map[string]PageSource{"fleet": {Name: "Fleet"}}
	want := "Apps on this machine that may be agents not listed here: 2 (Claude desktop app, WorkBuddy)\n" +
		"Apps on machines in Fleet that may be agents not listed here: 2 (ChatGPT desktop app on 214 machines, WorkBuddy on 1 machine)\n"
	if got := summaryWith(t, &schema.Report{}, page, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
}

// A server that two repos set up, or two coding agents in one, is one server.
func TestSummary_ServersThatReposSetUp(t *testing.T) {
	page := Page{Setups: []PageSetup{{Repo: "github.com/acme/shop", Client: "codex", Files: map[string]int{"settings": 1}}}}
	if got := summaryWith(t, &schema.Report{}, page, Written{}); strings.Contains(got, "MCP servers") {
		t.Errorf("a setup with no server gives a line:\n%s", got)
	}
	page.Setups = append(page.Setups, PageSetup{Repo: "github.com/acme/shop", Client: "claude", Servers: []string{"docs", "linear"}},
		PageSetup{Repo: "github.com/acme/shop", Client: "github-copilot", Servers: []string{"docs", "linear", "sentry"}})
	want := "MCP servers that repos set up for coding agents: 3 in 1 repo (docs, linear, sentry)\n"
	if got := summaryWith(t, &schema.Report{}, page, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
	page.Setups = append(page.Setups, PageSetup{Repo: "github.com/acme/desk", Client: "cursor", Servers: []string{"crm", "docs"}})
	want = "MCP servers that repos set up for coding agents: 4 in 2 repos (crm, docs, linear and 1 more)\n"
	if got := summaryWith(t, &schema.Report{}, page, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
	// Another file could not be read, so there can be more.
	page.Setups = append(page.Setups, PageSetup{Repo: "github.com/acme/desk", Client: "junie", Unread: true})
	want = "MCP servers that repos set up for coding agents: at least 4 in 2 repos (crm, docs, linear and 1 more)\n"
	if got := summaryWith(t, &schema.Report{}, page, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
}

func TestSummary_NoAgentsEveryCandidateFailed(t *testing.T) {
	r := &schema.Report{
		Sources:         []schema.SourceEntry{{ID: "a", Status: "failed"}, {ID: "b", Status: "partial"}},
		Recommendations: []schema.Recommendation{{Column: "found", Connectors: []string{"a", "b"}}},
	}
	want := "No agents found. Fix: a (failed), b (partly read).\n"
	if got := summaryOf(t, r, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
}

func TestSummary_PartialScoresPerBand(t *testing.T) {
	r := sampleReport()
	for i := range r.Agents {
		r.Agents[i].ScorePartial = false
	}
	r.Agents[0].ScorePartial = true // High
	r.Agents[2].ScorePartial = true // Low
	want := "  Scores shown as \"at least\" (some factors not checked): High 1, Low 1\n"
	if got := summaryOf(t, r, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing %q in:\n%s", want, got)
	}
}

func TestSummary_UnknownSourceStatus(t *testing.T) {
	r := sampleReport()
	r.Sources = append(r.Sources, schema.SourceEntry{ID: "odd", Status: "weird"})
	got := summaryOf(t, r, Written{})
	if !strings.Contains(got, "Sources failed: odd, okta (credential_refused)\n") {
		t.Errorf("unknown status not in the failed line:\n%s", got)
	}
	if !strings.Contains(got, "Partial view: 1 of 4 sources read in full.\n") {
		t.Errorf("unknown status not in the count:\n%s", got)
	}
}

// With no suggested owner in the report, the hint speaks of blank ones alone.
func TestSummary_OwnersBlank(t *testing.T) {
	r := sampleReport()
	for i := range r.Agents {
		if r.Agents[i].Owner != nil {
			r.Agents[i].Owner, r.Agents[i].NotChecked = nil, append(r.Agents[i].NotChecked, "owner")
		}
	}
	r.Recommendations = Recommend(r, sampleCatalog())
	if got := summaryOf(t, r, Written{}); !strings.Contains(got, "\nOwner is blank for 3 of 4 agents.") {
		t.Errorf("got:\n%s", got)
	}
}

func TestSummary_Stale(t *testing.T) {
	r := sampleReport()
	r.Tool.Signatures = "2026-08-07" // 130 days
	want := "Detection data: 2026-08-07, 130 days old.\n" +
		"Warning: the detection data is 130 days old. Load a newer bundle with --signatures FILE.\n"
	if got := summaryOf(t, r, Written{}); !strings.Contains(got, want) {
		t.Errorf("missing stale warning in:\n%s", got)
	}
}

func TestSummary_NoDate(t *testing.T) {
	r := sampleReport()
	r.Tool = nil
	if got := summaryOf(t, r, Written{}); !strings.Contains(got, "Detection data: date unknown.\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestSummary_NotScored(t *testing.T) {
	r := sampleReport()
	r.Agents[2].Band, r.Agents[2].Score = "", nil
	got := summaryOf(t, r, Written{})
	if !strings.Contains(got, "  Not scored: 1\n") || !strings.Contains(got, "Agents: 4 (") {
		t.Errorf("got:\n%s", got)
	}
}

// noControl fails when s holds a byte below 0x20 other than a newline, or 0x7f.
func noControl(t *testing.T, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if (s[i] < 0x20 && s[i] != '\n') || s[i] == 0x7f {
			t.Errorf("control byte %#x at %d in %q", s[i], i, s)
			return
		}
	}
}

func TestSummary_ControlCharacters(t *testing.T) {
	r := sampleReport()
	r.Sources[3].ID = "bad\x1b[31m\u202e\u2028"
	r.Sources[2].Problem = "x\x07y"
	got := summaryOf(t, r, Written{Paths: []string{"out/\x1b[2Jr.json"}})
	noControl(t, got)
	if !strings.Contains(got, "bad?[31m??") {
		t.Errorf("source id not cleaned in:\n%s", got)
	}

	a := sampleReport().Agents[0]
	a.Name = "evil\x07name"
	var b bytes.Buffer
	if err := Gate(&b, "high", []schema.Agent{a}, GateScope{}); err != nil {
		t.Fatal(err)
	}
	noControl(t, b.String())
	if !strings.Contains(b.String(), "evil?name") {
		t.Errorf("agent name not cleaned in:\n%s", b.String())
	}
}

func TestGate(t *testing.T) {
	r := sampleReport()
	a, b := r.Agents[0], r.Agents[1]
	a.Name, a.AgentType = "support", "code_agent"
	a.Risks = []schema.Risk{{Signal: "cve", Severity: "medium", Sources: 2}, {Signal: "finding", Severity: "high", Sources: 1}}
	var buf bytes.Buffer
	if err := Gate(&buf, "high", []schema.Agent{a, b}, GateScope{}); err != nil {
		t.Fatal(err)
	}
	want := "Gate --fail-on high: 2 agents met it.\n" +
		"Gate scores leave out the time an agent has gone without governance, so they can be lower than the report's.\n" +
		"  dsc_00000000000000a1 support (code_agent): score 72, High; top risk: finding, high\n" +
		"  dsc_00000000000000b2 Claude Code (coding_agent): score at least 45, Medium; risks not checked\n"
	if buf.String() != want {
		t.Errorf("got:\n%s--- want ---\n%s", buf.String(), want)
	}

	a.Risks = nil
	buf.Reset()
	if err := Gate(&buf, "medium", []schema.Agent{a}, GateScope{}); err != nil {
		t.Fatal(err)
	}
	want = "Gate --fail-on medium: 1 agent met it.\n" +
		"Gate scores leave out the time an agent has gone without governance, so they can be lower than the report's.\n" +
		"  dsc_00000000000000a1 support (code_agent): score 72, High; no risks found\n"
	if buf.String() != want {
		t.Errorf("got:\n%s--- want ---\n%s", buf.String(), want)
	}

	buf.Reset()
	if err := Gate(&buf, "high", nil, GateScope{}); err != nil {
		t.Fatal(err)
	}
	// The note shows also when no agent met it: an agent the report puts in
	// the band can miss it here.
	if want := "Gate --fail-on high: no agent met it.\n" +
		"Gate scores leave out the time an agent has gone without governance, so they can be lower than the report's.\n"; buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}
