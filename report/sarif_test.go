package report

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func sarifOf(t *testing.T, r *schema.Report) []byte {
	t.Helper()
	data, err := SARIF(r)
	if err != nil {
		t.Fatalf("SARIF: %v", err)
	}
	checkSARIF(t, data)
	return data
}

// sarifRunOf returns the run and its results from SARIF bytes.
func sarifRunOf(t *testing.T, data []byte) (map[string]any, []map[string]any) {
	t.Helper()
	var log struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal(data, &log); err != nil {
		t.Fatal(err)
	}
	var results []map[string]any
	for _, r := range log.Runs[0]["results"].([]any) {
		results = append(results, r.(map[string]any))
	}
	return log.Runs[0], results
}

func runProps(run map[string]any) map[string]any {
	p, _ := run["properties"].(map[string]any)
	return p
}

func resultRegion(res map[string]any) (uri string, start, end float64) {
	phys := res["locations"].([]any)[0].(map[string]any)["physicalLocation"].(map[string]any)
	uri, _ = phys["artifactLocation"].(map[string]any)["uri"].(string)
	reg := phys["region"].(map[string]any)
	return uri, reg["startLine"].(float64), reg["endLine"].(float64)
}

func resultsOfRule(results []map[string]any, rule string) []map[string]any {
	var out []map[string]any
	for _, r := range results {
		if r["ruleId"] == rule {
			out = append(out, r)
		}
	}
	return out
}

func TestSARIF_CodeAgentIsAResult(t *testing.T) {
	_, results := sarifRunOf(t, sarifOf(t, sampleReport()))
	agents := resultsOfRule(results, RuleAgent)
	if len(agents) != 1 {
		t.Fatalf("agent results = %d, want 1", len(agents))
	}
	res := agents[0]
	uri, start, end := resultRegion(res)
	if uri != "src/agents/support.py" || start != 12 || end != 12 {
		t.Errorf("location = %s %v-%v, want src/agents/support.py 12-12", uri, start, end)
	}
	if res["level"] != "error" {
		t.Errorf("level = %v, want error", res["level"])
	}
	p := res["properties"].(map[string]any)
	if p["agent_id"] != "dsc_00000000000000a1" || p["score"] != float64(72) || p["band"] != "high" || p["repo"] != "github.com/acme/agents" {
		t.Errorf("properties = %v", p)
	}
}

func TestSARIF_OtherAgentsAreRunProperties(t *testing.T) {
	data := sarifOf(t, sampleReport())
	run, results := sarifRunOf(t, data)
	for _, res := range results {
		id, _ := res["properties"].(map[string]any)["agent_id"].(string)
		if id == "dsc_00000000000000b2" || id == "dsc_00000000000000c3" {
			t.Errorf("agent %s must not be a result", id)
		}
	}
	props := runProps(run)
	agents := props["agents"].([]any)
	if len(agents) != 2 {
		t.Fatalf("properties.agents = %d, want 2", len(agents))
	}
	first := agents[0].(map[string]any)
	if _, ok := first["name"]; ok {
		t.Errorf("agent outside code has a name: %v", first)
	}
	if first["id"] != "dsc_00000000000000b2" || first["agent_type"] != "coding_agent" ||
		first["layer"] != float64(2) || first["score"] != float64(45) || first["band"] != "medium" || first["score_partial"] != true {
		t.Errorf("first agent = %v", first)
	}
	if agents[1].(map[string]any)["id"] != "dsc_00000000000000c3" {
		t.Errorf("second agent = %v", agents[1])
	}
	unlisted := props["unlisted"].([]any)
	if len(unlisted) != 1 {
		t.Fatalf("properties.unlisted = %v, want 1", unlisted)
	}
	u := unlisted[0].(map[string]any)
	if _, ok := u["name"]; ok {
		t.Errorf("unlisted agent has a name: %v", u)
	}
	if u["agent_type"] != "personal_agent" || u["layer"] != float64(2) ||
		u["confidence"] != float64(60) || u["seen_on"] != "device" {
		t.Errorf("unlisted = %v", u)
	}
	if bytes.Contains(data, []byte("ws-0177")) {
		t.Error("SARIF names a device")
	}
}

func TestSARIF_SetupResult(t *testing.T) {
	_, results := sarifRunOf(t, sarifOf(t, sampleReport()))
	setups := resultsOfRule(results, RuleSetup)
	if len(setups) != 1 {
		t.Fatalf("setup results = %d, want 1", len(setups))
	}
	uri, start, end := resultRegion(setups[0])
	if uri != ".claude/settings.json" || start != 1 || end != 1 {
		t.Errorf("location = %s %v-%v", uri, start, end)
	}
	if setups[0]["level"] != "error" {
		t.Errorf("level = %v, want error", setups[0]["level"])
	}
	msg := setups[0]["message"].(map[string]any)["text"].(string)
	if !strings.Contains(msg, "claude-code") || !strings.Contains(msg, "1 high") {
		t.Errorf("message = %q", msg)
	}
}

func TestSARIF_SetupAnchorPrefersSettings(t *testing.T) {
	r := sampleReport()
	extra := r.Observations[4]
	extra.Evidence = schema.Evidence{"kind": "repo_file", "path": ".claude/agents/a.md"}
	extra.Attributes = schema.Attributes{"part_type": "subagent", "client": "claude-code", "name": "a"}
	r.Observations = append(r.Observations, extra)
	_, results := sarifRunOf(t, sarifOf(t, r))
	uri, _, _ := resultRegion(resultsOfRule(results, RuleSetup)[0])
	if uri != ".claude/settings.json" {
		t.Errorf("anchor = %s, want the settings part", uri)
	}
	r.Observations = append(r.Observations[:4:4], extra)
	_, results = sarifRunOf(t, sarifOf(t, r))
	uri, _, _ = resultRegion(resultsOfRule(results, RuleSetup)[0])
	if uri != ".claude/agents/a.md" {
		t.Errorf("anchor = %s, want the only part", uri)
	}
}

func TestSARIF_SetupWithoutFile(t *testing.T) {
	r := sampleReport()
	r.Observations = append(r.Observations[:4:4], r.Observations[5:]...)
	run, results := sarifRunOf(t, sarifOf(t, r))
	if got := resultsOfRule(results, RuleSetup); len(got) != 0 {
		t.Fatalf("setup results = %d, want 0", len(got))
	}
	setups := runProps(run)["setups"].([]any)
	if len(setups) != 1 || setups[0].(map[string]any)["client"] != "claude-code" {
		t.Errorf("properties.setups = %v", setups)
	}
}

func TestSARIF_Levels(t *testing.T) {
	for band, want := range map[string]string{"high": "error", "medium": "warning", "low": "note", "": "warning"} {
		r := sampleReport()
		r.Agents[0].Band = band
		_, results := sarifRunOf(t, sarifOf(t, r))
		if got := resultsOfRule(results, RuleAgent)[0]["level"]; got != want {
			t.Errorf("band %q: level = %v, want %s", band, got, want)
		}
	}
	for _, c := range []struct {
		f    schema.Findings
		want string
	}{
		{schema.Findings{Critical: 1}, "error"},
		{schema.Findings{High: 1}, "error"},
		{schema.Findings{Medium: 2}, "warning"},
		{schema.Findings{Low: 3}, "note"},
	} {
		r := sampleReport()
		r.Setups[0].Findings = c.f
		_, results := sarifRunOf(t, sarifOf(t, r))
		got := resultsOfRule(results, RuleSetup)
		if len(got) != 1 || got[0]["level"] != c.want {
			t.Errorf("findings %+v: results %v, want level %s", c.f, got, c.want)
		}
	}
	r := sampleReport()
	r.Setups[0].Findings = schema.Findings{}
	_, results := sarifRunOf(t, sarifOf(t, r))
	if got := resultsOfRule(results, RuleSetup); len(got) != 0 {
		t.Errorf("a setup with no findings gave %d results", len(got))
	}
}

func TestSARIF_PartialScoreSaysAtLeast(t *testing.T) {
	r := sampleReport()
	r.Agents[0].Score = func() *int { n := 45; return &n }()
	r.Agents[0].ScorePartial = true
	r.Agents[0].NotChecked = []string{"risks"}
	_, results := sarifRunOf(t, sarifOf(t, r))
	msg := strings.ToLower(resultsOfRule(results, RuleAgent)[0]["message"].(map[string]any)["text"].(string))
	if !strings.Contains(msg, "at least 45") || !strings.Contains(msg, "not checked: risks") {
		t.Errorf("message = %q", msg)
	}
}

func TestSARIF_StartLineTypes(t *testing.T) {
	cases := []struct {
		name string
		line any
		want bool
	}{
		{"int", 12, true},
		{"float64", float64(12), true},
		{"json.Number", json.Number("12"), true},
		{"zero", 0, false},
		{"negative", -1, false},
		{"fraction", 12.5, false},
		{"missing", nil, false},
		{"text", "12", false},
	}
	for _, c := range cases {
		r := sampleReport()
		if c.line == nil {
			delete(r.Observations[0].Evidence, "start_line")
		} else {
			r.Observations[0].Evidence["start_line"] = c.line
		}
		// The sample's hashes name the unchanged observation, so rebuild the
		// entry to keep it listed.
		r.Agents[0].Observations = []string{r.Observations[0].ContentSHA256()}
		_, results := sarifRunOf(t, sarifOf(t, r))
		got := len(resultsOfRule(results, RuleAgent)) == 1
		if got != c.want {
			t.Errorf("%s: result = %v, want %v", c.name, got, c.want)
		}
	}
	r := sampleReport()
	r.Observations[0].Source = "cloud:acme-prod"
	r.Agents[0].Observations = []string{r.Observations[0].ContentSHA256()}
	_, results := sarifRunOf(t, sarifOf(t, r))
	if got := resultsOfRule(results, RuleAgent); len(got) != 0 {
		t.Errorf("a non-repo source gave %d results", len(got))
	}
}

func TestSARIF_UnlistedWithCodeLocationIsAResult(t *testing.T) {
	r := sampleReport()
	r.Agents = r.Agents[1:]
	run, results := sarifRunOf(t, sarifOf(t, r))
	agents := resultsOfRule(results, RuleAgent)
	if len(agents) != 1 {
		t.Fatalf("agent results = %d, want 1", len(agents))
	}
	p := agents[0]["properties"].(map[string]any)
	if p["unlisted"] != true || p["confidence"] != float64(100) || agents[0]["level"] != "warning" {
		t.Errorf("result = %v", agents[0])
	}
	if _, has := p["agent_id"]; has {
		t.Error("an unlisted agent has no id")
	}
	if got := len(runProps(run)["unlisted"].([]any)); got != 1 {
		t.Errorf("properties.unlisted = %d, want only Helper", got)
	}
}

func TestSARIF_URIs(t *testing.T) {
	for path, want := range map[string]string{
		"docs/a b#c%d.py": "docs/a%20b%23c%25d.py",
		"a:b/x.py":        "./a:b/x.py",
	} {
		r := sampleReport()
		r.Observations[0].Evidence["path"] = path
		r.Agents[0].Observations = []string{r.Observations[0].ContentSHA256()}
		_, results := sarifRunOf(t, sarifOf(t, r))
		uri, _, _ := resultRegion(resultsOfRule(results, RuleAgent)[0])
		if uri != want {
			t.Errorf("path %q: uri = %q, want %q", path, uri, want)
		}
	}
	for _, bad := range []string{"/etc/x.py", "../x.py", "a/../x.py", ""} {
		r := sampleReport()
		r.Observations[0].Evidence["path"] = bad
		r.Agents[0].Observations = []string{r.Observations[0].ContentSHA256()}
		_, results := sarifRunOf(t, sarifOf(t, r))
		if got := resultsOfRule(results, RuleAgent); len(got) != 0 {
			t.Errorf("path %q gave a result", bad)
		}
	}
}

func TestSARIF_NoPersonalData(t *testing.T) {
	r := sampleReport()
	// Names that carry a person and a device must not reach the file for an
	// agent that is not declared in code.
	r.Observations[1].Name = "dana@corp.test on ws-0142"
	r.Agents[1].Name = r.Observations[1].Name
	r.Agents[1].Observations = []string{r.Observations[1].ContentSHA256()}
	r.Observations[3].Name = "ws-0177 helper"
	data := string(sarifOf(t, r))
	for _, bad := range []string{"dana@corp.test", "ws-0142", "ws-0177", "process-name:", "repo:github.com", "process:claude"} {
		if strings.Contains(data, bad) {
			t.Errorf("SARIF holds %q", bad)
		}
	}
}

func TestSARIF_Empty(t *testing.T) {
	r := &schema.Report{SchemaVersion: "2", Collector: "discover", ReportedAt: "2026-12-15T09:00:00Z", Observations: []schema.Observation{}}
	data := sarifOf(t, r)
	if !strings.Contains(string(data), `"results": []`) {
		t.Errorf("empty report must write an empty results array:\n%s", data)
	}
	var log struct {
		Runs []struct {
			Tool struct {
				Driver struct {
					Rules []struct{ ID string }
				}
			}
		}
	}
	if err := json.Unmarshal(data, &log); err != nil {
		t.Fatal(err)
	}
	rules := log.Runs[0].Tool.Driver.Rules
	if len(rules) != 2 || rules[0].ID != RuleAgent || rules[1].ID != RuleSetup {
		t.Errorf("rules = %v, want both", rules)
	}
	if _, err := SARIF(nil); err == nil {
		t.Error("a nil report must be an error")
	}
}

func TestSARIF_Stable(t *testing.T) {
	want := sarifOf(t, sampleReport())
	if !bytes.HasSuffix(want, []byte("}\n")) || bytes.HasSuffix(want, []byte("\n\n")) {
		t.Error("output must end with exactly one newline")
	}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 10; i++ {
		r := sampleReport()
		rng.Shuffle(len(r.Observations), func(a, b int) { r.Observations[a], r.Observations[b] = r.Observations[b], r.Observations[a] })
		rng.Shuffle(len(r.Agents), func(a, b int) { r.Agents[a], r.Agents[b] = r.Agents[b], r.Agents[a] })
		rng.Shuffle(len(r.Sources), func(a, b int) { r.Sources[a], r.Sources[b] = r.Sources[b], r.Sources[a] })
		if got := sarifOf(t, r); !bytes.Equal(got, want) {
			t.Fatalf("shuffle %d changed the bytes", i)
		}
	}
}

func TestSARIF_RunPropertiesHoldSourcesAndRecommendations(t *testing.T) {
	r := sampleReport()
	r.Recommendations = []schema.Recommendation{{Column: "owner", Agents: 3, Connectors: []string{"okta"}}}
	run, _ := sarifRunOf(t, sarifOf(t, r))
	props := runProps(run)
	roundTrip := func(v any) any {
		b, _ := json.Marshal(v)
		var out any
		_ = json.Unmarshal(b, &out)
		return out
	}
	if !reflect.DeepEqual(props["sources"], roundTrip(Sorted(r).Sources)) {
		t.Errorf("sources = %v", props["sources"])
	}
	if !reflect.DeepEqual(props["recommendations"], roundTrip(r.Recommendations)) {
		t.Errorf("recommendations = %v", props["recommendations"])
	}
	if !reflect.DeepEqual(props["not_covered"], []any{"gitlab"}) {
		t.Errorf("not_covered = %v", props["not_covered"])
	}
	if props["signatures"] != "2026-11-30" {
		t.Errorf("signatures = %v", props["signatures"])
	}
	first := props["sources"].([]any)[0].(map[string]any)
	if first["id"] != "code" || first["status"] != "used" || first["tested"] != "live" {
		t.Errorf("source field names = %v", first)
	}
	if props["pseudonymized"] != nil {
		t.Errorf("pseudonymized = %v in a report that holds the names", props["pseudonymized"])
	}
	r.Run = &schema.Run{ID: strings.Repeat("ab", 16), Part: 1, Parts: 1, Pseudonymized: true}
	run, _ = sarifRunOf(t, sarifOf(t, r))
	if got := runProps(run)["pseudonymized"]; got != true {
		t.Errorf("pseudonymized = %v, want true", got)
	}
}
