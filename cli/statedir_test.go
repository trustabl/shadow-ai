package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"regexp"

	"github.com/trustabl/shadow-ai/state"
)

// aRun starts a discovery run that reads no machine and starts no Analyzer.
func aRun(t *testing.T, d deps, args ...string) (int, string, string) {
	t.Helper()
	return runDeps(d, append([]string{"--no-endpoint", "--no-analyze", "--yes", "--out", filepath.Join(t.TempDir(), "report")}, args...)...)
}

func TestStateDir_InUse(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	dir := t.TempDir()
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	code, _, errOut := aRun(t, d, "--state-dir", dir)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "another run is using the state folder") {
		t.Errorf("stderr: %q", errOut)
	}
}

func TestStateDir_Default(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	base, _ := d.stateDir()
	sub := filepath.Join(base, "made")
	d.stateDir = func() (string, error) { return sub, nil }
	if code, _, errOut := aRun(t, d); code == 2 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if fi, err := os.Stat(sub); err != nil || !fi.IsDir() {
		t.Errorf("the default folder was not made: %v", err)
	}
}

func TestStateDir_Flag(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	dir := filepath.Join(t.TempDir(), "chosen")
	if code, _, errOut := aRun(t, d, "--state-dir", dir); code == 2 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the flag folder was not made: %v", err)
	}
}

func TestStateDir_DamagedFile(t *testing.T) {
	d := testDeps(t, threeSources(t), machine())
	dir, _ := d.stateDir()
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := aRun(t, d)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(errOut, "state.json") {
		t.Errorf("stderr does not name the file: %q", errOut)
	}
}

func TestCommands_NoSecretFlags(t *testing.T) {
	root := newRootWith(time.Now, testDeps(t, threeSources(t), machine()))
	nameRe := regexp.MustCompile(`(?m)^\s+(?:-\w, )?--([a-z-]+)`)
	check := func(c *cobra.Command, usages string) {
		for _, m := range nameRe.FindAllStringSubmatch(usages, -1) {
			for _, bad := range []string{"token", "secret", "password", "key", "credential"} {
				if strings.Contains(m[1], bad) {
					t.Errorf("%s has a flag named %s", c.CommandPath(), m[1])
				}
			}
		}
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		check(c, c.LocalFlags().FlagUsages())
		check(c, c.PersistentFlags().FlagUsages())
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}
