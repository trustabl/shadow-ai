// Package devicekit holds what the sources that list a company's machines
// share: how a machine is named, keyed and dated. Every source writes the same
// key for the same machine, so a machine two sources list is one machine.
package devicekit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	maxName = 253
	// earliestYear is the oldest year a report time is believed. A server can
	// give a zero time for a machine that never reported.
	earliestYear = 2020
)

// Name is the name of a machine: the first of the names a source gives it that
// the report takes as written (lower case, one trailing dot cut), then the
// first of them cleaned up.
func Name(raws ...string) (string, bool) {
	var plain, clean []string
	for _, raw := range raws {
		n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		plain = append(plain, n)
		clean = append(clean, sanitizeName(n))
	}
	for _, n := range append(plain, clean...) {
		if n == "" {
			continue
		}
		if _, ok := schema.ParseKey("device-name:" + n); ok {
			return n, true
		}
	}
	return "", false
}

// sanitizeName turns each rune outside a-z, 0-9, dot, underscore and hyphen
// into a hyphen, cuts leading characters that are not a letter or digit and
// keeps at most maxName bytes.
func sanitizeName(n string) string {
	var sb strings.Builder
	for _, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			sb.WriteRune(r)
		default:
			sb.WriteByte('-')
		}
	}
	s := strings.TrimLeft(sb.String(), "._-")
	if len(s) > maxName {
		s = s[:maxName]
	}
	return s
}

// Keys are a machine's keys, sorted, each once. A blank one is left out.
func Keys(keys ...string) []string {
	out := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return k == "" })
	sort.Strings(out)
	return slices.Compact(out)
}

// SerialKey is the key of a hardware serial: its hash, upper-cased and trimmed
// first, so every source writes the same key. It is empty for a serial that is
// blank or a placeholder.
func SerialKey(b *signatures.Bundle, raw string) string {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" || b.IsJunkDeviceValue(raw) {
		return ""
	}
	return "device-serial:" + hashHex(v)
}

// UUIDKey is the key of a hardware UUID: its hash, lower-cased and trimmed
// first. It is empty for a UUID that is blank or a placeholder.
func UUIDKey(b *signatures.Bundle, raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || allF(v) || b.IsJunkDeviceValue(raw) {
		return ""
	}
	return "device-uuid:" + hashHex(v)
}

// allF reports whether a UUID is only Fs and dashes, the placeholder some
// firmware writes.
func allF(v string) bool {
	return strings.Trim(v, "f-") == "" && strings.Contains(v, "f")
}

func hashHex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

var (
	dottedNumber = regexp.MustCompile(`\d+(?:\.\d+)+`)
	anyNumber    = regexp.MustCompile(`\d+`)
)

// OSVersion is the version the report takes from an OS version string: the
// string itself, else its first dotted number, else its first number.
func OSVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	for _, c := range []string{v, dottedNumber.FindString(v), anyNumber.FindString(v)} {
		if c != "" && schema.KeepEvidenceValue("installed_app", "version", c) {
			return c
		}
	}
	return ""
}

// ObservedAt is the first of raws that is a real time, as UTC to the second.
// A time that does not parse or is before 2020 is passed over, and one after
// now becomes now. With none left it is now.
func ObservedAt(now time.Time, raws ...string) string {
	const layout = "2006-01-02T15:04:05Z"
	for _, raw := range raws {
		t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
		if err != nil || t.Year() < earliestYear {
			continue
		}
		if t.After(now) {
			t = now
		}
		return t.UTC().Format(layout)
	}
	return now.UTC().Format(layout)
}

// Dedupe keeps one of each identical observation of a machine and sorts them
// by fingerprint, then by evidence.
func Dedupe(in []schema.Observation) []schema.Observation {
	type entry struct {
		obs      schema.Observation
		evidence string
	}
	seen := map[string]bool{}
	var entries []entry
	for _, o := range in {
		raw, err := json.Marshal(o)
		if err != nil || seen[string(raw)] {
			continue
		}
		seen[string(raw)] = true
		ev, _ := json.Marshal(o.Evidence)
		entries = append(entries, entry{o, string(ev)})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].obs.Fingerprint != entries[j].obs.Fingerprint {
			return entries[i].obs.Fingerprint < entries[j].obs.Fingerprint
		}
		return entries[i].evidence < entries[j].evidence
	})
	out := make([]schema.Observation, len(entries))
	for i, e := range entries {
		out[i] = e.obs
	}
	return out
}
