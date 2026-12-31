package owneronly_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/owneronly"
	"github.com/trustabl/shadow-ai/internal/owneronly/owneronlytest"
)

func TestFolder_MakesItOwnerOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := owneronly.Folder(dir); err != nil {
		t.Fatal(err)
	}
	owneronlytest.Folder(t, dir)
}

func TestFile_MakesItOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := owneronly.File(f, path); err != nil {
		t.Fatal(err)
	}
	owneronlytest.File(t, path)
}

func TestFolder_MissingFolderIsNamed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	err := owneronly.Folder(dir)
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("got %v, want an error naming %s", err, dir)
	}
}

func TestTryWrite(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir string
		ok        bool
	}{
		{"a folder", root, true},
		{"one that is not there", filepath.Join(root, "a", "b"), true},
		{"a file", file, false},
		{"one below a file", filepath.Join(file, "a"), false},
	} {
		err := owneronly.TryWrite(tc.dir)
		if (err == nil) != tc.ok || err != nil && strings.Contains(err.Error(), root) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if left, err := os.ReadDir(root); err != nil || len(left) != 1 {
		t.Errorf("it left %v, %v", left, err)
	}
}

func TestCheckFolder_PrivateFolderPasses(t *testing.T) {
	dir := t.TempDir()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := owneronly.CheckFolder(dir, info); err != nil {
		t.Errorf("CheckFolder(%s): %v", dir, err)
	}
}
