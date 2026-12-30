package parts

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
)

func object(t *testing.T, doc string) map[string]any {
	t.Helper()
	m, err := jsonc.Object([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestReadCopilotSettings(t *testing.T) {
	yes := true
	for _, c := range []struct {
		name, doc string
		want      CopilotSettings
	}{
		{"nothing about approvals", `{"theme": "dark", "enabledPlugins": {"x@y": true}}`, CopilotSettings{}},
		{"every approval off", `{"defaultPermissionMode": "allow-all"}`, CopilotSettings{HasPolicy: true, Mode: "allow-all"}},
		{"managed rules", `{"permissions": {"defaultMode": "assisted", "allow": ["shell(` + planted + `)"], "deny": ["shell(rm:*)", "write"], "disableBypassPermissionsMode": "disable"}}`,
			CopilotSettings{HasPolicy: true, Mode: "assisted", NoBypass: true, Rules: Rules{Allow: 1, Deny: 2}}},
		{"managed hooks only", `{"allowManagedHooksOnly": true}`, CopilotSettings{HasPolicy: true, ManagedHooksOnly: true}},
		{"hooks from plugins only", `{"strictPluginOnlyCustomization": ["skills", "hooks"]}`, CopilotSettings{HasPolicy: true, ManagedHooksOnly: true}},
		{"skills from plugins only", `{"strictPluginOnlyCustomization": ["skills"]}`, CopilotSettings{}},
		{"no hooks", `{"disableAllHooks": true}`, CopilotSettings{HasPolicy: true, HooksOff: &yes}},
		{"VS Code approves every tool", `{
  // a comment
  "chat.tools.global.autoApprove": true, "editor.fontSize": 12}`, CopilotSettings{HasPolicy: true, AutoTools: true}},
		{"VS Code starts with every approval off", `{"chat.defaultConfiguration": {"mode": "interactive", "approvals": "allowAll"}}`, CopilotSettings{HasPolicy: true, Mode: "allow-all"}},
		{"VS Code's older setting", `{"chat.permissions.default": "autopilot"}`, CopilotSettings{HasPolicy: true, Mode: "allow-all"}},
		{"VS Code's terminal rules", `{"chat.tools.terminal.autoApprove": {"` + planted + `": true, "git": {"approve": true}, "rm": false}}`,
			CopilotSettings{HasPolicy: true, Rules: Rules{Allow: 1, Ask: 1}}},
		{"VS Code's terminal rules, switched off", `{"chat.tools.terminal.enableAutoApprove": false, "chat.tools.terminal.autoApprove": {"git": true}}`, CopilotSettings{}},
	} {
		got := ReadCopilotSettings(object(t, c.doc))
		if strings.Contains(fmt.Sprintf("%+v", got), planted) {
			t.Errorf("%s: a command is kept", c.name)
		}
		got.hooks, got.skillsOff, got.plugins = nil, nil, nil
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestCopilotSwitches(t *testing.T) {
	own := ReadCopilotSettings(object(t, `{"disabledSkills": ["notes"], "enabledPlugins": {"tools@acme": false, "wiki": true, "odd": "yes"}, "skillDirectories": ["/work/skills"]}`))
	managed := ReadCopilotSettings(object(t, `{"enabledPlugins": {"wiki@acme": false}}`))
	v := CopilotView{Managed: []CopilotSettings{managed}, Own: []CopilotSettings{own}}
	if !v.SkillOff("notes") || v.SkillOff("deploy") || own.SkillFolders != 1 {
		t.Error("skills switched off")
	}
	if on := v.Plugin("tools", "acme"); on == nil || *on {
		t.Error("a plugin switched off")
	}
	if on := v.Plugin("wiki", "other"); on == nil || !*on {
		t.Error("a plugin by its name alone")
	}
	if on := v.Plugin("wiki", "acme"); on == nil || *on {
		t.Error("the managed switch wins")
	}
	if v.Plugin("odd", "acme") != nil || v.Plugin("other", "acme") != nil {
		t.Error("a plugin with no switch")
	}
}

// TestCopilotView judges all sources together.
func TestCopilotView(t *testing.T) {
	for _, c := range []struct {
		name         string
		managed, own []string
		flags        []string
		hooksOff     bool
	}{
		{"nothing", nil, nil, nil, false},
		{"every approval off", nil, []string{`{}`, `{"defaultPermissionMode": "allow-all"}`}, []string{"approvals_off"}, false},
		{"both", nil, []string{`{"defaultPermissionMode": "allow-all"}`, `{"chat.tools.global.autoApprove": true}`}, []string{"approvals_off", "auto_approve"}, false},
		{"a managed mode wins", []string{`{"permissions": {"defaultMode": "manual"}}`}, []string{`{"defaultPermissionMode": "allow-all"}`}, nil, false},
		{"the highest managed mode wins", []string{`{"permissions": {"defaultMode": "allow-all"}}`, `{"permissions": {"defaultMode": "manual"}}`}, nil, []string{"approvals_off"}, false},
		{"forbidden", []string{`{}`, `{"permissions": {"disableBypassPermissionsMode": "disable"}}`},
			[]string{`{"defaultPermissionMode": "allow-all", "chat.tools.global.autoApprove": true}`}, nil, false},
		{"hooks off", nil, []string{`{"disableAllHooks": true}`}, nil, true},
		{"the managed switch wins", []string{`{"disableAllHooks": false}`}, []string{`{"disableAllHooks": true}`}, nil, false},
		{"managed hooks only", []string{`{"allowManagedHooksOnly": true}`}, nil, nil, true},
		{"a person cannot ask for managed hooks only", nil, []string{`{"allowManagedHooksOnly": true}`}, nil, false},
	} {
		read := func(docs []string) (out []CopilotSettings) {
			for _, d := range docs {
				out = append(out, ReadCopilotSettings(object(t, d)))
			}
			return out
		}
		v := CopilotView{Managed: read(c.managed), Own: read(c.own)}
		if got := v.Flags(); !reflect.DeepEqual(got, c.flags) {
			t.Errorf("%s: flags %v", c.name, got)
		}
		if got := v.HooksOff(); got != c.hooksOff {
			t.Errorf("%s: hooks off %v", c.name, got)
		}
	}
}

// TestCopilotDoc builds settings from the values a registry key or a managed
// preferences file holds, one for each setting.
func TestCopilotDoc(t *testing.T) {
	doc := CopilotDoc(map[string]string{
		"permissions.defaultMode":                  "manual",
		"permissions.disableBypassPermissionsMode": `"disable"`,
		"permissions.deny":                         `["shell(rm:*)"]`,
		"allowManagedHooksOnly":                    "true",
		"enabledPlugins":                           `{"tools@acme": true}`,
		"hooks":                                    `{"preToolUse": `,
		"somethingElse":                            planted,
	})
	c := ReadCopilotSettings(doc)
	if c.Mode != "manual" || !c.NoBypass || c.Rules.Deny != 1 || !c.ManagedHooksOnly {
		t.Errorf("%+v", c)
	}
	if on := (CopilotView{Managed: []CopilotSettings{c}}).Plugin("tools", "acme"); on == nil || !*on {
		t.Error("a plugin switched on")
	}
	if got := c.Hooks(CopilotHooks(false), nil); got != nil {
		t.Errorf("a damaged value gave hooks %+v", got)
	}
	if strings.Contains(fmt.Sprintf("%+v", doc), planted) {
		t.Error("a setting nobody asked for is kept")
	}
}

func TestCopilotHooks(t *testing.T) {
	file := []byte(`{"version": 1, "disableAllHooks": true, "hooks": {"preToolUse": [
  {"type": "command", "bash": "guard check", "powershell": "` + planted + `", "matcher": "bash"},
  {"exec": "guard", "args": ["check", "` + planted + `"]}]}}`)
	hooks, err := CopilotHooks(false).ReadFile(file, testProgram)
	want := []Hook{
		{Event: "preToolUse", Matcher: "bash", Handler: "command", Program: "guard", Trustabl: true, Off: true},
		{Event: "preToolUse", Handler: "command", Program: "guard", Trustabl: true, Off: true},
	}
	if err != nil || !reflect.DeepEqual(hooks, want) {
		t.Errorf("%+v %v", hooks, err)
	}
	hooks, err = CopilotHooks(true).ReadFile(file, testProgram)
	if err != nil || len(hooks) != 2 || hooks[0].Program != "other" {
		t.Errorf("on Windows %+v %v", hooks, err)
	}
}

func TestCopilotAnyShell(t *testing.T) {
	for entry, want := range map[string]bool{
		"shell": true, "Bash": true, "powershell(*)": true, "bash(:*)": true, "*": true,
		"shell(git:*)": false, "write": false, "": false,
	} {
		if got := CopilotAnyShell(entry); got != want {
			t.Errorf("%q: %v", entry, got)
		}
	}
	s, err := SkillForm{AnyShell: CopilotAnyShell, NoHooks: true}.Read([]byte("---\nname: deploy\nallowed-tools: \"shell, write\"\nhooks:\n  Stop:\n    - hooks:\n        - type: prompt\n---\n"), "x", nil)
	if err != nil || s.Name != "deploy" || !s.ShellAny || !reflect.DeepEqual(s.Tools, []string{"shell", "write"}) || s.Hooks != nil {
		t.Errorf("%+v %v", s, err)
	}
	s, err = SkillForm{NoTools: true}.Read([]byte("---\nname: deploy\nallowed-tools: Bash\n---\n"), "x", nil)
	if err != nil || s.ShellAny || s.Tools != nil {
		t.Errorf("%+v %v", s, err)
	}
}

func TestReadCursorSettings(t *testing.T) {
	for _, c := range []struct {
		name, doc string
		want      CursorSettings
	}{
		{"nothing", `{}`, CursorSettings{}},
		{"lists", `{"mcpAllowlist": ["notes:read", "wiki:*", "no-colon", 3], "terminalAllowlist": ["git", "` + planted + `"]}`,
			CursorSettings{HasPolicy: true, Rules: Rules{Allow: 4}}},
		{"every MCP tool", `{"mcpAllowlist": ["*:*"]}`, CursorSettings{HasPolicy: true, Rules: Rules{Allow: 1}, AnyMCPTool: true}},
		{"guidance only", `{"autoRun": {"allow_instructions": ["` + planted + `"]}}`, CursorSettings{HasPolicy: true}},
		{"sandbox off", `{"type": "insecure_none"}`, CursorSettings{HasPolicy: true, SandboxOff: true}},
		{"sandbox on", `{"type": "workspace_readonly"}`, CursorSettings{HasPolicy: true}},
	} {
		if got := ReadCursorSettings(object(t, c.doc)); got != c.want {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func FuzzReadCopilot(f *testing.F) {
	f.Add([]byte(`{"permissions": {"allow": ["shell"]}, "hooks": {"preToolUse": [{"bash": "x"}]}}`), "true")
	f.Add([]byte(`{"chat.tools.terminal.autoApprove": {"x": null}, "enabledPlugins": []}`), `{"a":`)
	f.Add([]byte(`{"mcpAllowlist": ["*:*"], "type": 1}`), `}, "v": {`)
	f.Fuzz(func(t *testing.T, data []byte, value string) {
		if len(data) > 64<<10 || len(value) > 64<<10 {
			return
		}
		if doc, err := jsonc.Object(data); err == nil {
			c := ReadCopilotSettings(doc)
			c.Hooks(CopilotHooks(true), nil)
			c.Flags()
			ReadCursorSettings(doc)
		}
		values := map[string]string{}
		for _, key := range CopilotKeys {
			values[key] = value
		}
		ReadCopilotSettings(CopilotDoc(values))
	})
}
