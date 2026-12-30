package a2acards

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/url"

	"github.com/trustabl/shadow-ai/connector"
)

// The signature states a card's evidence names.
const (
	SignatureNone         = "unsigned"
	SignatureVerified     = "verified"
	SignatureFailed       = "failed"
	SignatureUnverifiable = "unverifiable"
)

type cardSignature struct {
	Protected string `json:"protected"`
	Signature string `json:"signature"`
}

type jwsHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Jku string `json:"jku"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// verify checks a card's signatures as the A2A specification signs them (8.4): a JWS
// over the card in RFC 8785 form without its signatures, the key named by kid in the
// set at jku. Only a key set on the card's own host is fetched, over https unless the
// client sends plain HTTP (a test fake), since a jku elsewhere is a host the card's
// author chose. It answers verified when one signature holds, failed when every
// signature that could be checked did not, unverifiable when none could be checked,
// and unsigned when there are none. A signature in an algorithm outside checkedAlgs
// cannot be checked, so its key set is not fetched for it.
//
// Verified says the card is the one its host's key signed, not who wrote it: the
// key comes from the same host. The state is what this read found, so a key set that
// cannot be fetched makes a read unverifiable, and a passing outage shows as a change.
// At most maxSignatures are checked, each key set fetched once a read.
//
// What is signed is the card without its signatures and empty values, in RFC 8785
// form (jcs.CardPayload). A signature is checked against the card as served, and
// against the card read as A2A 1.0's types (cardform.go): A2A's reference SDK serves a
// card that also offers 0.3 with 0.3's fields beside the 1.0 ones it signed.
func (r *reader) verify(ctx context.Context, cardURL *url.URL, raw []byte, sigs []cardSignature) string {
	if len(sigs) == 0 {
		return SignatureNone
	}
	if len(sigs) > maxSignatures {
		sigs = sigs[:maxSignatures]
	}
	signed := payloads(raw)
	if len(signed) == 0 {
		return SignatureFailed
	}
	checked := false
	sets := map[string]keySet{}
	for _, s := range sigs {
		protected, err := base64.RawURLEncoding.DecodeString(s.Protected)
		if err != nil {
			continue
		}
		var h jwsHeader
		if json.Unmarshal(protected, &h) != nil || h.Jku == "" || !checkedAlgs[h.Alg] {
			continue
		}
		key, err := r.key(ctx, cardURL, h, sets)
		if err != nil {
			continue
		}
		sig, err := base64.RawURLEncoding.DecodeString(s.Signature)
		if err != nil {
			checked = true
			continue
		}
		checked = true
		for _, payload := range signed {
			input := s.Protected + "." + base64.RawURLEncoding.EncodeToString(payload)
			if verifySignature(h.Alg, key, []byte(input), sig) {
				return SignatureVerified
			}
		}
	}
	if checked {
		return SignatureFailed
	}
	return SignatureUnverifiable
}

// maxSignatures is how many of a card's signatures are checked: A2A cards carry one,
// and each may cost a key set's fetch.
const maxSignatures = 4

// keySet is a key set as one read fetched it, or why it could not.
type keySet struct {
	keys []jwk
	err  error
}

// key finds the key a signature names, in a key set on the card's own host, fetching
// each set once a read.
func (r *reader) key(ctx context.Context, cardURL *url.URL, h jwsHeader, sets map[string]keySet) (crypto.PublicKey, error) {
	set, fetched := sets[h.Jku]
	if !fetched {
		set.keys, set.err = r.keySet(ctx, cardURL, h.Jku)
		sets[h.Jku] = set
	}
	if set.err != nil {
		return nil, set.err
	}
	for _, k := range set.keys {
		if k.Kid == h.Kid {
			return k.public()
		}
	}
	return nil, errors.New("no key of that id")
}

func (r *reader) keySet(ctx context.Context, cardURL *url.URL, raw string) ([]jwk, error) {
	jku, err := url.Parse(raw)
	if err != nil || !connector.SameOrigin(cardURL.String(), raw) || jku.User != nil {
		return nil, errors.New("the key set is not on the card's host")
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if _, err := r.client.GetJSON(ctx, connector.Request{URL: jku.String(), Template: "/.well-known/jwks.json",
		API: apiName, MaxBody: maxKeySet}, &set); err != nil {
		return nil, err
	}
	return set.Keys, nil
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

func (k jwk) public() (crypto.PublicKey, error) {
	switch {
	case k.Kty == "EC" && k.Crv == "P-256":
		x, err1 := b64(k.X)
		y, err2 := b64(k.Y)
		if err1 != nil || err2 != nil || len(x) != 32 || len(y) != 32 {
			return nil, errors.New("a P-256 key not in base64url, or of the wrong size")
		}
		// The uncompressed point: 4, then X and Y. The parse checks it is on the curve.
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	case k.Kty == "RSA":
		n, err1 := b64(k.N)
		e, err2 := b64(k.E)
		if err1 != nil || err2 != nil || len(n) < 256 {
			return nil, errors.New("an RSA key under 2048 bits or not in base64url")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	case k.Kty == "OKP" && k.Crv == "Ed25519":
		x, err := b64(k.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			return nil, errors.New("an Ed25519 key of the wrong size")
		}
		return ed25519.PublicKey(x), nil
	}
	return nil, errors.New("a key type this does not check")
}

// checkedAlgs are the JWS algorithms verifySignature checks. A signature in another
// one, such as the PS256 that A2A's reference SDK also signs with, is never checked:
// it leaves a card unverifiable, not failed, since a card its own host signed that
// way has not been changed.
var checkedAlgs = map[string]bool{"ES256": true, "RS256": true, "EdDSA": true}

// verifySignature checks a JWS signature of ES256, RS256 or EdDSA.
func verifySignature(alg string, key crypto.PublicKey, input, sig []byte) bool {
	switch alg {
	case "ES256":
		pub, ok := key.(*ecdsa.PublicKey)
		if !ok || len(sig) != 64 {
			return false
		}
		sum := sha256.Sum256(input)
		return ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	case "RS256":
		pub, ok := key.(*rsa.PublicKey)
		if !ok {
			return false
		}
		sum := sha256.Sum256(input)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil
	case "EdDSA":
		pub, ok := key.(ed25519.PublicKey)
		return ok && ed25519.Verify(pub, input, sig)
	}
	return false
}
