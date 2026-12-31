package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// codeFixture makes a git repo with an origin, a CODEOWNERS file and a
// pyproject.toml that names openai-agents. It skips when git is missing.
func codeFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	files := map[string]string{
		"pyproject.toml": "[project]\nname = \"demo\"\ndependencies = [\"openai-agents\"]\n",
		"CODEOWNERS":     "* dana@corp.test\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	for _, args := range [][]string{
		{"init", "-q"},
		{"remote", "add", "origin", "https://github.com/acme/agents.git"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

func parseCodeReport(t *testing.T, out string) *schema.Report {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	d, _ := time.Parse("2006-01-02", b.Version)
	r, refusals := schema.ParseReport([]byte(out), d.AddDate(0, 0, 3))
	if len(refusals) != 0 || r == nil {
		t.Fatalf("report refused: %+v\n%s", refusals, out)
	}
	return r
}

func codeGaps(r *schema.Report) []string {
	for _, s := range r.Sources {
		if s.ID == "code" {
			return s.Gaps
		}
	}
	return nil
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestCode_NoAnalyze(t *testing.T) {
	dir := codeFixture(t)
	code, out, errOut := runCLI("code", "--repo", dir, "--no-analyze")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	r := parseCodeReport(t, out)
	leads := 0
	for _, o := range r.Observations {
		switch o.Kind {
		case schema.KindLead:
			leads++
		case schema.KindAgent:
			t.Errorf("unexpected agent observation %q", o.Name)
		}
	}
	if leads != 1 {
		t.Errorf("got %d leads, want 1", leads)
	}
	if g := codeGaps(r); !hasString(g, "analyzer_skipped") {
		t.Errorf("code gaps %v lack analyzer_skipped", g)
	}
	if !strings.Contains(errOut, "Analyzer") || !strings.Contains(errOut, "--no-analyze") {
		t.Errorf("stderr does not name the Analyzer and --no-analyze: %q", errOut)
	}
}

func TestCode_AnalyzerNotInstalled(t *testing.T) {
	dir := codeFixture(t)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	if tp, err := exec.LookPath("trustabl"); err == nil && filepath.Dir(tp) == filepath.Dir(gitPath) {
		t.Skip("trustabl is installed in the same folder as git, so it cannot be hidden from the PATH")
	}
	t.Setenv("PATH", t.TempDir()+string(os.PathListSeparator)+filepath.Dir(gitPath))
	code, out, errOut := runCLI("code", "--repo", dir)
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	r := parseCodeReport(t, out)
	if g := codeGaps(r); !hasString(g, "analyzer_not_installed") {
		t.Errorf("code gaps %v lack analyzer_not_installed", g)
	}
	if !strings.Contains(errOut, "Install it") {
		t.Errorf("stderr does not recommend installing the Analyzer: %q", errOut)
	}
}

func TestCode_BadRepo(t *testing.T) {
	code, out, errOut := runCLI("code", "--repo", filepath.Join(t.TempDir(), "missing"))
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if out != "" {
		t.Errorf("stdout not empty: %q", out)
	}
	if !strings.HasPrefix(errOut, "trustabl-discover:") {
		t.Errorf("stderr %q lacks the prefix", errOut)
	}
}

func TestCode_NoRemoteNote(t *testing.T) {
	root := t.TempDir()
	for d := filepath.Dir(root); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			t.Skip("a parent of the temp folder holds .git, so it is not a plain folder")
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	body := "[project]\nname = \"demo\"\ndependencies = [\"openai-agents\"]\n"
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	exit, out, errOut := runCLI("code", "--repo", root, "--no-analyze")
	if exit != 0 {
		t.Fatalf("exit %d, stderr %q", exit, errOut)
	}
	parseCodeReport(t, out)
	if strings.Count(errOut, noteNoRemote) != 1 {
		t.Errorf("stderr lacks the no-remote note exactly once: %q", errOut)
	}
}

func TestStderrNotes(t *testing.T) {
	repo := func(analyzer string, gaps ...string) code.RepoResult {
		return code.RepoResult{Analyzer: analyzer, Gaps: gaps}
	}
	without := func(gap string) code.RepoResult {
		return code.RepoResult{Analyzer: code.AnalyzerUnavailable, Candidate: &code.Candidate{}, Gaps: []string{gap}}
	}
	cases := []struct {
		name string
		res  *code.Result
		want []string
	}{
		{"none", &code.Result{Repos: []code.RepoResult{repo(code.AnalyzerOK)}}, nil},
		{"one in tests", &code.Result{Repos: []code.RepoResult{{InTests: 1}}}, []string{fmt.Sprintf(noteInTests, "1 agent in a test file was")}},
		{"more in tests", &code.Result{Repos: []code.RepoResult{{InTests: 2}, {}, {InTests: 77}}}, []string{fmt.Sprintf(noteInTests, "79 agents in test files were")}},
		{"no Analyzer", &code.Result{Repos: []code.RepoResult{without(code.GapAnalyzerNotInstalled), without(code.GapAnalyzerNotInstalled)}}, []string{noteMissing}},
		{"an old Analyzer", &code.Result{Repos: []code.RepoResult{without(code.GapAnalyzerTooOld)}}, []string{noteTooOld}},
		{"an Analyzer without a version", &code.Result{Repos: []code.RepoResult{without(code.GapAnalyzerVersionUnknown)}}, []string{noteNoVersion}},
		{"rules not cached once", &code.Result{Repos: []code.RepoResult{
			repo(code.AnalyzerFailed, code.GapAnalyzerRulesNotCached),
			repo(code.AnalyzerFailed, code.GapAnalyzerRulesNotCached)}}, []string{noteNoRuleCache}},
		{"wrong binary", &code.Result{Repos: []code.RepoResult{
			repo(code.AnalyzerFailed, code.GapAnalyzerWrongBinary)}}, []string{noteWrongBinary}},
		{"rules skipped once", &code.Result{Repos: []code.RepoResult{
			repo(code.AnalyzerOK, code.GapAnalyzerRulesSkipped),
			repo(code.AnalyzerOK, code.GapAnalyzerRulesSkipped)}}, []string{noteRulesSkipped}},
		{"all, in order", &code.Result{Repos: []code.RepoResult{
			repo(code.AnalyzerFailed, code.GapRepoNoRemote, code.GapAnalyzerWrongBinary),
			repo(code.AnalyzerOK, code.GapAnalyzerRulesSkipped),
			repo(code.AnalyzerFailed, code.GapAnalyzerRulesNotCached)}},
			[]string{noteNoRuleCache, noteRulesSkipped, noteWrongBinary, noteNoRemote}},
	}
	for _, c := range cases {
		if got := stderrNotes(c.res, false); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	// Whoever switched the Analyzer off may well have it.
	off := &code.Result{Repos: []code.RepoResult{{Analyzer: code.AnalyzerSkipped, Candidate: &code.Candidate{}}}}
	if got := stderrNotes(off, true); len(got) != 1 || strings.Contains(got[0], "nstall") || !strings.Contains(got[0], "Run again without it") {
		t.Errorf("--no-analyze: got %v", got)
	}
}
