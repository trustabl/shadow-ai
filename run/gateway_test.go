package run

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

// A gateway gives the agents it lists what they may use through it and the
// limits it enforces. A limit is a control in force, no limit is no control, and
// nothing the gateway leaves out ever reads as none found.
func TestBuild_GatewayAgent(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	gateway := connector.Info{ID: "litellm", Name: "LiteLLM", Category: connector.CategoryGateway, Mode: connector.ModeSnapshot,
		Roles: []connector.Role{connector.RoleFound, connector.RoleAccess, connector.RoleControl}}
	other := connector.Info{ID: "slack", Name: "Slack", Category: connector.CategorySaaS, Mode: connector.ModeSnapshot,
		Roles: []connector.Role{connector.RoleFound, connector.RoleControl}}
	key := func(id string) string { return "platform:litellm:llm.corp.test/" + id }
	base := func(kind, source, role string) schema.Observation {
		return schema.Observation{SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
			Kind: kind, Source: "platform:" + source, Connector: source, Role: role, Confidence: 100}
	}
	agent := func(id string, connectors ...string) schema.Observation {
		o := base(schema.KindAgent, "litellm", schema.RoleFound)
		o.Layer, o.AgentType, o.Name, o.Fingerprint, o.Keys = 2, "workload", id, key(id), []string{key(id)}
		o.Evidence = schema.Evidence{"kind": "platform_record", "platform": "litellm", "agent_id": "llm.corp.test/" + id}
		if len(connectors) > 0 {
			o.Evidence["connectors"] = connectors
		}
		return o
	}
	control := func(id, source, mode string) schema.Observation {
		o := base(schema.KindControl, source, schema.RoleControl)
		o.Evidence = schema.Evidence{"kind": "api_record", "provider": source, "endpoint": "/key/list"}
		o.Keys = []string{key(id)}
		o.Attributes = schema.Attributes{"mechanism": "mcp-gateway", "strength": 2, "mode": mode}
		return o
	}
	observations := []schema.Observation{
		agent("limited", "mcp:github", "model:gpt-4o"), control("limited", "litellm", "enforce"),
		agent("watched", "mcp:github"), control("watched", "litellm", "observe"),
		agent("elsewhere", "mcp:github"), control("elsewhere", "slack", "enforce"),
		agent("open", "mcp:github"),
		agent("models", "model:all-proxy-models"),
		agent("called"),
		agent("held"), control("held", "litellm", "enforce"),
		agent("server"),
	}
	observations[len(observations)-1].AgentType = "mcp_server"
	from := make([]Source, len(observations))
	for i, o := range observations {
		from[i] = Source{ID: o.Connector}
	}
	for _, status := range []string{connector.StatusUsed, connector.StatusPartial} {
		built, err := Build(Gathered{
			At: at, RunID: strings.Repeat("0a", 16), Collector: "night", ToolVersion: "9.9.9",
			Bundle: b, State: state.New(), Catalog: catalogOf(gateway, other), Observations: observations, From: from,
			Sources: []schema.SourceEntry{report.SourceEntry(gateway, connector.Result{ID: "litellm", Status: status}, ""),
				report.SourceEntry(other, connector.Result{ID: "slack", Status: connector.StatusUsed}, "")},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(built.Report.Agents) != 8 {
			t.Fatalf("%s: %d agents, want 8: a control makes none", status, len(built.Report.Agents))
		}
		for _, name := range []string{"limited", "watched", "elsewhere", "open"} {
			a := agentOf(t, built.Report, name)
			if !slices.Equal(a.Touches, []schema.Touch{{Kind: "mcp_server", Value: "github"}}) || points(a, risk.FactorSensitiveReach) != 20 {
				t.Errorf("%s %s: touches %+v, reach %d", status, name, a.Touches, points(a, risk.FactorSensitiveReach))
			}
			if name == "limited" {
				if a.Control == nil || *a.Control != (schema.Control{Mechanism: "mcp-gateway", Strength: 2}) ||
					a.Stage != risk.StageConstrained || a.Action != "manage_in_trustabl" || slices.Contains(a.NotChecked, risk.NotCheckedStage) {
					t.Errorf("%s %s: control %+v, stage %q, action %q, not checked %v", status, name, a.Control, a.Stage, a.Action, a.NotChecked)
				}
				continue
			}
			if a.Control != nil || a.Stage != "" || a.Action != "move_to_constrain" || !slices.Contains(a.NotChecked, risk.NotCheckedStage) {
				t.Errorf("%s %s: control %+v, stage %q, action %q, not checked %v", status, name, a.Control, a.Stage, a.Action, a.NotChecked)
			}
		}
		// The gateway can hold what calls through it, never an agent that it only calls.
		for name, action := range map[string]string{"models": "move_to_constrain", "called": "propose_isolation", "held": "manage_in_trustabl", "server": "move_to_constrain"} {
			a := agentOf(t, built.Report, name)
			if a.Action != action {
				t.Errorf("%s %s: action %q, want %q", status, name, a.Action, action)
			}
			for _, col := range []string{"touches", risk.FactorSensitiveReach, risk.FactorPrivileged} {
				if !slices.Contains(a.NotChecked, col) {
					t.Errorf("%s %s: %s reads checked: %v", status, name, col, a.NotChecked)
				}
			}
		}
		raw, err := report.JSON(built.Report)
		if err != nil {
			t.Fatal(err)
		}
		if _, refused := schema.ParseReport(raw, at); len(refused) > 0 {
			t.Errorf("%s: the report does not read back: %+v", status, refused)
		}
	}
}
