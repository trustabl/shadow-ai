package state

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/owneronly/owneronlytest"
)

const testSeen = `{"version":1,"agents":["the support bot"]}`

func openIn(t *testing.T, dir string) *State {
	t.Helper()
	s, err := Open(dir)
	requireNoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func packed(t *testing.T, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	_, err := z.Write([]byte(text))
	requireNoError(t, errors.Join(err, z.Close()))
	return b.Bytes()
}

func TestSeen_KeepsItForItsOwner(t *testing.T) {
	dir := t.TempDir()
	s := openIn(t, dir)
	got, err := s.LoadSeen()
	requireNoError(t, err)
	assertEqual(t, []byte(nil), got, "nothing kept yet")

	requireNoError(t, s.SaveSeen([]byte("an older one")))
	requireNoError(t, s.SaveSeen([]byte(testSeen)))
	got, err = s.LoadSeen()
	requireNoError(t, err)
	assertEqual(t, testSeen, string(got))
	path := filepath.Join(dir, SeenName)
	owneronlytest.File(t, path)
	if _, err := os.Lstat(path + tempEnd); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a temp file is left: %v", err)
	}

	// The same content is the same file, whenever it is written.
	first, err := os.ReadFile(path)
	requireNoError(t, err)
	requireNoError(t, s.SaveSeen([]byte(testSeen)))
	second, err := os.ReadFile(path)
	requireNoError(t, err)
	if !bytes.Equal(first, second) {
		t.Error("the same content gave two files")
	}
}

func TestSeen_ACrashLeavesTheOldOne(t *testing.T) {
	dir := t.TempDir()
	s := openIn(t, dir)
	requireNoError(t, s.SaveSeen([]byte(testSeen)))
	stopped := errors.New("stopped")
	beforeRename = func() error { return stopped }
	defer func() { beforeRename = nil }()
	if err := s.SaveSeen([]byte("a newer one")); !errors.Is(err, stopped) {
		t.Fatalf("got %v", err)
	}
	got, err := s.LoadSeen()
	requireNoError(t, err)
	assertEqual(t, testSeen, string(got))
}

func TestSeen_Drop(t *testing.T) {
	dir := t.TempDir()
	s := openIn(t, dir)
	requireNoError(t, s.DropSeen())
	requireNoError(t, s.Save())
	requireNoError(t, s.SaveSeen([]byte(testSeen)))
	// A run that was stopped while it wrote leaves this.
	requireNoError(t, os.WriteFile(filepath.Join(dir, SeenName+tempEnd), packed(t, testSeen), 0o600))
	requireNoError(t, s.DropSeen())
	list, err := os.ReadDir(dir)
	requireNoError(t, err)
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	assertEqual(t, []string{stateName, lockName}, names, "what is left")
	got, err := s.LoadSeen()
	requireNoError(t, err)
	assertEqual(t, []byte(nil), got)
}

func TestSeen_RefusesWhatItCannotRead(t *testing.T) {
	defer func(file, text int64) { maxSeenFile, maxSeenBytes = file, text }(maxSeenFile, maxSeenBytes)
	maxSeenFile, maxSeenBytes = 200, 1000
	whole := packed(t, testSeen)
	for name, tc := range map[string]struct {
		file []byte
		want string
	}{
		"not packed":            {[]byte(testSeen), "is damaged"},
		"empty":                 {nil, "is damaged"},
		"cut short":             {whole[:len(whole)-6], "is damaged"},
		"something after it":    {append(bytes.Clone(whole), "the support bot"...), "is damaged"},
		"a big file":            {bytes.Repeat([]byte("the support bot"), 20), "is too big"},
		"a small file, unpacks": {packed(t, strings.Repeat("a", 1001)), "is too big"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			requireNoError(t, os.WriteFile(filepath.Join(dir, SeenName), tc.file, 0o600))
			got, err := openIn(t, dir).LoadSeen()
			if err == nil || got != nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), SeenName) || strings.Contains(err.Error(), "support") {
				t.Errorf("got %q and %v", got, err)
			}
		})
	}

	dir := t.TempDir()
	s := openIn(t, dir)
	requireNoError(t, s.SaveSeen([]byte(testSeen)))
	// What could not be read back is not written, and the old one stays.
	if err := s.SaveSeen(bytes.Repeat([]byte("a"), 1001)); err == nil {
		t.Error("kept more than it reads")
	}
	got, err := s.LoadSeen()
	requireNoError(t, err)
	assertEqual(t, testSeen, string(got))

	requireNoError(t, s.DropSeen())
	requireNoError(t, os.Mkdir(filepath.Join(dir, SeenName), 0o700))
	if _, err := s.LoadSeen(); err == nil {
		t.Error("read a folder")
	}
	requireNoError(t, os.Remove(filepath.Join(dir, SeenName)))
	target := filepath.Join(t.TempDir(), "elsewhere")
	requireNoError(t, os.WriteFile(target, whole, 0o600))
	if err := os.Symlink(target, filepath.Join(dir, SeenName)); err != nil {
		t.Skip("this account may not make links")
	}
	if _, err := s.LoadSeen(); err == nil {
		t.Error("followed a link")
	}
}

func TestSeen_NeedsAFolder(t *testing.T) {
	closed := openIn(t, t.TempDir())
	requireNoError(t, closed.Close())
	for name, s := range map[string]*State{"in memory": New(), "closed": closed} {
		_, load := s.LoadSeen()
		for what, err := range map[string]error{"load": load, "save": s.SaveSeen([]byte(testSeen)), "drop": s.DropSeen()} {
			if err == nil {
				t.Errorf("%s: %s gave no error", name, what)
			}
		}
	}
}
