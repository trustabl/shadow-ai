package run

import (
	"testing"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

func TestEnforcementPoint(t *testing.T) {
	b := embeddedBundle(t)
	dev := "@dev_0123456789abcdef"
	okta := []string{"oauth-client:okta:0oa1example"}
	for _, tc := range []struct {
		name string
		rec  correlate.Record
		sdk  string
		want bool
	}{
		{"product with enforcement", correlate.Record{AgentType: "coding_agent", Keys: []string{"sig:claude" + dev}}, "", true},
		{"product without", correlate.Record{AgentType: "coding_agent", Keys: []string{"sig:aider" + dev}}, "", false},
		{"personal agent", correlate.Record{AgentType: "personal_agent", Name: "ChatGPT", Keys: okta}, "", true},
		{"builder agent of that name", correlate.Record{AgentType: "builder_agent", Name: "Claude helper", Keys: okta}, "", false},
		{"framework with enforcement", correlate.Record{AgentType: "code_agent"}, "openai_agents", true},
		{"framework without", correlate.Record{AgentType: "code_agent"}, "pydantic_ai", false},
		{"unknown framework", correlate.Record{AgentType: "code_agent"}, "vercel_ai", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var agents []code.Agent
			if tc.sdk != "" {
				agents = []code.Agent{{SDK: tc.sdk}}
			}
			if got := enforcementPoint(b, tc.rec, agents); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEnforcementPoint_Workflow(t *testing.T) {
	b := embeddedBundle(t)
	for action, want := range map[string]bool{
		"anthropics/claude-code-action": true,
		"getsentry/warden":              false,
		"acme/no-such-action":           false,
	} {
		agents := []code.Agent{{SDK: action, Workflow: &code.Workflow{Action: action}}}
		if got := enforcementPoint(b, correlate.Record{AgentType: "code_agent"}, agents); got != want {
			t.Errorf("%s: got %v, want %v", action, got, want)
		}
	}
}

// The agent only Fleet lists is third-party only; Claude Code, which the
// machine scan found, is not.
func TestBuild_ThirdPartyOnly(t *testing.T) {
	b := embeddedBundle(t)
	built := buildOf(t, fleetOnly(t, b))
	if a := agentOf(t, built.Report, "Cursor"); !a.ThirdPartyOnly {
		t.Fatal("Fleet-only agent is not third-party only")
	}
	if a := buildMachine(t, workedMachine(b), b, false); a.ThirdPartyOnly {
		t.Fatal("Claude Code is third-party only")
	}
}

// A personal agent whose vendor has an enforcement point moves to constrain.
func TestBuild_EnforcementPointMovesToConstrain(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	info := connector.Info{ID: "okta", Name: "Okta", Category: connector.CategoryIdentity,
		Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}}
	g := Gathered{At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
		Bundle: b, Catalog: catalogOf(info)}
	g.Observations = []schema.Observation{{
		SchemaVersion: schema.Version2, Collector: "night", Connector: "okta", Role: schema.RoleFound,
		Source: "idp:okta-corp.test", ObservedAt: at.Format("2006-01-02T15:04:05Z07:00"),
		Kind: schema.KindAgent, Layer: 4, AgentType: "personal_agent", Name: "ChatGPT", Confidence: 95,
		Fingerprint: "oauth:0oa1example:dana@corp.test", Person: "dana@corp.test",
		Evidence: schema.Evidence{"client_id": "0oa1example", "kind": "oauth_grant", "provider": "okta",
			"scopes": []any{"mcp.read"}},
		Keys: []string{"oauth-client:okta:0oa1example", "oauth:0oa1example:dana@corp.test"},
	}}
	g.From = []Source{{ID: "okta"}}
	g.Sources = []schema.SourceEntry{report.SourceEntry(info, connector.Result{ID: "okta", Status: connector.StatusUsed}, "")}
	built := buildOf(t, g)
	a := agentOf(t, built.Report, "ChatGPT")
	if a.Action != risk.ActionMoveToConstrain {
		t.Fatalf("action = %q", a.Action)
	}
}

// Only a personal agent of layer 4 that no source found on a machine is hosted by its
// vendor. OpenClaw runs on its own, also when the source that saw it names no machine.
func TestFactsOf_VendorHosted(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  correlate.Record
		want bool
	}{
		{"known from a grant", correlate.Record{AgentType: "personal_agent", Layer: 4, Name: "ChatGPT"}, true},
		{"its app on a machine", correlate.Record{AgentType: "personal_agent", Layer: 4, Name: "ChatGPT desktop app", Devices: []string{"build-host"}}, false},
		{"runs on its own", correlate.Record{AgentType: "personal_agent", Layer: 2, Name: "OpenClaw", Devices: []string{"build-host"}}, false},
		{"runs on its own, no machine named", correlate.Record{AgentType: "personal_agent", Layer: 2, Name: "OpenClaw"}, false},
		{"agent in code", correlate.Record{AgentType: "code_agent", Layer: 1}, false},
		{"agent on a platform", correlate.Record{AgentType: "builder_agent", Layer: 3}, false},
	} {
		if got := factsOf(tc.rec, Gathered{Bundle: embeddedBundle(t)}, nil, nil).facts.VendorHosted; got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// An admin can limit or block an agent in Copilot Studio, Agentforce and Agent 365, so each
// is an enforcement point for the agents it lists. A company can run n8n itself, and the
// code in an AgentCore runtime is its own, so neither of the two counts.
func TestFactsOf_OnPlatform(t *testing.T) {
	g := Gathered{Bundle: embeddedBundle(t)}
	for _, c := range all.Connectors() {
		g.Catalog = append(g.Catalog, c.Info())
	}
	for _, tc := range []struct {
		sources []string
		want    bool
	}{
		{[]string{"copilot-studio"}, true},
		{[]string{"agentforce"}, true},
		{[]string{"agent-365"}, true},
		{[]string{"agent-365", "entra"}, true},
		{[]string{"n8n"}, false},
		{[]string{"bedrock-agentcore"}, false},
	} {
		rec := correlate.Record{AgentType: "builder_agent", Layer: 3, Name: "Triage", Sources: tc.sources}
		if f := factsOf(rec, g, nil, nil).facts; f.EnforcementPoint != tc.want || f.OnPlatform != tc.want {
			t.Errorf("%v: enforcement point %v, on its platform %v; want both %v", tc.sources, f.EnforcementPoint, f.OnPlatform, tc.want)
		}
	}
}

// One record that says where an agent runs is enough. A list that does not say takes nothing
// from the others.
func TestFactsOf_RuntimeKnown(t *testing.T) {
	listed := schema.Observation{Layer: 3, Evidence: schema.Evidence{"kind": "platform_record"}}
	workload := schema.Observation{Layer: 2, Evidence: schema.Evidence{"kind": "workload"}}
	silent := Source{RuntimeNotNamed: true}
	for _, tc := range []struct {
		name         string
		observations []schema.Observation
		from         []Source
		devices      []string
		want         bool
	}{
		{"its platform", []schema.Observation{listed}, []Source{{}}, nil, true},
		{"a list that does not say", []schema.Observation{listed}, []Source{silent}, nil, false},
		{"such a list and its platform", []schema.Observation{listed, listed}, []Source{silent, {}}, nil, true},
		{"such a list and its cluster", []schema.Observation{listed, workload}, []Source{silent, {}}, nil, true},
		{"such a list and a machine", []schema.Observation{listed}, []Source{silent}, []string{"build-host"}, true},
	} {
		rec := correlate.Record{AgentType: "builder_agent", Layer: 3, Devices: tc.devices}
		for i := range tc.observations {
			rec.Members = append(rec.Members, i)
		}
		g := Gathered{Bundle: embeddedBundle(t), Observations: tc.observations, From: tc.from}
		if got := factsOf(rec, g, nil, nil).facts.RuntimeKnown; got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Only an agent that is a browser or an extension of one is held to its
// browser. OpenClaw runs on its own, so it can be isolated, and so does an MCP
// server that has more than its extension.
func TestInBrowser(t *testing.T) {
	b := embeddedBundle(t)
	dev := "@dev_0123456789abcdef"
	seen := []schema.Observation{
		{Evidence: schema.Evidence{"kind": "browser_extension"}},
		{Evidence: schema.Evidence{"kind": "npm_package"}},
		{Evidence: schema.Evidence{"kind": "platform_record", "platform": "chrome-enterprise"}},
		{Evidence: schema.Evidence{"kind": "platform_record", "platform": "agent-365"}},
	}
	for _, tc := range []struct {
		name string
		rec  correlate.Record
		want bool
	}{
		{"extension", correlate.Record{AgentType: "personal_agent", Keys: []string{"sig:nanobrowser" + dev}}, true},
		{"AI browser", correlate.Record{AgentType: "personal_agent", Keys: []string{"sig:comet-browser" + dev}}, true},
		{"agent of its own", correlate.Record{AgentType: "personal_agent", Keys: []string{"sig:openclaw" + dev}}, false},
		{"MCP server found as an extension", correlate.Record{AgentType: "mcp_server", Members: []int{0}}, true},
		{"MCP server found as a package too", correlate.Record{AgentType: "mcp_server", Members: []int{0, 1}}, false},
		{"found as an extension and in Chrome's record", correlate.Record{AgentType: "mcp_server", Members: []int{0, 2}}, true},
		{"known from Chrome's record alone", correlate.Record{AgentType: "personal_agent", Members: []int{2}}, true},
		{"known from another platform's record", correlate.Record{AgentType: "personal_agent", Members: []int{3}}, false},
		{"known from a grant", correlate.Record{AgentType: "personal_agent", Name: "Perplexity", Keys: []string{"oauth-client:okta:0oa1example"}}, false},
	} {
		if got := inBrowser(b, tc.rec, seen); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if inBrowser(nil, correlate.Record{AgentType: "personal_agent"}, nil) {
		t.Error("no bundle: got true")
	}
}
