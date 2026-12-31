//go:build !darwin

package detect

// keychainLocked is only asked on a Mac. The other systems say so themselves, or open
// the keychain with the session.
func keychainLocked() bool { return false }
