package endpoint

import (
	"reflect"
	"testing"
)

func TestParts_Cursor(t *testing.T) {
	const local = "home/dana/.cursor/plugins/local/"
	s := partScanner(t, "linux", map[string]string{
		"etc/cursor/hooks.json": `{"version": 1, "hooks": {"beforeShellExecution": [{"command": "cupcake eval", "matcher": "curl"}],
			"stop": [{"command": "cupcake eval"}]}}`,
		"home/dana/.cursor/hooks.json":             `{"version": 1, "hooks": {"afterFileEdit": [{"command": "sh fmt.sh"}], "beforeSubmitPrompt": [{"type": "prompt", "prompt": "x"}]}}`,
		"home/dana/.cursor/permissions.json":       `{"mcpAllowlist": ["*:*", "docs:search"], "terminalAllowlist": ["git"], /* note */ "autoRun": {}}`,
		"home/dana/.cursor/sandbox.json":           `{"type": "insecure_none"}`,
		"home/dana/.cursor/skills/a/b/SKILL.md":    "---\nname: nested\nallowed-tools: Bash\n---\n",
		"home/dana/.cursor/agents/reviewer.md":     "---\nname: reviewer\nmodel: fast\ntools: Read\n---\n",
		"home/dana/.cursor/agents/plain.md":        "No head at all.\n",
		local + "one/.cursor-plugin/plugin.json":   `{"name": "one", "version": "0.3.0", "mcpServers": [{"inline": {"command": "x"}}, "more.json"]}`,
		local + "one/more.json":                    `{"mcpServers": {"more": {"url": "https://mcp.acme.test/x"}}}`,
		local + "one/mcp.json":                     `{"mcpServers": {"unused": {"command": "x"}}}`,
		local + "one/SKILL.md":                     "---\nname: root\n---\n",
		local + "one/agents/a.mdc":                 "---\nname: a\n---\n",
		local + "one/hooks/hooks.json":             `{"hooks": {"beforeShellExecution": [{"command": "cupcake eval"}]}}`,
		local + "two/plugin.json":                  `{"name": "two", "skills": "elsewhere"}`,
		local + "two/skills/s/SKILL.md":            "---\nname: s\n---\n",
		local + "two/agents/no.md":                 "---\nname: no\n---\n",
		local + "two/mcp.json":                     `{"mcpServers": {"second": {"command": "x"}}}`,
		local + "three/.cursor-plugin/plugin.json": `{"skills": ["pack", "../../../outside"], "agents": "team/x.md", "hooks": {"stop": [{"command": "x"}]}}`,
		local + "three/pack/p/SKILL.md":            "---\nname: p\n---\n",
		local + "three/skills/unused/SKILL.md":     "---\nname: unused\n---\n",
		local + "three/team/x.md":                  "---\nname: x\n---\n",
		local + "nothing/readme.txt":               "",
	})
	ps, controls, setups, uses := s.agentParts()
	checkSchema(t, ps)
	const at = "~/.cursor/plugins/local/"
	wantLines(t, partLines(ps, "cursor"),
		`hook managed "beforeShellExecution" control=true event=beforeShellExecution handler=command managed_source=file program=cupcake | /etc/cursor/hooks.json`,
		`hook managed "stop" event=stop handler=command managed_source=file program=cupcake | /etc/cursor/hooks.json`,
		`hook user "afterFileEdit" event=afterFileEdit handler=command program=other | ~/.cursor/hooks.json`,
		`hook user "beforeSubmitPrompt" event=beforeSubmitPrompt handler=prompt | ~/.cursor/hooks.json`,
		`settings user "permissions" flags=[auto_approve] rules=3/0/0 | ~/.cursor/permissions.json`,
		`settings user "sandbox" flags=[sandbox_off] | ~/.cursor/sandbox.json`,
		`skill user "nested" | ~/.cursor/skills/a/b/SKILL.md`,
		`subagent user "reviewer" model=fast | ~/.cursor/agents/reviewer.md`,
		`subagent user "plain" | ~/.cursor/agents/plain.md`,
		`plugin user "one" version=0.3.0 | `+at+`one/.cursor-plugin/plugin.json`,
		`skill plugin "root" plugin=one | `+at+`one/SKILL.md`,
		`subagent plugin "a" plugin=one | `+at+`one/agents/a.mdc`,
		`hook plugin "beforeShellExecution" event=beforeShellExecution handler=command plugin=one program=cupcake | `+at+`one/hooks/hooks.json`,
		`plugin user "two" | `+at+`two/plugin.json`,
		`skill plugin "s" plugin=two | `+at+`two/skills/s/SKILL.md`,
		`plugin user "three" | `+at+`three/.cursor-plugin/plugin.json`,
		`skill plugin "p" plugin=three | `+at+`three/pack/p/SKILL.md`,
		`subagent plugin "x" plugin=three | `+at+`three/team/x.md`,
		`hook plugin "stop" event=stop handler=command plugin=three program=other | `+at+`three/.cursor-plugin/plugin.json`,
	)
	if got := serverNames(uses, "cursor"); !reflect.DeepEqual(got, []string{"inline", "more", "second"}) {
		t.Errorf("servers %v", got)
	}
	if want := []Control{{Client: "cursor", Mechanism: "hooks", Target: "process-name:cursor",
		Evidence: "/etc/cursor/hooks.json", Strength: 2}}; !reflect.DeepEqual(controls, want) {
		t.Errorf("controls %+v", controls)
	}
	d := setupFor(setups, "cursor", "dana")
	if d == nil || !reflect.DeepEqual(d.Flags, []string{"auto_approve", "sandbox_off"}) || !d.AppHeld || !d.ManagedRead {
		t.Errorf("dana %+v", d)
	}
	if m := setupFor(setups, "cursor", ""); m == nil || m.NoLocalPolicy {
		t.Errorf("machine %+v", m)
	}
	if m := setupFor(partsOfNothing(t), "cursor", ""); m == nil || !m.NoLocalPolicy || !m.AppHeld {
		t.Errorf("a plain machine %+v", m)
	}
}

// TestParts_CursorNoControl holds a control back when a managed file was not
// read, and takes the mark off its hooks.
func TestParts_CursorNoControl(t *testing.T) {
	for _, hooks := range []string{
		`{"hooks": {"stop": [{"command": "cupcake eval"}]}}`,
		`{"hooks": {"beforeShellExecution": [{"command": "sh other.sh"}]}}`,
	} {
		s := partScanner(t, "windows", map[string]string{"C/ProgramData/Cursor/hooks.json": hooks})
		ps, controls, _, _ := s.agentParts()
		if hk := findPart(ps, "part_type", "hook", "scope", "managed"); hk == nil || hk.Attrs["control"] != nil {
			t.Errorf("hook %+v", hk)
		}
		if len(controls) != 0 {
			t.Errorf("%s: controls %+v", hooks, controls)
		}
	}
}
