package run

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

func TestChanged(t *testing.T) {
	head := map[string]string{"a": "s1", "b": "s2", "c": "s3"}
	base := map[string]string{"a": "s1", "b": "s9", "d": "s4"}
	got := slices.Sorted(maps.Keys(Changed(head, base)))
	if !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("changed = %v, want [b c]", got)
	}
}

func TestShapes_IgnoresLines(t *testing.T) {
	obs := func(fp string) []schema.Observation {
		return []schema.Observation{{Kind: schema.KindAgent, Connector: code.ConnectorID, Fingerprint: fp}}
	}
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	at := func(start, end int, tools ...string) map[string]code.Agent {
		return map[string]code.Agent{fp: {Path: "src/a.py", StartLine: start, EndLine: end, Tools: tools}}
	}
	one := Shapes(obs(fp), at(10, 20, "read", "write"))
	two := Shapes(obs(fp), at(30, 40, "write", "read"))
	three := Shapes(obs(fp), at(10, 20, "read", "write", "shell"))
	if one[fp] == "" || one[fp] != two[fp] {
		t.Fatalf("moved agent changed shape: %q vs %q", one[fp], two[fp])
	}
	if one[fp] == three[fp] {
		t.Fatal("an added tool did not change the shape")
	}
}

// Taking a policy off an agent, or letting it only log, changes the agent.
// Moving the code that calls it does not.
func TestShapes_Controls(t *testing.T) {
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	shape := func(controls ...code.Control) string {
		return Shapes([]schema.Observation{{Kind: schema.KindAgent, Connector: code.ConnectorID, Fingerprint: fp}},
			map[string]code.Agent{fp: {Path: "src/a.py", Controls: controls}})[fp]
	}
	enforced := shape(code.Control{Mechanism: "agt", Enforced: true, Path: "src/gov.py"})
	if enforced == shape() {
		t.Error("an agent that lost its control has the same shape")
	}
	if enforced == shape(code.Control{Mechanism: "agt", Path: "src/gov.py"}) {
		t.Error("an agent whose control only logs now has the same shape")
	}
	if enforced != shape(code.Control{Mechanism: "agt", Enforced: true, Path: "src/moved.py"}) {
		t.Error("an agent whose control moved has another shape")
	}
}

func TestObservationAnchor(t *testing.T) {
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	got, ok := ObservationAnchor(schema.Observation{Kind: schema.KindAgent, Connector: code.ConnectorID, Fingerprint: fp})
	if !ok || got != fp {
		t.Fatalf("agent anchor = %q, %v", got, ok)
	}
	part := schema.Observation{Kind: schema.KindPart, Connector: code.ConnectorID, Source: "repo:github.com/acme/a",
		Attributes: schema.Attributes{"part_type": "hook", "client": "claude-code", "scope": "project", "name": "audit"}}
	got, ok = ObservationAnchor(part)
	if want := "part:repo:github.com/acme/a:claude-code:hook:project:audit"; !ok || got != want {
		t.Fatalf("part anchor = %q, %v, want %q", got, ok, want)
	}
	if _, ok := ObservationAnchor(schema.Observation{Kind: schema.KindAgent, Connector: "github", Fingerprint: fp}); ok {
		t.Fatal("an agent of another connector has an anchor")
	}
	if _, ok := ObservationAnchor(schema.Observation{Kind: schema.KindAgent, Connector: code.ConnectorID}); ok {
		t.Fatal("an agent with no fingerprint has an anchor")
	}
}

func TestBuild_GateScoresWithoutAge(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	obs := schema.Observation{
		SchemaVersion: schema.Version2, Collector: "night",
		ObservedAt: at.AddDate(0, 0, -400).Format(time.RFC3339),
		Kind:       schema.KindAgent, Source: "repo:github.com/acme/a", Layer: 1, AgentType: "code_agent",
		Name: "a", Fingerprint: fp, Confidence: 100, Connector: code.ConnectorID,
		Evidence: schema.Evidence{"kind": "repo_file", "language": "python", "path": "src/a.py",
			"sdk": "openai_agents", "start_line": 3},
		Role: schema.RoleFound, Keys: []string{"repo:github.com/acme/a", fp},
	}
	g := Gathered{
		At: at, RunID: "run-1", Collector: "night", ToolVersion: "9.9.9",
		Bundle: b, State: state.New(), Catalog: catalogOf(),
		Observations: []schema.Observation{obs},
		From:         []Source{{ID: code.ConnectorID, Looked: true}},
		Sources: []schema.SourceEntry{report.SourceEntry(codeInfo(),
			connector.Result{ID: code.ConnectorID, Status: connector.StatusUsed}, "")},
		InCode:  map[string]code.Agent{fp: {Privileged: true, Findings: schema.Findings{High: 1}}},
		ForGate: true,
	}
	built, err := Build(g, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(built.Report.Agents) != 1 || len(built.Gate) != 1 {
		t.Fatalf("agents %d, gate %d", len(built.Report.Agents), len(built.Gate))
	}
	hasAge := func(a schema.Agent) bool {
		for _, f := range a.Factors {
			if f.Factor == risk.FactorTimeUngoverned {
				return true
			}
		}
		return false
	}
	if !hasAge(built.Report.Agents[0]) {
		t.Fatal("the report's agent has no time_ungoverned factor")
	}
	ga := built.Gate[0]
	if hasAge(ga.Agent) {
		t.Fatal("the gate's agent has a time_ungoverned factor")
	}
	if !slices.Equal(ga.Anchors, []string{fp}) {
		t.Fatalf("anchors = %v", ga.Anchors)
	}
	if !slices.Equal(ga.Agent.Risks, built.Report.Agents[0].Risks) || len(ga.Agent.Risks) == 0 {
		t.Fatalf("risks = %+v", ga.Agent.Risks)
	}
	for _, n := range built.Report.Agents[0].NotChecked {
		if n != "stage" && n != "server_policy" && !slices.Contains(ga.Agent.NotChecked, n) {
			t.Fatalf("not checked lost %q: %v", n, ga.Agent.NotChecked)
		}
	}
	// Without ForGate nothing extra is built.
	g.ForGate = false
	if built, err = Build(g, nil); err != nil || built.Gate != nil {
		t.Fatalf("gate without ForGate: %v, %v", built.Gate, err)
	}
}

func TestBaseShapes_CleansUp(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "a.py", "print(1)")
	base := commit(t, dir, "base")

	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMPDIR", tmp)
	b := embeddedBundle(t)
	opts := BaseOptions{
		Bundle: b, NoAnalyze: true, Now: bundleDay(t, b).AddDate(0, 0, 3),
		Collector: "night", ToolVersion: "1.0.0", RunID: strings.Repeat("ab", 16),
	}
	opts.Repos = []BaseRepo{{Path: dir, Name: "github.com/acme/a", Commit: base}}
	if _, _, err := BaseShapes(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("%d entries left in the temporary folder after a scan", len(left))
	}
	// A commit that is not in the repo fails, and still leaves nothing behind.
	opts.Repos = []BaseRepo{{Path: dir, Name: "github.com/acme/a", Commit: strings.Repeat("0", 40)}}
	if _, _, err := BaseShapes(t.Context(), opts); err == nil {
		t.Fatal("a missing commit was read")
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("%d entries left in the temporary folder after an error", len(left))
	}
}

func TestBaseShapes_Incomplete(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "requirements.txt", "openai-agents\n")
	id := commit(t, dir, "base")
	b := embeddedBundle(t)
	_, incomplete, err := BaseShapes(t.Context(), BaseOptions{
		Repos: []BaseRepo{
			{Path: dir, Name: "github.com/acme/a", Commit: id, HeadAnalyzer: code.AnalyzerOK},
			{Path: dir, Name: "github.com/acme/b", Commit: id, HeadAnalyzer: code.AnalyzerSkipped},
		},
		Bundle: b, NoAnalyze: true, Now: bundleDay(t, b).AddDate(0, 0, 3),
		Collector: "night", ToolVersion: "1.0.0", RunID: strings.Repeat("ab", 16),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(incomplete, []string{"github.com/acme/a"}) {
		t.Fatalf("incomplete = %v", incomplete)
	}
}

func TestBaseShapes_CapHitIsIncomplete(t *testing.T) {
	dir := newRepo(t)
	put(t, dir, "requirements.txt", "openai-agents\n")
	put(t, dir, "a.py", "print(1)")
	id := commit(t, dir, "base")
	b := embeddedBundle(t)
	_, incomplete, err := BaseShapes(t.Context(), BaseOptions{
		Repos:  []BaseRepo{{Path: dir, Name: "github.com/acme/a", Commit: id}},
		Bundle: b, NoAnalyze: true, Now: bundleDay(t, b).AddDate(0, 0, 3),
		Collector: "night", ToolVersion: "1.0.0", RunID: strings.Repeat("ab", 16),
		maxFiles: 1,
	})
	if err != nil {
		t.Fatalf("a cap hit failed the run: %v", err)
	}
	if !slices.Equal(incomplete, []string{"github.com/acme/a"}) {
		t.Fatalf("incomplete = %v", incomplete)
	}
}
