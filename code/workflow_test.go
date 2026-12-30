package code

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	workflowPath = ".github/workflows/review.yml"
	commitHex    = "0123456789abcdef0123456789abcdef01234567"
)

const claudeWorkflow = `# Answers a mention in an issue.
name: Claude
on:
  issue_comment:
    types: [created]
  pull_request_review_comment:
    types: [created]
permissions:
  contents: read
jobs:
  claude:
    if: contains(github.event.comment.body, '@claude')
    runs-on: ubuntu-latest
    permissions:
      contents: write
      pull-requests: write
      issues: read
      id-token: write
    steps:
      - uses: actions/checkout@v6
      - name: Answer
        uses: anthropics/claude-code-action@v1
        env:
          TEAM: PLANTED-env
        with:
          anthropic_api_key: ${{ secrets.PLANTED_KEY }}
          prompt: |
            PLANTED-prompt
            uses: openai/codex-action@v1
`

func one(t *testing.T, text string) Agent {
	t.Helper()
	agents, ok := workflowAgents(workflowPath, []byte(text), embeddedBundle(t))
	if len(agents) != 1 || !ok {
		t.Fatalf("%d agents, read %v", len(agents), ok)
	}
	return agents[0]
}

func TestWorkflowAgents(t *testing.T) {
	got := one(t, claudeWorkflow)
	want := Agent{
		ID: AgentID("claude-code-action", "workflow", workflowPath, "claude"), SDK: "anthropics/claude-code-action",
		Class: "workflow", Path: workflowPath, Name: "Claude Code Action (review)", StartLine: 21, Opaque: true, Privileged: true,
		Workflow: &Workflow{
			Job: "claude", Agent: "claude-code-action", Action: "anthropics/claude-code-action", Ref: "v1",
			Events: []string{"issue_comment", "pull_request_review_comment"},
			Writes: []string{"contents:write", "id-token:write", "pull-requests:write"}, PermissionsGiven: true,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v %+v\nwant %+v %+v", got, got.Workflow, want, want.Workflow)
	}
}

// Each text is a jobs block; %s stands for the action.
func TestWorkflowAgents_WaysToWriteAStep(t *testing.T) {
	for name, text := range map[string]string{
		"plain":           "jobs:\n  a:\n    steps:\n      - uses: openai/codex-action@v1\n",
		"single quotes":   "jobs:\n  a:\n    steps:\n      - uses: 'openai/codex-action@v1'\n",
		"double quotes":   "jobs:\n  a:\n    steps:\n      - uses: \"openai/codex-action@v1\"\n",
		"quoted key":      "jobs:\n  a:\n    steps:\n      - \"uses\": openai/codex-action@v1\n",
		"other case":      "jobs:\n  a:\n    steps:\n      - uses: OpenAI/Codex-Action@v1\n",
		"with a comment":  "jobs:\n  a:\n    steps:\n      - uses: openai/codex-action@v1 # v1.2.3\n",
		"pinned commit":   "jobs:\n  a:\n    steps:\n      - uses: openai/codex-action@" + commitHex + " # v1\n",
		"branch":          "jobs:\n  a:\n    steps:\n      - uses: openai/codex-action@feature/x\n",
		"list not indent": "jobs:\n  a:\n    steps:\n    - uses: openai/codex-action@v1\n",
		"flow":            "jobs: {a: {steps: [{uses: openai/codex-action@v1}]}}\n",
		"json":            `{"jobs": {"a": {"steps": [{"uses": "openai/codex-action@v1"}]}}}`,
		"alias":           "env:\n  agent: &agent openai/codex-action@v1\njobs:\n  a:\n    steps:\n      - uses: *agent\n",
		"windows lines":   "jobs:\r\n  a:\r\n    steps:\r\n      - uses: openai/codex-action@v1\r\n",
		"a mark at first": "\ufeffjobs:\n  a:\n    steps:\n      - uses: openai/codex-action@v1\n",
		"a return alone":  "jobs:\n  a:\n    steps:\n      # note\r      - uses: openai/codex-action@v1\n",
		"empty parts":     "jobs:\n  a:\n    steps:\n      - uses: openai//codex-action/@v1\n",
	} {
		t.Run(name, func(t *testing.T) {
			a := one(t, text)
			if a.Workflow.Agent != "codex-action" || a.SDK != "openai/codex-action" || a.Workflow.Job != "a" {
				t.Errorf("%+v %+v", a, a.Workflow)
			}
		})
	}
}

func TestWorkflowAgents_NoAgent(t *testing.T) {
	b := embeddedBundle(t)
	for name, text := range map[string]string{
		"empty":                    "",
		"commented out":            strings.ReplaceAll("\n"+claudeWorkflow, "\n", "\n# "),
		"no known action":          "jobs:\n  a:\n    steps:\n      - uses: actions/checkout@v6\n      - run: claude -p hi\n",
		"local action":             "jobs:\n  a:\n    steps:\n      - uses: ./anthropics/claude-code-action\n",
		"container":                "jobs:\n  a:\n    steps:\n      - uses: docker://openai/codex-action:v1\n",
		"named in a script":        "jobs:\n  a:\n    steps:\n      - run: |\n          uses: openai/codex-action@v1\n",
		"named in an input":        "jobs:\n  a:\n    steps:\n      - uses: acme/run@v1\n        with:\n          uses: openai/codex-action@v1\n",
		"called workflow":          "jobs:\n  a:\n    uses: acme/shared/.github/workflows/agent.yml@v1\n",
		"another job of the agent": "jobs:\n  activation:\n    steps:\n      - uses: github/gh-aw-actions/setup@v0\n",
	} {
		if agents, ok := workflowAgents(workflowPath, []byte(text), b); len(agents) != 0 || !ok {
			t.Errorf("%s: %d agents, read %v", name, len(agents), ok)
		}
	}
}

// A file that is odd, or too much to read, is never taken for one with no agent.
func TestWorkflowAgents_NotRead(t *testing.T) {
	step := "      - uses: openai/codex-action@v1\n"
	manyJobs := "x-steps: &all\n" + strings.Repeat("  - run: ls\n", 200) + "jobs:\n"
	for i := range 100 {
		manyJobs += fmt.Sprintf("  j%d:\n    steps: *all\n", i)
	}
	long := "      - uses: openai" + strings.Repeat("/", maxUsesLen) + "codex-action@v1\n"
	names := strings.Repeat("abcdefghijklmnopqrstuvwxyz", 3)
	var perms, events string
	for i := range maxWorkflowNames + 1 {
		perms += "      " + names[i%26:i/26+i%26+2] + ": write\n"
		events += "  " + names[i%26:i/26+i%26+2] + ":\n"
	}
	for name, tc := range map[string]struct {
		text  string
		found int
	}{
		"next line mark":     {"jobs:\n  a:\n    steps:\n" + step + "      # note\u0085" + step, 1},
		"line separator":     {"jobs:\n  a:\n    steps:\n" + step + "      # note\u2028" + step, 1},
		"paragraph mark":     {"jobs:\n  a:\n    steps:\n" + step + "      # note\u2029" + step, 1},
		"mark in the middle": {"jobs:\n  a:\n    steps:\n" + step + "\ufeff" + step, 1},
		"a comment only":     {"# note\u2028jobs:\n  a:\n    steps:\n" + step, 0},
		"a key in braces":    {"jobs: {a: {? steps: [{uses: openai/codex-action@v1}]}}\n", 0},
		"long uses":          {"jobs:\n  a:\n    steps:\n" + step + long, 1},
		"many permissions":   {"jobs:\n  a:\n    permissions:\n" + perms + "    steps:\n" + step + "  b:\n    steps:\n" + step, 1},
		"many for all jobs":  {"permissions:\n" + perms + "jobs:\n  a:\n    steps:\n" + step, 0},
		"many events":        {"on:\n" + events + "jobs:\n  a:\n    steps:\n" + step, 0},
		"markdown":           {"# Review\n\nUses the agent.\n", 0},
		"no jobs":            {"name: x\non: push\n", 0},
		"jobs is a list":     {"jobs:\n  - a\n", 0},
		"merge key":          {"jobs:\n  a:\n    <<: *base\n", 0},
		"tabs":               {"jobs:\n\ta:\n", 0},
		"tag":                {"jobs: !!map\n  a:\n", 0},
		"job is a name":      {"jobs:\n  a: b\n  c:\n    steps:\n" + step, 1},
		"bad job id":         {"jobs:\n  a b:\n    steps:\n" + step + "  c:\n    steps:\n" + step, 1},
		"steps is a name":    {"jobs:\n  a:\n    steps: x\n", 0},
		"step is a name":     {"jobs:\n  a:\n    steps:\n      - x\n" + step, 1},
		"too many agents":    {"jobs:\n  a:\n    steps:\n" + strings.Repeat(step, maxWorkflowAgents+1), maxWorkflowAgents},
		"too many by alias":  {manyJobs + "  z:\n    steps:\n" + step, 0},
	} {
		agents, ok := workflowAgents(workflowPath, []byte(tc.text), embeddedBundle(t))
		if ok || len(agents) != tc.found {
			t.Errorf("%s: %d agents, want %d, read %v", name, len(agents), tc.found, ok)
		}
	}
}

func TestWorkflowAgents_Permissions(t *testing.T) {
	for name, tc := range map[string]struct {
		workflow, job string
		want          []string
		given         bool
	}{
		"an identity only":      {"", "permissions: {contents: read, id-token: write}", []string{identityToken}, true},
		"not said":              {"", "", nil, false},
		"all write":             {"", "permissions: write-all", []string{"write-all"}, true},
		"all read":              {"", "permissions: read-all", nil, true},
		"none":                  {"", "permissions: {}", nil, true},
		"from the workflow":     {"permissions:\n  issues: write\n", "", []string{"issues:write"}, true},
		"the job's replace":     {"permissions:\n  issues: write\n", "permissions: {contents: read}", nil, true},
		"empty in the job":      {"permissions: write-all\n", "permissions:", nil, false},
		"several":               {"", "permissions: {pull-requests: write, contents: write, actions: none}", []string{"contents:write", "pull-requests:write"}, true},
		"a name of no use":      {"", "permissions: {'PLANTED x': write, issues: write}", []string{"issues:write"}, true},
		"a list":                {"", "permissions: [contents]", nil, false},
		"a word of another key": {"", "permissions: PLANTED", nil, false},
	} {
		a := one(t, tc.workflow+"jobs:\n  a:\n    "+tc.job+"\n    steps:\n      - uses: openai/codex-action@v1\n")
		if !reflect.DeepEqual(a.Workflow.Writes, tc.want) || a.Privileged != (len(tc.want) > 0 && tc.want[0] != identityToken) || !a.Opaque {
			t.Errorf("%s: writes %v, want %v (privileged %v, opaque %v)", name, a.Workflow.Writes, tc.want, a.Privileged, a.Opaque)
		}
		if a.Workflow.PermissionsGiven != tc.given {
			t.Errorf("%s: the file gives permissions: %v, want %v", name, a.Workflow.PermissionsGiven, tc.given)
		}
	}
}

func TestWorkflowAgents_Events(t *testing.T) {
	for on, want := range map[string][]string{
		"":                           nil,
		"on: push\n":                 {"push"},
		"'on': push\n":               {"push"},
		"on: [push, pull_request]\n": {"pull_request", "push"},
		"on:\n  - push\n  - push\n":  {"push"},
		"on:\n  schedule:\n    - cron: PLANTED\n  workflow_dispatch:\n": {"schedule", "workflow_dispatch"},
		"on: [PLANTED, push]\n":      {"push"},
		"on: 'PLANTED words here'\n": nil,
	} {
		a := one(t, on+"jobs:\n  a:\n    steps:\n      - uses: openai/codex-action@v1\n")
		if len(a.Workflow.Events)+len(want) > 0 && !reflect.DeepEqual(a.Workflow.Events, want) {
			t.Errorf("%q: %v, want %v", on, a.Workflow.Events, want)
		}
	}
}

// A compiled agentic workflow uses its action in several jobs and runs the
// agent in one.
func TestWorkflowAgents_OneJobRunsTheAgent(t *testing.T) {
	setup := "    steps:\n      - uses: github/gh-aw-actions/setup@" + commitHex + " # v0\n"
	agents, ok := workflowAgents(".github/workflows/triage.lock.yml",
		[]byte("jobs:\n  activation:\n"+setup+"  agent:\n"+setup+"  detection:\n"+setup), embeddedBundle(t))
	if !ok || len(agents) != 1 || agents[0].Workflow.Job != "agent" || agents[0].Name != "GitHub Agentic Workflows (triage)" {
		t.Errorf("read %v, agents %+v", ok, agents)
	}
}

func TestFind_Workflows(t *testing.T) {
	step := "      - uses: openai/codex-action@v1\n"
	root := writeRepo(t, map[string]string{
		workflowPath:                         claudeWorkflow,
		".github/workflows/fix.yaml":         "jobs:\n  b:\n    steps:\n" + step + "      - run: ls\n" + step + "  a:\n    steps:\n" + step,
		".github/workflows/sub/deep.yml":     claudeWorkflow, // GitHub reads no folder below
		".github/workflows/notes.md":         claudeWorkflow,
		"sub/.github/workflows/other.yml":    claudeWorkflow,
		".github/actions/agent/action.yml":   "runs:\n  steps:\n" + step,
		"docs/examples/workflow-example.yml": claudeWorkflow,
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range f.WorkflowAgents {
		got = append(got, fmt.Sprintf("%s:%d %s", a.Path, a.StartLine, a.ID))
	}
	a, b := AgentID("codex-action", "workflow", ".github/workflows/fix.yaml", "a"), AgentID("codex-action", "workflow", ".github/workflows/fix.yaml", "b")
	want := []string{
		".github/workflows/fix.yaml:4 " + b, ".github/workflows/fix.yaml:6 " + b + "-2", ".github/workflows/fix.yaml:9 " + a,
		workflowPath + ":21 " + AgentID("claude-code-action", "workflow", workflowPath, "claude"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if f.Candidate() {
		t.Error("workflow agents alone must not call for the Analyzer")
	}
	if !reflect.DeepEqual(f.Gaps, []string{GapWorkflowScriptsNotRead}) {
		t.Errorf("gaps %v", f.Gaps)
	}
}

func TestFind_WorkflowGaps(t *testing.T) {
	big := claudeWorkflow + strings.Repeat("# filler\n", 1<<17)
	for name, tc := range map[string]struct {
		files map[string]string
		found int
		want  []string
	}{
		"no workflow":  {map[string]string{"ci.yml": claudeWorkflow}, 0, nil},
		"no agent":     {map[string]string{workflowPath: "jobs:\n  a:\n    steps:\n      - run: ls\n"}, 0, []string{GapWorkflowScriptsNotRead}},
		"one is odd":   {map[string]string{workflowPath: claudeWorkflow, ".github/workflows/x.yml": "a: b: c\n"}, 1, []string{GapWorkflowFilesNotRead, GapWorkflowScriptsNotRead}},
		"one is large": {map[string]string{workflowPath: big}, 0, []string{schema.GapSkippedCap, GapWorkflowFilesNotRead, GapWorkflowScriptsNotRead}},
	} {
		f, err := find(context.Background(), writeRepo(t, tc.files), embeddedBundle(t), DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if len(f.WorkflowAgents) != tc.found || !reflect.DeepEqual(f.Gaps, tc.want) {
			t.Errorf("%s: %d agents, gaps %v, want %d, %v", name, len(f.WorkflowAgents), f.Gaps, tc.found, tc.want)
		}
	}

	files := map[string]string{}
	for i := range maxWorkflowFiles + 1 {
		files[fmt.Sprintf(".github/workflows/w%04d.yml", i)] = "jobs: {a: {steps: [{uses: openai/codex-action@v1}]}}\n"
	}
	f, err := find(context.Background(), writeRepo(t, files), embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.WorkflowAgents) != maxWorkflowFiles || !reflect.DeepEqual(f.Gaps, []string{GapWorkflowFilesNotRead, GapWorkflowScriptsNotRead}) {
		t.Errorf("too many files: %d agents, gaps %v", len(f.WorkflowAgents), f.Gaps)
	}
}

// A repo whose only agents are in workflow files needs no Analyzer, and its
// agents have owners like any other.
func TestScan_WorkflowAgentsOnly(t *testing.T) {
	root := writeRepo(t, map[string]string{workflowPath: claudeWorkflow, ".github/CODEOWNERS": "/.github/ dana@corp.test\n"})
	log := filepath.Join(t.TempDir(), "log")
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_LOG": log})
	res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: root, Name: "github.com/acme/agents"}))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Analyzer != AnalyzerNotNeeded || r.Candidate != nil || len(r.Agents) != 1 || len(readLog(t, log)) != 0 {
		t.Fatalf("%+v", r)
	}
	if want := (OwnerClaim{Via: ViaCodeOwners, Person: "dana@corp.test", OwnerLooked: true}); r.Agents[0].Owner != want {
		t.Errorf("owner %+v", r.Agents[0].Owner)
	}
}

// With an agent framework in the repo too, the workflow agents stand beside
// what the Analyzer finds, and stay when it does not run.
func TestScan_WorkflowAgentsBesideTheAnalyzer(t *testing.T) {
	root := scanFixture(t)
	p := filepath.Join(root, filepath.FromSlash(workflowPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(claudeWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": fixtureJSONPath(t)})
	for _, tc := range []struct {
		noAnalyze bool
		agents    int
	}{{false, 6}, {true, 1}} {
		o := scanOpts(t, exe, RepoInput{Path: root, Local: true})
		o.NoAnalyze = tc.noAnalyze
		res, err := Scan(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		r := res.Repos[0]
		if len(r.Agents) != tc.agents || (r.Candidate != nil) != tc.noAnalyze || r.Agents[tc.agents-1].Workflow == nil {
			t.Errorf("no analyze %v: %d agents, candidate %+v", tc.noAnalyze, len(r.Agents), r.Candidate)
		}
	}
}

func workflowReport(t *testing.T, files map[string]string) *schema.Report {
	t.Helper()
	res, err := Scan(context.Background(), scanOpts(t, "", RepoInput{Path: writeRepo(t, files), Name: "github.com/acme/agents"}))
	if err != nil {
		t.Fatal(err)
	}
	r, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	return r
}

func TestBuildReport_WorkflowAgent(t *testing.T) {
	r := workflowReport(t, map[string]string{workflowPath: claudeWorkflow, ".github/CODEOWNERS": "* dana@corp.test\n"})
	fp := repoKey + ":" + workflowPath + "#" + AgentID("claude-code-action", "workflow", workflowPath, "claude")
	if len(r.Observations) != 2 {
		t.Fatalf("%d observations", len(r.Observations))
	}
	for i, want := range []schema.Evidence{
		{"kind": "repo_file", "path": workflowPath, "start_line": 21, "sdk": "anthropics/claude-code-action"},
		{"kind": "platform_record", "platform": "github-actions", "agent_id": "claude", "built_with": "claude-code-action",
			"channels": []string{"issue-comment", "pull-request-review-comment"}, "versions": []string{"v1"}},
	} {
		o := r.Observations[i]
		if !reflect.DeepEqual(o.Evidence, want) {
			t.Errorf("evidence %d: %v, want %v", i, o.Evidence, want)
		}
		if o.Kind != schema.KindAgent || o.AgentType != "code_agent" || o.Fingerprint != fp || o.Name != "Claude Code Action (review)" ||
			o.Person != "dana@corp.test" || !reflect.DeepEqual(o.Keys, []string{repoKey, fp}) {
			t.Errorf("observation %d: %+v", i, o)
		}
	}
	// The standing limit is said, and leaves the source read in full.
	if s := r.Sources[0]; s.Status != "used" || !reflect.DeepEqual(s.Gaps, []string{GapWorkflowScriptsNotRead}) {
		t.Errorf("source %+v", s)
	}
}

// Nothing of a step but the action's own name reaches the report.
func TestBuildReport_WorkflowKeepsNoValue(t *testing.T) {
	r := workflowReport(t, map[string]string{
		workflowPath: claudeWorkflow,
		".github/workflows/b.yml": "name: PLANTED\nrun-name: PLANTED\non: [push, PLANTED]\nenv: {PLANTED: PLANTED}\npermissions: {PLANTED: write}\n" +
			"jobs:\n  a:\n    name: PLANTED\n    runs-on: PLANTED\n    env: {A: PLANTED}\n    steps:\n" +
			"      - {name: PLANTED, id: PLANTED, if: PLANTED, uses: openai/codex-action@v1, env: {A: PLANTED}, with: {prompt: PLANTED}}\n",
	})
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Observations) != 4 || strings.Contains(string(raw), "PLANTED") {
		t.Errorf("%d observations: %s", len(r.Observations), raw)
	}
}

// Updating the action, or moving the step, leaves the agent the same one.
func TestBuildReport_WorkflowAgentIDIsStable(t *testing.T) {
	fingerprint := func(text string) (string, any) {
		r := workflowReport(t, map[string]string{workflowPath: text})
		if len(r.Observations) != 2 {
			t.Fatalf("%d observations", len(r.Observations))
		}
		return r.Observations[0].Fingerprint, r.Observations[1].Evidence["versions"]
	}
	was, v := fingerprint(claudeWorkflow)
	if !reflect.DeepEqual(v, []string{"v1"}) {
		t.Errorf("versions %v", v)
	}
	for ref, want := range map[string]any{
		commitHex:          []string{commitHex[:12]},
		"v1.2.3":           []string{"v1.2.3"},
		"feature/fix-this": nil, // the schema takes no slash in a version
	} {
		now, v := fingerprint("# moved\n\n" + strings.Replace(claudeWorkflow, "claude-code-action@v1", "claude-code-action@"+ref, 1))
		if now != was {
			t.Errorf("%s: fingerprint %s, want %s", ref, now, was)
		}
		if want == nil && v != nil || want != nil && !reflect.DeepEqual(v, want) {
			t.Errorf("%s: versions %v, want %v", ref, v, want)
		}
	}
}

// An odd workflow file is named as a gap and does not make the source partial,
// so what is known about every other agent stays.
func TestBuildReport_OddWorkflowLeavesTheSourceUsed(t *testing.T) {
	r := workflowReport(t, map[string]string{workflowPath: claudeWorkflow, ".github/workflows/x.yml": "a: b: c\n"})
	want := []string{GapWorkflowFilesNotRead, GapWorkflowScriptsNotRead}
	if s := r.Sources[0]; s.Status != "used" || !reflect.DeepEqual(s.Gaps, want) || !reflect.DeepEqual(*r.NotCovered, want) {
		t.Errorf("source %+v, not covered %v", s, r.NotCovered)
	}
}

// A job id the schema refuses costs the record of that job, and nothing that is
// known of another agent.
func TestBuildReport_RefusedJobLeavesTheSourceUsed(t *testing.T) {
	r := workflowReport(t, map[string]string{
		workflowPath:              claudeWorkflow,
		".github/workflows/b.yml": "jobs:\n  sk-abcdefghij0123456789abcdefghij:\n    steps:\n      - uses: openai/codex-action@v1\n",
	})
	want := []string{GapWorkflowFilesNotRead, GapWorkflowScriptsNotRead}
	if s := r.Sources[0]; len(r.Observations) != 3 || s.Status != "used" || !reflect.DeepEqual(s.Gaps, want) {
		t.Errorf("%d observations, source %+v", len(r.Observations), s)
	}
}

// Many workflow files cannot push another agent out of the report.
func TestBuildReport_WorkflowAgentsGiveWay(t *testing.T) {
	flow := func(i int) Agent {
		p := fmt.Sprintf(".github/workflows/w%04d.yml", i)
		return Agent{ID: AgentID("codex-action", workflowClass, p, "a"), SDK: "openai/codex-action", Class: workflowClass, Path: p,
			Name: "Codex", StartLine: 4, Opaque: true, Workflow: &Workflow{Job: "a", Agent: "codex-action", Action: "openai/codex-action", Ref: "v1"}}
	}
	inCode := func(i int) Agent {
		p := fmt.Sprintf("src/a%04d.py", i)
		return Agent{ID: AgentID("openai_agents", "Agent", p, "a"), SDK: "openai_agents", Class: "Agent", Path: p, Name: "a", StartLine: 1}
	}
	most := schema.MaxObservations
	for name, tc := range map[string]struct {
		flows, others, wantFlows, wantOthers int
		status                               string
		gaps                                 []string
	}{
		"room for all":       {10, 10, 20, 10, "used", nil},
		"too many workflows": {most, 3, most - 4, 3, "used", []string{GapWorkflowFilesNotRead}},
		"no room for them":   {3, most, 0, most, "used", []string{GapWorkflowFilesNotRead}},
		"too many others":    {3, most + 1, 0, most, "partial", []string{schema.GapSkippedCap, GapWorkflowFilesNotRead}},
	} {
		var agents []Agent
		for i := range tc.flows {
			agents = append(agents, flow(i))
		}
		for i := range tc.others {
			agents = append(agents, inCode(i))
		}
		r, err := BuildReport(oneRepo(agents...), reportMeta)
		if err != nil {
			t.Fatal(err)
		}
		checkClean(t, r)
		flows, others := 0, 0
		for _, o := range r.Observations {
			if strings.Contains(o.Fingerprint, ".github/") {
				flows++
			} else {
				others++
			}
		}
		if s := r.Sources[0]; flows != tc.wantFlows || others != tc.wantOthers || s.Status != tc.status || !reflect.DeepEqual(s.Gaps, tc.gaps) {
			t.Errorf("%s: %d from workflows, %d others, source %+v", name, flows, others, s)
		}
	}
}

// Arbitrary bytes never panic, run away or put more than the limit in a report.
func FuzzWorkflowAgents(f *testing.F) {
	b, err := signatures.Embedded()
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{claudeWorkflow, "jobs: {a: {steps: [{uses: openai/codex-action@v1}]}}", "jobs:\n  a: &a\n    steps:\n      - uses: x\n  b: *a\n", "on: push"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		agents, _ := workflowAgents(workflowPath, data, b)
		if len(agents) > maxWorkflowAgents {
			t.Fatalf("%d agents", len(agents))
		}
		for _, a := range agents {
			if !jobIDShape.MatchString(a.Workflow.Job) || a.Workflow.Action == "" {
				t.Fatalf("%+v", a.Workflow)
			}
		}
	})
}
