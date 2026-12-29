package endpoint

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	claudeExt  = "fcoeoabgfenejglbffodgkkbkcdhcgfn"
	siderExt   = "difoiogjjojoaoomphldepapgpbgkhkb"
	unknownExt = "abcdefghijklmnopabcdefghijklmnop"
	gleanGUID  = "315f61e5-f0ce-4d6e-a521-70e8da512405"
)

// browserScanner is a scanner over a made-up home of dana on osName.
func browserScanner(t *testing.T, osName string, files map[string]string) (*scanner, string) {
	t.Helper()
	env, root := testEnv(t, osName)
	writeTree(t, root, files)
	s := newTestScanner(t, env)
	s.homes = []Home{env.Current}
	return s, root
}

// extensionList is "product browser extension version" for each finding.
func extensionList(fs []Finding) []string {
	out := []string{}
	for _, f := range fs {
		ev := f.Evidence
		get := func(k string) string { v, _ := ev[k].(string); return v }
		out = append(out, strings.TrimSpace(strings.Join([]string{f.Product.ID, get("browser"), get("extension"), get("version")}, " ")))
	}
	sort.Strings(out)
	return out
}

func wantExtensions(t *testing.T, s *scanner, want ...string) []Finding {
	t.Helper()
	got := s.browserExtensions()
	sort.Strings(want)
	if want == nil {
		want = []string{}
	}
	if list := extensionList(got); !reflect.DeepEqual(list, want) {
		t.Errorf("found\n  %s\nwant\n  %s", strings.Join(list, "\n  "), strings.Join(want, "\n  "))
	}
	return got
}

func wantGaps(t *testing.T, s *scanner, want map[string]int) {
	t.Helper()
	if want == nil {
		want = map[string]int{}
	}
	if got := s.fs.Gaps(); !reflect.DeepEqual(got, want) {
		t.Errorf("gaps = %v, want %v", got, want)
	}
}

// Every browser folder the reader knows is read, under the name a Fleet
// server gives that browser.
func TestBrowserExtensions_EveryFolder(t *testing.T) {
	const mac = "Users/dana/Library/Application Support/"
	const local, roaming = "C/Users/dana/AppData/Local/", "C/Users/dana/AppData/Roaming/"
	const linux = "home/dana/"
	for osName, folders := range map[string]map[string]string{
		"windows": {
			local + "Google/Chrome/User Data":                       "chrome",
			local + "Google/Chrome Beta/User Data":                  "chrome_beta",
			local + "Google/Chrome Dev/User Data":                   "chrome_dev",
			local + "Google/Chrome SxS/User Data":                   "chrome_canary",
			local + "Google/Chrome for Testing/User Data":           "chrome_for_testing",
			local + "Microsoft/Edge/User Data":                      "edge",
			local + "Microsoft/Edge Beta/User Data":                 "edge_beta",
			local + "Microsoft/Edge Dev/User Data":                  "edge_dev",
			local + "Microsoft/Edge SxS/User Data":                  "edge_canary",
			local + "BraveSoftware/Brave-Browser/User Data":         "brave",
			local + "BraveSoftware/Brave-Browser-Beta/User Data":    "brave_beta",
			local + "BraveSoftware/Brave-Browser-Nightly/User Data": "brave_nightly",
			local + "Chromium/User Data":                            "chromium",
			local + "Vivaldi/User Data":                             "vivaldi",
			local + "Yandex/YandexBrowser/User Data":                "yandex",
			local + "Perplexity/Comet/User Data":                    "comet",
			roaming + "Opera Software/Opera Stable":                 "opera",
			roaming + "Opera Software/Opera GX Stable":              "opera_gx",
		},
		"darwin": {
			mac + "Google/Chrome":                       "chrome",
			mac + "Google/Chrome Beta":                  "chrome_beta",
			mac + "Google/Chrome Dev":                   "chrome_dev",
			mac + "Google/Chrome Canary":                "chrome_canary",
			mac + "Google/Chrome for Testing":           "chrome_for_testing",
			mac + "Microsoft Edge":                      "edge",
			mac + "Microsoft Edge Beta":                 "edge_beta",
			mac + "Microsoft Edge Dev":                  "edge_dev",
			mac + "Microsoft Edge Canary":               "edge_canary",
			mac + "BraveSoftware/Brave-Browser":         "brave",
			mac + "BraveSoftware/Brave-Browser-Beta":    "brave_beta",
			mac + "BraveSoftware/Brave-Browser-Nightly": "brave_nightly",
			mac + "Chromium":                            "chromium",
			mac + "Vivaldi":                             "vivaldi",
			mac + "Yandex/YandexBrowser":                "yandex",
			mac + "com.operasoftware.Opera":             "opera",
			mac + "com.operasoftware.OperaGX":           "opera_gx",
			mac + "com.operasoftware.OperaAir":          "opera_air",
			mac + "Arc/User Data":                       "arc",
			mac + "Comet":                               "comet",
			mac + "Dia/User Data":                       "dia",
			mac + "BrowserOS":                           "browser_os",
			mac + "BrowserClaw":                         "browser_os_neo",
		},
		"linux": {
			linux + ".config/google-chrome":                                         "chrome",
			linux + ".config/google-chrome-beta":                                    "chrome_beta",
			linux + ".config/google-chrome-unstable":                                "chrome_dev",
			linux + ".config/google-chrome-canary":                                  "chrome_canary",
			linux + ".config/google-chrome-for-testing":                             "chrome_for_testing",
			linux + ".config/microsoft-edge":                                        "edge",
			linux + ".config/microsoft-edge-beta":                                   "edge_beta",
			linux + ".config/microsoft-edge-dev":                                    "edge_dev",
			linux + ".config/BraveSoftware/Brave-Browser":                           "brave",
			linux + ".config/BraveSoftware/Brave-Browser-Beta":                      "brave_beta",
			linux + ".config/BraveSoftware/Brave-Browser-Nightly":                   "brave_nightly",
			linux + ".config/chromium":                                              "chromium",
			linux + ".config/vivaldi":                                               "vivaldi",
			linux + ".config/yandex-browser":                                        "yandex",
			linux + ".config/yandex-browser-beta":                                   "yandex",
			linux + ".config/opera":                                                 "opera",
			linux + ".config/browser-os":                                            "browser_os",
			linux + ".config/browser-claw":                                          "browser_os_neo",
			linux + "snap/chromium/common/chromium":                                 "chromium",
			linux + ".var/app/com.google.Chrome/config/google-chrome":               "chrome",
			linux + ".var/app/com.microsoft.Edge/config/microsoft-edge":             "edge",
			linux + ".var/app/com.brave.Browser/config/BraveSoftware/Brave-Browser": "brave",
			linux + ".var/app/org.chromium.Chromium/config/chromium":                "chromium",
			linux + ".var/app/com.vivaldi.Vivaldi/config/vivaldi":                   "vivaldi",
			linux + ".var/app/com.opera.Opera/config/opera":                         "opera",
		},
	} {
		n := 0
		for _, r := range chromiumRoots {
			if r.os == osName {
				n++
			}
		}
		if n != len(folders) {
			t.Errorf("%s: the reader knows %d folders, the test %d", osName, n, len(folders))
		}
		for dir, name := range folders {
			t.Run(osName+"/"+dir, func(t *testing.T) {
				s, _ := browserScanner(t, osName, map[string]string{dir + "/Default/Extensions/" + claudeExt + "/1.0.125_0/manifest.json": "{}"})
				got := wantExtensions(t, s, "claude-chrome "+name+" "+claudeExt+" 1.0.125")
				if len(got) == 1 && (got[0].Home == nil || got[0].Home.Account != "dana" || got[0].Version != "1.0.125") {
					t.Errorf("finding %+v is not tied to the account and version", got[0])
				}
				wantGaps(t, s, nil)
			})
		}
	}
}

func TestBrowserExtensions_Profiles(t *testing.T) {
	const data = "home/dana/.config/google-chrome/"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"newest version of an update in progress": {map[string]string{
			data + "Default/Extensions/" + claudeExt + "/1.0.9_0/":  "",
			data + "Default/Extensions/" + claudeExt + "/1.0.10_0/": "",
		}, []string{"claude-chrome chrome " + claudeExt + " 1.0.10"}},
		"two profiles, one finding with the newest version": {map[string]string{
			data + "Default/Extensions/" + claudeExt + "/2.0_0/":     "",
			data + "Profile 7/Extensions/" + claudeExt + "/1.9.9_1/": "",
		}, []string{"claude-chrome chrome " + claudeExt + " 2.0"}},
		"two extensions": {map[string]string{
			data + "Default/Extensions/" + claudeExt + "/1.0.1_0/":  "",
			data + "Profile 1/Extensions/" + siderExt + "/5.1.0_0/": "",
		}, []string{"claude-chrome chrome " + claudeExt + " 1.0.1", "sider chrome " + siderExt + " 5.1.0"}},
		"the data folder is the profile": {map[string]string{
			"home/dana/.config/opera/Extensions/" + claudeExt + "/1.0.1_0/": "",
		}, []string{"claude-chrome opera " + claudeExt + " 1.0.1"}},
		"no version folder yet": {map[string]string{
			data + "Default/Extensions/" + claudeExt + "/": "",
		}, nil},
		"a version that is not one is left out": {map[string]string{
			data + "Default/Extensions/" + claudeExt + "/latest/": "",
		}, nil},
		"things that are not extensions": {map[string]string{
			data + "Default/Extensions/Temp/1.0_0/":                      "",
			data + "Default/Extensions/" + strings.ToUpper(claudeExt):    "a file",
			data + "Default/Extensions/" + claudeExt + "x/1.0_0/":        "",
			data + "Default/Local Extension Settings/" + claudeExt + "/": "",
			data + "Local State": "{}",
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := browserScanner(t, "linux", tc.files)
			wantExtensions(t, s, tc.want...)
			wantGaps(t, s, nil)
		})
	}
}

// An id the bundle does not know is not named anywhere, and leaves no count
// that says one was there.
func TestBrowserExtensions_UnknownIsNeverNamed(t *testing.T) {
	s, _ := browserScanner(t, "windows", map[string]string{
		"C/Users/dana/AppData/Local/Google/Chrome/User Data/Default/Extensions/" + unknownExt + "/3.2.1_0/manifest.json":  "{}",
		"C/Users/dana/AppData/Local/Google/Chrome/User Data/Default/Extensions/" + claudeExt + "/1.0.125_0/manifest.json": "{}",
		"C/Users/dana/AppData/Roaming/Mozilla/Firefox/Profiles/x1.default-release/extensions.json": `{"addons":[
			{"id":"helper@acme.test","type":"extension","version":"7.7.7","active":true}]}`,
	})
	got := s.browserExtensions()
	raw, err := json.Marshal([]any{got, s.fs.Gaps()})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{unknownExt, "3.2.1", "helper@acme.test", "7.7.7"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("%q is in the result: %s", bad, raw)
		}
	}
	if len(got) != 1 {
		t.Errorf("%d findings, want 1", len(got))
	}
	wantGaps(t, s, nil)
}

func TestBrowserExtensions_Firefox(t *testing.T) {
	const addons = `{"schemaVersion":37,"addons":[
		{"id":"{` + gleanGUID + `}","type":"extension","version":"2.4.1","active":true,"defaultLocale":{"name":"Glean"},"path":"/home/dana/x.xpi"},
		{"id":"browser-agent@kilo.ai","type":"extension","version":"0.3.0","active":true}]}`
	want := []string{"glean-extension firefox " + gleanGUID + " 2.4.1", "kilo-code firefox browser-agent@kilo.ai 0.3.0"}
	for osName, dirs := range map[string][]string{
		"windows": {"C/Users/dana/AppData/Roaming/Mozilla/Firefox/Profiles/"},
		"darwin":  {"Users/dana/Library/Application Support/Firefox/Profiles/"},
		"linux": {"home/dana/.mozilla/firefox/", "home/dana/.config/mozilla/firefox/", "home/dana/snap/firefox/common/.mozilla/firefox/",
			"home/dana/.var/app/org.mozilla.firefox/.mozilla/firefox/", "home/dana/.var/app/org.mozilla.firefox/config/mozilla/firefox/"},
	} {
		for _, dir := range dirs {
			t.Run(osName+"/"+dir, func(t *testing.T) {
				s, _ := browserScanner(t, osName, map[string]string{
					dir + "ab12cd34.default-release/extensions.json": addons,
					dir + "Crash Reports/InstallTime":                "1",
				})
				wantExtensions(t, s, want...)
				wantGaps(t, s, nil)
			})
		}
	}

	const profile = "home/dana/.mozilla/firefox/ab12cd34.default/extensions.json"
	for name, tc := range map[string]struct {
		text string
		want []string
		gaps map[string]int
	}{
		"turned off": {`{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","version":"0.3.0","active":false}]}`, nil, nil},
		"a theme":    {`{"addons":[{"id":"browser-agent@kilo.ai","type":"theme","version":"0.3.0","active":true}]}`, nil, nil},
		"no word on whether it is on": {`{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","version":"0.3.0"}]}`,
			[]string{"kilo-code firefox browser-agent@kilo.ai 0.3.0"}, nil},
		"cut off after one": {`{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","version":"0.3.0","active":true},{"id":`,
			[]string{"kilo-code firefox browser-agent@kilo.ai 0.3.0"}, map[string]int{GapUnparsed: 1}},
		"no version": {`{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","active":true}]}`, []string{"kilo-code firefox browser-agent@kilo.ai"}, nil},
		"odd version": {`{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","version":"<b>1</b>","active":true}]}`,
			[]string{"kilo-code firefox browser-agent@kilo.ai"}, nil},
		"no add-ons":  {`{"schemaVersion":37}`, nil, nil},
		"broken":      {`{"addons":[{"id":"browser-agent@kilo.ai"`, nil, map[string]int{GapUnparsed: 1}},
		"wrong shape": {`{"addons":"none"}`, nil, map[string]int{GapUnparsed: 1}},
		"empty file":  {``, nil, map[string]int{GapUnparsed: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := browserScanner(t, "linux", map[string]string{profile: tc.text})
			wantExtensions(t, s, tc.want...)
			wantGaps(t, s, tc.gaps)
		})
	}
}

func TestBrowserExtensions_EachAccountKeepsItsOwn(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"Users/dana/Library/Application Support/Google/Chrome/Default/Extensions/" + claudeExt + "/1.0.1_0/": "",
		"Users/sam/Library/Application Support/Microsoft Edge/Default/Extensions/" + siderExt + "/5.0.0_0/":  "",
	})
	s := newTestScanner(t, env)
	s.homes = []Home{env.Current, {Account: "sam", Path: "/Users/sam", Person: true}}
	by := map[string]string{}
	for _, f := range s.browserExtensions() {
		by[f.Home.Account] += f.Product.ID
	}
	if want := map[string]string{"dana": "claude-chrome", "sam": "sider"}; !reflect.DeepEqual(by, want) {
		t.Errorf("by account = %v, want %v", by, want)
	}
}

// The entry limit is a counted gap, not an empty result.
func TestBrowserExtensions_EntryLimit(t *testing.T) {
	s, root := browserScanner(t, "linux", map[string]string{
		"home/dana/.config/google-chrome/Default/Extensions/" + claudeExt + "/1.0.1_0/": "",
		"home/dana/.config/google-chrome/A/":                                            "", "home/dana/.config/google-chrome/B/": "", "home/dana/.config/google-chrome/C/": "",
	})
	lim := safefs.DefaultLimits()
	lim.MaxEntries = 3
	s.fs = safefs.New(root, lim, time.Time{}, nil)
	wantExtensions(t, s)
	if s.fs.Gaps()[schema.GapSkippedCap] == 0 {
		t.Errorf("gaps = %v, want %s", s.fs.Gaps(), schema.GapSkippedCap)
	}
}

// linkDir makes a folder link: a junction on Windows, where a symbolic link
// needs a right that most accounts do not have.
func linkDir(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot make a junction: %v %s", err, out)
	}
}

// A person can put a link where the scan expects a folder. No link is
// followed, and each one that hides something known is counted.
func TestBrowserExtensions_LinksNotFollowed(t *testing.T) {
	const data = "home/dana/.config/google-chrome"
	real := "elsewhere/Default/Extensions/" + claudeExt + "/1.0.1_0/manifest.json"
	for name, tc := range map[string]struct {
		target, link string
		count        int
	}{
		"the data folder":       {"elsewhere", data, 1},
		"a profile":             {"elsewhere/Default", data + "/Profile 1", 1},
		"the Extensions folder": {"elsewhere/Default/Extensions", data + "/Default/Extensions", 1},
		"a known extension":     {"elsewhere/Default/Extensions/" + claudeExt, data + "/Default/Extensions/" + claudeExt, 1},
		"its version":           {"elsewhere/Default/Extensions/" + claudeExt + "/1.0.1_0", data + "/Default/Extensions/" + claudeExt + "/1.0.1_0", 1},
		"an unknown extension":  {"elsewhere/Default/Extensions/" + claudeExt, data + "/Default/Extensions/" + unknownExt, 0},
		"Chromium's own link":   {"elsewhere", data + "/SingletonSocket", 0},
		"a Firefox profile":     {"elsewhere/firefox", "home/dana/.mozilla/firefox/ab12cd34.default", 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, root := browserScanner(t, "linux", map[string]string{
				real:                                "{}",
				"elsewhere/firefox/extensions.json": `{"addons":[{"id":"browser-agent@kilo.ai","type":"extension","version":"0.3.0","active":true}]}`,
			})
			linkDir(t, filepath.Join(root, filepath.FromSlash(tc.target)), filepath.Join(root, filepath.FromSlash(tc.link)))
			wantExtensions(t, s)
			want := map[string]int{}
			if tc.count > 0 {
				want[safefs.GapLink] = tc.count
			}
			wantGaps(t, s, want)
		})
	}
}
