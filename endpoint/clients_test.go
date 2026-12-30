package endpoint

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
)

// partLines writes each part of a client as one line: its type, scope and
// name, the rest of what it says, and its file.
func partLines(ps []Part, client string) []string {
	var out []string
	for _, p := range ps {
		if p.Client != client {
			continue
		}
		line := fmt.Sprintf("%v %v %q", p.Attrs["part_type"], p.Attrs["scope"], p.Attrs["name"])
		for _, k := range slices.Sorted(maps.Keys(p.Attrs)) {
			switch k {
			case "client", "part_type", "scope", "name":
			case "rules":
				var r struct{ Allow, Ask, Deny int }
				if b, err := json.Marshal(p.Attrs[k]); err != nil || json.Unmarshal(b, &r) != nil {
					panic("rules are not counts")
				}
				line += fmt.Sprintf(" rules=%d/%d/%d", r.Allow, r.Ask, r.Deny)
			default:
				line += fmt.Sprintf(" %s=%v", k, p.Attrs[k])
			}
		}
		out = append(out, line+" | "+p.Evidence)
	}
	slices.Sort(out)
	return out
}

// wantLines compares two sets of lines and names each that differs.
func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing  %s", w)
		}
	}
	for _, g := range got {
		if !slices.Contains(want, g) {
			t.Errorf("not wanted  %s", g)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d lines, want %d", len(got), len(want))
	}
}

// checkSchema builds a report from the parts and holds that each one is in it
// with nothing left out, so the format takes all that the readers say.
func checkSchema(t *testing.T, ps []Part) {
	t.Helper()
	res := baseResult()
	res.Parts = ps
	out, err := BuildReport(res, reportOpts())
	if err != nil {
		t.Fatal(err)
	}
	var got []Part
	for _, o := range out.Report.Observations {
		if o.Kind == schema.KindPart {
			got = append(got, Part{Client: fmt.Sprint(o.Attributes["client"]), Evidence: fmt.Sprint(o.Evidence["path"]), Attrs: o.Attributes})
		}
	}
	for _, client := range []string{"claude", "codex", "cursor", "gemini-cli", "github-copilot"} {
		wantLines(t, partLines(got, client), partLines(ps, client)...)
	}
}

// serverNames are the MCP servers a client's plugins bring.
func serverNames(uses []MCPUse, client string) []string {
	var out []string
	for _, u := range uses {
		if u.Client == client {
			out = append(out, u.Server.Name)
		}
	}
	slices.Sort(out)
	return out
}

// partScanner is a scanner over a tree of files, with the home of dana.
func partScanner(t *testing.T, osName string, files map[string]string) *scanner {
	t.Helper()
	env, root := testEnv(t, osName)
	writeTree(t, root, files)
	s := newTestScanner(t, env)
	s.homes = []Home{env.Current}
	return s
}

// TestFiles_Nested follows a "**" down to the limit, and leaves out links,
// names with a dot in front, and node_modules.
func TestFiles_Nested(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{
		"r/SKILL.md":                "",
		"r/a/SKILL.md":              "",
		"r/a/b/SKILL.md":            "",
		"r/a/b/c/SKILL.md":          "",
		"r/a/notes.md":              "",
		"r/.git/SKILL.md":           "",
		"r/node_modules/x/SKILL.md": "",
	})
	s.limits.depth = 2
	want := []string{"/r/SKILL.md", "/r/a/SKILL.md", "/r/a/b/SKILL.md"}
	got := s.files("/r/**/SKILL.md", classConfig)
	slices.Sort(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files %v", got)
	}
	if gaps := s.fs.Gaps(); gaps[schema.GapSkippedCap] != 1 || len(gaps) != 1 {
		t.Errorf("gaps %v", gaps)
	}
	// A folder with the right name is not a file.
	s = partScanner(t, "linux", map[string]string{"r/AGENTS.md/": ""})
	if got := s.files("/r/AGENTS.md", classConfig); len(got) != 0 {
		t.Errorf("a folder counted as a file: %v", got)
	}
}

func TestReadSmall(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{"r/a": "12345", "r/b": "123456"})
	s.limits.file = 5
	if data, st := s.readSmall("/r/a", classConfig); st != readOK || string(data) != "12345" {
		t.Errorf("at the limit: %q %v", data, st)
	}
	if data, st := s.readSmall("/r/b", classConfig); st != readFailed || data != nil {
		t.Errorf("over the limit: %q %v", data, st)
	}
	if _, st := s.readSmall("/r/c", classConfig); st != readMissing {
		t.Errorf("missing: %v", st)
	}
	if gaps := s.fs.Gaps(); gaps[schema.GapSkippedCap] != 1 || len(gaps) != 1 {
		t.Errorf("gaps %v", gaps)
	}
	// An error of another kind than "not there" is counted too: a name that no
	// file system takes.
	if _, st := s.readSmall("/r/"+strings.Repeat("a", 300), classConfig); st != readFailed {
		t.Errorf("a name that is too long: %v", st)
	}
	if got := s.fs.Gaps()[schema.GapReadDenied(classConfig)]; got != 1 {
		t.Errorf("not read: %d", got)
	}
}

// TestParts_Cap keeps no more parts than the limit and says that it did not.
func TestParts_Cap(t *testing.T) {
	tree := map[string]string{"home/dana/.cursor/plugins/local/p/.cursor-plugin/plugin.json": `{"name": "p", "mcpServers": {"a": {"command": "x"}, "b": {"command": "x"}, "c": {"command": "x"}}}`}
	for _, name := range []string{"a", "b", "c", "d"} {
		tree["home/dana/.cursor/skills/"+name+"/SKILL.md"] = "---\nname: " + name + "\n---\n"
	}
	s := partScanner(t, "linux", tree)
	s.limits.parts = 2
	ps, _, _, uses := s.agentParts()
	if len(ps) != 2 || len(uses) != 2 {
		t.Errorf("%d parts, %d servers", len(ps), len(uses))
	}
	// Two skills and the plugin did not fit, and one server.
	if got := s.fs.Gaps()[schema.GapSkippedCap]; got != 4 {
		t.Errorf("skipped %d", got)
	}
}

// TestParts_Shares gives each client a share of its own in each home. What one
// person leaves in a folder pushes out no part of another client, of another
// person or of the machine.
func TestParts_Shares(t *testing.T) {
	tree := map[string]string{
		"etc/cursor/hooks.json":           `{"hooks": {"beforeShellExecution": [{"command": "cupcake eval"}]}}`,
		"home/dana/.claude/settings.json": `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "x"}, {"type": "command", "command": "x"}, {"type": "command", "command": "x"}]}]}}`,
		"home/dana/.gemini/GEMINI.md":     "",
		"home/lee/.cursor/agents/mine.md": "",
	}
	for _, name := range []string{"a", "b", "c"} {
		tree["home/dana/.cursor/agents/"+name+".md"] = ""
	}
	for _, c := range []struct {
		name         string
		parts, homes int
		dana, lee    int
		skipped      int
	}{
		// Claude Code has a settings part and three hooks there, Cursor three
		// subagents, Gemini CLI one file.
		{"a share each", 2, 100, 5, 1, 3},
		{"a limit for all homes", 100, 4, 4, 0, 5},
	} {
		s := partScanner(t, "linux", tree)
		s.homes = append(s.homes, Home{Account: "lee", Path: "/home/lee", Person: true})
		s.limits.parts, s.limits.homes = c.parts, c.homes
		ps, controls, _, _ := s.agentParts()
		got := map[string]int{}
		for _, p := range ps {
			who := "the machine"
			if p.Home != nil {
				who = p.Home.Account
			}
			got[who]++
		}
		if got["the machine"] != 1 || got["dana"] != c.dana || got["lee"] != c.lee {
			t.Errorf("%s: %v", c.name, got)
		}
		if n := s.fs.Gaps()[schema.GapSkippedCap]; n != c.skipped {
			t.Errorf("%s: skipped %d", c.name, n)
		}
		if len(controls) != 1 {
			t.Errorf("%s: controls %+v", c.name, controls)
		}
	}
}

// TestParts_LongLists reads no more names from a list in a file than the limit,
// each once, and says when there were more.
func TestParts_LongLists(t *testing.T) {
	const names = `["a", "a", "b", "c", "d"]`
	skills := func(dir string) map[string]string {
		tree := map[string]string{}
		for _, name := range []string{"a", "b", "c", "d"} {
			tree[dir+name+"/SKILL.md"] = "---\nname: " + name + "\n---\n"
			tree[dir+name] = name
		}
		return tree
	}
	for _, c := range []struct {
		client, part, file, text string
		instructions             string // the folder of the files, for names of files
		skills                   string // or the folder of the skills
	}{
		{"gemini-cli", "instructions", "home/dana/.gemini/settings.json", `{"context": {"fileName": ` + names + `}}`, "home/dana/.gemini/", ""},
		{"gemini-cli", "instructions", "home/dana/.gemini/extensions/x/" + geminiManifest, `{"name": "x", "contextFileName": ` + names + `}`, "home/dana/.gemini/extensions/x/", ""},
		{"cursor", "skill", "home/dana/.cursor/plugins/local/x/.cursor-plugin/plugin.json", `{"name": "x", "skills": ` + names + `}`, "", "home/dana/.cursor/plugins/local/x/"},
		{"claude", "skill", "home/dana/.claude/plugins/x/.claude-plugin/plugin.json", `{"name": "x", "skills": ` + names + `}`, "", "home/dana/.claude/plugins/x/"},
	} {
		tree := map[string]string{
			"home/dana/.claude/plugins/installed_plugins.json": `{"plugins": {"x@m": {"version": "1", "installPath": "/home/dana/.claude/plugins/x"}}}`,
			c.file: c.text,
		}
		for name, text := range skills(c.instructions + c.skills) {
			if strings.HasSuffix(name, "SKILL.md") == (c.skills != "") {
				tree[name] = text
			}
		}
		s := partScanner(t, "linux", tree)
		s.limits.names = 2
		ps, _, _, _ := s.agentParts()
		var got []string
		for _, p := range ps {
			if p.Client == c.client && p.Attrs["part_type"] == c.part {
				got = append(got, fmt.Sprint(p.Attrs["name"]))
			}
		}
		if slices.Sort(got); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Errorf("%s: %q", c.file, got)
		}
		if n := s.fs.Gaps()[schema.GapSkippedCap]; n != 1 {
			t.Errorf("%s: skipped %d", c.file, n)
		}
	}
}

// TestParts_PersonCanChange takes no control from a managed file that a person
// on the machine can change, or when that cannot be told. Its parts stay,
// without the mark.
func TestParts_PersonCanChange(t *testing.T) {
	const (
		cursor = "C/ProgramData/Cursor/hooks.json"
		codex  = "C/ProgramData/OpenAI/Codex/"
		gemini = "C/ProgramData/gemini-cli/policies"
		claude = "C/Program Files/ClaudeCode/managed-settings.json"
	)
	tree := map[string]string{
		cursor:                      `{"hooks": {"beforeShellExecution": [{"command": "cupcake eval"}]}}`,
		codex + "hooks.json":        `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "ptuf"}]}]}}`,
		codex + "requirements.toml": "[features]\nhooks = true\n",
		gemini + "/shell.toml":      "[[rule]]\ntoolName = \"run_shell_command\"\ndecision = \"deny\"\npriority = 100\n",
		claude:                      `{"permissions": {"deny": ["WebFetch"]}, "hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "cupcake eval"}]}]}}`,
	}
	all := map[string]int{"cursor": 1, "codex": 1, "gemini-cli": 1, "claude": 2}
	for _, c := range []struct {
		file, client string // what a person can change, and whose it is
	}{
		{"none", ""},
		{cursor, "cursor"},
		{codex + "hooks.json", "codex"},
		{codex + "requirements.toml", "codex"},
		{gemini, "gemini-cli"},
		{gemini + "/shell.toml", "gemini-cli"},
		{claude, "claude"},
	} {
		for _, unknown := range []bool{false, true} {
			s := partScanner(t, "windows", tree)
			s.env.AdminOnly = func(p string) (bool, error) {
				if !strings.HasSuffix(filepath.ToSlash(p), c.file) {
					return true, nil
				}
				if unknown {
					return false, fs.ErrPermission
				}
				return false, nil
			}
			ps, controls, setups, _ := s.agentParts()
			checkSchema(t, ps)
			got := map[string]int{}
			for _, ctl := range controls {
				got[ctl.Client]++
			}
			want := maps.Clone(all)
			delete(want, c.client)
			if !maps.Equal(got, want) {
				t.Errorf("%s (unknown: %v): controls %v, want %v", c.file, unknown, got, want)
			}
			for client := range all {
				hk := findPart(ps, "part_type", "hook", "client", client)
				if client == "gemini-cli" {
					continue // it has no hook here
				}
				if hk == nil || (hk.Attrs["control"] == true) != (client != c.client) {
					t.Errorf("%s (unknown: %v): the hook of %s: %+v", c.file, unknown, client, hk)
				}
				if m := setupFor(setups, client, ""); m.ManagedRead == (unknown && client == c.client) {
					t.Errorf("%s (unknown: %v): %s read: %v", c.file, unknown, client, m.ManagedRead)
				}
			}
			if n := s.fs.Gaps()[schema.GapReadDenied(classManaged)]; (n > 0) != (unknown && c.client != "") {
				t.Errorf("%s (unknown: %v): counted %d", c.file, unknown, n)
			}
		}
	}
}

// TestParts_SharedFolder counts a folder that several clients read only for
// the clients on the machine.
func TestParts_SharedFolder(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{"home/dana/.agents/skills/deploy/SKILL.md": "---\nname: deploy\n---\n"})
	if ps, _, _, _ := s.agentParts(); len(ps) != 0 {
		t.Errorf("parts of clients that are not here: %+v", ps)
	}
	s.found = map[string]bool{"codex": true, "gemini-cli": true, "claude": true}
	ps, _, _, _ := s.agentParts()
	for _, client := range []string{"codex", "gemini-cli"} {
		wantLines(t, partLines(ps, client), `skill user "deploy" | ~/.agents/skills/deploy/SKILL.md`)
	}
	if len(ps) != 2 {
		t.Errorf("%d parts", len(ps))
	}
}

// TestParts_Instructions names the instruction files of Claude Code and
// Codex. They are never opened, so one that cannot be read is named as well.
func TestParts_Instructions(t *testing.T) {
	s := partScanner(t, "linux", map[string]string{
		"etc/claude-code/CLAUDE.md":           planted,
		"home/dana/.claude/CLAUDE.md":         planted,
		"home/dana/.claude/rules/a/style.md":  planted,
		"home/dana/.claude/rules/notes.txt":   planted,
		"home/dana/.codex/AGENTS.md":          planted,
		"home/dana/.codex/AGENTS.override.md": planted,
	})
	ps, _, _, _ := s.agentParts()
	wantLines(t, partLines(ps, "claude"),
		`instructions managed "CLAUDE.md" | /etc/claude-code/CLAUDE.md`,
		`instructions user "CLAUDE.md" | ~/.claude/CLAUDE.md`,
		`instructions user "style.md" | ~/.claude/rules/a/style.md`)
	wantLines(t, partLines(ps, "codex"),
		`instructions user "AGENTS.md" | ~/.codex/AGENTS.md`,
		`instructions user "AGENTS.override.md" | ~/.codex/AGENTS.override.md`)
}

func TestHookStrength(t *testing.T) {
	s := partScanner(t, "linux", nil)
	p, _ := s.bundle.ProductByID("cursor")
	stop := parts.Hook{Event: "beforeShellExecution", Handler: "command", Program: "cupcake"}
	for _, c := range []struct {
		name   string
		change func(*parts.Hook)
		want   int
	}{
		{"a known program", func(*parts.Hook) {}, 2},
		{"Trustabl's own", func(h *parts.Hook) { h.Trustabl = true }, 3},
		{"an event that stops nothing", func(h *parts.Hook) { h.Event = "stop" }, 0},
		{"in the background", func(h *parts.Hook) { h.Async = true }, 0},
		{"switched off", func(h *parts.Hook) { h.Off = true }, 0},
		{"an unknown program", func(h *parts.Hook) { h.Program = "other" }, 0},
		{"no program", func(h *parts.Hook) { h.Program = "" }, 0},
		{"a policy toolkit, whose policy may only log", func(h *parts.Hook) { h.Program = "agt" }, 0},
	} {
		h := stop
		c.change(&h)
		if got := s.hookStrength(p, h); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestRegFailed(t *testing.T) {
	for _, c := range []struct {
		err  error
		want readState
		gap  string
	}{
		{winreg.ErrNotExist, readMissing, ""},
		{winreg.ErrDenied, readFailed, schema.GapReadDenied(classManaged)},
		{winreg.ErrCap, readFailed, schema.GapSkippedCap},
		{safefs.ErrSkipped, readFailed, GapUnparsed},
	} {
		s := partScanner(t, "windows", nil)
		if got := s.regFailed(c.err); got != c.want {
			t.Errorf("%v: state %v", c.err, got)
		}
		gaps := s.fs.Gaps()
		if c.gap == "" && len(gaps) != 0 || c.gap != "" && gaps[c.gap] != 1 {
			t.Errorf("%v: gaps %v", c.err, gaps)
		}
	}
}

// TestParts_NoTextOfClients plants a value in every place of the four clients
// that can hold text, and looks for it in all that is kept.
func TestParts_NoTextOfClients(t *testing.T) {
	hooks := `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "name": "` + planted + `", "command": "dcg ` + planted + `", "description": "` + planted + `"}]}]}}`
	head := "---\nname: n\ndescription: " + planted + "\n---\n" + planted + "\n"
	s := partScanner(t, "linux", map[string]string{
		"etc/gemini-cli/policies/a.toml":                   "[[rule]]\ntoolName = \"run_shell_command\"\ncommandPrefix = \"" + planted + "\"\ndecision = \"deny\"\npriority = 5\ndenyMessage = \"" + planted + "\"\n",
		"home/dana/.gemini/settings.json":                  `{"tools": {"allowed": ["run_shell_command(` + planted + `)"]}, "hooks": {"BeforeTool": [{"hooks": [{"type": "command", "command": "` + planted + `"}]}]}, "security": {"auth": "` + planted + `"}}`,
		"home/dana/.gemini/GEMINI.md":                      planted,
		"home/dana/.gemini/agents/a.md":                    head,
		"home/dana/.gemini/extensions/x/" + geminiManifest: `{"name": "x", "description": "` + planted + `", "mcpServers": {"m": {"command": "npx", "args": ["pkg", "` + planted + `"], "env": {"K": "` + planted + `"}}}}`,
		"home/dana/.cursor/permissions.json":               `{"terminalAllowlist": ["` + planted + `"], "autoRun": {"instructions": "` + planted + `"}}`,
		"home/dana/.cursor/hooks.json":                     `{"version": 1, "hooks": {"beforeShellExecution": [{"command": "dcg", "matcher": "` + planted + `"}]}}`,
		"home/dana/.cursor/skills/s/SKILL.md":              head,
		"home/dana/.cursor/agents/a.md":                    head,
		"home/dana/.copilot/settings.json":                 `{"permissions": {"allow": ["shell(` + planted + `)"]}, "defaultPermissionMode": "manual"}`,
		"home/dana/.copilot/hooks/a.json":                  hooks,
		"home/dana/.copilot/copilot-instructions.md":       planted,
		"home/dana/.config/Code/User/settings.json":        `{"chat.tools.terminal.autoApprove": {"` + planted + `": true}, "github.copilot.chat.key": "` + planted + `"}`,
		"home/dana/.codex/hooks.json":                      hooks,
		"home/dana/.codex/config.toml":                     "approval_policy = \"never\"\ndeveloper_instructions = \"" + planted + "\"\n",
		"home/dana/.codex/agents/a.toml":                   "name = \"a\"\ndescription = \"" + planted + "\"\ndeveloper_instructions = \"" + planted + "\"\n",
	})
	ps, controls, setups, uses := s.agentParts()
	if all := fmt.Sprintf("%+v %+v %+v %+v", ps, controls, setups, uses); strings.Contains(all, planted) {
		t.Fatalf("a planted value reached the output: %s", all)
	}
	for client, want := range map[string]int{"gemini-cli": 6, "cursor": 4, "github-copilot": 4, "codex": 3} {
		if got := partLines(ps, client); len(got) != want {
			t.Errorf("%s: %d parts, want %d: %q", client, len(got), want, got)
		}
	}
	if gaps := s.fs.Gaps(); len(gaps) != 0 {
		t.Errorf("gaps %v", gaps)
	}
}

// TestParts_EmptyFile leaves every kind of settings, hooks and MCP file empty,
// one at a time. An editor makes such a file before anything is in it, so the
// scan says what it says when the file is not there. A list or a manifest is
// never empty when the app that writes it is done, so that one is damaged.
func TestParts_EmptyFile(t *testing.T) {
	const home, plugin = "home/dana/", `{"name": "x"}`
	scan := func(tree map[string]string) (string, map[string]int) {
		s := partScanner(t, "linux", tree)
		ps, controls, setups, uses := s.agentParts()
		more, _ := s.mcpConfigs()
		said, err := json.Marshal([]any{ps, controls, setups, uses, more})
		if err != nil {
			t.Fatal(err)
		}
		return string(said), s.fs.Gaps()
	}
	for _, c := range []struct {
		file, beside, text string
	}{
		{file: home + ".claude/settings.json"},
		{file: home + ".claude.json"},
		{file: "etc/claude-code/managed-settings.json"},
		{"etc/claude-code/managed-settings.d/20-x.json", "etc/claude-code/managed-settings.json", `{"permissions": {"deny": ["Bash"]}}`},
		{file: "etc/claude-code/managed-mcp.json"},
		{file: home + ".gemini/settings.json"},
		{file: "etc/gemini-cli/settings.json"},
		{file: "etc/gemini-cli/system-defaults.json"},
		{home + ".gemini/extensions/x/hooks/hooks.json", home + ".gemini/extensions/x/" + geminiManifest, plugin},
		{file: home + ".cursor/mcp.json"},
		{file: home + ".cursor/permissions.json"},
		{file: home + ".cursor/sandbox.json"},
		{file: home + ".cursor/hooks.json"},
		{file: "etc/cursor/hooks.json"},
		{home + ".cursor/plugins/local/x/mcp.json", home + ".cursor/plugins/local/x/plugin.json", plugin},
		{file: home + ".copilot/settings.json"},
		{file: home + ".copilot/hooks/a.json"},
		{file: home + ".copilot/mcp-config.json"},
		{file: home + ".config/Code/User/settings.json"},
		{file: home + ".config/Code/User/mcp.json"},
		{file: "etc/github-copilot/managed-settings.json"},
		{file: "etc/github-copilot/policy.d/a.json"},
		{home + ".copilot/installed-plugins/m/x/.mcp.json", home + ".copilot/installed-plugins/m/x/plugin.json", plugin},
		{file: home + ".codex/hooks.json"},
		{file: "etc/codex/hooks.json"},
	} {
		tree := map[string]string{path.Dir(c.file) + "/": ""}
		if c.beside != "" {
			tree[c.beside] = c.text
		}
		want, _ := scan(tree)
		for _, text := range []string{"", " \n", "\xEF\xBB\xBF", "// nothing yet\n"} {
			tree[c.file] = text
			if got, gaps := scan(tree); got != want || len(gaps) != 0 {
				t.Errorf("%s with %q: gaps %v\n got %s\nwant %s", c.file, text, gaps, got, want)
			}
		}
	}
	for _, file := range []string{
		home + ".claude/plugins/installed_plugins.json",
		home + ".gemini/extensions/x/" + geminiManifest,
		home + ".cursor/plugins/local/x/plugin.json",
	} {
		if _, gaps := scan(map[string]string{file: ""}); gaps[GapUnparsed] != 1 || len(gaps) != 1 {
			t.Errorf("%s: gaps %v", file, gaps)
		}
	}
}

// TestParts_DamagedOrTooLarge damages every kind of file the readers open, one
// at a time, and then makes it larger than the limit. Each time the file is
// counted as not read, and the part beside it is still found.
func TestParts_DamagedOrTooLarge(t *testing.T) {
	const (
		json = `{"a": `
		toml = "[[a"
		head = "---\n- a list\n---\n"

		gemini, cursor = "home/dana/.gemini/", "home/dana/.cursor/"
		copilot, codex = "home/dana/.copilot/", "home/dana/.codex/"
		vscode         = "home/dana/.config/Code/User/"
	)
	kept := map[string]string{"gemini-cli": gemini + "GEMINI.md", "cursor": cursor + "agents/kept.md",
		"github-copilot": copilot + "copilot-instructions.md", "codex": codex + "AGENTS.md"}
	for _, c := range []struct {
		client, damage, file string
		beside               map[string]string
	}{
		{"gemini-cli", json, gemini + "settings.json", nil},
		{"gemini-cli", toml, gemini + "policies/a.toml", nil},
		{"gemini-cli", json, "etc/gemini-cli/settings.json", nil},
		{"gemini-cli", json, "etc/gemini-cli/system-defaults.json", nil},
		{"gemini-cli", toml, "etc/gemini-cli/policies/a.toml", nil},
		{"gemini-cli", json, gemini + "extensions/x/" + geminiManifest, nil},
		{"gemini-cli", json, gemini + "extensions/x/" + geminiInstall, nil},
		{"gemini-cli", json, gemini + "extensions/" + geminiSwitches, nil},
		{"gemini-cli", json, gemini + "extensions/x/hooks/hooks.json", map[string]string{gemini + "extensions/x/" + geminiManifest: `{"name": "x"}`}},
		{"cursor", json, cursor + "permissions.json", nil},
		{"cursor", json, cursor + "sandbox.json", nil},
		{"cursor", json, cursor + "hooks.json", nil},
		{"cursor", json, "etc/cursor/hooks.json", nil},
		{"cursor", json, cursor + "plugins/local/x/.cursor-plugin/plugin.json", nil},
		{"cursor", json, cursor + "plugins/local/x/mcp.json", map[string]string{cursor + "plugins/local/x/plugin.json": `{"name": "x"}`}},
		{"github-copilot", json, copilot + "settings.json", nil},
		{"github-copilot", json, vscode + "settings.json", nil},
		{"github-copilot", json, "etc/github-copilot/managed-settings.json", nil},
		{"github-copilot", json, "etc/github-copilot/policy.d/a.json", nil},
		{"github-copilot", json, copilot + "hooks/a.json", nil},
		{"github-copilot", json, copilot + "installed-plugins/m/x/plugin.json", nil},
		{"github-copilot", json, copilot + "installed-plugins/m/x/.mcp.json", map[string]string{copilot + "installed-plugins/m/x/plugin.json": `{"name": "x"}`}},
		{"codex", toml, codex + "config.toml", nil},
		{"codex", toml, codex + "agents/a.toml", nil},
		{"codex", json, codex + "hooks.json", nil},
		{"codex", toml, "etc/codex/config.toml", nil},
		{"codex", toml, "etc/codex/managed_config.toml", nil},
		{"codex", toml, "etc/codex/requirements.toml", nil},
		{"codex", json, "etc/codex/hooks.json", nil},
		{"gemini-cli", head, gemini + "skills/x/SKILL.md", nil},
		{"cursor", head, cursor + "skills/x/SKILL.md", nil},
		{"github-copilot", head, copilot + "agents/x.md", nil},
	} {
		for _, large := range []bool{false, true} {
			if large && c.damage == head {
				continue // only the head of a skill is read, whatever its size
			}
			tree := map[string]string{kept[c.client]: "", c.file: c.damage}
			maps.Copy(tree, c.beside)
			gap := GapUnparsed
			if large {
				gap = schema.GapSkippedCap
				tree[c.file] = strings.Repeat(" ", 65)
			}
			s := partScanner(t, "linux", tree)
			s.limits.file = 64
			ps, _, setups, _ := s.agentParts()
			name := fmt.Sprintf("%s (too large: %v)", c.file, large)
			if gaps := s.fs.Gaps(); gaps[gap] != 1 || len(gaps) != 1 {
				t.Errorf("%s: gaps %v", name, gaps)
			}
			if !slices.ContainsFunc(ps, func(p Part) bool { return "home/dana"+p.Evidence[1:] == kept[c.client] }) {
				t.Errorf("%s: the part beside it is gone: %+v", name, ps)
			}
			if m := setupFor(setups, c.client, ""); m.ManagedRead == strings.HasPrefix(c.file, "etc/") {
				t.Errorf("%s: managed sources read: %v", name, m.ManagedRead)
			}
			// What the settings of a home switch off is then not known. Cursor
			// and Copilot never say it all.
			own := []string{codex + "config.toml", gemini + "settings.json", gemini + "policies/a.toml"}
			if d := setupFor(setups, c.client, "dana"); c.client != "cursor" && c.client != "github-copilot" && d.Unseen != slices.Contains(own, c.file) {
				t.Errorf("%s: unseen: %v", name, d.Unseen)
			}
		}
	}
}
