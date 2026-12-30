package endpoint

import (
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/rpmdb"
	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file finds the apps a Linux machine got as an rpm package, a snap or a
// Flatpak. dpkg is in apps.go. No package manager is run.

const (
	// rpm moved its database to the first folder. Where both names exist, the
	// second is a link to the first.
	rpmFolder    = "/usr/lib/sysimage/rpm"
	rpmOldFolder = "/var/lib/rpm"

	// The second folder is where some distributions keep snaps. A link from
	// /snap to it is made for snaps that expect the first.
	snapFolder    = "/snap"
	snapOldFolder = "/var/lib/snapd/snap"
	maxSnapHead   = 64 << 10

	flatpakFolder     = "/var/lib/flatpak/app"
	flatpakHomeFolder = "~/.local/share/flatpak/app"
)

// rpmFiles are the names of rpm's database, newest form first.
var rpmFiles = []string{"rpmdb.sqlite", "Packages.db", "Packages"}

// rpmRead is what reading a database gave.
type rpmRead struct {
	Packages []rpmdb.Package
	Damaged  bool
	Over     bool
}

func (s *scanner) appRPM() []Finding {
	s.fs.Account("", "")
	for _, dir := range []string{rpmFolder, rpmOldFolder} {
		for _, name := range rpmFiles {
			p := dir + "/" + name
			data, err := s.fs.ReadParts(p, appClass, rpmdb.MaxRead, s.readRPM)
			if errors.Is(err, safefs.ErrNotExist) {
				continue
			}
			if err != nil {
				if !errors.Is(err, safefs.ErrSkipped) && !errors.Is(err, safefs.ErrDenied) && !errors.Is(err, safefs.ErrDeadline) {
					s.fs.Count(GapUnparsed, 1) // ReadParts counts only these three
				}
				return nil
			}
			var got rpmRead
			if json.Unmarshal(data, &got) != nil {
				return nil
			}
			switch {
			case got.Over:
				s.fs.Count(schema.GapSkippedCap, 1)
			case got.Damaged:
				s.fs.Count(GapUnparsed, 1)
			default:
				// Changes of an install that is running now are still in SQLite's
				// write-ahead file, which is not read.
				if wal, _ := s.fs.ReadHead(p+"-wal", appClass, 1); len(wal) > 0 {
					s.fs.Count(GapUnparsed, 1)
				}
			}
			var out []Finding
			for _, pkg := range got.Packages {
				if f, ok := s.packageFinding(pkg.Name, pkg.Version); ok {
					out = append(out, f)
				}
			}
			return out
		}
	}
	return nil
}

// readRPM takes the packages the bundle knows out of an rpm database.
func (s *scanner) readRPM(f io.ReaderAt, size int64) ([]byte, error) {
	pkgs, err := rpmdb.Read(f, size, func(name string) bool {
		_, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowPackage, Name: name})
		return ok
	})
	return json.Marshal(rpmRead{Packages: pkgs, Over: errors.Is(err, rpmdb.ErrLimit), Damaged: err != nil})
}

// packageFinding is the finding for an installed dpkg or rpm package.
func (s *scanner) packageFinding(name, version string) (Finding, bool) {
	m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowPackage, Name: name, Version: version})
	if !ok {
		return Finding{}, false
	}
	ver := appVersion(m, version)
	return Finding{Product: m.Product, Version: ver,
		Evidence: appEvidence("installed_app", "app", name, "version", ver)}, true
}

// appSnap finds snaps. Each has a folder, in which current is a link to the
// revision in use; a snap that is turned off has none. Unless it is a classic
// one, a snap keeps its settings in ~/snap/<name> and not in the usual place.
// That folder is not read, and each home that has it is counted.
func (s *scanner) appSnap() []Finding {
	s.fs.Account("", "")
	var out []Finding
	var own []string // the snaps with settings of their own
	seen := map[string]bool{}
	for _, dir := range []string{snapFolder, snapOldFolder} {
		if e, err := s.fs.Stat(dir); err != nil || !e.Dir {
			continue
		}
		for _, p := range s.glob(dir+"/*", appClass) {
			name := appBase(p)
			if _, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowSnap, Name: name}); !ok || seen[name] {
				continue
			}
			if _, err := s.fs.Stat(p + "/current"); err != nil {
				continue
			}
			seen[name] = true
			head, _ := s.fs.ReadHead(p+"/current/meta/snap.yaml", appClass, maxSnapHead)
			version := snapField(string(head), "version")
			if snapField(string(head), "confinement") != "classic" {
				own = append(own, name)
			}
			m, _ := s.bundle.Match(signatures.Row{Kind: signatures.RowSnap, Name: name, Version: version})
			ver := appVersion(m, version)
			out = append(out, Finding{Product: m.Product, Version: ver,
				Evidence: appEvidence("installed_app", "app", name, "version", ver, "path", p)})
		}
	}
	for _, h := range s.homes {
		s.fs.Account(h.Account, h.Path)
		for _, name := range own {
			if _, err := s.fs.Stat(s.homePath(h, "~/snap/"+name)); err == nil {
				s.fs.Count(GapSnapSettings, 1)
			}
		}
	}
	return out
}

// snapField is a field at the top level of a snap.yaml whose value is one plain
// or quoted word, as the version is.
func snapField(head, name string) string {
	for line := range strings.Lines(head) {
		if v, ok := strings.CutPrefix(line, name+":"); ok {
			return strings.Trim(strings.TrimSpace(v), `'"`)
		}
	}
	return ""
}

// appFlatpak finds Flatpak apps, those of the machine and those of each
// account. An app has a folder, in which current is a link to the branch in
// use. Flatpak does not keep a version there.
func (s *scanner) appFlatpak() []Finding {
	var out []Finding
	in := func(dir string, h *Home) {
		for _, p := range s.glob(dir+"/*", appClass) {
			id := appBase(p)
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowFlatpak, Name: id})
			if !ok {
				continue
			}
			if _, err := s.fs.Stat(p + "/current"); err != nil {
				continue
			}
			out = append(out, Finding{Product: m.Product, Home: h,
				Evidence: appEvidence("installed_app", "app", id, "path", reportPath(p, h))})
		}
	}
	s.fs.Account("", "")
	in(flatpakFolder, nil)
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		in(s.homePath(*h, flatpakHomeFolder), h)
	}
	return out
}
