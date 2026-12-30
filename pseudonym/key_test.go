package pseudonym

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestParseKey(t *testing.T) {
	for _, text := range []string{testKeyText, "  " + testKeyText + "\r\n", "Correct-horse_battery/staple+0042=="} {
		k, err := ParseKey(text)
		if err != nil || k.Reveal() != strings.TrimSpace(text) || k.IsZero() {
			t.Errorf("ParseKey(%q): %v", text, err)
		}
	}
	for text, want := range map[string]error{
		"": ErrShortKey, "   ": ErrShortKey, testKeyText[:31]: ErrShortKey,
		"a phrase of several words is not one": ErrBadKey, testKeyText + "\x00x": ErrBadKey,
	} {
		k, err := ParseKey(text)
		if !errors.Is(err, want) || !k.IsZero() {
			t.Errorf("ParseKey(%q) gave %v, want %v", text, err, want)
		}
		if text = strings.TrimSpace(text); text != "" && strings.Contains(err.Error(), text) {
			t.Errorf("the error holds the key: %v", err)
		}
	}
}

func TestNewKey(t *testing.T) {
	a, b := NewKey(), NewKey()
	if a == b {
		t.Error("two new keys are the same")
	}
	if again, err := ParseKey(a.Reveal()); err != nil || again != a {
		t.Errorf("a new key does not read back: %v", err)
	}
}

// A key hides itself, however somebody prints it.
func TestKey_NeverPrints(t *testing.T) {
	k := testKey(t)
	in := struct {
		Key  Key
		At   *Key
		List []Key
	}{k, &k, []Key{k}}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T"} {
		fmt.Fprintf(&out, verb+" "+verb+" "+verb+"\n", k, &k, in)
	}
	fmt.Fprintln(&out, k, in, errors.Join(fmt.Errorf("with %v", k)))
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	out.Write(raw)
	log := slog.New(slog.NewJSONHandler(&out, nil))
	log.Info("a run", "key", k, "at", &k, "in", in)
	slog.New(slog.NewTextHandler(&out, nil)).Info("a run", "key", k, "in", in)
	for _, piece := range []string{testKeyText, testKeyText[:16], fmt.Sprintf("%x", testKeyText)} {
		if strings.Contains(out.String(), piece) {
			t.Fatalf("the key shows in %s", out.String())
		}
	}
	if !strings.Contains(out.String(), hidden) {
		t.Error("nothing says that the key is hidden")
	}
}
