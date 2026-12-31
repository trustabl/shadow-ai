package endpoint

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/signatures"
)

// scanner is the state every reader shares.
type scanner struct {
	env     Env
	fs      *safefs.Reader
	bundle  *signatures.Bundle
	homes   []Home
	limits  partLimits
	found   map[string]bool // the products the scan found so far
	macApps map[string]bool // the macOS app bundles listed so far, as macApp names them
	loose   int             // managed files read so far that a person can change
}

// homePath joins a "~/x" template to a home's path.
func (s *scanner) homePath(h Home, tmpl string) string {
	base := strings.TrimRight(strings.ReplaceAll(h.Path, `\`, "/"), "/")
	switch {
	case tmpl == "~":
		return base
	case strings.HasPrefix(tmpl, "~/"):
		return base + "/" + strings.TrimLeft(tmpl[2:], "/")
	}
	return tmpl
}

// machinePath resolves a machine-wide template: "/x" stays, and the
// "%ProgramFiles%" and "%ProgramData%" prefixes come from the environment.
func (s *scanner) machinePath(tmpl string) string {
	tmpl = strings.ReplaceAll(tmpl, `\`, "/")
	for _, v := range []struct{ name, val string }{
		{"%ProgramFiles%", s.env.ProgramFiles},
		{"%ProgramData%", s.env.ProgramData},
	} {
		if len(tmpl) >= len(v.name) && strings.EqualFold(tmpl[:len(v.name)], v.name) {
			return strings.TrimRight(strings.ReplaceAll(v.val, `\`, "/"), "/") + tmpl[len(v.name):]
		}
	}
	return tmpl
}

func (s *scanner) glob(pattern, class string) []string {
	return s.fs.Glob(pattern, class)
}

func foldPath(p string) string {
	return strings.ToLower(strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/"))
}

// pathKey is a path as the system tells two of them apart. Case is folded only
// where the file system ignores it (Windows, macOS).
func (s *scanner) pathKey(p string) string {
	if s.env.OS == "windows" || s.env.OS == "darwin" {
		return foldPath(p)
	}
	return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
}

// homeOf returns the home p sits in, the longest match when homes nest. On
// Linux, /home/Dana and /home/dana are two homes.
func (s *scanner) homeOf(p string) *Home {
	fp := s.pathKey(p)
	var best *Home
	bestLen := -1
	for i := range s.homes {
		fh := s.pathKey(s.homes[i].Path)
		if fh == "" {
			continue
		}
		if fp == fh || strings.HasPrefix(fp, fh+"/") {
			if len(fh) > bestLen {
				best, bestLen = &s.homes[i], len(fh)
			}
		}
	}
	return best
}

// reportPath is how a path appears in a report: "~/..." inside the home,
// else the path with forward slashes.
func reportPath(p string, h *Home) string {
	if h == nil {
		return strings.ReplaceAll(p, `\`, "/")
	}
	return signatures.NormalizePath(p, h.Path)
}

// osMatches reports whether os is in list; an empty list matches every OS.
func osMatches(list []string, os string) bool {
	if len(list) == 0 {
		return true
	}
	for _, v := range list {
		if v == os {
			return true
		}
	}
	return false
}

// validLabel applies the v1 label rule: letters, digits, marks and
// " ._-+()&'/:,#@!", at most max characters.
func validLabel(s string, max int) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsMark(r):
		case strings.ContainsRune(" ._-+()&'/:,#@!", r):
		default:
			return false
		}
	}
	return true
}

// validTool is a label of up to 128 characters without "(".
func validTool(s string) bool {
	return validLabel(s, 128) && !strings.Contains(s, "(")
}

var versionShape = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_~-]{0,63}$`)

func validVersion(s string) bool { return versionShape.MatchString(s) }
