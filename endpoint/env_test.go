package endpoint

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestLocalEnv(t *testing.T) {
	e, err := LocalEnv()
	if err != nil {
		t.Fatal(err)
	}
	if e.OS != runtime.GOOS {
		t.Fatalf("OS %q", e.OS)
	}
	if e.Current.Path == "" || e.Hostname == "" {
		t.Fatalf("home %q host %q", e.Current.Path, e.Hostname)
	}
	if runtime.GOOS == "windows" {
		if e.Registry == nil || e.Firmware == nil || e.SystemDrive == "" || e.ProgramFiles == "" || e.ProgramData == "" || e.Current.SID == "" {
			t.Fatalf("windows fields missing: %+v", e)
		}
		if strings.Contains(e.ProgramFiles, `\`) || strings.Contains(e.Current.Path, `\`) {
			t.Fatalf("backslashes in %q %q", e.ProgramFiles, e.Current.Path)
		}
	}
	if runtime.GOOS == "darwin" {
		serial, id, err := e.Firmware()
		if err != nil || serial != "" || !regexp.MustCompile(`^[0-9A-F]{8}(-[0-9A-F]{4}){3}-[0-9A-F]{12}$`).MatchString(id) ||
			strings.Trim(id, "0-") == "" {
			t.Errorf("the hardware id does not have the form of one: %d characters, %v", len(id), err)
		}
	}
	procs, err := e.Processes()
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ToLower(strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"))
	limit := len(want)
	switch runtime.GOOS {
	case "linux":
		limit = 15
	case "darwin":
		limit = 16
	}
	if len(want) > limit {
		want = want[:limit]
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range procs {
		got := strings.ToLower(strings.TrimSuffix(p.Name, ".exe"))
		if len(got) > limit {
			got = got[:limit]
		}
		if got != want {
			continue
		}
		if f, err := os.Stat(p.Path); err == nil && os.SameFile(f, self) {
			return
		}
	}
	t.Fatalf("test binary %q, with the path of its file, not among %d processes", want, len(procs))
}
