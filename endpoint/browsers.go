package endpoint

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file finds AI agents that are browser extensions. For a Chromium
// browser it lists folder names and opens no file: a profile keeps each
// extension in Extensions/<id>/<version>_<n>. For Firefox it reads one file,
// extensions.json. History, cookies, bookmarks, sign-in data, preferences and
// what an extension stores are never opened. An extension the bundle does not
// know is not named and not counted.

const browserClass = "browser_extensions"

// chromiumRoots are the folders where Chromium browsers keep their profiles.
// The browser names are osquery's, which a Fleet server passes on; osquery has
// none for Chrome for Testing, Opera GX, Opera Air and BrowserOS. The folders
// come from Chromium's docs/user_data_dir.md, osquery's chrome tables, the
// browsers' Homebrew casks (macOS), BrowserOS's build files, Yandex Browser's
// help pages (Linux), and for the Linux packages the snap and Flatpak rules on
// where an app keeps its settings.
var chromiumRoots = []struct{ os, dir, browser string }{
	{"windows", "~/AppData/Local/Google/Chrome/User Data", "chrome"},
	{"windows", "~/AppData/Local/Google/Chrome Beta/User Data", "chrome_beta"},
	{"windows", "~/AppData/Local/Google/Chrome Dev/User Data", "chrome_dev"},
	{"windows", "~/AppData/Local/Google/Chrome SxS/User Data", "chrome_canary"},
	{"windows", "~/AppData/Local/Google/Chrome for Testing/User Data", "chrome_for_testing"},
	{"windows", "~/AppData/Local/Microsoft/Edge/User Data", "edge"},
	{"windows", "~/AppData/Local/Microsoft/Edge Beta/User Data", "edge_beta"},
	{"windows", "~/AppData/Local/Microsoft/Edge Dev/User Data", "edge_dev"},
	{"windows", "~/AppData/Local/Microsoft/Edge SxS/User Data", "edge_canary"},
	{"windows", "~/AppData/Local/BraveSoftware/Brave-Browser/User Data", "brave"},
	{"windows", "~/AppData/Local/BraveSoftware/Brave-Browser-Beta/User Data", "brave_beta"},
	{"windows", "~/AppData/Local/BraveSoftware/Brave-Browser-Nightly/User Data", "brave_nightly"},
	{"windows", "~/AppData/Local/Chromium/User Data", "chromium"},
	{"windows", "~/AppData/Local/Vivaldi/User Data", "vivaldi"},
	{"windows", "~/AppData/Local/Yandex/YandexBrowser/User Data", "yandex"},
	{"windows", "~/AppData/Roaming/Opera Software/Opera Stable", "opera"},
	{"windows", "~/AppData/Roaming/Opera Software/Opera GX Stable", "opera_gx"},
	{"windows", "~/AppData/Local/Perplexity/Comet/User Data", "comet"},

	{"darwin", "~/Library/Application Support/Google/Chrome", "chrome"},
	{"darwin", "~/Library/Application Support/Google/Chrome Beta", "chrome_beta"},
	{"darwin", "~/Library/Application Support/Google/Chrome Dev", "chrome_dev"},
	{"darwin", "~/Library/Application Support/Google/Chrome Canary", "chrome_canary"},
	{"darwin", "~/Library/Application Support/Google/Chrome for Testing", "chrome_for_testing"},
	{"darwin", "~/Library/Application Support/Microsoft Edge", "edge"},
	{"darwin", "~/Library/Application Support/Microsoft Edge Beta", "edge_beta"},
	{"darwin", "~/Library/Application Support/Microsoft Edge Dev", "edge_dev"},
	{"darwin", "~/Library/Application Support/Microsoft Edge Canary", "edge_canary"},
	{"darwin", "~/Library/Application Support/BraveSoftware/Brave-Browser", "brave"},
	{"darwin", "~/Library/Application Support/BraveSoftware/Brave-Browser-Beta", "brave_beta"},
	{"darwin", "~/Library/Application Support/BraveSoftware/Brave-Browser-Nightly", "brave_nightly"},
	{"darwin", "~/Library/Application Support/Chromium", "chromium"},
	{"darwin", "~/Library/Application Support/Vivaldi", "vivaldi"},
	{"darwin", "~/Library/Application Support/Yandex/YandexBrowser", "yandex"},
	{"darwin", "~/Library/Application Support/com.operasoftware.Opera", "opera"},
	{"darwin", "~/Library/Application Support/Arc/User Data", "arc"},
	{"darwin", "~/Library/Application Support/com.operasoftware.OperaGX", "opera_gx"},
	{"darwin", "~/Library/Application Support/com.operasoftware.OperaAir", "opera_air"},
	{"darwin", "~/Library/Application Support/Comet", "comet"},
	{"darwin", "~/Library/Application Support/Dia/User Data", "dia"},
	{"darwin", "~/Library/Application Support/BrowserOS", "browser_os"},
	{"darwin", "~/Library/Application Support/BrowserClaw", "browser_os_neo"},

	{"linux", "~/.config/google-chrome", "chrome"},
	{"linux", "~/.config/google-chrome-beta", "chrome_beta"},
	{"linux", "~/.config/google-chrome-unstable", "chrome_dev"},
	{"linux", "~/.config/google-chrome-canary", "chrome_canary"},
	{"linux", "~/.config/google-chrome-for-testing", "chrome_for_testing"},
	{"linux", "~/.config/microsoft-edge", "edge"},
	{"linux", "~/.config/microsoft-edge-beta", "edge_beta"},
	{"linux", "~/.config/microsoft-edge-dev", "edge_dev"},
	{"linux", "~/.config/BraveSoftware/Brave-Browser", "brave"},
	{"linux", "~/.config/BraveSoftware/Brave-Browser-Beta", "brave_beta"},
	{"linux", "~/.config/BraveSoftware/Brave-Browser-Nightly", "brave_nightly"},
	{"linux", "~/.config/chromium", "chromium"},
	{"linux", "~/.config/vivaldi", "vivaldi"},
	{"linux", "~/.config/yandex-browser", "yandex"},
	{"linux", "~/.config/yandex-browser-beta", "yandex"},
	{"linux", "~/.config/opera", "opera"},
	{"linux", "~/.config/browser-os", "browser_os"},
	{"linux", "~/.config/browser-claw", "browser_os_neo"},
	{"linux", "~/snap/chromium/common/chromium", "chromium"},
	{"linux", "~/.var/app/com.google.Chrome/config/google-chrome", "chrome"},
	{"linux", "~/.var/app/com.microsoft.Edge/config/microsoft-edge", "edge"},
	{"linux", "~/.var/app/com.brave.Browser/config/BraveSoftware/Brave-Browser", "brave"},
	{"linux", "~/.var/app/org.chromium.Chromium/config/chromium", "chromium"},
	{"linux", "~/.var/app/com.vivaldi.Vivaldi/config/vivaldi", "vivaldi"},
	{"linux", "~/.var/app/com.opera.Opera/config/opera", "opera"},
}

// firefoxRoots are the folders that hold Firefox profiles. Firefox 147 moved
// new Linux profiles under .config.
var firefoxRoots = []struct{ os, dir string }{
	{"windows", "~/AppData/Roaming/Mozilla/Firefox/Profiles"},
	{"darwin", "~/Library/Application Support/Firefox/Profiles"},
	{"linux", "~/.mozilla/firefox"},
	{"linux", "~/.config/mozilla/firefox"},
	{"linux", "~/snap/firefox/common/.mozilla/firefox"},
	{"linux", "~/.var/app/org.mozilla.firefox/.mozilla/firefox"},
	{"linux", "~/.var/app/org.mozilla.firefox/config/mozilla/firefox"},
}

var (
	chromiumID = regexp.MustCompile(`^[a-p]{32}$`)
	// chromiumVersion is a version folder: the version, then how many times
	// that version was installed.
	chromiumVersion = regexp.MustCompile(`^(\d+(?:\.\d+){0,3})_\d+$`)
	// chromiumOwnLink is a link a running Chromium leaves in its data folder.
	// None of them is a profile.
	chromiumOwnLink = regexp.MustCompile(`^(?:Singleton(?:Lock|Cookie|Socket)|RunningChromeVersion)$`)
)

// browserFind is one known extension of one browser, at the newest version seen.
type browserFind struct {
	product *signatures.Product
	version string
}

// browserExtensions finds the browser extensions the bundle knows in each home.
func (s *scanner) browserExtensions() []Finding {
	var out []Finding
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		for _, r := range chromiumRoots {
			if r.os == s.env.OS {
				out = append(out, browserFindings(h, r.browser, s.chromiumFinds(s.homePath(*h, r.dir)))...)
			}
		}
		for _, r := range firefoxRoots {
			if r.os == s.env.OS {
				out = append(out, browserFindings(h, "firefox", s.firefoxFinds(s.homePath(*h, r.dir)))...)
			}
		}
	}
	return out
}

// browserFindings is one finding for each extension, however many profiles
// have it.
func browserFindings(h *Home, browser string, finds map[string]browserFind) []Finding {
	ids := make([]string, 0, len(finds))
	for id := range finds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []Finding
	for _, id := range ids {
		f := finds[id]
		// Firefox writes some ids as a UUID in braces, which evidence cannot hold.
		out = append(out, Finding{Product: f.product, Version: f.version, Home: h,
			Evidence: appEvidence("browser_extension", "extension", strings.Trim(id, "{}"),
				"version", f.version, "browser", browser)})
	}
	return out
}

// keepNewest records an extension, unless the same one was seen at a newer
// version.
func keepNewest(finds map[string]browserFind, id string, p *signatures.Product, version string) {
	if old, ok := finds[id]; ok && !pkgVersionLess(old.version, version) {
		return
	}
	finds[id] = browserFind{product: p, version: version}
}

// chromiumFinds reads the profiles in a browser's data folder: each folder in
// it, and the data folder itself, which some browsers use as the profile.
func (s *scanner) chromiumFinds(root string) map[string]browserFind {
	finds := map[string]browserFind{}
	ents, err := s.fs.ReadDir(root, browserClass)
	if err != nil {
		return nil // not there, or ReadDir counted why it was not read
	}
	s.chromiumProfile(root, finds)
	for _, e := range ents {
		switch {
		case e.Link && !chromiumOwnLink.MatchString(e.Name):
			s.fs.Count(safefs.GapLink, 1)
		case e.Dir:
			s.chromiumProfile(root+"/"+e.Name, finds)
		}
	}
	return finds
}

func (s *scanner) chromiumProfile(profile string, finds map[string]browserFind) {
	dir := profile + "/Extensions"
	ents, err := s.fs.ReadDir(dir, browserClass)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !chromiumID.MatchString(e.Name) {
			continue
		}
		m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowBrowser, Name: e.Name})
		if !ok {
			continue
		}
		if e.Link {
			s.fs.Count(safefs.GapLink, 1)
			continue
		}
		if !e.Dir {
			continue
		}
		versions, err := s.fs.ReadDir(dir+"/"+e.Name, browserClass)
		if err != nil {
			continue
		}
		for _, v := range versions {
			mm := chromiumVersion.FindStringSubmatch(v.Name)
			switch {
			case mm == nil:
			case v.Link:
				s.fs.Count(safefs.GapLink, 1)
			case v.Dir:
				keepNewest(finds, e.Name, m.Product, appVersion(m, mm[1]))
			}
		}
	}
}

// firefoxFinds reads the add-on list of each profile. Firefox says whether an
// add-on is on, and one that is turned off is left out.
func (s *scanner) firefoxFinds(root string) map[string]browserFind {
	finds := map[string]browserFind{}
	ents, err := s.fs.ReadDir(root, browserClass)
	if err != nil {
		return nil
	}
	for _, e := range ents {
		if e.Link {
			s.fs.Count(safefs.GapLink, 1)
			continue
		}
		if !e.Dir {
			continue
		}
		data, err := s.fs.ReadFile(root+"/"+e.Name+"/extensions.json", browserClass)
		if err != nil {
			continue
		}
		err = eachAddon(data, func(a firefoxAddon) {
			if a.Type != "extension" || (a.Active != nil && !*a.Active) {
				return
			}
			if m, ok := s.bundle.Match(signatures.Row{Kind: signatures.RowBrowser, Name: a.ID}); ok {
				keepNewest(finds, a.ID, m.Product, appVersion(m, a.Version))
			}
		})
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
		}
	}
	return finds
}

// firefoxAddon is all that is decoded of an add-on.
type firefoxAddon struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Version string `json:"version"`
	Active  *bool  `json:"active"`
}

var errAddonShape = errors.New("not an add-on list")

// eachAddon calls fn for each add-on in an extensions.json. It decodes one at a
// time, so a file made of a million tiny entries costs no more memory than its
// size.
func eachAddon(data []byte, fn func(firefoxAddon)) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	want := func(d json.Delim) error {
		t, err := dec.Token()
		if err == nil && t != d {
			err = errAddonShape
		}
		return err
	}
	if err := want('{'); err != nil {
		return err
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		if key != "addons" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return err
			}
			continue
		}
		if err := want('['); err != nil {
			return err
		}
		for dec.More() {
			var a firefoxAddon
			if err := dec.Decode(&a); err != nil {
				return err
			}
			fn(a)
		}
		if err := want(']'); err != nil {
			return err
		}
	}
	return want('}')
}
