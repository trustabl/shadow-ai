package detecttest

import (
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/detect"
	"github.com/zalando/go-keyring"
)

func upBus() (bool, string) { return true, "" }

func open() bool { return false }

// MockKeyring returns a Keyring over an empty in-memory store. The store is
// global to go-keyring, so tests that use it must not call t.Parallel.
func MockKeyring(t testing.TB) detect.Keyring {
	t.Helper()
	keyring.MockInit()
	return detect.NewKeyring(detect.KeyringOptions{Bus: upBus, Locked: open})
}

// BrokenKeyring returns a Keyring whose every call fails with err. The same
// rule applies: no t.Parallel.
func BrokenKeyring(t testing.TB, err error) detect.Keyring {
	t.Helper()
	keyring.MockInitWithError(err)
	t.Cleanup(keyring.MockInit)
	return detect.NewKeyring(detect.KeyringOptions{Bus: upBus, Locked: open})
}

// LockedKeyring returns the keychain of a Mac over SSH: locked, with an item for each of
// the ids it holds.
func LockedKeyring(holds ...string) detect.Keyring { return lockedKeyring(holds) }

type lockedKeyring []string

func (k lockedKeyring) Available() (bool, string) { return false, "it is locked" }

func (k lockedKeyring) Locked() bool { return true }

func (k lockedKeyring) Get(id string) (detect.Item, error) { return detect.Item{}, k.err(id) }

func (k lockedKeyring) Set(string, detect.Item) error { return detect.ErrKeychainLocked }

func (k lockedKeyring) Delete(id string) error { return k.err(id) }

func (k lockedKeyring) err(id string) error {
	if slices.Contains(k, id) {
		return detect.ErrKeychainLocked
	}
	return detect.ErrNotStored
}
