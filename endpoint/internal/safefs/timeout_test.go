package safefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// blockLstat swaps lstat for one that blocks on a path with the given
// suffix until the test ends. It counts the calls that reach the blocked
// path.
func blockLstat(t *testing.T, suffix string) *atomic.Int32 {
	t.Helper()
	release := make(chan struct{})
	var calls atomic.Int32
	old := lstat
	lstat = func(name string) (os.FileInfo, error) {
		if strings.HasSuffix(filepath.ToSlash(name), suffix) {
			calls.Add(1)
			<-release
		}
		return os.Lstat(name)
	}
	t.Cleanup(func() {
		lstat = old
		close(release)
	})
	return &calls
}

func TestTimeout_BlockedCall(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "hung", "x"), []byte("x"))
	blockLstat(t, "/hung")
	r := newR(root, Limits{FileTimeout: 50 * time.Millisecond})
	start := time.Now()
	_, err := r.Stat("/hung")
	if !errors.Is(err, ErrSkipped) || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
	if r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("gaps %v", r.Gaps())
	}
}

func TestTimeout_StuckAccount(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "home", "dana", "hung", "x"), []byte("x"))
	write(t, filepath.Join(root, "home", "dana", "ok"), []byte("ok"))
	write(t, filepath.Join(root, "etc", "m"), []byte("m"))
	calls := blockLstat(t, "/dana/hung")
	r := newR(root, Limits{FileTimeout: 50 * time.Millisecond})
	r.Account("dana", "/home/dana")
	if _, err := r.ReadFile("/home/dana/hung/x", "config"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("first read: %v", err)
	}
	if _, err := r.ReadFile("/home/dana/ok", "config"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("second read: %v", err)
	}
	if _, err := r.Stat("/home/dana/hung"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("third call: %v", err)
	}
	if calls.Load() != 1 || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("calls %d gaps %v", calls.Load(), r.Gaps())
	}
	r.Account("", "")
	// A real read, so it gets real time: a busy machine needs more than 50 ms.
	r.lim.FileTimeout = 10 * time.Second
	if b, err := r.ReadFile("/etc/m", "config"); err != nil || string(b) != "m" {
		t.Fatalf("machine-wide read: %q %v", b, err)
	}
}

func TestTimeout_MachineWideNotStuck(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "srv", "hung", "x"), []byte("x"))
	write(t, filepath.Join(root, "srv", "ok"), []byte("ok"))
	blockLstat(t, "/srv/hung")
	r := newR(root, Limits{FileTimeout: 50 * time.Millisecond})
	r.Account("dana", "/home/dana")
	if _, err := r.Stat("/srv/hung"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("blocked stat: %v", err)
	}
	// A real read, so it gets real time: a busy machine needs more than 50 ms.
	r.lim.FileTimeout = 10 * time.Second
	if b, err := r.ReadFile("/srv/ok", "config"); err != nil || string(b) != "ok" {
		t.Fatalf("later read: %q %v", b, err)
	}
}

func TestTimeout_NoTimeLeft(t *testing.T) {
	now := time.Now()
	r := New(t.TempDir(), Limits{}, now.Add(time.Hour), func() time.Time { return now })
	if _, err := run(r, mpath{}, func() (int, error) { return 1, nil }, nil); err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Hour)
	r.now = func() time.Time { return later }
	if _, err := run(r, mpath{}, func() (int, error) { return 1, nil }, nil); !errors.Is(err, ErrDeadline) {
		t.Fatalf("got %v", err)
	}
}

func TestResolve(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "var", "home", "dana", "f"), nil)
	r := newR(root, Limits{})
	got, err := r.Resolve("/var/home")
	if err != nil || got != "/var/home" {
		t.Fatalf("plain: %q %v", got, err)
	}
	if _, err := r.Resolve("/nope"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}
