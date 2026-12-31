package endpoint

import (
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

var procToken = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._:/@+-]{0,127}$`)

// cutName is how much of a long program name Linux keeps for a process, in
// bytes. macOS keeps one more.
const cutName = 15

// Machine-wide program folders: a process path under one holds no person's
// name, so it may stay in the evidence.
var unixProgramRoots = []string{"/usr", "/opt", "/bin", "/sbin", "/snap", "/nix", "/Applications", "/System", "/Library"}

// inProgramFolder reports whether p sits under a machine-wide program folder.
func (s *scanner) inProgramFolder(p string) bool {
	fp := strings.ReplaceAll(p, `\`, "/")
	var roots []string
	fold := false
	if s.env.OS == "windows" {
		fold = true
		roots = []string{s.env.ProgramFiles, s.env.ProgramData}
		if s.env.SystemDrive != "" {
			roots = append(roots, s.env.SystemDrive+"/Program Files (x86)", s.env.SystemDrive+"/Windows")
		}
	} else {
		roots = unixProgramRoots
	}
	if fold {
		fp = strings.ToLower(fp)
	}
	for _, r := range roots {
		r = strings.TrimRight(strings.ReplaceAll(r, `\`, "/"), "/")
		if r == "" {
			continue
		}
		if fold {
			r = strings.ToLower(r)
		}
		if strings.HasPrefix(fp, r+"/") {
			return true
		}
	}
	return false
}

// homeOfSID returns the home of the account with the Windows SID sid, or
// nil.
func (s *scanner) homeOfSID(sid string) *Home {
	if sid == "" {
		return nil
	}
	for i := range s.homes {
		if strings.EqualFold(s.homes[i].SID, sid) {
			return &s.homes[i]
		}
	}
	return nil
}

// processes matches running processes by name and program path. Command
// lines and environments are never read.
func (s *scanner) processes() []Finding {
	if s.env.Processes == nil {
		return nil
	}
	list, err := s.env.Processes()
	if err != nil {
		s.fs.Count(schema.GapReadDenied("processes"), 1)
	}
	var out []Finding
	seen := map[string]bool{}
	for _, pr := range list {
		name := pr.Name
		if pr.Path != "" {
			file := appBase(pr.Path)
			cut := len(name) >= cutName && strings.HasPrefix(file, name)
			if name == "" || cut && procToken.MatchString(file) {
				name = file
			}
		}
		if !procToken.MatchString(name) {
			continue
		}
		var h *Home
		rp, shown := "", ""
		if pr.Path != "" {
			h = s.homeOf(pr.Path)
			rp = reportPath(pr.Path, h)
			// A path outside every home and every program folder can hold
			// a person's folder name, so only the name is kept.
			if h != nil || s.inProgramFolder(pr.Path) {
				shown = rp
			}
		}
		// A program outside every home (an MSIX app runs from
		// WindowsApps) belongs to the account that runs it.
		if h == nil {
			h = s.homeOfSID(pr.SID)
		}
		m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowProcess, Name: name, Path: rp})
		if !ok {
			continue
		}
		ver := appVersion(m, "")
		key := m.Product.ID + "\x00" + name + "\x00" + rp + "\x00" + homeKey(h)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
			Evidence: appEvidence("process", "process", name, "path", shown, "version", ver)})
	}
	return out
}
