package fleet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

var (
	bundleOnce sync.Once
	bundleVal  *signatures.Bundle
	bundleErr  error
)

func testBundle(tb testing.TB) *signatures.Bundle {
	tb.Helper()
	bundleOnce.Do(func() { bundleVal, bundleErr = signatures.Embedded() })
	if bundleErr != nil {
		tb.Fatalf("Embedded: %v", bundleErr)
	}
	return bundleVal
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func macHost() host {
	return host{
		ID:                101,
		Hostname:          "mac-0142",
		Platform:          "darwin",
		OSVersion:         "15.2",
		HardwareSerial:    "TESTSERIAL0142",
		UUID:              "11111111-2222-4333-8444-555555555555",
		SeenTime:          "2026-01-15T08:00:00Z",
		SoftwareUpdatedAt: "2026-01-15T07:00:00Z",
		Software: []software{
			{Name: "Cursor", Version: "0.45.0", Source: "apps", InstalledPaths: []string{"/Applications/Cursor.app"}},
			{Name: "Claude", Version: "0.9.0", Source: "apps", InstalledPaths: []string{"/Applications/Claude.app"}},
			{Name: "Google Chrome", Version: "131.0", Source: "apps", InstalledPaths: []string{"/Applications/Google Chrome.app"}},
			{Name: "@anthropic-ai/claude-code", Version: "2.1.0", Source: "npm_packages", InstalledPaths: []string{"/Users/dana/.npm-global/lib/node_modules/@anthropic-ai/claude-code"}},
			{Name: "codex", Version: "0.40.0", Source: "homebrew_packages"},
			{Name: "anthropic.claude-code", Version: "2.0.1", Source: "vscode_extensions", ExtensionFor: "vscode"},
			{Name: "Claude", Version: "1.0.0", Source: "chrome_extensions", ExtensionID: "fcoeoabgfenejglbffodgkkbkcdhcgfn", ExtensionFor: "chrome"},
		},
	}
}

func TestDeviceName(t *testing.T) {
	long := strings.Repeat("a", 300)
	tests := []struct {
		name string
		h    host
		want string
		ok   bool
	}{
		{"fqdn", host{Hostname: "Mac-0142.corp.test."}, "mac-0142.corp.test", true},
		{"computer name", host{Hostname: "", ComputerName: "SRV-0012"}, "srv-0012", true},
		{"sanitized hostname first", host{Hostname: "bad name!", ComputerName: "Dana's Mac"}, "bad-name-", true},
		{"leading dashes cut", host{Hostname: "  ", ComputerName: "--Win 0077"}, "win-0077", true},
		{"none", host{}, "", false},
	}
	for _, tc := range tests {
		got, ok := deviceName(tc.h)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: deviceName = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
	got, ok := deviceName(host{Hostname: long})
	if ok {
		if len(got) > 253 {
			t.Errorf("long name is %d bytes", len(got))
		}
		if _, valid := schema.ParseKey("device-name:" + got); !valid {
			t.Errorf("long name %q is not a valid key", got)
		}
	}
}

func TestSerialKeyAndUUIDKey(t *testing.T) {
	if got, want := serialKey(" C02ABC123XYZ\n"), "device-serial:fbf6bd81298995a363f1418b2941bb4c995696c93f3a27e2cb83d7703b030927"; got != want {
		t.Errorf("serialKey = %q", got)
	}
	if got, want := uuidKey("4C4C4544-0035-4B10-8044-B2C04F4E4D32"), "device-uuid:da64b0898de3cfd2c7d08e7cdfdd073f8aaf7ad6926587dc0d6c75b35839f10b"; got != want {
		t.Errorf("uuidKey = %q", got)
	}
	if serialKey("  ") != "" || uuidKey("") != "" {
		t.Error("a blank value gave a key")
	}
}

func TestDeviceKeys(t *testing.T) {
	b := testBundle(t)
	hasPrefix := func(keys []string, p string) []string {
		var out []string
		for _, k := range keys {
			if strings.HasPrefix(k, p) {
				out = append(out, k)
			}
		}
		return out
	}
	a := deviceKeys(host{ID: 7, HardwareSerial: "testserial0142"}, "mac-0142", b)
	c := deviceKeys(host{ID: 7, HardwareSerial: "TESTSERIAL0142 "}, "mac-0142", b)
	if !slices.Equal(a, c) {
		t.Errorf("serial case or space changed the keys: %v vs %v", a, c)
	}
	if got := hasPrefix(a, "device-serial:"); !slices.Equal(got, []string{"device-serial:" + sum("TESTSERIAL0142")}) {
		t.Errorf("serial key = %v", got)
	}
	u := "11111111-2222-4333-8444-555555555555"
	up := deviceKeys(host{UUID: strings.ToUpper(u)}, "x", b)
	lo := deviceKeys(host{UUID: u}, "x", b)
	if !slices.Equal(up, lo) || !slices.Contains(lo, "device-uuid:"+sum(u)) {
		t.Errorf("uuid keys = %v and %v", up, lo)
	}
	for _, h := range []host{
		{HardwareSerial: "To be filled by O.E.M."},
		{HardwareSerial: "0"},
		{UUID: "00000000-0000-0000-0000-000000000000"},
		{UUID: "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF"},
	} {
		keys := deviceKeys(h, "x", b)
		if len(hasPrefix(keys, "device-serial:"))+len(hasPrefix(keys, "device-uuid:")) != 0 {
			t.Errorf("junk %+v gave keys %v", h, keys)
		}
	}
	if !slices.Contains(a, "device-mdm:fleet:7") {
		t.Errorf("no mdm key in %v", a)
	}
	if got := hasPrefix(deviceKeys(host{}, "x", b), "device-mdm:"); len(got) != 0 {
		t.Errorf("id 0 gave %v", got)
	}
	full := deviceKeys(macHost(), "mac-0142", b)
	if !sort.StringsAreSorted(full) {
		t.Errorf("keys are not sorted: %v", full)
	}
	for _, k := range full {
		if _, ok := schema.ParseKey(k); !ok {
			t.Errorf("key %q is refused", k)
		}
	}
}

func TestOSOf(t *testing.T) {
	for in, want := range map[string]string{
		"darwin": "darwin", "windows": "windows", "ubuntu": "linux", "rhel": "linux",
		"amzn": "linux", "ios": "", "chrome": "", "": "",
	} {
		if got := osOf(in); got != want {
			t.Errorf("osOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOSVersion(t *testing.T) {
	for in, want := range map[string]string{
		"15.2":               "15.2",
		"macOS 14.5.0":       "14.5.0",
		"Ubuntu 24.04.1 LTS": "24.04.1",
		"Windows 11 Enterprise 23H2 10.0.22631.3880": "10.0.22631.3880",
		"Debian GNU/Linux 12":                        "12",
		"":                                           "",
	} {
		if got := osVersion(in); got != want {
			t.Errorf("osVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestObservedAt(t *testing.T) {
	now := connectortest.Now
	tests := []struct {
		raws []string
		want string
	}{
		{[]string{"2026-01-14T08:00:00.123456Z"}, "2026-01-14T08:00:00Z"},
		{[]string{"0001-01-01T00:00:00Z", "2026-01-10T00:00:00+08:00"}, "2026-01-09T16:00:00Z"},
		{[]string{"2027-01-01T00:00:00Z"}, "2026-01-15T09:30:00Z"},
		{[]string{"garbage"}, "2026-01-15T09:30:00Z"},
		{nil, "2026-01-15T09:30:00Z"},
	}
	for _, tc := range tests {
		if got := observedAt(now, tc.raws...); got != tc.want {
			t.Errorf("observedAt(%q) = %q, want %q", tc.raws, got, tc.want)
		}
	}
	_ = time.Second
}

func TestRowOf(t *testing.T) {
	b := testBundle(t)
	tests := []struct {
		name  string
		s     software
		row   signatures.Row
		match string
	}{
		{"mac app with path", software{Name: "Cursor", Source: "apps", InstalledPaths: []string{"/Applications/Cursor.app"}},
			signatures.Row{Kind: signatures.RowMacApp, Name: "Cursor.app"}, "cursor"},
		{"mac app no path", software{Name: "Claude", Source: "apps"},
			signatures.Row{Kind: signatures.RowMacApp, Name: "Claude.app"}, "claude-desktop"},
		{"windows program", software{Name: "Cursor (User)", Vendor: "Anysphere", Source: "programs"},
			signatures.Row{Kind: signatures.RowWinApp, Name: "Cursor (User)", Publisher: "Anysphere"}, "cursor"},
		{"chrome extension", software{Name: "Claude", ExtensionID: "fcoeoabgfenejglbffodgkkbkcdhcgfn", Source: "chrome_extensions"},
			signatures.Row{Kind: signatures.RowBrowser, Name: "fcoeoabgfenejglbffodgkkbkcdhcgfn"}, "claude-chrome"},
		{"firefox add-on", software{Name: "Glean", ExtensionID: "{315f61e5-f0ce-4d6e-a521-70e8da512405}", Source: "firefox_addons"},
			signatures.Row{Kind: signatures.RowBrowser, Name: "{315f61e5-f0ce-4d6e-a521-70e8da512405}"}, "glean-extension"},
		{"jetbrains plugin", software{Name: "Cline", Source: "jetbrains_plugins", ExtensionFor: "PyCharm"},
			signatures.Row{Kind: signatures.RowJetBrains, Name: "Cline"}, "cline"},
		{"go binary", software{Name: "github-mcp-server", Source: "go_binaries", InstalledPaths: []string{"/usr/local/bin/github-mcp-server"}},
			signatures.Row{Kind: signatures.RowProcess, Name: "github-mcp-server", Path: "/usr/local/bin/github-mcp-server"}, "github-mcp-server"},
	}
	for _, tc := range tests {
		got, ok := rowOf(tc.s, "")
		if !ok {
			t.Errorf("%s: no row", tc.name)
			continue
		}
		if got.Kind != tc.row.Kind || got.Name != tc.row.Name || got.Publisher != tc.row.Publisher || got.Path != tc.row.Path {
			t.Errorf("%s: row = %+v, want %+v", tc.name, got, tc.row)
		}
		m, ok := b.Match(got)
		if !ok || m.Product.ID != tc.match {
			t.Errorf("%s: match = %v, %v; want %s", tc.name, m.Product, ok, tc.match)
		}
	}
	if _, ok := rowOf(software{Name: "git", Source: "chocolatey"}, ""); ok {
		t.Error("chocolatey gave a row")
	}
	kinds := map[string]string{
		"deb_packages": signatures.RowPackage, "rpm_packages": signatures.RowPackage,
		"homebrew_packages": signatures.RowBrew, "npm_packages": signatures.RowNPM,
		"python_packages": signatures.RowPython, "vscode_extensions": signatures.RowExtension,
		"jetbrains_plugins": signatures.RowJetBrains, "firefox_addons": signatures.RowBrowser,
	}
	for src, kind := range kinds {
		got, ok := rowOf(software{Name: "x", ExtensionID: "x", Version: "1.2", Source: src}, "")
		if !ok || got.Kind != kind || got.Version != "1.2" {
			t.Errorf("%s: row = %+v, %v", src, got, ok)
		}
	}
}

// Fleet stores every Python package of a Linux host as python3-<name>,
// lowercased, and keeps the package's own name on macOS and Windows. The row
// drops the prefix once, on Linux only, so a Linux host's Python agents match.
func TestRowOf_PythonOnLinuxDropsFleetsPrefix(t *testing.T) {
	b := testBundle(t)
	tests := []struct {
		name, hostOS, stored, want, match string
	}{
		{"linux", "linux", "python3-aider-chat", "aider-chat", "aider"},
		{"linux, underscore and Fleet's lowercase", "linux", "python3-open_interpreter", "open_interpreter", "open-interpreter"},
		{"linux, a package named python3-x", "linux", "python3-python3-openid", "python3-openid", ""},
		{"macOS keeps the name", "darwin", "aider-chat", "aider-chat", "aider"},
		{"windows keeps the name", "windows", "python3-openid", "python3-openid", ""},
	}
	for _, tc := range tests {
		got, ok := rowOf(software{Name: tc.stored, Version: "1.0", Source: "python_packages"}, tc.hostOS)
		if !ok || got.Kind != signatures.RowPython || got.Name != tc.want {
			t.Errorf("%s: row = %+v, %v; want name %q", tc.name, got, ok, tc.want)
			continue
		}
		m, ok := b.Match(got)
		matched := ""
		if ok && m.Product != nil {
			matched = m.Product.ID
		}
		if matched != tc.match {
			t.Errorf("%s: match = %q, want %q", tc.name, matched, tc.match)
		}
	}
}

func TestLocalPath(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/dana/.npm-global/lib/node_modules/@anthropic-ai/claude-code": "~/.npm-global/lib/node_modules/@anthropic-ai/claude-code",
		`C:\Users\lee\AppData\Local\Programs\cursor\`:                        "~/AppData/Local/Programs/cursor",
		"/System/Volumes/Data/Users/dana/bin/x":                              "~/bin/x",
		"/root/.local/bin/x":                                                 "~/.local/bin/x",
		"/usr/local/bin/x":                                                   "/usr/local/bin/x",
		"/home/dana":                                                         "~",
	} {
		if got := localPath(in); got != want {
			t.Errorf("localPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func checkEvidenceFields(t *testing.T, ev schema.Evidence) {
	t.Helper()
	kind, _ := ev["kind"].(string)
	for f, v := range ev {
		if f == "kind" {
			continue
		}
		s, ok := v.(string)
		if !ok || !schema.KeepEvidenceValue(kind, f, s) {
			t.Errorf("evidence %s.%s = %v is refused", kind, f, v)
		}
	}
}

func TestEvidenceOf(t *testing.T) {
	b := testBundle(t)
	prod := func(id string) signatures.Match {
		for _, row := range []signatures.Row{
			{Kind: signatures.RowNPM, Name: "@anthropic-ai/claude-code"},
			{Kind: signatures.RowMacApp, Name: "Cursor.app"},
		} {
			if m, ok := b.Match(row); ok && m.Product.ID == id {
				return m
			}
		}
		t.Fatalf("no product %s", id)
		return signatures.Match{}
	}
	cc := prod("claude")
	cur := prod("cursor")
	tests := []struct {
		name string
		s    software
		m    signatures.Match
		want schema.Evidence
		left int
	}{
		{"npm", software{Name: "@anthropic-ai/claude-code", Version: "2.1.0", Source: "npm_packages",
			InstalledPaths: []string{"/Users/dana/.npm-global/lib/node_modules/@anthropic-ai/claude-code"}}, cc,
			schema.Evidence{"kind": "npm_package", "package": "@anthropic-ai/claude-code", "version": "2.1.0",
				"path": "~/.npm-global/lib/node_modules/@anthropic-ai/claude-code"}, 0},
		{"vscode", software{Name: "anthropic.claude-code", Version: "2.0.1", Source: "vscode_extensions", ExtensionFor: "vscode"}, cc,
			schema.Evidence{"kind": "ide_extension", "extension": "anthropic.claude-code", "publisher": "anthropic",
				"version": "2.0.1", "ide": "vscode"}, 0},
		{"vscode id without a dot", software{Name: "claudecode", Version: "2.0.1", Source: "vscode_extensions", ExtensionFor: "vscode"}, cc,
			schema.Evidence{"kind": "ide_extension", "extension": "claudecode", "version": "2.0.1", "ide": "vscode"}, 0},
		{"chrome browser field", software{Name: "Claude", Version: "1.0.0", Source: "chrome_extensions",
			ExtensionID: "fcoeoabgfenejglbffodgkkbkcdhcgfn", Browser: "chrome"}, cc,
			schema.Evidence{"kind": "browser_extension", "extension": "fcoeoabgfenejglbffodgkkbkcdhcgfn",
				"version": "1.0.0", "browser": "chrome"}, 0},
		{"firefox default", software{Name: "x", Version: "1.0.0", Source: "firefox_addons", ExtensionID: "x@y"}, cc,
			schema.Evidence{"kind": "browser_extension", "extension": "x@y", "version": "1.0.0", "browser": "firefox"}, 0},
		{"firefox guid", software{Name: "Glean", Version: "1.0.0", Source: "firefox_addons", ExtensionFor: "firefox",
			ExtensionID: "{315f61e5-f0ce-4d6e-a521-70e8da512405}"}, cc,
			schema.Evidence{"kind": "browser_extension", "extension": "315f61e5-f0ce-4d6e-a521-70e8da512405",
				"version": "1.0.0", "browser": "firefox"}, 0},
		{"jetbrains plugin", software{Name: "Junie, the AI coding agent by JetBrains", Version: "262.1.2", Vendor: "JetBrains",
			Source: "jetbrains_plugins", ExtensionFor: "IntelliJIdea",
			InstalledPaths: []string{"/Users/dana/Library/Application Support/JetBrains/IntelliJIdea2026.3/plugins/junie"}}, cc,
			schema.Evidence{"kind": "installed_app", "app": "Junie, the AI coding agent by JetBrains", "version": "262.1.2",
				"publisher": "JetBrains", "path": "~/Library/Application Support/JetBrains/IntelliJIdea2026.3/plugins/junie"}, 0},
		{"program", software{Name: "Cursor", Version: "0.45.0", Vendor: "Anysphere", Source: "programs",
			InstalledPaths: []string{`C:\Users\lee\AppData\Local\Programs\cursor\`}}, cur,
			schema.Evidence{"kind": "installed_app", "app": "Cursor", "version": "0.45.0", "publisher": "Anysphere",
				"path": "~/AppData/Local/Programs/cursor"}, 0},
		{"version falls to match", software{Name: "Cursor", Source: "apps"}, signatures.Match{Product: cur.Product, Version: "9.9"},
			schema.Evidence{"kind": "installed_app", "app": "Cursor", "version": "9.9"}, 0},
		{"bad version", software{Name: "Cursor", Version: "1.0 beta", Source: "apps"}, cur,
			schema.Evidence{"kind": "installed_app", "app": "Cursor"}, 1},
		{"bad path", software{Name: "Cursor", Version: "1.0", Source: "apps", InstalledPaths: []string{"/home/dana"}}, cur,
			schema.Evidence{"kind": "installed_app", "app": "Cursor", "version": "1.0"}, 1},
		{"bad required", software{Name: "Bad Name With Spaces", Version: "1.0", Source: "npm_packages"}, cc,
			schema.Evidence{"kind": "installed_app", "app": cc.Product.Name, "version": "1.0"}, 1},
	}
	for _, tc := range tests {
		got, left := evidenceOf(tc.s, tc.m)
		if !reflect.DeepEqual(got, tc.want) || left != tc.left {
			t.Errorf("%s: evidence = %v, %d; want %v, %d", tc.name, got, left, tc.want, tc.left)
		}
		checkEvidenceFields(t, got)
	}
}

func TestMapHost(t *testing.T) {
	b := testBundle(t)
	info := fleetConnector{}.Info()
	m := mapHost(macHost(), b, connectortest.Now)
	keys := []string{
		"device-mdm:fleet:101",
		"device-name:mac-0142",
		"device-serial:" + sum("TESTSERIAL0142"),
		"device-uuid:" + sum("11111111-2222-4333-8444-555555555555"),
	}
	if len(m.Observations) == 0 {
		t.Fatal("no observations")
	}
	wantDevice := schema.Observation{
		Kind: "device", Source: "device:mac-0142", ObservedAt: "2026-01-15T08:00:00Z", Confidence: 90,
		Evidence: schema.Evidence{"kind": "api_record", "provider": "fleet", "endpoint": "/api/v1/fleet/hosts", "record_id": "101"},
		Role:     "found", Keys: keys,
		Attributes: schema.Attributes{"device": "mac-0142", "os": "darwin", "os_version": "15.2", "managed_by": "fleet"},
	}
	if !reflect.DeepEqual(m.Observations[0], wantDevice) {
		t.Errorf("device = %+v\nwant     %+v", m.Observations[0], wantDevice)
	}
	var fps []string
	for _, o := range m.Observations[1:] {
		if o.Kind != schema.KindAgent || o.Role != "found" || o.Source != "device:mac-0142" || !slices.Equal(o.Keys, keys) {
			t.Errorf("agent observation %+v", o)
		}
		if o.ObservedAt != "2026-01-15T07:00:00Z" {
			t.Errorf("agent observed_at = %q", o.ObservedAt)
		}
		fps = append(fps, o.Fingerprint)
	}
	if want := []string{"process:claude", "process:claude", "process:claude-chrome", "process:codex", "process:cursor"}; !slices.Equal(fps, want) {
		t.Errorf("fingerprints = %v, want %v", fps, want)
	}
	if m.Unattributed != 1 {
		t.Errorf("Unattributed = %d", m.Unattributed)
	}
	if m.Read != 9 {
		t.Errorf("Read = %d", m.Read)
	}
	if m.NoSoftware || m.LeftOut != 0 {
		t.Errorf("NoSoftware %v LeftOut %d", m.NoSoftware, m.LeftOut)
	}
	if problems := connectortest.CheckOutput(info, &connector.Output{Observations: m.Observations, Read: 1}); len(problems) != 0 {
		t.Errorf("CheckOutput: %v", problems)
	}
}

func TestMapHost_NoSoftware(t *testing.T) {
	h := macHost()
	h.Software = []software{}
	m := mapHost(h, testBundle(t), connectortest.Now)
	if len(m.Observations) != 1 || m.Observations[0].Kind != schema.KindDevice || !m.NoSoftware || m.Read != 1 {
		t.Errorf("got %d observations, NoSoftware %v, Read %d", len(m.Observations), m.NoSoftware, m.Read)
	}
}

func TestMapHost_NoName(t *testing.T) {
	h := host{ID: 5, Software: []software{{Name: "Cursor", Source: "apps"}}}
	m := mapHost(h, testBundle(t), connectortest.Now)
	if len(m.Observations) != 0 || m.Unattributed != 1 {
		t.Errorf("got %d observations, Unattributed %d", len(m.Observations), m.Unattributed)
	}
	if m.Read != 3 {
		t.Errorf("Read = %d, want 3", m.Read)
	}
}

func TestMapHost_RawIDsNeverInOutput(t *testing.T) {
	m := mapHost(macHost(), testBundle(t), connectortest.Now)
	raw, err := json.Marshal(m.Observations)
	if err != nil {
		t.Fatal(err)
	}
	low := strings.ToLower(string(raw))
	for _, secret := range []string{"TESTSERIAL0142", "11111111-2222-4333-8444-555555555555"} {
		if strings.Contains(low, strings.ToLower(secret)) {
			t.Errorf("output holds a raw id")
		}
	}
}

func FuzzMapHost(f *testing.F) {
	b := testBundle(f)
	info := fleetConnector{}.Info()
	hosts := []host{
		macHost(),
		{ID: 1, Hostname: "Mac-0142.corp.test.", ComputerName: "Dana's Mac", Platform: "ubuntu", Software: []software{}},
		{ID: 2, Hostname: "win-0077", Platform: "windows", OSVersion: "Windows 11 Enterprise 23H2 10.0.22631.3880",
			Software: []software{
				{Name: "Cursor (User)", Vendor: "Anysphere", Source: "programs", InstalledPaths: []string{`C:\Users\lee\AppData\Local\Programs\cursor\`}},
				{Name: "x", Version: "1.0 beta", Source: "npm_packages", InstalledPaths: []string{"/home/dana"}},
			}},
		{Hostname: "srv-0012", Platform: "rhel", Software: []software{{Name: "github-mcp-server", Source: "go_binaries", InstalledPaths: []string{"/root/go/bin/github-mcp-server"}}}},
	}
	for _, h := range hosts {
		raw, err := json.Marshal(h)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var h host
		if json.Unmarshal(data, &h) != nil {
			t.Skip()
		}
		m := mapHost(h, b, connectortest.Now)
		out := &connector.Output{Observations: m.Observations, Read: 1}
		if problems := connectortest.CheckOutput(info, out); len(problems) != 0 {
			t.Fatalf("CheckOutput: %v", problems)
		}
	})
}
