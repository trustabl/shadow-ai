package safefs

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// tail reads the last n bytes of a file.
func tail(n int64) func(io.ReaderAt, int64) ([]byte, error) {
	return func(f io.ReaderAt, size int64) ([]byte, error) {
		b := make([]byte, n)
		_, err := f.ReadAt(b, size-n)
		return b, err
	}
}

func TestReadParts_TakesWhatItNeeds(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "big.jar"), append(bytes.Repeat([]byte("x"), 5000), "tail"...))
	// The file is over both limits; the part that is read is not.
	r := newR(root, Limits{MaxFileBytes: 100, MaxAccountBytes: 10})
	b, err := r.ReadParts("/big.jar", "plugins", 100, tail(4))
	if err != nil || string(b) != "tail" {
		t.Fatalf("%q %v", b, err)
	}
	if r.cur.used != 4 || len(r.Gaps()) != 0 {
		t.Fatalf("used %d gaps %v", r.cur.used, r.Gaps())
	}
	// 6 bytes are left in the account.
	if _, err := r.ReadParts("/big.jar", "plugins", 100, tail(7)); !errors.Is(err, ErrSkipped) {
		t.Fatalf("over the account's budget: %v", err)
	}
	if _, err := r.ReadParts("/big.jar", "plugins", 5, tail(6)); !errors.Is(err, ErrSkipped) {
		t.Fatalf("over the file's limit: %v", err)
	}
	if r.cur.used != 4 || r.Gaps()["skipped_cap"] != 2 {
		t.Fatalf("used %d gaps %v", r.cur.used, r.Gaps())
	}
}

// A reader that ignores the refused read still ends as skipped_cap, and gets
// nothing more from the file.
func TestReadParts_LimitCannotBeIgnored(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "x.jar"), bytes.Repeat([]byte("x"), 100))
	r := newR(root, Limits{})
	after := -1
	_, err := r.ReadParts("/x.jar", "plugins", 10, func(f io.ReaderAt, _ int64) ([]byte, error) {
		f.ReadAt(make([]byte, 8), 0)
		f.ReadAt(make([]byte, 8), 8)
		after, _ = f.ReadAt(make([]byte, 1), 0)
		return []byte("fine"), nil
	})
	if !errors.Is(err, ErrSkipped) || after != 0 || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("err %v, %d bytes after the limit, gaps %v", err, after, r.Gaps())
	}
	if r.cur.used != 8 {
		t.Errorf("used %d, want the 8 bytes that were read", r.cur.used)
	}
}

// A part that unpacks to more than was read costs the account what it unpacks
// to, so small archives cannot hand back without end.
func TestReadParts_UnpackedCounts(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "x.jar"), []byte("packed"))
	r := newR(root, Limits{MaxAccountBytes: 1000})
	unpack := func(f io.ReaderAt, _ int64) ([]byte, error) {
		_, err := f.ReadAt(make([]byte, 5), 0)
		return make([]byte, 600), err
	}
	for i := range 2 {
		if b, err := r.ReadParts("/x.jar", "plugins", 100, unpack); err != nil || len(b) != 600 {
			t.Fatalf("read %d: %d bytes, %v", i, len(b), err)
		}
	}
	if _, err := r.ReadParts("/x.jar", "plugins", 100, unpack); !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("over the account's budget: %v, gaps %v", err, r.Gaps())
	}
}

// The reader's own error is for the caller to judge; what it read is spent.
func TestReadParts_OwnError(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "x.jar"), []byte("not an archive"))
	r := newR(root, Limits{})
	own := errors.New("not an archive")
	_, err := r.ReadParts("/x.jar", "plugins", 100, func(f io.ReaderAt, _ int64) ([]byte, error) {
		f.ReadAt(make([]byte, 5), 0)
		return nil, own
	})
	if err != own || len(r.Gaps()) != 0 || r.cur.used != 5 {
		t.Fatalf("err %v gaps %v used %d", err, r.Gaps(), r.cur.used)
	}
}

func TestReadParts_OpenRules(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "home", "dana", "dir.jar"), 0o755); err != nil {
		t.Fatal(err)
	}
	never := func(io.ReaderAt, int64) ([]byte, error) {
		t.Error("read was called")
		return nil, nil
	}
	r := newR(root, Limits{})
	r.Account("dana", "/home/dana")
	if _, err := r.ReadParts("/home/dana/none.jar", "plugins", 10, never); !errors.Is(err, ErrNotExist) {
		t.Errorf("missing: %v", err)
	}
	if _, err := r.ReadParts("/home/dana/dir.jar", "plugins", 10, never); !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_special_file"] != 1 {
		t.Errorf("a folder: %v, gaps %v", err, r.Gaps())
	}
	write(t, filepath.Join(root, "home", "dana", "x.jar"), []byte("x"))
	r.cur.used = r.lim.MaxAccountBytes
	if _, err := r.ReadParts("/home/dana/x.jar", "plugins", 10, never); !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_cap"] != 1 {
		t.Errorf("no budget left: %v, gaps %v", err, r.Gaps())
	}
	now := time.Now()
	r = New(root, Limits{}, now.Add(-time.Second), nil)
	if _, err := r.ReadParts("/home/dana/x.jar", "plugins", 10, never); !errors.Is(err, ErrDeadline) || r.Gaps()["scan_deadline"] != 1 {
		t.Errorf("past the deadline: %v, gaps %v", err, r.Gaps())
	}
}

// One file may not hold up the scan: past its time the file is closed, and
// the rest of that home is skipped.
func TestReadParts_Timeout(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "home", "dana", "x.jar"), []byte("abc"))
	r := newR(root, Limits{FileTimeout: 200 * time.Millisecond})
	r.Account("dana", "/home/dana")
	release, late := make(chan struct{}), make(chan error, 1)
	start := time.Now()
	_, err := r.ReadParts("/home/dana/x.jar", "plugins", 100, func(f io.ReaderAt, _ int64) ([]byte, error) {
		<-release
		_, err := f.ReadAt(make([]byte, 1), 0)
		late <- err
		return []byte("late"), nil
	})
	if !errors.Is(err, ErrSkipped) || time.Since(start) > 5*time.Second || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("err %v after %v, gaps %v", err, time.Since(start), r.Gaps())
	}
	close(release)
	if err := <-late; err == nil {
		t.Error("the file could still be read after the timeout")
	}
	if _, err := r.ReadFile("/home/dana/x.jar", "plugins"); !errors.Is(err, ErrSkipped) {
		t.Errorf("the home is not skipped after a timeout: %v", err)
	}
}

// Time that runs out because the whole scan's does is a deadline, not a cap,
// and does not mark the home.
func TestReadParts_DeadlineDuringRead(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "home", "dana", "x.jar"), []byte("abc"))
	r := New(root, Limits{FileTimeout: time.Minute}, time.Now().Add(400*time.Millisecond), nil)
	r.Account("dana", "/home/dana")
	release := make(chan struct{})
	defer close(release)
	_, err := r.ReadParts("/home/dana/x.jar", "plugins", 100, func(io.ReaderAt, int64) ([]byte, error) {
		<-release
		return nil, nil
	})
	if !errors.Is(err, ErrDeadline) || r.Gaps()["scan_deadline"] != 1 || r.Gaps()["skipped_cap"] != 0 || r.cur.stuck {
		t.Fatalf("err %v gaps %v stuck %v", err, r.Gaps(), r.cur.stuck)
	}
}
