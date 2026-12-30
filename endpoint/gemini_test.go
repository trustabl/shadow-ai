package endpoint

import (
	"reflect"
	"testing"
)

const geminiShellRule = "[[rule]]\ntoolName = \"run_shell_command\"\npriority = 100\ndecision = "

func TestParts_Gemini(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{
		"etc/gemini-cli/settings.json": `{"hooks": {"BeforeTool": [{"matcher": "run_shell_command", "hooks": [
			{"type": "command", "name": "guard", "command": "dcg --json"}]}]}, "tools": {"exclude": ["web_fetch"]}}`,
		"etc/gemini-cli/system-defaults.json": `{"ui": {"theme": "dark"}}`,
		"etc/gemini-cli/policies/shell.toml":  geminiShellRule + "\"deny\"\n",
		"home/dana/.gemini/settings.json": `{
			// comments are allowed here
			"general": {"defaultApprovalMode": "auto_edit"},
			"tools": {"allowed": ["run_shell_command"]},
			"context": {"fileName": ["NOTES.md", "../other.md"]},
			"skills": {"disabled": ["Old"]},
			"agents": {"overrides": {"idle": {"enabled": false}}},
			"hooksConfig": {"disabled": ["sh lint.sh"]},
			"hooks": {"AfterTool": [{"hooks": [{"type": "command", "command": "sh lint.sh"}]}]}}`,
		"home/dana/.gemini/policies/mine.toml":           geminiShellRule + "\"allow\"\n",
		"home/dana/.gemini/skills/deploy/SKILL.md":       "---\nname: deploy\nallowed-tools: Bash\n---\n",
		"home/dana/.gemini/skills/old/SKILL.md":          "---\nname: old\n---\n",
		"home/dana/.gemini/agents/reviewer.md":           "---\nname: reviewer\ntools:\n  - read_file\nmodel: gemini-3-pro\n---\n",
		"home/dana/.gemini/agents/idle.md":               "---\nname: idle\n---\n",
		"home/dana/.gemini/agents/_draft.md":             "---\nname: draft\n---\n",
		"home/dana/.gemini/agents/readme.md":             "How to write one.\n",
		"home/dana/.gemini/NOTES.md":                     "",
		"home/dana/.gemini/GEMINI.md":                    "",
		"home/dana/.gemini/other.md":                     "",
		"home/dana/.gemini/extensions/notes.txt":         "",
		"home/dana/.gemini/extensions/empty/x":           "",
		"home/dana/.gemini/extensions/" + geminiSwitches: `{"off": {"overrides": ["!/home/dana/*"]}}`,

		"home/dana/.gemini/extensions/tools/" + geminiManifest: `{"name": "tools", "version": "1.2.0", "contextFileName": "EXT.md",
			"mcpServers": {"tracker": {"command": "npx", "args": ["-y", "tracker-mcp"]}}}`,
		"home/dana/.gemini/extensions/tools/EXT.md":              "",
		"home/dana/.gemini/extensions/tools/skills/fmt/SKILL.md": "---\nname: fmt\n---\n",
		"home/dana/.gemini/extensions/tools/agents/helper.md":    "---\nname: helper\n---\n",
		"home/dana/.gemini/extensions/tools/hooks/hooks.json":    `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "dcg"}]}]}}`,

		"home/dana/.gemini/extensions/off/" + geminiManifest: `{"name": "off", "mcpServers": {"gone": {"command": "x"}}}`,
		"home/dana/.gemini/extensions/off/GEMINI.md":         "",
		"home/dana/.gemini/extensions/off/hooks/hooks.json":  `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "x"}]}]}}`,
		"home/dana/.gemini/extensions/work/" + geminiInstall: `{"type": "link", "source": "/work/ext"}`,
	})
	ps, controls, setups, uses := s.agentParts()
	checkSchema(t, ps)
	const settings, ext = "~/.gemini/settings.json", "~/.gemini/extensions/"
	wantLines(t, partLines(ps, "gemini-cli"),
		`settings managed "managed settings" managed_source=file rules=0/0/1 | /etc/gemini-cli/settings.json`,
		`settings managed "policy shell" managed_source=file rules=0/0/1 | /etc/gemini-cli/policies/shell.toml`,
		`hook managed "BeforeTool" event=BeforeTool handler=command managed_source=file matcher=run_shell_command program=dcg | /etc/gemini-cli/settings.json`,
		`settings user "user settings" default_mode=auto-edit flags=[shell_any] rules=1/0/0 | `+settings,
		`settings user "policy mine" flags=[shell_any] rules=1/0/0 | ~/.gemini/policies/mine.toml`,
		`hook user "AfterTool" enabled=false event=AfterTool handler=command program=other | `+settings,
		`skill user "deploy" | ~/.gemini/skills/deploy/SKILL.md`,
		`skill user "old" enabled=false | ~/.gemini/skills/old/SKILL.md`,
		`subagent user "reviewer" model=gemini-3-pro tools=[read_file] | ~/.gemini/agents/reviewer.md`,
		`subagent user "idle" enabled=false | ~/.gemini/agents/idle.md`,
		`instructions user "NOTES.md" | ~/.gemini/NOTES.md`,
		`plugin user "tools" version=1.2.0 | `+ext+`tools/`+geminiManifest,
		`skill plugin "fmt" plugin=tools | `+ext+`tools/skills/fmt/SKILL.md`,
		`subagent plugin "helper" plugin=tools | `+ext+`tools/agents/helper.md`,
		`hook plugin "SessionStart" event=SessionStart handler=command plugin=tools program=dcg | `+ext+`tools/hooks/hooks.json`,
		`instructions plugin "EXT.md" plugin=tools | `+ext+`tools/EXT.md`,
		`plugin user "off" enabled=false | `+ext+`off/`+geminiManifest,
		`hook plugin "SessionStart" enabled=false event=SessionStart handler=command plugin=off program=other | `+ext+`off/hooks/hooks.json`,
		`instructions plugin "GEMINI.md" enabled=false plugin=off | `+ext+`off/GEMINI.md`,
		`plugin user "work" | `+ext+`work/`+geminiInstall,
	)
	if got := serverNames(uses, "gemini-cli"); !reflect.DeepEqual(got, []string{"tracker"}) {
		t.Errorf("servers %v", got)
	}
	// The machine's policy file refuses the shell, whatever dana's own allows.
	if want := []Control{{Client: "gemini-cli", Mechanism: "vendor-policy", Target: "process-name:gemini",
		Evidence: "/etc/gemini-cli/policies/shell.toml", Strength: 2}}; !reflect.DeepEqual(controls, want) {
		t.Errorf("controls %+v", controls)
	}
	if d := setupFor(setups, "gemini-cli", "dana"); d == nil || len(d.Flags) != 0 || !d.ManagedRead || d.AppHeld {
		t.Errorf("dana %+v", d)
	}
	if m := setupFor(setups, "gemini-cli", ""); m == nil || m.NoLocalPolicy || !m.ManagedRead || len(m.Flags) != 0 {
		t.Errorf("machine %+v", m)
	}
	// The instruction file with a path and the linked extension are not read.
	if gaps := s.fs.Gaps(); gaps[GapOutside] != 2 || len(gaps) != 1 {
		t.Errorf("gaps %v", gaps)
	}
}

// TestParts_GeminiFlags is the same person with no policy of the machine.
func TestParts_GeminiFlags(t *testing.T) {
	s := partScanner(t, "darwin", map[string]string{
		"Library/Application Support/GeminiCli/system-defaults.json": `{"tools": {"allowed": ["run_shell_command"]}}`,
		"Users/dana/.gemini/settings.json":                           `{"general": {"defaultApprovalMode": "default"}}`,
	})
	ps, controls, setups, _ := s.agentParts()
	wantLines(t, partLines(ps, "gemini-cli"),
		`settings managed "system defaults" flags=[shell_any] managed_source=file rules=1/0/0 | /Library/Application Support/GeminiCli/system-defaults.json`,
		`settings user "user settings" default_mode=default rules=0/0/0 | ~/.gemini/settings.json`)
	if len(controls) != 0 {
		t.Errorf("controls %+v", controls)
	}
	for _, who := range []string{"", "dana"} {
		if d := setupFor(setups, "gemini-cli", who); d == nil || !reflect.DeepEqual(d.Flags, []string{"shell_any"}) {
			t.Errorf("%q: %+v", who, d)
		}
	}
	// A person's own list replaces the one of the system's defaults.
	s = partScanner(t, "darwin", map[string]string{
		"Library/Application Support/GeminiCli/system-defaults.json": `{"tools": {"allowed": ["run_shell_command"]}}`,
		"Users/dana/.gemini/settings.json":                           `{"tools": {"allowed": []}, "hooksConfig": {"enabled": false}, "hooks": {"BeforeTool": [{"hooks": [{"type": "command", "command": "dcg"}]}]}}`,
	})
	ps, _, setups, _ = s.agentParts()
	if d := setupFor(setups, "gemini-cli", "dana"); d == nil || len(d.Flags) != 0 {
		t.Errorf("dana %+v", d)
	}
	if hk := findPart(ps, "part_type", "hook"); hk == nil || hk.Attrs["enabled"] != false {
		t.Errorf("hook %+v", hk)
	}
	if m := setupFor(partsOfNothing(t), "gemini-cli", ""); m == nil || !m.NoLocalPolicy || !m.ManagedRead {
		t.Errorf("a plain machine %+v", m)
	}
}

// partsOfNothing is the setups of a machine with no file of any client.
func partsOfNothing(t *testing.T) []Setup {
	t.Helper()
	ps, controls, setups, uses := partScanner(t, "linux", nil).agentParts()
	if len(ps)+len(controls)+len(uses) != 0 {
		t.Errorf("found on an empty machine: %+v %+v %+v", ps, controls, uses)
	}
	return setups
}
