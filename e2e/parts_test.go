package e2e

import (
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/schema"
)

// codingAgents is the Linux machine of the endpoint package's fixture. It has
// the five coding agents whose parts the scan reads, each with managed files.
func codingAgents(t testing.TB) *endpoint.Env {
	t.Helper()
	return fixtureMachine(t, "linux", "dev-0142", "/home/dana")
}

// TestRun_CodingAgentParts finds what each agent runs with on the agent's own
// record, and holds it only by managed files that no person can change.
func TestRun_CodingAgentParts(t *testing.T) {
	b := embedded(t)
	now := bundleDay(t, b).AddDate(0, 0, 3)
	want := map[string]struct {
		parts   []string // the kinds of part it has
		control string   // what holds it, "" when that is not known
	}{
		"Claude Code":    {[]string{"hook", "plugin", "settings", "skill", "subagent"}, "hooks"},
		"Codex":          {[]string{"hook", "instructions", "settings", "skill", "subagent"}, "hooks"},
		"Cursor":         {[]string{"hook", "plugin", "settings", "skill", "subagent"}, "hooks"},
		"Gemini CLI":     {[]string{"hook", "instructions", "plugin", "settings", "skill", "subagent"}, "vendor-policy"},
		"GitHub Copilot": {[]string{"hook", "instructions", "settings", "skill", "subagent"}, ""},
	}
	for _, held := range []bool{true, false} {
		machine := codingAgents(t)
		machine.AdminOnly = func(string) (bool, error) { return held, nil }
		out := discover(t, org{now: now, bundle: b, machine: machine})
		seen := 0
		for _, a := range out.report.Agents {
			w, ok := want[a.Name]
			if !ok {
				continue
			}
			seen++
			var kinds []string
			for _, p := range a.Parts {
				kinds = append(kinds, p.Type)
			}
			slices.Sort(kinds)
			if kinds = slices.Compact(kinds); !slices.Equal(kinds, w.parts) {
				t.Errorf("%s runs with %q, want %q", a.Name, kinds, w.parts)
			}
			control, stage := "", ""
			if held && w.control != "" {
				control, stage = w.control, "constrained"
			} else if w.control != "" {
				stage = "unconstrained"
			}
			got := ""
			if a.Control != nil {
				got = a.Control.Mechanism
			}
			if got != control || a.Stage != stage || slices.Contains(a.NotChecked, "stage") != (stage == "") {
				t.Errorf("%s, held %v: control %q, stage %q, not checked %q", a.Name, held, got, a.Stage, a.NotChecked)
			}
		}
		if seen != len(want) {
			t.Errorf("%d of the %d agents", seen, len(want))
		}
		for _, code := range []string{"parts.claude-claude.ai-connectors", "parts.codex-plugins", "parts.cursor-marketplace-plugins", "parts.github-copilot-saved-approvals"} {
			if !slices.ContainsFunc(out.report.Sources, func(s schema.SourceEntry) bool { return slices.Contains(s.Gaps, code) }) {
				t.Errorf("the report does not name %s as not read", code)
			}
		}
	}
}
