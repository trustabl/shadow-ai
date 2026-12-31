package endpoint

import (
	"path"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/plist"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	appClass         = "apps"
	appUninstallKey  = `Microsoft\Windows\CurrentVersion\Uninstall`
	appDpkgStatus    = "/var/lib/dpkg/status"
	appInfoPlistTail = "/Contents/Info.plist"
)

// appBase is the last component of a machine path.
func appBase(p string) string {
	return path.Base(strings.ReplaceAll(p, `\`, "/"))
}

// appVersion picks the version for a finding: the match's own when set, else
// the one read. A version that fails the shape rule is dropped.
func appVersion(m signatures.Match, read string) string {
	v := m.Version
	if v == "" {
		v = read
	}
	if !validVersion(v) {
		return ""
	}
	return v
}

// appEvidence builds evidence and leaves out empty fields.
func appEvidence(kind string, pairs ...string) schema.Evidence {
	ev := schema.Evidence{"kind": kind}
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			ev[pairs[i]] = pairs[i+1]
		}
	}
	return ev
}

// apps finds installed applications: macOS bundles, Windows uninstall keys and
// MSIX packages, and dpkg, rpm, snap and Flatpak packages. It also names the
// WSL distributions of a Windows machine.
func (s *scanner) apps() []Finding {
	switch s.env.OS {
	case "darwin":
		return s.appMac()
	case "windows":
		s.wslDistributions()
		return append(s.appWindows(), s.msixApps()...)
	case "linux":
		return slices.Concat(s.appDpkg(), s.appRPM(), s.appSnap(), s.appFlatpak())
	}
	return nil
}

// macApp names an app bundle of a product in scanner.macApps.
func macApp(p *signatures.Product, bundle string) string {
	return p.ID + "/" + strings.ToLower(bundle)
}

func (s *scanner) appMac() []Finding {
	var out []Finding
	scan := func(pattern string, h *Home) {
		for _, p := range s.glob(pattern, appClass) {
			base := appBase(p)
			if !strings.HasSuffix(strings.ToLower(base), ".app") {
				continue
			}
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowMacApp, Name: base})
			if !ok {
				continue
			}
			read := ""
			if data, err := s.fs.ReadFile(p+appInfoPlistTail, appClass); err == nil {
				if v, err := plist.Parse(data); err == nil {
					if d, ok := v.(map[string]any); ok {
						read, _ = d["CFBundleShortVersionString"].(string)
					}
				}
			}
			ver := appVersion(m, read)
			s.macApps[macApp(m.Product, base)] = true
			out = append(out, Finding{Product: m.Product, Version: ver, Home: h,
				Evidence: appEvidence("installed_app", "app", base[:len(base)-4], "version", ver,
					"path", reportPath(p, h))})
		}
	}
	s.fs.Account("", "")
	scan("/Applications/*.app", nil)
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		scan(s.homePath(*h, "~/Applications/*.app"), h)
	}
	return out
}

func (s *scanner) appWindows() []Finding {
	reg := s.env.Registry
	if reg == nil {
		return nil
	}
	var out []Finding
	read := func(root, key string, h *Home) {
		subs, err := reg.SubKeys(root, key)
		if err != nil {
			countRegistry(s.fs, err)
			return
		}
		for _, sub := range subs {
			vals, err := reg.Values(root, key+`\`+sub, "DisplayName", "DisplayVersion", "Publisher", "InstallLocation")
			if err != nil {
				countRegistry(s.fs, err)
				continue
			}
			name := vals["DisplayName"]
			if !validLabel(name, 128) {
				continue
			}
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowWinApp, Name: name,
				Publisher: vals["Publisher"], Version: vals["DisplayVersion"]})
			if !ok {
				continue
			}
			ver := appVersion(m, "")
			home := h
			loc := vals["InstallLocation"]
			if home == nil && loc != "" {
				home = s.homeOf(loc)
			}
			p := ""
			if loc != "" {
				p = reportPath(loc, home)
			}
			pub := ""
			if validLabel(vals["Publisher"], 128) {
				pub = vals["Publisher"]
			}
			out = append(out, Finding{Product: m.Product, Version: ver, Home: home,
				Evidence: appEvidence("installed_app", "app", name, "version", ver, "publisher", pub, "path", p)})
		}
	}
	s.fs.Account("", "")
	read(winreg.HKLM, `SOFTWARE\`+appUninstallKey, nil)
	read(winreg.HKLM, `SOFTWARE\WOW6432Node\`+appUninstallKey, nil)

	loaded := s.loadedSIDs()
	for i := range s.homes {
		h := &s.homes[i]
		if h.SID == "" {
			continue
		}
		if !loaded[strings.ToLower(h.SID)] {
			s.fs.Count(GapUnloadedProfile, 1)
			h.Unloaded = true
			continue
		}
		s.fs.Account(h.Account, h.Path)
		read(winreg.HKU, h.SID+`\Software\`+appUninstallKey, h)
	}
	return out
}

func (s *scanner) appDpkg() []Finding {
	s.fs.Account("", "")
	data, err := s.fs.ReadFile(appDpkgStatus, appClass)
	if err != nil {
		return nil
	}
	var out []Finding
	for _, stanza := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n\n") {
		var name, status, version string
		for _, line := range strings.Split(stanza, "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok || strings.HasPrefix(line, " ") {
				continue
			}
			switch k {
			case "Package":
				name = strings.TrimSpace(v)
			case "Status":
				status = strings.TrimSpace(v)
			case "Version":
				version = strings.TrimSpace(v)
			}
		}
		if name == "" || status != "install ok installed" {
			continue
		}
		if f, ok := s.packageFinding(name, version); ok {
			out = append(out, f)
		}
	}
	return out
}
