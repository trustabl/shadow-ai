package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The golden set for observation schema version 2, with the same use as the
// version 1 set: a collector in another repo copies testdata/v2 byte for byte
// and pins this same constant. It can be checked without Go:
//
//	cd testdata/v2 && sha256sum -c digests.txt && sha256sum digests.txt
//
// Version 2 is not frozen until a release first writes it. Until then the files
// can be rewritten with the flag below, which also logs the new digest to pin
// here. The flag goes when a release first writes version 2, and from then on a
// failure here means a shipped shape changed: revert it, or raise the schema
// version.
const goldenSetDigestV2 = "sha256:4b39967ff1a3b93186e15a85b2aa86c954d6119e7174d3fdafc122aa40ad09a6"

var updateGoldenV2 = flag.Bool("update-golden-v2", false, "rewrite the files in testdata/v2 and log the new digest")

func goldenV2(t *testing.T) fs.FS {
	t.Helper()
	set, err := GoldenSet(Version2)
	requireNoError(t, err)
	return set
}

func readGoldenV2(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(goldenV2(t), name)
	requireNoError(t, err)
	return b
}

// refusedExampleV2 is one entry of the version 2 refused.json. Block is set for
// an entry of one of a report's blocks, and then Index is its place in the block.
type refusedExampleV2 struct {
	Name   string          `json:"name"`
	Report json.RawMessage `json:"report"`
	Block  string          `json:"block,omitempty"`
	Index  int             `json:"index"`
	Field  string          `json:"field"`
	Reason string          `json:"reason"`
}

func TestGoldenV2_SetIsFrozen(t *testing.T) {
	digests := readGoldenV2(t, "digests.txt")
	sum := sha256.Sum256(digests)
	assertEqual(t, goldenSetDigestV2, "sha256:"+hex.EncodeToString(sum[:]), "digests.txt changed")

	listed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimRight(string(digests), "\n"), "\n") {
		want, name, ok := strings.Cut(line, "  ")
		requireTrue(t, ok, "%q is not in sha256sum form", line)
		fileSum := sha256.Sum256(readGoldenV2(t, name))
		assertEqual(t, want, hex.EncodeToString(fileSum[:]), "%s changed", name)
		assertNotContains(t, string(readGoldenV2(t, name)), "\r", "%s picked up a carriage return: check testdata/.gitattributes", name)
		listed[name] = true
	}
	entries, err := fs.ReadDir(goldenV2(t), ".")
	requireNoError(t, err)
	for _, e := range entries {
		if e.Name() != "digests.txt" {
			assertTrue(t, listed[e.Name()], "%s is not in digests.txt", e.Name())
		}
	}
}

// Every valid example parses in a version 2 report, keeps its canonical bytes and
// its digest.
func TestGoldenV2_ValidExamplesRoundTrip(t *testing.T) {
	var examples []validExample
	requireNoError(t, json.Unmarshal(readGoldenV2(t, "valid.json"), &examples))
	requireNotEmpty(t, examples)

	kinds := map[string]bool{}
	evidenceKinds := map[string]bool{}
	keyForms := map[string]bool{}
	for _, ex := range examples {
		t.Run(ex.Name, func(t *testing.T) {
			report, refused := ParseReport(reportForV2(t, ex.Observation), testNow)
			requireEmpty(t, refused)
			requireLen(t, report.Observations, 1)
			got := report.Observations[0]

			canonical, err := got.Canonical()
			requireNoError(t, err)
			assertEqual(t, string(ex.Observation), string(canonical), "the example is its own canonical form")
			assertEqual(t, ex.ContentSHA256, got.ContentSHA256())

			kinds[got.Kind] = true
			evidenceKinds[got.Evidence["kind"].(string)] = true
			for _, k := range got.Keys {
				form, ok := ParseKey(k)
				requireTrue(t, ok)
				keyForms[form] = true
			}
		})
	}
	for _, kind := range []string{KindAgent, KindLead, KindDevice, KindPrincipal, KindGrant, KindControl, KindPart} {
		assertTrue(t, kinds[kind], "no valid example of kind %s", kind)
	}
	assertTrue(t, evidenceKinds["api_record"], "no valid example of api_record evidence")
	assertTrue(t, len(keyForms) >= 8, "the examples use too few key forms: %d", len(keyForms))
}

// Each report file is what a tool posts: it parses whole, in canonical form, one
// line and a newline. Each agent's id comes from its primary key, and each
// observation it names is in the report.
func TestGoldenV2_ReportsParseWhole(t *testing.T) {
	entries, err := fs.ReadDir(goldenV2(t), ".")
	requireNoError(t, err)
	found := 0
	blocks := map[string]bool{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "report-") {
			continue
		}
		found++
		t.Run(e.Name(), func(t *testing.T) {
			raw := readGoldenV2(t, e.Name())
			report, refused := ParseReport(raw, testNow)
			requireEmpty(t, refused)
			canonical, err := report.Canonical()
			requireNoError(t, err)
			assertEqual(t, string(raw), string(canonical)+"\n")

			digests := map[string]bool{}
			for _, o := range report.Observations {
				digests[o.ContentSHA256()] = true
			}
			for _, a := range report.Agents {
				assertEqual(t, AgentID(a.PrimaryKey), a.ID)
				for _, id := range a.Observations {
					assertTrue(t, digests[id], "agent %s names an observation the report does not hold", a.Name)
				}
			}
			for name, n := range map[string]int{BlockSources: len(report.Sources), BlockRecommendations: len(report.Recommendations),
				BlockAgents: len(report.Agents), BlockSetups: len(report.Setups)} {
				if n > 0 {
					blocks[name] = true
				}
			}
			if report.Tool != nil && report.Run != nil {
				blocks["tool and run"] = true
			}
			if report.Changes != nil {
				blocks[BlockChanges] = true
			}
		})
	}
	assertEqual(t, 9, found, "the nine whole reports")
	for _, name := range []string{BlockSources, BlockRecommendations, BlockAgents, BlockSetups, BlockChanges, "tool and run"} {
		assertTrue(t, blocks[name], "no whole report holds %s", name)
	}
}

// Every refused example is refused, for its own field and reason, and for that
// alone.
func TestGoldenV2_RefusedExamplesAreRefused(t *testing.T) {
	var examples []refusedExampleV2
	requireNoError(t, json.Unmarshal(readGoldenV2(t, "refused.json"), &examples))
	requireNotEmpty(t, examples)
	for _, ex := range examples {
		t.Run(ex.Name, func(t *testing.T) {
			_, refused := ParseReport(ex.Report, testNow)
			assertEqual(t, []Refusal{{Index: ex.Index, Block: ex.Block, Field: ex.Field, Reason: ex.Reason}}, refused)
		})
	}
}

// TestGoldenV2_Fixtures proves the fixtures below encode to the bytes in the set.
// With -update-golden-v2 it writes the set first and logs its digest.
func TestGoldenV2_Fixtures(t *testing.T) {
	files := goldenFilesV2(t)
	digests := goldenDigests(files)
	sum := sha256.Sum256(digests)
	t.Logf("goldenSetDigestV2 = sha256:%s", hex.EncodeToString(sum[:]))
	if *updateGoldenV2 {
		dir := filepath.Join("testdata", "v2")
		requireNoError(t, os.MkdirAll(dir, 0o755))
		for name, b := range files {
			requireNoError(t, os.WriteFile(filepath.Join(dir, name), b, 0o644))
		}
		requireNoError(t, os.WriteFile(filepath.Join(dir, "digests.txt"), digests, 0o644))
	}
	for name, want := range files {
		assertEqual(t, string(want), string(readGoldenV2(t, name)), name)
	}
	assertEqual(t, string(digests), string(readGoldenV2(t, "digests.txt")), "digests.txt")
}

// goldenDigests is digests.txt: the hash of every other file, in sha256sum form.
func goldenDigests(files map[string][]byte) []byte {
	var names []string
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var out strings.Builder
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		out.WriteString(hex.EncodeToString(sum[:]) + "  " + name + "\n")
	}
	return []byte(out.String())
}

// reportForV2 wraps one observation's bytes in a version 2 report, leaving them
// as they are.
func reportForV2(t *testing.T, observation json.RawMessage) []byte {
	t.Helper()
	var o struct {
		Collector string `json:"collector"`
	}
	requireNoError(t, json.Unmarshal(observation, &o))
	return []byte(`{"collector":"` + o.Collector + `","observations":[` + string(observation) + `],"reported_at":"2026-11-09T02:15:00Z","schema_version":"2"}`)
}

// canonicalV2 is v in canonical form with every list of strings in order. Every
// such list in the schema is a set, and a set is sent in order, so a fixture may
// write one in any order.
func canonicalV2(t *testing.T, v any) []byte {
	t.Helper()
	return canonicalMap(t, sortSets(v))
}

func sortSets(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = sortSets(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		strs := make([]string, 0, len(x))
		for i, item := range x {
			out[i] = sortSets(item)
			if s, ok := item.(string); ok {
				strs = append(strs, s)
			}
		}
		if len(strs) == len(x) {
			sort.Strings(strs)
			for i, s := range strs {
				out[i] = s
			}
		}
		return out
	}
	return v
}

// digestOf is the ContentSHA256 of an observation, as a report would read it.
func digestOf(t *testing.T, o map[string]any) string {
	t.Helper()
	report, refused := ParseReport(reportForV2(t, canonicalV2(t, o)), testNow)
	requireEmpty(t, refused)
	requireLen(t, report.Observations, 1)
	return report.Observations[0].ContentSHA256()
}

const (
	fixtureDevice = "device-name:lp-0142"
	fixtureRunID  = "4f1c0e7a9b2d4c6e8a0b1c2d3e4f5a6b"
)

func fixtureSig(signature string) string {
	return "sig:" + signature + "@" + DeviceID(fixtureDevice)
}

// obsV2 is the base of the version 2 fixtures: an observation of a kind, from
// the machine's own collector, for a fixture to change.
func obsV2(kind string, changes map[string]any) map[string]any {
	o := map[string]any{
		"schema_version": "2",
		"kind":           kind,
		"collector":      "endpoint-osquery",
		"connector":      "endpoint",
		"role":           "found",
		"source":         "device:lp-0142",
		"observed_at":    "2026-11-09T02:14:00Z",
		"confidence":     90,
		"evidence":       map[string]any{"kind": "installed_app", "app": "Claude", "version": "1.4.0"},
	}
	switch kind {
	case KindAgent, KindLead:
		o["layer"] = 2
		o["agent_type"] = "coding_agent"
		o["name"] = "Claude Code"
		o["fingerprint"] = "process:claude"
		o["person"] = "dana@corp.test"
	}
	return with(o, changes)
}

func fixtureTool() map[string]any {
	return map[string]any{"name": "shadow-ai", "version": "0.1.0", "signatures": "2026-11-01"}
}

func fixtureRun(part, parts int) map[string]any {
	return map[string]any{"id": fixtureRunID, "part": part, "parts": parts, "interactive": false}
}

// reportV2 is a version 2 report's fields, for a fixture to change.
func reportV2(changes map[string]any) map[string]any {
	return with(map[string]any{
		"schema_version": "2", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z",
		"tool": fixtureTool(), "run": fixtureRun(1, 1), "observations": []any{},
	}, changes)
}

// fixtureAgent is an agent entry, for a fixture to change. It is the Claude Code
// agent on the machine, known by its signature.
func fixtureAgent(observations []string, changes map[string]any) map[string]any {
	primary := fixtureSig("claude-code")
	list := make([]any, len(observations))
	for i, id := range observations {
		list[i] = id
	}
	return with(map[string]any{
		"id": AgentID(primary), "name": "Claude Code", "agent_type": "coding_agent", "layer": 2,
		"keys": []any{"process-name:claude", primary}, "primary_key": primary,
		"owner":      map[string]any{"person": "dana@corp.test", "via": "device_owner", "strength": "strong"},
		"confidence": 90, "sources": []any{"endpoint"}, "observations": list,
	}, changes)
}

func fixtureSource(id string, roles []any, observations int) map[string]any {
	return map[string]any{"id": id, "roles": roles, "status": "used", "tested": "live", "observations": observations}
}

// goldenFilesV2 builds the whole version 2 set from the fixtures.
func goldenFilesV2(t *testing.T) map[string][]byte {
	t.Helper()
	sha := strings.Repeat("9f", 32)
	commit := strings.Repeat("ab", 20)
	entraGUID := "0d6b1f4e-3a52-4c8d-9e07-5b2a7c91d3f4"
	repoKey := "repo:github.com/acme/agents:src/agents/support.py#agt_1a2b3c4d"
	arn := "arn:aws:bedrock:us-east-1:123456789012:agent/ABCDE12345"

	// Observations used by more than one fixture.
	device := obsV2(KindDevice, map[string]any{
		"keys":       []any{fixtureDevice, "device-serial:" + strings.Repeat("cd", 32), "device-uuid:" + strings.Repeat("ef", 32)},
		"attributes": map[string]any{"device": "lp-0142", "os": "darwin", "os_version": "15.1", "managed_by": "jamf", "owner": "dana@corp.test", "posture_failed": []any{"disk-encryption", "firewall"}},
	})
	claude := obsV2(KindAgent, map[string]any{
		"evidence": map[string]any{"kind": "npm_package", "package": "@anthropic-ai/claude-code", "version": "2.1.0"},
		"keys":     []any{"process-name:claude"},
	})
	cursor := obsV2(KindAgent, map[string]any{
		"name": "Cursor", "fingerprint": "process:cursor", "confidence": 80,
		"evidence": map[string]any{"kind": "installed_app", "app": "Cursor", "version": "1.7.2", "publisher": "Anysphere", "path": "/Applications/Cursor.app"},
		"keys":     []any{"process-name:cursor"},
	})
	skill := obsV2(KindPart, map[string]any{
		"evidence": map[string]any{"kind": "file", "path": "~/.claude/skills/review/SKILL.md", "sha256": sha},
		"keys":     []any{fixtureDevice},
		"attributes": map[string]any{"part_type": "skill", "client": "claude-code", "scope": "user", "name": "review", "version": "1.0.0", "enabled": true,
			"tools": []any{"Read", "Grep"}},
	})
	hook := obsV2(KindPart, map[string]any{
		"evidence": map[string]any{"kind": "file", "path": "/Library/Application Support/ClaudeCode/managed-settings.json", "sha256": sha},
		"attributes": map[string]any{"part_type": "hook", "client": "claude-code", "scope": "managed", "name": "audit", "managed_source": "mdm",
			"event": "PreToolUse", "handler": "command", "matcher": "Bash|Edit", "program": "audit", "enabled": true, "flags": []any{"shell_any"}},
	})
	settings := obsV2(KindPart, map[string]any{
		"evidence": map[string]any{"kind": "file", "path": "/Library/Application Support/ClaudeCode/managed-settings.json", "sha256": sha},
		"attributes": map[string]any{"part_type": "settings", "client": "claude-code", "scope": "managed", "name": "managed settings", "managed_source": "file",
			"rules": map[string]any{"allow": 12, "ask": 3, "deny": 40}, "default_mode": "acceptedits", "disable_all_hooks": false, "allow_managed_hooks_only": true},
	})
	control := obsV2(KindControl, map[string]any{
		"role": "control", "keys": []any{fixtureDevice},
		"evidence":   map[string]any{"kind": "file", "path": "/etc/agt/policy.json", "sha256": sha},
		"attributes": map[string]any{"mechanism": "hooks", "strength": 2, "mode": "enforce", "target": "process-name:claude"},
	})
	principal := obsV2(KindPrincipal, map[string]any{
		"collector": "okta", "connector": "okta", "role": "identity", "source": "idp:okta",
		"evidence":   map[string]any{"kind": "log_event", "provider": "okta", "event": "user.lifecycle.create", "event_id": "7f3a9c1e-0000-4000-8000-000000000001"},
		"keys":       []any{"email:dana@corp.test", "entra-object:" + entraGUID},
		"attributes": map[string]any{"address": "dana@corp.test", "principal_type": "person", "provider": "okta", "status": "active"},
	})
	serviceAccount := obsV2(KindPrincipal, map[string]any{
		"collector": "okta", "connector": "okta", "role": "identity", "source": "idp:okta", "confidence": 100,
		"evidence":   map[string]any{"kind": "api_record", "provider": "okta", "endpoint": "/api/v1/apps/{appId}", "record_id": "0oa2b3c4d5e6f7g8h9i0"},
		"keys":       []any{"cred:okta:svc-0001"},
		"attributes": map[string]any{"principal_id": "0oa2b3c4d5e6f7g8h9i0", "principal_type": "service_account", "provider": "okta", "status": "active"},
	})
	grant := obsV2(KindGrant, map[string]any{
		"collector": "okta", "connector": "okta", "role": "access", "source": "idp:okta",
		"evidence": map[string]any{"kind": "oauth_grant", "provider": "okta", "client_id": "0oa19bntll839dKi6698", "scopes": []any{"okta.apps.read", "okta.users.read"}, "granted_at": "2026-10-01T00:00:00Z"},
		"keys":     []any{"grant:okta:gr-7731", "oauth:0oa19bntll839dKi6698:dana@corp.test", "oauth-client:okta:0oa19bntll839dKi6698"},
		"attributes": map[string]any{"provider": "okta", "client_id": "0oa19bntll839dKi6698", "scopes": []any{"okta.users.read", "okta.apps.read"},
			"person": "dana@corp.test", "granted_at": "2026-10-01T00:00:00Z", "admin_consent": true, "app": "Notes Agent"},
	})
	notesAgent := obsV2(KindAgent, map[string]any{
		"collector": "okta", "connector": "okta", "role": "access", "source": "idp:okta", "layer": 4, "agent_type": "personal_agent",
		"name": "Notes Agent", "fingerprint": "oauth:0oa19bntll839dKi6698:dana@corp.test", "confidence": 85,
		"evidence": map[string]any{"kind": "oauth_grant", "provider": "okta", "client_id": "0oa19bntll839dKi6698", "scopes": []any{"okta.apps.read", "okta.users.read"}, "granted_at": "2026-10-01T00:00:00Z"},
		"keys":     []any{"oauth:0oa19bntll839dKi6698:dana@corp.test", "oauth-client:okta:0oa19bntll839dKi6698"},
	})
	leadV2 := obsV2(KindLead, map[string]any{
		"layer": 4, "agent_type": "personal_agent", "name": "Grok desktop app", "fingerprint": "process:grok-desktop", "confidence": 80,
		"evidence": map[string]any{"kind": "installed_app", "app": "Grok", "version": "1.4.0", "publisher": "xAI", "path": "/Applications/Grok.app"},
		"keys":     []any{"process-name:grok-desktop"},
	})
	bedrock := obsV2(KindAgent, map[string]any{
		"collector": "aws", "connector": "aws", "source": "cloud:acme-prod", "layer": 3, "agent_type": "builder_agent",
		"name": "Support Bot", "fingerprint": "platform:bedrock:ABCDE12345", "confidence": 100, "person": nil,
		"evidence": map[string]any{"kind": "api_record", "provider": "aws", "endpoint": "/agents/{agentId}", "record_id": "ABCDE12345"},
		"keys":     []any{arn, "platform:bedrock:ABCDE12345"},
	})
	orphan := obsV2(KindAgent, map[string]any{
		"collector": "aws", "connector": "aws", "source": "cloud:acme-prod", "layer": 3, "agent_type": "builder_agent",
		"name": "Report Writer", "fingerprint": "platform:bedrock:FGHIJ67890", "confidence": 70, "person": nil,
		"evidence": map[string]any{"kind": "api_record", "provider": "aws", "endpoint": "/agents/{agentId}", "record_id": "FGHIJ67890", "sha256": sha},
		"keys":     []any{"platform:bedrock:FGHIJ67890"},
	})
	cloudControl := obsV2(KindControl, map[string]any{
		"collector": "aws", "connector": "aws", "role": "control", "source": "cloud:acme-prod",
		"evidence":   map[string]any{"kind": "api_record", "provider": "aws", "endpoint": "/guardrails/{id}"},
		"attributes": map[string]any{"mechanism": "vendor-policy", "strength": 1, "mode": "observe", "target": "platform:bedrock:ABCDE12345"},
	})
	repoAgent := obsV2(KindAgent, map[string]any{
		"collector": "fleet", "connector": "github", "source": "repo:github.com/acme/agents", "layer": 1, "agent_type": "code_agent",
		"name": "support_agent", "fingerprint": repoKey, "confidence": 100, "person": nil,
		"evidence": map[string]any{"kind": "repo_file", "path": "src/agents/support.py", "start_line": 12, "sdk": "openai_agents", "language": "python", "contract_id": "ctr_1a2b3c4d", "commit": commit},
		"keys":     []any{repoKey},
	})
	candidateLead := obsV2(KindLead, map[string]any{
		"collector": "discover", "connector": "code", "source": "repo:github.com/acme/agents", "layer": 1, "agent_type": "code_agent",
		"name": "github.com/acme/agents", "fingerprint": "repo:github.com/acme/agents:pyproject.toml", "confidence": 50, "person": nil,
		"evidence": map[string]any{"kind": "repo_file", "path": "pyproject.toml", "sdk": "openai-agents", "language": "python"},
		"keys":     []any{"repo:github.com/acme/agents"},
	})
	entraAgent := obsV2(KindAgent, map[string]any{
		"collector": "fleet", "connector": "entra", "role": "identity", "source": "idp:entra", "layer": 3, "agent_type": "builder_agent",
		"name": "Support Agent", "fingerprint": "platform:copilot-studio:cr123_supportAgent", "confidence": 95, "person": nil,
		"evidence": map[string]any{"kind": "platform_record", "platform": "copilot-studio", "agent_id": "cr123_supportAgent", "environment": "default"},
		"keys":     []any{"entra-object:" + entraGUID},
	})

	type example struct {
		name string
		o    map[string]any
	}
	valid := []example{
		{"coding agent on a machine, known by its process name", claude},
		{"coding agent from an installed app", with(obsV2(KindAgent, nil), map[string]any{"keys": []any{"process-name:claude"}})},
		{"lead tied to a person, with a key", leadV2},
		{"agent in a cloud account, by an api record and an ARN", bedrock},
		{"agent in code, by a repo key", repoAgent},
		{"lead for a repo that may hold an agent, no one known to own it yet", candidateLead},
		{"agent in a directory, by an Entra object key", entraAgent},
		{"device with hashed serial and posture", device},
		{"principal with an address", principal},
		{"principal with no address, a service account", serviceAccount},
		{"grant with scopes and keys", grant},
		{"personal agent by an OAuth grant", notesAgent},
		{"control with a target", control},
		{"control by a cloud provider", cloudControl},
		{"part, a skill", skill},
		{"part, a managed hook", hook},
		{"part, a managed settings file", settings},
	}
	var validLines []string
	for _, ex := range valid {
		obs := canonicalV2(t, ex.o)
		report, refused := ParseReport(reportForV2(t, obs), testNow)
		requireEmpty(t, refused, ex.name)
		entry := canonicalV2(t, map[string]any{
			"name":           ex.name,
			"observation":    json.RawMessage(obs),
			"content_sha256": report.Observations[0].ContentSHA256(),
		})
		validLines = append(validLines, string(entry))
	}

	// Refused examples. Whole ones have no block; the others name the block.
	type refusedFixture struct {
		name   string
		report map[string]any
		block  string
		index  int
		field  string
		reason string
	}
	inReport := func(o map[string]any) map[string]any { return reportV2(map[string]any{"observations": []any{o}}) }
	inBlock := func(block string, entry map[string]any) map[string]any {
		return reportV2(map[string]any{block: []any{entry}})
	}
	obsID := strings.Repeat("ab", 32)
	agent := func(changes map[string]any) map[string]any { return fixtureAgent([]string{obsID}, changes) }
	refused := []refusedFixture{
		{"a draft kind, credential use", inReport(obsV2("credential_use", nil)), "", 0, "kind", ReasonUnknownValue},
		{"a draft kind, finding", inReport(obsV2("finding", nil)), "", 0, "kind", ReasonUnknownValue},
		{"no connector", inReport(with(obsV2(KindDevice, map[string]any{"attributes": device["attributes"]}), map[string]any{"connector": nil})), "", 0, "connector", ReasonMissing},
		{"no role", inReport(with(obsV2(KindDevice, map[string]any{"attributes": device["attributes"]}), map[string]any{"role": nil})), "", 0, "role", ReasonMissing},
		{"a sig key on an observation", inReport(with(obsV2(KindAgent, nil), map[string]any{"keys": []any{fixtureSig("claude-code")}})), "", 0, "keys", ReasonKey},
		{"a raw serial on a device", inReport(obsV2(KindDevice, map[string]any{"attributes": map[string]any{"device": "lp-0142", "serial": "C02ABC123DEF"}})), "", 0, "attributes.serial", ReasonNotInSchema},
		{"attributes on an agent", inReport(with(obsV2(KindAgent, nil), map[string]any{"attributes": map[string]any{"os": "darwin"}})), "", 0, "attributes", ReasonNotInSchema},
		{"a layer on a device", inReport(obsV2(KindDevice, map[string]any{"layer": 2, "attributes": device["attributes"]})), "", 0, "layer", ReasonNotInSchema},
		{"a matcher with a less-than sign", inReport(obsV2(KindPart, map[string]any{"attributes": with(map[string]any{"part_type": "hook", "client": "claude-code", "scope": "user", "name": "audit", "matcher": "Bash<Edit"}, nil)})), "", 0, "attributes.matcher", ReasonShape},
		{"a version 1 observation in a version 2 report", inReport(exampleObservation()), "", 0, "schema_version", ReasonVersion},
		{"a lead with no person", inReport(with(leadV2, map[string]any{"person": nil})), "", 0, "person", ReasonLeadPerson},
		{"a repo lead with no person and no candidate repo key", reportV2(map[string]any{"collector": "discover", "observations": []any{with(candidateLead, map[string]any{"keys": []any{"image:sha256:" + sha}})}}), "", 0, "person", ReasonLeadPerson},
		{"a run that says it is not pseudonymized", reportV2(map[string]any{"run": with(fixtureRun(1, 1), map[string]any{"pseudonymized": false})}), "", WholeReport, "run.pseudonymized", ReasonShape},
		{"a tool version that is not a version", reportV2(map[string]any{"tool": with(fixtureTool(), map[string]any{"version": "not a version"})}), "", WholeReport, "tool.version", ReasonShape},
		{"a report in version 3", map[string]any{"schema_version": "3", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z", "observations": []any{}}, "", WholeReport, "schema_version", ReasonVersion},
		{"an owner found a way the schema does not list", inBlock(BlockAgents, agent(map[string]any{"owner": map[string]any{"person": "dana@corp.test", "via": "gut_feeling", "strength": "strong"}})), BlockAgents, 0, "owner.via", ReasonUnknownValue},
		{"an agent key that only names a candidate repo", inBlock(BlockAgents, agent(map[string]any{"keys": []any{"repo:github.com/acme/agents", fixtureSig("claude-code")}})), BlockAgents, 0, "keys", ReasonKey},
		{"a primary key that is not the best ranked", inBlock(BlockAgents, agent(map[string]any{"keys": []any{repoKey, fixtureSig("claude-code")}})), BlockAgents, 0, "primary_key", ReasonShape},
		{"an account owner found by a device", inBlock(BlockAgents, agent(map[string]any{"owner": map[string]any{"account": "dana", "via": "device_owner", "strength": "strong"}})), BlockAgents, 0, "owner.account", ReasonShape},
		{"parts on an agent that is not a coding agent", inBlock(BlockAgents, agent(map[string]any{"agent_type": "workload", "parts": []any{map[string]any{"type": "skill", "name": "review", "scope": "user"}}})), BlockAgents, 0, "parts", ReasonShape},
		{"parts and parts_read together", inBlock(BlockAgents, agent(map[string]any{"parts": []any{map[string]any{"type": "skill", "name": "review", "scope": "user"}}, "parts_read": false})), BlockAgents, 0, "parts_read", ReasonShape},
		{"a source with a status the schema does not list", inBlock(BlockSources, with(fixtureSource("endpoint", []any{"found"}, 3), map[string]any{"status": "mostly"})), BlockSources, 0, "status", ReasonUnknownValue},
		{"a repo in capitals in a setup", inBlock(BlockSetups, map[string]any{"repo": "github.com/Acme/Agents", "client": "claude-code", "findings": map[string]any{"low": 0, "medium": 0, "high": 0, "critical": 0}}), BlockSetups, 0, "repo", ReasonShape},
		{"a first run that lists new agents", reportV2(map[string]any{BlockChanges: map[string]any{"status": "first_run", "new": []any{AgentID("process-name:x")}}}), BlockChanges, 0, "new", ReasonShape},
		{"a changed agent with a fact the schema does not list", reportV2(map[string]any{BlockChanges: map[string]any{"status": "compared", "since": "2026-11-02T02:15:00Z", "changed": []any{map[string]any{"id": AgentID("process-name:x"), "facts": []any{map[string]any{"fact": "score", "was": "low", "now": "high"}}}}}}), BlockChanges, 0, "changed.facts.fact", ReasonUnknownValue},
	}
	var refusedLines []string
	for _, f := range refused {
		entry := map[string]any{
			"name":   f.name,
			"report": json.RawMessage(canonicalV2(t, f.report)),
			"index":  f.index,
			"field":  f.field,
			"reason": f.reason,
		}
		if f.block != "" {
			entry["block"] = f.block
		}
		refusedLines = append(refusedLines, string(canonicalV2(t, entry)))
	}

	reportFile := func(r map[string]any) []byte { return append(canonicalV2(t, r), '\n') }
	machine := func(changes map[string]any) map[string]any {
		return reportV2(with(map[string]any{"machine": "lp-0142"}, changes))
	}

	// A machine with nothing on it has reported all the same.
	clean := machine(map[string]any{
		"not_covered": []any{GapSignaturesStale},
		"sources":     []any{fixtureSource("endpoint", []any{"found"}, 0)},
	})

	// One machine after a scan: its device record and a coding agent.
	machineAgents := machine(map[string]any{
		"observations": []any{device, claude},
		"sources":      []any{fixtureSource("endpoint", []any{"found"}, 2)},
		"recommendations": []any{
			map[string]any{"column": "owner", "agents": 1, "connectors": []any{"entra", "okta"}},
			map[string]any{"column": "risks", "agents": 1, "connectors": []any{"github"}},
		},
		"agents": []any{fixtureAgent([]string{digestOf(t, claude)}, map[string]any{
			"devices": []any{"lp-0142"}, "fingerprints": []any{"process:claude"},
			"touches": []any{map[string]any{"kind": "host", "value": "api.anthropic.com"}, map[string]any{"kind": "mcp_server", "value": "github-mcp-server"}},
			"score":   35, "band": "low", "factors": []any{map[string]any{"factor": "no_control", "points": 25}, map[string]any{"factor": "managed_machine", "points": -10}},
			"not_checked": []any{"cloud_access", "credential_use"}, "stage": "unconstrained", "action": "move_to_constrain",
		})},
	})

	// An identity provider: people, grants, and an agent a grant gives away.
	identity := reportV2(map[string]any{
		"collector": "okta", "observations": []any{principal, serviceAccount, grant},
		"sources": []any{
			with(fixtureSource("okta", []any{"identity", "access"}, 3), map[string]any{"gaps": []any{GapReadDenied("admin")}}),
			with(fixtureSource("entra", []any{"identity"}, 0), map[string]any{"status": "not_connected", "tested": "untested", "problem": "not_licensed"}),
			with(fixtureSource("github", []any{"found"}, 0), map[string]any{"status": "failed", "problem": "credential_refused", "last_ok": "2026-11-01T00:00:00Z"}),
		},
		"recommendations": []any{map[string]any{"column": "touches", "agents": 1, "connectors": []any{"aws", "github"}}},
		"agents": []any{map[string]any{
			"id": AgentID("oauth:0oa19bntll839dKi6698:dana@corp.test"), "name": "Notes Agent", "agent_type": "personal_agent", "layer": 4,
			"keys":         []any{"oauth-client:okta:0oa19bntll839dKi6698", "oauth:0oa19bntll839dKi6698:dana@corp.test"},
			"primary_key":  "oauth:0oa19bntll839dKi6698:dana@corp.test",
			"fingerprints": []any{"oauth:0oa19bntll839dKi6698:dana@corp.test"},
			"owner":        map[string]any{"person": "dana@corp.test", "via": "oauth_consent", "strength": "strong"},
			"touches":      []any{map[string]any{"kind": "oauth_scope", "value": "okta.users.read"}, map[string]any{"kind": "oauth_scope", "value": "https://www.googleapis.com/auth/gmail.readonly"}},
			"risks":        []any{map[string]any{"signal": "departed_owner", "severity": "high", "sources": 1}},
			"score":        72, "band": "high", "factors": []any{map[string]any{"factor": "wide_scopes", "points": 40}, map[string]any{"factor": "owner_left", "points": 32}},
			"stage": "unconstrained", "action": "propose_isolation", "confidence": 85, "sources": []any{"okta"},
			"observations": []any{digestOf(t, grant)},
		}},
	})

	// A cloud account: a builder agent with a known owner and one nobody owns.
	cloud := reportV2(map[string]any{
		"collector": "aws", "observations": []any{bedrock, orphan, cloudControl},
		"not_covered": []any{GapSkippedCap},
		"sources":     []any{with(fixtureSource("aws", []any{"found", "control"}, 3), map[string]any{"status": "partial", "gaps": []any{GapKeyConflict(KeyARN)}})},
		"agents": []any{
			map[string]any{
				"id": AgentID(arn), "name": "Support Bot", "agent_type": "builder_agent", "layer": 3,
				"keys": []any{"platform:bedrock:ABCDE12345", arn}, "primary_key": arn, "fingerprints": []any{"platform:bedrock:ABCDE12345"},
				"owner":   map[string]any{"person": "dana@corp.test", "via": "cloudtrail_creator", "strength": "strong"},
				"touches": []any{map[string]any{"kind": "cloud_resource", "value": "arn:aws:s3:::acme-support-docs"}, map[string]any{"kind": "credential", "value": "support-bot-api-key"}},
				"risks":   []any{map[string]any{"signal": "credential_reused", "severity": "medium", "sources": 2}},
				"score":   0, "band": "low", "factors": []any{map[string]any{"factor": "guardrail", "points": -20}},
				"stage": "observed", "control": map[string]any{"mechanism": "vendor-policy", "strength": 1},
				"confidence": 100, "sources": []any{"aws"}, "observations": []any{digestOf(t, bedrock), digestOf(t, cloudControl)},
			},
			map[string]any{
				"id": AgentID("platform:bedrock:FGHIJ67890"), "name": "Report Writer", "agent_type": "builder_agent", "layer": 3,
				"keys": []any{"platform:bedrock:FGHIJ67890"}, "primary_key": "platform:bedrock:FGHIJ67890",
				"unowned": true, "score_partial": true, "not_checked": []any{"cloudtrail"}, "third_party_only": true,
				"confidence": 70, "sources": []any{"aws"}, "observations": []any{digestOf(t, orphan)},
			},
		},
	})

	// Two connectors saw one agent: the run holds it once, with the other id as an alias.
	merged := reportV2(map[string]any{
		"collector": "fleet", "observations": []any{repoAgent, entraAgent},
		"sources": []any{
			fixtureSource("entra", []any{"identity"}, 1),
			fixtureSource("github", []any{"found"}, 1),
		},
		"agents": []any{map[string]any{
			"id": AgentID(repoKey), "aliases": []any{AgentID("entra-object:" + entraGUID)}, "name": "support_agent", "agent_type": "code_agent", "layer": 1,
			"keys":         []any{"entra-object:" + entraGUID, repoKey},
			"primary_key":  repoKey,
			"fingerprints": []any{repoKey, "platform:copilot-studio:cr123_supportAgent"},
			"owner":        map[string]any{"person": "dana@corp.test", "via": "codeowners", "strength": "strong"},
			"confidence":   100, "sources": []any{"entra", "github"}, "observations": []any{digestOf(t, repoAgent), digestOf(t, entraAgent)},
		}},
	})

	// Coding agents with their setups: parts, a control, isolation and a repo's findings.
	parts := []any{
		map[string]any{"type": "skill", "name": "review", "scope": "user", "tools": []any{"Read", "Grep"}},
		map[string]any{"type": "hook", "name": "audit", "scope": "managed", "plugin": "audit-kit", "flags": []any{"shell_any", "approvals_off"}},
		map[string]any{"type": "settings", "name": "managed settings", "scope": "managed"},
	}
	codingParts := machine(map[string]any{
		"observations": []any{claude, cursor, skill, hook, settings, control},
		"sources":      []any{with(fixtureSource("endpoint", []any{"control", "found"}, 6), map[string]any{"gaps": []any{GapSkippedPlaceholder, GapScanDeadline}})},
		"agents": []any{
			fixtureAgent([]string{digestOf(t, claude), digestOf(t, skill), digestOf(t, hook), digestOf(t, settings), digestOf(t, control)}, map[string]any{
				"parts": parts, "stage": "constrained", "control": map[string]any{"mechanism": "hooks", "strength": 2},
				"isolation": map[string]any{"level": 2, "source": "github.com/acme/agents"}, "action": "manage_in_trustabl",
				"sources": []any{"endpoint"},
			}),
			fixtureAgent([]string{digestOf(t, cursor)}, map[string]any{
				"id": AgentID(fixtureSig("cursor")), "name": "Cursor", "keys": []any{"process-name:cursor", fixtureSig("cursor")},
				"primary_key": fixtureSig("cursor"), "owner": nil, "unowned": true, "confidence": 80, "parts_read": false,
			}),
		},
		"setups": []any{map[string]any{
			"repo": "github.com/acme/agents", "client": "claude-code", "parts": parts,
			"findings": map[string]any{"low": 2, "medium": 1, "high": 0, "critical": 0},
		}},
	})

	// One machine in a pseudonymized report: stand-ins for the person, the
	// machine and what is made from them.
	person, computer := "p-dcswrbgmxkfz@pseudonymized.invalid", "m-tnvkqzpjhgwl"
	hidden := with(maps.Clone(device), map[string]any{
		"source":     "device:" + computer,
		"keys":       []any{"device-name:" + computer, "device-serial:" + strings.Repeat("12", 32), "device-uuid:" + strings.Repeat("34", 32)},
		"attributes": with(maps.Clone(device["attributes"].(map[string]any)), map[string]any{"device": computer, "owner": person}),
	})
	hiddenClaude := with(maps.Clone(claude), map[string]any{"source": "device:" + computer, "person": person})
	hiddenSig := "sig:claude-code@dev_" + strings.Repeat("56", 8)
	pseudonymized := reportV2(map[string]any{
		"machine": computer, "run": with(fixtureRun(1, 1), map[string]any{"pseudonymized": true}),
		"observations": []any{hidden, hiddenClaude},
		"sources":      []any{fixtureSource("endpoint", []any{"found"}, 2)},
		"agents": []any{fixtureAgent([]string{digestOf(t, hiddenClaude)}, map[string]any{
			"id": AgentID(hiddenSig), "keys": []any{"process-name:claude", hiddenSig}, "primary_key": hiddenSig,
			"owner": map[string]any{"person": person, "via": "device_owner", "strength": "strong"}, "devices": []any{computer},
		})},
	})

	// The second run over one machine: what is new, changed and gone since the
	// first, and what could not be checked.
	compared := machine(map[string]any{
		"observations": []any{device, claude},
		"sources": []any{
			with(fixtureSource("entra", []any{"identity"}, 0), map[string]any{"status": "failed", "problem": "credential_refused"}),
			fixtureSource("endpoint", []any{"found"}, 2),
		},
		"agents": []any{
			fixtureAgent([]string{digestOf(t, claude)}, map[string]any{"touches": []any{map[string]any{"kind": "mcp_server", "value": "github"}}, "score": 62, "band": "high"}),
			fixtureAgent([]string{digestOf(t, claude)}, map[string]any{"id": AgentID(fixtureSig("cursor")), "name": "Cursor", "keys": []any{fixtureSig("cursor")}, "primary_key": fixtureSig("cursor")}),
		},
		"changes": map[string]any{
			"status": "compared", "since": "2026-11-02T02:15:00Z", "oldest": "2026-10-26T02:15:00Z",
			"new": []any{AgentID(fixtureSig("cursor"))},
			"changed": []any{map[string]any{"id": AgentID(fixtureSig("claude-code")), "facts": []any{
				map[string]any{"fact": "owner", "now": "dana@corp.test"},
				map[string]any{"fact": "band", "was": "medium", "now": "high"},
				map[string]any{"fact": "mcp_server", "added": []any{"github"}, "removed": []any{"notes"}},
			}}},
			"gone": []any{
				map[string]any{"id": AgentID(fixtureSig("windsurf")), "name": "Windsurf", "agent_type": "coding_agent", "owner": "dana@corp.test",
					"devices": []any{"lp-0142"}, "band": "low", "sources": []any{"endpoint"}, "last_seen": "2026-11-02T02:15:00Z"},
				map[string]any{"id": AgentID("repo:github.com/acme/agents:old/agent.py"), "name": "Old Bot", "agent_type": "code_agent",
					"repo": "github.com/acme/agents", "sources": []any{"github"}, "last_seen": "2026-11-02T02:15:00Z"},
			},
			"not_checked": []any{
				map[string]any{"source": "entra", "why": "failed", "agents": 2, "changes": 1},
				map[string]any{"source": "github", "why": "first_read", "agents": 0, "changes": 1},
			},
			"first_read": []any{map[string]any{"source": "endpoint", "agents": 1}, map[string]any{"source": "github", "other_version": true, "agents": 1}},
		},
	})
	firstRun := machine(map[string]any{
		"sources": []any{fixtureSource("endpoint", []any{"found"}, 0)},
		"changes": map[string]any{"status": "first_run"},
	})

	return map[string][]byte{
		"valid.json":                     []byte("[\n" + strings.Join(validLines, ",\n") + "\n]\n"),
		"refused.json":                   []byte("[\n" + strings.Join(refusedLines, ",\n") + "\n]\n"),
		"report-clean-machine.json":      reportFile(clean),
		"report-machine-agents.json":     reportFile(machineAgents),
		"report-identity-org.json":       reportFile(identity),
		"report-cloud.json":              reportFile(cloud),
		"report-merged-agent.json":       reportFile(merged),
		"report-coding-agent-parts.json": reportFile(codingParts),
		"report-pseudonymized.json":      reportFile(pseudonymized),
		"report-compared.json":           reportFile(compared),
		"report-first-run.json":          reportFile(firstRun),
	}
}
