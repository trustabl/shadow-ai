//go:build unix

package endpoint

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/schema"
)

// Homebrew moves an app to the Applications folder and leaves a link to it, in a folder
// named by the version it was then. That is no second app. An app that is kept elsewhere
// is listed without a version, and a cask that holds the program itself with one.
func TestPackages_CaskLinksToApp(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"Applications/Claude.app/Contents/Info.plist":     appPlist,
		"opt/homebrew/Caskroom/claude/1.3883.0/":          "",
		"opt/homebrew/Caskroom/claude-code/2.0.54/claude": "x",
		"opt/homebrew/Caskroom/cursor/2.1.39/":            "",
	})
	for link, app := range map[string]string{
		"claude/1.3883.0/Claude.app": "/Applications/Claude.app", "cursor/2.1.39/Cursor.app": "/Volumes/Apps/Cursor.app",
	} {
		if err := os.Symlink(app, filepath.Join(root, "opt/homebrew/Caskroom", link)); err != nil {
			t.Fatal(err)
		}
	}
	s := newTestScanner(t, env)
	got := map[string][]string{}
	for _, f := range append(s.apps(), s.packages()...) {
		got[f.Product.ID] = append(got[f.Product.ID], f.Version)
	}
	want := map[string][]string{"claude-desktop": {"1.2.3"}, "claude": {"2.0.54"}, "cursor": {""}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if n := s.fs.Gaps()[safefs.GapLink]; n != 0 {
		t.Fatalf("%d links counted as not followed", n)
	}
}

// A package installed from a folder (or by npm link) is a link in the
// global node_modules. It is found by its own name, and the link is never
// followed, so its version is not read.
func TestPackages_NpmLinkedPackage(t *testing.T) {
	env, root := testEnv(t, "linux")
	mods := "home/dana/.nvm/versions/node/v22.1.0/lib/node_modules"
	writeTree(t, root, map[string]string{
		"home/dana/.nemoclaw/source/package.json": `{"version":"0.3.0"}`,
		"home/dana/src/codex/package.json":        `{"version":"0.40.0"}`,
		mods + "/@openai/":                        "",
	})
	if err := os.Symlink("../../../../../../.nemoclaw/source", filepath.Join(root, mods, "nemoclaw")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../../../../../src/codex", filepath.Join(root, mods, "@openai", "codex")); err != nil {
		t.Fatal(err)
	}
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/home/dana", Person: true}}
	got := map[string]schema.Evidence{}
	for _, f := range s.packages() {
		got[f.Product.ID] = f.Evidence
	}
	want := map[string]schema.Evidence{
		"nemoclaw": {"kind": "npm_package", "package": "nemoclaw",
			"path": "~/.nvm/versions/node/v22.1.0/lib/node_modules/nemoclaw"},
		"codex": {"kind": "npm_package", "package": "@openai/codex",
			"path": "~/.nvm/versions/node/v22.1.0/lib/node_modules/@openai/codex"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

// A linked scope folder cannot be listed without following it, so it is
// skipped and counted.
func TestPackages_NpmLinkedScopeCounted(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"usr/lib/node_modules/":        "",
		"opt/scope/codex/package.json": `{"version":"0.40.0"}`,
	})
	if err := os.Symlink("../../../opt/scope", filepath.Join(root, "usr/lib/node_modules/@openai")); err != nil {
		t.Fatal(err)
	}
	s := newTestScanner(t, env)
	if got := s.packages(); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
	if n := s.fs.Gaps()["skipped_link"]; n != 1 {
		t.Fatalf("skipped_link = %d", n)
	}
}

// Scoop makes an app's current folder a link (a junction) to its version
// folder. The link is never followed: the version comes from the version
// folder's name, and nothing is counted as skipped.
func TestPackages_ScoopCurrentLinkNotFollowed(t *testing.T) {
	env, root := testEnv(t, "windows")
	app := "C/Users/dana/scoop/apps/opencode"
	writeTree(t, root, map[string]string{
		app + "/1.0.10/manifest.json": `{"version":"1.0.10"}`,
	})
	if err := os.Symlink("1.0.10", filepath.Join(root, app, "current")); err != nil {
		t.Fatal(err)
	}
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana", Person: true}}
	got := s.packages()
	if len(got) != 1 || got[0].Product.ID != "opencode" || got[0].Version != "1.0.10" {
		t.Fatalf("got %+v", got)
	}
	if n := s.fs.Gaps()["skipped_link"]; n != 0 {
		t.Fatalf("skipped_link = %d", n)
	}
}
