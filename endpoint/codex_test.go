package endpoint

import (
	"encoding/base64"
	"reflect"
	"testing"
)

func TestParts_Codex(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.codex/config.toml": "approval_policy = \"never\"\nsandbox_mode = \"danger-full-access\"\n",
		"etc/codex/requirements.toml":  "allowed_approval_policies = [\"on-request\"]\n",
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, controls, setups, _ := s.agentParts()

	u := findPart(ps, "part_type", "settings", "client", "codex", "scope", "user")
	if u == nil || u.Attrs["name"] != "config" || !reflect.DeepEqual(u.Attrs["flags"], []string{"approvals_off", "sandbox_off"}) ||
		u.Evidence != "~/.codex/config.toml" {
		t.Fatalf("user part %+v", u)
	}
	m := findPart(ps, "part_type", "settings", "client", "codex", "scope", "managed")
	if m == nil || m.Attrs["name"] != "requirements" || m.Attrs["flags"] != nil || m.Attrs["managed_source"] != "file" ||
		m.Evidence != "/etc/codex/requirements.toml" {
		t.Fatalf("managed part %+v", m)
	}
	d := setupFor(setups, "codex", "dana")
	if d == nil || d.Codex == nil || d.Codex.ApprovalsOff || !d.Codex.SandboxOff || !d.ManagedRead {
		t.Fatalf("setup %+v", d)
	}
	for _, c := range controls {
		if c.Client == "codex" {
			t.Errorf("codex control %+v", c)
		}
	}
}

func TestParts_CodexPlistAndOrder(t *testing.T) {
	env, root := testEnv(t, "darwin")
	cfg := base64.StdEncoding.EncodeToString([]byte("approval_policy = \"never\"\n"))
	req := base64.StdEncoding.EncodeToString([]byte("allowed_sandbox_modes = [\"read-only\"]\n"))
	writeTree(t, root, map[string]string{
		"Library/Managed Preferences/com.openai.codex.plist": `<?xml version="1.0"?><plist version="1.0"><dict>
<key>config_toml_base64</key><string>` + cfg + `</string><key>requirements_toml_base64</key><string>` + req + `</string></dict></plist>`,
		"Users/dana/.codex/config.toml": "approval_policy = \"on-request\"\nsandbox_mode = \"danger-full-access\"\n",
	})
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/Users/dana", Person: true}}
	ps, _, setups, _ := s.agentParts()
	if findPart(ps, "part_type", "settings", "name", "config", "managed_source", "mdm") == nil ||
		findPart(ps, "part_type", "settings", "name", "requirements", "managed_source", "mdm") == nil {
		t.Fatalf("plist parts missing: %+v", ps)
	}
	d := setupFor(setups, "codex", "dana")
	// A managed config wins over the user's own, and the requirement holds.
	if d == nil || !d.Codex.ApprovalsOff || d.Codex.SandboxOff {
		t.Fatalf("setup %+v", d)
	}
	if m := setupFor(setups, "codex", ""); m == nil || !m.Codex.ApprovalsOff {
		t.Fatalf("machine setup %+v", m)
	}
}

// TestCodexLists orders the configs of Codex: a managed one, the person's own,
// then the system's.
func TestCodexLists(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{
		"etc/codex/config.toml":         "approval_policy = \"never\"\nsandbox_mode = \"danger-full-access\"\n",
		"etc/codex/managed_config.toml": "sandbox_mode = \"read-only\"\n",
		"home/dana/.codex/config.toml":  "approval_policy = \"on-request\"\nsandbox_mode = \"workspace-write\"\n",
	})
	_, _, setups, _ := s.agentParts()
	if d := setupFor(setups, "codex", "dana"); d == nil || d.Codex.ApprovalsOff || d.Codex.SandboxOff {
		t.Errorf("dana %+v", d.Codex)
	}
	if m := setupFor(setups, "codex", ""); m == nil || !m.Codex.ApprovalsOff || m.Codex.SandboxOff || m.NoLocalPolicy {
		t.Errorf("machine %+v", m)
	}
}

func TestParts_CodexOwn(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{
		"home/dana/.codex/config.toml": `model = "gpt-5"

[[hooks.PreToolUse]]
matcher = "shell"
hooks = [{ type = "command", command = "ptuf" }, { type = "command", command = "sh a.sh" }]

[hooks.state."/home/dana/.codex/config.toml:pre_tool_use:0:1"]
enabled = false

[hooks.state."/home/dana/.codex/hooks.json:stop:0:0"]
enabled = false

[[skills.config]]
name = "old"
enabled = false
`,
		"home/dana/.codex/hooks.json":           `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sh b.sh"}]}], "PostToolUse": [{"command": "no list"}]}}`,
		"home/dana/.codex/agents/reviewer.toml": "name = \"reviewer\"\nmodel = \"gpt-5-mini\"\ndescription = \"x\"\n",
		"home/dana/.codex/agents/unnamed.toml":  "description = \"x\"\n",
		"home/dana/.agents/skills/old/SKILL.md": "---\nname: old\nallowed-tools: Bash\n---\n",
		"home/dana/.agents/skills/new/SKILL.md": "---\nname: new\n---\n",
		"etc/codex/skills/house/SKILL.md":       "---\nname: house\n---\n",
	})
	s.found["codex"] = true
	ps, controls, setups, _ := s.agentParts()
	checkSchema(t, ps)
	wantLines(t, partLines(ps, "codex"),
		`hook user "PreToolUse" event=PreToolUse handler=command matcher=shell program=ptuf | ~/.codex/config.toml`,
		`hook user "PreToolUse" enabled=false event=PreToolUse handler=command matcher=shell program=other | ~/.codex/config.toml`,
		`hook user "Stop" enabled=false event=Stop handler=command program=other | ~/.codex/hooks.json`,
		`subagent user "reviewer" model=gpt-5-mini | ~/.codex/agents/reviewer.toml`,
		`subagent user "unnamed" | ~/.codex/agents/unnamed.toml`,
		`skill user "old" enabled=false | ~/.agents/skills/old/SKILL.md`,
		`skill user "new" | ~/.agents/skills/new/SKILL.md`,
		`skill managed "house" | /etc/codex/skills/house/SKILL.md`)
	if len(controls) != 0 {
		t.Errorf("controls %+v", controls)
	}
	if m := setupFor(setups, "codex", ""); m == nil || !m.NoLocalPolicy || !m.ManagedRead {
		t.Errorf("machine %+v", m)
	}
}

// TestParts_CodexManagedHooks gives a control only when a requirement pins the
// hooks on: a person can switch them all off otherwise.
func TestParts_CodexManagedHooks(t *testing.T) {
	const hooks = `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "ptuf"}]}]}}`
	const mine = `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "x"}]}]}}`
	for _, c := range []struct {
		name, requirements string
		control            bool
		managed, own       string
	}{
		{"not pinned", "", false, "", ""},
		{"pinned", "[features]\nhooks = true\n", true, " control=true", ""},
		{"pinned, and only managed ones run", "allow_managed_hooks_only = true\n[features]\nhooks = true\n", true, " control=true", " enabled=false"},
		{"switched off", "[features]\nhooks = false\n", false, " enabled=false", " enabled=false"},
		{"damaged", "[features\n", false, "", ""},
	} {
		s := partScanner(t, "windows", map[string]string{
			"C/ProgramData/OpenAI/Codex/hooks.json":        hooks,
			"C/ProgramData/OpenAI/Codex/requirements.toml": c.requirements,
			"C/Users/dana/.codex/hooks.json":               mine,
		})
		ps, controls, setups, _ := s.agentParts()
		checkSchema(t, ps)
		var got []string
		for _, line := range partLines(ps, "codex") {
			if line[:4] == "hook" {
				got = append(got, line)
			}
		}
		wantLines(t, got,
			`hook managed "PreToolUse"`+c.managed+` event=PreToolUse handler=command managed_source=file program=ptuf | C:/ProgramData/OpenAI/Codex/hooks.json`,
			`hook user "Stop"`+c.own+` event=Stop handler=command program=other | ~/.codex/hooks.json`)
		if (len(controls) == 1) != c.control {
			t.Errorf("%s: controls %+v", c.name, controls)
		}
		if m := setupFor(setups, "codex", ""); m == nil || m.NoLocalPolicy || m.ManagedRead == (c.name == "damaged") {
			t.Errorf("%s: machine %+v", c.name, m)
		}
	}
}
