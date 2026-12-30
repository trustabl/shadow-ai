package a2acards

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/trustabl/shadow-ai/connectors/a2acards/jcs"
)

// RS256 and EdDSA keys read from their JWKs and check their own signatures only; a
// key never checks a signature of another algorithm.
func TestVerifySignature_RS256AndEdDSA(t *testing.T) {
	input := []byte("protected.payload")
	b64 := base64.RawURLEncoding.EncodeToString
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	must(err)
	rsaKey, err := jwk{Kty: "RSA", N: b64(rk.N.Bytes()), E: b64(big.NewInt(int64(rk.E)).Bytes())}.public()
	must(err)
	sum := sha256.Sum256(input)
	rsaSig, err := rsa.SignPKCS1v15(rand.Reader, rk, crypto.SHA256, sum[:])
	must(err)
	if !verifySignature("RS256", rsaKey, input, rsaSig) {
		t.Error("a good RS256 signature failed")
	}
	if verifySignature("RS256", rsaKey, []byte("protected.other"), rsaSig) {
		t.Error("an RS256 signature held for other input")
	}
	if verifySignature("ES256", rsaKey, input, rsaSig) {
		t.Error("an RSA key checked an ES256 signature")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	edKey, err := jwk{Kty: "OKP", Crv: "Ed25519", X: b64(pub)}.public()
	must(err)
	edSig := ed25519.Sign(priv, input)
	if !verifySignature("EdDSA", edKey, input, edSig) {
		t.Error("a good EdDSA signature failed")
	}
	if verifySignature("RS256", edKey, input, edSig) {
		t.Error("an Ed25519 key checked an RS256 signature")
	}
	if verifySignature("none", edKey, input, nil) {
		t.Error("alg none held")
	}

	small, err := rsa.GenerateKey(rand.Reader, 1024)
	must(err)
	if _, err = (jwk{Kty: "RSA", N: b64(small.N.Bytes()), E: b64(big.NewInt(int64(small.E)).Bytes())}).public(); err == nil {
		t.Error("an RSA key under 2048 bits was accepted")
	}
}

// A card signed in an algorithm the connector does not check reads as unverifiable,
// never failed: A2A's reference SDK signs with PS256 as readily as with ES256, and a
// card its own host signed that way is not a changed card. Its key set is not fetched.
func TestSync_AnAlgorithmItDoesNotCheckIsUnverifiable(t *testing.T) {
	h := newHost(t)
	h.card = sampleCard(h.URL)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(h.card)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := jcs.CardPayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	header, err := json.Marshal(map[string]string{"alg": "PS256", "typ": "JOSE", "kid": "key-1",
		"jku": h.URL + "/.well-known/jwks.json"})
	if err != nil {
		t.Fatal(err)
	}
	protected := b64(header)
	sum := sha256.Sum256([]byte(protected + "." + b64(payload)))
	sig, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], nil)
	if err != nil {
		t.Fatal(err)
	}
	h.card["signatures"] = []any{map[string]any{"protected": protected, "signature": b64(sig)}}
	if h.keys, err = json.Marshal(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "key-1",
		"alg": "PS256", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}}); err != nil {
		t.Fatal(err)
	}

	out := syncWith(t, []string{h.URL}, nil)
	if len(out.Observations) != 1 {
		t.Fatalf("%d observations", len(out.Observations))
	}
	if got := out.Observations[0].Evidence["signature"]; got != SignatureUnverifiable {
		t.Errorf("signature %v, want %s", got, SignatureUnverifiable)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, asked := range h.asked {
		if asked == "GET /.well-known/jwks.json" {
			t.Error("the key set was fetched for a signature it does not check")
		}
	}
}
