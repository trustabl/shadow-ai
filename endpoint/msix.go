package endpoint

import (
	"errors"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file finds AI apps that came as an MSIX package, as an app from the
// Microsoft Store does. Such an app has no uninstall key. Windows lists each
// account's packages in the registry, and a package's full name holds its name,
// its version and an id of its publisher, so no manifest is opened.
const (
	// msixAccountKey is the list in an account's own classes hive, which is
	// loaded while the account is signed in.
	msixAccountKey = `_Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	// msixStoreKey has a list for each account that does not need its hive. It
	// can lack a package the account's own list has.
	msixStoreKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Appx\AppxAllUserStore`
	// msixMachineKey says in which folder each package of the machine is.
	msixMachineKey = `SOFTWARE\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\PackageRepository\Packages`
)

// longPath may be before a path in the registry. It lifts the limit on a path's
// length and says nothing about the place.
const longPath = `\\?\`

// msixFullName is Name_Version_Architecture_ResourceId_PublisherId.
var msixFullName = regexp.MustCompile(`^([A-Za-z0-9.-]{3,50})_(\d{1,5}(?:\.\d{1,5}){3})_[A-Za-z0-9]{1,16}_([A-Za-z0-9.~-]{0,30})_([0-9a-hjkmnp-tv-z]{13})$`)

// msixIdentity splits a package's full name. ok is false for any other name,
// for a bundle, and for the part of an app that holds only a language or a
// screen size.
func msixIdentity(full string) (name, family, version string, ok bool) {
	m := msixFullName.FindStringSubmatch(full)
	if m == nil || m[3] == "~" || strings.HasPrefix(m[3], "split.") {
		return "", "", "", false
	}
	return m[1], m[1] + "_" + m[4], m[2], true
}

// msixApps finds the MSIX apps of each account.
func (s *scanner) msixApps() []Finding {
	reg := s.env.Registry
	if reg == nil {
		return nil
	}
	loaded := s.loadedSIDs()
	var out []Finding
	for i := range s.homes {
		h := &s.homes[i]
		if h.SID == "" {
			continue
		}
		s.fs.Account(h.Account, h.Path)
		root, key := winreg.HKU, h.SID+msixAccountKey
		if !loaded[strings.ToLower(h.SID+"_Classes")] {
			root, key = winreg.HKLM, msixStoreKey+`\`+h.SID
		}
		names, err := reg.SubKeys(root, key)
		if err != nil {
			countRegistry(s.fs, err)
			continue
		}
		newest := map[string]int{} // family, then where its finding is in out
		for _, full := range names {
			name, family, version, ok := msixIdentity(full)
			if !ok {
				continue
			}
			m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowMSIX, Name: family, Version: version})
			if !ok {
				continue
			}
			folder := s.msixFolder(root, key, full)
			if folder == "" || s.isGone(folder) {
				continue // the app was removed or updated, and its entry stayed
			}
			f := Finding{Product: m.Product, Version: m.Version, Home: h,
				Evidence: appEvidence("installed_app", "app", name, "version", m.Version,
					"path", reportPath(folder, s.homeOf(folder)))}
			at, seen := newest[family]
			switch {
			case !seen:
				newest[family] = len(out)
				out = append(out, f)
			case pkgVersionLess(out[at].Version, f.Version):
				out[at] = f
			}
		}
	}
	return out
}

// msixFolder is the folder of a package, from the list it was found in or from
// the machine's own, "" when neither says.
func (s *scanner) msixFolder(root, key, full string) string {
	for _, from := range []struct{ root, key, value string }{
		{root, key, "PackageRootFolder"},
		{winreg.HKLM, msixMachineKey, "Path"},
	} {
		vals, err := s.env.Registry.Values(from.root, from.key+`\`+full, from.value)
		if err != nil {
			countRegistry(s.fs, err)
			continue
		}
		if v := vals[from.value]; v != "" {
			return strings.TrimPrefix(v, longPath)
		}
	}
	return ""
}

// isGone reports whether a folder the registry names is not there. A folder
// that cannot be checked is not taken for gone.
func (s *scanner) isGone(folder string) bool {
	folder = strings.TrimPrefix(folder, longPath)
	if len(folder) < 3 || folder[1] != ':' {
		return false
	}
	_, err := s.fs.Stat(folder)
	return errors.Is(err, safefs.ErrNotExist)
}
