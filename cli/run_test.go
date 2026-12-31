package cli

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/all"
	"github.com/trustabl/shadow-ai/connectors/openaifrontier"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/feedback"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/state"
)

// jsonReport is the part of a written report these tests read.
type jsonReport struct {
	Sources []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		LastOK string `json:"last_ok"`
	} `json:"sources"`
	Observations []struct {
		Collector string `json:"collector"`
		Kind      string `json:"kind"`
	} `json:"observations"`
	Run struct {
		Interactive bool `json:"interactive"`
	} `json:"run"`
}

func readJSONReport(t *testing.T, dir string) jsonReport {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, report.FileJSON))
	if err != nil {
		t.Fatal(err)
	}
	var r jsonReport
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r jsonReport) source(t *testing.T, id string) (status, lastOK string) {
	t.Helper()
	for _, s := range r.Sources {
		if s.ID == id {
			return s.Status, s.LastOK
		}
	}
	t.Fatalf("no source %q in %+v", id, r.Sources)
	return "", ""
}

func emptyDeps(t *testing.T) deps {
	t.Helper()
	return testDeps(t, registryOf(t), detecttest.Machine{GOOS: "linux", Home: t.TempDir()})
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestDiscover_FormatHTML(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, stderr := runDeps(emptyDeps(t), "--format", "json,html", "--no-endpoint", "--out", out)
	if code != 5 {
		t.Fatalf("exit %d, want 5 (nothing read in full), stderr %q", code, stderr)
	}
	if !exists(filepath.Join(out, report.FileHTML)) || !exists(filepath.Join(out, report.FileJSON)) {
		t.Fatal("report.json and report.html were not both written")
	}
	if exists(filepath.Join(out, report.FileSARIF)) {
		t.Fatal("report.sarif was written though it was not asked for")
	}
	if !strings.Contains(stdout, "Report: "+filepath.Join(out, report.FileHTML)) {
		t.Errorf("the summary does not name the HTML report:\n%s", stdout)
	}
}

// pageData reads the page data out of a written report.html.
func pageData(t *testing.T, dir string) map[string]any {
	t.Helper()
	page, err := os.ReadFile(filepath.Join(dir, report.FileHTML))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(page), `<script type="application/json" id="report-data">`)
	data, _, ok2 := strings.Cut(rest, "</script>")
	if !ok || !ok2 {
		t.Fatal("report.html holds no data block")
	}
	var v struct {
		Page map[string]any `json:"page"`
	}
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		t.Fatal(err)
	}
	return v.Page
}

func TestDiscover_BadFlags(t *testing.T) {
	t.Setenv(report.TokenVariable, "")
	missing := filepath.Join(t.TempDir(), "nope")
	cases := map[string][]string{
		"schema":    {"--schema", "3"},
		"collector": {"--collector", "bad name"},
		"org":       {"--org", "nope"},
		"org name":  {"--org", "github:"},
		"repo":      {"--repo", missing},
		"no token":  {"--push", "http://example.com"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "r")
			code, _, _ := runDeps(emptyDeps(t), append(args, "--no-endpoint", "--out", out)...)
			if code != 2 {
				t.Fatalf("exit %d, want 2", code)
			}
			if exists(out) {
				t.Fatal("the report folder was made")
			}
		})
	}
}

func TestDiscover_NothingReadExits5(t *testing.T) {
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, _ := runDeps(emptyDeps(t), "--no-endpoint", "--out", out)
	if code != 5 {
		t.Fatalf("exit %d, want 5", code)
	}
	for _, name := range []string{report.FileJSON, report.FileSARIF} {
		if !exists(filepath.Join(out, name)) {
			t.Errorf("%s was not written", name)
		}
	}
	if !strings.Contains(stdout, "Partial view") {
		t.Errorf("stdout lacks Partial view: %q", stdout)
	}
	r := readJSONReport(t, out)
	for _, id := range []string{"endpoint", "code"} {
		if status, _ := r.source(t, id); status != "skipped" {
			t.Errorf("%s status = %q, want skipped", id, status)
		}
	}
}

// oneSource is a registry with one source, okta, that finds one agent, and
// the machine that holds its token.
func oneSource(t *testing.T) (*connector.Registry, detecttest.Machine, func(error)) {
	t.Helper()
	f := fakeSource("okta")
	var fail error
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		if fail != nil {
			return nil, fail
		}
		return &connector.Output{Read: 1, Observations: []schema.Observation{{
			Kind: schema.KindAgent, Source: "platform:okta", ObservedAt: "2026-01-15T09:00:00Z",
			Layer: 3, AgentType: "builder_agent", Name: "Expense helper",
			Fingerprint: "platform:okta:agt-1", Confidence: 90,
			Evidence: schema.Evidence{"kind": "platform_record", "platform": "okta", "agent_id": "agt-1"},
			Role:     schema.RoleFound,
		}}}, nil
	}
	m := detecttest.Machine{GOOS: "linux", Home: t.TempDir(),
		Vars: map[string]string{detect.VarName("okta", "token"): "tok-" + t.Name()}}
	return registryOf(t, f), m, func(err error) { fail = err }
}

func TestDiscover_OneSource(t *testing.T) {
	reg, m, setFail := oneSource(t)
	d := testDeps(t, reg, m)
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDepsAt(3, d, "--no-endpoint", "--yes", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	r := readJSONReport(t, out)
	if len(r.Observations) == 0 {
		t.Fatal("no observations")
	}
	for _, o := range r.Observations {
		if o.Collector != "discover" {
			t.Fatalf("collector = %q", o.Collector)
		}
	}
	status, first := r.source(t, "okta")
	if status != "used" || first == "" {
		t.Fatalf("okta = %q, last_ok %q", status, first)
	}
	dir, _ := d.stateDir()
	if _, ok, err := feedback.Load(dir, "okta"); err != nil || !ok {
		t.Fatalf("no feedback record: ok %v, err %v", ok, err)
	}

	setFail(connector.Problemf(connector.CodeProviderError, "the provider is down"))
	code, _, stderr = runDepsAt(5, d, "--no-endpoint", "--yes", "--out", out)
	if code != 5 {
		t.Fatalf("second run exit %d, want 5, stderr %q", code, stderr)
	}
	status, last := readJSONReport(t, out).source(t, "okta")
	if status != "failed" || last != first {
		t.Fatalf("second run okta = %q, last_ok %q, want failed and %q", status, last, first)
	}
}

// ciRunRule is the rule a run prints after it detects CI. It is spelled out
// here so a change to it fails a test. It names --org as well as --only, as the
// run's --yes help does. Doctor keeps a rule of its own that names --only
// alone, because doctor has no --org.
const ciRunRule = "No prompts; a borrowed credential is used only for a source named with --only or --org."

// ciVariables are a variable for GitHub Actions, GitLab, Azure Pipelines,
// Bitbucket and Jenkins, and the generic CI one, each with a value as that
// system sets it.
var ciVariables = []struct{ name, value string }{
	{"GITHUB_ACTIONS", "true"},
	{"GITLAB_CI", "true"},
	{"TF_BUILD", "True"},
	{"BITBUCKET_BUILD_NUMBER", "42"},
	{"JENKINS_URL", "https://jenkins.corp.test/"},
	{"CI", "true"},
}

// TestDiscover_CIDetectedLine: a run in CI says so once, names the variable it
// saw and gives the rule doctor gives. It goes on stdout, where the run's other
// notes (the work-tree warning) go. The machine is described in data, so the
// variables of the real environment never reach the run.
func TestDiscover_CIDetectedLine(t *testing.T) {
	for _, c := range ciVariables {
		t.Run(c.name, func(t *testing.T) {
			reg, m, _ := oneSource(t)
			m.Vars[c.name] = c.value
			out := filepath.Join(t.TempDir(), "r")
			code, stdout, stderr := runDeps(testDeps(t, reg, m), "--no-endpoint", "--out", out)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			want := "CI detected (" + c.name + "). " + ciRunRule + "\n"
			if n := strings.Count(stdout, want); n != 1 {
				t.Errorf("stdout holds %q %d times, want once:\n%s", want, n, stdout)
			}
			if strings.Contains(stderr, "CI detected") {
				t.Errorf("the CI line went to stderr: %q", stderr)
			}
		})
	}
}

// TestDiscover_NoCIDetectedLineOutsideCI: --yes makes a run unattended, and a
// CI variable that is empty or off sets nothing. Neither is CI, so no line.
func TestDiscover_NoCIDetectedLineOutsideCI(t *testing.T) {
	cases := map[string]struct {
		vars map[string]string
		args []string
	}{
		"no variable":     {nil, nil},
		"yes alone":       {nil, []string{"--yes"}},
		"CI is false":     {map[string]string{"CI": "false"}, nil},
		"named but empty": {map[string]string{"GITLAB_CI": ""}, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			reg, m, _ := oneSource(t)
			maps.Copy(m.Vars, c.vars)
			out := filepath.Join(t.TempDir(), "r")
			args := append([]string{"--no-endpoint", "--out", out}, c.args...)
			code, stdout, stderr := runDeps(testDeps(t, reg, m), args...)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if strings.Contains(stdout, "CI detected") || strings.Contains(stderr, "CI detected") {
				t.Errorf("a run outside CI printed the CI line:\nstdout %q\nstderr %q", stdout, stderr)
			}
		})
	}
}

// TestDiscover_Interactive: the report says a person could be asked only for a
// run at a terminal, without --yes and outside CI.
func TestDiscover_Interactive(t *testing.T) {
	cases := map[string]struct {
		off  bool
		vars map[string]string
		args []string
		want bool
	}{
		"at a terminal": {want: true},
		"yes":           {args: []string{"--yes"}},
		"CI":            {vars: map[string]string{"CI": "true"}},
		"no terminal":   {off: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			reg, m, _ := oneSource(t)
			maps.Copy(m.Vars, c.vars)
			d := testDeps(t, reg, m)
			term := detecttest.NewTerminal(t)
			term.Off = c.off
			d.terminal = func(io.Writer) detect.Terminal { return term }
			out := filepath.Join(t.TempDir(), "r")
			code, _, stderr := runDeps(d, append([]string{"--no-endpoint", "--out", out}, c.args...)...)
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if got := readJSONReport(t, out).Run.Interactive; got != c.want {
				t.Errorf("run.interactive = %v, want %v", got, c.want)
			}
		})
	}
}

// TestDiscover_YesHelpStatesTheCIRule: the run's --yes help and its CI line
// give one rule, so neither can name --org without the other.
func TestDiscover_YesHelpStatesTheCIRule(t *testing.T) {
	_, stdout, _ := runDeps(emptyDeps(t), "--help")
	help := strings.ToLower(ciRunRule[:1]) + strings.TrimSuffix(ciRunRule[1:], ".")
	if !strings.Contains(stdout, help) {
		t.Errorf("the --yes help lacks %q:\n%s", help, stdout)
	}
}

func TestDiscover_StateLocked(t *testing.T) {
	d := emptyDeps(t)
	dir, _ := d.stateDir()
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDeps(d, "--no-endpoint", "--out", out)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr, "another run is using the state folder "+dir) {
		t.Fatalf("stderr = %q", stderr)
	}
	if exists(out) {
		t.Fatal("the report folder was made")
	}
}

func TestDiscover_DefaultRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("openai-agents\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, inTree := range []bool{true, false} {
		d := emptyDeps(t)
		d.inWorkTree = func(string) bool { return inTree }
		out := filepath.Join(t.TempDir(), "r")
		runDeps(d, "--no-endpoint", "--out", out)
		status, _ := readJSONReport(t, out).source(t, "code")
		if inTree && status == "skipped" {
			t.Errorf("in a work tree the code scan was skipped")
		}
		if !inTree && status != "skipped" {
			t.Errorf("outside a work tree the code scan was %q, want skipped", status)
		}
	}
}

// TestDiscover_OnlyAndSkipNameTheScans: --only and --skip take code and
// endpoint, the two scans that sources and doctor list, as well as connectors.
// Once --only names a scan, a scan it does not name does not run. A list with
// no scan in it limits connectors only, so the scans run as before. A scan
// that did not run is listed as skipped; one that ran is anything else (in
// tests the machine scan fails and the code scan has no Analyzer).
func TestDiscover_OnlyAndSkipNameTheScans(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("openai-agents\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	const ran, skipped, used = "ran", "skipped", "used"
	for _, c := range []struct {
		name               string
		args               []string
		code, machine, src string
	}{
		{"only code", []string{"--only", "code"}, ran, skipped, skipped},
		{"only endpoint", []string{"--only", "endpoint"}, skipped, ran, skipped},
		{"only code and okta", []string{"--only", "code,okta"}, ran, skipped, used},
		{"only a connector", []string{"--only", "okta"}, ran, ran, used},
		{"skip endpoint", []string{"--skip", "endpoint"}, ran, skipped, used},
		{"skip code", []string{"--skip", "code"}, skipped, ran, used},
	} {
		t.Run(c.name, func(t *testing.T) {
			reg, m, _ := oneSource(t)
			d := testDeps(t, reg, m)
			d.inWorkTree = func(string) bool { return true }
			out := filepath.Join(t.TempDir(), "r")
			code, _, stderr := runDeps(d, append([]string{"--yes", "--out", out}, c.args...)...)
			if code == 2 {
				t.Fatalf("exit 2: %s", stderr)
			}
			r := readJSONReport(t, out)
			for id, want := range map[string]string{"code": c.code, "endpoint": c.machine, "okta": c.src} {
				got, _ := r.source(t, id)
				if want == ran && got != skipped {
					continue
				}
				if got != want {
					t.Errorf("%s = %q, want %s", id, got, want)
				}
			}
		})
	}
}

// TestDiscover_UnknownSourceListsTheScans: a name that is no source still exits
// 2, and the known sources it lists include the two scans.
func TestDiscover_UnknownSourceListsTheScans(t *testing.T) {
	reg, m, _ := oneSource(t)
	code, _, stderr := runDeps(testDeps(t, reg, m), "--no-endpoint", "--only", "nope")
	if code != 2 || !strings.Contains(stderr, "there is no source with that name. Known sources: code, endpoint, okta") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

func TestDiscover_OrgsReachDetection(t *testing.T) {
	m := detecttest.Machine{GOOS: "linux", Home: "/h", Vars: map[string]string{"OTHER": "x"}}.Machine()
	_, ids, err := parseOrgs([]string{"github:acme", "github:beta", "github:acme"})
	if err != nil || len(ids) != 1 || ids[0] != "github" {
		t.Fatalf("ids = %v, err %v", ids, err)
	}
	orgs, _, _ := parseOrgs([]string{"github:acme", "github:beta"})
	got := withOrgs(m, orgs)
	if v, ok := got.Getenv(detect.VarName("github", repos.OrgsSetting)); !ok || v != "acme,beta" {
		t.Fatalf("orgs = %q, %v", v, ok)
	}
	if v, ok := got.Getenv("OTHER"); !ok || v != "x" {
		t.Fatalf("other = %q, %v", v, ok)
	}
	if _, ok := got.Getenv("MISSING"); ok {
		t.Fatal("a variable that is not set was found")
	}
}

func TestDiscover_DetectionStatuses(t *testing.T) {
	var p detect.Plan
	for _, s := range []string{
		detect.StatusReady, detect.StatusMissing, detect.StatusIncomplete, detect.StatusRefused,
		detect.StatusFailed, detect.StatusNotDetected, detect.StatusLeftOut, detect.StatusNotNamed,
		detect.StatusNoHosts, detect.StatusNotAllowed,
	} {
		p.Sources = append(p.Sources, detect.Source{ID: strings.ReplaceAll(s, " ", "-"), Status: s})
	}
	type want struct{ status, code string }
	wants := map[string]want{
		"missing":          {connector.StatusNotConnected, connector.CodeNotConnected},
		"incomplete":       {connector.StatusNotConnected, connector.CodeNotConnected},
		"refused":          {connector.StatusFailed, connector.CodeCredentialRefused},
		"detection-failed": {connector.StatusFailed, connector.CodeProviderError},
		"not-detected":     {"skipped", ""},
		"left-out":         {"skipped", ""},
		"not-named":        {"skipped", ""},
		"no-hosts":         {"skipped", ""},
		"not-allowed":      {connector.StatusNotConnected, connector.CodeNotConnected},
	}
	skips := planSkips(&p)
	if len(skips) != len(wants) {
		t.Fatalf("skips = %d, want %d", len(skips), len(wants))
	}
	for _, s := range skips {
		w, ok := wants[s.ID]
		if !ok {
			t.Fatalf("unexpected skip %q", s.ID)
		}
		gotCode := ""
		if s.Problem != nil {
			gotCode = s.Problem.Code
		}
		if s.Status != w.status || gotCode != w.code {
			t.Errorf("%s = %q/%q, want %q/%q", s.ID, s.Status, gotCode, w.status, w.code)
		}
	}
}

func TestDiscover_PushFailedExits6(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	t.Setenv(report.TokenVariable, strings.Repeat("a", 32))
	out := filepath.Join(t.TempDir(), "r")
	// Nothing listens on this port, and the stand-in sleep ends the retries.
	code, _, _ := runDeps(d, "--no-endpoint", "--yes", "--out", out, "--push", "http://127.0.0.1:1")
	if code != 6 {
		t.Fatalf("exit %d, want 6", code)
	}
	if !exists(filepath.Join(out, report.FileJSON)) {
		t.Fatal("the report was not kept")
	}
	// The HTML report says the push failed, never that nothing left.
	push, _ := pageData(t, out)["push"].(map[string]any)
	if push["to"] != "127.0.0.1:1" || push["outcome"] != report.PushFailed {
		t.Errorf("the page's push is %v, want 127.0.0.1:1 and failed", push)
	}
}

// gitTestRepo makes a git repo with one commit, or skips when git is missing.
func gitTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.py"), []byte("print(1)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"remote", "add", "origin", "https://github.com/acme/a.git"}, {"add", "-A"}, {"commit", "-q", "-m", "one"}} {
		cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@corp.test",
			"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@corp.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestGate_Flags(t *testing.T) {
	cases := map[string][]string{
		"base alone":            {"--base", "main"},
		"bad band":              {"--fail-on", "low"},
		"base with no repo":     {"--fail-on", "high", "--base", "main"},
		"base looks like flag":  {"--fail-on", "high", "--base=-x", "--repo", "."},
		"base holds a space":    {"--fail-on", "high", "--base", "a b", "--repo", "."},
		"base is empty":         {"--fail-on", "high", "--base", "", "--repo", "."},
		"base without fail-on":  {"--base", "main", "--repo", "."},
		"bad band with a base":  {"--fail-on", "critical", "--base", "main", "--repo", "."},
		"base option lookalike": {"--fail-on", "high", "--base=--upload-pack=x", "--repo", "."},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "r")
			code, _, _ := runDeps(emptyDeps(t), append(args, "--no-endpoint", "--out", out)...)
			if code != 2 {
				t.Fatalf("exit %d, want 2", code)
			}
			if exists(out) {
				t.Fatal("the report folder was made")
			}
		})
	}
}

func TestGate_MissingBase(t *testing.T) {
	repo := gitTestRepo(t)
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDeps(emptyDeps(t), "--no-endpoint", "--repo", repo,
		"--fail-on", "high", "--base", "origin/nope", "--out", out)
	if code != 2 {
		t.Fatalf("exit %d, want 2, stderr %q", code, stderr)
	}
	if !strings.Contains(stderr, "git fetch origin origin/nope") {
		t.Fatalf("stderr = %q", stderr)
	}
	if exists(out) {
		t.Fatal("the report folder was made")
	}
}

func TestGate_NoAgentMet(t *testing.T) {
	f := fakeSource("okta")
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		return &connector.Output{Read: 1}, nil
	}
	m := detecttest.Machine{GOOS: "linux", Home: t.TempDir(),
		Vars: map[string]string{detect.VarName("okta", "token"): "tok-" + t.Name()}}
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, stderr := runDeps(testDeps(t, registryOf(t, f), m),
		"--no-endpoint", "--yes", "--fail-on", "medium", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "Gate --fail-on medium: no agent met it.\n"+
		"Gate scores leave out the time an agent has gone without governance, so they can be lower than the report's.\n") {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestGate_BaseRunsWithoutAgents(t *testing.T) {
	repo := gitTestRepo(t)
	d := emptyDeps(t)
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, stderr := runDeps(d, "--no-endpoint", "--repo", repo, "--no-analyze",
		"--fail-on", "high", "--base", "main", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "no agent met it") {
		t.Fatalf("stdout = %q", stdout)
	}
}

// agentRepo makes a git repo that names an agent framework and has a remote.
func agentRepo(t *testing.T) string {
	t.Helper()
	dir := gitTestRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("openai-agents\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "two"}} {
		cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
			"GIT_AUTHOR_NAME=Dana", "GIT_AUTHOR_EMAIL=dana@corp.test",
			"GIT_COMMITTER_NAME=Dana", "GIT_COMMITTER_EMAIL=dana@corp.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestGate_BaseWithoutCodeScanExits5(t *testing.T) {
	repo := agentRepo(t)
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDeps(emptyDeps(t), "--no-endpoint", "--repo", repo, "--no-analyze",
		"--fail-on", "high", "--base", "HEAD~1", "--out", out)
	if code != 5 {
		t.Fatalf("exit %d, want 5, stderr %q", code, stderr)
	}
	want := "trustabl-discover: the code scan was not read in full, so the gate cannot pass; install the Analyzer and run without --no-analyze"
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q", stderr)
	}
}

// A repo named in a run without the code scan is not read, and the run says so.
func TestRun_RepoWithoutTheCodeScan(t *testing.T) {
	repo := agentRepo(t)
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"--only", "endpoint"}, true},
		{[]string{"--skip", "code"}, true},
		{[]string{"--no-endpoint"}, false},
	} {
		_, _, stderr := runDeps(emptyDeps(t), append(c.args, "--repo", repo, "--no-analyze", "--out", filepath.Join(t.TempDir(), "r"))...)
		if got := strings.Contains(stderr, noteRepoUnused); got != c.want {
			t.Errorf("%v: says that the repo was not read: %v\n%s", c.args, got, stderr)
		}
	}
}

// TestGate_BaseNeedsTheCodeScan: --base judges agents in code, so a run whose
// --only or --skip leaves the code scan out stops before anything is written
// and says why, even with a repo named.
func TestGate_BaseNeedsTheCodeScan(t *testing.T) {
	repo := agentRepo(t)
	for _, args := range [][]string{{"--only", "endpoint"}, {"--skip", "code"}} {
		out := filepath.Join(t.TempDir(), "r")
		code, _, stderr := runDeps(emptyDeps(t), append(args, "--repo", repo, "--no-analyze",
			"--fail-on", "high", "--base", "HEAD~1", "--out", out)...)
		if code != 2 || !strings.Contains(stderr, "--base needs the code scan, which --only or --skip leaves out") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
		}
		if exists(out) {
			t.Errorf("%v: the report folder was made", args)
		}
	}
}

func TestGate_NoBaseNoteWhenCodeNotRead(t *testing.T) {
	f := fakeSource("okta")
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		return &connector.Output{Read: 1}, nil
	}
	m := detecttest.Machine{GOOS: "linux", Home: t.TempDir(),
		Vars: map[string]string{detect.VarName("okta", "token"): "tok-" + t.Name()}}
	repo := agentRepo(t)
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDeps(testDeps(t, registryOf(t, f), m),
		"--no-endpoint", "--yes", "--repo", repo, "--no-analyze", "--fail-on", "high", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stderr, "note: the code scan was not read in full, so the gate did not judge agents in code") {
		t.Fatalf("stderr = %q", stderr)
	}
}

// A source with something to count and something to say: the counts go with the
// summary and into the page, and what it says goes to the terminal only, because it
// can name a file.
func TestDiscover_CountsAndNotesOfASource(t *testing.T) {
	f := connectortest.NewFake("files")
	f.Meta.Spec = connector.Spec{Settings: []connector.Field{{Name: "path", Required: true}}}
	f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
		return &connector.Output{Read: 3,
			Counts: []connector.Count{{What: "spans read", N: 3}, {What: "spans not recognized", N: 1}},
			Notes:  []string{"payroll-2026.zst: not read because compressed."},
		}, nil
	}
	m := machine()
	m.Vars = map[string]string{"TRUSTABL_FILES_PATH": "/var/traces"}
	out := filepath.Join(t.TempDir(), "r")
	code, stdout, stderr := runDeps(testDeps(t, registryOf(t, f), m), "--no-endpoint", "--out", out)
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, stdout, stderr)
	}
	if want := "\nRead by files: spans read 3, spans not recognized 1\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout %q", stdout)
	}
	if want := "note: files: payroll-2026.zst: not read because compressed.\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr %q", stderr)
	}
	for _, name := range []string{"report.json", "report.sarif", "report.html"} {
		raw, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "payroll") {
			t.Errorf("%s holds the note", name)
		}
		if counted := strings.Contains(string(raw), `"counts":[{"what":"spans read","n":3},{"what":"spans not recognized","n":1}]`); counted != (name == "report.html") {
			t.Errorf("%s holds the counts: %v", name, counted)
		}
	}
}

// A source that was tried and could not be read says why in its own words, since
// the summary and the report hold only a code. So does one that somebody set up and
// that has no host to read, though it was not tried.
func TestDiscover_SaysWhyASourceWasNotRead(t *testing.T) {
	for _, c := range []struct {
		name, ambient, code string
		needs               []string
		summary, note       string
	}{
		{"no identity", "acme identity chain", connector.CodeNotConnected, nil, "Sources not connected: acme", "note: acme is not connected: use a viewer role\n"},
		{"a setting it cannot use", "", connector.CodeNotConnected, nil, "Sources not connected: acme", "note: acme is not connected: use a viewer role\n"},
		{"a credential it refuses", "", connector.CodeCredentialRefused, nil, "Sources failed: acme (credential_refused)", "note: acme failed: use a viewer role\n"},
		{"no host to read", "", connector.CodeNotConnected, []string{connector.NeedHosts}, "Sources not connected: acme",
			"note: acme is not connected: no host to read: list hosts in TRUSTABL_ACME_HOSTS, or connect an identity, cloud or builder source\n"},
	} {
		f := connectortest.NewFake("acme")
		f.Meta.Needs = c.needs
		f.Meta.Spec = connector.Spec{
			Settings:    []connector.Field{{Name: "regions", Required: true}},
			Credentials: []connector.CredentialForm{{Name: "key", Fields: []connector.Field{{Name: "key"}}}},
			Ambient:     c.ambient,
		}
		f.SyncFunc = func(context.Context, connector.Input) (*connector.Output, error) {
			return nil, connector.Problemf(c.code, "use a viewer role")
		}
		m := machine()
		m.Vars = map[string]string{"TRUSTABL_ACME_REGIONS": "here"}
		if c.ambient == "" {
			m.Vars["TRUSTABL_ACME_KEY"] = planted()
		}
		code, stdout, stderr := runDeps(testDeps(t, registryOf(t, f), m), "--no-endpoint", "--out", filepath.Join(t.TempDir(), "r"))
		if !strings.Contains(stdout, c.summary) {
			t.Fatalf("%s: exit %d\n%s%s", c.name, code, stdout, stderr)
		}
		if !strings.Contains(stderr, c.note) || strings.Contains(stderr, "note: acme") != (c.note != "") {
			t.Errorf("%s: stderr %q", c.name, stderr)
		}
	}
}

// An organization of a host there is no login for is not read, and the run says what
// gives it one.
func TestDiscover_OrgWithNoCredential(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	_, stdout, stderr := runDeps(testDeps(t, reg, detecttest.Machine{GOOS: "linux"}), "--org", "gitlab:acme", "--no-endpoint", "--out", filepath.Join(t.TempDir(), "r"))
	if !strings.Contains(stdout, "\nSources not connected: gitlab\n") || !strings.Contains(stderr, "note: gitlab is not connected: set TRUSTABL_GITLAB_TOKEN (and TRUSTABL_GITLAB_URL for another server than https://gitlab.com)\n") {
		t.Errorf("stdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

// Who names a source that is not set up hears what it needs, for every source there is,
// also where the app of its vendor is installed. With none named the run stays quiet.
func TestDiscover_ANamedSourceSaysWhatItNeeds(t *testing.T) {
	reg, err := all.Registry()
	if err != nil {
		t.Fatal(err)
	}
	apps := detecttest.Machine{GOOS: "darwin", Apps: []string{"Slack", "Okta Verify", "Kolide"}}
	for i, id := range append(reg.IDs(), "slack", "okta", "onepassword") {
		m := detecttest.Machine{GOOS: "linux"}
		if i >= len(reg.IDs()) {
			m = apps
		}
		d := testDeps(t, reg, m)
		code, stdout, stderr := runDeps(d, "--only", id, "--no-endpoint", "--yes", "--out", filepath.Join(t.TempDir(), "r"))
		if code != ExitPartial || !strings.Contains(stdout, "\nSources not connected: "+id+"\n") {
			t.Errorf("%s: exit %d\n%s", id, code, stdout)
		}
		want := "TRUSTABL_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_"
		if id == openaifrontier.ID {
			want = "publishes no API"
		}
		if _, why, found := strings.Cut(stderr, "note: "+id+" is not connected: "); !found || !strings.Contains(why, want) || strings.Count(stderr, "note: ") != 1 {
			t.Errorf("%s: the run says %q", id, stderr)
		}
	}
	for _, m := range []detecttest.Machine{{GOOS: "linux"}, apps} {
		_, _, stderr := runDeps(testDeps(t, reg, m), "--no-endpoint", "--yes", "--out", filepath.Join(t.TempDir(), "r"))
		if strings.Contains(stderr, "note: ") {
			t.Errorf("with no source named the run says\n%s", stderr)
		}
	}
}

// damagedKeyring holds an item for every source, and none can be read.
const storedIsLocked = `what was stored for it is in the OS keychain, which is locked; to open it, run "security unlock-keychain"`

type damagedKeyring struct{ detect.Keyring }

func (damagedKeyring) Get(string) (detect.Item, error) { return detect.Item{}, detect.ErrItemDamaged }

// A source that somebody set up in part, stored a credential for or named is not
// tried, nor is one whose credential was refused when it was found, and the run
// says why all the same. A tool that is only installed gets no line.
func TestDiscover_SaysWhyASourceWasNotTried(t *testing.T) {
	found := func(code string) func(context.Context, connector.Env) (connector.Availability, error) {
		return func(context.Context, connector.Env) (connector.Availability, error) {
			av := connector.Availability{Detected: true, From: "acme CLI", Credential: map[string]string{"key": planted()}}
			if code == "" {
				return av, nil
			}
			return av, connector.Problemf(code, "no")
		}
	}
	at := func(url string) func(context.Context, connector.Env) (connector.Availability, error) {
		return func(ctx context.Context, env connector.Env) (connector.Availability, error) {
			av, err := found("")(ctx, env)
			av.Settings = map[string]string{"url": url}
			return av, err
		}
	}
	here := func(context.Context, connector.Env) (connector.Availability, error) {
		return connector.Availability{Detected: true}, nil
	}
	const whatItNeeds = "note: acme is not connected: set TRUSTABL_ACME_URL and TRUSTABL_ACME_KEY\n"
	for _, c := range []struct {
		name          string
		vars          map[string]string
		keyring       detect.Keyring
		detect        func(context.Context, connector.Env) (connector.Availability, error)
		args          []string
		summary, note string
	}{
		{"an address over plain http", map[string]string{"TRUSTABL_ACME_URL": "http://acme.corp.test", "TRUSTABL_ACME_KEY": planted()}, nil, nil, nil,
			"Sources not connected: acme\n", "note: acme is not connected: TRUSTABL_ACME_URL must start with https://, because a credential is never sent over plain http\n"},
		{"a setting that is missing", map[string]string{"TRUSTABL_ACME_KEY": planted()}, nil, nil, nil,
			"Sources not connected: acme\n", "note: acme is not connected: set TRUSTABL_ACME_URL\n"},
		{"a credential that is missing", map[string]string{"TRUSTABL_ACME_URL": "https://acme.corp.test"}, nil, nil, nil,
			"Sources not connected: acme\n", "note: acme is not connected: set TRUSTABL_ACME_KEY\n"},
		{"a credential that is missing for a tool that is here", map[string]string{"TRUSTABL_ACME_URL": "https://acme.corp.test"}, nil, here, nil,
			"Sources not connected: acme\n", "note: acme is not connected: set TRUSTABL_ACME_KEY\n"},
		{"a credential that is missing, and a login for another address", map[string]string{"TRUSTABL_ACME_URL": "https://acme.corp.test"}, nil, at("https://other.corp.test"), nil,
			"Sources not connected: acme\n", "note: acme is not connected: the credential found on this machine was given for another url; set TRUSTABL_ACME_KEY\n"},
		{"a credential, and a login over plain http", map[string]string{"TRUSTABL_ACME_KEY": planted()}, nil, at("http://acme.corp.test"), nil,
			"Sources not connected: acme\n", "note: acme is not connected: the url found on this machine must start with https://, because a credential is never sent over plain http\n"},
		{"a tool that is only here", nil, nil, here, nil, "Sources not connected: acme\n", ""},
		{"a stored credential that cannot be read", nil, damagedKeyring{detecttest.MockKeyring(t)}, nil, nil,
			"Sources skipped: ", "note: acme is not connected: the stored credential cannot be read; run \"trustabl-discover connect acme\" again\n"},
		{"a stored credential in a locked keychain", nil, detecttest.LockedKeyring("acme"), nil, nil,
			"Sources skipped: ", "note: acme is not connected: " + storedIsLocked + "\n"},
		{"a stored credential in a locked keychain, and a login here", nil, detecttest.LockedKeyring("acme"), at("https://acme.corp.test"), nil,
			"", "note: acme: " + storedIsLocked + "\n"},
		{"the same with --yes, which borrows nothing by itself", nil, detecttest.LockedKeyring("acme"), at("https://acme.corp.test"), []string{"--yes"},
			"", "note: acme is not connected: " + storedIsLocked + "; a borrowed credential runs under --yes or in CI only for a source named with --only\n"},
		{"the same with the variables set", map[string]string{"TRUSTABL_ACME_URL": "https://acme.corp.test", "TRUSTABL_ACME_KEY": planted()}, detecttest.LockedKeyring("acme"), nil, nil, "", ""},
		{"a locked keychain that holds nothing for it", nil, detecttest.LockedKeyring(), nil, nil, "Sources skipped: ", ""},
		{"a found credential that was refused", nil, nil, found(connector.CodeCredentialRefused), nil,
			"Sources failed: acme (credential_refused)\n", "note: acme failed: the credential found for this source was refused\n"},
		{"a detection that failed", nil, nil, found(connector.CodeUnreachable), nil,
			"Sources failed: acme (provider_error)\n", "note: acme failed: detection failed (unreachable)\n"},
		{"a found credential, named", nil, nil, found(""), []string{"--only", "acme"},
			"Sources not connected: acme\n", "note: acme is not connected: set TRUSTABL_ACME_URL\n"},
		{"a found credential, not named", nil, nil, found(""), nil, "Sources not connected: acme\n", ""},
		{"nothing here", nil, nil, nil, nil, "Sources skipped: ", ""},
		{"nothing here, named", nil, nil, nil, []string{"--only", "acme"}, "Sources not connected: acme\n", whatItNeeds},
		{"a tool that is only here, named", nil, nil, here, []string{"--only", "acme"}, "Sources not connected: acme\n", whatItNeeds},
		{"a locked keychain that holds nothing for it, named", nil, detecttest.LockedKeyring(), nil, []string{"--only", "acme"},
			"Sources not connected: acme\n", whatItNeeds},
		{"a stored credential that cannot be read, named", nil, damagedKeyring{detecttest.MockKeyring(t)}, nil, []string{"--only", "acme"},
			"Sources not connected: acme\n", "note: acme is not connected: the stored credential cannot be read; run \"trustabl-discover connect acme\" again\n"},
		{"a detection that failed, named", nil, nil, found(connector.CodeUnreachable), []string{"--only", "acme"},
			"Sources failed: acme (provider_error)\n", "note: acme failed: detection failed (unreachable)\n"},
	} {
		f := connectortest.NewFake("acme")
		f.Meta.Spec = connector.Spec{
			Settings:        []connector.Field{{Name: "url", Required: true}},
			Credentials:     []connector.CredentialForm{{Name: "key", Fields: []connector.Field{{Name: "key", Required: true}}}},
			AddressSettings: []string{"url"},
		}
		f.DetectFunc = c.detect
		m := machine()
		m.Vars = c.vars
		d := testDeps(t, registryOf(t, f), m)
		if c.keyring != nil {
			d.keyring = func(bool) detect.Keyring { return c.keyring }
		}
		code, stdout, stderr := runDeps(d, append(c.args, "--no-endpoint", "--out", filepath.Join(t.TempDir(), "r"))...)
		if !strings.Contains(stdout, c.summary) {
			t.Fatalf("%s: exit %d\n%s%s", c.name, code, stdout, stderr)
		}
		if !strings.Contains(stderr, c.note) || strings.Contains(stderr, "note: acme") != (c.note != "") {
			t.Errorf("%s: stderr %q", c.name, stderr)
		}
	}
}
