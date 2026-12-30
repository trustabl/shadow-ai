package detect

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
)

// testMachine builds a Machine from plain data.
func testMachine(goos, home string, vars map[string]string, files map[string][]byte, apps, procs []string) Machine {
	return Machine{
		GOOS: goos,
		Home: home,
		Getenv: func(k string) (string, bool) {
			v, ok := vars[k]
			return v, ok
		},
		LookPath: func(f string) (string, error) {
			if f == "gh" {
				return "/usr/bin/gh", nil
			}
			return "", fs.ErrNotExist
		},
		Exists: func(p string) bool {
			_, ok := files[p]
			return ok
		},
		Apps:      func() ([]string, error) { return apps, nil },
		Processes: func() ([]string, error) { return procs, nil },
	}
}

func TestProber_Kinds(t *testing.T) {
	home := "/home/dana"
	okta := filepath.Join(home, ".okta", "okta.yaml")
	files := map[string][]byte{okta: {}, filepath.FromSlash("/etc/fleet/config"): {}}
	tests := []struct {
		name  string
		probe connector.Probe
		vars  map[string]string
		apps  []string
		procs []string
		want  bool
	}{
		{"command found", connector.Probe{Kind: connector.ProbeCommand, Name: "gh"}, nil, nil, nil, true},
		{"command missing", connector.Probe{Kind: connector.ProbeCommand, Name: "az"}, nil, nil, nil, false},
		{"home file", connector.Probe{Kind: connector.ProbeFile, Name: "~/.okta/okta.yaml"}, nil, nil, nil, true},
		{"home file missing", connector.Probe{Kind: connector.ProbeFile, Name: "~/.okta/other.yaml"}, nil, nil, nil, false},
		{"absolute file", connector.Probe{Kind: connector.ProbeFile, Name: "/etc/fleet/config"}, nil, nil, nil, true},
		{"file of unknown form", connector.Probe{Kind: connector.ProbeFile, Name: "relative/x"}, nil, nil, nil, false},
		{"env set", connector.Probe{Kind: connector.ProbeEnv, Name: "AWS_PROFILE"}, map[string]string{"AWS_PROFILE": "dev"}, nil, nil, true},
		{"env empty", connector.Probe{Kind: connector.ProbeEnv, Name: "AWS_PROFILE"}, map[string]string{"AWS_PROFILE": ""}, nil, nil, false},
		{"env blank", connector.Probe{Kind: connector.ProbeEnv, Name: "AWS_PROFILE"}, map[string]string{"AWS_PROFILE": "  "}, nil, nil, false},
		{"env unset", connector.Probe{Kind: connector.ProbeEnv, Name: "AWS_PROFILE"}, nil, nil, nil, false},
		{"app any case", connector.Probe{Kind: connector.ProbeApp, Name: "Slack"}, nil, []string{"slack"}, nil, true},
		{"app with version", connector.Probe{Kind: connector.ProbeApp, Name: "Okta Verify"}, nil, []string{"Okta Verify 4.5.1"}, nil, true},
		{"app longer word", connector.Probe{Kind: connector.ProbeApp, Name: "Slack"}, nil, []string{"Slackware Tools"}, nil, false},
		{"process", connector.Probe{Kind: connector.ProbeProcess, Name: "n8n"}, nil, nil, []string{"N8N.exe"}, true},
		{"process missing", connector.Probe{Kind: connector.ProbeProcess, Name: "n8n"}, nil, nil, []string{"node"}, false},
		{"other os", connector.Probe{Kind: connector.ProbeCommand, Name: "gh", OS: "darwin"}, nil, nil, nil, false},
		{"same os", connector.Probe{Kind: connector.ProbeCommand, Name: "gh", OS: "linux"}, nil, nil, nil, true},
		{"unknown kind", connector.Probe{Kind: "magic", Name: "gh"}, nil, nil, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProber(testMachine("linux", home, tt.vars, files, tt.apps, tt.procs))
			got := p.match([]connector.Probe{tt.probe})
			if (len(got) == 1) != tt.want {
				t.Fatalf("match = %v, want match %v", got, tt.want)
			}
		})
	}
}

func TestProber_KeepsOrder(t *testing.T) {
	p := newProber(testMachine("linux", "/home/dana", map[string]string{"A": "1"}, nil, nil, nil))
	in := []connector.Probe{
		{Kind: connector.ProbeEnv, Name: "A"},
		{Kind: connector.ProbeEnv, Name: "B"},
		{Kind: connector.ProbeCommand, Name: "gh"},
	}
	got := p.match(in)
	if len(got) != 2 || got[0].Name != "A" || got[1].Name != "gh" {
		t.Fatalf("match = %v", got)
	}
}

func TestProber_ProcessNamesAreCut(t *testing.T) {
	tests := []struct {
		goos, probe, proc string
		want              bool
	}{
		{"linux", "github-mcp-server", "github-mcp-serv", true},
		{"darwin", "abcdefghijklmnopq", "abcdefghijklmnop", true},
		{"windows", "github-mcp-server", "github-mcp-serv", false},
		{"windows", "github-mcp-server", "github-mcp-server.exe", true},
	}
	for _, tt := range tests {
		p := newProber(testMachine(tt.goos, "/h", nil, nil, nil, []string{tt.proc}))
		got := p.match([]connector.Probe{{Kind: connector.ProbeProcess, Name: tt.probe}})
		if (len(got) == 1) != tt.want {
			t.Errorf("%s %q vs %q: match %v, want %v", tt.goos, tt.probe, tt.proc, len(got) == 1, tt.want)
		}
	}
}

func TestProcessKey(t *testing.T) {
	if got := processKey("linux", "Node.EXE"); got != "node" {
		t.Errorf("got %q", got)
	}
	if got := processKey("freebsd", "abcdefghijklmnopqrstuvwxyz"); got != "abcdefghijklmnopqrstuvwxyz" {
		t.Errorf("got %q", got)
	}
}

func TestProber_AbsoluteFileOnWindows(t *testing.T) {
	m := testMachine("windows", `C:\Users\dana`, nil, map[string][]byte{
		"/etc/x":                            {},
		"\\etc\\x":                          {},
		filepath.Join(`C:\Users\dana`, "x"): {},
	}, nil, nil)
	p := newProber(m)
	if got := p.match([]connector.Probe{{Kind: connector.ProbeFile, Name: "/etc/x"}}); len(got) != 0 {
		t.Errorf("absolute path matched on windows: %v", got)
	}
	if runtime.GOOS != "windows" {
		t.Skip("filepath.Join uses / on this host")
	}
	if got := p.match([]connector.Probe{{Kind: connector.ProbeFile, Name: "~/x"}}); len(got) != 1 {
		t.Errorf("home file did not match: %v", got)
	}
}

func TestProber_ReadsListsOnce(t *testing.T) {
	var apps, procs int
	m := Machine{
		GOOS:      "linux",
		Apps:      func() ([]string, error) { apps++; return []string{"Slack", "Zoom"}, nil },
		Processes: func() ([]string, error) { procs++; return []string{"n8n"}, nil },
	}
	p := newProber(m)
	probes := []connector.Probe{
		{Kind: connector.ProbeApp, Name: "Slack"},
		{Kind: connector.ProbeApp, Name: "Zoom"},
		{Kind: connector.ProbeApp, Name: "Teams"},
		{Kind: connector.ProbeProcess, Name: "n8n"},
		{Kind: connector.ProbeProcess, Name: "node"},
		{Kind: connector.ProbeProcess, Name: "ollama"},
	}
	p.match(probes)
	p.match(probes)
	if apps != 1 || procs != 1 {
		t.Fatalf("apps read %d times, processes %d times, want 1 each", apps, procs)
	}

	failApps, failProcs := 0, 0
	m = Machine{
		GOOS:      "linux",
		Apps:      func() ([]string, error) { failApps++; return []string{"Slack"}, errors.New("no") },
		Processes: func() ([]string, error) { failProcs++; return nil, errors.New("no") },
	}
	p = newProber(m)
	for range 2 {
		if got := p.match(probes); len(got) != 0 {
			t.Fatalf("failed lists matched: %v", got)
		}
	}
	if failApps != 1 || failProcs != 1 {
		t.Fatalf("failed lists read %d and %d times, want 1 each", failApps, failProcs)
	}
}

func TestProber_NilFuncs(t *testing.T) {
	p := newProber(Machine{GOOS: "linux"})
	probes := []connector.Probe{
		{Kind: connector.ProbeCommand, Name: "gh"},
		{Kind: connector.ProbeFile, Name: "~/x"},
		{Kind: connector.ProbeEnv, Name: "A"},
		{Kind: connector.ProbeApp, Name: "Slack"},
		{Kind: connector.ProbeProcess, Name: "n8n"},
	}
	if got := p.match(probes); len(got) != 0 {
		t.Fatalf("matched with no funcs: %v", got)
	}
}

func TestVarPrefix(t *testing.T) {
	if got := VarPrefix("agent-365"); got != "TRUSTABL_AGENT_365_" {
		t.Errorf("got %q", got)
	}
}

func TestMachineEnv_HidesOwnVariables(t *testing.T) {
	vars := map[string]string{
		"TRUSTABL_OKTA_TOKEN":      "a",
		"TRUSTABL_ENTRA_CLIENT_ID": "b",
		"TRUSTABL_COLLECTOR_TOKEN": "c",
		"TRUSTABL_PSEUDONYM_KEY":   "k",
		"OKTA_ORG":                 "d",
		"trustabl_okta_token":      "e",
		"TRUSTABL_AGENT_365_X":     "f",
		"trustabl_collector_token": "g",
	}
	m := Machine{Getenv: func(k string) (string, bool) { v, ok := vars[k]; return v, ok }}
	env := m.Env("okta", nil, nil)
	for _, k := range []string{"TRUSTABL_OKTA_TOKEN", "trustabl_okta_token", "TRUSTABL_COLLECTOR_TOKEN", "trustabl_collector_token", "TRUSTABL_PSEUDONYM_KEY"} {
		if _, ok := env.Getenv(k); ok {
			t.Errorf("%s is visible to okta", k)
		}
	}
	for _, k := range []string{"TRUSTABL_ENTRA_CLIENT_ID", "OKTA_ORG", "TRUSTABL_AGENT_365_X"} {
		if _, ok := env.Getenv(k); !ok {
			t.Errorf("%s is hidden from okta", k)
		}
	}
	env = m.Env("agent-365", nil, nil)
	if _, ok := env.Getenv("TRUSTABL_AGENT_365_X"); ok {
		t.Error("TRUSTABL_AGENT_365_X is visible to agent-365")
	}
}

func TestMachineEnv_MapsFuncs(t *testing.T) {
	cl := connector.NewClient(connector.ClientOptions{})
	m := Machine{
		GOOS:     "linux",
		Home:     "/home/dana",
		LookPath: func(f string) (string, error) { return "/bin/" + f, nil },
		ReadFile: func(p string) ([]byte, error) { return []byte("data:" + p), nil },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			return []byte(name + "ok"), nil
		},
	}
	env := m.Env("okta", cl, nil)
	if env.GOOS != "linux" || env.Home != "/home/dana" || env.Client != cl {
		t.Fatalf("env = %+v", env)
	}
	if p, ok := env.LookPath("gh"); !ok || p != "/bin/gh" {
		t.Errorf("LookPath = %q %v", p, ok)
	}
	if b, err := env.ReadFile("/x"); err != nil || string(b) != "data:/x" {
		t.Errorf("ReadFile = %q %v", b, err)
	}
	if b, err := env.Command(context.Background(), "gh"); err != nil || string(b) != "ghok" {
		t.Errorf("Command = %q %v", b, err)
	}
}

func TestMachineEnv_NilFuncs(t *testing.T) {
	env := Machine{}.Env("okta", nil, nil)
	if _, err := env.ReadFile("/x"); !errors.Is(err, connector.ErrUnavailable) {
		t.Errorf("ReadFile err = %v", err)
	}
	if _, err := env.Command(context.Background(), "gh"); !errors.Is(err, connector.ErrUnavailable) {
		t.Errorf("Command err = %v", err)
	}
	if _, ok := env.LookPath("gh"); ok {
		t.Error("LookPath found something")
	}
	if _, ok := env.Getenv("A"); ok {
		t.Error("Getenv found something")
	}
}

func TestProber_EmptyHomeNeverMatchesHomeFile(t *testing.T) {
	// With no home, "~/x" must not turn into the relative path "x".
	m := testMachine("linux", "", nil, map[string][]byte{"x": {}}, nil, nil)
	p := newProber(m)
	if got := p.match([]connector.Probe{{Kind: connector.ProbeFile, Name: "~/x"}}); len(got) != 0 {
		t.Errorf("matched with an empty home: %v", got)
	}
}
