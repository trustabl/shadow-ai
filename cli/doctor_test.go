package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/detect"
	"github.com/trustabl/shadow-ai/detect/detecttest"
	"github.com/trustabl/shadow-ai/report"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/signatures"
	"github.com/trustabl/shadow-ai/state"
)

// doctorDeps is a machine that has all that Discover needs, with a person in its home
// folder. A doctor that looks at a source, or asks anybody anything, fails the test.
func doctorDeps(t *testing.T, goos string) (deps, string) {
	t.Helper()
	home := t.TempDir()
	t.Chdir(home)
	// The folder as the system names it: a Mac's temporary folder is behind a link.
	home, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	d := testDeps(t, nil, detecttest.Machine{GOOS: goos, Home: home, Vars: map[string]string{"TERM_PROGRAM": "Apple_Terminal"}})
	d.registry = func() (*connector.Registry, error) {
		t.Error("doctor looked at the sources")
		return nil, errors.New("no sources")
	}
	d.client = nil
	return d, home
}

// TestDoctor_Screen is the approved screen, word for word.
func TestDoctor_Screen(t *testing.T) {
	old := version
	version = "1.0.0"
	t.Cleanup(func() { version = old })
	d, home := doctorDeps(t, "darwin")
	dir := filepath.Join(home, "Library", "Application Support", "trustabl-discover")
	d.stateDir = func() (string, error) { return dir, nil }
	d.checkAnalyzer = func(context.Context, string) (string, string) { return "", code.GapAnalyzerNotInstalled }
	d.browsersKept = func(string) ([]string, bool) { return []string{"Chrome", "Edge", "Brave"}, true }
	want := `Trustabl Discover 1.0.0

CHECK              RESULT   DETAIL
detection data     ok       2026-12-31, 12 days old
state folder       ok       ~/Library/Application Support/trustabl-discover
report folder      ok       ~/trustabl-discover-report
keychain           ok       open
git                ok       2.51.0
Trustabl Analyzer  missing  repos with agents are listed, but not the agents in them
Full Disk Access   off      macOS keeps the folders of Chrome, Edge and Brave from the scan

Trustabl Analyzer: install it from https://github.com/trustabl/agent-reliability-analyzer
Full Disk Access: turn on Terminal under System Settings, Privacy & Security, Full Disk Access.

Discover runs without these two, and its report says what it could not check.
To check your logins: discover connections
`
	want = strings.NewReplacer("~/Library/Application Support/trustabl-discover", "~"+filepath.FromSlash("/Library/Application Support/trustabl-discover"),
		"~/trustabl", "~"+filepath.FromSlash("/trustabl"), "2026-12-31", builtInDate(t)).Replace(want)
	code, out, errOut := runDepsAt(12, d, "doctor")
	if code != 0 || out != want || errOut != "" {
		t.Errorf("exit %d\n%s%s\nwant\n%s", code, errOut, out, want)
	}
	// It checks, and leaves the making to a run.
	if left, err := os.ReadDir(home); err != nil || len(left) != 0 {
		t.Errorf("it left %v in the home folder, %v", left, err)
	}
}

// builtInDate is the date of the detection data in this build.
func builtInDate(t *testing.T) string {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return b.Version
}

func TestDoctor_AllWell(t *testing.T) {
	for goos, last := range map[string]string{"linux": "Trustabl Analyzer  ok      0.1.24\n", "darwin": "Full Disk Access   ok      on\n"} {
		d, _ := doctorDeps(t, goos)
		code, out, errOut := runDeps(d, "doctor")
		if code != 0 || errOut != "" || !strings.HasSuffix(out, last+"\nTo check your logins: discover connections\n") {
			t.Errorf("%s: exit %d\n%s%s", goos, code, errOut, out)
		}
	}
	// A Mac with no browser shows nothing of that access.
	d, _ := doctorDeps(t, "darwin")
	d.browsersKept = func(string) ([]string, bool) { return nil, false }
	if _, out, _ := runDeps(d, "doctor"); strings.Contains(out, "Full Disk Access") {
		t.Errorf("no browser:\n%s", out)
	}
}

// What it says of each thing that is not as it should be, and that a run still works.
func TestDoctor_WhatToDo(t *testing.T) {
	const (
		without  = "Discover runs without it, and its report says what it could not check."
		still    = "Discover still runs."
		notAgent = "repos with agents are listed, but not the agents in them"
		noHosts  = "so repos on a code host are not read"
	)
	git := func(g repos.Git) func(*deps) {
		return func(d *deps) { d.findGit = func(context.Context) repos.Git { return g } }
	}
	analyzer := func(version, gap string) func(*deps) {
		return func(d *deps) {
			d.checkAnalyzer = func(context.Context, string) (string, string) { return version, gap }
		}
	}
	keychain := func(kr func() detect.Keyring) func(*deps) {
		return func(d *deps) {
			k := kr()
			d.keyring = func(bool) detect.Keyring { return k }
		}
	}
	for _, c := range []struct {
		name, what, result, detail, fix, last string
		set                                   func(*deps)
	}{
		{"no git", "git", "missing", "the agents in code are not listed", "install it from https://git-scm.com/downloads", without, git(repos.Git{})},
		{"an old git", "git", "old", "2.25.1, " + noHosts, "update it to 2.32 or later.", without, git(repos.Git{Found: true, Version: "2.25.1", TooOld: true})},
		{"a git that says nothing", "git", "failed", "it did not tell its version, " + noHosts, `run "git --version" to see why.`, without, git(repos.Git{Found: true})},
		{"an old Analyzer", "Trustabl Analyzer", "old", notAgent, "this is 0.1.12. Update it to 0.1.13 or later, from " + analyzerPage, without, analyzer("0.1.12", code.GapAnalyzerTooOld)},
		{"a trustabl with no version", "Trustabl Analyzer", "failed", notAgent, "the trustabl program on PATH did not tell its version. Check that it is the open-source Analyzer, from " + analyzerPage, without, analyzer("", code.GapAnalyzerVersionUnknown)},
		{"the company's trustabl", "Trustabl Analyzer", "failed", notAgent, "the trustabl program on PATH is not the open-source Analyzer. That one is at " + analyzerPage, without, analyzer("1.4.0", code.GapAnalyzerWrongBinary)},
		{"no rules", "Trustabl Analyzer", "no rules", notAgent, "get its rules once: trustabl rules pull", without, analyzer("0.1.24", code.GapAnalyzerRulesNotCached)},
		{"rules past their date", "Trustabl Analyzer", "old", "0.1.24, with rules that are past their date", "get the current rules: trustabl rules pull", still, analyzer("0.1.24", code.GapAnalyzerRulesStale)},
		{"an Analyzer older than its rules", "Trustabl Analyzer", "old", "0.1.13, older than its rules, so some of them do not run", "update it, from " + analyzerPage, still, analyzer("0.1.13", code.GapAnalyzerRulesSkipped)},
		{"an Analyzer that fails", "Trustabl Analyzer", "failed", notAgent, `it could not read an empty folder. Run "trustabl scan ." in one to see why.`, without, analyzer("0.1.24", code.GapAnalyzerFailed)},
		{"no keychain", "keychain", "missing", "credentials come from environment variables only", "the OS keychain refused the request.", without,
			keychain(func() detect.Keyring { return detecttest.BrokenKeyring(t, errors.New("no bus")) })},
		{"a locked keychain", "keychain", "locked", "credentials come from environment variables only", "it is locked.", without,
			keychain(func() detect.Keyring { return detecttest.LockedKeyring("okta") })},
	} {
		d, _ := doctorDeps(t, "linux")
		c.set(&d)
		code, out, _ := runDeps(d, "doctor")
		if got := checkRow(out, c.what); len(got) != 2 || got[0] != c.result || got[1] != c.detail {
			t.Errorf("%s: the row is %q, want %q and %q", c.name, got, c.result, c.detail)
		}
		if code != 0 || !strings.HasSuffix(out, "\n\n"+c.what+": "+c.fix+"\n\n"+c.last+"\nTo check your logins: discover connections\n") {
			t.Errorf("%s: exit %d\n%s", c.name, code, out)
		}
	}

	d, _ := doctorDeps(t, "linux")
	code, out, _ := runDepsAt(200, d, "doctor")
	if got := checkRow(out, "detection data"); code != 0 || got[0] != "old" || !strings.HasSuffix(got[1], ", 200 days old") ||
		!strings.Contains(out, "\ndetection data: update Discover, or pass --signatures with a newer bundle.\n\n"+still+"\n") {
		t.Errorf("old data: exit %d\n%s", code, out)
	}

	// The app to turn on is named only where it says which one it is.
	for app, want := range map[string]string{"iTerm.app": "turn on iTerm under", "vscode": "turn on the app that you run Discover in under", "": "turn on the app that you run Discover in under"} {
		d, home := doctorDeps(t, "darwin")
		d.machine = func() detect.Machine {
			return detecttest.Machine{GOOS: "darwin", Home: home, Vars: map[string]string{"TERM_PROGRAM": app}}.Machine()
		}
		d.browsersKept = func(string) ([]string, bool) { return []string{"Chrome"}, true }
		if _, out, _ := runDeps(d, "doctor"); !strings.Contains(out, "keeps the folders of Chrome from the scan\n") || !strings.Contains(out, want) {
			t.Errorf("in %q:\n%s", app, out)
		}
	}
}

// checkRow is the result and the detail of one check.
func checkRow(out, what string) []string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, what+"  ") {
			return regexp.MustCompile(` {2,}`).Split(strings.TrimSpace(line), -1)[1:]
		}
	}
	return []string{"", ""}
}

// It ends with 2 for what stops every run, and says what to do about it.
func TestDoctor_ARunCannotWork(t *testing.T) {
	for _, c := range []struct {
		name, what, result, says string
		set                      func(t *testing.T, d *deps, home string) []string
	}{
		{"another run", "state folder", "in use", "another run is using the state folder", func(t *testing.T, d *deps, home string) []string {
			dir := filepath.Join(home, "state")
			st, err := state.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			return []string{"--state-dir", dir}
		}},
		{"a damaged state", "state folder", "failed", "state.json", func(t *testing.T, d *deps, home string) []string {
			if err := os.WriteFile(filepath.Join(home, "state.json"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			return []string{"--state-dir", home}
		}},
		{"a damaged history", "state folder", "failed", "Delete that file, or run once with --no-compare", func(t *testing.T, d *deps, home string) []string {
			if err := os.WriteFile(filepath.Join(home, state.SeenName), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			return []string{"--state-dir", home}
		}},
		{"a file in the way of the state", "state folder", "failed", "--state-dir", func(t *testing.T, d *deps, home string) []string {
			return []string{"--state-dir", filepath.Join(aFile(t, home, "taken"), "state")}
		}},
		{"a file in the way of the report", "report folder", "failed", "is not a folder. Start the run in another folder, or pass it --out with one.",
			func(t *testing.T, d *deps, home string) []string {
				aFile(t, home, report.DefaultDir)
				return nil
			}},
		{"detection data that is no such file", "detection data", "failed", "none.json", func(t *testing.T, d *deps, home string) []string {
			return []string{"--signatures", filepath.Join(home, "none.json")}
		}},
	} {
		d, home := doctorDeps(t, "linux")
		code, out, errOut := runDeps(d, append([]string{"doctor"}, c.set(t, &d, home)...)...)
		fix := ""
		if _, rest, ok := strings.Cut(out, "\n"+c.what+": "); ok {
			fix, _, _ = strings.Cut(rest, "\n")
		}
		if got := checkRow(out, c.what); code != ExitError || errOut != "" || got[0] != c.result || !strings.Contains(fix, c.says) || strings.Contains(fix, "..") {
			t.Errorf("%s: exit %d, says %q\n%s%s", c.name, code, fix, errOut, out)
		}
		if !strings.HasSuffix(out, "\nA run cannot work until this is fixed.\nTo check your logins: discover connections\n") {
			t.Errorf("%s: no word that a run cannot work:\n%s", c.name, out)
		}
	}
}

func aFile(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDoctor_RejectsArgumentWithoutEchoingIt(t *testing.T) {
	d, _ := doctorDeps(t, "linux")
	code, out, errOut := runDeps(d, "doctor", planted())
	if code != 2 || !strings.Contains(errOut, "doctor takes no arguments") || strings.Contains(out+errOut, planted()) {
		t.Errorf("exit %d: %s%s", code, out, errOut)
	}
}
