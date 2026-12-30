package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// analyzerFile is testdata/analyzer.json cut down to the agents named: the
// agents, and the findings that belong to them. Each agent gets a hosted shell
// tool, which is privileged access, and triage_agent gets one high finding of
// its own when triageFinding is set. With no owner (see the test) that scores
// an agent in the high band, which is what --fail-on high looks for.
func analyzerFile(t testing.TB, keep []string, triageFinding bool) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, "testdata", "analyzer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	named := func(v any, key string) bool {
		m, _ := v.(map[string]any)
		name, _ := m[key].(string)
		return slices.Contains(keep, name)
	}
	var agents, findings []any
	for _, a := range doc["agents"].([]any) {
		if named(a, "name") {
			a.(map[string]any)["hosted_tool_refs"] = []any{map[string]any{"class": "ShellTool"}}
			agents = append(agents, a)
		}
	}
	for _, f := range doc["findings"].([]any) {
		if named(f, "tool_name") {
			findings = append(findings, f)
		}
	}
	if triageFinding && slices.Contains(keep, "triage_agent") {
		findings = append(findings, map[string]any{
			"rule_id": "OAI-005", "scope": "agent", "severity": "high", "tool_name": "triage_agent",
			"file_path": "src/agents/triage.py", "start_line": 3, "end_line": 3,
			"title": "Agent has no guardrails", "explanation": "", "suggested_fix": "",
		})
	}
	doc["agents"], doc["findings"] = agents, findings
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// setAnalyzer writes what the fake Analyzer prints for the repo at dir.
func setAnalyzer(t testing.TB, dir string, content []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".fake-analyzer.json"), content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// scoreNote is the line under the gate's first line. The gate scores an
// agent without the time it has gone without governance, so its score can be
// lower than the report's.
const scoreNote = "Gate scores leave out the time an agent has gone without governance, so they can be lower than the report's.\n"

// gateSection is what the run printed from the gate's line on.
func gateSection(t testing.TB, stdout string) string {
	t.Helper()
	_, after, ok := strings.Cut(stdout, "Gate --fail-on")
	if !ok {
		t.Fatalf("the run printed no gate line:\n%s", stdout)
	}
	return after
}

// The pull request gate: with --base only the agents the change adds or
// changes can fail the run, a removed agent never does, and without --base
// every agent counts.
func TestGate_PullRequest(t *testing.T) {
	both := []string{"support_agent", "triage_agent"}
	// head runs the gate over a repo whose last commit holds the base
	// analyzer output, and whose work tree holds the head's.
	head := func(t *testing.T, baseKeep, headKeep []string, args ...string) outcome {
		t.Helper()
		o, _ := base(t)
		dir := copyRepo(t)
		// No CODEOWNERS: an agent nobody owns scores higher.
		git(t, dir, "rm", "-q", "CODEOWNERS")
		setAnalyzer(t, dir, analyzerFile(t, baseKeep, true))
		git(t, dir, "add", "-A")
		commit(t, dir, "the base")
		baseCommit := git(t, dir, "rev-parse", "HEAD")
		setAnalyzer(t, dir, analyzerFile(t, headKeep, true))
		o.repos, o.analyzer = []string{dir}, useFakeAnalyzer(t)
		for i, a := range args {
			if a == "BASE" {
				args[i] = baseCommit
			}
		}
		o.args = args
		return discover(t, o)
	}

	t.Run("a new agent that meets it fails the run", func(t *testing.T) {
		out := head(t, []string{"support_agent"}, both, "--fail-on", "high", "--base", "BASE")
		if out.exit != 4 {
			t.Fatalf("exit %d, want 4\n%s", out.exit, out.stdout)
		}
		gate := gateSection(t, out.stdout)
		if !strings.HasPrefix(gate, " high: 1 agent met it.\n"+scoreNote) {
			t.Errorf("the gate does not open with %q and the note on its score:\n%s", "Gate --fail-on high: 1 agent met it.", gate)
		}
		if !strings.Contains(gate, "triage_agent") || strings.Contains(gate, "support_agent") {
			t.Errorf("the gate should name the new triage agent and not the unchanged support agent:\n%s", gate)
		}
		if len(out.written.Paths) != 3 {
			t.Errorf("written %v, want the JSON, SARIF and HTML files", out.written.Paths)
		}
	})
	t.Run("a removed agent never fails the run", func(t *testing.T) {
		out := head(t, both, []string{"triage_agent"}, "--fail-on", "high", "--base", "BASE")
		if out.exit != 0 {
			t.Fatalf("exit %d, want 0\n%s", out.exit, out.stdout)
		}
		if gate := gateSection(t, out.stdout); !strings.HasPrefix(gate, " high: no agent met it.\n"+scoreNote) {
			t.Errorf("the gate says:\n%s", gate)
		}
	})
	t.Run("without a base every agent counts", func(t *testing.T) {
		out := head(t, []string{"support_agent"}, both, "--fail-on", "high")
		if out.exit != 4 {
			t.Fatalf("exit %d, want 4\n%s", out.exit, out.stdout)
		}
		gate := gateSection(t, out.stdout)
		if !strings.Contains(gate, "triage_agent") || !strings.Contains(gate, "support_agent") {
			t.Errorf("the gate should name both agents:\n%s", gate)
		}
	})
}
