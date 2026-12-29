package run

import (
	"slices"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// 1Password's MCP servers are touches and reach on top of what the others say.
// It judges nothing, so what no source read in full stays not checked, and an app
// with no server never reads none found.
func TestAccess_AddServers(t *testing.T) {
	server := func(names ...string) []schema.Touch {
		var out []schema.Touch
		for _, n := range names {
			out = append(out, schema.Touch{Kind: "mcp_server", Value: n})
		}
		return out
	}
	lists := func(connectors ...string) schema.Evidence {
		return schema.Evidence{"kind": "platform_record", "platform": "onepassword", "connectors": connectors}
	}
	for name, tc := range map[string]struct {
		before   view
		source   string
		evidence schema.Evidence
		want     view
	}{
		"nothing else read": {view{}, "onepassword", lists("mcp:github", "mcp:docs"),
			view{touches: server("docs", "github"), reach: risk.Found}},
		"read back from a report": {view{}, "onepassword", schema.Evidence{"connectors": []any{"mcp:github"}},
			view{touches: server("github"), reach: risk.Found}},
		"none found elsewhere": {view{judged: true, reach: risk.NoneFound, priv: risk.NoneFound}, "onepassword", lists("mcp:github"),
			view{touches: server("github"), judged: true, reach: risk.Found, priv: risk.NoneFound}},
		"the same server": {view{touches: server("github", "wiki"), judged: true, reach: risk.Found}, "onepassword", lists("mcp:github"),
			view{touches: server("github", "wiki"), judged: true, reach: risk.Found}},
		"no server":            {view{}, "onepassword", lists(), view{}},
		"no server, none read": {view{judged: true, reach: risk.NoneFound}, "onepassword", lists(), view{judged: true, reach: risk.NoneFound}},
		"an odd entry":         {view{}, "onepassword", lists("model:openai", "mcp:"), view{}},
		"another source":       {view{}, "n8n", lists("mcp:github"), view{}},
	} {
		got := addServers(tc.before, []int{0}, []schema.Observation{{Evidence: tc.evidence}}, []Source{{ID: tc.source}})
		if !slices.Equal(got.touches, tc.want.touches) || got.judged != tc.want.judged || got.reach != tc.want.reach || got.priv != tc.want.priv {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// What people use on their own machines is controlled there, also when 1Password
// names no machine and the detection data does not know the app. It is never sent
// to a sandbox.
func TestBuild_AppUseIsControlledInPlace(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	info := connector.Info{ID: usageSource, Name: "1Password", Category: connector.CategoryDevice, Mode: connector.ModeSnapshot,
		Roles: []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}}
	obs := func(id, agentType, name string, servers ...string) schema.Observation {
		fp := "platform:onepassword:" + id
		o := recordOf(fp, schema.Evidence{"platform": usageSource, "agent_id": id, "connectors": servers, "person_roles": []string{"device-owner"}})
		o.SchemaVersion, o.Collector, o.ObservedAt = schema.Version2, "night", at.Format(time.RFC3339)
		o.Source, o.Layer, o.AgentType, o.Name = "saas:onepassword", 3, agentType, name
		o.Confidence, o.Connector, o.Role, o.Keys, o.Person = 85, usageSource, schema.RoleFound, []string{fp}, "dana@corp.test"
		return o
	}
	built := buildOf(t, Gathered{
		At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9", Bundle: b, Catalog: catalogOf(info),
		Observations: []schema.Observation{obs("tool/cursor/person/32", "coding_agent", "Cursor", "mcp:github"), obs("app/acme-notes/person/32", "personal_agent", "Acme Notes")},
		From:         []Source{{ID: usageSource}, {ID: usageSource}},
		Sources:      []schema.SourceEntry{report.SourceEntry(info, connector.Result{ID: usageSource, Status: connector.StatusUsed}, "")},
	})
	cursor, notes := agentOf(t, built.Report, "Cursor"), agentOf(t, built.Report, "Acme Notes")
	for _, a := range []schema.Agent{cursor, notes} {
		if a.Action != "move_to_constrain" {
			t.Errorf("%s: next step %q, want move_to_constrain", a.Name, a.Action)
		}
	}
	if want := []schema.Touch{{Kind: "mcp_server", Value: "github"}}; !slices.Equal(cursor.Touches, want) || points(cursor, risk.FactorSensitiveReach) != 20 {
		t.Errorf("Cursor touches %+v with reach %d", cursor.Touches, points(cursor, risk.FactorSensitiveReach))
	}
	for _, col := range []string{"touches", risk.FactorSensitiveReach} {
		if !slices.Contains(notes.NotChecked, col) {
			t.Errorf("%s of an app with no server reads checked: %v", col, notes.NotChecked)
		}
	}
}
