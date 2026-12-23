package safefs

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func write(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// newR makes a reader with no deadline. Unless the test sets a time for one
// file, it gets 30 seconds: a busy machine can need more than the real 2.
func newR(root string, lim Limits) *Reader {
	if lim.FileTimeout == 0 {
		lim.FileTimeout = 30 * time.Second
	}
	return New(root, lim, time.Time{}, nil)
}

func TestReal(t *testing.T) {
	r := newR("/fx", Limits{})
	if got, want := r.Real("/etc/x"), filepath.FromSlash("/fx/etc/x"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, want := r.Real("C:/Users/a"), filepath.FromSlash("/fx/C/Users/a"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestReadFile_Regular(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "etc", "x"), []byte("hello"))
	r := newR(root, Limits{})
	b, err := r.ReadFile("/etc/x", "config")
	if err != nil || string(b) != "hello" {
		t.Fatalf("got %q, %v", b, err)
	}
	if len(r.Gaps()) != 0 {
		t.Fatalf("gaps: %v", r.Gaps())
	}
}

func TestReadFile_NotExist(t *testing.T) {
	r := newR(t.TempDir(), Limits{})
	_, err := r.ReadFile("/nope/x", "config")
	if !errors.Is(err, ErrNotExist) || len(r.Gaps()) != 0 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

func TestReadFile_TooBig(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "big")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(1 << 30); err != nil {
		t.Skip("cannot make a sparse file here:", err)
	}
	f.Close()
	r := newR(root, Limits{MaxFileBytes: 1 << 20})
	start := time.Now()
	_, err = r.ReadFile("/big", "config")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
	if time.Since(start) > time.Second {
		t.Fatal("too slow")
	}
}

func TestReadHead(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "f"), []byte(strings.Repeat("a", 100)))
	r := newR(root, Limits{})
	b, err := r.ReadHead("/f", "config", 10)
	if err != nil || len(b) != 10 || len(r.Gaps()) != 0 {
		t.Fatalf("len %d err %v gaps %v", len(b), err, r.Gaps())
	}
}

func TestAccountBudget(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a", "b", "c", "d"} {
		write(t, filepath.Join(root, n), []byte("12345678"))
	}
	r := newR(root, Limits{MaxAccountBytes: 10})
	if _, err := r.ReadFile("/a", "c"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadFile("/b", "c"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("second read: %v", err)
	}
	r.Account("lee", "")
	if _, err := r.ReadFile("/c", "c"); err != nil {
		t.Fatalf("after Account: %v", err)
	}
	r.Account("", "")
	if _, err := r.ReadFile("/d", "c"); !errors.Is(err, ErrSkipped) {
		t.Fatalf("back to the first account: %v", err)
	}
}

func TestReadDir_EntriesCap(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		write(t, filepath.Join(root, "d", n), nil)
	}
	r := newR(root, Limits{MaxEntries: 3})
	_, err := r.ReadDir("/d", "config")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

func TestReadDir_Sorted(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "d", "b"), nil)
	write(t, filepath.Join(root, "d", "a"), nil)
	if err := os.Mkdir(filepath.Join(root, "d", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	ents, err := newR(root, Limits{}).ReadDir("/d", "config")
	if err != nil || len(ents) != 3 || ents[0].Name != "a" || !ents[0].Regular || !ents[2].Dir {
		t.Fatalf("%v %v", ents, err)
	}
}

func TestDepthCap(t *testing.T) {
	r := newR("/does/not/exist", Limits{MaxDepth: 4})
	_, err := r.ReadFile("/a/b/c/d/e/f", "config")
	if !errors.Is(err, ErrSkipped) || r.Gaps()["skipped_cap"] != 1 {
		t.Fatalf("err %v gaps %v", err, r.Gaps())
	}
}

func TestDeadline(t *testing.T) {
	now := time.Now()
	r := New(t.TempDir(), Limits{}, now.Add(-time.Second), func() time.Time { return now })
	for i := 0; i < 2; i++ {
		if _, err := r.ReadFile("/x", "config"); !errors.Is(err, ErrDeadline) {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if r.Gaps()["scan_deadline"] != 1 {
		t.Fatalf("gaps %v", r.Gaps())
	}
}

func TestGlob(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"x", "y", ".h"} {
		write(t, filepath.Join(root, "a", d, "SKILL.md"), nil)
	}
	got := newR(root, Limits{}).Glob("/a/*/SKILL.md", "skills")
	want := []string{"/a/x/SKILL.md", "/a/y/SKILL.md"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %v", got)
	}
}

func TestMatchStar(t *testing.T) {
	for _, c := range []struct {
		p, n string
		ok   bool
	}{{"*", "a", true}, {"*.md", "x.md", true}, {"*.md", "x.mdx", false}, {"a*b*c", "aXbYc", true}, {"abc", "abd", false}} {
		if matchStar(c.p, c.n) != c.ok {
			t.Errorf("%q %q", c.p, c.n)
		}
	}
}

type blockRC struct {
	ch     chan struct{}
	closed atomic.Bool
}

func (b *blockRC) Read([]byte) (int, error) { <-b.ch; return 0, io.EOF }
func (b *blockRC) Close() error {
	if b.closed.CompareAndSwap(false, true) {
		close(b.ch)
	}
	return nil
}

func TestReadWithTimeout_Blocking(t *testing.T) {
	rc := &blockRC{ch: make(chan struct{})}
	start := time.Now()
	_, err := readWithTimeout(rc, 10, 50*time.Millisecond)
	if err == nil || time.Since(start) > time.Second || !rc.closed.Load() {
		t.Fatalf("err %v closed %v", err, rc.closed.Load())
	}
}
