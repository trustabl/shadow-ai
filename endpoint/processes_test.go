package endpoint

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestProcesses_ExeAndCutNames(t *testing.T) {
	env, _ := testEnv(t, "windows")
	env.Processes = func() ([]Process, error) {
		return []Process{
			{Name: "claude.exe", Path: "C:/Users/dana/.local/bin/claude.exe"},
			{Name: "codex"},
			{Name: "notepad.exe", Path: "C:/Windows/notepad.exe"},
		}, nil
	}
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana", Person: true}}
	got := s.processes()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	c := got[0]
	if c.Product.ID != "claude" || c.Home == nil || c.Home.Account != "dana" ||
		c.Evidence["path"] != "~/.local/bin/claude.exe" || c.Evidence["process"] != "claude.exe" {
		t.Fatalf("claude %+v", c)
	}
	if got[1].Product.ID != "codex" || got[1].Evidence["path"] != nil {
		t.Fatalf("codex %+v", got[1])
	}
}

// On a Mac, Claude Code runs from files that its version names, and shares the name
// "claude" with the desktop app. Only the path tells which one it is.
func TestProcesses_KnownByPath(t *testing.T) {
	env, _ := testEnv(t, "darwin")
	home := "/Users/dana/"
	env.Processes = func() ([]Process, error) {
		return []Process{
			{Name: "2.1.19", Path: home + ".local/share/claude/versions/2.1.19"},
			{Name: "claude", Path: "/opt/homebrew/Caskroom/claude-code/2.0.54/claude"},
			{Name: "claude", Path: home + "Library/Application Support/Claude/claude-code/2.1.299/4fa9694b7975/claude.app/Contents/MacOS/claude"},
			{Name: "2.1.358-4cc2f1de", Path: home + ".claude/remote/ccd-cli/2.1.358-4cc2f1deb5b9"},
			{Name: "Claude", Path: "/Applications/Claude.app/Contents/MacOS/Claude"},
			{Name: "github-mcp-serve", Path: "/opt/homebrew/Cellar/github-mcp-server/0.31.0/bin/github-mcp-server"},
			{Name: "claude"},
			{Name: "claude", Path: "/Volumes/work/claude"},
			{Name: "cursor", Path: "/Volumes/work/cursor-theme"},
			{Name: "2.1.358-4cc2f1de", Path: home + ".claude/remote/ccd-cli/2.1.358-4cc2f1de (old)"},
			{Name: "claude", Path: home + "src/Claude/claude-code/dist/claude"},
		}, nil
	}
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/Users/dana", Person: true}}
	var got []string
	for _, f := range s.processes() {
		owner := "machine"
		if f.Home != nil {
			owner = f.Home.Account
		}
		got = append(got, fmt.Sprint(f.Product.ID, " ", f.Version, " ", owner, " ", f.Evidence["process"], " ", f.Evidence["path"]))
	}
	want := []string{
		"claude 2.1.19 dana 2.1.19 ~/.local/share/claude/versions/2.1.19",
		"claude 2.0.54 machine claude /opt/homebrew/Caskroom/claude-code/2.0.54/claude",
		"claude 2.1.299 dana claude ~/Library/Application Support/Claude/claude-code/2.1.299/4fa9694b7975/claude.app/Contents/MacOS/claude",
		"claude 2.1.358 dana 2.1.358-4cc2f1deb5b9 ~/.claude/remote/ccd-cli/2.1.358-4cc2f1deb5b9",
		"claude-desktop  machine Claude /Applications/Claude.app/Contents/MacOS/Claude",
		"github-mcp-server  machine github-mcp-server /opt/homebrew/Cellar/github-mcp-server/0.31.0/bin/github-mcp-server",
		"cursor  machine cursor <nil>",
		"claude 2.1.358 dana 2.1.358-4cc2f1de ~/.claude/remote/ccd-cli/2.1.358-4cc2f1de (old)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func TestProcesses_HomeCaseInsensitive(t *testing.T) {
	env, _ := testEnv(t, "windows")
	env.Processes = func() ([]Process, error) {
		return []Process{{Name: "claude.exe", Path: "c:/users/DANA/.local/bin/claude.exe"}}, nil
	}
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana", Person: true}}
	got := s.processes()
	if len(got) != 1 || got[0].Home == nil || got[0].Home.Account != "dana" {
		t.Fatalf("got %+v", got)
	}
}

func TestProcesses_NeverCommandLine(t *testing.T) {
	env, _ := testEnv(t, "linux")
	_ = Process{Name: "codex", Path: "", SID: ""} // a name, a path and the runner only
	env.Processes = func() ([]Process, error) { return nil, errors.New("denied") }
	s := newTestScanner(t, env)
	if got := s.processes(); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
	if n := s.fs.Gaps()["read_denied.processes"]; n != 1 {
		t.Fatalf("gap = %d", n)
	}
}

func TestProcesses_NilList(t *testing.T) {
	env, _ := testEnv(t, "linux")
	if got := newTestScanner(t, env).processes(); got != nil {
		t.Fatalf("got %+v", got)
	}
}

// An MSIX app always runs from the WindowsApps folder, outside every home,
// so its process belongs to the account that runs it, not to the machine.
func TestProcesses_ProgramOutsideHomesGoesToItsRunner(t *testing.T) {
	const (
		danaSID = "S-1-5-21-1-2-3-1001"
		samSID  = "S-1-5-21-1-2-3-1002"
		app     = "C:/Program Files/WindowsApps/Claude_1.2.3.0_x64__abc123/app/Claude.exe"
	)
	env, _ := testEnv(t, "windows")
	env.Processes = func() ([]Process, error) {
		return []Process{
			{Name: "Claude.exe", Path: app, SID: danaSID},
			{Name: "Claude.exe", Path: app, SID: danaSID},
			{Name: "Claude.exe", Path: app, SID: samSID},
			{Name: "Claude.exe", Path: app, SID: "S-1-5-18"},
		}, nil
	}
	s := newTestScanner(t, env)
	s.homes = []Home{
		{Account: "dana", Path: "C:/Users/dana", SID: danaSID, Person: true},
		{Account: "sam", Path: "C:/Users/sam", SID: samSID, Person: true},
	}
	var owners []string
	for _, f := range s.processes() {
		if f.Product.ID != "claude-desktop" || f.Evidence["path"] != app {
			t.Fatalf("finding %+v", f)
		}
		owner := "machine"
		if f.Home != nil {
			owner = f.Home.Account
		}
		owners = append(owners, owner)
	}
	sort.Strings(owners)
	if !reflect.DeepEqual(owners, []string{"dana", "machine", "sam"}) {
		t.Fatalf("owners %v", owners)
	}
}

// Tying a process to its runner does not show a path that sits outside
// every home and every program folder: it may hold another person's name.
func TestProcesses_RunnerKeepsThePathRule(t *testing.T) {
	const danaSID = "S-1-5-21-1-2-3-1001"
	env, _ := testEnv(t, "windows")
	env.Processes = func() ([]Process, error) {
		return []Process{{Name: "claude.exe",
			Path: "D:/Profiles/lee/AppData/Roaming/Claude/claude-code/2.0.1/claude.exe", SID: danaSID}}, nil
	}
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "C:/Users/dana", SID: danaSID, Person: true}}
	got := s.processes()
	if len(got) != 1 || got[0].Product.ID != "claude" || got[0].Home == nil || got[0].Home.Account != "dana" {
		t.Fatalf("got %+v", got)
	}
	if _, shown := got[0].Evidence["path"]; shown {
		t.Fatalf("path shown: %v", got[0].Evidence)
	}
}
