package endpoint

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

const pkgClass = "packages"

type pkgRoot struct {
	pattern string
	oses    []string
}

var (
	pkgUnix = []string{"darwin", "linux"}
	pkgWin  = []string{"windows"}
	pkgMac  = []string{"darwin"}
)

var pkgNPMMachine = []pkgRoot{
	{"/usr/local/lib/node_modules", pkgUnix},
	{"/usr/lib/node_modules", pkgUnix},
	{"/opt/homebrew/lib/node_modules", pkgUnix},
	{"%ProgramFiles%/nodejs/node_modules", pkgWin},
}

var pkgNPMHome = []pkgRoot{
	{"~/.npm-global/lib/node_modules", pkgUnix},
	{"~/.nvm/versions/node/*/lib/node_modules", pkgUnix},
	{"~/AppData/Roaming/npm/node_modules", pkgWin},
	// nvm for Windows: one folder per Node version, under Local AppData
	// (older installs used Roaming AppData).
	{"~/AppData/Local/nvm/v*/node_modules", pkgWin},
	{"~/AppData/Roaming/nvm/v*/node_modules", pkgWin},
}

var pkgPyMachine = []pkgRoot{
	{"/usr/lib/python3*/site-packages", pkgUnix},
	{"/usr/lib/python3/dist-packages", pkgUnix},
	{"/usr/local/lib/python3*/site-packages", pkgUnix},
	{"/opt/homebrew/lib/python3*/site-packages", pkgUnix},
	{"%ProgramFiles%/Python3*/Lib/site-packages", pkgWin},
}

var pkgPyHome = []pkgRoot{
	{"~/.local/lib/python3*/site-packages", pkgUnix},
	{"~/Library/Python/3*/lib/python/site-packages", pkgMac},
	{"~/AppData/Roaming/Python/Python3*/site-packages", pkgWin},
}

var pkgBrew = []string{
	"/opt/homebrew/Cellar/*/*",
	"/usr/local/Cellar/*/*",
	"/opt/homebrew/Caskroom/*/*",
	"/usr/local/Caskroom/*/*",
}

var pkgDistInfo = regexp.MustCompile(`^(.+?)-(\d[^-]*)\.dist-info$`)

var pkgSep = regexp.MustCompile(`[-_.]+`)

// pkgPyName normalizes a Python package name (lower case, runs of "-_."
// become "-").
func pkgPyName(n string) string {
	return pkgSep.ReplaceAllString(strings.ToLower(n), "-")
}

// pkgJSONField reads one string at a dotted path from a small JSON file.
func (s *scanner) pkgJSONField(file string, keys ...string) string {
	data, err := s.fs.ReadFile(file, pkgClass)
	if err != nil {
		return ""
	}
	var v any
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		v = m[k]
	}
	str, _ := v.(string)
	return str
}

// pkgVersionLess compares dotted versions: numeric parts as numbers, other
// parts as strings.
func pkgVersionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		if aerr == nil && berr == nil {
			if an != bn {
				return an < bn
			}
			continue
		}
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

// pkgRoots expands root patterns for the scanner's OS into existing folders.
func (s *scanner) pkgRoots(list []pkgRoot, h *Home) []string {
	var out []string
	for _, r := range list {
		if !osMatches(r.oses, s.env.OS) {
			continue
		}
		pat := r.pattern
		if h != nil {
			pat = s.homePath(*h, pat)
		} else {
			pat = s.machinePath(pat)
		}
		out = append(out, s.glob(pat, pkgClass)...)
	}
	return out
}

// packages finds global npm, Python, pipx, uv, Homebrew and scoop packages.
func (s *scanner) packages() []Finding {
	var out []Finding
	s.fs.Account("", "")
	out = append(out, s.pkgNPM(s.pkgRoots(pkgNPMMachine, nil), nil)...)
	out = append(out, s.pkgPython(s.pkgRoots(pkgPyMachine, nil), nil)...)
	out = append(out, s.pkgBrewCellar()...)
	if s.env.OS == "windows" {
		out = append(out, s.pkgScoop(s.glob(s.machinePath("%ProgramData%/scoop/apps/*"), pkgClass), nil)...)
	}
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		out = append(out, s.pkgNPM(s.pkgRoots(pkgNPMHome, h), h)...)
		out = append(out, s.pkgPython(s.pkgRoots(pkgPyHome, h), h)...)
		out = append(out, s.pkgPipx(h)...)
		out = append(out, s.pkgUV(h)...)
		if s.env.OS == "windows" {
			out = append(out, s.pkgScoop(s.glob(s.homePath(*h, "~/scoop/apps/*"), pkgClass), h)...)
		}
	}
	return out
}

func (s *scanner) pkgNPM(roots []string, h *Home) []Finding {
	var out []Finding
	for _, root := range roots {
		for _, p := range s.npmPackages(root) {
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowNPM, Name: p.name})
			if !ok {
				continue
			}
			read := ""
			if !p.link {
				read = s.pkgJSONField(p.path+"/package.json", "version")
			}
			ver := appVersion(m, read)
			out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
				Evidence: appEvidence("npm_package", "package", p.name, "version", ver, "path", reportPath(p.path, h))})
		}
	}
	return out
}

// npmPackage is one package in a global node_modules folder.
type npmPackage struct {
	name string // "codex" or "@openai/codex"
	path string
	link bool
}

// npmPackages lists the packages in a global node_modules folder, one scope
// level deep, unscoped ones first. A package installed from a folder (or by
// npm link) is a link: it is listed by its own name and never followed. A
// linked scope folder cannot be listed without following it, so it is
// counted.
func (s *scanner) npmPackages(root string) []npmPackage {
	ents, err := s.fs.ReadDir(root, pkgClass)
	if err != nil {
		return nil
	}
	var plain, scoped []npmPackage
	for _, e := range ents {
		switch {
		case strings.HasPrefix(e.Name, "."):
		case strings.HasPrefix(e.Name, "@") && e.Link:
			s.fs.Count(safefs.GapLink, 1)
		case strings.HasPrefix(e.Name, "@") && e.Dir:
			sub, err := s.fs.ReadDir(root+"/"+e.Name, pkgClass)
			if err != nil {
				continue
			}
			for _, se := range sub {
				if !strings.HasPrefix(se.Name, ".") {
					scoped = s.npmAdd(scoped, root, e.Name+"/"+se.Name, se)
				}
			}
		default:
			plain = s.npmAdd(plain, root, e.Name, e)
		}
	}
	return append(plain, scoped...)
}

// npmAdd keeps a folder or a link and counts a special file.
func (s *scanner) npmAdd(out []npmPackage, root, name string, e safefs.Entry) []npmPackage {
	switch {
	case e.Dir || e.Link:
		return append(out, npmPackage{name: name, path: root + "/" + name, link: e.Link})
	case !e.Regular:
		s.fs.Count(schema.GapSkippedSpecialFile, 1)
	}
	return out
}

func (s *scanner) pkgPython(roots []string, h *Home) []Finding {
	var out []Finding
	for _, root := range roots {
		for _, d := range s.glob(root+"/*.dist-info", pkgClass) {
			mm := pkgDistInfo.FindStringSubmatch(appBase(d))
			if mm == nil {
				continue
			}
			name := pkgPyName(mm[1])
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowPython, Name: name, Version: mm[2]})
			if !ok {
				continue
			}
			ver := appVersion(m, mm[2])
			out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
				Evidence: appEvidence("python_package", "package", name, "version", ver, "path", reportPath(d, h))})
		}
	}
	return out
}

func (s *scanner) pkgPipx(h *Home) []Finding {
	var out []Finding
	for _, pat := range []string{"~/.local/pipx/venvs/*", "~/.local/share/pipx/venvs/*"} {
		for _, d := range s.glob(s.homePath(*h, pat), pkgClass) {
			name := pkgPyName(appBase(d))
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowPython, Name: name})
			if !ok {
				continue
			}
			ver := appVersion(m, s.pkgJSONField(d+"/pipx_metadata.json", "main_package", "package_version"))
			out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
				Evidence: appEvidence("python_package", "package", name, "version", ver, "path", reportPath(d, h))})
		}
	}
	return out
}

func (s *scanner) pkgUV(h *Home) []Finding {
	var out []Finding
	for _, pat := range []string{"~/.local/share/uv/tools/*", "~/AppData/Roaming/uv/tools/*"} {
		for _, d := range s.glob(s.homePath(*h, pat), pkgClass) {
			name := pkgPyName(appBase(d))
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowPython, Name: name})
			if !ok {
				continue
			}
			read := ""
			infos := append(s.glob(d+"/lib/python3*/site-packages/*.dist-info", pkgClass),
				s.glob(d+"/Lib/site-packages/*.dist-info", pkgClass)...)
			for _, di := range infos {
				if mm := pkgDistInfo.FindStringSubmatch(appBase(di)); mm != nil && pkgPyName(mm[1]) == name {
					read = mm[2]
					break
				}
			}
			ver := appVersion(m, read)
			out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
				Evidence: appEvidence("python_package", "package", name, "version", ver, "path", reportPath(d, h))})
		}
	}
	return out
}

// pkgBrewCellar reads Homebrew formulae and casks, keeping the highest
// version folder of each name. A cask that links to an app of its product that
// apps() listed is that same app, and is left out.
func (s *scanner) pkgBrewCellar() []Finding {
	if s.env.OS != "darwin" {
		return nil
	}
	var out []Finding
	for _, pat := range pkgBrew {
		best := map[string]string{} // name -> path of the highest version folder
		var order []string
		for _, d := range s.glob(pat, pkgClass) {
			name := appBase(strings.TrimSuffix(d, "/"+appBase(d)))
			cur, seen := best[name]
			if !seen {
				order = append(order, name)
			}
			if !seen || pkgVersionLess(appBase(cur), appBase(d)) {
				best[name] = d
			}
		}
		for _, name := range order {
			d := best[name]
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowBrew, Name: name})
			if !ok {
				continue
			}
			ver := appVersion(m, appBase(d))
			if app := s.caskApp(d); app != "" {
				if s.macApps[macApp(m.Product, app)] {
					continue
				}
				ver = ""
			}
			out = append(out, Finding{Product: m.Product, Version: ver,
				Evidence: appEvidence("installed_app", "app", name, "version", ver, "path", reportPath(d, nil))})
		}
	}
	return out
}

// caskApp is the app bundle that the version folder of a cask links to. Homebrew moves it
// to the Applications folder, where apps() lists it. Such an app updates itself, so the
// folder's name says which version Homebrew put there once, not which one is installed.
func (s *scanner) caskApp(dir string) string {
	entries, _ := s.fs.ReadDir(dir, pkgClass)
	for _, e := range entries {
		if e.Link && strings.HasSuffix(strings.ToLower(e.Name), ".app") {
			return e.Name
		}
	}
	return ""
}

// pkgScoop reads scoop app folders. An app is known by its folder name, or
// else by a bundle path pattern for its install folder.
func (s *scanner) pkgScoop(dirs []string, h *Home) []Finding {
	var out []Finding
	for _, d := range dirs {
		name := appBase(d)
		rp := reportPath(d, h)
		m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowPackage, Name: name})
		if !ok {
			m, ok = s.bundle.Match(signatures.Row{Kind: signatures.RowFile, Path: rp + "/"})
		}
		if !ok {
			continue
		}
		ver := appVersion(m, s.scoopVersion(d))
		out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
			Evidence: appEvidence("installed_app", "app", name, "version", ver, "path", rp)})
	}
	return out
}

// scoopVersion reads an app's version from its current folder. Scoop makes
// that folder a link (a junction) to the version folder, and a link is never
// followed, so then the version is the name of the highest version folder.
func (s *scanner) scoopVersion(d string) string {
	if e, err := s.fs.Stat(d + "/current"); err == nil && e.Dir {
		return s.pkgJSONField(d+"/current/manifest.json", "version")
	}
	ents, err := s.fs.ReadDir(d, pkgClass)
	if err != nil {
		return ""
	}
	best := ""
	for _, e := range ents {
		if !e.Dir || e.Name == "current" || strings.HasPrefix(e.Name, ".") {
			continue
		}
		if best == "" || pkgVersionLess(best, e.Name) {
			best = e.Name
		}
	}
	return best
}
