//go:build unix

package safefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/schema"
)

func TestHostile_SymlinkToRootOnlyFile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "secret"), []byte("x"))
	if err := os.Chmod(filepath.Join(root, "secret"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "secret"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	r := newR(root, Limits{})
	_, err := r.ReadFile("/link", "config")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_link"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

func TestHostile_LinkBelowHome(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "elsewhere", "settings.json"), []byte("{}"))
	if err := os.MkdirAll(filepath.Join(root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, "home", ".claude")); err != nil {
		t.Fatal(err)
	}
	r := newR(root, Limits{})
	r.Account("dana", "/home")
	_, err := r.ReadFile("/home/.claude/settings.json", "config")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_link"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

func TestHostile_HomeItselfLink(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "real", "x.json"), []byte("{}"))
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "home")); err != nil {
		t.Fatal(err)
	}
	r := newR(root, Limits{})
	r.Account("dana", "/home")
	b, err := r.ReadFile("/home/x.json", "config")
	if err != nil || string(b) != "{}" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestHostile_FIFO(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newR(root, Limits{})
	start := time.Now()
	_, err := r.ReadFile("/pipe", "config")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_special_file"] != 1 || time.Since(start) > time.Second {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

func TestHostile_DeniedDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	d := filepath.Join(root, "d")
	if err := os.Mkdir(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(d, 0o755) })
	r := newR(root, Limits{})
	_, err := r.ReadDir("/d", "config")
	if !errors.Is(err, ErrDenied) || r.Gaps()["read_denied.config"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

// macOS answers another error for a folder it keeps from programs without Full
// Disk Access than for one that is not theirs to read.
func TestHostile_NoFullDiskAccess(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "f"), nil)
	swap := func(err error) {
		openDirHook = func(p string) (*os.File, error) { return nil, &fs.PathError{Op: "open", Path: p, Err: err} }
		openFileHook = func(p string) (*os.File, int64, error) { return nil, 0, &fs.PathError{Op: "open", Path: p, Err: err} }
	}
	t.Cleanup(func() { openDirHook, openFileHook = openDir, openFile })
	for _, c := range []struct {
		err  error
		kept bool
	}{{syscall.EPERM, runtime.GOOS == "darwin"}, {syscall.EACCES, false}} {
		swap(c.err)
		r := newR(root, Limits{})
		_, dir := r.ReadDir("/", "config")
		_, file := r.ReadFile("/f", "config")
		want := map[string]int{"read_denied.config": 2}
		if c.kept {
			want[schema.GapNoFullDiskAccess] = 2
		}
		if !errors.Is(dir, ErrDenied) || !errors.Is(file, ErrDenied) || !reflect.DeepEqual(r.Gaps(), want) {
			t.Errorf("%v: folder %v, file %v, gaps %v, want %v", c.err, dir, file, r.Gaps(), want)
		}
	}
}

func TestHostile_DeviceFile(t *testing.T) {
	r := newR("", Limits{})
	_, err := r.ReadFile("/dev/null", "x")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_special_file"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}
