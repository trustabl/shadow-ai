package repos

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

func sesRSAKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// sesCheckJWT verifies a token's signature and claims.
func sesCheckJWT(t *testing.T, tok string, pub *rsa.PublicKey, now time.Time) {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("a JWT has 3 parts, got %d", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("bad signature: %v", err)
	}
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var h map[string]any
	_ = json.Unmarshal(hb, &h)
	if h["alg"] != "RS256" {
		t.Fatalf("alg = %v", h["alg"])
	}
	cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss      string
		Iat, Exp int64
	}
	if err := json.Unmarshal(cb, &c); err != nil {
		t.Fatal(err)
	}
	if c.Iss != "123" {
		t.Fatalf("iss = %q", c.Iss)
	}
	if c.Iat != now.Add(-60*time.Second).Unix() {
		t.Fatalf("iat = %d", c.Iat)
	}
	if c.Exp > now.Add(10*time.Minute).Unix() || c.Exp <= now.Unix() {
		t.Fatalf("exp = %d", c.Exp)
	}
}

func TestAppAuth_MintsAndRenews(t *testing.T) {
	key, pemText := sesRSAKey(t)
	clock := newFakeClock(sesStart())
	var mu sync.Mutex
	lookups, mints := 0, 0
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			t.Errorf("bad headers on %s", r.URL.Path)
		}
		sesCheckJWT(t, strings.TrimPrefix(auth, "Bearer "), &key.PublicKey, clock.Now())
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/orgs/acme/installation":
			lookups++
			w.Write([]byte(`{"id": 42}`))
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/42/access_tokens":
			mints++
			exp := clock.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"token": "inst-token-` + string(rune('0'+mints)) + `", "expires_at": "` + exp + `"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	s := newSession(passInput(t, nil, nil, nil, client), "github", clock.Now, clock.Sleep)
	a, err := newAppAuth(s, "https://api.github.test", "123", pemText)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tok1, err := a.token(ctx, "acme")
	if err != nil || tok1 != "inst-token-1" {
		t.Fatalf("token = %q, %v", tok1, err)
	}
	clock.Advance(30 * time.Minute)
	if tok, err := a.token(ctx, "acme"); err != nil || tok != tok1 {
		t.Fatalf("reuse = %q, %v", tok, err)
	}
	clock.Advance(21 * time.Minute)
	tok3, err := a.token(ctx, "acme")
	if err != nil || tok3 != "inst-token-2" {
		t.Fatalf("renew = %q, %v", tok3, err)
	}
	if lookups != 1 || mints != 2 {
		t.Fatalf("lookups %d, mints %d", lookups, mints)
	}
	a.forget()
	if _, err := a.token(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if mints != 3 {
		t.Fatalf("forget did not clear the token, mints = %d", mints)
	}
}

func TestAppAuth_BadExpiryCountsAsThirtyMinutes(t *testing.T) {
	_, pemText := sesRSAKey(t)
	clock := newFakeClock(sesStart())
	mints := 0
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Write([]byte(`{"id": 42}`))
			return
		}
		mints++
		w.Write([]byte(`{"token": "t", "expires_at": "soon"}`))
	}))
	s := newSession(passInput(t, nil, nil, nil, client), "github", clock.Now, clock.Sleep)
	a, err := newAppAuth(s, "https://api.github.test", "123", pemText)
	if err != nil {
		t.Fatal(err)
	}
	a.token(context.Background(), "acme")
	clock.Advance(19 * time.Minute)
	a.token(context.Background(), "acme")
	if mints != 1 {
		t.Fatalf("mints = %d, want 1", mints)
	}
	clock.Advance(2 * time.Minute)
	a.token(context.Background(), "acme")
	if mints != 2 {
		t.Fatalf("mints = %d, want 2", mints)
	}
}

func TestAppAuth_RefusesNonRSAKey(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(ec)
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	s := newSession(passInput(t, nil, nil, nil, nil), "github", nil, nil)
	for name, text := range map[string]string{"p256": ecPEM, "garbage": "not a key"} {
		_, err := newAppAuth(s, "https://api.github.test", "123", text)
		if err == nil || err.Error() != "the GitHub App key must be an RSA private key in PEM" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestAppAuth_ErrorsHoldNoToken(t *testing.T) {
	_, pemText := sesRSAKey(t)
	clock := newFakeClock(sesStart())
	var sentJWT string
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sentJWT = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Method == http.MethodGet {
			w.Write([]byte(`{"id": 42}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message": "bad credentials ` + sentJWT + `"}`))
	}))
	s := newSession(passInput(t, nil, nil, nil, client), "github", clock.Now, clock.Sleep)
	a, err := newAppAuth(s, "https://api.github.test", "123", pemText)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.token(context.Background(), "acme")
	var p *connector.Problem
	if !errors.As(err, &p) || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("err = %v", err)
	}
	if sentJWT == "" || strings.Contains(err.Error(), sentJWT) || strings.Contains(err.Error(), "Bearer") {
		t.Fatalf("the error holds a token: %v", err)
	}
}

func TestAppAuth_NotInstalled(t *testing.T) {
	_, pemText := sesRSAKey(t)
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	s := newSession(passInput(t, nil, nil, nil, client), "github", nil, nil)
	a, _ := newAppAuth(s, "https://api.github.test", "123", pemText)
	_, err := a.token(context.Background(), "acme")
	var p *connector.Problem
	if !errors.As(err, &p) || p.Code != connector.CodeMissingPermission {
		t.Fatalf("err = %v", err)
	}
}

// A token is asked for read access only, and for more than the two permissions
// the code scan needs only when the installation already holds it: GitHub
// refuses the whole token otherwise, so an App set up before would stop working.
func TestAppAuth_AsksForReadOnly(t *testing.T) {
	key, pemText := sesRSAKey(t)
	for name, tc := range map[string]struct{ holds, want map[string]string }{
		"an App set up for the code scan": {nil,
			map[string]string{"contents": "read", "metadata": "read"}},
		"an App that can do more": {map[string]string{permApps: "write", permAlerts: "read", "members": "write", "actions": "read"},
			map[string]string{"contents": "read", "metadata": "read", permApps: "read", permAlerts: "read"}},
	} {
		clock := newFakeClock(sesStart())
		f := newFakeGitHub(t, clock)
		f.AppID, f.AppKey, f.Holds = "123", key, tc.holds
		f.Orgs["acme"] = []fakeRepo{{Name: "a"}}
		h := githubTestOpen(t, f, clock,
			map[string]string{"orgs": "acme", "app_id": "123"}, map[string]string{"private_key": pemText})
		if _, err := h.gitAuth(context.Background(), orgRepo{Org: "acme"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var body string
		for _, s := range f.Seen() {
			if s.Call == "POST /app/installations/{id}/access_tokens" {
				body = s.Body
				if s.Header.Get("Content-Type") != "application/json" {
					t.Errorf("%s: content type = %q", name, s.Header.Get("Content-Type"))
				}
			}
		}
		var got struct {
			Permissions map[string]string `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("%s: body = %q: %v", name, body, err)
		}
		if !maps.Equal(got.Permissions, tc.want) {
			t.Errorf("%s: asked for %v, want %v", name, got.Permissions, tc.want)
		}
	}
}
