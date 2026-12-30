package parts

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
)

func geminiSettings(t *testing.T, doc string) GeminiSettings {
	t.Helper()
	m, err := jsonc.Object([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return ReadGeminiSettings(m)
}

func geminiPolicy(t *testing.T, admin bool, doc string) GeminiPolicy {
	t.Helper()
	p, err := ReadGeminiPolicy([]byte(doc), admin, 100)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestGeminiFlags judges the rules as Gemini CLI does: the highest rule that
// fits a call decides, and a rule for some calls only decides nothing.
func TestGeminiFlags(t *testing.T) {
	const everything = `[[rule]]
toolName = "*"
decision = "allow"
priority = 10
`
	type file struct {
		admin bool
		doc   string
	}
	for _, c := range []struct {
		name     string
		settings string
		policies []file
		want     []string
	}{
		{"nothing set", `{}`, nil, nil},
		{"the shell tool is allowed", `{"tools": {"allowed": ["run_shell_command"]}}`, nil, []string{"shell_any"}},
		{"the shell tool by its older name", `{"tools": {"allowed": ["ShellTool"]}}`, nil, []string{"shell_any"}},
		{"some commands only", `{"tools": {"allowed": ["run_shell_command(git)"]}}`, nil, nil},
		{"the core tools, with the shell", `{"tools": {"core": ["run_shell_command", "read_file"]}}`, nil, []string{"shell_any"}},
		{"the core tools, without the shell", `{"tools": {"core": ["read_file"]}}`, nil, nil},
		{"allowed, but excluded", `{"tools": {"allowed": ["run_shell_command"], "exclude": ["run_shell_command"]}}`, nil, nil},
		{"allowed, but asks", `{"tools": {"allowed": ["run_shell_command"], "confirmationRequired": ["ShellTool"]}}`, nil, nil},
		{"every MCP server is allowed", `{"mcp": {"allowed": ["*"]}}`, nil, []string{"auto_approve"}},
		{"every MCP server is allowed, in plan mode", `{"general": {"defaultApprovalMode": "plan"}, "mcp": {"allowed": ["*"]}}`, nil, nil},
		{"one trusted server", `{"mcpServers": {"notes": {"trust": true}}}`, nil, nil},
		{"every tool", `{}`, []file{{false, everything}}, []string{"shell_any", "approvals_off"}},
		{"every tool, but the shell asks", `{}`, []file{{false, everything + `
[[rule]]
toolName = "run_shell_command"
decision = "ask_user"
priority = 20
`}}, []string{"approvals_off"}},
		{"every tool, refused by the machine", `{}`, []file{{false, everything}, {true, `[[rule]]
toolName = ["*"]
decision = "deny"
priority = 0
`}}, nil},
		{"every tool, in another mode", `{}`, []file{{false, everything + `modes = ["yolo"]
`}}, nil},
		{"every tool, in the mode it starts in", `{"general": {"defaultApprovalMode": "auto_edit"}}`, []file{{false, everything + `modes = ["autoEdit"]
`}}, []string{"shell_any", "approvals_off"}},
		{"every tool, for one subagent", `{}`, []file{{false, everything + `subagent = "helper"
`}}, nil},
		{"every tool, with nobody there", `{}`, []file{{false, everything + `interactive = false
`}}, nil},
		{"the shell, for some commands", `{}`, []file{{false, `[[rule]]
toolName = "run_shell_command"
commandPrefix = "` + planted + `"
decision = "allow"
priority = 999
`}}, nil},
		{"every MCP tool", `{}`, []file{{false, `[[rule]]
toolName = "mcp_*"
decision = "allow"
priority = 1
`}}, []string{"auto_approve"}},
		{"every tool of one server", `{}`, []file{{false, `[[rule]]
toolName = "*"
mcpName = "notes"
decision = "allow"
priority = 1
`}}, nil},
		{"the first of two equal rules wins", `{}`, []file{{false, everything + `
[[rule]]
toolName = "*"
decision = "deny"
priority = 10
`}}, []string{"shell_any", "approvals_off"}},
	} {
		var policies []GeminiPolicy
		for _, f := range c.policies {
			policies = append(policies, geminiPolicy(t, f.admin, f.doc))
		}
		if got := geminiSettings(t, c.settings).Flags(policies...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestReadGeminiSettings(t *testing.T) {
	g := geminiSettings(t, `{
  // Gemini CLI allows comments here.
  "general": {"defaultApprovalMode": "auto_edit"},
  "tools": {"allowed": ["run_shell_command(`+planted+`)"], "core": ["read_file"], "exclude": ["web_fetch", "edit"], "confirmationRequired": ["write_file"]},
  "mcp": {"allowed": ["notes"], "excluded": ["old"]},
  "mcpServers": {"notes": {"trust": true, "command": "`+planted+`"}, "wiki": {}},
  "hooksConfig": {"disabled": ["guard check"]},
  "hooks": {"BeforeTool": [
    {"matcher": "write_file", "hooks": [{"type": "command", "command": "guard check"}, {"type": "command", "command": "`+planted+`", "name": "format"}]},
    {"type": "command", "command": "guard check"}]},
  "skills": {"disabled": ["Notes"]},
  "agents": {"overrides": {"helper": {"enabled": false}, "tester": {"enabled": true}}},
  "context": {"fileName": ["GEMINI.md", "AGENTS.md"]}
}`)
	if !g.HasPolicy || g.Mode != "auto_edit" || g.Rules != (Rules{Allow: 4, Ask: 1, Deny: 3}) {
		t.Errorf("mode %q rules %+v", g.Mode, g.Rules)
	}
	if !reflect.DeepEqual(g.ContextFiles, []string{"GEMINI.md", "AGENTS.md"}) {
		t.Errorf("instruction files %q", g.ContextFiles)
	}
	hooks := g.Hooks(g.HookForm(), testProgram)
	want := []Hook{
		{Event: "BeforeTool", Matcher: "write_file", Handler: "command", Program: "guard", Trustabl: true, Off: true},
		{Event: "BeforeTool", Matcher: "write_file", Handler: "command", Program: "other"},
	}
	if !reflect.DeepEqual(hooks, want) {
		t.Errorf("hooks %+v", hooks)
	}
	if !g.SkillOff("notes") || g.SkillOff("deploy") || !g.AgentOff("helper") || g.AgentOff("tester") || g.HooksOff() {
		t.Error("what is switched off is not read")
	}
	if strings.Contains(fmt.Sprintf("%+v", hooks), planted) {
		t.Error("a command line is kept")
	}
	if g := geminiSettings(t, `{"theme": "dark", "mcpServers": {"wiki": {}}}`); g.HasPolicy {
		t.Error("a file that says nothing about approvals")
	}
}

func TestMergeGemini(t *testing.T) {
	defaults := geminiSettings(t, `{"tools": {"allowed": ["run_shell_command"], "exclude": ["edit"]}, "hooksConfig": {"disabled": ["a"]}, "mcpServers": {"notes": {"trust": true}}}`)
	user := geminiSettings(t, `{"tools": {"allowed": ["read_file"], "exclude": ["web_fetch"]}, "skills": {"enabled": false}, "hooksConfig": {"disabled": ["b"]}, "mcpServers": {"notes": {}}}`)
	machine := geminiSettings(t, `{"general": {"defaultApprovalMode": "plan"}, "hooksConfig": {"enabled": false}, "experimental": {"enableAgents": false}}`)
	g := MergeGemini(defaults, user, machine)
	if g.Mode != "plan" || !g.HooksOff() || !g.SkillOff("any") || !g.AgentOff("any") {
		t.Errorf("the switches: %+v", g)
	}
	if !reflect.DeepEqual(g.allowed, []string{"read_file"}) || !reflect.DeepEqual(g.exclude, []string{"edit", "web_fetch"}) {
		t.Errorf("allowed %q, excluded %q", g.allowed, g.exclude)
	}
	if !g.hooksOff["a"] || !g.hooksOff["b"] || g.servers["notes"] {
		t.Errorf("hooks off %v, servers %v", g.hooksOff, g.servers)
	}
}

func TestReadGeminiPolicy(t *testing.T) {
	p := geminiPolicy(t, true, `[[rule]]
toolName = ["edit", "write_file"]
decision = "deny"
priority = 500

[[rule]]
toolName = "run_shell_command"
commandPrefix = ["git status", "`+planted+`"]
decision = "allow"
priority = 100

[[rule]]
toolName = "web_fetch"
decision = "ask_user"
priority = 100
`)
	if p.Rules != (Rules{Allow: 1, Ask: 1, Deny: 1}) || len(p.rules) != 3 {
		t.Errorf("rules %+v, kept %d", p.Rules, len(p.rules))
	}
	if strings.Contains(fmt.Sprintf("%+v", p), planted) {
		t.Error("a command is kept")
	}
	if p := geminiPolicy(t, false, "# nothing here\n"); p.Rules != (Rules{}) {
		t.Errorf("an empty file %+v", p)
	}
	for name, doc := range map[string]string{
		"not TOML":            "[[rule",
		"rule is not a list":  "rule = 1\n",
		"no tool":             "[[rule]]\ndecision = \"allow\"\npriority = 1\n",
		"no priority":         "[[rule]]\ntoolName = \"*\"\ndecision = \"allow\"\n",
		"priority over 999":   "[[rule]]\ntoolName = \"*\"\ndecision = \"allow\"\npriority = 1000\n",
		"an unknown decision": "[[rule]]\ntoolName = \"*\"\ndecision = \"maybe\"\npriority = 1\n",
	} {
		if _, err := ReadGeminiPolicy([]byte(doc), true, 100); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// TestReadGeminiPolicy_Cap keeps no part of a file with more rules than the
// limit. A rule with a list of tools counts once for each of them.
func TestReadGeminiPolicy_Cap(t *testing.T) {
	doc := []byte("[[rule]]\ntoolName = [\"a\", \"b\"]\ndecision = \"allow\"\npriority = 1\nmodes = [\"yolo\"]\n\n" +
		"[[rule]]\ntoolName = \"c\"\ndecision = \"deny\"\npriority = 1\n")
	if p, err := ReadGeminiPolicy(doc, true, 3); err != nil || p.Size() != 3 {
		t.Errorf("at the limit: %d rules, %v", p.Size(), err)
	}
	if p, err := ReadGeminiPolicy(doc, true, 2); !errors.Is(err, ErrTooMany) || p.Size() != 0 {
		t.Errorf("over the limit: %d rules, %v", p.Size(), err)
	}
}

func TestRefusal(t *testing.T) {
	rule := func(tool, decision string, priority int, more ...string) string {
		return fmt.Sprintf("[[rule]]\ntoolName = %q\ndecision = %q\npriority = %d\n%s\n", tool, decision, priority, strings.Join(more, "\n"))
	}
	deny := rule("web_fetch", "deny", 100)
	for _, c := range []struct {
		name  string
		files []string
		want  int
	}{
		{"nothing", []string{""}, -1},
		{"one whole tool", []string{deny}, 0},
		{"every tool", []string{rule("*", "deny", 0)}, 0},
		{"in the second file", []string{rule("edit", "allow", 1), deny}, 1},
		{"only in one mode", []string{rule("web_fetch", "deny", 100, `modes = ["plan"]`)}, -1},
		{"only with some arguments", []string{rule("web_fetch", "deny", 100, `argsPattern = "x"`)}, -1},
		{"only with somebody there", []string{rule("web_fetch", "deny", 100, `interactive = true`)}, -1},
		{"lifted for every tool", []string{deny + rule("*", "allow", 200)}, -1},
		{"lifted by another file", []string{deny, rule("web_fetch", "ask_user", 200)}, -1},
		{"lifted in one mode", []string{deny + rule("web_fetch", "allow", 200, `modes = ["yolo"]`)}, -1},
		{"lifted with the same rank, before it", []string{rule("*", "allow", 100) + deny}, -1},
		{"the same rank, after it", []string{deny + rule("*", "allow", 100)}, 0},
		{"a lower rule for every tool", []string{deny + rule("*", "allow", 50)}, 0},
		{"another tool", []string{deny + rule("edit", "allow", 200)}, 0},
		{"a lifted one, and one that is not", []string{deny + rule("web_fetch", "allow", 200), rule("edit", "deny", 1)}, 1},
		{"an MCP tool", []string{rule("read", "deny", 100, `mcpName = "notes"`)}, 0},
		{"an MCP tool, lifted by its full name", []string{rule("read", "deny", 100, `mcpName = "notes"`) + rule("mcp_notes_read", "allow", 200)}, -1},
		{"an MCP tool, lifted with its server", []string{rule("read", "deny", 100, `mcpName = "notes"`) + rule("*", "allow", 200, `mcpName = "notes"`)}, -1},
		{"a tool of the program, with a server above", []string{deny + rule("*", "allow", 200, `mcpName = "notes"`)}, 0},
	} {
		var files []GeminiPolicy
		for _, doc := range c.files {
			files = append(files, geminiPolicy(t, true, doc))
		}
		if got := Refusal(files); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// TestGeminiSkillOff takes a skill's name in any case, as Gemini CLI does.
func TestGeminiSkillOff(t *testing.T) {
	g := geminiSettings(t, `{"skills": {"disabled": ["Deploy"]}}`)
	if g = MergeGemini(g); !g.SkillOff("dePloy") || g.SkillOff("deploy2") {
		t.Error("a skill that is switched off")
	}
	if !geminiSettings(t, `{"skills": {"enabled": false}}`).SkillOff("any") {
		t.Error("with no skill on")
	}
}

func TestReadGeminiSettings_PolicyPaths(t *testing.T) {
	g := geminiSettings(t, `{"policyPaths": ["~/a.toml", 3, "~/b"], "adminPolicyPaths": ["/opt/x"]}`)
	if g.PolicyPaths != 2 || g.AdminPolicyPaths != 1 || g.HasPolicy {
		t.Errorf("%+v", g)
	}
}

func TestGeminiExtensions(t *testing.T) {
	x, err := ReadGeminiExtension([]byte(`{"name": "notes", "version": "1.2.0", "contextFileName": "NOTES.md",
  "mcpServers": {"notes": {"command": "npx", "args": ["-y", "notes-mcp"], "env": {"KEY": "` + planted + `"}}}}`))
	if err != nil || x.Name != "notes" || x.Version != "1.2.0" || !reflect.DeepEqual(x.ContextFiles, []string{"NOTES.md"}) ||
		len(x.MCP) != 1 || x.MCP[0].Package != "notes-mcp" {
		t.Fatalf("%+v %v", x, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", x), planted) {
		t.Error("an environment value is kept")
	}
	if _, err := ReadGeminiExtension([]byte("{")); err == nil {
		t.Error("a damaged manifest: want an error")
	}
	if linked, err := GeminiLinked([]byte(`{"source": "/home/dana/work/x", "type": "link"}`)); err != nil || !linked {
		t.Error("a linked extension")
	}
	if linked, _ := GeminiLinked([]byte(`{"source": "https://x.test/x", "type": "git"}`)); linked {
		t.Error("a copied extension")
	}
}

func TestGeminiExtensionsOff(t *testing.T) {
	off, err := GeminiExtensionsOff([]byte(`{
  "everywhere": {"overrides": ["!/home/dana/*"]},
  "one-folder": {"overrides": ["!/home/dana/work/*"]},
  "back-on": {"overrides": ["!/home/*", "/home/dana/*"]},
  "exact": {"overrides": ["!/home/dana/"]},
  "none": {}
}`), "/home/dana")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"everywhere": true, "one-folder": false, "back-on": false, "exact": true, "none": false} {
		if off[name] != want {
			t.Errorf("%s: off = %v", name, off[name])
		}
	}
	if off, _ := GeminiExtensionsOff([]byte(`{"x": {"overrides": ["!/C:/Users/dana/*"]}}`), `C:\Users\dana`); !off["x"] {
		t.Error("a Windows folder")
	}
	if _, err := GeminiExtensionsOff([]byte("["), "/home/dana"); err == nil {
		t.Error("a damaged file: want an error")
	}
}

func FuzzReadGemini(f *testing.F) {
	f.Add([]byte(`{"tools": {"allowed": ["run_shell_command"]}}`), []byte("[[rule]]\ntoolName = \"*\"\ndecision = \"allow\"\npriority = 1\n"))
	f.Add([]byte(`{"mcp": {"allowed": [1, null, "*"]}, "hooks": {"x": [{"hooks": [{}]}]}}`), []byte("rule = []\n"))
	f.Add([]byte(`{"agents": {"overrides": 3}, "context": {"fileName": {}}}`), []byte("[[rule]]\n"))
	f.Fuzz(func(t *testing.T, settings, policy []byte) {
		if len(settings) > 64<<10 || len(policy) > 64<<10 {
			return
		}
		var g GeminiSettings
		if doc, err := jsonc.Object(settings); err == nil {
			g = MergeGemini(ReadGeminiSettings(doc), ReadGeminiSettings(doc))
			g.Hooks(g.HookForm(), nil)
		}
		p, _ := ReadGeminiPolicy(policy, true, 50)
		if p.Size() > 50 {
			t.Fatalf("%d rules", p.Size())
		}
		g.Flags(p)
		Refusal([]GeminiPolicy{p})
		ReadGeminiExtension(settings)
		GeminiExtensionsOff(settings, "/home/dana")
	})
}
