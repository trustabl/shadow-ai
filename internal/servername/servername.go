// Package servername turns the name somebody gave an MCP server into one that a
// report can show. The scans and the sources that hear of servers by the names people
// gave them share it, so one server has one name in all of them.
package servername

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/trustabl/shadow-ai/schema"
)

// onDisk finds a path on a machine: a slash that no name comes before, as in a
// path from the root, a drive, a home folder or the current folder; the folder
// that holds the home folders; or a program file two folders down. A name of two
// parts that ends the same way, such as acme/next.js, is a repository.
var onDisk = regexp.MustCompile(`(?i)(?:^|[^\pL\pN_-])/|(?:^|/)(?:users|home)/|/.*/[^/]*\.(?:[cm]?[jt]s|py|rb|jar|sh|ps1|bat|cmd|exe|json)$`)

// OnDisk reports whether name looks like a path on a machine. A path can hold the name
// of a person's home folder, so a report never shows one as the name of something.
func OnDisk(name string) bool { return onDisk.MatchString(name) }

// Token is an MCP server's name as a touch holds it, or blank when none
// fits. People name servers, so a name can be an address, of which only the host
// is kept, or a path on a machine, which is not used at all. It can hold spaces,
// which a touch does not take: each run of what it does not take becomes a hyphen.
func Token(name string) string {
	const marks = "._:/@+-"
	name = strings.ReplaceAll(strings.TrimSpace(name), "\u2019", "'")
	if strings.Contains(name, "://") {
		u, err := url.Parse(name)
		// An @ in the path is a password with a slash in it, so what looks like the
		// host is a part of that.
		if err != nil || u.Scheme == "file" || strings.Contains(u.Path, "@") {
			return ""
		}
		name = strings.ToLower(u.Hostname())
	}
	if OnDisk(name) {
		return ""
	}
	fits := func(v string) bool {
		_, leftOut := schema.KeepEvidenceValues("platform_record", "connectors", []string{"mcp:" + v})
		return leftOut == 0 && schema.KeepTouch("mcp_server", v)
	}
	if fits(name) {
		return name
	}
	if !schema.KeepTouch("tool", name) {
		return ""
	}
	clean := strings.Join(strings.FieldsFunc(name, func(r rune) bool { return !plain(r) && !strings.ContainsRune(marks, r) }), "-")
	if clean = strings.TrimLeft(clean, marks); !fits(clean) {
		return ""
	}
	return clean
}

// plain reports whether r is a letter or a digit of ASCII.
func plain(r rune) bool {
	return r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
