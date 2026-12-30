package parts

import (
	"sort"
	"strings"
)

// splitTools reads a tool list: a YAML list, or a string split on commas and
// white space outside parentheses. shellAny is judged on each entry as
// written, by anyShell. Each entry is then cut at its first "(", trimmed,
// deduplicated and sorted.
func splitTools(v any, anyShell func(entry string) bool) (tools []string, shellAny bool) {
	var entries []string
	switch t := v.(type) {
	case string:
		entries = splitOutsideParens(t)
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				entries = append(entries, strings.TrimSpace(s))
			}
		}
	default:
		return nil, false
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e == "" {
			continue
		}
		if anyShell(e) {
			shellAny = true
		}
		if i := strings.Index(e, "("); i >= 0 {
			e = strings.TrimSpace(e[:i])
		}
		if e != "" && !seen[e] {
			seen[e] = true
			tools = append(tools, e)
		}
	}
	sort.Strings(tools)
	return tools, shellAny
}

// isShellAny is Claude Code's rule: exactly "Bash" or "Bash(*)".
func isShellAny(entry string) bool {
	e := strings.TrimSpace(entry)
	return e == "Bash" || e == "Bash(*)"
}

func splitOutsideParens(s string) []string {
	var out []string
	depth := 0
	start := 0
	flush := func(end int) {
		if t := strings.TrimSpace(s[start:end]); t != "" {
			out = append(out, t)
		}
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0 && (c == ',' || c == ' ' || c == '\t' || c == '\n' || c == '\r'):
			flush(i)
			start = i + 1
		}
	}
	flush(len(s))
	return out
}
