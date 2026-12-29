// Package platform holds what the platform connectors share.
package platform

import (
	"errors"
	"net/url"
	"strings"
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
// It never repeats the address.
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
	u, err := url.Parse(v)
	if err != nil {
		return "is not a valid address"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "must start with https:// or http://"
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

// Record is the evidence of one record of a platform: its id there, the instance
// it is on, and lists such as its tools and connectors. A value the schema does
// not take is left out and counted, so that one odd name never costs the record.
func Record(platform, id, environment string, lists map[string][]string) (evidence schema.Evidence, leftOut int) {
	const kind = "platform_record"
	evidence = schema.Evidence{"kind": kind, "platform": platform, "agent_id": id}
	if schema.KeepEvidenceValue(kind, "environment", environment) {
		evidence["environment"] = environment
	} else {
		leftOut++
	}
	for field, values := range lists {
		kept, left := schema.KeepEvidenceValues(kind, field, values)
		leftOut += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	return evidence, leftOut
}
