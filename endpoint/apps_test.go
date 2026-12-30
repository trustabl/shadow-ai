package endpoint

import (
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/schema"
)

const appPlist = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleShortVersionString</key><string>1.2.3</string></dict></plist>`

func TestApps_Darwin(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"Applications/Codex.app/Contents/Info.plist": appPlist,
		"Applications/Unknown.app/":                  "",
	})
	s := newTestScanner(t, env)
	got := s.apps()
	if len(got) != 1 || got[0].Product.ID != "codex" {
		t.Fatalf("got %+v", got)
	}
	want := schema.Evidence{"kind": "installed_app", "app": "Codex", "version": "1.2.3", "path": "/Applications/Codex.app"}
	if !reflect.DeepEqual(got[0].Evidence, want) {
		t.Fatalf("evidence %v", got[0].Evidence)
	}
}

func TestApps_WindowsUninstallKeys(t *testing.T) {
	env, _ := testEnv(t, "windows")
	reg, err := winreg.LoadFake([]byte(`{
	  "HKLM\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\codex": {"DisplayName": "Codex", "Publisher": "OpenAI", "DisplayVersion": "0.40.0"},
	  "HKU\\S-1-5-21-1\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\x": {"DisplayName": "Some Tool", "Publisher": "Acme"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	env.Registry = reg
	s := newTestScanner(t, env)
	s.homes = []Home{
		{Account: "dana", Path: "C:/Users/dana", SID: "S-1-5-21-1", Person: true},
		{Account: "lee", Path: "C:/Users/lee", SID: "S-1-5-21-2", Person: true},
	}
	got := s.apps()
	if len(got) != 1 || got[0].Product.ID != "codex" || got[0].Home != nil || got[0].Version != "0.40.0" {
		t.Fatalf("got %+v", got)
	}
	if n := s.fs.Gaps()[GapUnloadedProfile]; n != 1 || s.homes[0].Unloaded || !s.homes[1].Unloaded {
		t.Fatalf("registry_unloaded = %d, homes %+v, want lee's alone", n, s.homes)
	}
}

func TestApps_Dpkg(t *testing.T) {
	cases := []struct {
		name, cursorStatus string
		want               int
	}{
		{"installed", "install ok installed", 1},
		{"config-files", "deinstall ok config-files", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env, root := testEnv(t, "linux")
			writeTree(t, root, map[string]string{"var/lib/dpkg/status": "Package: cursor\nStatus: " + c.cursorStatus +
				"\nVersion: 0.45.1\n\nPackage: left-pad\nStatus: install ok installed\nVersion: 1.0\n"})
			got := newTestScanner(t, env).apps()
			if len(got) != c.want {
				t.Fatalf("got %+v", got)
			}
			if c.want == 1 && (got[0].Product.ID != "cursor" || got[0].Version != "0.45.1") {
				t.Fatalf("got %+v", got[0])
			}
		})
	}
}
