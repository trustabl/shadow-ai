package code

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocateAnalyzer_NotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, gap := locateAnalyzer(context.Background(), "", time.Minute)
	if gap != GapAnalyzerNotInstalled {
		t.Fatalf("gap = %q", gap)
	}
}

func TestLocateAnalyzer_Versions(t *testing.T) {
	cases := []struct {
		out, version, gap string
	}{
		{"Trustabl 0.1.17\ncommit: 1\nbuilt: 2\n", "0.1.17", ""},
		{"Trustabl v0.1.13\n", "0.1.13", ""},
		{"Trustabl dev\n", "dev", ""},
		{"Trustabl 0.1.12\n", "", GapAnalyzerTooOld},
		{"hello\n", "", GapAnalyzerVersionUnknown},
	}
	for _, c := range cases {
		exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_VERSION": c.out})
		a, gap := locateAnalyzer(context.Background(), exe, time.Minute)
		if gap != c.gap {
			t.Errorf("%q: gap = %q, want %q", c.out, gap, c.gap)
			continue
		}
		if gap == "" && a.version != c.version {
			t.Errorf("%q: version = %q, want %q", c.out, a.version, c.version)
		}
	}
}

// CheckAnalyzer tells what a scan would meet, and has the Analyzer read an empty folder
// offline to find out.
func TestCheckAnalyzer(t *testing.T) {
	if version, gap := CheckAnalyzer(context.Background(), filepath.Join(t.TempDir(), "none")); version != "" || gap != GapAnalyzerNotInstalled {
		t.Errorf("none: %q, %q", version, gap)
	}
	for _, c := range []struct {
		name, version, json, stderr, exit string
		want                              string
		gap                               string
	}{
		{"works", "Trustabl 0.1.24\n", `{"agents":null}`, "", "0", "0.1.24", ""},
		{"too old", "Trustabl 0.1.12\n", `{"agents":null}`, "", "0", "0.1.12", GapAnalyzerTooOld},
		{"another program", "hello\n", "", "", "0", "", GapAnalyzerVersionUnknown},
		{"no rules", "Trustabl 0.1.24\n", "", "No usable rules found: none cached locally and none could be fetched.\n", "2", "0.1.24", GapAnalyzerRulesNotCached},
		{"the company's Analyzer", "Trustabl 1.4.0\n", "", "a valid license is needed\n", "2", "1.4.0", GapAnalyzerWrongBinary},
		{"rules past their date", "Trustabl 0.1.24\n", `{"rules_stale":true,"rules_skipped":["ADK-012"]}`, "", "0", "0.1.24", GapAnalyzerRulesStale},
		{"older than its rules", "Trustabl 0.1.13\n", `{"rules_skipped":["ADK-012"]}`, "", "0", "0.1.13", GapAnalyzerRulesSkipped},
		{"no JSON", "Trustabl 0.1.24\n", "hello", "", "0", "0.1.24", GapAnalyzerBadOutput},
	} {
		dir := t.TempDir()
		out, log := filepath.Join(dir, "out.json"), filepath.Join(dir, "calls.log")
		if err := os.WriteFile(out, []byte(c.json), 0o600); err != nil {
			t.Fatal(err)
		}
		exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_VERSION": c.version, "CODE_FAKE_STDOUT_FILE": out,
			"CODE_FAKE_STDERR": c.stderr, "CODE_FAKE_EXIT": c.exit, "CODE_FAKE_LOG": log})
		if version, gap := CheckAnalyzer(context.Background(), exe); version != c.want || gap != c.gap {
			t.Errorf("%s: %q, %q, want %q, %q", c.name, version, gap, c.want, c.gap)
		}
		calls, _ := os.ReadFile(log)
		if scans := strings.Count(string(calls), "scan"); scans > 0 && strings.Count(string(calls), "--no-rules-update") != scans {
			t.Errorf("%s: a scan may fetch rules:\n%s", c.name, calls)
		}
	}
}

func fixture(t *testing.T) (string, []byte) {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "analyzer", "scan.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return p, b
}

func TestAnalyzerScan_ArgsEnvAndStdin(t *testing.T) {
	fx, _ := fixture(t)
	logf := filepath.Join(t.TempDir(), "calls.log")
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_LOG": logf, "CODE_FAKE_STDOUT_FILE": fx})
	repo := t.TempDir()
	a, gap := locateAnalyzer(context.Background(), exe, time.Minute)
	if gap != "" {
		t.Fatal(gap)
	}
	if _, gap := a.scan(context.Background(), repo); gap != "" {
		t.Fatalf("gap = %q", gap)
	}
	raw, err := os.ReadFile(logf)
	if err != nil {
		t.Fatal(err)
	}
	want := "scan|--format|json|--no-rules-update|" + repo + "|CI=1|TRUSTABL_TELEMETRY=disabled|stdin=0"
	found := false
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if l == want {
			found = true
		}
		for _, w := range strings.Split(l, "|") {
			if w == "rules" || w == "pull" {
				t.Errorf("logged call names %q: %s", w, l)
			}
		}
	}
	if !found {
		t.Fatalf("no scan line %q in:\n%s", want, raw)
	}
}

func TestAnalyzerEnv_HasNoPseudonymKey(t *testing.T) {
	const key = "a-key-that-somebody-chose-0123456789"
	t.Setenv("TRUSTABL_PSEUDONYM_KEY", key)
	t.Setenv("ANALYZER_ENV_TEST", "kept")
	env := strings.Join(analyzerEnv(), "\n")
	if strings.Contains(strings.ToUpper(env), "TRUSTABL_PSEUDONYM_KEY") || strings.Contains(env, key) || !strings.Contains(env, "ANALYZER_ENV_TEST=kept") {
		t.Error("the Analyzer gets the key of the stand-ins, or not the rest of the environment")
	}
}

func TestAnalyzerScan_Exits(t *testing.T) {
	fx, fxBytes := fixture(t)
	bad := filepath.Join(t.TempDir(), "bad.txt")
	if err := os.WriteFile(bad, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		env    map[string]string
		gap    string
		stdout bool
	}{
		{"exit0", map[string]string{"CODE_FAKE_STDOUT_FILE": fx}, "", true},
		{"exit1", map[string]string{"CODE_FAKE_STDOUT_FILE": fx, "CODE_FAKE_EXIT": "1"}, "", true},
		{"rules not cached", map[string]string{"CODE_FAKE_EXIT": "2", "CODE_FAKE_STDERR": "No usable rules found: none cached locally and none could be fetched."}, GapAnalyzerRulesNotCached, false},
		{"wrong binary", map[string]string{"CODE_FAKE_EXIT": "2", "CODE_FAKE_STDERR": "this program requires a valid license to run `scan`"}, GapAnalyzerWrongBinary, false},
		{"exit2 other", map[string]string{"CODE_FAKE_EXIT": "2", "CODE_FAKE_STDERR": "boom"}, GapAnalyzerFailed, false},
		{"exit3", map[string]string{"CODE_FAKE_EXIT": "3"}, GapAnalyzerFailed, false},
		{"not json", map[string]string{"CODE_FAKE_STDOUT_FILE": bad}, GapAnalyzerBadOutput, false},
		{"empty", map[string]string{}, GapAnalyzerBadOutput, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			exe := fakeAnalyzer(t, c.env)
			a := analyzer{path: exe, version: "0.1.17", timeout: time.Minute}
			out, gap := a.scan(context.Background(), t.TempDir())
			if gap != c.gap {
				t.Fatalf("gap = %q, want %q", gap, c.gap)
			}
			if c.stdout && !bytes.Equal(out, fxBytes) {
				t.Fatal("stdout differs from the fixture")
			}
			if !c.stdout && out != nil {
				t.Fatal("stdout returned on a gap")
			}
		})
	}
}

func TestAnalyzerScan_Timeout(t *testing.T) {
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_SLEEP": "10s"})
	a := analyzer{path: exe, version: "0.1.17", timeout: 300 * time.Millisecond}
	start := time.Now()
	_, gap := a.scan(context.Background(), t.TempDir())
	if gap != GapAnalyzerTimeout {
		t.Fatalf("gap = %q", gap)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestAnalyzerScan_OutputCap(t *testing.T) {
	fx, _ := fixture(t)
	old := maxAnalyzerOutput
	maxAnalyzerOutput = 10
	t.Cleanup(func() { maxAnalyzerOutput = old })
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": fx})
	a := analyzer{path: exe, version: "0.1.17", timeout: time.Minute}
	if _, gap := a.scan(context.Background(), t.TempDir()); gap != GapAnalyzerBadOutput {
		t.Fatalf("gap = %q", gap)
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		v    string
		want bool
	}{
		{"0.1.13", true}, {"0.1.12", false}, {"0.2.0", true}, {"1.0.0", true},
		{"0.1.13-rc1", true}, {"dev", true},
	}
	for _, c := range cases {
		if got := versionAtLeast(c.v, "0.1.13"); got != c.want {
			t.Errorf("versionAtLeast(%q) = %v, want %v", c.v, got, c.want)
		}
	}
}

func TestLocateAnalyzer_RelativePathRunsTheSameProgram(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls.log")
	fx, _ := fixture(t)
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_LOG": logf, "CODE_FAKE_STDOUT_FILE": fx})
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	name := "trustabl" + filepath.Ext(exe)
	if err := os.WriteFile(filepath.Join(cwd, name), raw, 0o755); err != nil {
		t.Fatal(err)
	}
	// A decoy with the same relative name inside the scanned repo.
	repo := t.TempDir()
	decoy := filepath.Join(repo, name)
	if err := os.WriteFile(decoy, []byte("not a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	a, gap := locateAnalyzer(context.Background(), "."+string(filepath.Separator)+name, time.Minute)
	if gap != "" {
		t.Fatal(gap)
	}
	if !filepath.IsAbs(a.path) {
		t.Fatalf("path %q is not absolute", a.path)
	}
	if _, gap := a.scan(context.Background(), repo); gap != "" {
		t.Fatalf("scan gap %q: the decoy ran, or the relative path broke", gap)
	}
	log, err := os.ReadFile(logf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "scan|--format|json|--no-rules-update|"+repo) {
		t.Fatalf("the fake did not run the scan:\n%s", log)
	}
	if b, _ := os.ReadFile(decoy); string(b) != "not a program" {
		t.Fatal("decoy changed")
	}
}
