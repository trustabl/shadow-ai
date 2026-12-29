// Package googleauthtest is a stand-in for Google's token endpoint in tests:
// the JWT bearer grant for a service account with domain-wide delegation, as
// Google documents it. Every value it makes up is plainly synthetic.
package googleauthtest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/fakeauth"
)

// The service account the stand-in knows and the admin it may act as, in the
// made-up domain corp.test.
const (
	ServiceAccount = "discover-reader@corp-test-123456.iam.gserviceaccount.com"
	Admin          = "admin@corp.test"
)

// Issuer gives access tokens to one service account. Set its fields before it
// serves; they are not locked.
type Issuer struct {
	// ClientEmail is the service account's address, the assertion's issuer.
	ClientEmail string
	// PublicKey verifies the service account's assertions; nil checks only
	// their contents.
	PublicKey crypto.PublicKey
	// AdminEmail is the admin the service account may act as.
	AdminEmail string
	// Delegated are the scopes domain-wide delegation covers. A token request
	// to act as the admin for another is refused with unauthorized_client, as
	// Google does.
	Delegated []string

	mu     sync.Mutex
	issued int
	tokens map[string][]string
}

// NewIssuer is an issuer for ServiceAccount, acting as Admin with these scopes
// delegated.
func NewIssuer(publicKey crypto.PublicKey, delegated ...string) *Issuer {
	return &Issuer{ClientEmail: ServiceAccount, PublicKey: publicKey, AdminEmail: Admin, Delegated: delegated}
}

// Token serves POST /token.
func (i *Issuer) Token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		refuse(w, 400, "unsupported_grant_type", "Invalid grant_type.")
		return
	}
	header, claims, ok := fakeauth.VerifyJWT(r.Form.Get("assertion"), i.PublicKey)
	if !ok || claims["iss"] != i.ClientEmail || claims["aud"] != "https://oauth2.googleapis.com/token" || header["kid"] == nil {
		refuse(w, 400, "invalid_grant", "Invalid JWT Signature.")
		return
	}
	iat, _ := claims["iat"].(float64)
	exp, _ := claims["exp"].(float64)
	if exp-iat > 3600 || exp < float64(time.Now().Unix()) {
		refuse(w, 400, "invalid_grant", "Invalid JWT: Token must be a short-lived token (60 minutes) and in a reasonable timeframe.")
		return
	}
	scope, _ := claims["scope"].(string)
	scopes := strings.Fields(scope)
	// With no sub the token is for the service account itself. With one it acts
	// as that user, which only delegation allows.
	if sub, _ := claims["sub"].(string); sub != "" {
		refused := sub != i.AdminEmail
		for _, s := range scopes {
			refused = refused || !slices.Contains(i.Delegated, s)
		}
		if refused {
			refuse(w, 401, "unauthorized_client", "Client is unauthorized to retrieve access tokens using this method, or client not authorized for any of the scopes requested.")
			return
		}
	}
	i.mu.Lock()
	i.issued++
	tok := fmt.Sprintf("fake-token-%d", i.issued)
	if i.tokens == nil {
		i.tokens = map[string][]string{}
	}
	i.tokens[tok] = scopes
	i.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "scope": strings.Join(scopes, " "), "token_type": "Bearer", "expires_in": 3599})
}

// Scopes are the scopes of the token a request carries, and false when this
// issuer never gave it.
func (i *Issuer) Scopes(r *http.Request) ([]string, bool) {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	i.mu.Lock()
	defer i.mu.Unlock()
	scopes, ok := i.tokens[tok]
	return scopes, ok
}

func refuse(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": code, "error_description": description})
}

var keyCount atomic.Int64

// ServiceAccountKey makes a service account's JSON key file, as Google
// downloads one, around a fresh RSA 2048 key, so no key sits in the repository.
// It also returns the public key a stand-in checks assertions with. The key's
// id comes from a counter, not from chance. The file's token_uri points at a
// host that does not exist, which a connector must never follow.
func ServiceAccountKey(t testing.TB) (keyJSON string, public crypto.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("making a service account key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("making a service account key: %v", err)
	}
	raw, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "corp-test-123456",
		"private_key_id": fmt.Sprintf("%040x", keyCount.Add(1)),
		"private_key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":   ServiceAccount,
		"token_uri":      "https://token-uri-not-followed.invalid/token",
	})
	if err != nil {
		t.Fatalf("making a service account key: %v", err)
	}
	return string(raw), &key.PublicKey
}
