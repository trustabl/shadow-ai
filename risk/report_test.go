package risk

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

const baseKey = "sig:claude-code@dev_6903ccd7703c19f5"

func baseAgent() schema.Agent {
	return schema.Agent{
		ID:           schema.AgentID(baseKey),
		Name:         "Claude Code",
		AgentType:    "coding_agent",
		Layer:        2,
		Keys:         []string{baseKey},
		PrimaryKey:   baseKey,
		Confidence:   90,
		Sources:      []string{"endpoint"},
		Observations: []string{strings.Repeat("ab", 32)},
	}
}

// reportAround marshals a minimal report holding one agent.
func reportAround(t *testing.T, a schema.Agent) []byte {
	t.Helper()
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(`{"schema_version":"2","collector":"endpoint-osquery","reported_at":"2026-11-09T02:15:00Z","observations":[],"agents":[` + string(raw) + `]}`)
}

func TestFill_WritesTheRiskFields(t *testing.T) {
	r := Result{
		Score:      42,
		Band:       BandMedium,
		Factors:    []schema.Factor{{Factor: FactorNoOwner, Points: 20}},
		Partial:    true,
		NotChecked: []string{FactorActiveRisk, NotCheckedStage},
		Stage:      StageConstrained,
		Control:    &schema.Control{Mechanism: MechanismHooks, Strength: 2},
		Isolation:  &schema.Isolation{Level: 3, Source: "github.com/acme/agents"},
		Action:     ActionManageInTrustabl,
	}
	a := baseAgent()
	a.NotChecked = []string{"touches", FactorActiveRisk}
	before := a
	r.Fill(&a)

	if a.Score == nil || *a.Score != 42 {
		t.Errorf("Score = %v, want 42", a.Score)
	}
	if a.Band != r.Band || a.Stage != r.Stage || a.Action != r.Action || !a.ScorePartial {
		t.Errorf("scalar fields not written: %+v", a)
	}
	if !reflect.DeepEqual(a.Factors, r.Factors) {
		t.Errorf("Factors = %v", a.Factors)
	}
	if !reflect.DeepEqual(a.Control, r.Control) || !reflect.DeepEqual(a.Isolation, r.Isolation) {
		t.Errorf("Control or Isolation wrong: %v %v", a.Control, a.Isolation)
	}
	want := []string{FactorActiveRisk, NotCheckedStage, "touches"}
	if !slices.Equal(a.NotChecked, want) {
		t.Errorf("NotChecked = %v, want %v", a.NotChecked, want)
	}

	// Nothing outside the risk fields changes.
	a.Score, a.Band, a.Factors, a.ScorePartial = nil, "", nil, false
	a.NotChecked, a.Stage, a.Control, a.Isolation, a.Action = before.NotChecked, "", nil, nil, ""
	if !reflect.DeepEqual(a, before) {
		t.Errorf("other fields changed:\n got %+v\nwant %+v", a, before)
	}
}

func TestFill_EmptyResultKeepsNil(t *testing.T) {
	a := baseAgent()
	Result{Band: BandLow}.Fill(&a)
	if a.Factors != nil || a.NotChecked != nil || a.Control != nil || a.Isolation != nil {
		t.Errorf("empty parts should stay nil: %+v", a)
	}
	if a.Score == nil || *a.Score != 0 {
		t.Errorf("Score = %v, want a pointer to 0", a.Score)
	}
}

func TestFill_SharesNoMemory(t *testing.T) {
	r := Result{
		Band:       BandLow,
		Factors:    []schema.Factor{{Factor: FactorNoOwner, Points: 20}},
		NotChecked: []string{NotCheckedStage},
		Control:    &schema.Control{Mechanism: MechanismHooks, Strength: 2},
		Isolation:  &schema.Isolation{Level: 1},
	}
	a := baseAgent()
	r.Fill(&a)
	r.Factors[0].Points = 99
	r.Control.Strength = 4
	r.Isolation.Level = 5
	r.NotChecked[0] = "changed"
	if a.Factors[0].Points != 20 || a.Control.Strength != 2 || a.Isolation.Level != 1 || a.NotChecked[0] != NotCheckedStage {
		t.Errorf("agent shares memory with the result: %+v", a)
	}
}

// everyValueCases give, together, every word the package writes.
func everyValueCases() map[string]Facts {
	allKinds := slices.Clone(signalKinds)
	highRisk := []schema.Risk{{Signal: SignalFinding, Severity: SeverityHigh, Sources: 1}}
	quiet := Facts{
		Owner: OwnerConfirmed, TrustablContract: true, Privileged: NoneFound, SensitiveReach: NoneFound,
		SignalsChecked: allKinds, FirstSeen: testNow.Add(-time.Hour), Confidence: 100,
		Controls: Controls{Read: true},
	}
	with := func(edit func(f *Facts)) Facts {
		f := quiet
		edit(&f)
		return f
	}
	return map[string]Facts{
		"nothing known":          {Confidence: 100},
		"low, move to constrain": with(func(f *Facts) { f.EnforcementPoint = true }),
		"observed": with(func(f *Facts) {
			f.Controls.Observed = []string{MechanismVendorPolicy}
		}),
		"managed hooks": with(func(f *Facts) {
			f.EnforcementPoint = true
			f.Controls.Managed = &Managed{AllRead: true, Hooks: []Hook{trustablHook}}
		}),
		"managed deny": with(func(f *Facts) {
			f.EnforcementPoint = true
			f.Controls.Managed = &Managed{AllRead: true, DeniesWholeTool: true}
		}),
		"server policy not visible": with(func(f *Facts) {
			f.Controls.Managed = &Managed{AllRead: true}
		}),
		"agt": with(func(f *Facts) {
			f.Controls.Enforced = []schema.Control{{Mechanism: "agt", Strength: 3}}
		}),
		"openshell": with(func(f *Facts) {
			f.Controls.Enforced = []schema.Control{{Mechanism: "openshell", Strength: 4}}
		}),
		"high, capped and cut": {
			Privileged: Found, SensitiveReach: Found, Risks: highRisk, Confidence: 80,
			FirstSeen: testNow.Add(-90 * day), Controls: Controls{Read: true},
		},
		"retired": with(func(f *Facts) { f.Retired = true }),
	}
}

func TestFill_EveryValueParses(t *testing.T) {
	seen := map[string]bool{}
	for name, f := range everyValueCases() {
		t.Run(name, func(t *testing.T) {
			res := Assess(f, testNow)
			a := baseAgent()
			res.Fill(&a)
			rep, refusals := schema.ParseReport(reportAround(t, a), testNow)
			if len(refusals) != 0 {
				t.Fatalf("refusals: %v", refusals)
			}
			if rep == nil || len(rep.Agents) != 1 {
				t.Fatalf("want one agent, got %+v", rep)
			}
			got := rep.Agents[0]
			if !reflect.DeepEqual(got.Score, a.Score) || got.Band != a.Band || got.ScorePartial != a.ScorePartial ||
				got.Stage != a.Stage || got.Action != a.Action ||
				!reflect.DeepEqual(got.Factors, a.Factors) || !slices.Equal(got.NotChecked, a.NotChecked) ||
				!reflect.DeepEqual(got.Control, a.Control) || !reflect.DeepEqual(got.Isolation, a.Isolation) {
				t.Errorf("parsed risk fields differ:\n got %+v\nwant %+v", got, a)
			}
			seen["band:"+a.Band] = true
			seen["stage:"+a.Stage] = true
			seen["action:"+a.Action] = true
			if a.Control != nil {
				seen["mechanism:"+a.Control.Mechanism] = true
			}
			for _, fc := range a.Factors {
				seen["factor:"+fc.Factor] = true
			}
			for _, n := range a.NotChecked {
				seen["not_checked:"+n] = true
			}
		})
	}
	var want []string
	for _, b := range []string{BandLow, BandMedium, BandHigh} {
		want = append(want, "band:"+b)
	}
	for _, s := range []string{"", StageUnconstrained, StageObserved, StageConstrained, StageIsolated} {
		want = append(want, "stage:"+s)
	}
	for _, s := range []string{ActionMoveToConstrain, ActionProposeIsolation, ActionManageInTrustabl} {
		want = append(want, "action:"+s)
	}
	for _, s := range []string{MechanismHooks, MechanismVendorPolicy, "agt", "openshell"} {
		want = append(want, "mechanism:"+s)
	}
	for _, s := range []string{FactorNoOwner, FactorNoContract, FactorPrivileged, FactorSensitiveReach,
		FactorTimeUngoverned, FactorActiveRisk, FactorCapped, FactorConfidence, FactorRetired} {
		want = append(want, "factor:"+s)
	}
	for _, s := range []string{FactorPrivileged, FactorSensitiveReach, FactorActiveRisk, NotCheckedStage, NotCheckedServerPolicy} {
		want = append(want, "not_checked:"+s)
	}
	for _, w := range want {
		if !seen[w] {
			t.Errorf("no case produced %s", w)
		}
	}
}

// listsFacts has two hooks, three risks, four kinds checked and two enforced
// controls that tie on strength.
func listsFacts() Facts {
	return Facts{
		Owner:      OwnerWeak,
		Privileged: NoneFound, SensitiveReach: NoneFound,
		Confidence: 90,
		FirstSeen:  testNow.Add(-3 * day),
		Risks: []schema.Risk{
			{Signal: SignalFinding, Severity: SeverityLow, Sources: 1},
			{Signal: SignalCVE, Severity: SeverityMedium, Sources: 2},
			{Signal: SignalDepartedOwner, Severity: SeverityLow, Sources: 1},
		},
		SignalsChecked: []string{SignalFinding, SignalCVE, SignalDevicePosture, SignalCredentialLeaked},
		Controls: Controls{
			Read:    true,
			Managed: &Managed{AllRead: true, Hooks: []Hook{otherHook, trustablHook}},
			Enforced: []schema.Control{
				{Mechanism: "mcp-gateway", Strength: 3},
				{Mechanism: "agt", Strength: 3},
			},
			Observed: []string{"openshell", "identity"},
		},
	}
}

// reorder returns a copy of f with every list put in the order perm gives.
func reorder(f Facts, perm func(n int, swap func(i, j int))) Facts {
	g := f
	g.Risks = slices.Clone(f.Risks)
	g.SignalsChecked = slices.Clone(f.SignalsChecked)
	g.Controls.Enforced = slices.Clone(f.Controls.Enforced)
	g.Controls.Observed = slices.Clone(f.Controls.Observed)
	m := *f.Controls.Managed
	m.Hooks = slices.Clone(m.Hooks)
	g.Controls.Managed = &m
	perm(len(g.Risks), func(i, j int) { g.Risks[i], g.Risks[j] = g.Risks[j], g.Risks[i] })
	perm(len(g.SignalsChecked), func(i, j int) { g.SignalsChecked[i], g.SignalsChecked[j] = g.SignalsChecked[j], g.SignalsChecked[i] })
	perm(len(g.Controls.Enforced), func(i, j int) {
		g.Controls.Enforced[i], g.Controls.Enforced[j] = g.Controls.Enforced[j], g.Controls.Enforced[i]
	})
	perm(len(g.Controls.Observed), func(i, j int) {
		g.Controls.Observed[i], g.Controls.Observed[j] = g.Controls.Observed[j], g.Controls.Observed[i]
	})
	perm(len(m.Hooks), func(i, j int) { m.Hooks[i], m.Hooks[j] = m.Hooks[j], m.Hooks[i] })
	return g
}

func bytesOf(t *testing.T, f Facts) string {
	t.Helper()
	a := baseAgent()
	Assess(f, testNow).Fill(&a)
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestFill_SameFactsSameBytes(t *testing.T) {
	f := listsFacts()
	want := bytesOf(t, f)
	if got := bytesOf(t, f); got != want {
		t.Errorf("second call differs:\n%s\n%s", got, want)
	}
	reverse := func(n int, swap func(i, j int)) {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			swap(i, j)
		}
	}
	if got := bytesOf(t, reorder(f, reverse)); got != want {
		t.Errorf("reversed lists differ:\n%s\n%s", got, want)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 50 {
		if got := bytesOf(t, reorder(f, rng.Shuffle)); got != want {
			t.Fatalf("shuffle %d differs:\n%s\n%s", i, got, want)
		}
	}
}

func TestFill_RepoAddressesAreNormalized(t *testing.T) {
	cases := []struct {
		name, repo, source string
		level              int
		runtime            bool
	}{
		{"mixed case", "GitHub.com/Acme/Agents", "github.com/acme/agents", 3, false},
		{"url with git suffix", "https://github.com/acme/agents.git", "github.com/acme/agents", 3, false},
		{"not a repo", "not a repo", "", 2, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := Facts{Confidence: 90, Repo: c.repo, FrameworkDetected: true, RuntimeKnown: c.runtime}
			res := Assess(f, testNow)
			if res.Isolation == nil || res.Isolation.Source != c.source || res.Isolation.Level != c.level {
				t.Fatalf("isolation = %+v, want level %d source %q", res.Isolation, c.level, c.source)
			}
			a := baseAgent()
			res.Fill(&a)
			if _, refusals := schema.ParseReport(reportAround(t, a), testNow); len(refusals) != 0 {
				t.Errorf("refusals: %v", refusals)
			}
		})
	}
}

func TestFill_EveryMechanismParses(t *testing.T) {
	mechanisms := []string{"agt", "hooks", "mcp-gateway", "openshell", "strands-box", "vendor-policy", "identity"}
	if len(mechanisms) != len(reportMechanisms) {
		t.Fatalf("test names %d mechanisms, the package lists %d", len(mechanisms), len(reportMechanisms))
	}
	for _, m := range mechanisms {
		t.Run(m, func(t *testing.T) {
			if !reportMechanisms[m] {
				t.Fatalf("%s is not in the package's list", m)
			}
			f := Facts{Confidence: 90, Controls: Controls{Enforced: []schema.Control{{Mechanism: m, Strength: 2}}}}
			res := Assess(f, testNow)
			a := baseAgent()
			res.Fill(&a)
			rep, refusals := schema.ParseReport(reportAround(t, a), testNow)
			if len(refusals) != 0 {
				t.Fatalf("refusals: %v", refusals)
			}
			if rep == nil || len(rep.Agents) != 1 || rep.Agents[0].Control == nil ||
				*rep.Agents[0].Control != (schema.Control{Mechanism: m, Strength: 2}) {
				t.Errorf("control not kept: %+v", rep)
			}
		})
	}
}

func TestFill_ReplacesItsOwnNotCheckedNames(t *testing.T) {
	a := baseAgent()
	a.NotChecked = []string{"touches"}
	Result{Band: BandLow, NotChecked: []string{FactorActiveRisk, NotCheckedStage}}.Fill(&a)
	Result{Band: BandLow, NotChecked: []string{FactorActiveRisk}}.Fill(&a)
	if want := []string{FactorActiveRisk, "touches"}; !slices.Equal(a.NotChecked, want) {
		t.Errorf("NotChecked = %v, want %v", a.NotChecked, want)
	}
}
