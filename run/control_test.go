package run

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/correlate"
	"github.com/trustabl/shadow-ai/endpoint"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

var (
	agtEnforced = []code.Control{{Mechanism: "agt", Enforced: true, Path: "src/gov.py"}}
	agtLogs     = []code.Control{{Mechanism: "agt", Path: "policies/agent.yaml"}}
)

// A policy toolkit in an agent's code is its control: in force when it blocks,
// observed when it only logs. An agent with none reads as not checked, because
// the code scan looks for no other control.
func TestBuild_ControlInCode(t *testing.T) {
	b := embeddedBundle(t)
	at := bundleDay(t, b).AddDate(0, 0, 3)
	const repo = "repo:github.com/acme/a"
	row := func(kind, role string) schema.Observation {
		return schema.Observation{SchemaVersion: schema.Version2, Collector: "night", ObservedAt: at.Format(time.RFC3339),
			Kind: kind, Source: repo, Connector: code.ConnectorID, Role: role, Confidence: 100}
	}
	cases := []struct {
		name, sdk string
		in        []code.Control
		want      *schema.Control
		stage     string
		action    string
		points    int
	}{
		{"enforced", "openai_agents", agtEnforced, &schema.Control{Mechanism: "agt", Strength: 2}, risk.StageConstrained, risk.ActionManageInTrustabl, 10},
		{"logs", "openai_agents", agtLogs, &schema.Control{Mechanism: "agt", Strength: 1}, risk.StageObserved, risk.ActionMoveToConstrain, 10},
		{"none", "openai_agents", nil, nil, "", risk.ActionMoveToConstrain, 20},
		// Nothing else is known to hold an agent of this framework: AGT can.
		{"enforced, no other place", "pydantic_ai", agtEnforced, &schema.Control{Mechanism: "agt", Strength: 2}, risk.StageConstrained, risk.ActionManageInTrustabl, 10},
		{"none, no place", "pydantic_ai", nil, nil, "", risk.ActionProposeIsolation, 20},
	}
	g := Gathered{
		At: at, RunID: strings.Repeat("0a", 16), Collector: "night", ToolVersion: "9.9.9",
		Bundle: b, State: state.New(), Catalog: catalogOf(), InCode: map[string]code.Agent{},
	}
	for _, c := range cases {
		o := row(schema.KindAgent, schema.RoleFound)
		o.Layer, o.AgentType, o.Name = 1, "code_agent", c.name
		o.Fingerprint = repo + ":src/a.py#" + strings.NewReplacer(" ", "-", ",", "").Replace(c.name)
		o.Keys = []string{repo, o.Fingerprint}
		o.Evidence = schema.Evidence{"kind": "repo_file", "language": "python", "path": "src/a.py", "sdk": c.sdk, "start_line": 3}
		g.Observations = append(g.Observations, o)
		g.InCode[o.Fingerprint] = code.Agent{SDK: c.sdk, Controls: c.in}
		for _, ctl := range c.in {
			co := row(schema.KindControl, schema.RoleControl)
			co.Keys = []string{o.Fingerprint}
			co.Evidence = schema.Evidence{"kind": "repo_file", "path": ctl.Path}
			co.Attributes = schema.Attributes{"mechanism": ctl.Mechanism, "strength": 1, "mode": "observe", "target": o.Fingerprint}
			if ctl.Enforced {
				co.Attributes["strength"], co.Attributes["mode"] = 2, "enforce"
			}
			g.Observations = append(g.Observations, co)
		}
	}
	for range g.Observations {
		g.From = append(g.From, Source{ID: code.ConnectorID, Looked: true})
	}
	g.Sources = []schema.SourceEntry{report.SourceEntry(codeInfo(), connector.Result{ID: code.ConnectorID, Status: connector.StatusUsed}, "")}

	built := buildOf(t, g)
	if len(built.Report.Agents) != len(cases) {
		t.Fatalf("%d agents, want %d: a control makes none", len(built.Report.Agents), len(cases))
	}
	for _, c := range cases {
		a := agentOf(t, built.Report, c.name)
		if !reflect.DeepEqual(a.Control, c.want) || a.Stage != c.stage || a.Action != c.action || points(a, risk.FactorNoContract) != c.points {
			t.Errorf("%s: control %+v, stage %q, action %q, factors %v", c.name, a.Control, a.Stage, a.Action, a.Factors)
		}
		if slices.Contains(a.NotChecked, risk.NotCheckedStage) != (c.want == nil) {
			t.Errorf("%s: not checked %v", c.name, a.NotChecked)
		}
		if len(a.Observations) != 1+len(c.in) {
			t.Errorf("%s: %d observations, want its own and its control's", c.name, len(a.Observations))
		}
	}
	raw, err := report.JSON(built.Report)
	if err != nil {
		t.Fatal(err)
	}
	if _, refused := schema.ParseReport(raw, at); len(refused) > 0 {
		t.Errorf("the report does not read back: %+v", refused)
	}
}

// One record can stand for more than one agent in code. The one that is held
// least decides.
func TestCodeControls_WeakestOfARecord(t *testing.T) {
	enforced, logs := code.Agent{Controls: agtEnforced}, code.Agent{Controls: agtLogs}
	for name, c := range map[string]struct {
		in       []code.Agent
		enforced []schema.Control
		observed []string
	}{
		"no agent in code": {nil, nil, nil},
		"both enforced":    {[]code.Agent{enforced, enforced}, []schema.Control{{Mechanism: "agt", Strength: 2}}, nil},
		"one logs":         {[]code.Agent{enforced, logs}, nil, []string{"agt"}},
		"the first logs":   {[]code.Agent{logs, enforced}, nil, []string{"agt"}},
		"one has none":     {[]code.Agent{enforced, {}}, nil, nil},
		"first has none":   {[]code.Agent{{}, enforced}, nil, nil},
		"in a workflow":    {[]code.Agent{enforced, {Workflow: &code.Workflow{}}}, nil, nil},
	} {
		got, observed := codeControls(c.in)
		if !slices.Equal(got, c.enforced) || !slices.Equal(observed, c.observed) {
			t.Errorf("%s: enforced %+v, observed %v", name, got, observed)
		}
	}
}

// What the managed settings run on a machine is in force, or only observed.
func TestBuild_ToolkitOnAMachine(t *testing.T) {
	b := embeddedBundle(t)
	agt := func(target string, strength int, logs bool) endpoint.Control {
		return endpoint.Control{Client: "claude", Mechanism: "agt", Target: target, Strength: strength, LogsOnly: logs,
			Evidence: "/Library/Application Support/ClaudeCode/managed-settings.json"}
	}
	const claude = "process-name:claude"
	hook := endpoint.Control{Client: "claude", Mechanism: "hooks", Target: claude, Strength: 2, Evidence: agt("", 0, false).Evidence}
	for name, c := range map[string]struct {
		in         []endpoint.Control
		want       *schema.Control
		stage      string
		notChecked string
	}{
		"enforced":                 {[]endpoint.Control{agt(claude, 2, false)}, &schema.Control{Mechanism: "agt", Strength: 2}, risk.StageConstrained, ""},
		"logs":                     {[]endpoint.Control{agt(claude, 1, true)}, &schema.Control{Mechanism: "agt", Strength: 1}, risk.StageObserved, risk.NotCheckedServerPolicy},
		"logs, and a hook enforce": {[]endpoint.Control{agt(claude, 1, true), hook}, &schema.Control{Mechanism: "hooks", Strength: 2}, risk.StageConstrained, ""},
		"on another agent":         {[]endpoint.Control{agt("process-name:codex", 2, false)}, nil, risk.StageUnconstrained, risk.NotCheckedServerPolicy},
	} {
		res := workedMachine(b)
		res.Controls = c.in
		a := buildMachine(t, res, b, false)
		if !reflect.DeepEqual(a.Control, c.want) || a.Stage != c.stage || slices.Contains(a.NotChecked, risk.NotCheckedStage) {
			t.Errorf("%s: control %+v, stage %q, not checked %v", name, a.Control, a.Stage, a.NotChecked)
		}
		if got := slices.Contains(a.NotChecked, risk.NotCheckedServerPolicy); got != (c.notChecked != "") {
			t.Errorf("%s: not checked %v", name, a.NotChecked)
		}
	}
}

// The row of a control says nothing of an owner, so an owner no scan looked for
// stays not checked.
func TestFromRepo_ControlSaysNothingOfAnOwner(t *testing.T) {
	const fp = "repo:github.com/acme/a:src/a.py#agt_1"
	claims := map[string]code.OwnerClaim{fp: {}}
	agent := schema.Observation{Kind: schema.KindAgent, Fingerprint: fp}
	control := schema.Observation{Kind: schema.KindControl, Keys: []string{fp}}
	part := schema.Observation{Kind: schema.KindPart}
	src := Source{ID: repos.GitHubID, Looked: true}
	for name, c := range map[string]struct {
		obs  schema.Observation
		want bool
	}{"agent": {agent, false}, "control": {control, false}, "part": {part, true}} {
		if got := fromRepo(src, c.obs, claims, true); got.Looked != c.want || got.ID != src.ID {
			t.Errorf("%s: %+v", name, got)
		}
	}
	claims[fp] = code.OwnerClaim{Via: code.ViaCodeOwners, Person: "dana@corp.test", OwnerLooked: true}
	want := Source{ID: repos.GitHubID, Looked: true, Claim: correlate.Claim{Via: code.ViaCodeOwners, Person: "dana@corp.test"}}
	if got := fromRepo(src, agent, claims, true); !reflect.DeepEqual(got, want) {
		t.Errorf("with an owner: %+v", got)
	}
	if got := fromRepo(src, agent, claims, false); got.Looked {
		t.Error("a pass that was not read in full looked for an owner")
	}
}
