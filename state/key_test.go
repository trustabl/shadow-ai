package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/internal/owneronly/owneronlytest"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestPseudonymKey_NoneYet(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "state")
	for _, dir := range []string{missing, t.TempDir()} {
		got, err := PseudonymKey(dir)
		requireNoError(t, err)
		assertEqual(t, "", got)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("looking for a key made the folder: %v", err)
	}
}

func TestSetPseudonymKey_KeepsItForItsOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	requireNoError(t, err)
	defer s.Close()
	requireNoError(t, s.SetPseudonymKey("in the OS keychain"))
	requireNoError(t, s.SetPseudonymKey(testKey))
	requireNoError(t, s.Save())

	// It is read while a run holds the folder.
	got, err := PseudonymKey(dir)
	requireNoError(t, err)
	assertEqual(t, testKey, got)
	owneronlytest.File(t, filepath.Join(dir, keyName))
	if strings.Contains(string(readState(t, dir)), testKey) {
		t.Error("the state file holds the key")
	}
	if _, err := os.Lstat(filepath.Join(dir, keyName+tempEnd)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a temp file with the key is left: %v", err)
	}
}

func TestSetPseudonymKey_NeedsAFolder(t *testing.T) {
	if err := New().SetPseudonymKey(testKey); err == nil {
		t.Error("a state in memory kept a key")
	}
	dir := t.TempDir()
	s, err := Open(dir)
	requireNoError(t, err)
	requireNoError(t, s.Close())
	err = s.SetPseudonymKey(testKey)
	if err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("a closed state gave %v", err)
	}
	got, err := PseudonymKey(dir)
	requireNoError(t, err)
	assertEqual(t, "", got)
}

func TestPseudonymKey_RefusesWhatIsNoKeyFile(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, path string){
		"a folder": func(t *testing.T, path string) { requireNoError(t, os.Mkdir(path, 0o700)) },
		"a big one": func(t *testing.T, path string) {
			requireNoError(t, os.WriteFile(path, []byte(strings.Repeat(testKey, 65)), 0o600))
		},
		"a link": func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "elsewhere")
			requireNoError(t, os.WriteFile(target, []byte(testKey), 0o600))
			if err := os.Symlink(target, path); err != nil {
				t.Skip("this account may not make links")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			make(t, filepath.Join(dir, keyName))
			got, err := PseudonymKey(dir)
			if err == nil || got != "" || strings.Contains(err.Error(), testKey[:16]) {
				t.Errorf("got %d characters and %v", len(got), err)
			}
		})
	}
}
