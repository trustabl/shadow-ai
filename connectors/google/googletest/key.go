package googletest

import (
	"crypto"
	"testing"

	"github.com/trustabl/shadow-ai/connectors/internal/googleauth/googleauthtest"
)

// ServiceAccountKey makes a service account's JSON key file and returns the
// public key a stand-in checks assertions with.
func ServiceAccountKey(t testing.TB) (keyJSON string, public crypto.PublicKey) {
	t.Helper()
	return googleauthtest.ServiceAccountKey(t)
}
