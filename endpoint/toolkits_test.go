package endpoint

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

const (
	agtManaged = "etc/claude-code/managed-settings.json"
	agtForced  = `{"enabledPlugins":{"agt-governance@agent-governance-toolkit":true}}`
	agtHooks   = `{"hooks":{
	  "SessionStart":[{"hooks":[{"type":"command","command":"node","args":["${CLAUDE_PLUGIN_ROOT}/hooks/session-start.mjs"]}]}],
	  "UserPromptSubmit":[{"hooks":[{"type":"command","command":"node","args":["${CLAUDE_PLUGIN_ROOT}/hooks/user-prompt-submit.mjs"]}]}],
	  "PreToolUse":[{"hooks":[{"type":"command","command":"node","args":["${CLAUDE_PLUGIN_ROOT}/hooks/pre-tool-use.mjs"]}]}]}}`
)

// agtInstalled is a Linux home where Claude Code has AGT's plugin, the way it
// installs the plugin from AGT's marketplace.
func agtInstalled(account string) map[string]string {
	home := "home/" + account + "/.claude"
	root := home + "/plugins/cache/agent-governance-toolkit/agt-governance/5.0.0"
	return map[string]string{
		home + "/settings.json": `{}`,
		home + "/plugins/installed_plugins.json": `{"version":2,"plugins":{"agt-governance@agent-governance-toolkit":[` +
			`{"scope":"user","installPath":"/` + root + `","version":"5.0.0"}]}}`,
		home + "/plugins/known_marketplaces.json": `{"agent-governance-toolkit":{"source":{"source":"github","repo":"microsoft/agent-governance-toolkit"}}}`,
		root + "/hooks/hooks.json":                agtHooks,
	}
}

// files joins the trees of a test. A later one replaces a file of an earlier
// one.
func files(trees ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, t := range trees {
		maps.Copy(out, t)
	}
	return out
}

func agtControl(evidence string, logs bool) []Control {
	c := Control{Client: "claude", Mechanism: "agt", Target: "process-name:claude", Evidence: evidence, Strength: 2}
	if logs {
		c.Strength, c.LogsOnly = 1, true
	}
	return []Control{c}
}

func TestToolkitControls(t *testing.T) {
	enforced := agtControl("/"+agtManaged, false)
	policy := "home/dana/.claude/agt/policy.json"
	hook := func(event, script string) string {
		return `{"hooks":{"` + event + `":[{"hooks":[{"type":"command","command":"node /opt/agent-governance-claude-code/hooks/` + script + `"}]}]}}`
	}
	cases := []struct {
		name  string
		files map[string]string
		lee   bool // a second home, lee's
		want  []Control
	}{
		{"a managed plugin with AGT's own policy", files(agtInstalled("dana"), map[string]string{agtManaged: agtForced}), false, enforced},
		{"a policy that enforces", files(agtInstalled("dana"), map[string]string{agtManaged: agtForced, policy: `{"mode":"enforce"}`}), false, enforced},
		{"a policy that only logs", files(agtInstalled("dana"), map[string]string{agtManaged: agtForced, policy: `{"mode":"advisory"}`}), false,
			agtControl("~/.claude/agt/policy.json", true)},
		// AGT falls back to its own policy, which enforces.
		{"a policy that is not JSON", files(agtInstalled("dana"), map[string]string{agtManaged: agtForced, policy: `{"mode":`}), false, enforced},
		{"a managed policy file that only logs", files(agtInstalled("dana"), map[string]string{
			agtManaged:            `{"env":{"AGT_CLAUDE_POLICY_PATH":"/etc/agt/policy.json"},` + agtForced[1:],
			"etc/agt/policy.json": `{"mode":"advisory"}`,
		}), false, agtControl("/etc/agt/policy.json", true)},
		{"a managed policy file wins over the person's", files(agtInstalled("dana"), map[string]string{
			agtManaged:                        `{"env":{"AGT_CLAUDE_POLICY_PATH":"/etc/agt/policy.json"},` + agtForced[1:],
			"etc/agt/policy.json":             `{"mode":"enforce"}`,
			"home/dana/.claude/settings.json": `{"env":{"AGT_CLAUDE_POLICY_PATH":"/home/dana/own.json"}}`,
			"home/dana/own.json":              `{"mode":"advisory"}`,
			policy:                            `{"mode":"advisory"}`,
		}), false, enforced},
		{"the person's settings name a policy that only logs", files(agtInstalled("dana"), map[string]string{
			agtManaged:                        agtForced,
			"home/dana/.claude/settings.json": `{"env":{"AGT_CLAUDE_POLICY_PATH":"/home/dana/own.json"}}`,
			"home/dana/own.json":              `{"mode":"advisory"}`,
		}), false, agtControl("~/own.json", true)},
		{"an empty managed value means the home's own policy", files(agtInstalled("dana"), map[string]string{
			agtManaged:                        `{"env":{"AGT_CLAUDE_POLICY_PATH":""},` + agtForced[1:],
			"home/dana/.claude/settings.json": `{"env":{"AGT_CLAUDE_POLICY_PATH":"/home/dana/own.json"}}`,
			"home/dana/own.json":              `{"mode":"advisory"}`,
		}), false, enforced},
		// Which file it is depends on the folder Claude Code runs in, so nothing
		// read shows that it blocks.
		{"a policy path that is not absolute", files(agtInstalled("dana"), map[string]string{
			agtManaged: `{"env":{"AGT_CLAUDE_POLICY_PATH":"agt/policy.json"},` + agtForced[1:],
		}), false, agtControl("/"+agtManaged, true)},
		{"a policy that cannot be read", files(agtInstalled("dana"), map[string]string{agtManaged: agtForced, policy + "/": ""}), false,
			agtControl("~/.claude/agt/policy.json", true)},

		{"a managed hook that runs AGT", map[string]string{agtManaged: hook("PreToolUse", "pre-tool-use.mjs")}, false, enforced},
		{"a managed hook and a policy that only logs", map[string]string{
			agtManaged: hook("PreToolUse", "pre-tool-use.mjs"), policy: `{"mode":"advisory"}`,
		}, false, agtControl("~/.claude/agt/policy.json", true)},
		{"a managed hook that cannot block", map[string]string{agtManaged: hook("SessionStart", "session-start.mjs")}, false, nil},
		{"a managed hook Claude Code does not wait for", map[string]string{
			agtManaged: strings.Replace(hook("PreToolUse", "pre-tool-use.mjs"), `{"type"`, `{"async":true,"type"`, 1),
		}, false, nil},

		{"only the person's own plugin", files(agtInstalled("dana"), map[string]string{
			"home/dana/.claude/settings.json": agtForced,
		}), false, nil},
		{"a managed plugin that is not installed", map[string]string{
			agtManaged: agtForced, "home/dana/.claude/settings.json": `{}`,
		}, false, nil},
		{"a managed plugin nobody has used", map[string]string{agtManaged: agtForced, "home/dana/": ""}, false, nil},
		{"a managed plugin that is turned off", files(agtInstalled("dana"), map[string]string{
			agtManaged: strings.Replace(agtForced, "true", "false", 1),
		}), false, nil},
		{"the same plugin name from another marketplace", files(agtInstalled("dana"), map[string]string{
			agtManaged: `{"enabledPlugins":{"agt-governance@acme":true}}`,
		}), false, nil},
		{"managed settings that turn all hooks off", files(agtInstalled("dana"), map[string]string{
			agtManaged: `{"disableAllHooks":true,` + agtForced[1:],
		}), false, nil},
		{"a person's settings that turn all hooks off", files(agtInstalled("dana"), map[string]string{
			agtManaged: agtForced, "home/dana/.claude/settings.json": `{"disableAllHooks":true}`,
		}), false, enforced},
		{"only managed hooks may run", files(agtInstalled("dana"), map[string]string{
			agtManaged: `{"allowManagedHooksOnly":true,` + agtForced[1:],
		}), false, enforced},
		{"a copy of the plugin whose hooks were taken out", files(agtInstalled("dana"), map[string]string{
			agtManaged: agtForced,
			"home/dana/.claude/plugins/cache/agent-governance-toolkit/agt-governance/5.0.0/hooks/hooks.json": `{"hooks":{}}`,
		}), false, nil},
		{"managed settings that were not all read", files(agtInstalled("dana"), map[string]string{
			agtManaged: agtForced, "etc/claude-code/managed-settings.d/10-x.json": `{`,
		}), false, nil},

		// One record stands for Claude Code in every home of the machine.
		{"two homes, one of them without the plugin", files(agtInstalled("dana"), map[string]string{
			agtManaged: agtForced, "home/lee/.claude/settings.json": `{}`,
		}), true, nil},
		{"two homes, one of them without Claude Code", files(agtInstalled("dana"), map[string]string{
			agtManaged: agtForced, "home/lee/notes.txt": "x",
		}), true, enforced},
		{"two homes, one policy only logs", files(agtInstalled("dana"), agtInstalled("lee"), map[string]string{
			agtManaged: agtForced, "home/lee/.claude/agt/policy.json": `{"mode":"advisory"}`,
		}), true, agtControl("~/.claude/agt/policy.json", true)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env, root := testEnv(t, "linux")
			writeTree(t, root, c.files)
			s := newTestScanner(t, env)
			s.homes = danaHome()
			if c.lee {
				s.homes = append(s.homes, Home{Account: "lee", Path: "/home/lee", Person: true})
			}
			if _, controls, _, _ := s.agentParts(); !reflect.DeepEqual(controls, c.want) {
				t.Errorf("controls %+v, want %+v", controls, c.want)
			}
		})
	}
}

// A scan can run with more rights than the person, so what their settings name
// is opened in their own home only. A path that could reach another machine is
// not opened, whoever set it. Each of these leaves nothing that shows a block,
// where a file that was looked for and is not there would leave AGT's own policy.
func TestToolkit_PolicyPathNotOpened(t *testing.T) {
	hook := map[string]string{
		"linux":   `"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"node /opt/agent-governance-claude-code/hooks/pre-tool-use.mjs"}]}]}}`,
		"windows": `"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"node C:/agt/agent-governance-claude-code/hooks/pre-tool-use.mjs"}]}]}}`,
	}
	managed := map[string]string{"linux": agtManaged, "windows": "C/Program Files/ClaudeCode/managed-settings.json"}
	person := map[string]string{"linux": "home/dana/.claude/settings.json", "windows": "C/Users/dana/.claude/settings.json"}
	shown := map[string]string{"linux": "/" + agtManaged, "windows": "C:/Program Files/ClaudeCode/managed-settings.json"}
	for _, c := range []struct {
		os, path string
		managed  bool // set in the managed settings, else in the person's
		opened   bool
	}{
		{"linux", "/home/dana/agt/own.json", false, true},
		{"linux", "/etc/agt/policy.json", false, false},
		{"linux", "/home/lee/own.json", false, false},
		{"linux", "/home/dana/../lee/own.json", false, false},
		{"linux", "/home/dana2/own.json", false, false},
		{"linux", "/home/dana", false, false},
		{"linux", "/etc/agt/policy.json", true, true},
		{"linux", "//files.corp.test/agt/policy.json", true, false},
		{"linux", `/\\files.corp.test\\agt\\policy.json`, true, false},
		{"linux", "C:/agt/policy.json", true, false},

		{"windows", `C:\\Users\\Dana\\agt\\own.json`, false, true},
		{"windows", `C:\\agt\\policy.json`, false, false},
		{"windows", `C:\\Users\\dana\\..\\lee\\own.json`, false, false},
		{"windows", `/\\files.corp.test\\agt\\policy.json`, false, false},
		{"windows", `C:\\agt\\policy.json`, true, true},
		{"windows", "C:/agt/policy.json", true, true},
		{"windows", `\\\\files.corp.test\\agt\\policy.json`, true, false},
		{"windows", `/\\files.corp.test\\agt\\policy.json`, true, false},
		{"windows", "//files.corp.test/agt/policy.json", true, false},
		{"windows", "/??/UNC/files.corp.test/agt/policy.json", true, false},
		{"windows", "/agt/policy.json", true, false},
		{"windows", "C:agt/policy.json", true, false},
	} {
		env, root := testEnv(t, c.os)
		set := `{"env":{"AGT_CLAUDE_POLICY_PATH":"` + c.path + `"}`
		tree := map[string]string{managed[c.os]: "{" + hook[c.os], person[c.os]: set + "}"}
		want := agtControl("~/.claude/settings.json", true)
		if c.managed {
			tree = map[string]string{managed[c.os]: set + "," + hook[c.os]}
			want = agtControl(shown[c.os], true)
		}
		if c.opened {
			want = agtControl(shown[c.os], false)
		}
		writeTree(t, root, tree)
		s := newTestScanner(t, env)
		s.homes = []Home{env.Current}
		if _, controls, _, _ := s.agentParts(); !reflect.DeepEqual(controls, want) {
			t.Errorf("%s %s, managed %v: controls %+v, want %+v", c.os, c.path, c.managed, controls, want)
		}
	}
}

// AGT is its own mechanism, so its hook does not count as a hook of another
// program too, and it takes nothing from the controls beside it.
func TestToolkitControls_BesideOthers(t *testing.T) {
	env, root := testEnv(t, "windows")
	writeTree(t, root, map[string]string{
		"C/Program Files/ClaudeCode/managed-settings.json": `{"permissions":{"deny":["WebFetch"]},"hooks":{"PreToolUse":[{"hooks":[
		  {"type":"command","command":"C:/Program Files/nodejs/node.exe","args":["C:/Program Files/agent-governance-claude-code/hooks/pre-tool-use.mjs"]},
		  {"type":"command","command":"cupcake eval"}]}]}}`,
	})
	s := newTestScanner(t, env)
	s.homes = []Home{env.Current}
	ps, controls, _, _ := s.agentParts()
	got := map[string]int{}
	for _, c := range controls {
		got[c.Mechanism] = c.Strength
	}
	if want := map[string]int{"agt": 2, "hooks": 2, "vendor-policy": 2}; !reflect.DeepEqual(got, want) {
		t.Errorf("controls %v, want %v", got, want)
	}
	// The mark is for the managed hooks control, and AGT is not part of that one.
	for program, want := range map[string]any{"agt": nil, "cupcake": true} {
		if h := findPart(ps, "part_type", "hook", "program", program); h == nil || h.Attrs["control"] != want {
			t.Errorf("the hook that runs %s: %+v, want the mark %v", program, h, want)
		}
	}
	// None of them counts when a person can change the file.
	s = newTestScanner(t, env)
	s.homes = []Home{env.Current}
	s.env.AdminOnly = func(string) (bool, error) { return false, nil }
	if _, controls, _, _ := s.agentParts(); len(controls) != 0 {
		t.Errorf("a file a person can change: controls %+v", controls)
	}
}

// The person's own plugin is listed for what it is, and is no control.
func TestToolkit_PluginHooksNameAGT(t *testing.T) {
	env, root := testEnv(t, "linux")
	lint := "home/dana/.claude/plugins/cache/acme/lint/1.0.0"
	tree := files(agtInstalled("dana"), map[string]string{
		agtManaged:                 `{"allowManagedHooksOnly":true,` + agtForced[1:],
		lint + "/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"node ${CLAUDE_PLUGIN_ROOT}/lint.mjs"}]}]}}`,
	})
	list := "home/dana/.claude/plugins/installed_plugins.json"
	tree[list] = strings.Replace(tree[list], `"plugins":{`, `"plugins":{"lint@acme":[{"scope":"user","installPath":"/`+lint+`","version":"1.0.0"}],`, 1)
	writeTree(t, root, tree)
	s := newTestScanner(t, env)
	s.homes = danaHome()
	ps, _, _, _ := s.agentParts()

	agt := findPart(ps, "part_type", "hook", "plugin", "agt-governance", "event", "PreToolUse")
	if agt == nil || agt.Attrs["program"] != "agt" {
		t.Fatalf("AGT's hook %+v", agt)
	}
	// Managed settings turn this plugin on, so its hooks run although only
	// managed hooks may.
	if _, off := agt.Attrs["enabled"]; off {
		t.Errorf("AGT's hook reads as off: %v", agt.Attrs)
	}
	other := findPart(ps, "part_type", "hook", "plugin", "lint")
	if other == nil || other.Attrs["program"] != "other" || other.Attrs["enabled"] != false {
		t.Errorf("another plugin's hook %+v", other)
	}
}

// The managed settings' env can hold secrets: only the policy file's path is
// kept from it.
func TestToolkit_NothingElseFromEnv(t *testing.T) {
	env, root := testEnv(t, "linux")
	s := newTestScanner(t, env)
	writeTree(t, root, map[string]string{"home/dana/": ""})
	p, _ := s.bundle.ProductByID("claude")
	got := s.toolkitEnv(p, map[string]any{"env": map[string]any{"TOKEN": planted, "AGT_CLAUDE_POLICY_PATH": "/etc/agt/policy.json", "AGT_CLAUDE_AUDIT_PATH": planted}})
	if want := map[string]string{"AGT_CLAUDE_POLICY_PATH": "/etc/agt/policy.json"}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

func TestReport_ControlThatOnlyLogs(t *testing.T) {
	res := baseResult()
	res.Homes = danaHome()
	res.Findings = []Finding{codexFinding(t, &res.Homes[0])}
	res.Controls = append(agtControl("/etc/claude-code/managed-settings.json", false), agtControl("~/.claude/agt/policy.json", true)...)
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	got := map[any]any{}
	for _, o := range out.Report.Observations {
		if o.Kind == schema.KindControl {
			got[o.Attributes["mode"]] = o.Attributes["strength"]
		}
	}
	if want := map[any]any{"enforce": 2, "observe": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("mode and strength %v, want %v", got, want)
	}
}
