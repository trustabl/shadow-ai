package schema

import (
	"strings"
	"testing"
)

var (
	changedID = AgentID("process-name:changed")
	goneID    = AgentID("process-name:gone")
)

// testChanges is a changes block that says a bit of everything.
func testChanges(changes map[string]any) map[string]any {
	return with(map[string]any{
		"status": "compared", "since": "2026-11-02T02:15:00Z", "oldest": "2026-10-26T02:15:00Z", "other_version": true,
		"new": []any{AgentID("process-name:new")},
		"changed": []any{map[string]any{"id": changedID, "facts": []any{
			map[string]any{"fact": "owner", "was": "dana@corp.test"},
			map[string]any{"fact": "band", "was": "medium", "now": "high"},
			map[string]any{"fact": "platform", "added": []any{"entra"}},
			map[string]any{"fact": "tool", "added": []any{"Send Email"}, "removed": []any{"Search"}},
		}}},
		"gone": []any{map[string]any{"id": goneID, "name": "Old Bot", "agent_type": "builder_agent", "owner": "dana@corp.test",
			"devices": []any{"lp-0142"}, "repo": "github.com/acme/agents", "band": "low", "sources": []any{"copilot-studio"},
			"last_seen": "2026-11-02T02:15:00Z"}},
		"not_checked": []any{map[string]any{"source": "github", "why": "failed", "agents": 3, "changes": 1}},
		"first_read":  []any{map[string]any{"source": "okta", "agents": 2}, map[string]any{"source": "okta", "other_version": true, "agents": 1}},
	}, changes)
}

func changesReport(changes map[string]any) map[string]any {
	return reportV2(map[string]any{"changes": testChanges(changes)})
}

func TestChanges_Read(t *testing.T) {
	report, refused := parseMap(t, changesReport(nil))
	requireEmpty(t, refused)
	requireNotNil(t, report.Changes)
	c := report.Changes
	assertEqual(t, ChangesCompared, c.Status)
	assertEqual(t, "2026-11-02T02:15:00Z", c.Since)
	assertEqual(t, "2026-10-26T02:15:00Z", c.Oldest)
	assertTrue(t, c.OtherVersion)
	assertEqual(t, []ChangedFact{
		{Fact: FactOwner, Was: "dana@corp.test"},
		{Fact: FactBand, Was: "medium", Now: "high"},
		{Fact: FactPlatform, Added: []string{"entra"}},
		{Fact: "tool", Added: []string{"Send Email"}, Removed: []string{"Search"}},
	}, c.Changed[0].Facts)
	assertEqual(t, GoneAgent{ID: goneID, Name: "Old Bot", AgentType: "builder_agent", Owner: "dana@corp.test", Devices: []string{"lp-0142"},
		Repo: "github.com/acme/agents", Band: "low", Sources: []string{"copilot-studio"}, LastSeen: "2026-11-02T02:15:00Z"}, c.Gone[0])
	assertEqual(t, []NotCompared{{Source: "github", Why: WhyFailed, Agents: 3, Changes: 1}}, c.NotChecked)
	assertEqual(t, []FirstRead{{Source: "okta", Agents: 2}, {Source: "okta", OtherVersion: true, Agents: 1}}, c.FirstRead)

	for _, status := range []string{ChangesFirstRun, ChangesOff} {
		report, refused = parseMap(t, reportV2(map[string]any{"changes": map[string]any{"status": status}}))
		requireEmpty(t, refused)
		assertEqual(t, Changes{Status: status}, *report.Changes)
	}

	// A report that says nothing of earlier runs has no block, and never an empty one.
	report, refused = parseMap(t, reportV2(nil))
	requireEmpty(t, refused)
	assertNil(t, report.Changes)
	canonical, err := report.Canonical()
	requireNoError(t, err)
	assertNotContains(t, string(canonical), "changes")
}

// The block is refused whole and alone: the rest of the report stands.
func TestChanges_Checks(t *testing.T) {
	str := func(n int) string { return strings.Repeat("a", n) }
	facts := func(list ...any) map[string]any {
		return map[string]any{"changed": []any{map[string]any{"id": changedID, "facts": append([]any{}, list...)}}}
	}
	gone := func(c map[string]any) map[string]any {
		one := testChanges(nil)["gone"].([]any)[0].(map[string]any)
		return map[string]any{"gone": []any{with(one, c)}}
	}
	unchecked := func(c map[string]any) map[string]any {
		return map[string]any{"not_checked": []any{with(map[string]any{"source": "github", "why": "failed", "agents": 1, "changes": 0}, c)}}
	}
	for _, c := range []struct {
		name          string
		changes       map[string]any
		field, reason string
	}{
		{"extra field", map[string]any{"count": 3}, "count", ReasonNotInSchema},
		{"no status", map[string]any{"status": nil}, "status", ReasonMissing},
		{"status not listed", map[string]any{"status": "maybe"}, "status", ReasonUnknownValue},
		{"compared with nothing said of when", map[string]any{"since": nil}, "since", ReasonMissing},
		{"since in the future", map[string]any{"since": "2027-11-02T02:15:00Z"}, "since", ReasonFuture},
		{"oldest not before since", map[string]any{"oldest": "2026-11-02T02:15:00Z"}, "oldest", ReasonShape},
		{"other version false", map[string]any{"other_version": false}, "other_version", ReasonShape},
		{"new not an id", map[string]any{"new": []any{"x"}}, "new", ReasonShape},
		{"changed without facts", map[string]any{"changed": []any{map[string]any{"id": changedID}}}, "changed.facts", ReasonMissing},
		{"changed with no fact", facts(), "changed.facts", ReasonShape},
		{"fact not listed", facts(map[string]any{"fact": "score", "was": "1", "now": "2"}), "changed.facts.fact", ReasonUnknownValue},
		{"one fact twice", facts(map[string]any{"fact": "tool", "added": []any{"a"}}, map[string]any{"fact": "tool", "added": []any{"b"}}), "changed.facts.fact", ReasonShape},
		{"owner with a list", facts(map[string]any{"fact": "owner", "added": []any{"dana@corp.test"}}), "changed.facts.added", ReasonShape},
		{"owner that did not change", facts(map[string]any{"fact": "owner", "was": "dana@corp.test", "now": "dana@corp.test"}), "changed.facts.now", ReasonShape},
		{"owner with neither", facts(map[string]any{"fact": "owner"}), "changed.facts.was", ReasonMissing},
		{"owner with a line break", facts(map[string]any{"fact": "owner", "now": "dana\nx"}), "changed.facts.now", ReasonShape},
		{"band with no old value", facts(map[string]any{"fact": "band", "now": "high"}), "changed.facts.was", ReasonMissing},
		{"band not listed", facts(map[string]any{"fact": "band", "was": "medium", "now": "critical"}), "changed.facts.now", ReasonUnknownValue},
		{"stage not listed", facts(map[string]any{"fact": "stage", "was": "observed", "now": "retired"}), "changed.facts.now", ReasonUnknownValue},
		{"tools with one value", facts(map[string]any{"fact": "tool", "was": "a"}), "changed.facts.was", ReasonShape},
		{"tools with no change", facts(map[string]any{"fact": "tool"}), "changed.facts.added", ReasonMissing},
		{"platform not a source id", facts(map[string]any{"fact": "platform", "removed": []any{"Git Hub"}}), "changed.facts.removed", ReasonShape},
		{"scope that is no scope", facts(map[string]any{"fact": "oauth_scope", "added": []any{"a b"}}), "changed.facts.added", ReasonShape},
		{"gone without a name", gone(map[string]any{"name": nil}), "gone.name", ReasonMissing},
		{"gone with a type not listed", gone(map[string]any{"agent_type": "bot"}), "gone.agent_type", ReasonUnknownValue},
		{"gone with a machine in capitals", gone(map[string]any{"devices": []any{"LP 1"}}), "gone.devices", ReasonDevice},
		{"gone without a source", gone(map[string]any{"sources": nil}), "gone.sources", ReasonMissing},
		{"gone without a time", gone(map[string]any{"last_seen": nil}), "gone.last_seen", ReasonMissing},
		{"gone with a long owner", gone(map[string]any{"owner": str(400)}), "gone.owner", ReasonTooLong},
		{"why not listed", unchecked(map[string]any{"why": "tired"}), "not_checked.why", ReasonUnknownValue},
		{"nothing not checked", unchecked(map[string]any{"agents": 0}), "not_checked.agents", ReasonShape},
		{"first read of no agent", map[string]any{"first_read": []any{map[string]any{"source": "okta", "agents": 0}}}, "first_read.agents", ReasonShape},
		{"first read by the same version", map[string]any{"first_read": []any{map[string]any{"source": "okta", "other_version": false, "agents": 1}}}, "first_read.other_version", ReasonShape},
	} {
		t.Run(c.name, func(t *testing.T) {
			report, refused := parseMap(t, changesReport(c.changes))
			requireNotNil(t, report)
			assertNil(t, report.Changes)
			assertEqual(t, []Refusal{{Index: 0, Block: BlockChanges, Field: c.field, Reason: c.reason}}, refused)
		})
	}

	report, refused := parseMap(t, reportV2(map[string]any{"changes": []any{}}))
	requireNotNil(t, report)
	assertEqual(t, []Refusal{{Index: 0, Block: BlockChanges, Reason: ReasonObject}}, refused)

	// Where nothing was compared there is nothing to say but that.
	for _, status := range []string{ChangesFirstRun, ChangesOff} {
		for field, value := range map[string]any{"since": "2026-11-02T02:15:00Z", "new": []any{changedID}, "gone": []any{}, "not_checked": []any{}} {
			_, refused := parseMap(t, reportV2(map[string]any{"changes": map[string]any{"status": status, field: value}}))
			assertEqual(t, []Refusal{{Index: 0, Block: BlockChanges, Field: field, Reason: ReasonShape}}, refused)
		}
	}
}

// An owner can be an address or the name of an account, and either side can be
// missing: nobody was known before, or nobody is now.
func TestChanges_Owners(t *testing.T) {
	for _, f := range []map[string]any{
		{"fact": "owner", "was": "dana"}, {"fact": "owner", "now": "sam@corp.test"}, {"fact": "owner", "was": "dana", "now": "sam@corp.test"},
	} {
		_, refused := parseMap(t, changesReport(map[string]any{"changed": []any{map[string]any{"id": changedID, "facts": []any{f}}}}))
		assertEmpty(t, refused)
	}
}

// A Console that reads version 1 gets nothing of it.
func TestChanges_NotInVersion1(t *testing.T) {
	report, refused := parseMap(t, changesReport(nil))
	requireEmpty(t, refused)
	v1, _ := V1Form(report, testNow)
	requireNotNil(t, v1)
	assertNil(t, v1.Changes)
}

func TestPrivacy_ChangesRefuseCredentials(t *testing.T) {
	for _, secret := range plantedSecrets {
		for field, changes := range map[string]map[string]any{
			"gone.name":           {"gone": []any{with(testChanges(nil)["gone"].([]any)[0].(map[string]any), map[string]any{"name": secret})}},
			"gone.owner":          {"gone": []any{with(testChanges(nil)["gone"].([]any)[0].(map[string]any), map[string]any{"owner": secret})}},
			"changed.facts.now":   {"changed": []any{map[string]any{"id": changedID, "facts": []any{map[string]any{"fact": "owner", "now": secret}}}}},
			"changed.facts.added": {"changed": []any{map[string]any{"id": changedID, "facts": []any{map[string]any{"fact": "credential", "added": []any{secret}}}}}},
			"not_checked.source":  {"not_checked": []any{map[string]any{"source": secret, "why": "failed", "agents": 1, "changes": 0}}},
			"first_read.source":   {"first_read": []any{map[string]any{"source": secret, "agents": 1}}},
		} {
			report, refused := parseMap(t, changesReport(changes))
			requireLen(t, refused, 1, "%s: %q", field, secret)
			assertEqual(t, field, refused[0].Field, "%q", secret)
			assertNil(t, report.Changes)
			assertNotContains(t, string(mustJSON(t, refused)), secret, "%s: the refusal repeats the value", field)
		}
	}
}
