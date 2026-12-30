package lastreport_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/lastreport"
	"github.com/trustabl/shadow-ai/internal/owneronly/owneronlytest"
)

func save(t *testing.T, dir, file string) {
	t.Helper()
	if err := lastreport.Save(dir, file); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, dir string) string {
	t.Helper()
	got, err := lastreport.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSave_TheNewestReportWins(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	first, second := filepath.Join(out, "a", "report.json"), filepath.Join(out, "b", "report.json")
	save(t, dir, first)
	if got := load(t, dir); got != first {
		t.Errorf("got %q, want %q", got, first)
	}
	save(t, dir, second)
	if got := load(t, dir); got != second {
		t.Errorf("after a second run got %q, want %q", got, second)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != lastreport.FileName {
		t.Errorf("the folder holds %v, want only %s", entries, lastreport.FileName)
	}
}

// A run writes below the folder it starts in, and a coding agent starts the
// server in another one.
func TestSave_KeepsAnAbsolutePath(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	t.Chdir(work)
	save(t, dir, filepath.Join("trustabl-discover-report", "report.json"))
	t.Chdir(t.TempDir())
	got := load(t, dir)
	if !filepath.IsAbs(got) || !strings.HasSuffix(got, filepath.Join("trustabl-discover-report", "report.json")) {
		t.Errorf("got %q, want an absolute path", got)
	}
}

func TestSave_OwnerOnly(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, filepath.Join(dir, "report.json"))
	owneronlytest.File(t, filepath.Join(dir, lastreport.FileName))
}

// A stopped run can leave its temporary file behind.
func TestSave_AfterAStoppedRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, lastreport.FileName+".tmp"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "report.json")
	save(t, dir, want)
	if got := load(t, dir); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSave_WhileItIsBeingRead(t *testing.T) {
	dir := t.TempDir()
	save(t, dir, filepath.Join(dir, "old.json"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	reader, err := root.Open(lastreport.FileName)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	want := filepath.Join(dir, "new.json")
	save(t, dir, want)
	if got := load(t, dir); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSave_NoFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if err := lastreport.Save(dir, filepath.Join(dir, "report.json")); err == nil {
		t.Error("a missing state folder gave no error")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the state folder was made")
	}
}

func TestLoad_NoneYet(t *testing.T) {
	for name, dir := range map[string]string{
		"no folder": filepath.Join(t.TempDir(), "missing"),
		"no file":   t.TempDir(),
	} {
		if got, err := lastreport.Load(dir); !errors.Is(err, lastreport.ErrNone) || got != "" {
			t.Errorf("%s: got %q, %v, want ErrNone", name, got, err)
		}
	}
}

func TestLoad_Refuses(t *testing.T) {
	abs := filepath.ToSlash(filepath.Join(t.TempDir(), "report.json"))
	for name, c := range map[string]struct{ text, want string }{
		"not JSON":        {`{"version":1,`, "is damaged"},
		"another shape":   {`["` + abs + `"]`, "is damaged"},
		"two records":     {`{"version":1,"report":"` + abs + `"}{}`, "is damaged"},
		"no path":         {`{"version":1}`, "is damaged"},
		"a relative path": {`{"version":1,"report":"out/report.json"}`, "is damaged"},
		"a newer version": {`{"version":2,"report":"` + abs + `"}`, "newer version"},
		"no version":      {`{"report":"` + abs + `"}`, "is damaged"},
		"far too large":   {`{"version":1,"report":"` + abs + `"}` + strings.Repeat(" ", 64<<10), "larger than 64 KiB"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, lastreport.FileName)
			if err := os.WriteFile(path, []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := lastreport.Load(dir)
			if err == nil || got != "" || errors.Is(err, lastreport.ErrNone) {
				t.Fatalf("got %q, %v, want an error", got, err)
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
				t.Errorf("error %q, want one with %q that names the file", err, c.want)
			}
		})
	}
}

func TestLoad_RefusesWhatIsNoPlainFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, lastreport.FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := lastreport.Load(dir); err == nil || !strings.Contains(err.Error(), "is not a plain file") {
		t.Errorf("a folder: got %v", err)
	}

	dir = t.TempDir()
	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(dir, lastreport.FileName)); err != nil {
		t.Skipf("this user may not make symlinks: %v", err)
	}
	if _, err := lastreport.Load(dir); err == nil || !strings.Contains(err.Error(), "is not a plain file") {
		t.Errorf("a link: got %v", err)
	}
}
