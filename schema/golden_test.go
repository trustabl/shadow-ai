package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
)

// The golden set for observation schema version 1. A collector in another
// repo cannot import this package, so this is
// what they test against: a test there copies testdata/v1 byte for byte
// and pins this same constant, so the two copies can be compared by reading one
// line. It can be checked without Go:
//
//	cd testdata/v1 && sha256sum -c digests.txt && sha256sum digests.txt
//
// goldenSetDigest is the hash of digests.txt, which lists the hash of every
// other file. A failure here is not a value to update. These bytes are what
// collectors already send, so a failure means a shipped shape changed. Revert
// it, or raise the schema version and add a v2 directory beside this one.
const goldenSetDigest = "sha256:55d8ba01f8364905f254a06ba6beba5786a8e9d26afde21ce7c6b28473fbe385"

func goldenV1(t *testing.T) fs.FS {
	t.Helper()
	set, err := GoldenSet(Version1)
	requireNoError(t, err)
	return set
}

// validExample is one entry of valid.json.
type validExample struct {
	Name          string          `json:"name"`
	Observation   json.RawMessage `json:"observation"`
	ContentSHA256 string          `json:"content_sha256"`
}

// refusedExample is one entry of refused.json: a report whose one problem is
// named by Field and Reason. Index is the observation refused, or WholeReport.
type refusedExample struct {
	Name   string          `json:"name"`
	Report json.RawMessage `json:"report"`
	Index  int             `json:"index"`
	Field  string          `json:"field"`
	Reason string          `json:"reason"`
}

func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(goldenV1(t), name)
	requireNoError(t, err)
	return b
}

// The set on disk is the set the digests name, and nothing else is in it.
func TestGolden_SetIsFrozen(t *testing.T) {
	digests := readGolden(t, "digests.txt")
	sum := sha256.Sum256(digests)
	assertEqual(t, goldenSetDigest, "sha256:"+hex.EncodeToString(sum[:]), "digests.txt changed")

	listed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimRight(string(digests), "\n"), "\n") {
		want, name, ok := strings.Cut(line, "  ")
		requireTrue(t, ok, "%q is not in sha256sum form", line)
		fileSum := sha256.Sum256(readGolden(t, name))
		assertEqual(t, want, hex.EncodeToString(fileSum[:]), "%s changed", name)
		assertNotContains(t, string(readGolden(t, name)), "\r", "%s picked up a carriage return: check testdata/.gitattributes", name)
		listed[name] = true
	}
	entries, err := fs.ReadDir(goldenV1(t), ".")
	requireNoError(t, err)
	for _, e := range entries {
		if e.Name() != "digests.txt" {
			assertTrue(t, listed[e.Name()], "%s is not in digests.txt", e.Name())
		}
	}
}

// Every valid example parses, keeps its canonical bytes and its digest.
func TestGolden_ValidExamplesRoundTrip(t *testing.T) {
	var examples []validExample
	requireNoError(t, json.Unmarshal(readGolden(t, "valid.json"), &examples))
	requireNotEmpty(t, examples)

	kinds := map[string]bool{}
	fingerprints := map[string]bool{}
	leads := 0
	for _, ex := range examples {
		t.Run(ex.Name, func(t *testing.T) {
			var o map[string]any
			requireNoError(t, json.Unmarshal(ex.Observation, &o))
			report, refused := ParseReport(reportFor(t, ex.Observation), testNow)
			requireEmpty(t, refused)
			requireLen(t, report.Observations, 1)
			got := report.Observations[0]

			canonical, err := got.Canonical()
			requireNoError(t, err)
			assertEqual(t, string(ex.Observation), string(canonical), "the example is its own canonical form")
			assertEqual(t, ex.ContentSHA256, got.ContentSHA256())

			kinds[got.Evidence["kind"].(string)] = true
			fp, ok := ParseFingerprint(got.Fingerprint)
			requireTrue(t, ok)
			fingerprints[fp.Kind] = true
			if got.Kind == KindLead {
				leads++
			}
		})
	}
	for kind := range evidenceSchema {
		assertTrue(t, kinds[kind], "no valid example of evidence kind %s", kind)
	}
	for _, kind := range []string{FingerprintRepo, FingerprintBinary, FingerprintImage, FingerprintProcess, FingerprintPlatform, FingerprintOAuth} {
		assertTrue(t, fingerprints[kind], "no valid example of a %s fingerprint", kind)
	}
	assertNotZero(t, leads, "no valid example of a lead")
}

// Each report file is what a collector posts: it parses whole, in canonical
// form, one line and a newline.
func TestGolden_ReportsParseWhole(t *testing.T) {
	entries, err := fs.ReadDir(goldenV1(t), ".")
	requireNoError(t, err)
	found := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "report-") {
			continue
		}
		found++
		t.Run(e.Name(), func(t *testing.T) {
			raw := readGolden(t, e.Name())
			report, refused := ParseReport(raw, testNow)
			requireEmpty(t, refused)
			canonical, err := report.Canonical()
			requireNoError(t, err)
			assertEqual(t, string(raw), string(canonical)+"\n")
		})
	}
	assertEqual(t, 4, found, "report-endpoint, report-clean-machine, report-roster and report-github-org")
}

// Every refused example is refused, for its own field and reason. None of the
// values planted in them comes back.
func TestGolden_RefusedExamplesAreRefused(t *testing.T) {
	var examples []refusedExample
	requireNoError(t, json.Unmarshal(readGolden(t, "refused.json"), &examples))
	requireNotEmpty(t, examples)
	for _, ex := range examples {
		t.Run(ex.Name, func(t *testing.T) {
			_, refused := ParseReportV1(ex.Report, testNow)
			assertEqual(t, []Refusal{{Index: ex.Index, Field: ex.Field, Reason: ex.Reason}}, refused)
		})
	}
}

// reportFor wraps one observation's bytes in a report, leaving them as they are.
func reportFor(t *testing.T, observation json.RawMessage) []byte {
	t.Helper()
	var o struct {
		Collector string `json:"collector"`
	}
	requireNoError(t, json.Unmarshal(observation, &o))
	return []byte(`{"collector":"` + o.Collector + `","observations":[` + string(observation) + `],"reported_at":"2026-11-09T02:15:00Z","schema_version":"1"}`)
}

// TestGolden_Fixtures proves the fixtures below still encode to the bytes in
// the set. Version 1 is frozen, so there is no way to rewrite it.
func TestGolden_Fixtures(t *testing.T) {
	for name, want := range goldenFiles(t) {
		assertEqual(t, string(want), string(readGolden(t, name)), name)
	}
}

// exampleObservation is the base of the fixtures. It is a function so each use
// gets its own copy.
func exampleObservation() map[string]any {
	return map[string]any{
		"schema_version": "1",
		"kind":           KindAgent,
		"collector":      "endpoint-osquery",
		"source":         "device:lp-0142",
		"observed_at":    "2026-11-09T02:14:00Z",
		"layer":          2,
		"agent_type":     "coding_agent",
		"name":           "Claude Code",
		"fingerprint":    "process:claude",
		"confidence":     90,
		"evidence":       map[string]any{"kind": "npm_package", "package": "@anthropic-ai/claude-code", "version": "2.1.0"},
		"person":         "dana@corp.test",
	}
}

func with(base map[string]any, changes map[string]any) map[string]any {
	for k, v := range changes {
		if v == nil {
			delete(base, k)
			continue
		}
		base[k] = v
	}
	return base
}

// goldenFiles builds the whole set from the fixtures.
func goldenFiles(t *testing.T) map[string][]byte {
	t.Helper()
	sha := strings.Repeat("9f", 32)
	commit := strings.Repeat("ab", 20)

	type example struct {
		name string
		o    map[string]any
	}
	repoAgent := map[string]any{
		"collector": "github-org", "source": "repo:github.com/acme/agents", "layer": 1, "agent_type": "code_agent",
		"name": "support_agent", "fingerprint": "repo:github.com/acme/agents:src/agents/support.py#agt_1a2b3c4d",
		"confidence": 100, "person": nil,
		"evidence": map[string]any{"kind": "repo_file", "path": "src/agents/support.py", "start_line": 12, "sdk": "openai_agents", "language": "python", "contract_id": "ctr_1a2b3c4d", "commit": commit},
	}
	valid := []example{
		{"coding agent, npm package on a machine", exampleObservation()},
		{"coding agent, process with a version", with(exampleObservation(), map[string]any{
			"evidence": map[string]any{"kind": "process", "process": "claude", "path": "/usr/local/bin/claude", "version": "2.1.0", "sha256": sha},
		})},
		{"coding agent, config file, home directory as ~", with(exampleObservation(), map[string]any{
			"confidence": 70,
			"evidence":   map[string]any{"kind": "file", "path": "~/.claude/settings.json", "sha256": sha},
		})},
		{"coding agent, installed app", with(exampleObservation(), map[string]any{
			"name": "Cursor", "fingerprint": "process:cursor",
			"evidence": map[string]any{"kind": "installed_app", "app": "Cursor", "version": "1.7.2", "publisher": "Anysphere", "path": "/Applications/Cursor.app"},
		})},
		{"coding agent, python package", with(exampleObservation(), map[string]any{
			"name": "Aider", "fingerprint": "process:aider",
			"evidence": map[string]any{"kind": "python_package", "package": "aider-chat", "version": "0.86.1", "path": "~/.local/lib/python3.12/site-packages/aider"},
		})},
		{"coding agent, IDE extension", with(exampleObservation(), map[string]any{
			"evidence": map[string]any{"kind": "ide_extension", "extension": "anthropic.claude-code", "publisher": "anthropic", "version": "2.1.0", "ide": "vscode"},
		})},
		{"coding agent, browser extension", with(exampleObservation(), map[string]any{
			"name": "Claude for Chrome", "fingerprint": "process:claude-chrome", "confidence": 60,
			"evidence": map[string]any{"kind": "browser_extension", "extension": "fcoeoabgfenejglbffodgkkbkcdhcgfn", "version": "1.0.40", "browser": "chrome"},
		})},
		{"coding agent, connection to a model endpoint", with(exampleObservation(), map[string]any{
			"confidence": 50,
			"evidence":   map[string]any{"kind": "network_connection", "host": "api.anthropic.com", "port": 443, "process": "claude"},
		})},
		{"unknown agent process, by binary digest", with(exampleObservation(), map[string]any{
			"name": "agent-runner", "fingerprint": "binary:sha256:" + sha, "confidence": 40,
			"evidence": map[string]any{"kind": "process", "process": "agent-runner", "sha256": sha},
		})},
		{"personal agent desktop app, a lead tied to a person", with(exampleObservation(), map[string]any{
			"kind": KindLead, "layer": 4, "agent_type": "personal_agent", "name": "Grok desktop app", "fingerprint": "process:grok-desktop", "confidence": 80,
			"evidence": map[string]any{"kind": "installed_app", "app": "Grok", "version": "1.4.0", "publisher": "xAI", "path": "/Applications/Grok.app"},
		})},
		{"agent in code, from a connected repo", with(exampleObservation(), repoAgent)},
		{"workload in a cluster, by image digest", with(exampleObservation(), map[string]any{
			"collector": "cluster-tetragon", "source": "cluster:prod-1", "agent_type": "workload", "name": "support-agent", "fingerprint": "image:sha256:" + sha, "confidence": 95, "person": nil,
			"evidence": map[string]any{"kind": "workload", "workload": "deployment/support-agent", "cluster": "prod-1", "namespace": "agents", "image": "registry.corp.test/agents/support@sha256:" + sha},
		})},
		{"A2A agent card on a known host", with(exampleObservation(), map[string]any{
			"collector": "a2a-cards", "source": "a2a:agent.corp.test", "agent_type": "workload", "name": "Route planner", "fingerprint": "platform:a2a:agent.corp.test", "confidence": 60, "person": nil,
			"evidence": map[string]any{"kind": "agent_card", "host": "agent.corp.test", "provider": "Acme", "version": "1.2.0", "skills": []any{"Plan a route"},
				"endpoints": []any{"jsonrpc:agent.corp.test"}, "auth": []any{"oauth2"}, "signature": "verified", "extended_card": false},
		})},
		{"builder platform agent", with(exampleObservation(), map[string]any{
			"collector": "copilot-studio", "source": "platform:copilot-studio", "layer": 3, "agent_type": "builder_agent", "name": "HR helper", "fingerprint": "platform:copilot-studio:cr123_hrHelper", "confidence": 100, "person": nil,
			"evidence": map[string]any{"kind": "platform_record", "platform": "copilot-studio", "agent_id": "cr123_hrHelper", "environment": "default"},
		})},
		{"personal agent reaching company tools, by OAuth grant", with(exampleObservation(), map[string]any{
			"collector": "okta", "source": "idp:okta", "layer": 4, "agent_type": "personal_agent", "name": "Grok Bot", "fingerprint": "oauth:0oa19bntll839dKi6698:dana@corp.test", "confidence": 90,
			"evidence": map[string]any{"kind": "oauth_grant", "provider": "okta", "client_id": "0oa19bntll839dKi6698", "scopes": []any{"https://www.googleapis.com/auth/gmail.readonly", "okta.users.read"}, "granted_at": "2026-10-01T00:00:00Z"},
		})},
		{"personal agent in a sign-in log", with(exampleObservation(), map[string]any{
			"collector": "okta", "source": "idp:okta", "layer": 4, "agent_type": "personal_agent", "name": "Grok Bot", "fingerprint": "oauth:0oa19bntll839dKi6698:dana@corp.test", "confidence": 70,
			"evidence": map[string]any{"kind": "log_event", "provider": "okta", "event": "user.authentication.sso", "event_id": "7f3a9c1e-0000-4000-8000-000000000001", "at": "2026-11-08T12:00:00Z"},
		})},
		{"an MCP server on a machine", with(exampleObservation(), map[string]any{
			"agent_type": "mcp_server", "name": "GitHub MCP server", "fingerprint": "process:github-mcp-server", "confidence": 85,
			"evidence": map[string]any{"kind": "process", "process": "github-mcp-server", "version": "0.9.0"},
		})},
	}

	var validLines []string
	for _, ex := range valid {
		obs := canonicalMap(t, ex.o)
		report, refused := ParseReport(reportFor(t, obs), testNow)
		requireEmpty(t, refused, ex.name)
		entry := canonicalMap(t, map[string]any{
			"name":           ex.name,
			"observation":    json.RawMessage(obs),
			"content_sha256": report.Observations[0].ContentSHA256(),
		})
		validLines = append(validLines, string(entry))
	}

	type refusedFixture struct {
		name   string
		report map[string]any
		index  int
		field  string
		reason string
	}
	inReport := func(o map[string]any) map[string]any {
		return map[string]any{"schema_version": "1", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z", "observations": []any{o}}
	}
	header := func(changes map[string]any) map[string]any {
		return with(map[string]any{"schema_version": "1", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z", "observations": []any{}}, changes)
	}
	refused := []refusedFixture{
		{"a report in a version this Console does not read", header(map[string]any{"schema_version": "2"}), WholeReport, "schema_version", ReasonVersion},
		{"a report that names an organization", header(map[string]any{"organization_id": "2f1c0f9e-6b57-4a7e-9a55-3f6f6f0d1a11"}), WholeReport, "organization_id", ReasonNotInSchema},
		{"a report with no list of observations", header(map[string]any{"observations": nil}), WholeReport, "observations", ReasonMissing},
		{"a report time in the future", header(map[string]any{"reported_at": "2027-01-01T00:00:00Z"}), WholeReport, "reported_at", ReasonFuture},
		{"a time with a fraction of a second", header(map[string]any{"reported_at": "2026-11-09T02:15:00.000Z"}), WholeReport, "reported_at", ReasonTime},
		{"a machine name in capitals", header(map[string]any{"machine": "LP-0142"}), WholeReport, "machine", ReasonDevice},
		{"no evidence", inReport(with(exampleObservation(), map[string]any{"evidence": nil})), 0, "evidence", ReasonMissing},
		{"no confidence", inReport(with(exampleObservation(), map[string]any{"confidence": nil})), 0, "confidence", ReasonMissing},
		{"confidence as a fraction", inReport(with(exampleObservation(), map[string]any{"confidence": 0.9})), 0, "confidence", ReasonWholeNumber},
		{"a fingerprint in no known form", inReport(with(exampleObservation(), map[string]any{"fingerprint": "process:claude:sha256:9f2c"})), 0, "fingerprint", ReasonFingerprint},
		{"a lead with no person", inReport(with(exampleObservation(), map[string]any{"kind": KindLead, "person": nil})), 0, "person", ReasonLeadPerson},
		{"file contents", inReport(with(exampleObservation(), map[string]any{"evidence": map[string]any{"kind": "file", "path": "~/.claude/settings.json", "content": "{}"}})), 0, "evidence.content", ReasonNotInSchema},
		{"a home directory written out", inReport(with(exampleObservation(), map[string]any{"evidence": map[string]any{"kind": "file", "path": "/Users/dana/.claude/settings.json"}})), 0, "evidence.path", ReasonHomePath},
		{"a raw log line", inReport(with(exampleObservation(), map[string]any{"evidence": map[string]any{"kind": "log_event", "provider": "okta", "event": "user.session.start", "line": "raw"}})), 0, "evidence.line", ReasonNotInSchema},
		{"a credential in an evidence field", inReport(with(exampleObservation(), map[string]any{"evidence": map[string]any{"kind": "npm_package", "package": "@anthropic-ai/claude-code", "version": "ghp" + "_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"}})), 0, "evidence.version", ReasonCredential},
	}
	var refusedLines []string
	for _, f := range refused {
		entry := canonicalMap(t, map[string]any{
			"name":   f.name,
			"report": json.RawMessage(canonicalMap(t, f.report)),
			"index":  f.index,
			"field":  f.field,
			"reason": f.reason,
		})
		refusedLines = append(refusedLines, string(entry))
	}

	reportFile := func(r map[string]any) []byte { return append(canonicalMap(t, r), '\n') }
	endpoint := func(observations ...any) map[string]any {
		return map[string]any{"schema_version": "1", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z", "machine": "lp-0142", "observations": append([]any{}, observations...)}
	}
	return map[string][]byte{
		"valid.json":   []byte("[\n" + strings.Join(validLines, ",\n") + "\n]\n"),
		"refused.json": []byte("[\n" + strings.Join(refusedLines, ",\n") + "\n]\n"),
		// What one machine posts after a scan: an agent and a lead.
		"report-endpoint.json": reportFile(endpoint(exampleObservation(), valid[9].o)),
		// A machine with nothing on it has reported all the same.
		"report-clean-machine.json": reportFile(endpoint()),
		// The machines the customer's MDM knows about, so one that never
		// reports is listed.
		"report-roster.json": reportFile(map[string]any{
			"schema_version": "1", "collector": "endpoint-osquery", "reported_at": "2026-11-09T02:15:00Z",
			"interval_seconds": 86400, "expected_machines": []any{"lp-0142", "lp-0143", "lp-0144"}, "observations": []any{},
		}),
		// A collector that is not about machines, and says what it cannot see.
		"report-github-org.json": reportFile(map[string]any{
			"schema_version": "1", "collector": "github-org", "reported_at": "2026-11-09T02:15:00Z",
			"not_covered": []any{"azure-devops", "gitlab"}, "observations": []any{with(exampleObservation(), repoAgent)},
		}),
	}
}

// canonicalMap is v in canonical form.
func canonicalMap(t *testing.T, v any) []byte {
	t.Helper()
	b, err := canonicalJSON(v)
	requireNoError(t, err)
	return b
}

func TestGoldenSet_Versions(t *testing.T) {
	set, err := GoldenSet("1")
	requireNoError(t, err)
	entries, err := fs.ReadDir(set, ".")
	requireNoError(t, err)
	requireLen(t, entries, 7)
	set, err = GoldenSet("2")
	requireNoError(t, err)
	entries, err = fs.ReadDir(set, ".")
	requireNoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assertEqual(t, []string{"digests.txt", "refused.json", "report-clean-machine.json", "report-cloud.json", "report-coding-agent-parts.json",
		"report-compared.json", "report-first-run.json", "report-identity-org.json", "report-machine-agents.json", "report-merged-agent.json",
		"report-pseudonymized.json", "valid.json"}, names)
	for _, v := range []string{"3", ""} {
		_, err := GoldenSet(v)
		assertTrue(t, err != nil, "version %q has no set", v)
	}
}
