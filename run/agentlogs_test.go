package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// What the log records of a coding agent say of how it ran is privileged access,
// and nothing else is judged from them.
func TestAccess_AddLogRecords(t *testing.T) {
	settings := func(flags ...any) schema.Observation {
		return schema.Observation{Kind: schema.KindPart, Evidence: schema.Evidence{"kind": "platform_record"},
			Attributes: schema.Attributes{"part_type": "settings", "name": "sessions", "flags": flags}}
	}
	for name, tc := range map[string]struct {
		before risk.Check
		source string
		part   schema.Observation
		want   risk.Check
	}{
		"approvals off":                   {risk.NotChecked, "opentelemetry", settings("approvals_off"), risk.Found},
		"sandbox off":                     {risk.NotChecked, "opentelemetry", settings("sandbox_off"), risk.Found},
		"off, and on in the settings":     {risk.NoneFound, "opentelemetry", settings("approvals_off"), risk.Found},
		"nothing off":                     {risk.NotChecked, "opentelemetry", settings(), risk.NotChecked},
		"nothing off, on in the settings": {risk.NoneFound, "opentelemetry", settings(), risk.NoneFound},
		"another source":                  {risk.NotChecked, "fleet", settings("approvals_off"), risk.NotChecked},
	} {
		got := addTraces(view{priv: tc.before}, []int{0}, []schema.Observation{tc.part}, []Source{{ID: tc.source}})
		if got.priv != tc.want || got.judged || got.reach != risk.NotChecked || len(got.touches) != 0 {
			t.Errorf("%s: %+v, want privileged %v and nothing else", name, got, tc.want)
		}
	}
}

// An MCP server has the name that people gave it, also when traces write it in another
// form.
func TestAccess_ServersInTraces(t *testing.T) {
	servers := func(names ...string) (touches []schema.Touch) {
		for _, name := range names {
			touches = append(touches, schema.Touch{Kind: "mcp_server", Value: name})
		}
		return touches
	}
	for name, tc := range map[string]struct {
		before []schema.Touch
		traces map[string][]string // what each source lists
		want   []schema.Touch
	}{
		"named in the settings":      {servers("Team-notes.v2"), map[string][]string{"jaeger": {"mcp:Team_notes_v2", "mcp:wiki"}}, servers("Team-notes.v2", "wiki")},
		"named in the log records":   {nil, map[string][]string{"opentelemetry": {"mcp:Team-notes.v2"}, "tempo": {"mcp:Team_notes_v2"}}, servers("Team-notes.v2")},
		"named in the traces alone":  {nil, map[string][]string{"jaeger": {"mcp:Team_notes_v2"}, "tempo": {"mcp:Team_notes_v2"}}, servers("Team_notes_v2")},
		"two that the settings name": {servers("a.b", "a_b"), map[string][]string{"jaeger": {"mcp:a_b"}}, servers("a.b", "a_b")},
		"two that one source names":  {nil, map[string][]string{"opentelemetry": {"mcp:orders-db", "mcp:orders_db"}, "tempo": {"mcp:orders-db", "mcp:orders_db"}}, servers("orders-db", "orders_db")},
	} {
		var members []int
		var observations []schema.Observation
		var from []Source
		for source, connectors := range tc.traces {
			members, from = append(members, len(members)), append(from, Source{ID: source})
			observations = append(observations, schema.Observation{Evidence: schema.Evidence{"kind": "platform_record", "platform": source, "connectors": connectors}})
		}
		got := addTraces(view{touches: tc.before}, members, observations, from)
		if !slices.Equal(got.touches, tc.want) || got.judged || got.reach != risk.Found {
			t.Errorf("%s: %+v, want touches %+v", name, got, tc.want)
		}
	}
}

// The same for a source that is no scan and no trace.
func TestBuild_ServersInTraces(t *testing.T) {
	b := embeddedBundle(t)
	const workload = "resource:kubernetes:lab/agents/deployment/support/app"
	g := Gathered{At: connectortest.Now, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9", Bundle: b}
	for source, server := range map[string]string{"jaeger": "Team_notes_v2", usageSource: "Team-notes.v2"} {
		info := connector.Info{ID: source, Name: source, Category: connector.CategoryDevice, Mode: connector.ModeSnapshot,
			Roles: []connector.Role{connector.RoleFound, connector.RoleAccess}}
		fp := "platform:" + source + ":support"
		o := recordOf(fp, schema.Evidence{"platform": source, "agent_id": "support", "connectors": []string{"mcp:" + server}})
		o.SchemaVersion, o.Collector, o.ObservedAt, o.Source, o.Layer = schema.Version2, "night", connectortest.Now.Format(time.RFC3339), "saas:"+source, 2
		o.AgentType, o.Name, o.Confidence, o.Connector, o.Role, o.Keys = "workload", "Support", 90, source, schema.RoleFound, []string{fp, workload}
		g.Observations, g.From, g.Catalog = append(g.Observations, o), append(g.From, Source{ID: source}), append(g.Catalog, catalogOf(info)...)
		g.Sources = append(g.Sources, report.SourceEntry(info, connector.Result{ID: source, Status: connector.StatusUsed}, ""))
	}
	agents := buildOf(t, g).Report.Agents
	if want := []schema.Touch{{Kind: "mcp_server", Value: "Team-notes.v2"}}; len(agents) != 1 || !slices.Equal(agents[0].Touches, want) {
		t.Errorf("agents = %+v, want one that touches %+v", agents, want)
	}
}

// The sample log records as a run reports them.
func TestBuild_CodingAgentLogs(t *testing.T) {
	b := embeddedBundle(t)
	dir := t.TempDir()
	for name, lines := range opentelemetrytest.Logs(connectortest.Now) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	source := opentelemetry.New()
	in := connectortest.Input(map[string]string{"path": dir}, nil)
	in.Signatures = b
	out, err := source.Sync(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	g := Gathered{
		At: connectortest.Now, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9", Bundle: b, Catalog: catalogOf(source.Info()),
		Sources: []schema.SourceEntry{report.SourceEntry(source.Info(), connector.Result{ID: opentelemetry.ID, Status: connector.StatusPartial, Output: out}, "")},
	}
	for _, o := range out.Observations {
		o.SchemaVersion, o.Collector, o.Connector = schema.Version2, "night", opentelemetry.ID
		g.Observations = append(g.Observations, o)
		g.From = append(g.From, Source{ID: opentelemetry.ID})
	}
	r := buildOf(t, g).Report

	type row struct {
		name, owner, via, strength string
		machines                   int
		servers                    []string
		flags                      []string
		privileged                 bool
	}
	want := []row{
		{"Claude Code", "", "", "", 0, nil, []string{"approvals_off"}, true},
		{"Claude Code", "dana@corp.test", "device_owner", "strong", 0, nil, nil, false},
		{"Claude Code", "sam@corp.test", "home_account", "weak", 1, []string{"claude.ai-Gmail", "github"}, []string{"approvals_off"}, true},
		{"Codex", "dana@corp.test", "device_owner", "strong", 0, nil, nil, false},
		{"Codex", "lee@corp.test", "device_owner", "strong", 0, []string{"docs", "linear"}, []string{"approvals_off", "sandbox_off"}, true},
		{"Gemini CLI", "kim@corp.test", "device_owner", "strong", 0, []string{"figma", "github"}, []string{"approvals_off"}, true},
		{"Qwen Code", "", "", "", 0, nil, nil, false},
		{"Qwen Code", "lin@corp.test", "device_owner", "strong", 0, []string{"jira", "postgres"}, []string{"approvals_off"}, true},
		// One that the company built with Claude Code, and whom it worked for is no owner.
		{"refund-bot", "", "", "", 0, []string{"orders", "payments"}, nil, false},
	}
	var got []row
	for _, a := range r.Agents {
		one := row{name: a.Name, machines: len(a.Devices)}
		if a.Owner != nil {
			one.owner, one.via, one.strength = a.Owner.Person, a.Owner.Via, a.Owner.Strength
		}
		for _, touch := range a.Touches {
			if touch.Kind != "mcp_server" {
				t.Errorf("%s: touch %+v", a.Name, touch)
			}
			one.servers = append(one.servers, touch.Value)
		}
		for _, p := range a.Parts {
			if p.Type != "settings" || p.Name != "sessions" {
				t.Errorf("%s: part %+v", a.Name, p)
			}
			one.flags = append(one.flags, p.Flags...)
		}
		slices.Sort(one.flags)
		one.privileged = points(a, risk.FactorPrivileged) > 0
		got = append(got, one)

		// It is controlled where it runs, and what no record says is not checked.
		action, kind := risk.ActionMoveToConstrain, "coding_agent"
		if a.Name == "refund-bot" {
			action, kind = risk.ActionProposeIsolation, "workload"
		}
		if a.Action != action || a.AgentType != kind {
			t.Errorf("%s of %q: next step %q, type %q", a.Name, one.owner, a.Action, a.AgentType)
		}
		for column, found := range map[string]bool{"touches": one.servers != nil, risk.FactorSensitiveReach: one.servers != nil,
			risk.FactorPrivileged: one.privileged, "risks": false, "stage": false} {
			if slices.Contains(a.NotChecked, column) == found {
				t.Errorf("%s of %q: %s is found %v, and not checked %v", a.Name, one.owner, column, found, a.NotChecked)
			}
		}
		if a.PartsRead != nil && *a.PartsRead {
			t.Errorf("%s of %q: its parts read as listed in full", a.Name, one.owner)
		}
	}
	slices.SortFunc(got, func(a, b row) int { return slices.Compare([]string{a.name, a.owner}, []string{b.name, b.owner}) })
	if len(got) != len(want) {
		t.Fatalf("%d agents, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.name != w.name || g.owner != w.owner || g.via != w.via || g.strength != w.strength || g.machines != w.machines || g.privileged != w.privileged ||
			!slices.Equal(g.servers, w.servers) || !slices.Equal(g.flags, w.flags) {
			t.Errorf("agent %d is %+v\nwant %+v", i, g, w)
		}
	}
}
