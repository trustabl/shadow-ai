package schema

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// reportBodyV2 is a version 2 report's bytes around the given observations.
func reportBodyV2(t *testing.T, observations ...map[string]any) []byte {
	t.Helper()
	list := make([]any, len(observations))
	for i, o := range observations {
		list[i] = o
	}
	return mustJSON(t, map[string]any{
		"schema_version": "2",
		"collector":      "endpoint-osquery",
		"reported_at":    "2026-11-09T02:15:00Z",
		"observations":   list,
	})
}

// goodV2 is an observation of a kind that every version 2 rule accepts, for a
// test to change one thing in. A part is a skill.
func goodV2(kind string) map[string]any {
	o := map[string]any{
		"schema_version": "2",
		"kind":           kind,
		"collector":      "endpoint-osquery",
		"connector":      "osquery",
		"role":           "found",
		"source":         "device:lp-0142",
		"observed_at":    "2026-11-09T02:14:00Z",
		"confidence":     90,
	}
	switch kind {
	case KindAgent, KindLead:
		o["layer"] = 2
		o["agent_type"] = "coding_agent"
		o["name"] = "Claude Code"
		o["fingerprint"] = "process:claude"
		o["evidence"] = map[string]any{"kind": "npm_package", "package": "@anthropic-ai/claude-code", "version": "2.1.0"}
		o["person"] = "dana@corp.test"
		o["keys"] = []any{"process-name:claude"}
	case KindDevice:
		o["evidence"] = map[string]any{"kind": "installed_app", "app": "Managed Agent", "version": "1.0.0"}
		o["keys"] = []any{"device-name:lp-0142", "device-serial:" + strings.Repeat("cd", 32)}
		o["attributes"] = map[string]any{"device": "lp-0142", "os": "darwin", "os_version": "15.1", "managed_by": "jamf",
			"owner": "dana@corp.test", "posture_failed": []any{"disk-encryption", "firewall"}}
	case KindPrincipal:
		o["source"] = "idp:okta"
		o["role"] = "identity"
		o["evidence"] = map[string]any{"kind": "log_event", "provider": "okta", "event": "user.lifecycle.create"}
		o["keys"] = []any{"email:dana@corp.test"}
		o["attributes"] = map[string]any{"address": "dana@corp.test", "principal_type": "person", "provider": "okta", "status": "active"}
	case KindGrant:
		o["source"] = "idp:okta"
		o["role"] = "access"
		o["evidence"] = map[string]any{"kind": "oauth_grant", "provider": "okta", "client_id": "0oa19bntll839dKi6698"}
		o["keys"] = []any{"grant:okta:gr-7731", "oauth:0oa19bntll839dKi6698:dana@corp.test"}
		o["attributes"] = map[string]any{"provider": "okta", "client_id": "0oa19bntll839dKi6698", "scopes": []any{"okta.apps.read", "okta.users.read"},
			"person": "dana@corp.test", "granted_at": "2026-10-01T00:00:00Z", "admin_consent": true, "app": "Notes Agent"}
	case KindControl:
		o["role"] = "control"
		o["evidence"] = map[string]any{"kind": "file", "path": "/etc/agt/policy.json"}
		o["attributes"] = map[string]any{"mechanism": "agt", "strength": 2, "mode": "enforce", "target": "process-name:claude"}
	case KindPart:
		o["evidence"] = map[string]any{"kind": "file", "path": "~/.claude/skills/review/SKILL.md"}
		o["attributes"] = goodPart("skill")
	}
	return o
}

// goodPart is a part's attributes: a skill, a hook, or a managed settings file.
func goodPart(partType string) map[string]any {
	switch partType {
	case "hook":
		return map[string]any{"part_type": "hook", "client": "claude-code", "scope": "managed", "name": "audit", "managed_source": "mdm",
			"plugin": "audit-kit", "marketplace": "acme-tools", "marketplace_source": "acme-registry", "model": "sonnet", "event": "PreToolUse",
			"version": "1.2.0", "enabled": true, "tools": []any{"Bash", "Edit"}, "handler": "command", "matcher": "Bash|Edit", "program": "audit",
			"control": true, "flags": []any{"approvals_off", "shell_any"}}
	case "settings":
		return map[string]any{"part_type": "settings", "client": "claude-code", "scope": "managed", "name": "managed settings", "managed_source": "file",
			"rules": map[string]any{"allow": 12, "ask": 3, "deny": 40}, "default_mode": "acceptedits",
			"disable_all_hooks": false, "allow_managed_hooks_only": true}
	}
	return map[string]any{"part_type": "skill", "client": "claude-code", "scope": "user", "name": "review", "version": "1.0.0", "enabled": true}
}

var allKinds = []string{KindAgent, KindLead, KindDevice, KindPrincipal, KindGrant, KindControl, KindPart}

// refusalV2 is the one refusal of a report holding the observation, at index 0.
func refusalV2(t *testing.T, o map[string]any) Refusal {
	t.Helper()
	report, refused := ParseReport(reportBodyV2(t, o), testNow)
	requireNotNil(t, report)
	assertEmpty(t, report.Observations)
	requireLen(t, refused, 1)
	assertEqual(t, 0, refused[0].Index)
	return refused[0]
}

// parsedV2 is the observation of a report that is accepted whole.
func parsedV2(t *testing.T, o map[string]any) Observation {
	t.Helper()
	report, refused := ParseReport(reportBodyV2(t, o), testNow)
	requireEmpty(t, refused)
	requireNotNil(t, report)
	requireLen(t, report.Observations, 1)
	return report.Observations[0]
}

func assertRefusedV2(t *testing.T, o map[string]any, field, reason string, msg ...any) {
	t.Helper()
	got := refusalV2(t, o)
	assertEqual(t, Refusal{Index: 0, Field: field, Reason: reason}, got, msg...)
}

// attrs is the attributes map of o, for a test to change.
func attrs(o map[string]any) map[string]any {
	return o["attributes"].(map[string]any)
}

// Each v1 golden case gives the same result through ParseReport and
// ParseReportV1, but the one whose report is in version 2, which ParseReport reads.
func TestParseReport_V1PathUnchanged(t *testing.T) {
	set := goldenV1(t)
	same := func(t *testing.T, raw []byte) {
		t.Helper()
		viaAny, refusedAny := ParseReport(raw, testNow)
		viaV1, refusedV1 := ParseReportV1(raw, testNow)
		assertTrue(t, reflect.DeepEqual(viaAny, viaV1), "the reports differ")
		assertEqual(t, refusedV1, refusedAny)
	}

	var valid []validExample
	requireNoError(t, json.Unmarshal(readGolden(t, "valid.json"), &valid))
	requireNotEmpty(t, valid)
	for _, ex := range valid {
		t.Run("valid "+ex.Name, func(t *testing.T) { same(t, reportFor(t, ex.Observation)) })
	}

	entries, err := fs.ReadDir(set, ".")
	requireNoError(t, err)
	reports := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "report-") {
			reports++
			t.Run(e.Name(), func(t *testing.T) { same(t, readGolden(t, e.Name())) })
		}
	}
	assertEqual(t, 4, reports)

	var refusedCases []refusedExample
	requireNoError(t, json.Unmarshal(readGolden(t, "refused.json"), &refusedCases))
	raised := 0
	for _, ex := range refusedCases {
		var head struct {
			Version string `json:"schema_version"`
		}
		requireNoError(t, json.Unmarshal(ex.Report, &head))
		if head.Version == Version2 {
			raised++
			t.Run("v2 report "+ex.Name, func(t *testing.T) {
				report, refused := ParseReport(ex.Report, testNow)
				requireEmpty(t, refused)
				requireNotNil(t, report)
				assertEqual(t, Version2, report.SchemaVersion)
				assertEmpty(t, report.Observations)
			})
			continue
		}
		t.Run("refused "+ex.Name, func(t *testing.T) { same(t, ex.Report) })
	}
	assertEqual(t, 1, raised, "one refused case is a report in version 2")
}

func TestParseReportV1_RefusesV2(t *testing.T) {
	raw := reportBodyV2(t, goodV2(KindDevice))
	report, refused := ParseReport(raw, testNow)
	requireEmpty(t, refused)
	requireNotNil(t, report)

	report, refused = ParseReportV1(raw, testNow)
	assertNil(t, report)
	assertEqual(t, []Refusal{{Index: WholeReport, Field: "schema_version", Reason: ReasonVersion}}, refused)

	// A version 2 report with a field only version 2 has is refused by that field.
	raw = mustJSON(t, map[string]any{"schema_version": "2", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z",
		"observations": []any{}, "tool": map[string]any{}})
	_, refused = ParseReportV1(raw, testNow)
	assertEqual(t, []Refusal{{Index: WholeReport, Field: "tool", Reason: ReasonNotInSchema}}, refused)

	// Any other version is still refused by version.
	report, refused = ParseReport(mustJSON(t, map[string]any{"schema_version": "3", "collector": "endpoint-osquery",
		"reported_at": "2026-11-09T02:15:00Z", "observations": []any{}}), testNow)
	assertNil(t, report)
	assertEqual(t, []Refusal{{Index: WholeReport, Field: "schema_version", Reason: ReasonVersion}}, refused)
}

func TestV2Observation_CheckOrder(t *testing.T) {
	cases := []struct {
		name   string
		kind   string
		change func(o map[string]any)
		field  string
		reason string
	}{
		{"not an object", "", nil, "", ReasonObject},
		{"an unknown field", KindAgent, func(o map[string]any) { o["extra"] = 1 }, "extra", ReasonNotInSchema},
		{"a missing version", KindAgent, func(o map[string]any) { delete(o, "schema_version") }, "schema_version", ReasonMissing},
		{"a version 1 observation", KindAgent, func(o map[string]any) { o["schema_version"] = "1" }, "schema_version", ReasonVersion},
		{"a missing kind", KindAgent, func(o map[string]any) { delete(o, "kind") }, "kind", ReasonMissing},
		{"a kind that is not a string", KindAgent, func(o map[string]any) { o["kind"] = 3 }, "kind", ReasonString},
		{"an unknown kind", KindAgent, func(o map[string]any) { o["kind"] = "gadget" }, "kind", ReasonUnknownValue},
		{"a field the kind does not take", KindDevice, func(o map[string]any) { o["layer"] = 2 }, "layer", ReasonNotInSchema},
		{"the first field the kind does not take", KindDevice, func(o map[string]any) { o["person"] = "dana@corp.test"; o["layer"] = 2 }, "layer", ReasonNotInSchema},
		{"attributes on an agent", KindAgent, func(o map[string]any) { o["attributes"] = map[string]any{} }, "attributes", ReasonNotInSchema},
		{"a collector that is not the report's", KindAgent, func(o map[string]any) { o["collector"] = "other" }, "collector", ReasonNotTheReports},
		{"a missing connector", KindAgent, func(o map[string]any) { delete(o, "connector") }, "connector", ReasonMissing},
		{"a connector that is not a slug", KindAgent, func(o map[string]any) { o["connector"] = "Osquery" }, "connector", ReasonShape},
		{"a missing role", KindAgent, func(o map[string]any) { delete(o, "role") }, "role", ReasonMissing},
		{"an unknown role", KindAgent, func(o map[string]any) { o["role"] = "boss" }, "role", ReasonUnknownValue},
		{"a bad source", KindAgent, func(o map[string]any) { o["source"] = "lp-0142" }, "source", ReasonSource},
		{"a bad time", KindAgent, func(o map[string]any) { o["observed_at"] = "yesterday" }, "observed_at", ReasonTime},
		{"a bad layer", KindAgent, func(o map[string]any) { o["layer"] = 9 }, "layer", ReasonLayer},
		{"a bad agent type", KindAgent, func(o map[string]any) { o["agent_type"] = "robot" }, "agent_type", ReasonUnknownValue},
		{"a bad name", KindAgent, func(o map[string]any) { o["name"] = "a\nb" }, "name", ReasonShape},
		{"a bad fingerprint", KindAgent, func(o map[string]any) { o["fingerprint"] = "nope" }, "fingerprint", ReasonFingerprint},
		{"a bad confidence", KindDevice, func(o map[string]any) { o["confidence"] = 101 }, "confidence", ReasonConfidence},
		{"missing evidence", KindDevice, func(o map[string]any) { delete(o, "evidence") }, "evidence", ReasonMissing},
		{"unknown evidence", KindDevice, func(o map[string]any) { o["evidence"] = map[string]any{"kind": "diary"} }, "evidence.kind", ReasonUnknownValue},
		{"a bad person", KindAgent, func(o map[string]any) { o["person"] = "Dana" }, "person", ReasonAddress},
		{"a lead with no person", KindLead, func(o map[string]any) { delete(o, "person") }, "person", ReasonLeadPerson},
		{"keys that are not a list", KindAgent, func(o map[string]any) { o["keys"] = "process-name:claude" }, "keys", ReasonList},
		{"a bad key", KindAgent, func(o map[string]any) { o["keys"] = []any{"process-name:claude", "nonsense"} }, "keys", ReasonKey},
		{"missing attributes", KindDevice, func(o map[string]any) { delete(o, "attributes") }, "attributes", ReasonMissing},
		{"attributes that are not an object", KindDevice, func(o map[string]any) { o["attributes"] = []any{} }, "attributes", ReasonObject},
		{"a bad attribute", KindDevice, func(o map[string]any) { attrs(o)["os"] = "plan9" }, "attributes.os", ReasonUnknownValue},
		// Two problems: the first check in order refuses.
		{"version before kind", KindAgent, func(o map[string]any) { o["schema_version"] = "1"; o["kind"] = "gadget" }, "schema_version", ReasonVersion},
		{"kind before a misplaced field", KindDevice, func(o map[string]any) { o["kind"] = "gadget"; o["layer"] = 2 }, "kind", ReasonUnknownValue},
		{"a misplaced field before the collector", KindDevice, func(o map[string]any) { o["layer"] = 2; o["collector"] = "other" }, "layer", ReasonNotInSchema},
		{"connector before role", KindAgent, func(o map[string]any) { delete(o, "connector"); delete(o, "role") }, "connector", ReasonMissing},
		{"role before source", KindAgent, func(o map[string]any) { delete(o, "role"); o["source"] = "lp" }, "role", ReasonMissing},
		{"evidence before person", KindAgent, func(o map[string]any) { o["evidence"] = map[string]any{"kind": "diary"}; o["person"] = "Dana" }, "evidence.kind", ReasonUnknownValue},
		{"person before keys", KindAgent, func(o map[string]any) { o["person"] = "Dana"; o["keys"] = []any{"nonsense"} }, "person", ReasonAddress},
		{"keys before attributes", KindDevice, func(o map[string]any) { o["keys"] = []any{"nonsense"}; attrs(o)["os"] = "plan9" }, "keys", ReasonKey},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.kind == "" {
				report, refused := ParseReport(mustJSON(t, map[string]any{"schema_version": "2", "collector": "endpoint-osquery",
					"reported_at": "2026-11-09T02:15:00Z", "observations": []any{3}}), testNow)
				requireNotNil(t, report)
				assertEqual(t, []Refusal{{Index: 0, Field: c.field, Reason: c.reason}}, refused)
				return
			}
			o := goodV2(c.kind)
			c.change(o)
			assertRefusedV2(t, o, c.field, c.reason)
		})
	}
}

// candidateLeadV2 is a lead that says a repo may hold an agent, with no person.
func candidateLeadV2() map[string]any {
	o := goodV2(KindLead)
	delete(o, "person")
	o["source"] = "repo:github.com/acme/agents"
	o["layer"] = 1
	o["agent_type"] = "code_agent"
	o["name"] = "github.com/acme/agents"
	o["fingerprint"] = "repo:github.com/acme/agents:pyproject.toml"
	o["evidence"] = map[string]any{"kind": "repo_file", "path": "pyproject.toml", "sdk": "openai-agents", "language": "python"}
	o["keys"] = []any{"repo:github.com/acme/agents"}
	return o
}

// In version 2 a lead may go without a person only when it comes from a repo
// and its keys name a candidate repo. Every other lead still needs one, and
// version 1 does not change.
func TestV2_CandidateRepoLeadMayGoWithoutPerson(t *testing.T) {
	lead := parsedV2(t, candidateLeadV2())
	assertEqual(t, KindLead, lead.Kind)
	assertEqual(t, "", lead.Person)
	assertEqual(t, []string{"repo:github.com/acme/agents"}, lead.Keys)

	withPerson := candidateLeadV2()
	withPerson["person"] = "dana@corp.test"
	assertEqual(t, "dana@corp.test", parsedV2(t, withPerson).Person)

	moreKeys := candidateLeadV2()
	moreKeys["keys"] = []any{"image:sha256:" + strings.Repeat("9f", 32), "repo:github.com/acme/agents"}
	assertEqual(t, "", parsedV2(t, moreKeys).Person)

	refused := []struct {
		name   string
		change func(o map[string]any)
	}{
		{"a source that is not a repo", func(o map[string]any) { o["source"] = "device:lp-0142" }},
		{"no keys", func(o map[string]any) { delete(o, "keys") }},
		{"no candidate repo key", func(o map[string]any) { o["keys"] = []any{"image:sha256:" + strings.Repeat("9f", 32)} }},
		{"a repo key with a file, not a candidate", func(o map[string]any) {
			o["keys"] = []any{"repo:github.com/acme/agents:src/agents/support.py#agt_1a2b3c4d"}
		}},
		{"a candidate key among keys that are refused", func(o map[string]any) { o["keys"] = []any{"repo:github.com/acme/agents", "nonsense"} }},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			o := candidateLeadV2()
			c.change(o)
			assertRefusedV2(t, o, "person", ReasonLeadPerson)
		})
	}

	t.Run("version 1 still needs the person", func(t *testing.T) {
		v1 := goodObservation()
		v1["kind"] = KindLead
		v1["source"] = "repo:github.com/acme/agents"
		v1["fingerprint"] = "repo:github.com/acme/agents:pyproject.toml"
		v1["layer"] = 1
		v1["agent_type"] = "code_agent"
		delete(v1, "person")
		_, refused := ParseReport(reportBody(t, v1), testNow)
		assertEqual(t, []Refusal{{Index: 0, Field: "person", Reason: ReasonLeadPerson}}, refused)
	})
}

func TestV2_DraftKindsRefused(t *testing.T) {
	for _, kind := range []string{"credential_use", "finding"} {
		o := goodV2(KindDevice)
		o["kind"] = kind
		assertRefusedV2(t, o, "kind", ReasonUnknownValue, kind)
	}
}

func TestV2_AttributesPerKind(t *testing.T) {
	plain := []string{KindDevice, KindPrincipal, KindGrant, KindControl, KindPart}
	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			o := goodV2(kind)
			obs := parsedV2(t, o)
			assertEqual(t, kind, obs.Kind)
			canonical, err := obs.Canonical()
			requireNoError(t, err)
			assertEqual(t, string(canonicalMap(t, o)), string(canonical), "the bytes read back are the bytes sent")
		})
	}
	// The other parts, with every field they hold.
	for _, partType := range []string{"hook", "settings"} {
		o := goodV2(KindPart)
		o["attributes"] = goodPart(partType)
		canonical, err := parsedV2(t, o).Canonical()
		requireNoError(t, err)
		assertEqual(t, string(canonicalMap(t, o)), string(canonical), partType)
	}

	for _, kind := range plain {
		t.Run(kind+" refusals", func(t *testing.T) {
			own := map[string]bool{}
			for _, f := range attributeSchema[kind] {
				own[f.name] = true
			}
			// Another kind's field is not in the schema for this one.
			for _, other := range plain {
				if other == kind {
					continue
				}
				for _, f := range attributeSchema[other] {
					if own[f.name] {
						continue
					}
					o := goodV2(kind)
					attrs(o)[f.name] = "x"
					assertRefusedV2(t, o, "attributes."+f.name, ReasonNotInSchema, other+"."+f.name)
				}
			}
			// A required field that is missing.
			for _, f := range attributeSchema[kind] {
				if !f.required {
					continue
				}
				o := goodV2(kind)
				delete(attrs(o), f.name)
				assertRefusedV2(t, o, "attributes."+f.name, ReasonMissing, f.name)
			}
		})
	}

	// A raw serial is never a device's.
	o := goodV2(KindDevice)
	attrs(o)["serial"] = "C02XK1ABJG5H"
	assertRefusedV2(t, o, "attributes.serial", ReasonNotInSchema)

	// A principal has exactly one of an address and an id.
	o = goodV2(KindPrincipal)
	delete(attrs(o), "address")
	assertRefusedV2(t, o, "attributes.address", ReasonMissing)
	attrs(o)["principal_id"] = "00u1abcd2EFGH3ijkl4M"
	parsedV2(t, o)
	attrs(o)["address"] = "dana@corp.test"
	assertRefusedV2(t, o, "attributes.principal_id", ReasonShape)

	// Values the tables check.
	valueCases := []struct {
		name  string
		kind  string
		field string
		value any
		want  string
	}{
		{"a device name in capitals", KindDevice, "device", "LP-0142", ReasonDevice},
		{"a bad owner", KindDevice, "owner", "Dana", ReasonAddress},
		{"posture_failed with a bad word", KindDevice, "posture_failed", []any{"Disk Encryption"}, ReasonShape},
		{"too many posture_failed words", KindDevice, "posture_failed", manyWords(65), ReasonTooMany},
		{"an unknown principal type", KindPrincipal, "principal_type", "robot", ReasonUnknownValue},
		{"an unknown status", KindPrincipal, "status", "gone", ReasonUnknownValue},
		{"admin_consent that is not a bool", KindGrant, "admin_consent", "yes", ReasonShape},
		{"a bad grant time", KindGrant, "granted_at", "yesterday", ReasonTime},
		{"scopes that are not a list", KindGrant, "scopes", "okta.users.read", ReasonList},
		{"an unknown mechanism", KindControl, "mechanism", "magic", ReasonUnknownValue},
		{"a strength over 4", KindControl, "strength", 5, ReasonShape},
		{"a strength under 0", KindControl, "strength", -1, ReasonShape},
		{"a mode that is not known", KindControl, "mode", "block", ReasonUnknownValue},
		{"a target that is not a key", KindControl, "target", "claude", ReasonKey},
		{"a target that is a sig", KindControl, "target", "sig:claude-code@dev_0123456789abcdef", ReasonKey},
		{"a target that is not an agent form", KindControl, "target", "email:dana@corp.test", ReasonKey},
		{"a part type that is not known", KindPart, "part_type", "gadget", ReasonUnknownValue},
		{"a scope that is not known", KindPart, "scope", "global", ReasonUnknownValue},
		{"a name with a line break", KindPart, "name", "a\nb", ReasonShape},
		{"a name over 200 characters", KindPart, "name", strings.Repeat("a", 201), ReasonTooLong},
		{"a tool holding a call's arguments", KindPart, "tools", []any{"Bash(git push:*)"}, ReasonShape},
		{"too many tools", KindPart, "tools", manyWords(65), ReasonTooMany},
		{"a flag that is not known", KindPart, "flags", []any{"yolo"}, ReasonUnknownValue},
		{"enabled that is not a bool", KindPart, "enabled", 1, ReasonShape},
	}
	for _, c := range valueCases {
		o := goodV2(c.kind)
		attrs(o)[c.field] = c.value
		assertRefusedV2(t, o, "attributes."+c.field, c.want, c.name)
	}

	// rules is an object of exactly allow, ask and deny, each a count.
	rulesCases := []struct {
		name  string
		rules any
		want  string
	}{
		{"not an object", 3, ReasonObject},
		{"a missing count", map[string]any{"allow": 1, "ask": 2}, ReasonShape},
		{"an extra count", map[string]any{"allow": 1, "ask": 2, "deny": 3, "other": 4}, ReasonShape},
		{"a negative count", map[string]any{"allow": -1, "ask": 2, "deny": 3}, ReasonShape},
		{"a count over a million", map[string]any{"allow": 1_000_001, "ask": 2, "deny": 3}, ReasonShape},
		{"a count that is a fraction", map[string]any{"allow": 1.5, "ask": 2, "deny": 3}, ReasonWholeNumber},
	}
	for _, c := range rulesCases {
		o := goodV2(KindPart)
		o["attributes"] = goodPart("settings")
		attrs(o)["rules"] = c.rules
		assertRefusedV2(t, o, "attributes.rules", c.want, c.name)
	}
	o = goodV2(KindPart)
	o["attributes"] = goodPart("hook")
	for _, matcher := range []string{"Bash<", "", strings.Repeat("a", 129), "café"} {
		attrs(o)["matcher"] = matcher
		assertRefusedV2(t, o, "attributes.matcher", ReasonShape)
	}
}

func manyWords(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = "w" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	return out
}

func TestV2_PartPlacement(t *testing.T) {
	cases := []struct {
		name   string
		base   string
		change func(a map[string]any)
		field  string
	}{
		{"a matcher on a skill", "skill", func(a map[string]any) { a["matcher"] = "Bash" }, "matcher"},
		{"an event on a skill", "skill", func(a map[string]any) { a["event"] = "PreToolUse" }, "event"},
		{"a handler on a skill", "skill", func(a map[string]any) { a["handler"] = "command" }, "handler"},
		{"rules on a hook", "hook", func(a map[string]any) { a["rules"] = map[string]any{"allow": 1, "ask": 1, "deny": 1} }, "rules"},
		{"a default mode on a hook", "hook", func(a map[string]any) { a["default_mode"] = "plan" }, "default_mode"},
		{"managed_source with scope user", "skill", func(a map[string]any) { a["managed_source"] = "mdm" }, "managed_source"},
		{"managed_source on a skill", "skill", func(a map[string]any) { a["scope"] = "managed"; a["managed_source"] = "mdm" }, "managed_source"},
		{"disable_all_hooks with scope project", "settings", func(a map[string]any) { a["scope"] = "project"; delete(a, "managed_source") }, "disable_all_hooks"},
		{"control on settings", "settings", func(a map[string]any) { a["control"] = true }, "control"},
		{"control on a person's hook", "hook", func(a map[string]any) { a["scope"] = "user"; delete(a, "managed_source") }, "control"},
		{"a tool pattern on instructions", "skill", func(a map[string]any) { a["part_type"] = "instructions"; a["matcher"] = "Bash" }, "matcher"},
		{"allow_managed_hooks_only on a hook", "hook", func(a map[string]any) { a["allow_managed_hooks_only"] = true }, "allow_managed_hooks_only"},
		{"the first misplaced field in table order", "skill", func(a map[string]any) {
			a["matcher"] = "Bash"
			a["rules"] = map[string]any{"allow": 1, "ask": 1, "deny": 1}
		}, "matcher"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := goodV2(KindPart)
			o["attributes"] = goodPart(c.base)
			c.change(attrs(o))
			assertRefusedV2(t, o, "attributes."+c.field, ReasonShape)
		})
	}
	// Placed right, each is accepted.
	for _, base := range []string{"skill", "hook", "settings"} {
		o := goodV2(KindPart)
		o["attributes"] = goodPart(base)
		parsedV2(t, o)
	}
	o := goodV2(KindPart)
	o["attributes"] = goodPart("settings")
	attrs(o)["scope"] = "user"
	delete(attrs(o), "managed_source")
	delete(attrs(o), "disable_all_hooks")
	delete(attrs(o), "allow_managed_hooks_only")
	parsedV2(t, o)
	o = goodV2(KindPart)
	o["attributes"] = map[string]any{"part_type": "instructions", "client": "codex", "scope": "managed", "name": "AGENTS.md"}
	parsedV2(t, o)
}

func TestKeys_SigRefusedOnObservations(t *testing.T) {
	for _, kind := range allKinds {
		o := goodV2(kind)
		o["keys"] = []any{"sig:claude-code@dev_0123456789abcdef"}
		assertRefusedV2(t, o, "keys", ReasonKey, kind)
	}
}

func TestKeys_AtMost32(t *testing.T) {
	keys := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = "cred:okta:id-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		}
		return out
	}
	o := goodV2(KindAgent)
	o["keys"] = keys(32)
	assertLen(t, parsedV2(t, o).Keys, 32)
	o["keys"] = keys(33)
	assertRefusedV2(t, o, "keys", ReasonTooMany)
}

func TestEvidence_APIRecordOnlyInV2(t *testing.T) {
	apiRecord := func() map[string]any {
		return map[string]any{"kind": "api_record", "provider": "github", "endpoint": "/orgs/{org}/members/{id}",
			"record_id": "rec-7731", "sha256": strings.Repeat("9f", 32)}
	}
	v1 := goodObservation()
	v1["evidence"] = apiRecord()
	report, refused := ParseReport(reportBody(t, v1), testNow)
	requireNotNil(t, report)
	assertEqual(t, []Refusal{{Index: 0, Field: "evidence.kind", Reason: ReasonUnknownValue}}, refused)

	o := goodV2(KindAgent)
	o["evidence"] = apiRecord()
	assertEqual(t, "api_record", parsedV2(t, o).Evidence["kind"])

	cases := map[string]string{
		"no leading slash":    "orgs/members",
		"an empty segment":    "/orgs//members",
		"only empty segments": "//",
		"a dot segment":       "/orgs/./members",
		"a climbing segment":  "/orgs/../members",
		"a query":             "/orgs?id=1",
		"a fragment":          "/orgs#top",
		"a space":             "/orgs members",
		"a URL":               "https://api.corp.test/orgs",
		"a backslash":         "/orgs\\members",
		"over 255 characters": "/" + strings.Repeat("a", 255),
	}
	for name, endpoint := range cases {
		o := goodV2(KindAgent)
		e := apiRecord()
		e["endpoint"] = endpoint
		o["evidence"] = e
		assertRefusedV2(t, o, "evidence.endpoint", ReasonShape, name)
	}
	for _, endpoint := range []string{"/", "/v1/users", "/v1/users/", "/v1/users/{id}/keys", "/a.b/c~d/e:f/g@h"} {
		o := goodV2(KindAgent)
		e := apiRecord()
		e["endpoint"] = endpoint
		o["evidence"] = e
		parsedV2(t, o)
	}
	for _, field := range []string{"provider", "endpoint"} {
		o := goodV2(KindAgent)
		e := apiRecord()
		delete(e, field)
		o["evidence"] = e
		assertRefusedV2(t, o, "evidence."+field, ReasonMissing, field)
	}
	o = goodV2(KindAgent)
	e := apiRecord()
	e["sha256"] = "abc"
	o["evidence"] = e
	assertRefusedV2(t, o, "evidence.sha256", ReasonShape)
}

// Sets in any order give the same bytes.
func TestCanonical_SetsAreSorted(t *testing.T) {
	build := func(kind string, reversed bool) map[string]any {
		o := goodV2(kind)
		flip := func(v ...any) any {
			out := slices.Clone(v)
			if reversed {
				slices.Reverse(out)
			}
			return out
		}
		switch kind {
		case KindDevice:
			attrs(o)["posture_failed"] = flip("a-check", "b-check", "c-check")
			o["keys"] = flip("device-name:lp-0142", "device-serial:"+strings.Repeat("cd", 32))
		case KindGrant:
			attrs(o)["scopes"] = flip("okta.apps.read", "okta.groups.read", "okta.users.read")
			o["keys"] = flip("grant:okta:gr-7731", "oauth:0oa19bntll839dKi6698:dana@corp.test")
		case KindPart:
			a := goodPart("hook")
			a["tools"] = flip("Bash", "Edit", "Read")
			a["flags"] = flip("approvals_off", "sandbox_off", "shell_any")
			o["attributes"] = a
		}
		return o
	}
	for _, kind := range []string{KindDevice, KindGrant, KindPart} {
		sorted, err := parsedV2(t, build(kind, false)).Canonical()
		requireNoError(t, err)
		reversed, err := parsedV2(t, build(kind, true)).Canonical()
		requireNoError(t, err)
		assertEqual(t, string(sorted), string(reversed), kind)
	}
	// A repeated key is one key.
	o := goodV2(KindAgent)
	o["keys"] = []any{"process-name:claude", "process-name:claude"}
	assertEqual(t, []string{"process-name:claude"}, parsedV2(t, o).Keys)
}

// A credential in a field of a new kind is refused, for that field, and the
// refusal never repeats it.
func TestPrivacy_V2FieldsRefuseCredentials(t *testing.T) {
	type target struct {
		kind  string
		part  string
		field string
		set   bool
	}
	targets := []target{
		{kind: KindDevice, field: "device"},
		{kind: KindDevice, field: "os_version"},
		{kind: KindDevice, field: "managed_by"},
		{kind: KindDevice, field: "owner"},
		{kind: KindDevice, field: "posture_failed", set: true},
		{kind: KindPrincipal, field: "address"},
		{kind: KindPrincipal, field: "provider"},
		{kind: KindGrant, field: "provider"},
		{kind: KindGrant, field: "person"},
		{kind: KindGrant, field: "app"},
		{kind: KindGrant, field: "scopes", set: true},
		{kind: KindGrant, field: "client_id"},
		{kind: KindControl, field: "target"},
		{kind: KindPart, part: "hook", field: "client"},
		{kind: KindPart, part: "hook", field: "name"},
		{kind: KindPart, part: "hook", field: "plugin"},
		{kind: KindPart, part: "hook", field: "marketplace"},
		{kind: KindPart, part: "hook", field: "marketplace_source"},
		{kind: KindPart, part: "hook", field: "model"},
		{kind: KindPart, part: "hook", field: "event"},
		{kind: KindPart, part: "hook", field: "version"},
		{kind: KindPart, part: "hook", field: "tools", set: true},
		{kind: KindPart, part: "hook", field: "matcher"},
		{kind: KindPart, part: "hook", field: "program"},
		{kind: KindPart, part: "settings", field: "default_mode"},
	}
	highEntropy := func(kind, field string) bool {
		for _, f := range attributeSchema[kind] {
			if f.name == field {
				return f.highEntropy
			}
		}
		return false
	}
	for _, secret := range plantedSecrets {
		for _, tg := range targets {
			// Only a credential's marks refuse a value in a field whose real
			// values are random: the schema's stated limit.
			if highEntropy(tg.kind, tg.field) && !markedSecret(secret) {
				continue
			}
			o := goodV2(tg.kind)
			if tg.part != "" {
				o["attributes"] = goodPart(tg.part)
			}
			var value any = secret
			if tg.set {
				value = []any{secret}
			}
			attrs(o)[tg.field] = value
			got := refusalV2(t, o)
			assertEqual(t, "attributes."+tg.field, got.Field, "%s: %q", tg.field, secret)
			assertNotContains(t, string(mustJSON(t, got)), secret, "%s: the refusal repeats the value", tg.field)
		}

		// A key, the connector and the api_record fields.
		o := goodV2(KindAgent)
		o["keys"] = []any{secret}
		got := refusalV2(t, o)
		assertEqual(t, "keys", got.Field)
		assertNotContains(t, string(mustJSON(t, got)), secret)

		o = goodV2(KindAgent)
		o["connector"] = secret
		got = refusalV2(t, o)
		assertEqual(t, "connector", got.Field)
		assertNotContains(t, string(mustJSON(t, got)), secret)

		for _, field := range []string{"endpoint", "provider", "record_id"} {
			if field == "record_id" && !markedSecret(secret) {
				continue
			}
			o = goodV2(KindAgent)
			e := map[string]any{"kind": "api_record", "provider": "github", "endpoint": "/v1/users", "record_id": "rec-1"}
			e[field] = secret
			o["evidence"] = e
			got := refusalV2(t, o)
			assertEqual(t, "evidence."+field, got.Field, field)
			assertNotContains(t, string(mustJSON(t, got)), secret)
		}
	}
}
