// Package parts holds pure readers that turn the configuration of Claude Code,
// Codex, Cursor, Gemini CLI and GitHub Copilot (settings, policies, hooks,
// skills, subagents, plugins and MCP servers) into names and declared
// settings. A reader takes bytes or an already decoded document and never
// touches a file.
//
// What a reader returns is limited to names, tool lists, declared flags, hook
// events and the id of a known program. It never keeps a skill or subagent
// body, a hook command line, an MCP server's environment, headers or
// arguments (other than the package a launcher runs).
//
// The package does not import the signatures bundle. Callers hand in a
// ProgramFunc that maps a command line to a bundle program id.
package parts

import (
	"regexp"
	"sort"
	"strings"
)

// ProgramFunc maps a hook command line to the id of a program the bundle
// knows. It returns id "" when the bundle does not know the command. trustabl
// is true when the program is Trustabl's own.
type ProgramFunc func(command string) (id string, trustabl bool)

// Hook is one declared hook handler. The command line is never stored.
type Hook struct {
	Event, Handler, Matcher string // Handler is command, http, mcp_tool, prompt or agent
	Program                 string // bundle id, "other" for an unknown command, "" for other handlers
	Trustabl                bool
	Async                   bool // runs in the background, so it can stop nothing
	Off                     bool // switched off by name in the client's own settings
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func stringList(v any) []string {
	l, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, e := range l {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// A host name has letters, digits, ".", "-" and "_"; an IPv6 address is
// written in brackets.
var (
	hostRe = regexp.MustCompile(`^[a-z0-9._-]{1,253}$`)
	ipv6Re = regexp.MustCompile(`^[a-f0-9:.]{2,45}$`)
)

// hostOf returns the lower-case host of a URL, or "" when there is none. It
// also reads the git "user@host:path" form. It returns "" when the host has
// a character a host name cannot have, and when an "@" follows the
// authority (before any "?" or "#"): that is a path that tries to pass for
// user information.
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var host string
	bracket := false
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			tail := rest[j:]
			if k := strings.IndexAny(tail, "?#"); k >= 0 {
				tail = tail[:k]
			}
			if strings.Contains(tail, "@") {
				return ""
			}
			rest = rest[:j]
		}
		if j := strings.LastIndex(rest, "@"); j >= 0 {
			rest = rest[j+1:]
		}
		if strings.HasPrefix(rest, "[") {
			if j := strings.Index(rest, "]"); j > 0 {
				host = rest[1:j]
				bracket = true
			}
		} else {
			if j := strings.LastIndex(rest, ":"); j >= 0 {
				rest = rest[:j]
			}
			host = rest
		}
	} else if at := strings.Index(raw, "@"); at > 0 {
		rest := raw[at+1:]
		if c := strings.Index(rest, ":"); c > 0 {
			host = rest[:c]
		}
	}
	host = strings.ToLower(host)
	if bracket {
		if !ipv6Re.MatchString(host) || !strings.Contains(host, ":") {
			return ""
		}
		return host
	}
	if !hostRe.MatchString(host) {
		return ""
	}
	return host
}
