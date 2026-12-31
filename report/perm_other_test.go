//go:build !windows

package report

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/owneronly/owneronlytest"
)

func checkMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s: mode %o, want %o", path, got, want)
	}
}

func TestPerm_NewFolderIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	if _, err := Write(sampleReport(), Options{Dir: dir, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	owneronlytest.Folder(t, dir)
	owneronlytest.File(t, filepath.Join(dir, FileJSON))
	owneronlytest.File(t, filepath.Join(dir, FileSARIF))
}

func TestPerm_ExistingFolderKeepsItsMode(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(sampleReport(), Options{Dir: dir, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	checkMode(t, dir, 0o755)
	owneronlytest.File(t, filepath.Join(dir, FileJSON))
	owneronlytest.File(t, filepath.Join(dir, FileSARIF))
}

func TestPerm_ReplacedFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, FileJSON)
	if err := os.WriteFile(old, bytes.Repeat([]byte("x"), 1<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	// WriteFile keeps the mode of an existing file, so set it on purpose.
	if err := os.Chmod(old, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(sampleReport(), Options{Dir: dir, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	owneronlytest.File(t, old)
}

func TestPerm_FolderOthersCanWriteIsRefused(t *testing.T) {
	for _, m := range []os.FileMode{0o777, 0o770, 0o707} {
		dir := filepath.Join(t.TempDir(), "out")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, m); err != nil {
			t.Fatal(err)
		}
		_, err := Write(sampleReport(), Options{Dir: dir, Now: fixedNow})
		if err == nil || !strings.HasPrefix(err.Error(), "report: ") ||
			!strings.Contains(err.Error(), "other users can write to the folder") {
			t.Errorf("mode %o: got %v", m, err)
		}
		if checked := CheckFolder(dir); checked == nil || checked.Error() != err.Error() {
			t.Errorf("mode %o: CheckFolder says %v", m, checked)
		}
		checkMode(t, dir, m)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("mode %o: %d files written", m, len(entries))
		}
	}
}
