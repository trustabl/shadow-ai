package code

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

var reportMeta = ReportMeta{
	Collector:   "discover",
	ToolVersion: "0.1.0",
	Signatures:  "2026-12-15",
	RunID:       "4f1c0e7a9b2d4c6e8a0b1c2d3e4f5a6b",
	Now:         time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
}

const repoKey = "repo:github.com/acme/agents"

// checkClean fails when the canonical form of r is refused in any way.
func checkClean(t *testing.T, r *schema.Report) {
	t.Helper()
	raw, err := r.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if _, ref := schema.ParseReport(raw, reportMeta.Now); len(ref) != 0 {
		t.Fatalf("refusals: %+v", ref)
	}
}

func analyzedResult(t *testing.T) *Result {
	t.Helper()
	repo := scanFixture(t)
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": fixtureJSONPath(t)})
	res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: repo, Local: true}))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func candidateResult(t *testing.T) *Result {
	t.Helper()
	repo := scanFixture(t)
	o := scanOpts(t, "", RepoInput{Path: repo, Local: true})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func byKind(r *schema.Report, kind string) []schema.Observation {
	var out []schema.Observation
	for _, o := range r.Observations {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func TestBuildReport_AgentRows(t *testing.T) {
	res := analyzedResult(t)
	r, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	if r.SchemaVersion != "2" || r.Collector != "discover" {
		t.Errorf("head %q %q", r.SchemaVersion, r.Collector)
	}
	if r.Tool == nil || *r.Tool != (schema.Tool{Name: "trustabl-discover", Version: "0.1.0", Signatures: "2026-12-15"}) {
		t.Errorf("tool %+v", r.Tool)
	}
	if r.Run == nil || *r.Run != (schema.Run{ID: reportMeta.RunID, Part: 1, Parts: 1}) {
		t.Errorf("run %+v", r.Run)
	}
	agents := byKind(r, schema.KindAgent)
	if len(agents) != 5 || len(byKind(r, schema.KindLead)) != 0 {
		t.Fatalf("agents %d", len(agents))
	}
	img := "image:sha256:" + hexA
	var sup schema.Observation
	for _, a := range agents {
		if a.Name == "support_agent" {
			sup = a
		}
	}
	wantFP := repoKey + ":src/agents/support.py#agt_27b7c9b0"
	if sup.Fingerprint != wantFP || sup.Name != "support_agent" || sup.Person != "dana@corp.test" {
		t.Errorf("support %+v", sup)
	}
	if !reflect.DeepEqual(sup.Keys, []string{img, repoKey, wantFP}) {
		t.Errorf("keys %v", sup.Keys)
	}
	wantEv := schema.Evidence{"kind": "repo_file", "path": "src/agents/support.py", "start_line": 12, "sdk": "openai_agents", "language": "python"}
	if !reflect.DeepEqual(sup.Evidence, wantEv) {
		t.Errorf("evidence %v", sup.Evidence)
	}
	if sup.Connector != "code" || sup.Role != "found" || sup.Layer != 1 || sup.AgentType != "code_agent" ||
		sup.Confidence != 100 || sup.Source != repoKey || sup.Collector != "discover" || sup.SchemaVersion != "2" {
		t.Errorf("fields %+v", sup)
	}
	var fps, names []string
	for _, a := range agents {
		fps = append(fps, a.Fingerprint)
		names = append(names, a.Name)
		if a.Fingerprint == repoKey+":agents/review.ts#agt_d08ab83e" && a.Person != "" {
			t.Errorf("committer claim became a person: %q", a.Person)
		}
	}
	for _, want := range []string{"#agt_53c59c21", "#agt_53c59c21-2", "agents/review.ts#agt_d08ab83e"} {
		found := false
		for _, f := range fps {
			found = found || strings.HasSuffix(f, want)
		}
		if !found {
			t.Errorf("no fingerprint ending %s in %v", want, fps)
		}
	}
	wantNames := map[string]int{"support_agent": 1, "triage": 2, "odd_one": 1, "reviewer": 1}
	got := map[string]int{}
	for _, n := range names {
		got[n]++
	}
	if !reflect.DeepEqual(got, wantNames) {
		t.Errorf("names %v", got)
	}

	parts := byKind(r, schema.KindPart)
	if len(parts) != 4 {
		t.Fatalf("parts %d", len(parts))
	}
	for _, p := range parts {
		path, _ := p.Evidence["path"].(string)
		if p.Evidence["kind"] != "repo_file" || path == "" || !reflect.DeepEqual(p.Keys, []string{repoKey}) ||
			p.Attributes["client"] != "claude" || p.Attributes["scope"] != "project" || p.Role != "found" || p.Connector != "code" {
			t.Errorf("part %+v", p)
		}
	}
	var settings schema.Observation
	for _, p := range parts {
		if p.Evidence["path"] == ".claude/settings.json" {
			settings = p
		}
	}
	wantAttrs := schema.Attributes{"part_type": "settings", "client": "claude", "scope": "project", "name": ".claude/settings.json",
		"flags": []string{"shell_any"}, "rules": map[string]any{"allow": 2, "ask": 0, "deny": 1}, "default_mode": "acceptedits"}
	if !reflect.DeepEqual(settings.Attributes, wantAttrs) {
		t.Errorf("attrs %v", settings.Attributes)
	}

	if len(r.Setups) != 3 {
		t.Fatalf("setups %+v", r.Setups)
	}
	if s := r.Setups[0]; s.Repo != "github.com/acme/agents" || s.Client != "claude" || len(s.Parts) != 4 || s.Findings != (schema.Findings{Low: 1, Critical: 1}) {
		t.Errorf("setup %+v", s)
	}
	for _, s := range r.Setups[1:] {
		if len(s.Parts) != 0 || s.Findings != (schema.Findings{}) {
			t.Errorf("setup %+v", s)
		}
	}
	gaps := []string{GapAnalyzerFilesSkipped, GapAnalyzerRulesSkipped, GapAnalyzerRulesStale, GapSetupPartsNotRead}
	wantSrc := schema.SourceEntry{ID: "code", Roles: []string{"access", "found", "identity", "risk"}, Status: "partial",
		Tested: "untested", Observations: 9, Gaps: gaps}
	if len(r.Sources) != 1 || !reflect.DeepEqual(r.Sources[0], wantSrc) {
		t.Errorf("sources %+v", r.Sources)
	}
	if r.NotCovered == nil || !reflect.DeepEqual(*r.NotCovered, gaps) {
		t.Errorf("not covered %v", r.NotCovered)
	}
	raw, _ := r.Canonical()
	if strings.Contains(string(raw), "arn:aws") {
		t.Error("an ARN reached the report")
	}
}

func TestBuildReport_Candidate(t *testing.T) {
	r, err := BuildReport(candidateResult(t), reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	leads := byKind(r, schema.KindLead)
	if len(leads) != 1 || len(r.Observations) != 1 || len(r.Setups) != 0 {
		t.Fatalf("report %+v", r.Observations)
	}
	l := leads[0]
	wantEv := schema.Evidence{"kind": "repo_file", "path": "pyproject.toml", "sdk": "openai-agents", "language": "python"}
	if l.Name != "github.com/acme/agents" || l.Fingerprint != repoKey+":pyproject.toml" || l.Person != "dana@corp.test" ||
		l.Confidence != 50 || l.Layer != 1 || l.AgentType != "code_agent" || !reflect.DeepEqual(l.Evidence, wantEv) ||
		!reflect.DeepEqual(l.Keys, []string{"image:sha256:" + hexA, repoKey}) {
		t.Errorf("lead %+v", l)
	}
	if r.Sources[0].Observations != 1 || !reflect.DeepEqual(r.Sources[0].Gaps, []string{GapAnalyzerSkipped}) {
		t.Errorf("source %+v", r.Sources[0])
	}
}

// setup_parts_not_read is a standing limit: it is listed on the source and in
// not_covered, but a source that has only that gap was read in full. A gap
// that says a read failed still makes the source partial, beside it or alone.
func TestBuildReport_StandingLimitLeavesTheSourceUsed(t *testing.T) {
	repo := func(gaps ...string) *Result {
		return &Result{Repos: []RepoResult{{
			Name: "github.com/acme/agents", Gaps: gaps,
			Candidate: &Candidate{Path: "pyproject.toml", Framework: "openai-agents", Language: "python"},
		}}}
	}
	stale := reportMeta
	stale.Gaps = []string{schema.GapSignaturesStale}
	for _, tt := range []struct {
		name   string
		res    *Result
		meta   ReportMeta
		status string
		gaps   []string
	}{
		{"no gap", repo(), reportMeta, "used", nil},
		{"the limit alone", repo(GapSetupPartsNotRead), reportMeta, "used", []string{GapSetupPartsNotRead}},
		{"a failed read alone", repo(GapAnalyzerFilesSkipped), reportMeta, "partial", []string{GapAnalyzerFilesSkipped}},
		{"a failed read beside it", repo(GapSetupPartsNotRead, GapAnalyzerFilesSkipped), reportMeta, "partial",
			[]string{GapAnalyzerFilesSkipped, GapSetupPartsNotRead}},
		{"a report gap beside it", repo(GapSetupPartsNotRead), stale, "partial",
			[]string{GapSetupPartsNotRead, schema.GapSignaturesStale}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := BuildReport(tt.res, tt.meta)
			if err != nil {
				t.Fatal(err)
			}
			checkClean(t, r)
			if src := r.Sources[0]; src.Status != tt.status || !reflect.DeepEqual(src.Gaps, tt.gaps) {
				t.Errorf("source status %q gaps %v, want %q and %v", src.Status, src.Gaps, tt.status, tt.gaps)
			}
			var notCovered []string
			if r.NotCovered != nil {
				notCovered = *r.NotCovered
			}
			if !reflect.DeepEqual(notCovered, tt.gaps) {
				t.Errorf("not covered %v, want %v", notCovered, tt.gaps)
			}
		})
	}
}

func TestBuildReport_CandidateWithoutOwner(t *testing.T) {
	res := candidateResult(t)
	res.Repos[0].Candidate.Owner = OwnerClaim{OwnerLooked: true}
	r, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	leads := byKind(r, schema.KindLead)
	if len(leads) != 1 || leads[0].Person != "" || leads[0].Fingerprint != repoKey+":pyproject.toml" ||
		!reflect.DeepEqual(leads[0].Keys, []string{"image:sha256:" + hexA, repoKey}) {
		t.Fatalf("leads %+v", leads)
	}
	if !reflect.DeepEqual(r.Sources[0].Gaps, []string{GapAnalyzerSkipped}) {
		t.Errorf("gaps %v", r.Sources[0].Gaps)
	}
}

func oneRepo(agents ...Agent) *Result {
	return &Result{Repos: []RepoResult{{Name: "github.com/acme/agents", Analyzer: AnalyzerOK, Agents: agents}}}
}

func TestBuildReport_NameFallback(t *testing.T) {
	a1 := Agent{ID: AgentID("google_adk", "LlmAgent", "src/agents/odd_one.py", "bad\nname"), SDK: "google_adk", Path: "src/agents/odd_one.py", Name: "bad\nname", StartLine: 7}
	a2 := Agent{ID: AgentID("google_adk", "LlmAgent", "src/x[1].py", ""), SDK: "google_adk", Path: "src/x[1].py", StartLine: 1}
	r, err := BuildReport(oneRepo(a1, a2), reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	got := map[string]string{}
	for _, o := range byKind(r, schema.KindAgent) {
		got[o.Evidence["path"].(string)] = o.Name
	}
	want := map[string]string{"src/agents/odd_one.py": "odd_one", "src/x[1].py": a2.ID}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names %v", got)
	}
	if len(r.Sources[0].Gaps) != 0 {
		t.Errorf("gaps %v", r.Sources[0].Gaps)
	}
}

func TestBuildReport_DropsWhatTheSchemaRefuses(t *testing.T) {
	bad1 := Agent{ID: "agt_00000001", SDK: "openai_agents", Path: "../escape.py", Name: "a", StartLine: 1}
	bad2 := Agent{ID: "agt_00000002", SDK: "openai_agents", Path: "/abs.py", Name: "b", StartLine: 1}
	ok := Agent{ID: "agt_00000003", SDK: "openai_agents", Path: "src/ok.py", Name: "fine", StartLine: 1}
	r, err := BuildReport(oneRepo(bad1, bad2, ok), reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	agents := byKind(r, schema.KindAgent)
	if len(agents) != 1 || agents[0].Name != "fine" {
		t.Fatalf("agents %+v", agents)
	}
	if !reflect.DeepEqual(r.Sources[0].Gaps, []string{GapValuesLeftOut}) || r.Sources[0].Observations != 1 || r.Sources[0].Status != "partial" {
		t.Errorf("source %+v", r.Sources[0])
	}
}

func TestBuildReport_NoRepoNameNoRows(t *testing.T) {
	res := oneRepo(Agent{ID: "agt_00000003", SDK: "openai_agents", Path: "src/ok.py", Name: "fine", StartLine: 1})
	res.Repos[0].Name = ""
	res.Repos[0].Gaps = []string{GapRepoNoRemote}
	res.Gaps = []string{GapRepoNoRemote}
	r, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	if len(r.Observations) != 0 || !contains(r.Sources[0].Gaps, GapRepoNoRemote) {
		t.Errorf("report %+v", r)
	}
}

func TestBuildReport_Status(t *testing.T) {
	res := oneRepo(Agent{ID: "agt_00000003", SDK: "openai_agents", Path: "src/ok.py", Name: "fine", StartLine: 1})
	r, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	if r.Sources[0].Status != "used" || len(r.Sources[0].Gaps) != 0 || r.NotCovered != nil {
		t.Errorf("used: %+v %v", r.Sources[0], r.NotCovered)
	}
	m := reportMeta
	m.Gaps = []string{schema.GapSignaturesStale}
	r, err = BuildReport(res, m)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	if r.Sources[0].Status != "partial" || !reflect.DeepEqual(r.Sources[0].Gaps, []string{"signatures_stale"}) ||
		r.NotCovered == nil || !reflect.DeepEqual(*r.NotCovered, []string{"signatures_stale"}) {
		t.Errorf("partial: %+v", r.Sources[0])
	}
}

func TestBuildReport_Tested(t *testing.T) {
	res := oneRepo(Agent{ID: "agt_00000003", SDK: "openai_agents", Path: "src/ok.py", Name: "fine", StartLine: 1})
	for meta, want := range map[string]string{"": "untested", "untested": "untested", "live": "live", "Live": "untested", "tested": "untested"} {
		m := reportMeta
		m.Tested = meta
		r, err := BuildReport(res, m)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Sources[0].Tested; got != want {
			t.Errorf("meta %q: tested %q, want %q", meta, got, want)
		}
	}
}

func TestBuildReport_BadMeta(t *testing.T) {
	m := reportMeta
	m.RunID = "nope"
	if _, err := BuildReport(oneRepo(), m); err == nil {
		t.Error("bad run id accepted")
	}
	m = reportMeta
	m.Collector = "Bad Collector"
	if _, err := BuildReport(oneRepo(), m); err == nil {
		t.Error("bad collector accepted")
	}
}

func TestBuildReport_Deterministic(t *testing.T) {
	res := analyzedResult(t)
	a, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	b, err := BuildReport(res, reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := a.Canonical()
	cb, _ := b.Canonical()
	if string(ca) != string(cb) {
		t.Error("two builds differ")
	}
}

func TestBuildReport_CapsObservations(t *testing.T) {
	var agents []Agent
	for i := 0; i <= schema.MaxObservations; i++ {
		p := fmt.Sprintf("src/a%04d.py", i)
		agents = append(agents, Agent{ID: AgentID("openai_agents", "Agent", p, "a"), SDK: "openai_agents",
			Class: "Agent", Path: p, Name: "a", StartLine: 1})
	}
	r, err := BuildReport(oneRepo(agents...), reportMeta)
	if err != nil {
		t.Fatal(err)
	}
	checkClean(t, r)
	if len(r.Observations) != schema.MaxObservations || !contains(r.Sources[0].Gaps, schema.GapSkippedCap) {
		t.Errorf("observations %d, gaps %v", len(r.Observations), r.Sources[0].Gaps)
	}
}
