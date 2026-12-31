//go:build !windows

package owneronly_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/trustabl/shadow-ai/internal/owneronly"
)

// folderWithMode makes a folder with mode m, whatever the umask.
func folderWithMode(t *testing.T, m os.FileMode) (string, os.FileInfo) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, m); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, info
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestCheckFolder_RefusesFolderOthersCanWrite(t *testing.T) {
	for _, m := range []os.FileMode{0o777, 0o770, 0o707, 0o720, 0o702} {
		dir, info := folderWithMode(t, m)
		err := owneronly.CheckFolder(dir, info)
		if err == nil || !strings.Contains(err.Error(), "other users can write to the folder "+dir) {
			t.Errorf("mode %o: got %v", m, err)
		}
		if got := modeOf(t, dir); got != m {
			t.Errorf("mode %o: changed to %o", m, got)
		}
	}
}

func TestCheckFolder_KeepsFolderOthersCannotWrite(t *testing.T) {
	for _, m := range []os.FileMode{0o700, 0o750, 0o755, 0o705} {
		dir, info := folderWithMode(t, m)
		if err := owneronly.CheckFolder(dir, info); err != nil {
			t.Errorf("mode %o: %v", m, err)
		}
		if got := modeOf(t, dir); got != m {
			t.Errorf("mode %o: changed to %o", m, got)
		}
	}
}

func TestTryWrite_SaysWhyNot(t *testing.T) {
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(link+"-to-nowhere", link); err != nil {
		t.Fatal(err)
	}
	if err := owneronly.TryWrite(link); err == nil {
		t.Error("a link that leads nowhere can be written to")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write to any folder")
	}
	dir, _ := folderWithMode(t, 0o500)
	for _, d := range []string{dir, filepath.Join(dir, "a", "b")} {
		if err := owneronly.TryWrite(d); err == nil || err.Error() != "permission denied" {
			t.Errorf("a folder of mode 500 gives %v", err)
		}
	}
}

// heldBy is a file that belongs to the user with this number.
type heldBy struct {
	fs.FileInfo
	uid uint32
}

func (f heldBy) Sys() any { return &syscall.Stat_t{Uid: f.uid} }

func TestOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	me := uint32(os.Geteuid())
	for _, c := range []struct {
		mode os.FileMode
		uid  uint32
		want bool
	}{
		{0o600, me, true}, {0o644, me, true}, {0o600, 0, true}, // root can change any file as it is
		{0o600, me + 1, false}, {0o644, me + 1, false}, {0o620, me, false}, {0o602, me, false},
	} {
		if err := os.Chmod(path, c.mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := owneronly.Own(heldBy{info, c.uid}); got != c.want {
			t.Errorf("mode %o of user %d, as user %d: Own = %v, want %v", c.mode, c.uid, me, got, c.want)
		}
		if c.uid == me && owneronly.Own(info) != c.want {
			t.Errorf("mode %o: Own = %v for the file itself", c.mode, !c.want)
		}
	}
}
