package pseudonym

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// Domain is the mail domain of every replaced address. Names under .invalid are
// reserved, so nobody has the address.
const Domain = "pseudonymized.invalid"

// The kinds of stand-in. Each has a key of its own, in effect: the same text as
// an address and as a machine's name gives two stand-ins that share nothing.
const (
	kindAddress = "address"
	kindName    = "name"
	kindMachine = "machine"
	kindID      = "id"
	kindDigest  = "digest"
	kindAgent   = "agent"
	kindDevice  = "device"
	kindSymbol  = "symbol"
	kindText    = "text"
)

// letters are what a stand-in is written in. With no vowel it spells no word and
// no name, and with no digit nothing takes it for a password.
const letters = "bcdfghjklmnpqrstvwxz"

// lettersLen gives 20^12 stand-ins: among a million people the chance that two
// share one is about one in ten thousand.
const lettersLen = 12

// standIn is a stand-in as it is written in a text.
var standIn = regexp.MustCompile(`\b(?:p|m|id)-[` + letters + `]{12}(?:@` + regexp.QuoteMeta(Domain) + `)?`)

// sum is the keyed hash every stand-in is cut from.
func (k Key) sum(kind, value string, block byte) []byte {
	mac := hmac.New(sha256.New, []byte(k.text))
	mac.Write([]byte(kind))
	mac.Write([]byte{0, block})
	mac.Write([]byte(value))
	return mac.Sum(nil)
}

// word is the letters that stand for value.
func (k Key) word(kind, value string) string {
	out := make([]byte, 0, lettersLen)
	for block := byte(0); ; block++ {
		for _, b := range k.sum(kind, value, block) {
			// 240 is a whole number of alphabets, so every letter is as likely.
			if b >= 240 {
				continue
			}
			out = append(out, letters[int(b)%len(letters)])
			if len(out) == lettersLen {
				return string(out)
			}
		}
	}
}

// hex is n hexadecimal characters, at most 64, that stand for value.
func (k Key) hex(kind, value string, n int) string {
	return hex.EncodeToString(k.sum(kind, value, 0))[:n]
}

// address stands for a person's address.
func (k Key) address(a string) string {
	return "p-" + k.word(kindAddress, strings.ToLower(a)) + "@" + Domain
}

// name stands for an account, or for a name in a text. Every spelling of one
// name gives one stand-in.
func (k Key) name(n string) string {
	s := squeeze(n)
	if s == "" {
		s = n
	}
	return "p-" + k.word(kindName, s)
}

// localSuffix ends the name a machine gives itself on a local network.
var localSuffix = regexp.MustCompile(`\.(?:local|lan|home|internal|localdomain|home\.arpa)$`)

// machine stands for a machine's name. The ending a machine adds on its own
// network stays, so the machine is still the one another source names without it.
func (k Key) machine(m string) string {
	m = strings.ToLower(m)
	suffix := localSuffix.FindString(m)
	return "m-" + k.word(kindMachine, strings.TrimSuffix(m, suffix)) + suffix
}

// guid is how Microsoft and others write an id.
var guid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// id stands for the id a vendor gave a person, a machine or a record of one. An
// address stays an address and a GUID a GUID, so a key that needs one takes it.
func (k Key) id(v string) string {
	switch {
	case wholeAddress.MatchString(v):
		return k.address(v)
	case guid.MatchString(v):
		h := k.hex(kindID, strings.ToLower(v), 32)
		return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	}
	return "id-" + k.word(kindID, v)
}

// digest stands for a SHA-256 of something that names a person or a machine. A
// hash of a short serial number can be found by trying every serial, and this one
// cannot without the key.
func (k Key) digest(v string) string { return k.hex(kindDigest, v, 64) }

// agentID and deviceID stand for the ids the report makes from a key.
func (k Key) agentID(v string) string  { return "dsc_" + k.hex(kindAgent, v, 16) }
func (k Key) deviceID(v string) string { return "dev_" + k.hex(kindDevice, v, 16) }

// symbol stands for the id of an agent in a file, which is a hash of its name.
func (k Key) symbol(v string) string { return "agt_" + k.hex(kindSymbol, v, 8) }

// whole stands for a value that its field no longer takes with names replaced in
// it, which happens when it gets too long.
func (k Key) whole(v string) string { return "p-" + k.word(kindText, v) }
