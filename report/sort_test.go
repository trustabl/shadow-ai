package report

import (
	"bytes"
	"reflect"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// shuffled returns the sample with every list in a different order.
func shuffled() *schema.Report {
	r := sampleReport()
	slices.Reverse(r.Observations)
	slices.Reverse(r.Agents)
	slices.Reverse(r.Sources)
	for i := range r.Agents {
		slices.Reverse(r.Agents[i].NotChecked)
		slices.Reverse(r.Agents[i].Keys)
	}
	for i := range r.Sources {
		slices.Reverse(r.Sources[i].Roles)
	}
	for i := range r.Agents {
		a := &r.Agents[i]
		slices.Reverse(a.Touches)
		slices.Reverse(a.Risks)
		slices.Reverse(a.Parts)
	}
	for i := range r.Setups {
		slices.Reverse(r.Setups[i].Parts)
	}
	r.Setups = append(r.Setups, schema.Setup{Repo: "github.com/acme/other", Client: "codex"})
	slices.Reverse(r.Setups)
	return r
}

func TestSorted_DoesNotChangeInput(t *testing.T) {
	r := shuffled()
	// The input is its own baseline: its bytes are taken before and after.
	before, err := r.Canonical()
	if err != nil {
		t.Fatalf("canonical before: %v", err)
	}
	out := Sorted(r)
	out.Agents[0].Keys[0] = "changed"
	*out.Agents[0].Score = 1
	*out.NotCovered = append(*out.NotCovered, "x")
	after, err := r.Canonical()
	if err != nil {
		t.Fatalf("canonical after: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("Sorted changed its input")
	}
}

func TestSorted_NilReport(t *testing.T) {
	if Sorted(nil) != nil {
		t.Errorf("Sorted(nil) is not nil")
	}
}

func TestSorted_KeepsContentIDs(t *testing.T) {
	r := shuffled()
	before := slices.Clone(contentIDs(r))
	after := contentIDs(Sorted(r))
	slices.Sort(before)
	slices.Sort(after)
	if !slices.Equal(before, after) {
		t.Errorf("content ids changed:\nbefore %v\nafter  %v", before, after)
	}
	for _, id := range after {
		if id == "" {
			t.Errorf("an observation lost its content id")
		}
	}
}

func TestSorted_Order(t *testing.T) {
	out := Sorted(shuffled())
	if !slices.IsSortedFunc(out.Agents, func(a, b schema.Agent) int { return compareStrings(a.ID, b.ID) }) {
		t.Errorf("agents are not in id order")
	}
	if out.Sources[0].ID != "code" || out.Sources[3].ID != "okta" {
		t.Errorf("sources are not in id order: %v", out.Sources)
	}
	if out.Setups[0].Repo != "github.com/acme/agents" {
		t.Errorf("setups are not in repo order: %v", out.Setups)
	}
	if out.Observations[0].Kind != schema.KindAgent {
		t.Errorf("observations do not start with kind agent: %q", out.Observations[0].Kind)
	}
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Two parts that differ only in tools or flags, and agents with several
// touches, risks and parts, come out in one order whatever the input order.
func TestSorted_TiesBrokenByToolsAndFlags(t *testing.T) {
	build := func(reverse bool) *schema.Report {
		r := sampleReport()
		parts := []schema.Part{
			{Type: "hook", Name: "lint", Scope: "project", Tools: []string{"b", "a"}},
			{Type: "hook", Name: "lint", Scope: "project", Tools: []string{"a"}, Flags: []string{"y", "x"}},
			{Type: "hook", Name: "lint", Scope: "project", Tools: []string{"a"}, Flags: []string{"x"}},
		}
		touches := []schema.Touch{{Kind: "repo", Value: "b"}, {Kind: "repo", Value: "a"}}
		risks := []schema.Risk{{Signal: "cve", Severity: "high", Sources: 2}, {Signal: "cve", Severity: "high", Sources: 1}}
		if reverse {
			slices.Reverse(parts)
			slices.Reverse(touches)
			slices.Reverse(risks)
		}
		r.Setups[0].Parts = slices.Clone(parts)
		r.Agents[0].Parts = slices.Clone(parts)
		r.Agents[0].Touches = slices.Clone(touches)
		r.Agents[0].Risks = slices.Clone(risks)
		return r
	}
	a, err := JSON(build(false))
	if err != nil {
		t.Fatal(err)
	}
	b, err := JSON(build(true))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("tied parts, touches or risks gave other bytes in another order")
	}
}

func shuffledChanges() *schema.Changes {
	return &schema.Changes{
		Status: schema.ChangesCompared, Since: "2026-11-02T02:15:00Z",
		New: []string{"dsc_00000000000000b2", "dsc_00000000000000b1"},
		Changed: []schema.ChangedAgent{
			{ID: "dsc_00000000000000c2", Facts: []schema.ChangedFact{{Fact: "tool", Added: []string{"b", "a"}, Removed: []string{"d", "c"}}, {Fact: schema.FactOwner, Now: "dana@corp.test"}}},
			{ID: "dsc_00000000000000c1", Facts: []schema.ChangedFact{{Fact: schema.FactBand, Was: "low", Now: "high"}}},
		},
		Gone: []schema.GoneAgent{
			{ID: "dsc_00000000000000d2", Name: "B", Devices: []string{"lp-2", "lp-1"}, Sources: []string{"github", "entra"}},
			{ID: "dsc_00000000000000d1", Name: "A", Sources: []string{"entra"}},
		},
		NotChecked: []schema.NotCompared{
			{Source: "github", Why: schema.WhyPartial, Agents: 1}, {Source: "github", Why: schema.WhyOtherPlace, Agents: 1}, {Source: "entra", Why: schema.WhyFailed, Agents: 1},
		},
		FirstRead: []schema.FirstRead{{Source: "okta", Agents: 1}, {Source: "m365", OtherVersion: true, Agents: 1}, {Source: "m365", Agents: 1}},
	}
}

// What changed is put in order like everything else, and in a copy.
func TestSorted_Changes(t *testing.T) {
	r := sampleReport()
	r.Changes = shuffledChanges()
	got := Sorted(r).Changes
	want := &schema.Changes{
		Status: schema.ChangesCompared, Since: "2026-11-02T02:15:00Z",
		New: []string{"dsc_00000000000000b1", "dsc_00000000000000b2"},
		Changed: []schema.ChangedAgent{
			{ID: "dsc_00000000000000c1", Facts: []schema.ChangedFact{{Fact: schema.FactBand, Was: "low", Now: "high"}}},
			{ID: "dsc_00000000000000c2", Facts: []schema.ChangedFact{{Fact: schema.FactOwner, Now: "dana@corp.test"}, {Fact: "tool", Added: []string{"a", "b"}, Removed: []string{"c", "d"}}}},
		},
		Gone: []schema.GoneAgent{
			{ID: "dsc_00000000000000d1", Name: "A", Sources: []string{"entra"}},
			{ID: "dsc_00000000000000d2", Name: "B", Devices: []string{"lp-1", "lp-2"}, Sources: []string{"entra", "github"}},
		},
		NotChecked: []schema.NotCompared{
			{Source: "entra", Why: schema.WhyFailed, Agents: 1}, {Source: "github", Why: schema.WhyPartial, Agents: 1}, {Source: "github", Why: schema.WhyOtherPlace, Agents: 1},
		},
		FirstRead: []schema.FirstRead{{Source: "m365", Agents: 1}, {Source: "m365", OtherVersion: true, Agents: 1}, {Source: "okta", Agents: 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("changes not in order:\ngot  %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(r.Changes, shuffledChanges()) {
		t.Error("Sorted changed its input")
	}
}
