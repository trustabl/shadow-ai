package endpoint

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// linuxScanner is a scanner over dana's home and the given files.
func linuxScanner(t *testing.T, files map[string]string) (*scanner, string) {
	t.Helper()
	env, root := testEnv(t, "linux")
	writeTree(t, root, files)
	s := newTestScanner(t, env)
	s.homes = danaHome()
	return s, root
}

// rpmDatabase is a small database with cursor and claude-code among 28 others.
func rpmDatabase(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("internal", "rpmdb", "testdata", "rpmdb.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func checkRPM(t *testing.T, got []Finding) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	want := schema.Evidence{"kind": "installed_app", "app": "cursor", "version": "3.36.19"}
	if got[0].Product.ID != "cursor" || got[0].Home != nil || !reflect.DeepEqual(got[0].Evidence, want) {
		t.Errorf("got %+v", got[0])
	}
	if got[1].Product.ID != "claude" || got[1].Version != "2.1.352" {
		t.Errorf("got %+v", got[1])
	}
}

func TestRPM(t *testing.T) {
	db := rpmDatabase(t)
	for name, files := range map[string]map[string]string{
		"new folder":           {"usr/lib/sysimage/rpm/rpmdb.sqlite": db},
		"old folder":           {"var/lib/rpm/rpmdb.sqlite": db},
		"nothing in the first": {"usr/lib/sysimage/rpm/.migrated": "", "var/lib/rpm/rpmdb.sqlite": db},
		"nothing waiting":      {"usr/lib/sysimage/rpm/rpmdb.sqlite": db, "usr/lib/sysimage/rpm/rpmdb.sqlite-wal": ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := linuxScanner(t, files)
			checkRPM(t, s.appRPM())
			if g := s.fs.Gaps(); len(g) != 0 {
				t.Errorf("gaps %v", g)
			}
		})
	}
}

// On Fedora the old folder is a link to the new one.
func TestRPM_LinkedFolder(t *testing.T) {
	s, root := linuxScanner(t, map[string]string{"data/rpm/rpmdb.sqlite": rpmDatabase(t), "var/lib/": ""})
	if err := os.Symlink(filepath.Join(root, "data", "rpm"), filepath.Join(root, "var", "lib", "rpm")); err != nil {
		t.Skip("no links here:", err)
	}
	checkRPM(t, s.appRPM())
}

// What a damaged database still gives is kept, and the rest is named.
func TestRPM_NotAllRead(t *testing.T) {
	db := rpmDatabase(t)
	const p = "var/lib/rpm/rpmdb.sqlite"
	for name, c := range map[string]struct {
		files map[string]string
		found int
	}{
		"not a database":     {map[string]string{p: strings.Repeat("text ", 100)}, 0},
		"cut":                {map[string]string{p: db[:len(db)*3/4]}, 0},
		"an install running": {map[string]string{p: db, p + "-wal": "frames"}, 2},
	} {
		s, _ := linuxScanner(t, c.files)
		if got := s.appRPM(); len(got) != c.found {
			t.Errorf("%s: got %+v", name, got)
		}
		if g := s.fs.Gaps(); !reflect.DeepEqual(g, map[string]int{GapUnparsed: 1}) {
			t.Errorf("%s: gaps %v", name, g)
		}
	}
}

func TestSnap(t *testing.T) {
	s, _ := linuxScanner(t, map[string]string{
		"snap/README":                                  "",
		"snap/codex/current/meta/snap.yaml":            "name: codex\nversion: 0.114.0\napps:\n  codex:\n    version: 9\n",
		"snap/opencode/current/meta/snap.yaml":         "name: opencode\r\nversion: \"1.19.6\"\r\nconfinement: classic\r\n",
		"snap/cline/12/meta/snap.yaml":                 "version: 3.0.77\n", // turned off
		"snap/hello-world/current/meta/snap.yaml":      "version: 6.4\n",
		"snap/copilot-cli/current/meta/snap.yaml":      strings.Repeat("# text\n", maxSnapHead/7+1) + "version: 1\n",
		"var/lib/snapd/snap/codex/current/meta/x":      "",
		"var/lib/snapd/snap/claude-code/current/x/y/z": "",
		"home/dana/snap/codex/current/config.toml":     "",
		"home/dana/snap/opencode/common/x":             "", // a classic snap uses the usual place
		"home/dana/snap/hello-world/common/x":          "",
	})
	got := map[string]string{}
	for _, f := range s.appSnap() {
		got[f.Product.ID] = f.Version + " " + f.Evidence["path"].(string)
	}
	want := map[string]string{
		"codex": "0.114.0 /snap/codex", "opencode": "1.19.6 /snap/opencode",
		"github-copilot": " /snap/copilot-cli", // its version is past what is read
		"claude":         " /var/lib/snapd/snap/claude-code",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	// The settings of the Codex snap are in the home and are not read.
	if g := s.fs.Gaps(); !reflect.DeepEqual(g, map[string]int{GapSnapSettings: 1}) {
		t.Errorf("gaps %v", g)
	}
}

// Where /snap is a link to the other folder, each snap is found once.
func TestSnap_LinkedFolder(t *testing.T) {
	s, root := linuxScanner(t, map[string]string{"var/lib/snapd/snap/codex/7/meta/snap.yaml": "version: 0.114.0\n"})
	snaps := filepath.Join(root, "var", "lib", "snapd", "snap")
	if err := os.Symlink(snaps, filepath.Join(root, "snap")); err != nil {
		t.Skip("no links here:", err)
	}
	if err := os.Symlink("7", filepath.Join(snaps, "codex", "current")); err != nil {
		t.Fatal(err)
	}
	if got := s.appSnap(); len(got) != 1 || got[0].Version != "0.114.0" {
		t.Errorf("got %+v", got)
	}
	if g := s.fs.Gaps(); len(g) != 0 {
		t.Errorf("gaps %v", g)
	}
}

func TestFlatpak(t *testing.T) {
	const id = "ai.opencode.opencode"
	s, _ := linuxScanner(t, map[string]string{
		"var/lib/flatpak/app/" + id + "/current/x":                    "",
		"var/lib/flatpak/app/org.gnome.Maps/current/x":                "",
		"home/dana/.local/share/flatpak/app/" + id + "/current/x":     "",
		"home/dana/.local/share/flatpak/app/" + id + ".old/current/x": "",
	})
	got := s.appFlatpak()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	want := schema.Evidence{"kind": "installed_app", "app": id, "path": "/var/lib/flatpak/app/" + id}
	if got[0].Product.ID != "opencode" || got[0].Home != nil || !reflect.DeepEqual(got[0].Evidence, want) {
		t.Errorf("got %+v", got[0])
	}
	if got[1].Home != &s.homes[0] || got[1].Evidence["path"] != "~/.local/share/flatpak/app/"+id {
		t.Errorf("got %+v", got[1])
	}
	s, _ = linuxScanner(t, map[string]string{"var/lib/flatpak/app/" + id + "/x86_64/stable/x": ""})
	if got := s.appFlatpak(); len(got) != 0 {
		t.Errorf("an app that was removed: got %+v", got)
	}
}
