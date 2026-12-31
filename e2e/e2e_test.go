package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/e2e/fakeorg"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/report/pushtest"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// hostname is the machine's name as macOS reports it. A Console that reads
// version 1 takes device names in lower case only, so the run must lower it
// before anything is sent.
const hostname = "Sams-MacBook-Pro.local"

// collectorToken is the token the stand-in Console gives the collector.
const collectorToken = "e2e-collector-token-0001"

// TestRun_FixtureOrg does one whole run over the fixture org: every connector
// that has a fake reads it, this machine is scanned, a repo is scanned with
// the Analyzer, the report is written as JSON, SARIF and HTML, and it is
// pushed to a stand-in Console in the version 1 form.
func TestRun_FixtureOrg(t *testing.T) {
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	fake := fakeorg.Start(t, now)
	console := pushtest.New(t, pushtest.Options{
		Tokens: map[string]string{runCollector: collectorToken},
		Now:    func() time.Time { return now },
	})

	out := discover(t, org{
		now: now, bundle: b,
		jobs: fake.Jobs, endpoints: fake.Endpoints, hosts: fake.Hosts, client: fake.Client, vendors: fake.Vendors,
		machine:  machineAt(t, hostname),
		repos:    []string{copyRepo(t)},
		analyzer: useFakeAnalyzer(t),
		push:     console.URL, token: collectorToken,
	})
	t.Logf("summary:\n%s", out.summary)

	if out.exit != 0 {
		t.Errorf("exit code %d, want 0", out.exit)
	}
	checkSources(t, out.report, fake, fixturePartly)
	checkAgents(t, out.report)
	if strings.Contains(out.summary, "no id") {
		t.Errorf("the summary lists agents with no id:\n%s", out.summary)
	}
	checkScoreFacts(t, out.report)
	checkAppUse(t, out.report)
	checkAgentLogs(t, out.report)
	checkNoCustomer(t, out)
	if !strings.Contains(out.summary, "Owner is blank or only suggested for 40 of 75 agents. Fix: agent-365 (partly read).") {
		t.Errorf("the summary hint does not name the one source that can fill the owner:\n%s", out.summary)
	}
	checkJSON(t, out)
	checkSARIF(t, out)
	checkHTML(t, out)
	checkPush(t, out, console)
}

// fixturePartly are the sources the fixture org reads in part, each with the
// gaps it must give. agent-365's sample keeps agents with no Entra identity and no
// owner in the registry. In opentelemetry's, one coding agent leaves out
// the names of its MCP servers and one names no person; the other gaps are what
// traces and log records never say.
var fixturePartly = map[string][]string{
	"agent-365": {"agents-without-identity", "registry-tools"},
	"opentelemetry": {opentelemetry.GapAgentParts, opentelemetry.GapNotInstrumented, opentelemetry.GapWithoutMachine, opentelemetry.GapWithoutPerson, opentelemetry.GapLogOnlyTools,
		opentelemetry.GapServerNamesOff, opentelemetry.GapServersNotNamed, opentelemetry.GapPeopleNotListed, opentelemetry.GapPeopleNotNamed, opentelemetry.GapSampledOut},
}

// checkSources: every connector with a fake was read in full, but those in
// partly, which say why they were not, and the ones with none are listed as
// skipped, never left out.
func checkSources(t *testing.T, r *schema.Report, fake *fakeorg.Org, partly map[string][]string) {
	t.Helper()
	connected := map[string]bool{}
	for _, j := range fake.Jobs {
		connected[j.Connector.Info().ID] = true
	}
	seen := map[string]schema.SourceEntry{}
	for _, s := range r.Sources {
		seen[s.ID] = s
	}
	for _, info := range catalog() {
		s, ok := seen[info.ID]
		if !ok {
			t.Errorf("%s: no sources entry", info.ID)
			continue
		}
		gaps, part := partly[info.ID]
		switch {
		case part:
			if s.Status != connector.StatusPartial || !slices.Equal(s.Gaps, gaps) {
				t.Errorf("%s: status %q gaps %v, want partial with %v", s.ID, s.Status, s.Gaps, gaps)
			}
		case connected[info.ID], info.ID == "endpoint", info.ID == code.ConnectorID:
			if s.Status != connector.StatusUsed || s.Observations == 0 || s.LastOK == "" {
				t.Errorf("%s: status %q, %d observations, last_ok %q; want used with observations", s.ID, s.Status, s.Observations, s.LastOK)
			}
		default:
			if s.Status != "skipped" {
				t.Errorf("%s: status %q, want skipped", s.ID, s.Status)
			}
		}
	}
}

// checkAgents: the run found agents from each kind of place, and the machine
// the endpoint scan read and the one Fleet lists are the same device.
func checkAgents(t *testing.T, r *schema.Report) {
	t.Helper()
	if len(r.Agents) == 0 {
		t.Fatal("no agents")
	}
	types := map[string]int{}
	for _, a := range r.Agents {
		types[a.AgentType]++
		if a.Score == nil {
			t.Errorf("%s: no score", a.ID)
		}
	}
	t.Logf("%d agents by type: %v", len(r.Agents), types)
	for _, want := range []string{"coding_agent", "code_agent", "mcp_server", "workload"} {
		if types[want] == 0 {
			t.Errorf("no agent of type %s", want)
		}
	}
	// A cluster or ECS agent is named by its own resource, the container in
	// its workload, and its image only links it to its code: each is in an
	// agent entry, never left as low confidence with no id.
	named := map[string]bool{}
	for _, a := range r.Agents {
		for _, id := range a.Observations {
			named[id] = true
		}
	}
	for _, o := range r.Observations {
		if (o.Connector == "cluster-kubernetes" || o.Connector == "cloud-ecs") && !named[o.ContentSHA256()] {
			t.Errorf("%s agent %q has no agent entry", o.Connector, o.Name)
		}
	}
	// The report is read back from disk, and every agent still names its
	// observations, whatever order its connector gave the keys in.
	if n := len(report.Unlisted(r)); n != 0 {
		t.Errorf("%d observations read back with no agent entry", n)
	}
	for _, o := range r.Observations {
		if strings.HasPrefix(o.Source, "device:") && o.Source != strings.ToLower(o.Source) {
			t.Errorf("observation %q keeps the device name in capitals: %s", o.Name, o.Source)
		}
	}
}

// checkScoreFacts: what the run derives for the agents the fixture org is
// known for. Claude Code reaches three MCP servers and may run any shell
// command; Codex has approvals and the sandbox off; the agents only Fleet
// lists were not read on a machine; a personal agent read by Okta touches its
// grant scopes. An agent built on n8n, Agentforce, Copilot Studio or an AgentCore
// gateway touches what its platform lists, and its score counts it. An agent in the
// traces touches what it was seen using.
func checkScoreFacts(t *testing.T, r *schema.Report) {
	t.Helper()
	touches := func(a schema.Agent, kind string) []string {
		var out []string
		for _, x := range a.Touches {
			if x.Kind == kind {
				out = append(out, x.Value)
			}
		}
		return out
	}
	has := slices.Contains[[]string]

	claude := agentNamed(t, r, "Claude Code")
	if got := touches(claude, "mcp_server"); strings.Join(got, ",") != "docs,github,wiki" {
		t.Errorf("Claude Code mcp_server touches %v, want docs, github, wiki", got)
	}
	if p, _ := points(claude, risk.FactorPrivileged); p != 20 {
		t.Errorf("Claude Code privileged_access scores %d, want 20", p)
	}
	if p, _ := points(claude, risk.FactorSensitiveReach); p != 20 {
		t.Errorf("Claude Code sensitive_reach scores %d, want 20", p)
	}
	if claude.Action != "manage_in_trustabl" {
		t.Errorf("Claude Code action %q, want manage_in_trustabl", claude.Action)
	}
	for _, col := range []string{"touches", risk.FactorPrivileged, risk.FactorSensitiveReach} {
		if has(claude.NotChecked, col) {
			t.Errorf("Claude Code: %s is not checked (not_checked %v)", col, claude.NotChecked)
		}
	}
	if len(claude.Parts) != 7 {
		t.Errorf("Claude Code has %d parts, want 7", len(claude.Parts))
	}

	codex := agentNamed(t, r, "Codex")
	if p, _ := points(codex, risk.FactorPrivileged); p != 20 {
		t.Errorf("Codex privileged_access scores %d, want 20", p)
	}
	if len(codex.Touches) != 0 || !has(codex.NotChecked, "touches") || !has(codex.NotChecked, risk.FactorSensitiveReach) {
		t.Errorf("Codex touches %v, not_checked %v; want none, and not checked", codex.Touches, codex.NotChecked)
	}
	if codex.Action != "move_to_constrain" {
		t.Errorf("Codex action %q, want move_to_constrain", codex.Action)
	}

	for _, name := range []string{"Aider", "Cursor"} {
		a := agentNamed(t, r, name)
		if !a.ThirdPartyOnly {
			t.Errorf("%s is not third_party_only", name)
		}
		if a.PartsRead == nil || *a.PartsRead {
			t.Errorf("%s parts_read %v, want false", name, a.PartsRead)
		}
		if a.Action != "move_to_constrain" {
			t.Errorf("%s action %q, want move_to_constrain", name, a.Action)
		}
	}

	var personal *schema.Agent
	for i, a := range r.Agents {
		if a.Name == "Claude" && len(a.Sources) == 1 && a.Sources[0] == "okta" {
			personal = &r.Agents[i]
		}
	}
	if personal == nil {
		t.Fatal("no agent named Claude read only by okta")
	}
	if got := touches(*personal, "oauth_scope"); !has(got, "mcp.read") || !has(got, "tickets.read") {
		t.Errorf("the personal agent's oauth_scope touches %v, want mcp.read and tickets.read", got)
	}
	if personal.Action != "move_to_constrain" {
		t.Errorf("the personal agent's action %q, want move_to_constrain", personal.Action)
	}

	for _, tc := range []struct {
		source, name string
		want         []schema.Touch
	}{
		{"n8n", "Customer support agent", []schema.Touch{
			{Kind: "credential", Value: "openAiApi"}, {Kind: "credential", Value: "slackApi"},
			{Kind: "host", Value: "api.weather.gov"}, {Kind: "host", Value: "orders.corp.test"},
			{Kind: "mcp_server", Value: "mcp.tickets.example.com"},
			{Kind: "tool", Value: "Get weather"}, {Kind: "tool", Value: "Issue refund"}, {Kind: "tool", Value: "Look up order"},
			{Kind: "tool", Value: "Post to Slack"}, {Kind: "tool", Value: "Ticket tools"}}},
		{"agentforce", "Customer Service Agent", []schema.Touch{
			{Kind: "credential", Value: "Shipping_Carrier"}, {Kind: "mcp_server", Value: "zendesk_mcp"},
			{Kind: "tool", Value: "Answer from knowledge"}, {Kind: "tool", Value: "Create support case"},
			{Kind: "tool", Value: "Look up order status"}, {Kind: "tool", Value: "Track shipment"}}},
		{"copilot-studio", "HR helper", []schema.Touch{
			{Kind: "cloud_resource", Value: "shared_github-mcp"}, {Kind: "cloud_resource", Value: "shared_office365"},
			{Kind: "tool", Value: "GitHub"}, {Kind: "tool", Value: "Send an email (V2)"}}},
		{"bedrock-agentcore", "support-gateway", []schema.Touch{
			{Kind: "cloud_resource", Value: "agentcore-runtime:ticket_mcp-Kx9Lm2Np4q"}, {Kind: "cloud_resource", Value: "lambda:refund-handler"},
			{Kind: "mcp_server", Value: "mcp.tickets.example.com"}, {Kind: "tool", Value: "orders-api"}, {Kind: "tool", Value: "refunds"},
			{Kind: "tool", Value: "ticket-runtime"}, {Kind: "tool", Value: "tickets"}}},
		{"opentelemetry", "Support", []schema.Touch{
			{Kind: "mcp_server", Value: "mcp.corp.test"}, {Kind: "tool", Value: "create_ticket"}, {Kind: "tool", Value: "lookup_order"}}},
		{"jaeger", "Delivery planner", []schema.Touch{
			{Kind: "mcp_server", Value: "maps.corp.test"}, {Kind: "tool", Value: "find_address"}, {Kind: "tool", Value: "plan_route"}}},
		{"tempo", "Weekly digest", []schema.Touch{
			{Kind: "mcp_server", Value: "warehouse.corp.test"}, {Kind: "tool", Value: "run_report"}, {Kind: "tool", Value: "write_summary"}}},
	} {
		a := agentNamed(t, r, tc.name)
		if !has(a.Sources, tc.source) || !slices.Equal(a.Touches, tc.want) {
			t.Errorf("%s from %v touches %+v, want %+v from %s", tc.name, a.Sources, a.Touches, tc.want, tc.source)
		}
		if p, _ := points(a, risk.FactorSensitiveReach); p != 20 || has(a.NotChecked, "touches") || has(a.NotChecked, risk.FactorSensitiveReach) {
			t.Errorf("%s: sensitive_reach scores %d, not_checked %v; want 20 and both checked", tc.name, p, a.NotChecked)
		}
	}
	// An admin controls the agents of the first three platforms there. A company can run n8n
	// itself, so its agents can go into a sandbox.
	for source, want := range map[string]string{"agent-365": risk.ActionMoveToConstrain, "agentforce": risk.ActionMoveToConstrain,
		"copilot-studio": risk.ActionMoveToConstrain, "n8n": risk.ActionProposeIsolation} {
		listed := 0
		for _, a := range r.Agents {
			if !has(a.Sources, source) {
				continue
			}
			listed++
			if a.Action != want {
				t.Errorf("%s from %v: action %q, want %q", a.Name, a.Sources, a.Action, want)
			}
		}
		if listed == 0 {
			t.Errorf("no agent from %s", source)
		}
	}
	// The agent the traces and the cluster both know is one agent. The two that
	// only the traces know touch what they were seen using, and whether they
	// reach anything else is not checked.
	if a := agentNamed(t, r, "Support"); !slices.Equal(a.Sources, []string{"cluster-kubernetes", "opentelemetry"}) {
		t.Errorf("Support is from %v, want the cluster and the traces", a.Sources)
	}
	for name, tool := range map[string]string{"Refunds": "issue_refund", "concierge": "find_flights"} {
		a := agentNamed(t, r, name)
		if !slices.Equal(a.Sources, []string{"opentelemetry"}) || !slices.Equal(a.Touches, []schema.Touch{{Kind: "tool", Value: tool}}) ||
			!has(a.NotChecked, risk.FactorSensitiveReach) {
			t.Errorf("%s from %v touches %+v, not_checked %v; want %s, and the reach not checked", name, a.Sources, a.Touches, a.NotChecked, tool)
		}
	}
	// Refunds works in the workload of Support, which alone has its key. Delivery planner
	// and Weekly digest name their pods. Nothing says where concierge runs. Agent 365 lists the
	// last five: it says what built HR helper and the sales agent, and Microsoft runs Researcher.
	for name, level := range map[string]int{"Refunds": risk.ReadinessRuntime, "Delivery planner": risk.ReadinessRuntime,
		"Weekly digest": risk.ReadinessRuntime, "concierge": risk.ReadinessFound,
		"HR helper": risk.ReadinessRuntime, "Acme Sales Agent": risk.ReadinessRuntime, "Researcher": risk.ReadinessRuntime,
		"Northwind Traders Account Lookup": risk.ReadinessFound, "Invoice reconciler": risk.ReadinessFound} {
		if a := agentNamed(t, r, name); a.Isolation == nil || a.Isolation.Level != level {
			t.Errorf("%s: isolation = %+v, want level %d", name, a.Isolation, level)
		}
	}
	// The classic chatbot's topics and what a runtime's code calls are not read:
	// neither reads as none found.
	for _, name := range []string{"Benefits FAQ (classic)", "support_agent"} {
		if a := agentNamed(t, r, name); len(a.Touches) != 0 || !has(a.NotChecked, "touches") || !has(a.NotChecked, risk.FactorSensitiveReach) {
			t.Errorf("%s: touches %+v, not_checked %v; want not checked", name, a.Touches, a.NotChecked)
		}
	}
}

// checkJSON: the JSON file reads back as a valid report with every agent.
func checkJSON(t *testing.T, out outcome) {
	t.Helper()
	raw := readWritten(t, out.written, ".json")
	parsed, refused := schema.ParseReport(raw, out.at)
	if len(refused) > 0 {
		t.Fatalf("the written report does not read back: %+v", refused)
	}
	if len(parsed.Agents) != len(out.report.Agents) || len(parsed.Observations) != len(out.report.Observations) {
		t.Errorf("read back %d agents and %d observations, wrote %d and %d",
			len(parsed.Agents), len(parsed.Observations), len(out.report.Agents), len(out.report.Observations))
	}
}

// checkSARIF: the SARIF file holds the agents declared in code as results,
// and no person, address or device name from any source.
func checkSARIF(t *testing.T, out outcome) {
	t.Helper()
	raw := readWritten(t, out.written, ".sarif")
	var log struct {
		Version string `json:"version"`
		Runs    []struct {
			Results []struct {
				RuleID    string `json:"ruleId"`
				Locations []struct {
					Physical struct {
						Artifact struct {
							URI string `json:"uri"`
						} `json:"artifactLocation"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(raw, &log); err != nil {
		t.Fatalf("SARIF: %v", err)
	}
	if log.Version != "2.1.0" || len(log.Runs) != 1 {
		t.Fatalf("SARIF version %q with %d runs", log.Version, len(log.Runs))
	}
	uris := map[string]bool{}
	for _, res := range log.Runs[0].Results {
		if res.RuleID == report.RuleAgent {
			for _, l := range res.Locations {
				uris[l.Physical.Artifact.URI] = true
			}
		}
	}
	for _, want := range []string{"src/agents/support.py", "src/agents/triage.py"} {
		if !uris[want] {
			t.Errorf("SARIF: no %s result at %s (have %v)", report.RuleAgent, want, uris)
		}
	}
	text := strings.ToLower(string(raw))
	private := privateValues(out.report)
	if len(private) < 3 {
		t.Fatalf("the run names too few people and devices to check SARIF against: %v", private)
	}
	for _, private := range private {
		if strings.Contains(text, strings.ToLower(private)) {
			t.Errorf("SARIF holds %q", private)
		}
	}
}

// The parts of report.html that checkHTML reads.
var (
	htmlPolicy = regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]*)">`)
	htmlData   = regexp.MustCompile(`(?s)<script type="application/json" id="report-data">(.*?)</script>`)
)

// checkHTML: the HTML file carries report.json's report, so it names every
// agent of the run, and its policy lets the page load nothing, so opening it
// sends nothing anywhere. Its secrets are checked with the other files by
// TestPrivacy_WholeRun.
func checkHTML(t *testing.T, out outcome) {
	t.Helper()
	page := readWritten(t, out.written, ".html")
	policies := htmlPolicy.FindAllSubmatch(page, -1)
	if len(policies) != 1 {
		t.Fatalf("report.html has %d policies, want 1", len(policies))
	}
	policy := string(policies[0][1])
	if !strings.HasPrefix(policy, "default-src 'none';") {
		t.Errorf("report.html: the policy %q does not start from default-src 'none'", policy)
	}
	for _, directive := range strings.Split(policy, ";") {
		fields := strings.Fields(directive)
		for _, src := range fields[min(1, len(fields)):] {
			if src != "'none'" && src != "data:" && !strings.HasPrefix(src, "'sha256-") {
				t.Errorf("report.html: the policy lets the page load from %s: %q", src, directive)
			}
		}
	}

	blocks := htmlData.FindAllSubmatch(page, -1)
	if len(blocks) != 1 {
		t.Fatalf("report.html has %d data blocks, want 1", len(blocks))
	}
	var data struct {
		Page struct {
			Aliases map[string][]string `json:"device_aliases"`
		} `json:"page"`
		Report json.RawMessage `json:"report"`
	}
	if err := json.Unmarshal(blocks[0][1], &data); err != nil {
		t.Fatalf("report.html: the data block is not JSON: %v", err)
	}
	// The page holds the report as report.json writes it, with <, > and &
	// escaped so nothing in it can end the data block.
	var compact, want bytes.Buffer
	if err := json.Compact(&compact, readWritten(t, out.written, ".json")); err != nil {
		t.Fatal(err)
	}
	json.HTMLEscape(&want, compact.Bytes())
	if !bytes.Equal(data.Report, want.Bytes()) {
		t.Error("report.html does not carry report.json's report")
	}
	shown, refused := schema.ParseReport(data.Report, out.at)
	if len(refused) > 0 {
		t.Fatalf("report.html: the report in the page does not read back: %+v", refused)
	}
	names := make(map[string]string, len(shown.Agents))
	for _, a := range shown.Agents {
		names[a.ID] = a.Name
	}
	for _, a := range out.report.Agents {
		if name, ok := names[a.ID]; !ok || name != a.Name {
			t.Errorf("report.html does not name agent %s, %q", a.ID, a.Name)
		}
	}
	// Each name a record gives the agent's machine is on the page: as the one
	// name shown for the machine, or as another name of it.
	records := make(map[string]schema.Observation, len(out.report.Observations))
	for _, o := range out.report.Observations {
		records[o.ContentSHA256()] = o
	}
	for _, a := range out.report.Agents {
		for _, id := range a.Observations {
			name := schema.MachineOf(records[id].Source)
			if name != "" && !slices.Contains(a.Devices, name) && !slices.Contains(data.Page.Aliases[a.ID], name) {
				t.Errorf("report.html: %s is on %v, also named %v: %s is missing", a.Name, a.Devices, data.Page.Aliases[a.ID], name)
			}
		}
	}
}

// privateValues are the people, addresses and devices the report names: what
// SARIF, which every reader of a repo sees, must never hold.
func privateValues(r *schema.Report) []string {
	set := map[string]bool{}
	for _, o := range r.Observations {
		if o.Person != "" {
			set[o.Person] = true
		}
		if d, ok := strings.CutPrefix(o.Source, "device:"); ok {
			set[d] = true
		}
	}
	for _, a := range r.Agents {
		if a.Owner != nil {
			for _, v := range []string{a.Owner.Person, a.Owner.Account} {
				if v != "" {
					set[v] = true
				}
			}
		}
	}
	set[hostname] = true
	list := make([]string, 0, len(set))
	for v := range set {
		list = append(list, v)
	}
	return list
}

// checkPush: the Console took every part and refused nothing, and the rows it
// keeps are the run's agents and leads, with this machine's name in lower case.
func checkPush(t *testing.T, out outcome, console *pushtest.Server) {
	t.Helper()
	if out.exit == 6 {
		t.Fatalf("the push failed:\n%s", out.stderr)
	}
	if !strings.Contains(out.stdout, "The Console accepted the report") {
		t.Errorf("the run does not say the Console took the report:\n%s", out.stdout)
	}
	// The command names what the Console left out or refused on stderr, by
	// the index into the sorted observations.
	sorted := report.Sorted(out.report).Observations
	for _, line := range strings.Split(out.stderr, "\n") {
		if !strings.HasPrefix(line, "push: ") {
			continue
		}
		t.Logf("%s", line)
		if strings.Contains(line, "refused by the Console") {
			t.Errorf("the Console refused something: %s", line)
		}
		var i int
		if _, err := fmt.Sscanf(strings.TrimPrefix(line, "push: left out: "), "observations[%d]", &i); err == nil && i >= 0 && i < len(sorted) {
			if k := sorted[i].Kind; k == schema.KindAgent || k == schema.KindLead {
				t.Errorf("observation %d, an %s, was left out: %s", i, k, line)
			}
		}
	}
	sendable := 0
	for _, o := range out.report.Observations {
		if o.Kind == schema.KindAgent || o.Kind == schema.KindLead {
			sendable++
		}
	}
	rows := console.Rows()
	t.Logf("pushed in %d requests: %d rows kept; %d agents and leads in the report", len(console.Requests()), len(rows), sendable)
	if len(console.Requests()) < 1 || len(rows) == 0 || len(rows) > sendable {
		t.Errorf("%d requests, %d rows kept; want at least one request and no more rows than the %d agents and leads", len(console.Requests()), len(rows), sendable)
	}
	machine := "device:" + strings.ToLower(hostname)
	var fromMachine, fromRepo int
	for _, row := range rows {
		if row.SchemaVersion != schema.Version1 {
			t.Errorf("row %q has schema version %q", row.Name, row.SchemaVersion)
		}
		if row.Source == machine {
			fromMachine++
		}
		if strings.HasPrefix(row.Source, "repo:github.com/acme/support-agents") {
			fromRepo++
		}
	}
	if fromMachine == 0 || fromRepo == 0 {
		t.Errorf("rows from %s: %d, from the repo: %d; want both", machine, fromMachine, fromRepo)
	}
	for _, req := range console.Requests() {
		if req.Status != 200 {
			t.Errorf("the Console answered %d", req.Status)
		}
		if strings.Contains(string(req.Body), hostname) {
			t.Errorf("a request holds the machine name in capitals")
		}
	}
}

// readWritten reads the written file that ends in ext.
func readWritten(t testing.TB, w report.Written, ext string) []byte {
	t.Helper()
	for _, p := range w.Paths {
		if strings.HasSuffix(p, ext) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
	}
	t.Fatalf("no %s file written: %v", ext, w.Paths)
	return nil
}

// decodeWritten reads the written file that ends in ext as JSON into v.
func decodeWritten(t *testing.T, w report.Written, ext string, v any) {
	t.Helper()
	if err := json.Unmarshal(readWritten(t, w, ext), v); err != nil {
		t.Fatalf("%s: %v", ext, err)
	}
}
