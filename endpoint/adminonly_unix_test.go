//go:build linux || darwin

package endpoint

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestHeldByRoot(t *testing.T) {
	for _, c := range []struct {
		uid  uint32
		mode fs.FileMode
		want bool
	}{
		{0, 0o644, true},
		{0, 0o755 | fs.ModeDir, true},
		{0, 0o664, false},
		{0, 0o646, false},
		{0, 0o777 | fs.ModeDir | fs.ModeSticky, false},
		{501, 0o600, false},
	} {
		if got := heldByRoot(c.uid, c.mode); got != c.want {
			t.Errorf("owner %d, %v: %v", c.uid, c.mode, got)
		}
	}
}

// TestAdminOnly_Links follows a link a person made to a file only root can
// change: the person can point it somewhere else.
func TestAdminOnly_Links(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root owns the files of this test")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink("/etc/passwd", link); err != nil {
		t.Fatal(err)
	}
	if held, err := adminOnly(link); held || err != nil {
		t.Errorf("%v %v", held, err)
	}
}
