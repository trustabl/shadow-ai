package endpoint

import (
	"errors"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
)

const profileListKey = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`

// listHomes returns the homes to read. Elevated, that is every account on
// the machine; otherwise only the current one. others counts the other
// accounts a scan could not read (names are never kept): the other homes of
// a non-elevated scan, root's included, and person profiles on a network
// share in either. personAccounts counts person homes listed, readable or
// not.
func listHomes(env Env, fs *safefs.Reader) (homes []Home, personAccounts, others int) {
	fs.Account("", "")
	all, network := listAll(env, fs, env.Elevated)
	if env.Elevated {
		for _, h := range all {
			if h.Person {
				personAccounts++
			}
		}
		return all, personAccounts, network
	}
	// The current account's home is found by path, never by name: a folder
	// can be named differently from the account (dana.CORP), and a link can
	// lead to the same folder.
	fold := env.OS == "windows" || env.OS == "darwin"
	cur := ""
	if env.Current.Path != "" {
		cur = pathKey(resolveOr(fs, env.Current.Path), fold)
	}
	otherPersons := network
	for _, h := range all {
		if pathKey(resolveOr(fs, h.Path), fold) == cur {
			continue
		}
		others++
		if h.Person {
			otherPersons++
		}
	}
	others += network
	if env.Current.Path != "" {
		homes = []Home{env.Current}
	}
	if env.Current.Person {
		personAccounts = 1 + otherPersons
	}
	return homes, personAccounts, others
}

// resolveOr follows the links in a home path, or keeps the path when they
// cannot be followed.
func resolveOr(fs *safefs.Reader, p string) string {
	if r, err := fs.Resolve(p); err == nil {
		return r
	}
	return p
}

// pathKey makes paths comparable: forward slashes, no trailing slash, and
// folded case where the file system ignores case.
func pathKey(p string, fold bool) string {
	p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
	if fold {
		p = strings.ToLower(p)
	}
	return p
}

// listAll lists every home folder. network counts person profiles that sit
// on a network share: they are not read, and they are not listed.
func listAll(env Env, fs *safefs.Reader, check bool) (out []Home, network int) {
	add := func(h Home) {
		if check && !homeReadable(fs, h.Path) {
			return
		}
		out = append(out, h)
	}
	// listing reads the folder that holds the homes. That folder may be a
	// link (a system can make /home a link to /var/home), so the homes are
	// listed from where it ends, and each home path is built from there.
	listing := func(base string) (string, []safefs.Entry, error) {
		if e, err := fs.Stat(base); err == nil && e.Link {
			if res, err := fs.Resolve(base); err == nil {
				base = res
			}
		}
		ents, err := fs.ReadDir(base, "home")
		return strings.TrimRight(base, "/"), ents, err
	}
	switch env.OS {
	case "darwin":
		base, ents, err := listing("/Users")
		if err != nil {
			return nil, 0
		}
		for _, e := range ents {
			if !(e.Dir || e.Link) || e.Name == "Shared" || strings.HasPrefix(e.Name, ".") {
				continue
			}
			add(Home{Account: e.Name, Path: base + "/" + e.Name, Person: true})
		}
	case "linux":
		base, ents, err := listing("/home")
		if err == nil {
			for _, e := range ents {
				if !(e.Dir || e.Link) || strings.HasPrefix(e.Name, ".") {
					continue
				}
				add(Home{Account: e.Name, Path: base + "/" + e.Name, Person: true})
			}
		}
		if e, err := fs.Stat("/root"); err == nil && (e.Dir || e.Link) {
			add(Home{Account: "root", Path: "/root", Person: false})
		}
	case "windows":
		if env.Registry == nil {
			return nil, 0
		}
		sids, err := env.Registry.SubKeys(winreg.HKLM, profileListKey)
		if err != nil {
			countRegistry(fs, err)
			return nil, 0
		}
		sort.Strings(sids)
		for _, sid := range sids {
			if !strings.HasPrefix(sid, "S-1-5-21-") && !strings.HasPrefix(sid, "S-1-12-1-") {
				continue
			}
			vals, err := env.Registry.Values(winreg.HKLM, profileListKey+`\`+sid, "ProfileImagePath")
			if err != nil {
				countRegistry(fs, err)
				continue
			}
			p := expandProfilePath(vals["ProfileImagePath"], env.SystemDrive)
			if p == "" {
				continue
			}
			if strings.HasPrefix(p, "//") {
				network++
				continue
			}
			add(Home{Account: p[strings.LastIndex(p, "/")+1:], Path: p, SID: sid, Person: true})
		}
	}
	return out, network
}

// countRegistry counts why a registry key was not read. A key that is not there
// counts nothing.
func countRegistry(fs *safefs.Reader, err error) {
	switch {
	case errors.Is(err, winreg.ErrDenied):
		fs.Count(schema.GapReadDenied("registry"), 1)
	case errors.Is(err, winreg.ErrCap):
		fs.Count(schema.GapSkippedCap, 1)
	}
}

// expandProfilePath turns a ProfileImagePath value into a machine path.
func expandProfilePath(v, systemDrive string) string {
	const tok = "%systemdrive%"
	if len(v) >= len(tok) && strings.EqualFold(v[:len(tok)], tok) {
		v = systemDrive + v[len(tok):]
	}
	v = strings.TrimRight(strings.ReplaceAll(v, `\`, "/"), "/")
	if v == "" || !strings.Contains(v, "/") {
		return ""
	}
	return v
}

// homeReadable reports whether a home folder can be listed. A link, or a
// folder that does not exist, is not a reason to leave the home out.
func homeReadable(fs *safefs.Reader, p string) bool {
	e, err := fs.Stat(p)
	if err != nil || !e.Dir {
		return true
	}
	if _, err := fs.ReadDir(p, "home"); errors.Is(err, safefs.ErrDenied) {
		return false
	}
	return true
}
