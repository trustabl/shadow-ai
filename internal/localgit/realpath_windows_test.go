package localgit

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestNamesShare_Junction starts in a junction. Git goes up from the folder it
// leads to, and an older git from the junction itself.
func TestNamesShare_Junction(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"repo/.git/config": "[mailmap]\nfile = //corp.test/share\n",
		"repo/sub/x":       "",
		"clean/sub/x":      "",
	})
	for _, tc := range []struct {
		link, to string
		want     bool
	}{
		{"to-repo", "repo/sub", true},
		{"repo/to-clean", "clean/sub", true},
		{"to-clean", "clean/sub", false},
	} {
		link, to := filepath.Join(root, filepath.FromSlash(tc.link)), filepath.Join(root, filepath.FromSlash(tc.to))
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, to).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v\n%s", err, out)
		}
		if got := namesShare(link); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.link, got, tc.want)
		}
	}
}

// TestNamesShare_Device includes the name of a device, which could keep a read
// waiting.
func TestNamesShare_Device(t *testing.T) {
	if !namesShare(writeRepo(t, map[string]string{".git/config": "[include]\npath = NUL\n"})) {
		t.Error("read a device")
	}
}
