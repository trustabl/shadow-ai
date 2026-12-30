package pseudonym

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// KeyVariable is the variable that gives a run its key. Only the command reads
// it: no connector and no program that a run starts gets it.
const KeyVariable = "TRUSTABL_PSEUDONYM_KEY"

// MinKeyLen is the fewest characters a key may have. A shorter one could be
// found by trying.
const MinKeyLen = 32

// ErrShortKey is why ParseKey refuses a text. It never holds the text.
var ErrShortKey = fmt.Errorf("a pseudonym key needs at least %d characters", MinKeyLen)

// ErrBadKey is why ParseKey refuses a text of the right length.
var ErrBadKey = errors.New("a pseudonym key takes letters, digits and punctuation, with no spaces")

// hidden is what a Key shows in place of its text.
const hidden = "[hidden]"

// Key is the secret the stand-ins are made with. Whoever has it can make the
// stand-in of any name and look for it in a report, so it prints, logs and
// marshals as [hidden].
type Key struct{ text string }

// NewKey makes a random key.
func NewKey() Key {
	var b [32]byte
	_, _ = rand.Read(b[:]) // it never fails: the program stops first
	return Key{hex.EncodeToString(b[:])}
}

// ParseKey reads a key from its text, as Reveal gives it or as somebody chose it.
func ParseKey(text string) (Key, error) {
	text = strings.TrimSpace(text)
	if len(text) < MinKeyLen {
		return Key{}, ErrShortKey
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return Key{}, ErrBadKey
	}
	return Key{text}, nil
}

// Reveal is the key's text, to be kept where only its owner can read it.
func (k Key) Reveal() string { return k.text }

// IsZero reports whether there is no key.
func (k Key) IsZero() bool { return k.text == "" }

// String hides the key.
func (Key) String() string { return hidden }

// GoString hides the key.
func (Key) GoString() string { return hidden }

// Format hides the key for every verb.
func (Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, hidden) }

// LogValue hides the key in structured logs.
func (Key) LogValue() slog.Value { return slog.StringValue(hidden) }

// MarshalText hides the key.
func (Key) MarshalText() ([]byte, error) { return []byte(hidden), nil }
