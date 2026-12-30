package endpoint

import (
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
)

func TestParts_Copilot(t *testing.T) {
	const plugins = "home/dana/.copilot/installed-plugins/"
	s := partScanner(t, "linux", map[string]string{
		"home/dana/.copilot/settings.json": `{"defaultPermissionMode": "manual", "permissions": {"allow": ["shell(git:*)"], "deny": ["url"]},
			"disabledSkills": ["old"], "enabledPlugins": {"gone@acme": false, "tools@acme": true}, "skillDirectories": ["/work/skills"],
			"hooks": {"preToolUse": [{"type": "command", "bash": "ptuf check"}]}}`,
		"home/dana/.copilot/hooks/a.json":                          `{"version": 1, "hooks": {"postToolUse": [{"type": "command", "bash": "sh log.sh"}], "sessionStart": [{"type": "command", "powershell": "x"}]}}`,
		"home/dana/.copilot/hooks/b.json":                          `{"disableAllHooks": true, "hooks": {"preToolUse": [{"type": "http", "url": "https://acme.test/x"}]}}`,
		"home/dana/.copilot/skills/deploy/SKILL.md":                "---\nname: deploy\nallowed-tools: shell\n---\n",
		"home/dana/.copilot/skills/old/SKILL.md":                   "---\nname: old\n---\n",
		"home/dana/.copilot/agents/team/reviewer.agent.md":         "---\ntools: ['read', 'search']\nmodel: gpt-5\n---\n",
		"home/dana/.copilot/copilot-instructions.md":               "",
		"home/dana/.copilot/instructions/go/style.instructions.md": "",
		"home/dana/.copilot/config.json":                           `{"token": "` + planted + `"}`,
		"home/dana/.copilot/permissions-config.json":               `{"x": "` + planted + `"}`,

		"home/dana/.config/Code/User/settings.json":                  `{"editor.fontSize": 12, /* note */ "chat.tools.global.autoApprove": true, "chat.tools.terminal.autoApprove": {"git": true, "rm": false},}`,
		"home/dana/.config/Code/User/profiles/p1/settings.json":      `{"editor.fontSize": 14}`,
		"home/dana/.config/Code/User/prompts/go.instructions.md":     "",
		"home/dana/.config/Code/User/prompts/plan.agent.md":          "---\ndescription: x\n---\n",
		"home/dana/.config/Code/User/profiles/p1/prompts/a.agent.md": "---\nname: Second\n---\n",
		"home/dana/.config/Code/User/prompts/fix.prompt.md":          "",

		plugins + "acme/tools/plugin.json":                          `{"$schema": "https://agent-plugins.org/schemas/1.0/plugin.json", "name": "tools", "version": "2.0.0", "skills": "elsewhere"}`,
		plugins + "acme/tools/.plugin/plugin.json":                  `{"name": "not-this-one"}`,
		plugins + "acme/tools/skills/fmt/SKILL.md":                  "---\nname: fmt\n---\n",
		plugins + "acme/tools/mcp.json":                             `{"mcpServers": {"open": {"command": "x"}}}`,
		plugins + "acme/tools/com.github.copilot/agents/h.agent.md": "---\nname: h\n---\n",
		plugins + "acme/tools/com.github.copilot/hooks/hooks.json":  `{"hooks": {"preToolUse": [{"type": "command", "bash": "ptuf"}]}}`,
		plugins + "acme/gone/.claude-plugin/plugin.json":            `{"name": "gone", "mcpServers": {"gone": {"command": "x"}}}`,
		plugins + "acme/gone/SKILL.md":                              "---\nname: gone-skill\n---\n",
		plugins + "_direct/src/.github/plugin/plugin.json":          `{"name": "direct"}`,
		plugins + "_direct/src/hooks.json":                          `{"hooks": {"stop": [{"type": "command", "command": "x"}]}}`,
		plugins + "_direct/src/hooks/hooks.json":                    `{"hooks": {"preToolUse": [{"type": "command", "command": "x"}]}}`,
		plugins + "_direct/src/.mcp.json":                           `{"mcpServers": {"direct": {"command": "x"}}}`,
	})
	s.found["github-copilot"] = true
	ps, controls, setups, uses := s.agentParts()
	checkSchema(t, ps)
	const at, vs = "~/.copilot/installed-plugins/", "~/.config/Code/User/"
	wantLines(t, partLines(ps, "github-copilot"),
		`settings user "user settings" default_mode=manual rules=1/0/1 | ~/.copilot/settings.json`,
		`settings user "VS Code settings" flags=[auto_approve] rules=1/1/0 | `+vs+`settings.json`,
		`hook user "preToolUse" event=preToolUse handler=command program=ptuf | ~/.copilot/settings.json`,
		`hook user "postToolUse" event=postToolUse handler=command program=other | ~/.copilot/hooks/a.json`,
		`hook user "preToolUse" enabled=false event=preToolUse handler=http | ~/.copilot/hooks/b.json`,
		`skill user "deploy" flags=[shell_any] tools=[shell] | ~/.copilot/skills/deploy/SKILL.md`,
		`skill user "old" enabled=false | ~/.copilot/skills/old/SKILL.md`,
		`subagent user "reviewer" model=gpt-5 tools=[read search] | ~/.copilot/agents/team/reviewer.agent.md`,
		`subagent user "plan" | `+vs+`prompts/plan.agent.md`,
		`subagent user "Second" | `+vs+`profiles/p1/prompts/a.agent.md`,
		`instructions user "copilot-instructions.md" | ~/.copilot/copilot-instructions.md`,
		`instructions user "style.instructions.md" | ~/.copilot/instructions/go/style.instructions.md`,
		`instructions user "go.instructions.md" | `+vs+`prompts/go.instructions.md`,
		`plugin user "tools" enabled=true marketplace=acme version=2.0.0 | `+at+`acme/tools/plugin.json`,
		`skill plugin "fmt" plugin=tools | `+at+`acme/tools/skills/fmt/SKILL.md`,
		`subagent plugin "h" plugin=tools | `+at+`acme/tools/com.github.copilot/agents/h.agent.md`,
		`hook plugin "preToolUse" event=preToolUse handler=command plugin=tools program=ptuf | `+at+`acme/tools/com.github.copilot/hooks/hooks.json`,
		`plugin user "gone" enabled=false marketplace=acme | `+at+`acme/gone/.claude-plugin/plugin.json`,
		`skill plugin "gone-skill" enabled=false plugin=gone | `+at+`acme/gone/SKILL.md`,
		`plugin user "direct" | `+at+`_direct/src/.github/plugin/plugin.json`,
		`hook plugin "stop" event=stop handler=command plugin=direct program=other | `+at+`_direct/src/hooks.json`,
	)
	if got := serverNames(uses, "github-copilot"); !reflect.DeepEqual(got, []string{"direct", "open"}) {
		t.Errorf("servers %v", got)
	}
	if len(controls) != 0 {
		t.Errorf("controls %+v", controls)
	}
	if d := setupFor(setups, "github-copilot", "dana"); d == nil || !reflect.DeepEqual(d.Flags, []string{"auto_approve"}) || !d.Unseen || !d.ManagedRead {
		t.Errorf("dana %+v", d)
	}
	if m := setupFor(setups, "github-copilot", ""); m == nil || !m.NoLocalPolicy || !m.ManagedRead {
		t.Errorf("machine %+v", m)
	}
	// The one folder of skills that the settings name is not read.
	if gaps := s.fs.Gaps(); gaps[GapOutside] != 1 || len(gaps) != 1 {
		t.Errorf("gaps %v", gaps)
	}
}

// TestParts_CopilotInVSCode reads the plugins VS Code installed itself, and the
// ones its settings name by their folder.
func TestParts_CopilotInVSCode(t *testing.T) {
	const list = `{"version": 1, "installed": [
		{"pluginUri": "file:///old/place/db", "relativePath": "github.com/acme/plugins/db", "marketplace": "acme/plugins#v2", "name": "db"},
		{"pluginUri": "file:///old/place/db", "relativePath": "github.com/acme/plugins/db", "marketplace": "acme/plugins", "name": "db"},
		{"pluginUri": "file:///home/dana/.vscode/agent-plugins/git/my%20plugins/review", "marketplace": "https://dana:` + planted + `@Git.corp.test/team/p.git", "name": "review"},
		{"pluginUri": "file:///home/dana/.vscode/agent-plugins/npm/tidy", "marketplace": "file:///home/dana/work", "name": "tidy"},
		{"pluginUri": "file:///home/dana/.vscode/agent-plugins/npm/gone", "marketplace": "acme/plugins", "name": "gone"},
		{"pluginUri": "file:///opt/shared", "relativePath": "../../../lee/x", "marketplace": "acme/plugins", "name": "shared"},
		{"pluginUri": "file:///home/lee/x", "marketplace": "acme/plugins", "name": "of-lee"},
		{"pluginUri": "vscode-remote://ssh-remote/home/dana/y", "marketplace": "acme/plugins", "name": "remote"},
		{"pluginUri": "file:///home/dana/off", "name": "no-marketplace"}, "x"]}`
	const at = "home/dana/.vscode/agent-plugins/"
	s := partScanner(t, "linux", map[string]string{
		at + "installed.json":                                      list,
		at + "github.com/acme/plugins/db/plugin.json":              `{"name": "db", "version": "1.2.0"}`,
		at + "github.com/acme/plugins/db/.mcp.json":                `{"mcpServers": {"orders": {"command": "x"}}}`,
		at + "github.com/acme/plugins/db/hooks/hooks.json":         `{"hooks": {"preToolUse": [{"type": "command", "bash": "ptuf"}]}}`,
		at + "github.com/acme/plugins/other/plugin.json":           `{"name": "not-installed"}`,
		at + "git/my plugins/review/agents/reviewer.agent.md":      "---\nname: reviewer\n---\n",
		at + "git/my plugins/review/.mcp.json":                     `{"mcpServers": {"notes": {"command": "x"}}}`,
		at + "npm/tidy/.claude-plugin/plugin.json":                 `{"name": "tidy", "mcpServers": {"broom": {"command": "x"}}}`,
		at + "vscode-synced-customization-1/2/.mcp.json":           `{"mcpServers": {"copy": {"command": "x"}}}`,
		at + "vscode-synced-customization-1/2/.plugin/plugin.json": `{"name": "VS Code Synced Data"}`,
		"home/lee/x/plugin.json":                                   `{"name": "of-lee"}`,

		// What switches off a plugin of the command line tool has no say here.
		"etc/github-copilot/managed-settings.json":                  `{"enabledPlugins": {"tidy": false}}`,
		"home/dana/.copilot/settings.json":                          `{"enabledPlugins": {"db": false}}`,
		"home/dana/.copilot/installed-plugins/acme/cli/plugin.json": `{"name": "cli"}`,

		"home/dana/.config/Code/User/settings.json": `{"chat.pluginLocations": {"~/work/own": true, "/home/dana/off": false,
			"/home/dana/.copilot/installed-plugins/acme/cli": true, "~/.copilot/installed-plugins/": true, "beside/the/work": true}}`,
		"home/dana/.config/Code/User/profiles/p1/settings.json": `{"chat.pluginLocations": {"~/work/own": true, "/home/dana/broken/": true}}`,
		"home/dana/work/own/skills/tune/SKILL.md":               "---\nname: tune\n---\n",
		"home/dana/broken/plugin.json":                          `{`,
		"home/dana/off/plugin.json":                             `{"name": "off"}`,
	})
	ps, _, _, uses := s.agentParts()
	checkSchema(t, ps)
	const p, vs = "~/.vscode/agent-plugins/", "~/.config/Code/User/"
	wantLines(t, partLines(ps, "github-copilot"),
		`plugin user "cli" marketplace=acme | ~/.copilot/installed-plugins/acme/cli/plugin.json`,
		`plugin user "db" marketplace=acme/plugins version=1.2.0 | `+p+`github.com/acme/plugins/db/plugin.json`,
		`hook plugin "preToolUse" event=preToolUse handler=command plugin=db program=ptuf | `+p+`github.com/acme/plugins/db/hooks/hooks.json`,
		`plugin user "review" marketplace=git.corp.test | `+p+`installed.json`,
		`subagent plugin "reviewer" plugin=review | `+p+`git/my plugins/review/agents/reviewer.agent.md`,
		`plugin user "tidy" | `+p+`npm/tidy/.claude-plugin/plugin.json`,
		`plugin user "own" | `+vs+`settings.json`,
		`skill plugin "tune" plugin=own | ~/work/own/skills/tune/SKILL.md`,
		`plugin user "broken" | `+vs+`profiles/p1/settings.json`,
	)
	if got := serverNames(uses, "github-copilot"); !reflect.DeepEqual(got, []string{"broom", "notes", "orders"}) {
		t.Errorf("servers %v", got)
	}
	// Outside: three on the list, and the folder with no root in the settings.
	if gaps := s.fs.Gaps(); gaps[GapOutside] != 4 || gaps[GapUnparsed] != 1 || len(gaps) != 2 {
		t.Errorf("gaps %v", gaps)
	}
}

// TestParts_CopilotInVSCodeOnWindows reads paths as Windows and VS Code write
// them there. Each folder has the spelling it is read by first, for a file system
// that tells them apart.
func TestParts_CopilotInVSCodeOnWindows(t *testing.T) {
	s := partScanner(t, "windows", map[string]string{
		"C/Users/dana/.vscode/agent-plugins/installed.json": `{"version": 1, "installed": [
			{"pluginUri": "file:///c%3A/Users/dana/.vscode/agent-plugins/github.com/a/b", "marketplace": "https://github.com/a/b.git", "name": "b"},
			{"pluginUri": "file:///c%3A/Users/lee/x", "marketplace": "a/b", "name": "x"},
			{"pluginUri": "file:///c%3A/users/dana/bare", "marketplace": "a/b"},
			{"pluginUri": "file://server/share/x", "relativePath": "npm\\..\\..\\x", "marketplace": "a/b", "name": "x"}]}`,
		"C/Users/dana/.vscode/agent-plugins/github.com/a/b/.mcp.json": `{"mcpServers": {"b": {"command": "x"}}}`,
		"C/Users/dana/AppData/Roaming/Code/User/settings.json":        `{"chat.pluginLocations": {"C:\\Users\\dana\\own": true, "~\\tilde": true, "~/./Tilde/": true, "~/x/../Bare": true, "~/../lee/x": true}}`,
		"C/users/dana/bare/.mcp.json":                                 `{"mcpServers": {"bare": {"command": "x"}}}`,
		"C/Users/dana/own/plugin.json":                                `{"name": "own"}`,
		"C/Users/dana/Tilde/plugin.json":                              `{"name": "tilde"}`,
	})
	ps, _, _, uses := s.agentParts()
	checkSchema(t, ps)
	wantLines(t, partLines(ps, "github-copilot"),
		`plugin user "b" marketplace=a/b | ~/.vscode/agent-plugins/installed.json`,
		`plugin user "bare" marketplace=a/b | ~/.vscode/agent-plugins/installed.json`,
		`plugin user "own" | ~/own/plugin.json`,
		`plugin user "tilde" | ~/Tilde/plugin.json`,
	)
	if got := serverNames(uses, "github-copilot"); !reflect.DeepEqual(got, []string{"b", "bare"}) {
		t.Errorf("servers %v", got)
	}
	if gaps := s.fs.Gaps(); gaps[GapOutside] != 3 || len(gaps) != 1 {
		t.Errorf("gaps %v", gaps)
	}
}

// TestParts_CopilotManaged reads what an organization sets on each system. It
// gives no control: with a policy there, what holds Copilot back is not known.
func TestParts_CopilotManaged(t *testing.T) {
	const own = `{"defaultPermissionMode": "allow-all", "hooks": {"preToolUse": [{"type": "command", "command": "ptuf"}]}}`
	const policy = `{"permissions": {"disableBypassPermissionsMode": "disable", "deny": ["shell(rm:*)"]}, "allowManagedHooksOnly": true}`
	const hooks = `{"version": 1, "hooks": {"preToolUse": [{"type": "command", "command": "ptuf"}]}}`
	const hive = "C:/Windows/System32/config/SOFTWARE"
	for _, c := range []struct {
		name, os, home string
		files          map[string]string
		registry       map[string]map[string]string
		want           []string
	}{
		{"files on Linux", "linux", "home/dana/", map[string]string{
			"etc/github-copilot/managed-settings.json": policy,
			"etc/github-copilot/policy.d/a.json":       hooks,
		}, nil, []string{
			`settings managed "managed settings" allow_managed_hooks_only=true managed_source=file rules=0/0/1 | /etc/github-copilot/managed-settings.json`,
			`hook managed "preToolUse" event=preToolUse handler=command managed_source=file program=ptuf | /etc/github-copilot/policy.d/a.json`,
		}},
		{"a device policy on a Mac", "darwin", "Users/dana/", map[string]string{
			"Library/Managed Preferences/com.github.copilot.plist": `<?xml version="1.0"?><plist version="1.0"><dict>
<key>permissions.disableBypassPermissionsMode</key><string>disable</string><key>permissions.deny</key><array><string>url</string></array>
<key>allowManagedHooksOnly</key><true/><key>hooks</key><string>{"preToolUse": [{"type": "command", "command": "ptuf"}]}</string></dict></plist>`,
		}, nil, []string{
			`settings managed "managed settings" allow_managed_hooks_only=true managed_source=mdm rules=0/0/1 | /Library/Managed Preferences/com.github.copilot.plist`,
			`hook managed "preToolUse" event=preToolUse handler=command managed_source=mdm program=ptuf | /Library/Managed Preferences/com.github.copilot.plist`,
		}},
		{"a device policy on Windows", "windows", "C/Users/dana/", map[string]string{
			"C/Program Files/GitHubCopilot/managed-settings.json": `{"permissions": {"defaultMode": "allow-all"}}`,
		}, map[string]map[string]string{
			`HKLM\SOFTWARE\Policies\GitHubCopilot`: {"permissions.disableBypassPermissionsMode": "disable",
				"permissions.ask": `["shell"]`, "allowManagedHooksOnly": "true"},
			`HKLM\SOFTWARE\Policies\GitHub\Copilot\guard`: {"Policy": hooks},
			`HKLM\SOFTWARE\Policies\GitHub\Copilot\empty`: {},
		}, []string{
			`settings managed "managed settings" allow_managed_hooks_only=true managed_source=mdm rules=0/1/0 | ` + hive,
			`settings managed "managed settings" default_mode=allow-all flags=[approvals_off] managed_source=file rules=0/0/0 | C:/Program Files/GitHubCopilot/managed-settings.json`,
			`hook managed "preToolUse" event=preToolUse handler=command managed_source=mdm program=ptuf | ` + hive,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.files[c.home+".copilot/settings.json"] = own
			s := partScanner(t, c.os, c.files)
			if c.registry != nil {
				s.env.Registry = fakeRegistry(t, c.registry)
			}
			ps, controls, setups, _ := s.agentParts()
			checkSchema(t, ps)
			wantLines(t, partLines(ps, "github-copilot"), append(c.want,
				`settings user "user settings" default_mode=allow-all flags=[approvals_off] rules=0/0/0 | ~/.copilot/settings.json`,
				`hook user "preToolUse" enabled=false event=preToolUse handler=command program=ptuf | ~/.copilot/settings.json`)...)
			if len(controls) != 0 {
				t.Errorf("controls %+v", controls)
			}
			d, m := setupFor(setups, "github-copilot", "dana"), setupFor(setups, "github-copilot", "")
			if d == nil || len(d.Flags) != 0 || d.ManagedRead || m == nil || m.NoLocalPolicy || m.ManagedRead {
				t.Errorf("dana %+v, machine %+v", d, m)
			}
			if gaps := s.fs.Gaps(); len(gaps) != 0 {
				t.Errorf("gaps %v", gaps)
			}
		})
	}
}

// TestParts_CopilotRegistryFailures names a policy that could not be read.
func TestParts_CopilotRegistryFailures(t *testing.T) {
	const settings, hooks = `HKLM\SOFTWARE\Policies\GitHubCopilot`, `HKLM\SOFTWARE\Policies\GitHub\Copilot`
	keys := func(policy string) map[string]map[string]string {
		return map[string]map[string]string{settings: {"permissions.defaultMode": "manual"}, hooks + `\guard`: {"Policy": policy}}
	}
	good := fakeRegistry(t, keys(`{"hooks": {}}`))
	for _, c := range []struct {
		name string
		reg  winreg.Reader
		gap  string
	}{
		{"nothing wrong", good, ""},
		{"damaged hooks", fakeRegistry(t, keys(`{"hooks": `)), GapUnparsed},
		{"hooks denied", failingRegistry{Reader: good, at: hooks + `\`, err: winreg.ErrDenied}, schema.GapReadDenied(classManaged)},
		{"hooks over the limit", failingRegistry{Reader: good, at: hooks + `\guard`, err: winreg.ErrCap}, schema.GapSkippedCap},
		{"settings over the limit", failingRegistry{Reader: good, at: settings, err: winreg.ErrCap}, schema.GapSkippedCap},
	} {
		s := partScanner(t, "windows", nil)
		s.env.Registry = c.reg
		var managed bool
		p, _ := s.bundle.ProductByID("github-copilot")
		managed = s.complete(func() { s.copilotManaged(p, parts.CopilotHooks(true), &agentOut{}) })
		managed = s.complete(func() { s.copilotPolicyHooks(p, parts.CopilotHooks(true), &agentOut{}) }) && managed
		if gaps := s.fs.Gaps(); managed != (c.gap == "") || c.gap == "" && len(gaps) != 0 || c.gap != "" && (gaps[c.gap] != 1 || len(gaps) != 1) {
			t.Errorf("%s: read %v, gaps %v", c.name, managed, gaps)
		}
	}
}
