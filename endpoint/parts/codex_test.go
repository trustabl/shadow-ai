package parts

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestReadCodexTOML(t *testing.T) {
	cfg, err := ReadCodexConfig([]byte("approval_policy = \"never\"\nsandbox_mode = \"danger-full-access\"\n"))
	if err != nil || cfg.ApprovalPolicy != "never" || cfg.SandboxMode != "danger-full-access" || !cfg.HasPolicy {
		t.Fatalf("%+v %v", cfg, err)
	}
	req, err := ReadCodexRequirements([]byte("allowed_approval_policies = [\"on-request\"]\nallowed_sandbox_modes = [\"read-only\", \"workspace-write\"]\n"))
	if err != nil || !req.HasPolicy || !reflect.DeepEqual(req.AllowedApprovals, []string{"on-request"}) || len(req.AllowedSandboxModes) != 2 {
		t.Fatalf("%+v %v", req, err)
	}
	cfg, err = ReadCodexConfig([]byte("approval_policy = { granular = {} }\n"))
	if err != nil || cfg.ApprovalPolicy != "" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if _, err = ReadCodexConfig([]byte("= broken")); err == nil {
		t.Fatal("want error")
	}
	if _, err = ReadCodexRequirements([]byte("= broken")); err == nil {
		t.Fatal("want error")
	}
}

func TestReadCodexPlist(t *testing.T) {
	b := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	cfg, req, err := ReadCodexPlist(map[string]any{
		"config_toml_base64":       b("approval_policy = \"never\"\n"),
		"requirements_toml_base64": b("allowed_approval_policies = [\"untrusted\"]\n"),
	})
	if err != nil || cfg.ApprovalPolicy != "never" || !reflect.DeepEqual(req.AllowedApprovals, []string{"untrusted"}) {
		t.Fatalf("%+v %+v %v", cfg, req, err)
	}
	if _, _, err = ReadCodexPlist(map[string]any{"config_toml_base64": "!!!"}); err == nil {
		t.Fatal("want error")
	}
	if cfg, req, err = ReadCodexPlist(map[string]any{}); err != nil || cfg.HasPolicy || req.HasPolicy {
		t.Fatal("empty")
	}
}

func TestResolveCodex(t *testing.T) {
	user := CodexConfig{ApprovalPolicy: "never", HasPolicy: true}
	if e := ResolveCodex([]CodexConfig{user}, nil); !e.ApprovalsOff || e.SandboxOff {
		t.Fatalf("%+v", e)
	}
	if e := ResolveCodex([]CodexConfig{user}, []CodexRequirements{{AllowedApprovals: []string{"on-request"}}}); e.ApprovalsOff {
		t.Fatalf("%+v", e)
	}
	managed := CodexConfig{SandboxMode: "danger-full-access", HasPolicy: true}
	if e := ResolveCodex([]CodexConfig{{}, managed}, nil); !e.SandboxOff {
		t.Fatalf("%+v", e)
	}
	// the first config that sets a value wins
	if e := ResolveCodex([]CodexConfig{{SandboxMode: "read-only"}, managed}, nil); e.SandboxOff {
		t.Fatalf("%+v", e)
	}
	if e := ResolveCodex([]CodexConfig{managed}, []CodexRequirements{{AllowedSandboxModes: []string{}}}); e.SandboxOff {
		t.Fatalf("%+v", e)
	}
}

const codexConfigTOML = `
[features]
codex_hooks = true

[[hooks.PreToolUse]]
matcher = "^Bash$"

[[hooks.PreToolUse.hooks]]
type = "command"
command = "guard check"
command_windows = 'other.exe'

[[hooks.PreToolUse.hooks]]
type = "prompt"
prompt = "` + planted + `"

[[hooks.Stop]]
command = "` + planted + `"

[hooks.state."/home/dana/.codex/config.toml:pre_tool_use:0:0"]
enabled = false

[[skills.config]]
name = "notes"
enabled = false

[[skills.config]]
path = '/home/dana/.agents/skills/deploy/SKILL.md'
enabled = false

[[skills.config]]
name = "deploy"
enabled = true
`

func TestCodexConfig_Hooks(t *testing.T) {
	cfg, err := ReadCodexConfig([]byte(codexConfigTOML))
	if err != nil || cfg.HooksOn == nil || !*cfg.HooksOn {
		t.Fatalf("%+v %v", cfg, err)
	}
	want := Hook{Event: "PreToolUse", Matcher: "^Bash$", Handler: "command", Program: "guard", Trustabl: true}
	if got := cfg.Hooks(CodexHooks(false), testProgram); !reflect.DeepEqual(got, []Hook{want}) {
		t.Errorf("hooks %+v", got)
	}
	// Switched off by its place in the person's own file, and in no other file.
	off := want
	off.Off = true
	if got := cfg.Hooks(cfg.HookForm(false, "/home/dana/.codex/config.toml"), testProgram); !reflect.DeepEqual(got, []Hook{off}) {
		t.Errorf("switched off %+v", got)
	}
	if got := cfg.Hooks(cfg.HookForm(false, "/home/dana/.codex/hooks.json"), testProgram); !reflect.DeepEqual(got, []Hook{want}) {
		t.Errorf("another file %+v", got)
	}
	win := cfg.Hooks(CodexHooks(true), testProgram)
	if len(win) != 1 || win[0].Program != "other" {
		t.Errorf("on Windows %+v", win)
	}
	for name, off := range map[string]bool{"notes": true, "deploy": false, "review": false} {
		if got := cfg.SkillOff(name, "/home/dana/.agents/skills/"+name+"/SKILL.md"); got != off {
			t.Errorf("skill %s off = %v", name, got)
		}
	}
	if !cfg.SkillOff("renamed", "/home/dana/.agents/skills/deploy/SKILL.md") {
		t.Error("a skill switched off by its file")
	}
	if strings.Contains(fmt.Sprintf("%+v", win), planted) {
		t.Error("a command line is kept")
	}
}

func TestCodexRequirements_Hooks(t *testing.T) {
	req, err := ReadCodexRequirements([]byte(`allow_managed_hooks_only = true
[features]
hooks = true
[hooks]
managed_dir = "/opt/hooks"
[[hooks.PreToolUse]]
[[hooks.PreToolUse.hooks]]
type = "command"
command = "guard check"
async = true
`))
	if err != nil || !req.HasPolicy || req.HooksOn == nil || !*req.HooksOn || req.ManagedHooksOnly == nil || !*req.ManagedHooksOnly {
		t.Fatalf("%+v %v", req, err)
	}
	want := []Hook{{Event: "PreToolUse", Handler: "command", Program: "guard", Trustabl: true, Async: true}}
	if got := req.Hooks(CodexHooks(false), testProgram); !reflect.DeepEqual(got, want) {
		t.Errorf("hooks %+v", got)
	}
}

func TestResolveCodex_Hooks(t *testing.T) {
	yes, no := true, false
	on, off := CodexConfig{HooksOn: &yes}, CodexConfig{HooksOn: &no}
	for _, c := range []struct {
		name string
		cfgs []CodexConfig
		reqs []CodexRequirements
		want CodexEffective
	}{
		{"on by default", nil, nil, CodexEffective{}},
		{"switched off by the person", []CodexConfig{off}, nil, CodexEffective{HooksOff: true, UserHooksOff: true}},
		{"the first config wins", []CodexConfig{on, off}, nil, CodexEffective{}},
		{"pinned on", []CodexConfig{off}, []CodexRequirements{{HooksOn: &yes}}, CodexEffective{HooksPinned: true}},
		{"pinned off", []CodexConfig{on}, []CodexRequirements{{HooksOn: &no}}, CodexEffective{HooksOff: true, UserHooksOff: true}},
		{"the last requirement wins", nil, []CodexRequirements{{HooksOn: &no}, {HooksOn: &yes}}, CodexEffective{HooksPinned: true}},
		{"managed hooks only", nil, []CodexRequirements{{ManagedHooksOnly: &yes}}, CodexEffective{UserHooksOff: true}},
	} {
		if got := ResolveCodex(c.cfgs, c.reqs); got != c.want {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestReadCodexAgent(t *testing.T) {
	a, err := ReadCodexAgent([]byte("name = \"reviewer\"\nmodel = \"gpt-5\"\ndeveloper_instructions = \"\"\"\n" + planted + "\n\"\"\"\n"))
	if err != nil || a != (CodexAgent{Name: "reviewer", Model: "gpt-5"}) {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := ReadCodexAgent([]byte("name = ")); err == nil {
		t.Fatal("want error")
	}
}

func FuzzReadCodex(f *testing.F) {
	f.Add([]byte("approval_policy = \"never\"\n[features]\nhooks = false\n[[skills.config]]\nname = \"a\"\nenabled = false\n"), []byte(`{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "x"}]}]}}`))
	f.Add([]byte("allowed_approval_policies = [1, \"never\"]\nallow_managed_hooks_only = true\n[[hooks.PreToolUse]]\n"), []byte(`{"name": "a", "mcpServers": [{"x": null}], "hooks": []}`))
	f.Add([]byte("skills = 3\nhooks = [[]]\n"), []byte(`{"$schema": "https://agent-plugins.org/schemas/", "hooks": {"hooks": {"A": {}}}}`))
	f.Fuzz(func(t *testing.T, config, hooks []byte) {
		if len(config) > 64<<10 || len(hooks) > 64<<10 {
			return
		}
		c, _ := ReadCodexConfig(config)
		r, _ := ReadCodexRequirements(config)
		form := c.HookForm(len(config)%2 == 0, "/home/dana/.codex/config.toml")
		c.Hooks(form, nil)
		r.Hooks(form, nil)
		c.SkillOff("a", "/home/dana/.agents/skills/a/SKILL.md")
		ResolveCodex([]CodexConfig{c}, []CodexRequirements{r})
		ReadCodexAgent(config)
		form.ReadFile(hooks, nil)
		form.ReadManifest(hooks, nil)
	})
}
