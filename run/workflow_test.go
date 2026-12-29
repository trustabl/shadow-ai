package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	writesWorkflow = `on: [issue_comment, pull_request]
jobs:
  claude:
    permissions: {contents: write, pull-requests: write, issues: read}
    steps:
      - uses: actions/checkout@v6
      - uses: anthropics/claude-code-action@v1
`
	silentWorkflow = "on: push\njobs:\n  review:\n    steps:\n      - uses: getsentry/warden@v0\n"
)

// workflowRepo is a repo that holds only the given workflow files.
func workflowRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, ".github", "workflows", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func discoverRepo(t *testing.T, dir string, change func(*Options)) *Result {
	t.Helper()
	o := options(t)
	o.Repos = []code.RepoInput{{Path: dir, Name: "github.com/acme/app"}}
	if change != nil {
		change(&o)
	}
	res, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Each step is one agent. What its workflow gives it is a permission it holds,
// and what the file does not say stays not checked.
func TestDiscover_WorkflowAgents(t *testing.T) {
	res := discoverRepo(t, workflowRepo(t, map[string]string{"claude.yml": writesWorkflow, "warden.yml": silentWorkflow}), nil)
	if len(res.Report.Agents) != 2 {
		t.Fatalf("%d agents", len(res.Report.Agents))
	}

	a := agentOf(t, res.Report, "Claude Code Action (claude)")
	want := []schema.Touch{{Kind: "oauth_scope", Value: "contents:write"}, {Kind: "oauth_scope", Value: "pull-requests:write"}}
	if !slices.Equal(a.Touches, want) {
		t.Errorf("touches %v", a.Touches)
	}
	if points(a, risk.FactorPrivileged) != 20 {
		t.Errorf("factors %v", a.Factors)
	}
	for _, name := range []string{"risks", risk.FactorActiveRisk, risk.FactorSensitiveReach} {
		if !slices.Contains(a.NotChecked, name) {
			t.Errorf("%s was not read, and the agent says it was: %v", name, a.NotChecked)
		}
	}
	if slices.Contains(a.NotChecked, "touches") || slices.Contains(a.NotChecked, risk.FactorPrivileged) {
		t.Errorf("not checked %v", a.NotChecked)
	}
	if a.AgentType != "code_agent" || a.Action != risk.ActionMoveToConstrain || a.Isolation == nil || a.Isolation.Level != risk.ReadinessSource {
		t.Errorf("type %s, action %s, isolation %+v", a.AgentType, a.Action, a.Isolation)
	}

	a = agentOf(t, res.Report, "Warden (warden)")
	for _, name := range []string{"touches", "risks", risk.FactorPrivileged, risk.FactorSensitiveReach} {
		if !slices.Contains(a.NotChecked, name) {
			t.Errorf("%s was not read, and the agent says it was: %v", name, a.NotChecked)
		}
	}
	if len(a.Touches) != 0 || a.Action != risk.ActionProposeIsolation {
		t.Errorf("touches %v, action %s", a.Touches, a.Action)
	}
}

// An odd workflow file is named and takes nothing from the agent beside it.
func TestDiscover_OddWorkflowFile(t *testing.T) {
	res := discoverRepo(t, workflowRepo(t, map[string]string{"claude.yml": writesWorkflow, "odd.yml": "a: b: c\n"}), nil)
	if s := entry(t, res.Report, code.ConnectorID); s.Status != "used" || !slices.Contains(s.Gaps, code.GapWorkflowFilesNotRead) {
		t.Errorf("source %+v", s)
	}
	if a := agentOf(t, res.Report, "Claude Code Action (claude)"); points(a, risk.FactorPrivileged) != 20 || len(a.Touches) != 2 {
		t.Errorf("agent %+v", a)
	}
}

// A workflow file is read on its own, so a gap in the scan of the code takes
// nothing from its agent.
func TestDiscover_WorkflowAgentWithoutTheAnalyzer(t *testing.T) {
	dir := workflowRepo(t, map[string]string{"claude.yml": writesWorkflow, "warden.yml": silentWorkflow})
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("openai-agents==0.3.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := discoverRepo(t, dir, func(o *Options) { o.NoAnalyze = true })
	if s := entry(t, res.Report, code.ConnectorID); s.Status != "partial" || !slices.Contains(s.Gaps, code.GapAnalyzerSkipped) {
		t.Fatalf("source %+v", s)
	}
	a := agentOf(t, res.Report, "Claude Code Action (claude)")
	if points(a, risk.FactorPrivileged) != 20 || len(a.Touches) != 2 || slices.Contains(a.NotChecked, "touches") {
		t.Errorf("touches %v, not checked %v", a.Touches, a.NotChecked)
	}
	a = agentOf(t, res.Report, "Warden (warden)")
	if len(a.Touches) != 0 || !slices.Contains(a.NotChecked, "touches") || !slices.Contains(a.NotChecked, risk.FactorPrivileged) {
		t.Errorf("touches %v, not checked %v", a.Touches, a.NotChecked)
	}
}

// At the pull request gate a workflow agent has changed when its events or its
// permissions have, not when its action was updated or its step moved.
func TestShapes_WorkflowAgent(t *testing.T) {
	shape := func(text string) string {
		res := discoverRepo(t, workflowRepo(t, map[string]string{"claude.yml": text}), func(o *Options) { o.ForGate = true })
		if len(res.HeadShapes) != 1 {
			t.Fatalf("shapes %v", res.HeadShapes)
		}
		for _, s := range res.HeadShapes {
			return s
		}
		return ""
	}
	was := shape(writesWorkflow)
	for name, tc := range map[string]struct {
		from, to string
		changed  bool
	}{
		"a new version": {"claude-code-action@v1", "claude-code-action@v2", false},
		"a step above":  {"      - uses: actions/checkout@v6\n", "      - uses: actions/checkout@v6\n      - run: ls\n", false},
		"a new event":   {"pull_request]", "pull_request_target]", true},
		"a new write":   {"issues: read", "issues: write", true},
	} {
		if now := shape(strings.Replace(writesWorkflow, tc.from, tc.to, 1)); (now != was) != tc.changed {
			t.Errorf("%s: changed %v, want %v", name, now != was, tc.changed)
		}
	}
}
