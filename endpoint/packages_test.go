package endpoint

import (
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func TestPackages_Npm(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"usr/lib/node_modules/@openai/codex/package.json": `{"version":"0.40.0"}`,
		"usr/lib/node_modules/left-pad/package.json":      `{"version":"1.0.0"}`,
	})
	got := newTestScanner(t, env).packages()
	if len(got) != 1 || got[0].Product.ID != "codex" {
		t.Fatalf("got %+v", got)
	}
	want := schema.Evidence{"kind": "npm_package", "package": "@openai/codex", "version": "0.40.0",
		"path": "/usr/lib/node_modules/@openai/codex"}
	if !reflect.DeepEqual(got[0].Evidence, want) {
		t.Fatalf("evidence %v", got[0].Evidence)
	}
}

func TestPackages_PythonAndPipx(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.local/share/pipx/venvs/aider-chat/pipx_metadata.json": `{"main_package":{"package_version":"0.60.1"}}`,
		"usr/lib/python3/dist-packages/mcp_server_fetch-1.2.0.dist-info/": "",
	})
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/home/dana", Person: true}}
	got := s.packages()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	byPkg := map[string]Finding{}
	for _, f := range got {
		byPkg[f.Evidence["package"].(string)] = f
	}
	a := byPkg["aider-chat"]
	if a.Home == nil || a.Home.Account != "dana" || a.Evidence["kind"] != "python_package" ||
		a.Evidence["path"] != "~/.local/share/pipx/venvs/aider-chat" || a.Version != "0.60.1" {
		t.Fatalf("pipx %+v", a)
	}
	f := byPkg["mcp-server-fetch"]
	if f.Version != "1.2.0" || f.Home != nil {
		t.Fatalf("dist-info %+v", f)
	}
}

func TestPackages_Brew(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"opt/homebrew/Cellar/claude-code/2.0.1/":  "",
		"opt/homebrew/Cellar/claude-code/2.0.9/":  "",
		"opt/homebrew/Cellar/claude-code/2.0.10/": "",
	})
	got := newTestScanner(t, env).packages()
	if len(got) != 1 || got[0].Version != "2.0.10" {
		t.Fatalf("got %+v", got)
	}
}

// Homebrew keeps a release channel in the folder's name. The channel is still
// the same agent, and a versioned formula of another program is still nothing.
func TestPackages_BrewChannel(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"opt/homebrew/Caskroom/claude-code@latest/2.1.358/": "",
		"opt/homebrew/Cellar/postgresql@14/14.20/":          "",
		"opt/homebrew/Cellar/goose/3.30.2/":                 "",
	})
	got := newTestScanner(t, env).packages()
	if len(got) != 1 || got[0].Product.ID != "claude" || got[0].Version != "2.1.358" || got[0].Evidence["app"] != "claude-code@latest" {
		t.Fatalf("got %+v", got)
	}
}

// nvm for Windows keeps each Node version's global packages in its own
// folder, under Local AppData (older installs: Roaming AppData).
func TestPackages_NpmUnderNvmForWindows(t *testing.T) {
	env, root := testEnv(t, "windows")
	writeTree(t, root, map[string]string{
		"C/Users/dana/AppData/Local/nvm/v20.1.0/node_modules/openclaw/package.json":      `{"version":"2.1.0"}`,
		"C/Users/dana/AppData/Roaming/nvm/v18.2.0/node_modules/opencode-ai/package.json": `{"version":"1.0.3"}`,
		"C/Users/dana/AppData/Local/nvm/nvm.exe":                                         "x",
	})
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana", Person: true}}
	got := map[string]string{}
	for _, f := range s.packages() {
		got[f.Product.ID+" "+f.Version] = f.Evidence["path"].(string)
	}
	want := map[string]string{
		"openclaw 2.1.0": "~/AppData/Local/nvm/v20.1.0/node_modules/openclaw",
		"opencode 1.0.3": "~/AppData/Roaming/nvm/v18.2.0/node_modules/opencode-ai",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

// Scoop names an app's folder after the app. An app the bundle knows only
// by its install path is still found there. With no current folder to
// read, the version is the name of the highest version folder.
func TestPackages_ScoopAppKnownByPath(t *testing.T) {
	env, root := testEnv(t, "windows")
	writeTree(t, root, map[string]string{
		"C/Users/dana/scoop/apps/opencode/1.0.3/manifest.json":  `{"version":"1.0.3"}`,
		"C/Users/dana/scoop/apps/opencode/1.0.10/manifest.json": `{"version":"1.0.10"}`,
		"C/Users/dana/scoop/apps/7zip/24.09/manifest.json":      `{"version":"24.09"}`,
		"C/ProgramData/scoop/apps/cursor/current/manifest.json": `{"version":"0.9.1"}`,
	})
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana", Person: true}}
	got := map[string]schema.Evidence{}
	for _, f := range s.packages() {
		got[f.Product.ID] = f.Evidence
	}
	want := map[string]schema.Evidence{
		"opencode": {"kind": "installed_app", "app": "opencode", "version": "1.0.10", "path": "~/scoop/apps/opencode"},
		"cursor":   {"kind": "installed_app", "app": "cursor", "version": "0.9.1", "path": "C:/ProgramData/scoop/apps/cursor"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
