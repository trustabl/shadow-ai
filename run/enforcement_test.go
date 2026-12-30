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
// is an enforcement point for the agents it lists. One that another source shows in code, on
// a machine or as a workload can be moved all the same. A company can run n8n itself, and
// the code in an AgentCore runtime is its own, so neither of the two counts.
func TestFactsOf_OnPlatform(t *testing.T) {
	const inCode = "repo:github.com/acme/agents:src/triage.py#agt_00000001"
	g := Gathered{
		Bundle:       embeddedBundle(t),
		Observations: []schema.Observation{{Evidence: schema.Evidence{"kind": "workload"}}, {Fingerprint: inCode}},
		From:         []Source{{ID: "cluster-kubernetes"}, {ID: "code"}},
		InCode:       map[string]code.Agent{inCode: {SDK: "pydantic_ai"}},
	}
	for _, c := range all.Connectors() {
		g.Catalog = append(g.Catalog, c.Info())
	}
	builder := func(sources ...string) correlate.Record {
		return correlate.Record{AgentType: "builder_agent", Layer: 3, Name: "Triage", Sources: sources}
	}
	onMachine, asWorkload, andCode := builder("agent-365", "fleet"), builder("agent-365", "cluster-kubernetes"), builder("agent-365", "code")
	onMachine.Devices, asWorkload.Members, andCode.Members = []string{"build-host"}, []int{0}, []int{1}
	for _, tc := range []struct {
		name              string
		rec               correlate.Record
		point, onPlatform bool
	}{
		{"Copilot Studio", builder("copilot-studio"), true, true},
		{"Agentforce", builder("agentforce"), true, true},
		{"Agent 365", builder("agent-365"), true, true},
		{"Agent 365 and a grant", builder("agent-365", "entra"), true, true},
		{"Agent 365, on a machine", onMachine, true, false},
		{"Agent 365, a workload", asWorkload, true, false},
		{"Agent 365, in code", andCode, true, false},
		{"n8n", builder("n8n"), false, false},
		{"AgentCore", builder("bedrock-agentcore"), false, false},
	} {
		if f := factsOf(tc.rec, g, nil, nil).facts; f.EnforcementPoint != tc.point || f.OnPlatform != tc.onPlatform {
			t.Errorf("%s: enforcement point %v, on its platform %v; want %v, %v", tc.name, f.EnforcementPoint, f.OnPlatform, tc.point, tc.onPlatform)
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
