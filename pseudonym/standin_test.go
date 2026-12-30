package pseudonym

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func TestStandIns(t *testing.T) {
	k := testKey(t)
	const serialKey = "device-serial:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	same := []struct{ name, a, b string }{
		{"an address in capitals", k.address("Dana@Corp.test"), k.address("dana@corp.test")},
		{"a name in other spellings", k.name("Dana.Smith"), k.name("dana smith")},
		{"a machine in capitals", k.machine("WIN-0077"), k.machine("win-0077")},
		{"a machine on its own network", k.machine("sams-macbook-pro") + ".local", k.machine("Sams-MacBook-Pro.local")},
		{"a GUID in capitals", k.id("4F1D2C3B-5A6E-4D7C-9B8A-1E2F3A4B5C6D"), k.id("4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d")},
	}
	for _, c := range same {
		if c.a != c.b {
			t.Errorf("%s: %s and %s", c.name, c.a, c.b)
		}
	}
	// One value of each kind: they share nothing, and another key gives others.
	other := NewKey()
	seen := map[string]bool{}
	for _, key := range []Key{k, other} {
		for _, s := range []string{key.address("dana@corp.test"), key.name("dana"), key.machine("dana"), key.id("dana"), key.whole("dana")} {
			if !standIn.MatchString(s) || strings.Contains(s, "dana") {
				t.Errorf("%s is no stand-in", s)
			}
			letters := strings.TrimSuffix(s[strings.Index(s, "-")+1:], "@"+Domain)
			if len(letters) != lettersLen || strings.ContainsAny(letters, "aeiou0123456789") {
				t.Errorf("%s is not %d letters with no vowel and no digit", s, lettersLen)
			}
			if seen[letters] {
				t.Errorf("%s stands for two things", letters)
			}
			seen[letters] = true
		}
	}
	// Each still has the form its field needs.
	for name, ok := range map[string]bool{
		"an address key": validKey("email:" + k.address("dana@corp.test")),
		"a machine key":  validKey("device-name:" + k.machine("Sams-MacBook-Pro.local")),
		"a serial key":   validKey("device-serial:" + k.digest(serialKey)),
		"a directory id": validKey("entra-object:" + k.id("4f1d2c3b-5a6e-4d7c-9b8a-1e2f3a4b5c6d")),
		"a signature":    validKey("sig:cursor@" + k.deviceID("dev_0123456789abcdef")),
		"an MDM id":      validKey("device-mdm:fleet:" + k.id("201")),
	} {
		if !ok {
			t.Errorf("%s made of a stand-in is no key", name)
		}
	}
	// What a hash of a guess gives is not in the report.
	if k.digest(serialKey) == strings.TrimPrefix(serialKey, "device-serial:") {
		t.Error("the hash of a serial number stays")
	}
}

func validKey(k string) bool { _, ok := schema.ParseKey(k); return ok }
