package risk

import (
	"reflect"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

func machineFacts() Facts {
	return Facts{
		AgentType: "coding_agent", OnPersonsMachine: true, EnforcementPoint: true,
		RuntimeKnown: true, Owner: OwnerStrong,
		Controls:   Controls{Managed: &Managed{AllRead: true}},
		Privileged: NoneFound, SensitiveReach: Found,
		FirstSeen: testNow, Confidence: 95,
	}
}

func TestAssess_WorkedExampleOnAMachine(t *testing.T) {
	r := Assess(machineFacts(), testNow)
	if r.Score != 48 || r.Band != BandMedium || !r.Partial {
		t.Errorf("got score %d band %q partial %v", r.Score, r.Band, r.Partial)
	}
	want := []string{FactorActiveRisk, NotCheckedServerPolicy}
	if !reflect.DeepEqual(r.NotChecked, want) {
		t.Errorf("NotChecked = %v, want %v", r.NotChecked, want)
	}
	if r.Stage != StageUnconstrained || r.Control != nil {
		t.Errorf("stage %q control %v", r.Stage, r.Control)
	}
	if r.Isolation == nil || *r.Isolation != (schema.Isolation{Level: 2}) {
		t.Errorf("isolation = %v", r.Isolation)
	}
	if r.Action != ActionMoveToConstrain {
		t.Errorf("action = %q", r.Action)
	}
}

func TestAssess_NothingKnownNeverReadsClean(t *testing.T) {
	r := Assess(Facts{Confidence: 100}, testNow)
	if r.Score != 60 || r.Band != BandMedium || !r.Partial {
		t.Errorf("got score %d band %q partial %v", r.Score, r.Band, r.Partial)
	}
	got := factorsOf(r.Factors)
	want := map[string]int{FactorNoOwner: 20, FactorNoContract: 20, FactorTimeUngoverned: 20}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("factors = %v, want %v", got, want)
	}
	nc := []string{FactorPrivileged, FactorSensitiveReach, FactorActiveRisk, NotCheckedStage}
	if !reflect.DeepEqual(r.NotChecked, nc) {
		t.Errorf("NotChecked = %v, want %v", r.NotChecked, nc)
	}
	if r.Stage != "" || r.Control != nil {
		t.Errorf("stage %q control %v", r.Stage, r.Control)
	}
	if r.Isolation == nil || *r.Isolation != (schema.Isolation{Level: 1}) {
		t.Errorf("isolation = %v", r.Isolation)
	}
	if r.Action != ActionProposeIsolation {
		t.Errorf("action = %q", r.Action)
	}
}

func TestAssess_ConstrainedByTrustablPolicy(t *testing.T) {
	f := machineFacts()
	f.Controls = Controls{Managed: &Managed{AllRead: true, Hooks: []Hook{trustablHook}}}
	r := Assess(f, testNow)
	got := factorsOf(r.Factors)
	if _, ok := got[FactorNoContract]; ok {
		t.Errorf("no_contract still scored: %v", got)
	}
	if _, ok := got[FactorTimeUngoverned]; ok {
		t.Errorf("time_ungoverned still scored: %v", got)
	}
	if r.Stage != StageConstrained {
		t.Errorf("stage = %q", r.Stage)
	}
	if r.Control == nil || *r.Control != (schema.Control{Mechanism: MechanismHooks, Strength: 3}) {
		t.Errorf("control = %v", r.Control)
	}
	if r.Action != ActionManageInTrustabl {
		t.Errorf("action = %q", r.Action)
	}
	for _, n := range r.NotChecked {
		if n == NotCheckedServerPolicy {
			t.Errorf("server_managed_policy listed with a control in force")
		}
	}
}

func TestAssess_GateLeavesAgeOut(t *testing.T) {
	f := Facts{
		Owner: OwnerNone, Privileged: Found, SensitiveReach: NoneFound,
		SignalsChecked: signalKinds, FirstSeen: testNow.Add(-40 * day),
		Confidence: 100, Controls: Controls{Read: true},
	}
	r := Assess(f, testNow)
	if r.Score != 80 || r.Band != BandHigh || factorsOf(r.Factors)[FactorTimeUngoverned] != 20 {
		t.Errorf("Assess: score %d band %q factors %v", r.Score, r.Band, r.Factors)
	}
	g := AssessForGate(f)
	if g.Score != 60 || g.Band != BandMedium {
		t.Errorf("gate: score %d band %q", g.Score, g.Band)
	}
	if _, ok := factorsOf(g.Factors)[FactorTimeUngoverned]; ok {
		t.Errorf("gate scored time_ungoverned")
	}
	z := f
	z.FirstSeen = time.Time{}
	if !reflect.DeepEqual(g, AssessForGate(z)) {
		t.Errorf("gate result changes with first seen")
	}
}

func TestAssess_RetiredHasNoStageOrStep(t *testing.T) {
	f := Facts{
		Owner: OwnerNone, Privileged: Found, SensitiveReach: NoneFound,
		SignalsChecked: signalKinds, FirstSeen: testNow.Add(-40 * day),
		Confidence: 100, Controls: Controls{Read: true}, Retired: true,
	}
	want := Result{Score: 0, Band: BandLow, Factors: []schema.Factor{{Factor: FactorRetired}}}
	if got := Assess(f, testNow); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestNextStep(t *testing.T) {
	coding := Facts{AgentType: "coding_agent", OnPersonsMachine: true}
	codingElsewhere := Facts{AgentType: "coding_agent"}
	workload := Facts{AgentType: "workload", OnPersonsMachine: true}
	browser := Facts{AgentType: "personal_agent", InBrowser: true}
	hosted := Facts{AgentType: "personal_agent", VendorHosted: true}
	governed := Facts{AgentType: "builder_agent", OnPlatform: true}
	installed := Facts{AgentType: "personal_agent"}
	with := func(f Facts, point bool) Facts { f.EnforcementPoint = point; return f }
	tests := []struct {
		name     string
		f        Facts
		strength int
		score    int
		want     string
	}{
		{"no point", with(Facts{}, false), 0, 30, ActionProposeIsolation},
		{"point, high score", with(Facts{}, true), 0, 70, ActionProposeIsolation},
		{"point, below 70", with(Facts{}, true), 0, 69, ActionMoveToConstrain},
		{"constrained below 70", with(Facts{}, true), 2, 69, ActionManageInTrustabl},
		{"constrained still high", with(Facts{}, true), 3, 70, ActionProposeIsolation},
		{"isolated", with(Facts{}, true), 4, 90, ActionManageInTrustabl},
		{"isolated, no point", with(Facts{}, false), 4, 10, ActionManageInTrustabl},
		{"machine, high", with(coding, true), 0, 90, ActionMoveToConstrain},
		{"machine, no point", with(coding, false), 0, 30, ActionMoveToConstrain},
		{"machine, constrained", with(coding, true), 3, 90, ActionManageInTrustabl},
		{"coding elsewhere", with(codingElsewhere, true), 0, 90, ActionProposeIsolation},
		{"workload on machine", with(workload, true), 0, 90, ActionProposeIsolation},
		{"browser, no point", with(browser, false), 0, 30, ActionMoveToConstrain},
		{"browser, high", with(browser, true), 0, 90, ActionMoveToConstrain},
		{"browser, constrained", with(browser, false), 3, 90, ActionManageInTrustabl},
		{"vendor hosted, high", with(hosted, true), 0, 90, ActionMoveToConstrain},
		{"vendor hosted, no point", with(hosted, false), 0, 30, ActionMoveToConstrain},
		{"vendor hosted, constrained", with(hosted, true), 2, 90, ActionManageInTrustabl},
		{"governed on its platform, high", with(governed, true), 0, 90, ActionMoveToConstrain},
		{"governed on its platform, constrained", with(governed, true), 2, 90, ActionManageInTrustabl},
		{"personal agent installed, high", with(installed, true), 0, 90, ActionProposeIsolation},
	}
	for _, tt := range tests {
		if got := nextStep(tt.f, tt.strength, tt.score); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A policy that is enforced and one that only logs both halve the points for
// having no contract. Only the enforced one is a control to manage: the other
// still has to be moved to one.
func TestAssess_ObservedIsNotEnforced(t *testing.T) {
	f := Facts{AgentType: "code_agent", EnforcementPoint: true, Owner: OwnerStrong, Privileged: NoneFound, SensitiveReach: NoneFound,
		FirstSeen: testNow, Confidence: 100}
	enforced, observed := f, f
	enforced.Controls.Enforced = []schema.Control{{Mechanism: "agt", Strength: 2}}
	observed.Controls.Observed = []string{"agt"}
	for name, c := range map[string]struct {
		facts         Facts
		stage, action string
	}{
		"enforced": {enforced, StageConstrained, ActionManageInTrustabl},
		"observed": {observed, StageObserved, ActionMoveToConstrain},
	} {
		r := Assess(c.facts, testNow)
		if factorsOf(r.Factors)[FactorNoContract] != 10 || r.Stage != c.stage || r.Action != c.action {
			t.Errorf("%s: factors %v, stage %q, action %q", name, r.Factors, r.Stage, r.Action)
		}
	}
}

func TestAssess_CodingAgentOnAPersonsMachineIsNeverSentToIsolation(t *testing.T) {
	controls := []Controls{
		{},
		{Managed: &Managed{AllRead: true}},
		{Managed: &Managed{AllRead: true, Hooks: []Hook{trustablHook}}},
		{Managed: &Managed{AllRead: true, DeniesWholeTool: true}},
	}
	risks := [][]schema.Risk{nil, {{Signal: SignalFinding, Severity: SeverityCritical}}}
	owners := []OwnerTier{OwnerNone, OwnerWeak, OwnerStrong, OwnerConfirmed}
	checks := []Check{Found, NotChecked}
	seen := []bool{false, true}
	high := false
	for _, o := range owners {
		for _, p := range checks {
			for _, s := range checks {
				for _, rs := range risks {
					for _, old := range seen {
						for _, point := range seen {
							for _, c := range controls {
								f := Facts{
									AgentType: "coding_agent", OnPersonsMachine: true,
									Owner: o, Privileged: p, SensitiveReach: s, Risks: rs,
									EnforcementPoint: point, Controls: c, Confidence: 100,
									FirstSeen: testNow,
								}
								if old {
									f.FirstSeen = testNow.Add(-40 * day)
								}
								r := Assess(f, testNow)
								if r.Score >= 70 {
									high = true
								}
								if r.Action == ActionProposeIsolation {
									t.Fatalf("propose_isolation for %+v (score %d)", f, r.Score)
								}
							}
						}
					}
				}
			}
		}
	}
	if !high {
		t.Errorf("no combination scored 70 or more")
	}
}

func TestReadiness(t *testing.T) {
	for _, rt := range []bool{false, true} {
		for _, repo := range []string{"", "github.com/acme/agents"} {
			for _, fw := range []bool{false, true} {
				f := Facts{RuntimeKnown: rt, Repo: repo, FrameworkDetected: fw}
				want := 1
				switch {
				case repo != "" && fw:
					want = 3
				case rt:
					want = 2
				}
				if got := readiness(f); got != want {
					t.Errorf("runtime %v repo %q framework %v: got %d, want %d", rt, repo, fw, got, want)
				}
				f.Confidence = 100
				iso := Assess(f, testNow).Isolation
				if iso == nil || iso.Level != want || iso.Source != repo {
					t.Errorf("isolation = %v, want level %d source %q", iso, want, repo)
				}
			}
		}
	}
}

func TestConsoleStage(t *testing.T) {
	tests := []struct {
		state, stage string
		ok           bool
	}{
		{ConsoleDiscovered, StageUnconstrained, true},
		{ConsoleOwned, StageUnconstrained, true},
		{ConsolePolicyApproved, StageUnconstrained, true},
		{ConsoleGovernedInPlace, StageConstrained, true},
		{ConsoleGovernedInOpenShell, StageIsolated, true},
		{ConsoleRetired, "", true},
		{"unknown", "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		stage, ok := ConsoleStage(tt.state)
		if stage != tt.stage || ok != tt.ok {
			t.Errorf("%q: got (%q, %v), want (%q, %v)", tt.state, stage, ok, tt.stage, tt.ok)
		}
	}
}

func TestAssess_ConsoleStatesAsFacts(t *testing.T) {
	base := func() Facts {
		return Facts{
			Confidence: 100, FirstSeen: testNow.Add(-7 * day),
			Privileged: NoneFound, SensitiveReach: NoneFound,
			Controls: Controls{Read: true},
		}
	}
	build := func(state string) Facts {
		f := base()
		switch state {
		case ConsoleOwned:
			f.Owner = OwnerConfirmed
		case ConsolePolicyApproved:
			f.TrustablContract = true
		case ConsoleGovernedInPlace:
			f.TrustablContract = true
			f.Controls.Enforced = []schema.Control{{Mechanism: "mcp-gateway", Strength: 3}}
		case ConsoleGovernedInOpenShell:
			f.TrustablContract = true
			f.Controls.Enforced = []schema.Control{{Mechanism: "openshell", Strength: 4}}
		case ConsoleRetired:
			f.Retired = true
		}
		return f
	}
	for _, state := range []string{
		ConsoleDiscovered, ConsoleOwned, ConsolePolicyApproved,
		ConsoleGovernedInPlace, ConsoleGovernedInOpenShell, ConsoleRetired,
	} {
		r := Assess(build(state), testNow)
		want, _ := ConsoleStage(state)
		if r.Stage != want {
			t.Errorf("%s: stage %q, want %q", state, r.Stage, want)
		}
		got := factorsOf(r.Factors)
		switch state {
		case ConsolePolicyApproved:
			if _, ok := got[FactorNoContract]; ok {
				t.Errorf("%s: no_contract scored", state)
			}
			if got[FactorTimeUngoverned] != 15 {
				t.Errorf("%s: time_ungoverned = %d, want 15", state, got[FactorTimeUngoverned])
			}
		case ConsoleGovernedInPlace, ConsoleGovernedInOpenShell:
			for _, n := range []string{FactorNoContract, FactorTimeUngoverned} {
				if _, ok := got[n]; ok {
					t.Errorf("%s: %s scored", state, n)
				}
			}
		case ConsoleRetired:
			if r.Action != "" {
				t.Errorf("%s: action %q", state, r.Action)
			}
		}
	}
}
