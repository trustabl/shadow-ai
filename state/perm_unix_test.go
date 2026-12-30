//go:build !windows

package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	requireNoError(t, err)
	return fi.Mode().Perm()
}

func TestPerm_NewFolderIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	requireNoError(t, err)
	defer s.Close()
	requireNoError(t, s.Save())
	assertEqual(t, os.FileMode(0o700), mode(t, dir), "folder")
	assertEqual(t, os.FileMode(0o600), mode(t, filepath.Join(dir, stateName)), stateName)
	assertEqual(t, os.FileMode(0o600), mode(t, filepath.Join(dir, lockName)), lockName)
}

func TestPerm_FolderOthersCanWriteIsRefused(t *testing.T) {
	for _, m := range []os.FileMode{0o777, 0o770, 0o707} {
		dir := filepath.Join(t.TempDir(), "state")
		requireNoError(t, os.Mkdir(dir, 0o700))
		requireNoError(t, os.Chmod(dir, m))
		s, err := Open(dir)
		if err == nil {
			s.Close()
			t.Fatalf("mode %o: Open succeeded", m)
		}
		if !strings.HasPrefix(err.Error(), "state: ") || !strings.Contains(err.Error(), "other users can write to the folder") {
			t.Errorf("mode %o: unexpected error: %v", m, err)
		}
		assertEqual(t, m, mode(t, dir), "mode is unchanged")
	}
}

func TestPerm_ExistingFolderKeepsItsMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	requireNoError(t, os.Mkdir(dir, 0o700))
	requireNoError(t, os.Chmod(dir, 0o750))
	s, err := Open(dir)
	requireNoError(t, err)
	defer s.Close()
	requireNoError(t, s.Save())
	assertEqual(t, os.FileMode(0o750), mode(t, dir), "folder")
	assertEqual(t, os.FileMode(0o600), mode(t, filepath.Join(dir, stateName)), stateName)
	assertEqual(t, os.FileMode(0o600), mode(t, filepath.Join(dir, lockName)), lockName)
}

func TestPerm_WideStateFileIsNarrowedOnSave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	requireNoError(t, err)
	requireNoError(t, s.Save())
	requireNoError(t, s.Close())

	path := filepath.Join(dir, stateName)
	lock := filepath.Join(dir, lockName)
	requireNoError(t, os.Chmod(path, 0o644))
	requireNoError(t, os.Chmod(lock, 0o666))
	s, err = Open(dir)
	requireNoError(t, err)
	defer s.Close()
	requireNoError(t, s.Save())
	assertEqual(t, os.FileMode(0o600), mode(t, path), stateName)
	assertEqual(t, os.FileMode(0o600), mode(t, lock), lockName)
}

func TestPerm_WideKeyFileIsNarrowedOnRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, keyName)
	requireNoError(t, os.WriteFile(path, []byte(testKey+"\n"), 0o600))
	requireNoError(t, os.Chmod(path, 0o644))
	got, err := PseudonymKey(dir)
	requireNoError(t, err)
	assertEqual(t, testKey, got)
	assertEqual(t, os.FileMode(0o600), mode(t, path), keyName)
}
