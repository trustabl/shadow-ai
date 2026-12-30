package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
