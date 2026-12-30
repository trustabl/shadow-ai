package risk

import (
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func TestManaged_TrustablHookIsThree(t *testing.T) {
	s, m := managedControl(Managed{AllRead: true, Hooks: []Hook{trustablHook}})
	if s != 3 || m != MechanismHooks {
		t.Errorf("got %d %q, want 3 hooks", s, m)
	}
}

func TestManaged_OtherEnforcementProgramIsTwo(t *testing.T) {
	s, m := managedControl(Managed{AllRead: true, Hooks: []Hook{otherHook}})
	if s != 2 || m != MechanismHooks {
		t.Errorf("got %d %q, want 2 hooks", s, m)
	}
}

func TestManaged_HookThatCannotBlockCountsForNothing(t *testing.T) {
	for _, p := range []Program{ProgramTrustabl, ProgramThirdParty} {
		s, _ := managedControl(Managed{AllRead: true, Hooks: []Hook{{CanBlock: false, Program: p}}})
		if s != 0 {
			t.Errorf("program %d: strength %d, want 0", p, s)
		}
	}
}

func TestManaged_UnknownProgramCountsForNothing(t *testing.T) {
	for _, p := range []Program{ProgramNone, Program(9), Program(-1)} {
		s, _ := managedControl(Managed{AllRead: true, Hooks: []Hook{{CanBlock: true, Program: p}}})
		if s != 0 {
			t.Errorf("program %d: strength %d, want 0", p, s)
		}
	}
}

func TestManaged_HooksOff(t *testing.T) {
	m := Managed{AllRead: true, HooksOff: true, Hooks: []Hook{trustablHook}}
	if s, _ := managedControl(m); s != 0 {
		t.Errorf("hooks off: strength %d, want 0", s)
	}
	m.DeniesWholeTool = true
	s, mech := managedControl(m)
	if s != 2 || mech != MechanismVendorPolicy {
		t.Errorf("hooks off with deny: got %d %q, want 2 vendor-policy", s, mech)
	}
}

func TestManaged_WholeToolDenyIsTwo(t *testing.T) {
	s, m := managedControl(Managed{AllRead: true, DeniesWholeTool: true})
	if s != 2 || m != MechanismVendorPolicy {
		t.Errorf("got %d %q, want 2 vendor-policy", s, m)
	}
}

func TestManaged_StrongestWins(t *testing.T) {
	s, m := managedControl(Managed{AllRead: true, Hooks: []Hook{trustablHook}, DeniesWholeTool: true})
	if s != 3 || m != MechanismHooks {
		t.Errorf("trustabl plus deny: got %d %q, want 3 hooks", s, m)
	}
	s, m = managedControl(Managed{AllRead: true, Hooks: []Hook{otherHook}, DeniesWholeTool: true})
	if s != 2 || m != MechanismHooks {
		t.Errorf("other plus deny: got %d %q, want 2 hooks", s, m)
	}
}

func TestStageOf(t *testing.T) {
	want := map[int]string{
		0: StageUnconstrained, 1: StageObserved, 2: StageConstrained,
		3: StageConstrained, 4: StageIsolated,
	}
	for s, w := range want {
		if got := stageOf(s); got != w {
			t.Errorf("stageOf(%d) = %q, want %q", s, got, w)
		}
	}
}

func TestControl_NoSourceMeansNotChecked(t *testing.T) {
	g := controlOf(Controls{})
	if g.strength != 0 || g.stage != "" || g.control != nil ||
		!reflect.DeepEqual(g.notChecked, []string{NotCheckedStage}) {
		t.Errorf("got %+v", g)
	}
}

func TestControl_ClaimedOnlyWhenEveryManagedSourceWasRead(t *testing.T) {
	g := controlOf(Controls{
		Managed: &Managed{AllRead: false, Hooks: []Hook{trustablHook}},
	})
	if g.strength != 0 || g.stage != "" || g.control != nil ||
		!reflect.DeepEqual(g.notChecked, []string{NotCheckedStage}) {
		t.Errorf("got %+v", g)
	}
}

func TestControl_NothingInForceIsServerPolicyNotVisible(t *testing.T) {
	g := controlOf(Controls{Managed: &Managed{AllRead: true}})
	if g.strength != 0 || g.stage != StageUnconstrained || g.control != nil ||
		!reflect.DeepEqual(g.notChecked, []string{NotCheckedServerPolicy}) {
		t.Errorf("got %+v", g)
	}
}

func TestControl_ManagedControlInForce(t *testing.T) {
	g := controlOf(Controls{
		Managed: &Managed{AllRead: true, Hooks: []Hook{trustablHook}},
	})
	if g.strength != 3 || g.stage != StageConstrained || len(g.notChecked) != 0 {
		t.Fatalf("got %+v", g)
	}
	if g.control == nil || *g.control != (schema.Control{Mechanism: "hooks", Strength: 3}) {
		t.Errorf("control = %+v", g.control)
	}
}

func TestControl_UnreadManagedWithNothingInForceIsNotChecked(t *testing.T) {
	g := controlOf(Controls{Managed: &Managed{}, Read: true})
	if g.strength != 0 || g.stage != "" || g.control != nil ||
		!reflect.DeepEqual(g.notChecked, []string{NotCheckedStage}) {
		t.Errorf("got %+v", g)
	}
}

func TestControl_UnreadManagedWithEnforcedControlKeepsStage(t *testing.T) {
	g := controlOf(Controls{
		Managed:  &Managed{},
		Read:     true,
		Enforced: []schema.Control{{Mechanism: "agt", Strength: 2}},
	})
	if g.stage != StageConstrained || len(g.notChecked) != 0 ||
		g.control == nil || *g.control != (schema.Control{Mechanism: "agt", Strength: 2}) {
		t.Errorf("got %+v", g)
	}
}

func TestControl_ReadWithNothingInForce(t *testing.T) {
	g := controlOf(Controls{Read: true})
	if g.strength != 0 || g.stage != StageUnconstrained || g.control != nil || len(g.notChecked) != 0 {
		t.Errorf("got %+v", g)
	}
}

func TestControl_EnforcedControls(t *testing.T) {
	cases := []struct {
		name string
		in   []schema.Control
		want schema.Control
		st   string
	}{
		{"agt", []schema.Control{{Mechanism: "agt", Strength: 2}}, schema.Control{Mechanism: "agt", Strength: 2}, StageConstrained},
		{"isolated", []schema.Control{{Mechanism: "hooks", Strength: 3}, {Mechanism: "openshell", Strength: 4}}, schema.Control{Mechanism: "openshell", Strength: 4}, StageIsolated},
		{"isolated reversed", []schema.Control{{Mechanism: "openshell", Strength: 4}, {Mechanism: "hooks", Strength: 3}}, schema.Control{Mechanism: "openshell", Strength: 4}, StageIsolated},
		{"tie", []schema.Control{{Mechanism: "mcp-gateway", Strength: 2}, {Mechanism: "agt", Strength: 2}}, schema.Control{Mechanism: "agt", Strength: 2}, StageConstrained},
		{"tie reversed", []schema.Control{{Mechanism: "agt", Strength: 2}, {Mechanism: "mcp-gateway", Strength: 2}}, schema.Control{Mechanism: "agt", Strength: 2}, StageConstrained},
	}
	for _, c := range cases {
		g := controlOf(Controls{Enforced: c.in})
		if g.stage != c.st || g.control == nil || *g.control != c.want || len(g.notChecked) != 0 {
			t.Errorf("%s: got %+v control %+v", c.name, g, g.control)
		}
	}
}

func TestControl_ManagedAndEnforced(t *testing.T) {
	g := controlOf(Controls{
		Managed:  &Managed{AllRead: true},
		Enforced: []schema.Control{{Mechanism: "agt", Strength: 2}},
	})
	if g.stage != StageConstrained || g.control == nil || *g.control != (schema.Control{Mechanism: "agt", Strength: 2}) {
		t.Errorf("got %+v", g)
	}
	if len(g.notChecked) != 0 {
		t.Errorf("notChecked = %v, want none", g.notChecked)
	}
}

// A control that only logs is one that was found, and it is not in force: what
// could still hide one that is stays named.
func TestControl_ObservedOnly(t *testing.T) {
	agt := schema.Control{Mechanism: "agt", Strength: 1}
	cases := map[string]struct {
		in         Controls
		want       *schema.Control
		stage      string
		notChecked []string
	}{
		"alone":           {Controls{Observed: []string{"agt"}}, &agt, StageObserved, nil},
		"with all read":   {Controls{Observed: []string{"agt"}, Read: true}, &agt, StageObserved, nil},
		"two":             {Controls{Observed: []string{"mcp-gateway", "agt"}}, &agt, StageObserved, nil},
		"managed, read":   {Controls{Observed: []string{"agt"}, Managed: &Managed{AllRead: true}}, &agt, StageObserved, []string{NotCheckedServerPolicy}},
		"managed, unread": {Controls{Observed: []string{"agt"}, Managed: &Managed{}}, nil, "", []string{NotCheckedStage}},
		"unknown":         {Controls{Observed: []string{"bogus", ""}}, nil, "", []string{NotCheckedStage}},
		"beside one in force": {Controls{Observed: []string{"agt"}, Enforced: []schema.Control{{Mechanism: "mcp-gateway", Strength: 2}}},
			&schema.Control{Mechanism: "mcp-gateway", Strength: 2}, StageConstrained, nil},
		"beside a managed hook": {Controls{Observed: []string{"agt"}, Managed: &Managed{AllRead: true, Hooks: []Hook{otherHook}}},
			&schema.Control{Mechanism: MechanismHooks, Strength: 2}, StageConstrained, nil},
	}
	for name, c := range cases {
		g := controlOf(c.in)
		if g.stage != c.stage || !reflect.DeepEqual(g.control, c.want) || !reflect.DeepEqual(g.notChecked, c.notChecked) {
			t.Errorf("%s: stage %q, control %+v, not checked %v", name, g.stage, g.control, g.notChecked)
		}
	}
}

func TestControl_IgnoresBadEnforced(t *testing.T) {
	bad := []schema.Control{
		{Mechanism: "agt", Strength: 0}, {Mechanism: "agt", Strength: 5}, {Mechanism: "agt", Strength: -1},
		{Mechanism: "bogus", Strength: 3}, {Mechanism: "", Strength: 3},
	}
	for _, b := range bad {
		g := controlOf(Controls{Enforced: []schema.Control{b}})
		if g.strength != 0 || g.stage != "" || g.control != nil ||
			!reflect.DeepEqual(g.notChecked, []string{NotCheckedStage}) {
			t.Errorf("%+v: got %+v", b, g)
		}
	}
}

func TestControl_NeverReservedFromManagedSettings(t *testing.T) {
	sets := [][]Hook{
		nil,
		{trustablHook},
		{otherHook},
		{{CanBlock: false, Program: ProgramTrustabl}},
		{{CanBlock: true}},
	}
	for _, hooks := range sets {
		for mask := 0; mask < 8; mask++ {
			m := Managed{AllRead: mask&1 != 0, HooksOff: mask&2 != 0, DeniesWholeTool: mask&4 != 0, Hooks: hooks}
			g := controlOf(Controls{Managed: &m})
			if g.strength != 0 && g.strength != 2 && g.strength != 3 {
				t.Errorf("%+v: strength %d", m, g.strength)
			}
			switch g.stage {
			case "", StageUnconstrained, StageConstrained:
			default:
				t.Errorf("%+v: stage %q", m, g.stage)
			}
		}
	}
}
