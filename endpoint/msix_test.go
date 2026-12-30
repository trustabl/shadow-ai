package endpoint

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	danaSID = "S-1-5-21-1"
	leeSID  = "S-1-5-21-2"
	appsDir = `C:\Program Files\WindowsApps\`
)

// fakeRegistry is a registry with the given keys and values.
func fakeRegistry(t *testing.T, keys map[string]map[string]string) winreg.Reader {
	t.Helper()
	raw, err := json.Marshal(keys)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := winreg.LoadFake(raw)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// failingRegistry answers err for the subkeys and values of one key, and for
// every key below it.
type failingRegistry struct {
	winreg.Reader
	at  string // `ROOT\path`
	err error
}

func (f failingRegistry) hit(root, path string) bool {
	return strings.HasPrefix(strings.ToLower(root+`\`+path), strings.ToLower(f.at))
}

func (f failingRegistry) SubKeys(root, path string) ([]string, error) {
	if f.hit(root, path) {
		return nil, f.err
	}
	return f.Reader.SubKeys(root, path)
}

func (f failingRegistry) Values(root, path string, names ...string) (map[string]string, error) {
	if f.hit(root, path) {
		return nil, f.err
	}
	return f.Reader.Values(root, path, names...)
}

// windowsScanner is a scanner over two homes, dana's and lee's, with the given
// registry keys and folders.
func windowsScanner(t *testing.T, keys map[string]map[string]string, folders ...string) *scanner {
	t.Helper()
	env, root := testEnv(t, "windows")
	tree := map[string]string{}
	for _, f := range folders {
		tree[strings.Replace(strings.ReplaceAll(f, `\`, "/"), "C:/", "C/", 1)+"/"] = ""
	}
	writeTree(t, root, tree)
	env.Registry = fakeRegistry(t, keys)
	s := newTestScanner(t, env)
	s.homes = []Home{
		{Account: "dana", Path: "C:/Users/dana", SID: danaSID, Person: true},
		{Account: "lee", Path: "C:/Users/lee", SID: leeSID, Person: true},
	}
	return s
}

// ownEntry is a package in an account's own list.
func ownEntry(keys map[string]map[string]string, sid, full string) {
	keys[`HKU\`+sid+msixAccountKey+`\`+full] = map[string]string{"PackageRootFolder": appsDir + full}
}

const (
	claudeMSIX = "Claude_20.10192.0.0_x64__pzs8sxrjxfjjc"
	codexMSIX  = "OpenAI.Codex_26.1218.14179.0_x64__2p2nqsd0c76g0"
)

func TestMSIX_SignedInAccount(t *testing.T) {
	keys := map[string]map[string]string{}
	for _, full := range []string{claudeMSIX, codexMSIX,
		"Claude_20.10192.0.0_neutral_split.scale-150_pzs8sxrjxfjjc",   // a screen size
		"Claude_20.10192.0.0_neutral_~_pzs8sxrjxfjjc",                 // the bundle
		"Claude_20.10192.0.0_x64__cw5n1h2txyewy",                      // another publisher's Claude
		"Microsoft.WindowsNotepad_11.2510.14.0_x64__8wekyb3d8bbwe",    // not an AI app
		"Claude.Notes_1.0.0.0_x64__pzs8sxrjxfjjc", "garbage", "a_b_c", // no such name, and no full name
	} {
		ownEntry(keys, danaSID, full)
	}
	s := windowsScanner(t, keys, appsDir+claudeMSIX, appsDir+codexMSIX,
		appsDir+"Claude_20.10192.0.0_neutral_split.scale-150_pzs8sxrjxfjjc")
	got := s.msixApps()
	if len(got) != 2 {
		t.Fatalf("got %d findings: %+v", len(got), got)
	}
	want := schema.Evidence{"kind": "installed_app", "app": "Claude", "version": "20.10192.0.0",
		"path": "C:/Program Files/WindowsApps/" + claudeMSIX}
	if got[0].Product.ID != "claude-desktop" || got[0].Home != &s.homes[0] || !reflect.DeepEqual(got[0].Evidence, want) {
		t.Errorf("got %s %+v", got[0].Product.ID, got[0])
	}
	if got[1].Product.ID != "chatgpt-desktop" || got[1].Version != "26.1218.14179.0" {
		t.Errorf("got %s %+v", got[1].Product.ID, got[1])
	}
	if g := s.fs.Gaps(); len(g) != 0 {
		t.Errorf("gaps %v", g)
	}
}

// An account that is not signed in has no hive of its own to read, which is
// the usual case for a scan that runs as SYSTEM at night.
func TestMSIX_AccountNotSignedIn(t *testing.T) {
	keys := map[string]map[string]string{
		`HKLM\` + msixStoreKey + `\` + leeSID + `\` + claudeMSIX: {},
		`HKLM\` + msixStoreKey + `\` + leeSID + `\` + codexMSIX:  {},
		`HKLM\` + msixMachineKey + `\` + claudeMSIX:              {"Path": appsDir + claudeMSIX},
	}
	s := windowsScanner(t, keys, appsDir+claudeMSIX)
	got := s.msixApps()
	if len(got) != 1 || got[0].Product.ID != "claude-desktop" || got[0].Home != &s.homes[1] {
		t.Fatalf("got %+v", got)
	}
}

// Windows leaves entries behind when an app is updated or removed.
func TestMSIX_OldEntries(t *testing.T) {
	keys := map[string]map[string]string{}
	const (
		older = "Claude_20.9.0.0_x64__pzs8sxrjxfjjc"
		newer = "Claude_20.10.0.0_x64__pzs8sxrjxfjjc"
	)
	ownEntry(keys, danaSID, older)
	ownEntry(keys, danaSID, newer)
	ownEntry(keys, danaSID, codexMSIX) // its folder is gone
	s := windowsScanner(t, keys, appsDir+older, appsDir+newer)
	got := s.msixApps()
	if len(got) != 1 || got[0].Version != "20.10.0.0" {
		t.Fatalf("want the newest version only, got %+v", got)
	}
}

func TestMSIX_ListNotRead(t *testing.T) {
	keys := map[string]map[string]string{}
	ownEntry(keys, danaSID, claudeMSIX)
	for _, c := range []struct {
		err  error
		code string
	}{
		{winreg.ErrDenied, schema.GapReadDenied("registry")},
		{winreg.ErrCap, schema.GapSkippedCap}, // more entries than the reader takes
	} {
		s := windowsScanner(t, keys, appsDir+claudeMSIX)
		s.env.Registry = failingRegistry{s.env.Registry, `HKU\` + danaSID + msixAccountKey, c.err}
		if got := s.msixApps(); len(got) != 0 {
			t.Errorf("%v: got %+v", c.err, got)
		}
		if n := s.fs.Gaps()[c.code]; n != 1 {
			t.Errorf("%v: %s = %d", c.err, c.code, n)
		}
	}
}

func TestMSIXIdentity(t *testing.T) {
	name, family, version, ok := msixIdentity(claudeMSIX)
	if !ok || name != "Claude" || family != "Claude_pzs8sxrjxfjjc" || version != "20.10192.0.0" {
		t.Fatalf("got %q %q %q %v", name, family, version, ok)
	}
	for _, bad := range []string{
		"", "_", "____", "Claude", "Claude_20.10192.0.0_x64__", "Claude_20.10192_x64__pzs8sxrjxfjjc",
		"Claude_20.10192.0.0_x64_pzs8sxrjxfjjc", "Claude_20.10192.0.0_x64__pzs8sxrjxfjji",
		"Cl_1.0.0.0_x64__pzs8sxrjxfjjc", strings.Repeat("a", 51) + "_1.0.0.0_x64__pzs8sxrjxfjjc",
		"Claude_999999.0.0.0_x64__pzs8sxrjxfjjc", "Claude<b>_1.0.0.0_x64__pzs8sxrjxfjjc",
	} {
		if _, _, _, ok := msixIdentity(bad); ok {
			t.Errorf("%q was taken for a package", bad)
		}
	}
}

func FuzzMSIXIdentity(f *testing.F) {
	f.Add(claudeMSIX)
	f.Add("Claude_20.10192.0.0_neutral_~_pzs8sxrjxfjjc")
	f.Fuzz(func(t *testing.T, full string) {
		name, family, version, ok := msixIdentity(full)
		if ok && (!strings.HasPrefix(full, name+"_"+version+"_") || !strings.HasPrefix(family, name+"_") || !validVersion(version)) {
			t.Fatalf("%q gave %q %q %q", full, name, family, version)
		}
	})
}
