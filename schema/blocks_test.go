package schema

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// blockReport is a version 2 report with one block set to the given entries.
func blockReport(block string, entries ...map[string]any) map[string]any {
	list := make([]any, len(entries))
	for i, e := range entries {
		list[i] = e
	}
	return reportV2(map[string]any{block: list})
}

func parseMap(t *testing.T, r map[string]any) (*Report, []Refusal) {
	t.Helper()
	return ParseReport(mustJSON(t, r), testNow)
}

// oneRefusal is the only refusal of a report that is read, with the entries that
// passed.
func oneRefusal(t *testing.T, r map[string]any) Refusal {
	t.Helper()
	report, refused := parseMap(t, r)
	requireNotNil(t, report)
	requireLen(t, refused, 1)
	return refused[0]
}

func wholeRefusal(t *testing.T, r map[string]any) Refusal {
	t.Helper()
	report, refused := parseMap(t, r)
	assertNil(t, report)
	requireLen(t, refused, 1)
	assertEqual(t, WholeReport, refused[0].Index)
	return refused[0]
}

var testObsID = strings.Repeat("ab", 32)

func testAgent(changes map[string]any) map[string]any {
	return fixtureAgent([]string{testObsID}, changes)
}

func testPart() map[string]any {
	return map[string]any{"type": "skill", "name": "review", "scope": "user"}
}

// Each v1 golden report, raised to version 2 with a connector and a role on every
// observation, reads with no refusal, and each observation is what version 1
// read, but for the two fields and the version.
func TestV2_ReadsLikeV1(t *testing.T) {
	raise := func(t *testing.T, raw []byte) []byte {
		t.Helper()
		var report map[string]any
		requireNoError(t, json.Unmarshal(raw, &report))
		report["schema_version"] = "2"
		list, _ := report["observations"].([]any)
		for _, item := range list {
			o := item.(map[string]any)
			o["schema_version"] = "2"
			o["connector"] = "legacy"
			o["role"] = "found"
		}
		return mustJSON(t, report)
	}
	same := func(t *testing.T, raw []byte) {
		t.Helper()
		v1, refused1 := ParseReportV1(raw, testNow)
		requireEmpty(t, refused1)
		v2, refused2 := ParseReport(raise(t, raw), testNow)
		requireEmpty(t, refused2)
		requireLen(t, v2.Observations, len(v1.Observations))
		for i, got := range v2.Observations {
			assertEqual(t, "legacy", got.Connector)
			assertEqual(t, RoleFound, got.Role)
			got.Connector, got.Role, got.SchemaVersion = "", "", Version1
			assertTrue(t, reflect.DeepEqual(v1.Observations[i], got), "observation %d differs", i)
		}
		v2.SchemaVersion = Version1
		v2.Observations = nil
		v1.Observations = nil
		assertTrue(t, reflect.DeepEqual(v1, v2), "the report fields differ")
	}

	var valid []validExample
	requireNoError(t, json.Unmarshal(readGolden(t, "valid.json"), &valid))
	for _, ex := range valid {
		t.Run("valid "+ex.Name, func(t *testing.T) { same(t, reportFor(t, ex.Observation)) })
	}
	entries, err := fs.ReadDir(goldenV1(t), ".")
	requireNoError(t, err)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "report-") {
			t.Run(e.Name(), func(t *testing.T) { same(t, readGolden(t, e.Name())) })
		}
	}
}

// A bad entry is refused alone: the entries on either side of it stand.
func TestBlocks_EntryRefusedAlone(t *testing.T) {
	bad := testAgent(map[string]any{"owner": map[string]any{"person": "dana@corp.test", "via": "nobody", "strength": "strong"}})
	second := fixtureAgent([]string{testObsID}, map[string]any{"id": AgentID("process-name:x"), "name": "Second"})
	report, refused := parseMap(t, blockReport(BlockAgents, testAgent(nil), bad, second))
	requireNotNil(t, report)
	assertEqual(t, []Refusal{{Index: 1, Block: BlockAgents, Field: "owner.via", Reason: ReasonUnknownValue}}, refused)
	requireLen(t, report.Agents, 2)
	assertEqual(t, "Claude Code", report.Agents[0].Name)
	assertEqual(t, "Second", report.Agents[1].Name)

	// An entry that is not an object is refused with no field.
	raw := mustJSON(t, reportV2(map[string]any{BlockSources: []any{3}}))
	_, refused = ParseReport(raw, testNow)
	assertEqual(t, []Refusal{{Index: 0, Block: BlockSources, Reason: ReasonObject}}, refused)

	// A refusal of a block entry carries its block in the JSON, and a v1 refusal does not.
	assertContains(t, string(mustJSON(t, refused)), `"block":"sources"`)
	assertNotContains(t, string(mustJSON(t, Refusal{Index: 0, Field: "name", Reason: ReasonShape})), "block")
}

// Sets in any order give the same bytes.
func TestBlocks_SetsAreSorted(t *testing.T) {
	build := func(reverse bool) map[string]any {
		order := func(items ...string) []any {
			s := slices.Clone(items)
			slices.Sort(s)
			if reverse {
				slices.Reverse(s)
			}
			out := make([]any, len(s))
			for i, v := range s {
				out[i] = v
			}
			return out
		}
		sig, repo := fixtureSig("claude-code"), "repo:github.com/acme/agents:src/agent.py#agt_1a2b3c4d"
		part := map[string]any{"type": "hook", "name": "audit", "scope": "managed", "tools": order("Bash", "Edit", "Read"), "flags": order("shell_any", "approvals_off")}
		return reportV2(map[string]any{
			"sources": []any{map[string]any{"id": "endpoint", "roles": order("found", "control", "risk"), "status": "used", "tested": "live",
				"observations": 1, "gaps": order(GapScanDeadline, GapSkippedCap)}},
			"recommendations": []any{map[string]any{"column": "owner", "agents": 1, "connectors": order("okta", "entra", "github")}},
			"agents": []any{testAgent(map[string]any{
				"keys": order(sig, repo, "process-name:claude"), "primary_key": repo, "id": AgentID(repo),
				"aliases": order(AgentID("a"), AgentID("b"), AgentID("c")), "fingerprints": order("process:claude", "process:cursor"),
				"devices": order("lp-0142", "lp-0143"), "not_checked": order("cloudtrail", "credential_use"),
				"sources": order("okta", "endpoint"), "observations": order(strings.Repeat("ab", 32), strings.Repeat("cd", 32)),
				"parts": []any{part},
			})},
			"setups": []any{map[string]any{"repo": "github.com/acme/agents", "client": "claude-code", "parts": []any{part},
				"findings": map[string]any{"low": 0, "medium": 0, "high": 0, "critical": 0}}},
		})
	}
	a, refusedA := parseMap(t, build(false))
	b, refusedB := parseMap(t, build(true))
	requireEmpty(t, refusedA)
	requireEmpty(t, refusedB)
	canonA, err := a.Canonical()
	requireNoError(t, err)
	canonB, err := b.Canonical()
	requireNoError(t, err)
	assertEqual(t, string(canonA), string(canonB))
	assertEqual(t, []string{"Bash", "Edit", "Read"}, a.Agents[0].Parts[0].Tools)
	assertEqual(t, []string{"approvals_off", "shell_any"}, a.Setups[0].Parts[0].Flags)
}

// Every check of tool and run, of the block lists, and of each entry, in the
// order the schema takes them.
func TestBlocks_Checks(t *testing.T) {
	many := func(n int, entry map[string]any) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = entry
		}
		return out
	}
	str := func(n int) string { return strings.Repeat("a", n) }
	type whole struct {
		name          string
		report        map[string]any
		field, reason string
	}
	tool := func(c map[string]any) map[string]any { return reportV2(map[string]any{"tool": with(fixtureTool(), c)}) }
	run := func(c map[string]any) map[string]any {
		return reportV2(map[string]any{"run": with(fixtureRun(1, 3), c)})
	}
	wholes := []whole{
		{"tool not an object", reportV2(map[string]any{"tool": "x"}), "tool", ReasonObject},
		{"tool without a name", tool(map[string]any{"name": nil}), "tool.name", ReasonMissing},
		{"tool name in capitals", tool(map[string]any{"name": "Shadow"}), "tool.name", ReasonShape},
		{"tool without a version", tool(map[string]any{"version": nil}), "tool.version", ReasonMissing},
		{"tool version dev is read", reportV2(map[string]any{"tool": map[string]any{"name": "shadow-ai", "version": "dev"}}), "", ""},
		{"tool signatures not a date", tool(map[string]any{"signatures": "2026-13-40"}), "tool.signatures", ReasonShape},
		{"tool signatures with a time", tool(map[string]any{"signatures": "2026-11-01T00:00:00Z"}), "tool.signatures", ReasonShape},
		{"tool extra field", tool(map[string]any{"path": "/usr/bin/x"}), "tool.path", ReasonNotInSchema},
		{"run id too short", run(map[string]any{"id": "abc"}), "run.id", ReasonShape},
		{"run id in capitals", run(map[string]any{"id": strings.ToUpper(fixtureRunID)}), "run.id", ReasonShape},
		{"run part 0", run(map[string]any{"part": 0}), "run.part", ReasonShape},
		{"run part over parts", run(map[string]any{"part": 4}), "run.part", ReasonShape},
		{"run without parts", run(map[string]any{"parts": nil}), "run.parts", ReasonMissing},
		{"run parts over 1000", run(map[string]any{"parts": 1001}), "run.parts", ReasonShape},
		{"run without interactive", run(map[string]any{"interactive": nil}), "run.interactive", ReasonMissing},
		{"run interactive as a word", run(map[string]any{"interactive": "no"}), "run.interactive", ReasonShape},
		{"run not pseudonymized", run(map[string]any{"pseudonymized": false}), "run.pseudonymized", ReasonShape},
		{"run pseudonymized as a word", run(map[string]any{"pseudonymized": "yes"}), "run.pseudonymized", ReasonShape},
		{"sources not a list", reportV2(map[string]any{"sources": map[string]any{}}), "sources", ReasonList},
		{"sources a string", reportV2(map[string]any{"sources": "null"}), "sources", ReasonList},
		{"sources too many", reportV2(map[string]any{"sources": many(257, fixtureSource("endpoint", []any{"found"}, 0))}), "sources", ReasonTooMany},
		{"recommendations too many", reportV2(map[string]any{"recommendations": many(5, map[string]any{})}), "recommendations", ReasonTooMany},
		{"agents not a list", reportV2(map[string]any{"agents": "x"}), "agents", ReasonList},
		{"setups not a list", reportV2(map[string]any{"setups": 1}), "setups", ReasonList},
	}
	for _, c := range wholes {
		t.Run(c.name, func(t *testing.T) {
			if c.reason == "" {
				report, refused := parseMap(t, c.report)
				requireEmpty(t, refused)
				assertEqual(t, "dev", report.Tool.Version)
				return
			}
			got := wholeRefusal(t, c.report)
			assertEqual(t, Refusal{Index: WholeReport, Field: c.field, Reason: c.reason}, got)
		})
	}

	// A tool and a run that are fine are kept, and false is kept.
	report, refused := parseMap(t, reportV2(nil))
	requireEmpty(t, refused)
	assertEqual(t, Tool{Name: "shadow-ai", Version: "0.1.0", Signatures: "2026-11-01"}, *report.Tool)
	assertEqual(t, Run{ID: fixtureRunID, Part: 1, Parts: 1, Interactive: false}, *report.Run)
	canonical, err := report.Canonical()
	requireNoError(t, err)
	assertContains(t, string(canonical), `"interactive":false`)

	// The checks run in order: a report field first, then tool, then run, then the
	// lists, then the observations.
	r := reportV2(map[string]any{"tool": "x", "run": "y", "sources": 1, "interactive": 1})
	assertEqual(t, "interactive", wholeRefusal(t, r).Field)
	delete(r, "interactive")
	assertEqual(t, "tool", wholeRefusal(t, r).Field)
	r["tool"] = fixtureTool()
	assertEqual(t, "run", wholeRefusal(t, r).Field)
	r["run"] = fixtureRun(1, 1)
	assertEqual(t, "sources", wholeRefusal(t, r).Field)

	type entry struct {
		name          string
		block         string
		entry         map[string]any
		field, reason string
	}
	src := func(c map[string]any) map[string]any { return with(fixtureSource("endpoint", []any{"found"}, 3), c) }
	rec := func(c map[string]any) map[string]any {
		return with(map[string]any{"column": "found", "agents": 2, "connectors": []any{"okta"}}, c)
	}
	setup := func(c map[string]any) map[string]any {
		return with(map[string]any{"repo": "github.com/acme/agents", "client": "claude-code", "findings": map[string]any{"low": 0, "medium": 1, "high": 0, "critical": 0}}, c)
	}
	owner := func(c map[string]any) map[string]any {
		return with(map[string]any{"person": "dana@corp.test", "via": "device_owner", "strength": "strong"}, c)
	}
	entries := []entry{
		{"source unknown field", BlockSources, src(map[string]any{"extra": 1}), "extra", ReasonNotInSchema},
		{"source without roles", BlockSources, src(map[string]any{"roles": nil}), "roles", ReasonMissing},
		{"source with empty roles", BlockSources, src(map[string]any{"roles": []any{}}), "roles", ReasonShape},
		{"source bad role", BlockSources, src(map[string]any{"roles": []any{"boss"}}), "roles", ReasonUnknownValue},
		{"source bad tested", BlockSources, src(map[string]any{"tested": "maybe"}), "tested", ReasonUnknownValue},
		{"source negative observations", BlockSources, src(map[string]any{"observations": -1}), "observations", ReasonShape},
		{"source over a billion observations", BlockSources, src(map[string]any{"observations": 1_000_000_001}), "observations", ReasonShape},
		{"source gaps over 64", BlockSources, src(map[string]any{"gaps": func() []any {
			out := make([]any, 65)
			for i := range out {
				out[i] = "gap" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26))
			}
			return out
		}()}), "gaps", ReasonTooMany},
		{"source gap with a colon", BlockSources, src(map[string]any{"gaps": []any{"read_denied:home"}}), "gaps", ReasonShape},
		{"source bad problem", BlockSources, src(map[string]any{"problem": "the provider said no"}), "problem", ReasonUnknownValue},
		{"source last_ok in the future", BlockSources, src(map[string]any{"last_ok": "2027-01-01T00:00:00Z"}), "last_ok", ReasonFuture},
		{"recommendation bad column", BlockRecommendations, rec(map[string]any{"column": "money"}), "column", ReasonUnknownValue},
		{"recommendation with no connectors", BlockRecommendations, rec(map[string]any{"connectors": []any{}}), "connectors", ReasonShape},
		{"recommendation connectors over 64", BlockRecommendations, rec(map[string]any{"connectors": func() []any {
			out := make([]any, 65)
			for i := range out {
				out[i] = "c" + str(i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26))
			}
			return out
		}()}), "connectors", ReasonTooMany},
		{"agent id wrong shape", BlockAgents, testAgent(map[string]any{"id": "dsc_XYZ"}), "id", ReasonShape},
		{"agent alias wrong shape", BlockAgents, testAgent(map[string]any{"aliases": []any{"x"}}), "aliases", ReasonShape},
		{"agent without a name", BlockAgents, testAgent(map[string]any{"name": nil}), "name", ReasonMissing},
		{"agent bad type", BlockAgents, testAgent(map[string]any{"agent_type": "robot"}), "agent_type", ReasonUnknownValue},
		{"agent layer 5", BlockAgents, testAgent(map[string]any{"layer": 5}), "layer", ReasonLayer},
		{"agent without keys", BlockAgents, testAgent(map[string]any{"keys": nil}), "keys", ReasonMissing},
		{"agent with empty keys", BlockAgents, testAgent(map[string]any{"keys": []any{}}), "keys", ReasonShape},
		{"agent key of a person", BlockAgents, testAgent(map[string]any{"keys": []any{"email:dana@corp.test"}}), "keys", ReasonKey},
		{"agent key of a device", BlockAgents, testAgent(map[string]any{"keys": []any{fixtureDevice}}), "keys", ReasonKey},
		{"agent key of a credential", BlockAgents, testAgent(map[string]any{"keys": []any{"cred:okta:svc-0001"}}), "keys", ReasonKey},
		{"agent key that is no key", BlockAgents, testAgent(map[string]any{"keys": []any{"nonsense"}}), "keys", ReasonKey},
		{"agent keys with no rank", BlockAgents, testAgent(map[string]any{"keys": []any{"process-name:claude"}, "primary_key": "process-name:claude"}), "primary_key", ReasonShape},
		{"agent without a primary key", BlockAgents, testAgent(map[string]any{"primary_key": nil}), "primary_key", ReasonMissing},
		{"agent bad fingerprint", BlockAgents, testAgent(map[string]any{"fingerprints": []any{"process:"}}), "fingerprints", ReasonFingerprint},
		{"agent bad device", BlockAgents, testAgent(map[string]any{"devices": []any{"LP-0142"}}), "devices", ReasonDevice},
		{"agent owner with no one", BlockAgents, testAgent(map[string]any{"owner": owner(map[string]any{"person": nil})}), "owner.person", ReasonMissing},
		{"agent owner with both", BlockAgents, testAgent(map[string]any{"owner": owner(map[string]any{"account": "dana"})}), "owner.account", ReasonShape},
		{"agent owner weak by a device", BlockAgents, testAgent(map[string]any{"owner": owner(map[string]any{"strength": "weak"})}), "owner.strength", ReasonShape},
		{"agent owner strong by an account", BlockAgents, testAgent(map[string]any{"owner": map[string]any{"account": "dana", "via": "home_account", "strength": "strong"}}), "owner.strength", ReasonShape},
		{"agent owner weak by a committer", BlockAgents, testAgent(map[string]any{"owner": owner(map[string]any{"via": "committer", "strength": "weak"})}), "", ""},
		{"agent owner account by a home account", BlockAgents, testAgent(map[string]any{"owner": map[string]any{"account": "dana", "via": "home_account", "strength": "weak"}}), "", ""},
		{"agent owner and unowned", BlockAgents, testAgent(map[string]any{"unowned": true}), "unowned", ReasonShape},
		{"agent unowned false", BlockAgents, testAgent(map[string]any{"owner": nil, "unowned": false}), "unowned", ReasonShape},
		{"agent touch bad kind", BlockAgents, testAgent(map[string]any{"touches": []any{map[string]any{"kind": "door", "value": "x"}}}), "touches.kind", ReasonUnknownValue},
		{"agent touch host with a path", BlockAgents, testAgent(map[string]any{"touches": []any{map[string]any{"kind": "host", "value": "a.corp.test/x"}}}), "touches.value", ReasonShape},
		{"agent touch scope with spaces", BlockAgents, testAgent(map[string]any{"touches": []any{map[string]any{"kind": "oauth_scope", "value": "a b"}}}), "touches.value", ReasonShape},
		{"agent risk bad signal", BlockAgents, testAgent(map[string]any{"risks": []any{map[string]any{"signal": "bad", "severity": "low", "sources": 1}}}), "risks.signal", ReasonUnknownValue},
		{"agent risk bad severity", BlockAgents, testAgent(map[string]any{"risks": []any{map[string]any{"signal": "cve", "severity": "huge", "sources": 1}}}), "risks.severity", ReasonUnknownValue},
		{"agent risk with no sources", BlockAgents, testAgent(map[string]any{"risks": []any{map[string]any{"signal": "cve", "severity": "low", "sources": 0}}}), "risks.sources", ReasonShape},
		{"agent score over 100", BlockAgents, testAgent(map[string]any{"score": 101}), "score", ReasonShape},
		{"agent bad band", BlockAgents, testAgent(map[string]any{"band": "critical"}), "band", ReasonUnknownValue},
		{"agent factor points over 100", BlockAgents, testAgent(map[string]any{"factors": []any{map[string]any{"factor": "x", "points": 101}}}), "factors.points", ReasonShape},
		{"agent factor name in capitals", BlockAgents, testAgent(map[string]any{"factors": []any{map[string]any{"factor": "No Control", "points": 1}}}), "factors.factor", ReasonShape},
		{"agent score_partial false", BlockAgents, testAgent(map[string]any{"score_partial": false}), "score_partial", ReasonShape},
		{"agent not_checked with spaces", BlockAgents, testAgent(map[string]any{"not_checked": []any{"a b"}}), "not_checked", ReasonShape},
		{"agent bad stage", BlockAgents, testAgent(map[string]any{"stage": "wild"}), "stage", ReasonUnknownValue},
		{"agent control strength 5", BlockAgents, testAgent(map[string]any{"control": map[string]any{"mechanism": "agt", "strength": 5}}), "control.strength", ReasonShape},
		{"agent control bad mechanism", BlockAgents, testAgent(map[string]any{"control": map[string]any{"mechanism": "wall", "strength": 1}}), "control.mechanism", ReasonUnknownValue},
		{"agent control without strength", BlockAgents, testAgent(map[string]any{"control": map[string]any{"mechanism": "agt"}}), "control.strength", ReasonMissing},
		{"agent part without a name", BlockAgents, testAgent(map[string]any{"parts": []any{map[string]any{"type": "skill", "scope": "user"}}}), "parts.name", ReasonMissing},
		{"agent part bad type", BlockAgents, testAgent(map[string]any{"parts": []any{map[string]any{"type": "gadget", "name": "x", "scope": "user"}}}), "parts.type", ReasonUnknownValue},
		{"agent part tool with an argument", BlockAgents, testAgent(map[string]any{"parts": []any{with(testPart(), map[string]any{"tools": []any{"Bash(rm -rf x)"}})}}), "parts.tools", ReasonShape},
		{"agent part bad flag", BlockAgents, testAgent(map[string]any{"parts": []any{with(testPart(), map[string]any{"flags": []any{"loud"}})}}), "parts.flags", ReasonUnknownValue},
		{"agent part extra field", BlockAgents, testAgent(map[string]any{"parts": []any{with(testPart(), map[string]any{"path": "x"})}}), "parts.path", ReasonNotInSchema},
		{"agent parts_read true", BlockAgents, testAgent(map[string]any{"parts_read": true}), "parts_read", ReasonShape},
		{"agent parts_read false is read", BlockAgents, testAgent(map[string]any{"parts_read": false}), "", ""},
		{"agent parts_read on a workload", BlockAgents, testAgent(map[string]any{"agent_type": "workload", "parts_read": false}), "parts_read", ReasonShape},
		{"agent isolation level 6", BlockAgents, testAgent(map[string]any{"isolation": map[string]any{"level": 6}}), "isolation.level", ReasonShape},
		{"agent isolation level 5 is read", BlockAgents, testAgent(map[string]any{"isolation": map[string]any{"level": 5, "source": "github.com/acme/agents"}}), "", ""},
		{"agent isolation source in capitals", BlockAgents, testAgent(map[string]any{"isolation": map[string]any{"level": 2, "source": "GitHub.com/Acme/x"}}), "isolation.source", ReasonShape},
		{"agent bad action", BlockAgents, testAgent(map[string]any{"action": "panic"}), "action", ReasonUnknownValue},
		{"agent confidence 101", BlockAgents, testAgent(map[string]any{"confidence": 101}), "confidence", ReasonConfidence},
		{"agent without sources", BlockAgents, testAgent(map[string]any{"sources": []any{}}), "sources", ReasonShape},
		{"agent third_party_only false", BlockAgents, testAgent(map[string]any{"third_party_only": false}), "third_party_only", ReasonShape},
		{"agent without observations", BlockAgents, testAgent(map[string]any{"observations": nil}), "observations", ReasonMissing},
		{"agent observation not a digest", BlockAgents, testAgent(map[string]any{"observations": []any{"abc"}}), "observations", ReasonShape},
		{"agent extra field", BlockAgents, testAgent(map[string]any{"serial": "x"}), "serial", ReasonNotInSchema},
		{"setup without findings", BlockSetups, setup(map[string]any{"findings": nil}), "findings", ReasonMissing},
		{"setup finding missing", BlockSetups, setup(map[string]any{"findings": map[string]any{"low": 0}}), "findings.medium", ReasonMissing},
		{"setup bad client", BlockSetups, setup(map[string]any{"client": "Claude Code"}), "client", ReasonShape},
		{"setup parts bad scope", BlockSetups, setup(map[string]any{"parts": []any{with(testPart(), map[string]any{"scope": "world"})}}), "parts.scope", ReasonUnknownValue},
	}
	for _, c := range entries {
		t.Run(c.name, func(t *testing.T) {
			report, refused := parseMap(t, blockReport(c.block, c.entry))
			requireNotNil(t, report)
			if c.reason == "" {
				requireEmpty(t, refused)
				return
			}
			assertEqual(t, []Refusal{{Index: 0, Block: c.block, Field: c.field, Reason: c.reason}}, refused)
		})
	}

	// More than 1,000 items in a list inside an entry, and 65 tools, are refused.
	items := make([]any, 1001)
	for i := range items {
		items[i] = AgentID(string(rune(i)) + "x")
	}
	got := oneRefusal(t, blockReport(BlockAgents, testAgent(map[string]any{"aliases": items})))
	assertEqual(t, Refusal{Index: 0, Block: BlockAgents, Field: "aliases", Reason: ReasonTooMany}, got)
	tools := make([]any, 65)
	for i := range tools {
		tools[i] = "tool" + string(rune('a'+i/26)) + string(rune('a'+i%26))
	}
	got = oneRefusal(t, blockReport(BlockAgents, testAgent(map[string]any{"parts": []any{with(testPart(), map[string]any{"tools": tools})}})))
	assertEqual(t, Refusal{Index: 0, Block: BlockAgents, Field: "parts.tools", Reason: ReasonTooMany}, got)

	// Values kept for later waves are read.
	report, refused = parseMap(t, blockReport(BlockAgents, testAgent(map[string]any{
		"stage": "isolated", "control": map[string]any{"mechanism": "openshell", "strength": 4},
		"isolation": map[string]any{"level": 4}, "score": 0,
	})))
	requireEmpty(t, refused)
	assertEqual(t, 0, *report.Agents[0].Score)
	assertEqual(t, 4, report.Agents[0].Control.Strength)
}

// A credential in a text field of a block is refused for that field, and the
// refusal never repeats it.
func TestPrivacy_BlockFieldsRefuseCredentials(t *testing.T) {
	type target struct {
		field string
		build func(secret string) map[string]any
	}
	targets := []target{
		{"owner.account", func(s string) map[string]any {
			return blockReport(BlockAgents, testAgent(map[string]any{"owner": map[string]any{"account": s, "via": "home_account", "strength": "weak"}}))
		}},
		{"touches.value", func(s string) map[string]any {
			return blockReport(BlockAgents, testAgent(map[string]any{"touches": []any{map[string]any{"kind": "credential", "value": s}}}))
		}},
		{"parts.name", func(s string) map[string]any {
			return blockReport(BlockAgents, testAgent(map[string]any{"parts": []any{with(testPart(), map[string]any{"name": s})}}))
		}},
		{"parts.tools", func(s string) map[string]any {
			return blockReport(BlockAgents, testAgent(map[string]any{"parts": []any{with(testPart(), map[string]any{"tools": []any{s}})}}))
		}},
		{"tool.name", func(s string) map[string]any {
			return reportV2(map[string]any{"tool": with(fixtureTool(), map[string]any{"name": s})})
		}},
		{"id", func(s string) map[string]any {
			return blockReport(BlockSources, with(fixtureSource("endpoint", []any{"found"}, 1), map[string]any{"id": s}))
		}},
		{"repo", func(s string) map[string]any {
			return blockReport(BlockSetups, map[string]any{"repo": s, "client": "claude-code", "findings": map[string]any{"low": 0, "medium": 0, "high": 0, "critical": 0}})
		}},
	}
	for _, secret := range plantedSecrets {
		for _, tg := range targets {
			r := tg.build(secret)
			report, refused := parseMap(t, r)
			requireLen(t, refused, 1, "%s: %q", tg.field, secret)
			assertEqual(t, tg.field, refused[0].Field, "%q", secret)
			if report != nil {
				assertEmpty(t, report.Agents)
				assertEmpty(t, report.Sources)
				assertEmpty(t, report.Setups)
			}
			assertNotContains(t, string(mustJSON(t, refused)), secret, "%s: the refusal repeats the value", tg.field)
		}
	}
}

// No refusal repeats a value it read, in attributes, keys and each block, or the
// name of a field it did not know.
func TestRefusal_HoldsNoValueItRead_V2(t *testing.T) {
	marker := "MARKERVALUEMARKERVALUE"
	var all []Refusal
	collect := func(r map[string]any) {
		t.Helper()
		_, refused := parseMap(t, r)
		requireNotEmpty(t, refused)
		all = append(all, refused...)
	}
	device := goodV2(KindDevice)
	attrs(device)["os"] = marker
	collect(reportV2(map[string]any{"observations": []any{device}}))
	agent := goodV2(KindAgent)
	agent["keys"] = []any{marker}
	collect(reportV2(map[string]any{"observations": []any{agent}}))
	part := goodV2(KindPart)
	attrs(part)[marker] = 1
	collect(reportV2(map[string]any{"observations": []any{part}}))

	collect(reportV2(map[string]any{"tool": with(fixtureTool(), map[string]any{"name": marker})}))
	collect(reportV2(map[string]any{"tool": with(fixtureTool(), map[string]any{marker: 1})}))
	collect(reportV2(map[string]any{"run": with(fixtureRun(1, 1), map[string]any{"id": marker})}))
	collect(blockReport(BlockSources, with(fixtureSource("endpoint", []any{"found"}, 1), map[string]any{"status": marker})))
	collect(blockReport(BlockSources, with(fixtureSource("endpoint", []any{"found"}, 1), map[string]any{marker: 1})))
	collect(blockReport(BlockRecommendations, map[string]any{"column": marker, "agents": 1, "connectors": []any{"okta"}}))
	collect(blockReport(BlockAgents, testAgent(map[string]any{"name": "bad\n" + marker})))
	collect(blockReport(BlockAgents, testAgent(map[string]any{"owner": map[string]any{"person": marker, "via": "device_owner", "strength": "strong"}})))
	collect(blockReport(BlockAgents, testAgent(map[string]any{"keys": []any{marker}})))
	collect(blockReport(BlockAgents, testAgent(map[string]any{"touches": []any{map[string]any{"kind": "host", "value": marker}}})))
	collect(blockReport(BlockAgents, testAgent(map[string]any{"owner": map[string]any{marker: 1}})))
	collect(blockReport(BlockSetups, map[string]any{"repo": marker, "client": "claude-code", "findings": map[string]any{"low": 0, "medium": 0, "high": 0, "critical": 0}}))
	collect(blockReport(BlockSetups, map[string]any{"repo": "github.com/acme/agents", "client": "claude-code", "findings": map[string]any{marker: 0}}))
	assertNotContains(t, string(mustJSON(t, all)), marker)
	assertNotContains(t, strings.ToLower(string(mustJSON(t, all))), strings.ToLower(marker))
}
