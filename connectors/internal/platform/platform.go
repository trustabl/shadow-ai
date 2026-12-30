// Package platform holds what the platform connectors share.
package platform

import (
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

// GapReason is the reason for a gap that err caused: budget_spent when the
// pass's request budget ran out, else the error's problem code, such as
// missing_permission or unreachable.
func GapReason(err error) string {
	if err == nil {
		return connector.CodePartial
	}
	if errors.Is(err, connector.ErrBudgetSpent) {
		return connector.CodeBudgetSpent
	}
	return connector.ProblemOf(err).Code
}

// PlainAllowed reports whether c sends plain http, which only a client made
// for tests does. A reader allows a loopback address or an http link only
// then.
func PlainAllowed(c *connector.Client) bool {
	if c == nil {
		return false
	}
	_, err := c.BaseURL("http://plain.invalid")
	return err == nil
}

// CheckURL says what is wrong with the address of a server the user runs, or "".
// It never repeats the address. It lets plain http pass, for the stand-in
// servers of tests: connector.Client.CheckAddresses refuses that for everyone else.
func CheckURL(v string) string {
	if v == "" {
		return "must not be empty"
	}
	if strings.ContainsAny(v, "?#") {
		return "must not hold a query or fragment"
	}
	for _, r := range v {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "must not hold spaces or control characters"
		}
	}
	if !strings.Contains(v, "://") {
		return "must start with https://"
	}
	u, err := url.Parse(v)
	if err != nil {
		return "is not a valid address"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "must start with https://"
	}
	if u.Host == "" || u.Hostname() == "" {
		return "must name a host"
	}
	if u.User != nil {
		return "must not hold a user name or password"
	}
	return ""
}

// maxToken is the longest API token CheckToken takes, in bytes.
const maxToken = 4096

// CheckToken says what is wrong with an API token, or "". It never repeats it.
func CheckToken(v string) string {
	if v == "" {
		return "must not be empty"
	}
	if len(v) > maxToken {
		return "is too long"
	}
	for _, r := range v {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "must be one line with no spaces"
		}
	}
	return ""
}

// Instance names the server a base URL leads to: its host, and the path prefix it
// is served under when it has one. Two servers on one host under different
// prefixes are different servers.
func Instance(base *url.URL) string {
	name := strings.ToLower(base.Host)
	if prefix := strings.Trim(base.Path, "/"); prefix != "" {
		name += "/" + strings.ToLower(prefix)
	}
	return name
}

// Place is where a record is: the server, and after it the first of names that the
// report takes there, such as the team that owns the record. People write spaces and
// punctuation in a team's name, which the report does not take, so each run of them
// becomes a hyphen.
func Place(instance string, names ...string) string {
	for _, name := range names {
		words := strings.FieldsFunc(name, func(r rune) bool {
			return r <= unicode.MaxASCII && !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '_'
		})
		at := instance + "/" + strings.Join(words, "-")
		if len(words) > 0 && schema.KeepEvidenceValue(recordKind, "environment", at) {
			return at
		}
	}
	return instance
}

const recordKind = "platform_record"

// Record is what every observation of a record of a platform has in common: its id
// there, the server it is on, where it is, and lists such as its tools and
// connectors. A value the schema does not take is left out and counted, so that one
// odd name never costs the record. It reports false for an id the schema does not
// take, since nothing can be said of that record.
func Record(platform, instance, id, place string, now time.Time, lists map[string][]string) (o schema.Observation, leftOut int, ok bool) {
	fingerprint := "platform:" + platform + ":" + instance + "/" + id
	if _, ok := schema.ParseKey(fingerprint); !ok || !schema.KeepEvidenceValue(recordKind, "agent_id", id) {
		return schema.Observation{}, 1, false
	}
	evidence := schema.Evidence{"kind": recordKind, "platform": platform, "agent_id": id}
	if schema.KeepEvidenceValue(recordKind, "environment", place) {
		evidence["environment"] = place
	} else {
		leftOut++
	}
	for field, values := range lists {
		kept, left := schema.KeepEvidenceValues(recordKind, field, values)
		leftOut += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	return schema.Observation{
		Source:      "platform:" + platform,
		ObservedAt:  now.UTC().Format(time.RFC3339),
		Fingerprint: fingerprint,
		Evidence:    evidence,
		Keys:        []string{fingerprint},
	}, leftOut, true
}

// Listed counts a listing that was read and names the gap of one that was not read
// in full: cut is the gap's reason, or "". It reports whether it was.
func Listed(out *connector.Output, gap string, rows int, cut string, err error) bool {
	out.Read += rows
	switch {
	case err != nil:
		out.AddGap(gap, GapReason(err))
		return false
	case cut != "":
		out.AddGap(gap, cut)
		return false
	}
	out.Read++
	return true
}
