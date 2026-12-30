package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/lastreport"
	"github.com/trustabl/shadow-ai/report"
)

// noted is the report the state folder of d names as the newest one.
func noted(t *testing.T, d deps) string {
	t.Helper()
	dir, err := d.stateDir()
	if err != nil {
		t.Fatal(err)
	}
	file, err := lastreport.Load(dir)
	if errors.Is(err, lastreport.ErrNone) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestDiscover_NotesTheNewestReport(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	work := t.TempDir()
	t.Chdir(work)
	if code, _, stderr := runDeps(d, "--no-endpoint", "--yes"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	got := noted(t, d)
	if !filepath.IsAbs(got) || filepath.Base(got) != report.FileJSON || !exists(got) {
		t.Fatalf("the note names %q, want the report of this run", got)
	}

	next := filepath.Join(t.TempDir(), "next")
	if code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", next); code != 0 {
		t.Fatalf("second run: exit %d, stderr %q", code, stderr)
	}
	if got, want := noted(t, d), filepath.Join(next, report.FileJSON); got != want {
		t.Errorf("after a second run the note names %q, want %q", got, want)
	}
}

// The mcp command answers from a version 2 JSON report. A run that wrote none
// leaves the note on the last one that did.
func TestDiscover_NotesOnlyAReportThatCanBeAsked(t *testing.T) {
	for _, flags := range [][]string{{"--format", "html,sarif"}, {"--schema", "1"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			reg, m, _ := oneSource(t)
			d := testDeps(t, reg, m)
			args := append([]string{"--no-endpoint", "--yes", "--out", filepath.Join(t.TempDir(), "r")}, flags...)
			if code, _, stderr := runDeps(d, args...); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			if got := noted(t, d); got != "" {
				t.Errorf("the note names %q, want none", got)
			}
		})
	}
}

func TestDiscover_ANoteThatCannotBeSavedIsAWarning(t *testing.T) {
	reg, m, _ := oneSource(t)
	d := testDeps(t, reg, m)
	dir, _ := d.stateDir()
	// A folder that is not empty is in the way of the note.
	if err := os.MkdirAll(filepath.Join(dir, lastreport.FileName, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "r")
	code, _, stderr := runDeps(d, "--no-endpoint", "--yes", "--out", out)
	if code != 0 || !exists(filepath.Join(out, report.FileJSON)) {
		t.Fatalf("exit %d, stderr %q, want a report and exit 0", code, stderr)
	}
	if !strings.Contains(stderr, "warning: the mcp command will not find this report by itself: ") {
		t.Errorf("stderr %q has no warning", stderr)
	}
}
