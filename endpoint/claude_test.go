package endpoint

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
)

// findPart returns the first part whose attributes match every pair.
func findPart(ps []Part, pairs ...string) *Part {
	for i := range ps {
		ok := true
		for j := 0; j+1 < len(pairs); j += 2 {
			if v, _ := ps[i].Attrs[pairs[j]].(string); v != pairs[j+1] {
				ok = false
			}
		}
		if ok {
			return &ps[i]
		}
	}
	return nil
}

func setupFor(ss []Setup, client, account string) *Setup {
	for i := range ss {
		if ss[i].Client != client {
			continue
		}
		if account == "" && ss[i].Home == nil {
			return &ss[i]
		}
		if ss[i].Home != nil && ss[i].Home.Account == account {
			return &ss[i]
		}
	}
	return nil
}

func TestParts_ClaudeLinuxManaged(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"etc/claude-code/managed-settings.json":        `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"cupcake eval"}]}]},"permissions":{"deny":["WebFetch"]}}`,
		"etc/claude-code/managed-settings.d/10-x.json": `{"permissions":{"allow":["Read"]}}`,
		"home/dana/.claude/settings.json":              `{"permissions":{"allow":["Bash"],"defaultMode":"bypassPermissions"}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, controls, setups, _ := s.agentParts()

	m := findPart(ps, "part_type", "settings", "scope", "managed")
	if m == nil || m.Home != nil || m.Evidence != "/etc/claude-code/managed-settings.json" {
		t.Fatalf("managed part %+v", m)
	}
	if !reflect.DeepEqual(m.Attrs["rules"], map[string]int{"allow": 1, "ask": 0, "deny": 1}) ||
		m.Attrs["managed_source"] != "file" || m.Attrs["name"] != "managed settings" || m.Attrs["client"] != "claude" {
		t.Errorf("attrs %v", m.Attrs)
	}
	hk := findPart(ps, "part_type", "hook", "scope", "managed")
	if hk == nil || hk.Attrs["event"] != "PreToolUse" || hk.Attrs["handler"] != "command" ||
		hk.Attrs["program"] != "cupcake" || hk.Attrs["name"] != "PreToolUse" || hk.Attrs["matcher"] != "Bash" {
		t.Fatalf("hook %+v", hk)
	}
	if _, off := hk.Attrs["enabled"]; off {
		t.Errorf("hook should not carry enabled: %v", hk.Attrs)
	}
	u := findPart(ps, "part_type", "settings", "scope", "user")
	if u == nil || u.Home == nil || u.Evidence != "~/.claude/settings.json" || u.Attrs["default_mode"] != "bypasspermissions" ||
		!reflect.DeepEqual(u.Attrs["flags"], []string{"shell_any", "approvals_off"}) {
		t.Fatalf("user part %+v", u)
	}

	want := []Control{
		{Client: "claude", Mechanism: "hooks", Target: "process-name:claude", Evidence: "/etc/claude-code/managed-settings.json", Strength: 2},
		{Client: "claude", Mechanism: "vendor-policy", Target: "process-name:claude", Evidence: "/etc/claude-code/managed-settings.json", Strength: 2},
	}
	if !reflect.DeepEqual(controls, want) {
		t.Errorf("controls %+v", controls)
	}
	mach := setupFor(setups, "claude", "")
	if mach == nil || !mach.ManagedRead || mach.Claude == nil || mach.Claude.ManagedFrom != "file" {
		t.Fatalf("machine setup %+v", mach)
	}
	d := setupFor(setups, "claude", "dana")
	if d == nil || !d.Claude.ShellAny || !d.Claude.ApprovalsOff || !d.ManagedRead {
		t.Fatalf("dana setup %+v", d)
	}
}

// TestParts_ClaudeUnreadSettings says that a home's settings were not read, so
// that no flag does not pass for nothing switched off.
func TestParts_ClaudeUnreadSettings(t *testing.T) {
	for text, unseen := range map[string]bool{`{"permissions": `: true, `{}`: false} {
		s := partScanner(t, "linux", map[string]string{"home/dana/.claude/settings.json": text})
		_, _, setups, _ := s.agentParts()
		if d := setupFor(setups, "claude", "dana"); d == nil || d.Unseen != unseen || !d.ManagedRead {
			t.Errorf("%s: %+v", text, d)
		}
	}
}

// A managed hook that runs in the background stops nothing, so it is no
// control and has no mark.
func TestParts_ClaudeHookInTheBackground(t *testing.T) {
	for _, async := range []bool{false, true} {
		env, root := testEnv(t, "linux")
		writeTree(t, root, map[string]string{
			"etc/claude-code/managed-settings.json": fmt.Sprintf(`{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"cupcake eval","async":%t}]}]}}`, async),
		})
		s := newTestScanner(t, env)
		s.homes = danaHome()
		ps, controls, _, _ := s.agentParts()
		hk := findPart(ps, "part_type", "hook", "scope", "managed", "program", "cupcake")
		if hk == nil {
			t.Fatalf("async %v: no hook in %+v", async, ps)
		}
		if marked := hk.Attrs["control"] == true; marked == async || (len(controls) == 0) != async {
			t.Errorf("async %v: control mark %v, controls %+v", async, marked, controls)
		}
	}
}

func TestParts_DarwinPlistAndWindowsRegistry(t *testing.T) {
	env, root := testEnv(t, "darwin")
	writeTree(t, root, map[string]string{
		"Library/Managed Preferences/com.anthropic.claudecode.plist": `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>disableAllHooks</key><true/>
<key>hooks</key><dict><key>PreToolUse</key><array><dict><key>hooks</key><array><dict><key>type</key><string>command</string><key>command</key><string>cupcake eval</string></dict></array></dict></array></dict></dict></plist>`,
	})
	s := newTestScanner(t, env)
	s.homes = []Home{{Account: "dana", Path: "/Users/dana", Person: true}}
	ps, controls, _, _ := s.agentParts()
	m := findPart(ps, "part_type", "settings", "scope", "managed")
	if m == nil || m.Attrs["managed_source"] != "mdm" || m.Attrs["disable_all_hooks"] != true ||
		m.Evidence != "/Library/Managed Preferences/com.anthropic.claudecode.plist" {
		t.Fatalf("plist part %+v", m)
	}
	if len(controls) != 0 {
		t.Errorf("controls %+v", controls)
	}
	hk := findPart(ps, "part_type", "hook")
	if hk == nil || hk.Attrs["enabled"] != false {
		t.Errorf("hook %+v", hk)
	}

	wenv, _ := testEnv(t, "windows")
	reg, err := winreg.LoadFake([]byte(`{
	  "HKLM\\SOFTWARE\\Policies\\ClaudeCode": {"Settings": "{\"permissions\":{\"deny\":[\"WebFetch\"]}}"},
	  "HKU\\S-1-5-21-1\\SOFTWARE\\Policies\\ClaudeCode": {"Settings": "{\"permissions\":{\"allow\":[\"Bash\"]}}"},
	  "HKU\\S-1-5-21-2": {}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	wenv.Registry = reg
	ws := newTestScanner(t, wenv)
	ws.homes = []Home{
		{Account: "dana", Path: "C:/Users/dana", SID: "S-1-5-21-1", Person: true},
		{Account: "lee", Path: "C:/Users/lee", SID: "S-1-5-21-9", Person: true},
	}
	wps, wcontrols, wsetups, _ := ws.agentParts()
	mm := findPart(wps, "part_type", "settings", "scope", "managed", "managed_source", "mdm")
	if mm == nil || mm.Home != nil || mm.Evidence != "C:/Windows/System32/config/SOFTWARE" {
		t.Fatalf("registry part %+v", mm)
	}
	up := findPart(wps, "part_type", "settings", "scope", "managed", "managed_source", "user_policy")
	if up == nil || up.Home == nil || up.Home.Account != "dana" || up.Evidence != "~/NTUSER.DAT" {
		t.Fatalf("user policy part %+v", up)
	}
	d := setupFor(wsetups, "claude", "dana")
	if d == nil || !d.Claude.ShellAny == false && d.Claude.ManagedFrom != "mdm" {
		t.Fatalf("dana setup %+v", d)
	}
	if d.Claude.ManagedFrom != "mdm" {
		t.Errorf("managed from %q", d.Claude.ManagedFrom)
	}
	if n := len(wcontrols); n != 1 || wcontrols[0].Mechanism != "vendor-policy" {
		t.Errorf("controls %+v", wcontrols)
	}
	if got := ws.fs.Gaps()[GapUnloadedProfile]; got != 0 {
		t.Errorf("unloaded counted here: %d", got)
	}
}

// The policy of an account that is not signed in is in a registry nobody could
// read. It counts only for an account that uses Claude Code, and only where the
// machine has no policy: that one wins.
func TestParts_ThePolicyOfASignedOutAccount(t *testing.T) {
	const machine = `"HKLM\\SOFTWARE\\Policies\\ClaudeCode": {"Settings": "{\"permissions\":{\"deny\":[\"WebFetch\"]}}"},`
	for _, c := range []struct {
		what, policy string
		lee          bool // whether every policy that counts was read
	}{
		{"no policy of the machine", "", false},
		{"a policy of the machine", machine, true},
	} {
		env, root := testEnv(t, "windows")
		writeTree(t, root, map[string]string{
			"C/Users/dana/.claude/settings.json": `{"model":"opus"}`,
			"C/Users/lee/.claude/settings.json":  `{"model":"opus"}`,
			"C/Users/kim/notes.txt":              "x",
		})
		reg, err := winreg.LoadFake([]byte(`{` + c.policy + `"HKU\\S-1-5-21-1\\SOFTWARE": {}}`))
		if err != nil {
			t.Fatal(err)
		}
		env.Registry = reg
		s := newTestScanner(t, env)
		s.homes = []Home{
			{Account: "dana", Path: "C:/Users/dana", SID: "S-1-5-21-1", Person: true},
			{Account: "lee", Path: "C:/Users/lee", SID: "S-1-5-21-9", Person: true},
			{Account: "kim", Path: "C:/Users/kim", SID: "S-1-5-21-8", Person: true},
		}
		_, _, setups, _ := s.agentParts()
		// Lee and kim are not signed in, and kim does not use Claude Code.
		for account, want := range map[string]bool{"dana": true, "lee": c.lee, "kim": true} {
			if st := setupFor(setups, "claude", account); st == nil || st.ManagedRead != want {
				t.Errorf("%s, %s: %+v, want read %v", c.what, account, st, want)
			}
		}
	}
}

func TestParts_SkillsSubagentsPlugins(t *testing.T) {
	env, root := testEnv(t, "linux")
	inst := "/home/dana/.claude/plugins/cache/acme/lint/1.0.0"
	writeTree(t, root, map[string]string{
		"home/dana/.claude/settings.json":                                     `{"enabledPlugins":{"lint@acme":true}}`,
		"home/dana/.claude/skills/review/SKILL.md":                            "---\nname: review\nallowed-tools: Read Grep\n---\nbody " + planted + "\n",
		"home/dana/.claude/agents/planner.md":                                 "---\ntools: Read\nmodel: sonnet\n---\nbody\n",
		"home/dana/.claude/plugins/installed_plugins.json":                    `{"version":2,"plugins":{"lint@acme":[{"scope":"user","installPath":"` + inst + `","version":"1.0.0"}]}}`,
		"home/dana/.claude/plugins/known_marketplaces.json":                   `{"acme":{"source":{"source":"github","repo":"acme/plugins"}}}`,
		"home/dana/.claude/plugins/cache/acme/lint/1.0.0/skills/fmt/SKILL.md": "---\nname: fmt\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: cupcake eval\n---\nx\n",
		"home/dana/.claude/plugins/cache/acme/lint/1.0.0/hooks/hooks.json":    `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"cupcake eval"}]}]}}`,
		"home/dana/.claude/plugins/cache/acme/lint/1.0.0/.mcp.json":           `{"lintd":{"command":"npx","args":["lint-mcp"]}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, _, _, uses := s.agentParts()

	sk := findPart(ps, "part_type", "skill", "name", "review")
	if sk == nil || sk.Attrs["scope"] != "user" || !reflect.DeepEqual(sk.Attrs["tools"], []string{"Grep", "Read"}) || sk.Evidence != "~/.claude/skills/review/SKILL.md" {
		t.Fatalf("skill %+v", sk)
	}
	sa := findPart(ps, "part_type", "subagent", "name", "planner")
	if sa == nil || sa.Attrs["model"] != "sonnet" || !reflect.DeepEqual(sa.Attrs["tools"], []string{"Read"}) {
		t.Fatalf("subagent %+v", sa)
	}
	pl := findPart(ps, "part_type", "plugin", "name", "lint")
	if pl == nil || pl.Attrs["marketplace"] != "acme" || pl.Attrs["marketplace_source"] != "acme/plugins" ||
		pl.Attrs["enabled"] != true || pl.Attrs["version"] != "1.0.0" || pl.Attrs["scope"] != "user" {
		t.Fatalf("plugin %+v", pl)
	}
	const list = "~/.claude/plugins/installed_plugins.json"
	bs := findPart(ps, "part_type", "skill", "name", "fmt")
	if bs == nil || bs.Attrs["plugin"] != "lint" || bs.Attrs["scope"] != "plugin" || bs.Evidence != list {
		t.Fatalf("bundled skill %+v", bs)
	}
	if h := findPart(ps, "part_type", "hook", "scope", "skill"); h == nil || h.Attrs["name"] != "fmt Stop" || h.Evidence != list {
		t.Errorf("skill hook %+v", h)
	}
	ph := findPart(ps, "part_type", "hook", "scope", "plugin")
	if ph == nil || ph.Attrs["plugin"] != "lint" || ph.Attrs["event"] != "PreToolUse" || ph.Evidence != list {
		t.Fatalf("plugin hook %+v", ph)
	}
	if len(uses) != 1 || uses[0].Server.Name != "lintd" || uses[0].Server.Package != "lint-mcp" || uses[0].Config != list || uses[0].Client != "claude" {
		t.Fatalf("uses %+v", uses)
	}
}

// A plugin that is switched off is listed with what it brings, as off, and its
// servers are left out.
func TestParts_PluginOff(t *testing.T) {
	const at = "home/dana/.claude/plugins/cache/acme/lint/1.0.0/"
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.claude/settings.json":                  `{"enabledPlugins":{"lint@acme":false}}`,
		"home/dana/.claude/plugins/installed_plugins.json": `{"plugins":{"lint@acme":[{"scope":"user","installPath":"/` + at + `"}]}}`,
		at + "skills/fmt/SKILL.md":                         "---\nname: fmt\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: cupcake eval\n---\n",
		at + "agents/planner.md":                           "---\nname: planner\n---\n",
		at + "hooks/hooks.json":                            `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"cupcake eval"}]}]}}`,
		at + ".mcp.json":                                   `{"lintd":{"command":"npx"}}`,
		at + ".claude-plugin/plugin.json":                  `{"name":"lint","mcpServers":{"more":{"command":"npx"}}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, _, _, uses := s.agentParts()
	off := map[any]int{}
	for _, p := range ps {
		if p.Attrs["enabled"] == false {
			off[p.Attrs["part_type"]]++
		}
	}
	if want := map[any]int{"plugin": 1, "skill": 1, "subagent": 1, "hook": 2}; !reflect.DeepEqual(off, want) || len(uses) != 0 {
		t.Errorf("off: %v, servers %+v", off, uses)
	}
}

func TestParts_PluginOutsideHome(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.claude/plugins/installed_plugins.json": `{"plugins":{"x@acme":[{"scope":"user","installPath":"/home/lee/x"}],"y@acme":[{"scope":"user","installPath":"/home/dana/.claude/plugins/../../x"}]}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, _, _, _ := s.agentParts()
	if findPart(ps, "part_type", "plugin") != nil {
		t.Errorf("plugin kept: %+v", ps)
	}
	if got := s.fs.Gaps()[GapOutside]; got != 2 {
		t.Errorf("skipped_outside = %d", got)
	}
}

func TestParts_BadLabelsDropped(t *testing.T) {
	env, root := testEnv(t, "linux")
	long := ""
	for i := 0; i < 300; i++ {
		long += "m"
	}
	writeTree(t, root, map[string]string{
		"home/dana/.claude/skills/good/SKILL.md": "---\nname: a<b\nallowed-tools: \"Read, Bash\\n\"\n---\n",
		"home/dana/.claude/skills/😀x/SKILL.md":   "---\nname: a<b\n---\n",
		"home/dana/.claude/agents/planner.md":    "---\nmodel: " + long + "\n---\n",
		"home/dana/.claude/settings.json":        `{"hooks":{"Bad<Event":[{"hooks":[{"type":"command","command":"x"}]}]}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, _, _, _ := s.agentParts()
	if findPart(ps, "part_type", "skill", "name", "good") == nil {
		t.Errorf("skill with a bad name should keep its folder name: %+v", ps)
	}
	if findPart(ps, "part_type", "skill", "name", "a<b") != nil || findPart(ps, "part_type", "skill", "name", "😀x") != nil {
		t.Error("bad skill name kept")
	}
	if sa := findPart(ps, "part_type", "subagent"); sa == nil || sa.Attrs["model"] != nil {
		t.Errorf("subagent %+v", sa)
	}
	if findPart(ps, "part_type", "hook") != nil {
		t.Error("hook with a bad event kept")
	}
	if g := s.fs.Gaps()[GapLabel]; g < 3 {
		t.Errorf("skipped_label = %d", g)
	}
}
