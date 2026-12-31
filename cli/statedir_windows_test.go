package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/feedback"
	"github.com/trustabl/shadow-ai/state"
)

// packagedDeps gives deps whose default state folder is in a temporary
// AppData, as an app that is installed as a package sees it: the folder is
// there, and so is the app's own copy of it. link makes a file of the folder
// lead to the copy, as Windows does for such an app.
func packagedDeps(t *testing.T) (d deps, dir, private string, link func(name string)) {
	t.Helper()
	d = testDeps(t, threeSources(t), machine())
	base := t.TempDir()
	roaming, local := filepath.Join(base, "Roaming"), filepath.Join(base, "Local")
	t.Setenv("AppData", roaming)
	t.Setenv("LocalAppData", local)
	dir = filepath.Join(roaming, "trustabl-discover")
	private = filepath.Join(local, "Packages", "App_1234", "LocalCache", "Roaming", "trustabl-discover")
	for _, folder := range []string{dir, private} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d.stateDir = func() (string, error) { return dir, nil }
	return d, dir, private, func(name string) {
		t.Helper()
		if err := os.Symlink(filepath.Join(private, name), filepath.Join(dir, name)); err != nil {
			t.Skipf("this user may not make symlinks: %v", err)
		}
	}
}

// saveState leaves a saved state in dir.
func saveState(t *testing.T, dir string) {
	t.Helper()
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
}

func TestStateDir_PackagedApp(t *testing.T) {
	d, dir, private, link := packagedDeps(t)
	saveState(t, private)
	link("state.lock")
	link("state.json")
	if code, out, _ := runDeps(d, "doctor"); code != 0 {
		t.Errorf("default folder: exit %d: %s", code, out)
	}
	if code, out, _ := runDeps(d, "doctor", "--state-dir", dir); code != 0 {
		t.Errorf("--state-dir: exit %d: %s", code, out)
	}
}

func TestStateDir_PackagedAppFeedback(t *testing.T) {
	d, dir, private, link := packagedDeps(t)
	t.Chdir(t.TempDir())
	saveState(t, private)
	if err := feedback.Save(private, savedRecord()); err != nil {
		t.Fatal(err)
	}
	link("state.lock")
	link("state.json")
	// The folder is in both places, and the record leads to the copy.
	if err := os.Mkdir(filepath.Join(dir, "feedback"), 0o700); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join("feedback", savedRecord().Connector+".json"))
	if code, _, errOut := runDeps(d, "feedback", savedRecord().Connector); code != 0 {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

// The lock is in the app's copy and the state is not. Going on in the copy
// would start the state over.
func TestStateDir_PackagedAppSplit(t *testing.T) {
	d, dir, _, link := packagedDeps(t)
	saveState(t, dir)
	if err := os.Remove(filepath.Join(dir, "state.lock")); err != nil {
		t.Fatal(err)
	}
	link("state.lock")
	if err := os.WriteFile(filepath.Join(dir, "state.lock"), nil, 0o600); err != nil { // makes the file in the copy
		t.Fatal(err)
	}
	code, out, _ := runDeps(d, "doctor")
	_, _, errOut := aRun(t, d)
	if code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	for _, want := range []string{"its own copy of AppData", "--state-dir", dir} {
		if !strings.Contains(out, want) || !strings.Contains(errOut, want) {
			t.Errorf("doctor or a run does not say %q:\n%s%s", want, out, errOut)
		}
	}
}
