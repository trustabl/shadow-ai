package signatures

import (
	"encoding/json"
	"strings"
	"testing"
)

func a(v ...string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}

func matchBundle(t *testing.T) *Bundle {
	t.Helper()
	m := minimal()
	m["products"] = []any{
		product("claude", map[string]any{
			"process":    a("claude"),
			"npm":        a("@anthropic-ai/claude-code"),
			"extensions": a("anthropic.claude-code"),
			"configs":    a("/.claude/settings.json"),
			"paths":      a(`/\.local/share/claude/versions/([0-9][0-9.]*)$`, `/\.local/bin/claude(?:\.exe)?$`),
		}),
		product("cursor", map[string]any{
			"process":  a("cursor"),
			"mac_apps": a("Cursor.app"),
			"win_apps": []any{map[string]any{"name": `^cursor( \(user\))?$`, "publisher": "anysphere"}},
		}),
		product("anyapp", map[string]any{
			"process":  a("anyapp-proc"),
			"win_apps": []any{map[string]any{"name": `^anyapp$`, "publisher": ""}},
		}),
		product("aider", map[string]any{
			"process": a("aider"),
			"python":  a("aider-chat"),
		}),
		product("codex", map[string]any{
			"process": a("codex"),
			"brew":    a("codex"),
		}),
		product("nover", map[string]any{
			"process":            a("nover"),
			"no_product_version": true,
		}),
		product("grok-a", map[string]any{"process": a("grok"), "paths": a(`/grok-a/bin/grok$`)}),
		product("grok-b", map[string]any{"process": a("grok"), "paths": a(`/grok-b/bin/grok$`, `/bin/grok$`)}),
		product("early", map[string]any{"process": a("early"), "paths": a(`/shared/tool$`)}),
		product("late", map[string]any{"process": a("late"), "paths": a(`/shared/tool$`)}),
		product("jb", map[string]any{"process": a("jbx"), "jetbrains": a("com.example.jb"), "browser": a("abcdef"), "packages": a("pkg.one")}),
	}
	m["personal_agents"] = []any{
		map[string]any{
			"id": "claude", "name": "Claude", "lead_signatures": a("claude"),
			"client_ids": map[string]any{"google": a("ABC-123")},
			"names":      a("Claude Code"),
			"words":      a("claude"),
			"sources":    src(),
		},
		map[string]any{
			"id": "cursor", "name": "Cursor", "lead_signatures": a("cursor"),
			"names":   a("Cursor"),
			"words":   a("cursor", "shared"),
			"sources": src(),
		},
		map[string]any{
			"id": "other", "name": "Other",
			"words":   a("shared", "other"),
			"sources": src(),
		},
	}
	m["frameworks"] = []any{
		map[string]any{
			"id": "langchain", "name": "LangChain", "kind": "agent_framework",
			"packages": map[string]any{"pypi": a("langchain_core"), "npm": a("@LangChain/Core"), "maven": a("dev.lc:core")},
			"imports":  map[string]any{"python": a(`^\s*(?:from|import)\s+langchain\b`)},
			"sources":  src(),
		},
		map[string]any{
			"id": "other-fw", "name": "Other", "kind": "mcp_sdk",
			"packages": map[string]any{"go": a("github.com/Example/OtherFW")},
			"imports":  map[string]any{"python": a(`langchain`, `^import\s+other_fw`)},
			"sources":  src(),
		},
	}
	m["ai_hosts"] = []any{
		map[string]any{"host": "api.example.com", "provider": "ex", "sources": src()},
		map[string]any{"host": "*.models.example.com", "provider": "exm", "sources": src()},
	}
	m["enforcement_programs"] = []any{
		map[string]any{"id": "cupcake", "name": "Cupcake", "programs": a("cupcake"), "sources": src()},
		map[string]any{"id": "scoped", "name": "Scoped", "programs": a("@scope/tool"), "sources": src()},
		map[string]any{"id": "kit", "name": "Kit", "scripts": a("kit-rules/hooks/pre.mjs"), "sources": src()},
	}
	m["correlation"] = map[string]any{"junk_values": a("Default string", "0"), "key_cap": 20}
	b, err := Parse(marshal(t, m))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMatch(t *testing.T) {
	b := matchBundle(t)
	tests := []struct {
		name    string
		row     Row
		product string // empty means no match
		version string
	}{
		{"npm", Row{Kind: RowNPM, Name: "@anthropic-ai/claude-code", Version: "1.2.3"}, "claude", "1.2.3"},
		{"python pep503", Row{Kind: RowPython, Name: "aider_chat", Version: "0.5"}, "aider", "0.5"},
		{"brew", Row{Kind: RowBrew, Name: "codex"}, "codex", ""},
		{"package", Row{Kind: RowPackage, Name: "PKG.one"}, "jb", ""},
		{"extension", Row{Kind: RowExtension, Name: "Anthropic.Claude-Code", Version: "2.0"}, "claude", "2.0"},
		{"jetbrains", Row{Kind: RowJetBrains, Name: "com.example.jb"}, "jb", ""},
		{"browser", Row{Kind: RowBrowser, Name: "ABCDEF"}, "jb", ""},
		{"mac app", Row{Kind: RowMacApp, Name: "Cursor.app", Version: "0.4"}, "cursor", "0.4"},
		{"win app by publisher", Row{Kind: RowWinApp, Name: "Cursor (User)", Publisher: "Anysphere, Inc.", Version: "1"}, "cursor", "1"},
		{"win app wrong publisher", Row{Kind: RowWinApp, Name: "Cursor (User)", Publisher: "Other Corp"}, "", ""},
		{"win app empty prefix", Row{Kind: RowWinApp, Name: "AnyApp", Publisher: "Whoever"}, "anyapp", ""},
		{"process path version", Row{Kind: RowProcess, Name: "2.0.14", Path: "~/.local/share/claude/versions/2.0.14", ProductVersion: "9"}, "claude", "2.0.14"},
		{"process path without group uses product version", Row{Kind: RowProcess, Name: "claude", Path: "~/.local/bin/claude", ProductVersion: "3.1"}, "claude", "3.1"},
		{"process by name", Row{Kind: RowProcess, Name: "codex.exe", Path: "/weird/place/codex.exe", ProductVersion: "0.9"}, "codex", "0.9"},
		{"process name from path", Row{Kind: RowProcess, Path: `C:\x\Codex.EXE`, ProductVersion: "0.9"}, "codex", "0.9"},
		{"no product version", Row{Kind: RowProcess, Name: "nover", Path: "/x/nover", ProductVersion: "7"}, "nover", ""},
		{"shared name unknown path", Row{Kind: RowProcess, Name: "grok", Path: "/somewhere/grok", ProductVersion: "1"}, "", ""},
		{"shared name known path", Row{Kind: RowProcess, Name: "grok", Path: "/grok-b/bin/grok"}, "grok-b", ""},
		{"file", Row{Kind: RowFile, Path: "~/.local/bin/claude.exe", ProductVersion: "5"}, "claude", "5"},
		{"file ignores name tier", Row{Kind: RowFile, Name: "codex", Path: "/nowhere/codex"}, "", ""},
		{"config", Row{Kind: RowConfig, Path: "~/.Claude/Settings.json"}, "claude", ""},
		{"config no match", Row{Kind: RowConfig, Path: "~/.other/settings.json"}, "", ""},
		{"unknown kind", Row{Kind: "nope", Name: "codex"}, "", ""},
		{"empty row", Row{Kind: RowNPM}, "", ""},
		{"empty process row", Row{Kind: RowProcess}, "", ""},
		{"first in bundle order", Row{Kind: RowProcess, Name: "x", Path: "/shared/tool"}, "early", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := b.Match(tc.row)
			if tc.product == "" {
				if ok {
					t.Fatalf("matched %q, want none", m.Product.ID)
				}
				return
			}
			if !ok {
				t.Fatal("no match")
			}
			if m.Product.ID != tc.product || m.Version != tc.version {
				t.Errorf("got %q %q, want %q %q", m.Product.ID, m.Version, tc.product, tc.version)
			}
		})
	}
}

// A Homebrew name is compared once more without its release channel or
// version. A name that is listed in full wins, and no other kind of row has
// channels.
func TestMatch_HomebrewChannel(t *testing.T) {
	m := minimal()
	m["products"] = []any{
		product("claude", map[string]any{"brew": a("claude-code"), "npm": a("claude-code")}),
		product("codex", map[string]any{"brew": a("codex")}),
		product("codex-lab", map[string]any{"brew": a("codex@lab")}),
	}
	b, err := Parse(marshal(t, m))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		kind, name, product string // empty product means no match
	}{
		{RowBrew, "claude-code@latest", "claude"},
		{RowBrew, "CODEX@Prerelease", "codex"},
		{RowBrew, "codex@1", "codex"},
		{RowBrew, "codex@lab", "codex-lab"},
		{RowBrew, "codex@1@2", "codex"},
		{RowBrew, "postgresql@14", ""},
		{RowBrew, "code@latest", ""},
		{RowBrew, "@latest", ""},
		{RowBrew, "@", ""},
		{RowNPM, "claude-code@latest", ""},
		{RowPackage, "codex@1", ""},
	}
	for _, tc := range tests {
		t.Run(tc.kind+" "+tc.name, func(t *testing.T) {
			got := ""
			if m, ok := b.Match(Row{Kind: tc.kind, Name: tc.name, Version: "2.1"}); ok {
				got = m.Product.ID
				if m.Version != "2.1" {
					t.Errorf("version %q, want the row's own", m.Version)
				}
			}
			if got != tc.product {
				t.Errorf("got %q, want %q", got, tc.product)
			}
		})
	}
}

func TestCandidates(t *testing.T) {
	b := matchBundle(t)
	c := b.candidates(Row{Kind: RowProcess, Name: "x", Path: "/shared/tool"})
	if len(c) != 2 || c[0].Product.ID != "early" || c[1].Product.ID != "late" {
		t.Fatalf("candidates %+v", c)
	}
	if c := b.candidates(Row{Kind: RowProcess, Name: "grok", Path: "/unknown/grok"}); len(c) != 0 {
		t.Errorf("shared name gave %d candidates", len(c))
	}
}

func TestNormalizePath(t *testing.T) {
	tests := []struct{ path, home, want string }{
		{`C:\Users\Alice\.local\bin\claude.exe`, `C:\Users\alice`, "~/.local/bin/claude.exe"},
		{"/home/al/x", "/home/alice", "/home/al/x"},
		{"/home/alice/x", "/home/alice/", "~/x"},
		{"/home/alice", "/home/alice", "~"},
		{"/home/alicex/y", "/home/alice", "/home/alicex/y"},
		{`D:\a\b`, "", "D:/a/b"},
	}
	for _, tc := range tests {
		if got := NormalizePath(tc.path, tc.home); got != tc.want {
			t.Errorf("NormalizePath(%q, %q) = %q, want %q", tc.path, tc.home, got, tc.want)
		}
	}
}

func TestMatchGrant(t *testing.T) {
	b := matchBundle(t)
	tests := []struct {
		name  string
		g     Grant
		agent string
		conf  int
		by    string
	}{
		{"client id other case", Grant{Provider: "Google", ClientID: "abc-123"}, "claude", 95, GrantByClientID},
		{"name extra spaces", Grant{Name: "  claude   CODE "}, "claude", 85, GrantByName},
		{"one word", Grant{Name: "My Cursor App"}, "cursor", 70, GrantByWord},
		{"shared word", Grant{Name: "shared thing"}, "", 0, ""},
		{"unknown provider falls to name", Grant{Provider: "nope", ClientID: "abc-123", Name: "Cursor"}, "cursor", 85, GrantByName},
		{"nothing", Grant{Name: "zzz"}, "", 0, ""},
		{"empty", Grant{}, "", 0, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := b.MatchGrant(tc.g)
			if tc.agent == "" {
				if ok {
					t.Fatalf("matched %q", m.Agent.ID)
				}
				return
			}
			if !ok || m.Agent.ID != tc.agent || m.Confidence != tc.conf || m.By != tc.by {
				t.Errorf("got %+v ok=%v", m, ok)
			}
		})
	}
}

func TestLookups(t *testing.T) {
	b := matchBundle(t)
	if p, ok := b.ProductByID("codex"); !ok || p.ID != "codex" {
		t.Error("ProductByID codex")
	}
	if _, ok := b.ProductByID("nope"); ok {
		t.Error("ProductByID nope")
	}
	if pa, ok := b.PersonalAgentForProduct("cursor"); !ok || pa.ID != "cursor" {
		t.Error("PersonalAgentForProduct cursor")
	}
	if _, ok := b.PersonalAgentForProduct("codex"); ok {
		t.Error("PersonalAgentForProduct codex")
	}
}

func TestFrameworkByPackage(t *testing.T) {
	b := matchBundle(t)
	for _, tc := range []struct{ eco, name string }{
		{"pypi", "LangChain-Core"}, {"pypi", "langchain.core"}, {"npm", "@langchain/core"}, {"maven", "DEV.lc:Core"},
	} {
		if f, ok := b.FrameworkByPackage(tc.eco, tc.name); !ok || f.ID != "langchain" {
			t.Errorf("%s %s: %v %v", tc.eco, tc.name, f, ok)
		}
	}
	if _, ok := b.FrameworkByPackage("go", "langchain"); ok {
		t.Error("go matched")
	}
	// Go module paths are compared as written: case is part of the path.
	if f, ok := b.FrameworkByPackage("go", "github.com/Example/OtherFW"); !ok || f.ID != "other-fw" {
		t.Errorf("go module as written: %v %v", f, ok)
	}
	if _, ok := b.FrameworkByPackage("go", "github.com/example/otherfw"); ok {
		t.Error("go module matched in another case")
	}
	if _, ok := b.FrameworkByPackage("pypi", "other"); ok {
		t.Error("unknown matched")
	}
}

func TestFrameworkByImport(t *testing.T) {
	b := matchBundle(t)
	if f, ok := b.FrameworkByImport("python", "from langchain import x"); !ok || f.ID != "langchain" {
		t.Error("langchain import")
	}
	if f, ok := b.FrameworkByImport("python", "import other_fw"); !ok || f.ID != "other-fw" {
		t.Error("other import")
	}
	if _, ok := b.FrameworkByImport("go", "import langchain"); ok {
		t.Error("wrong language matched")
	}
	long := strings.Repeat(" ", 5000) + "import other_fw"
	if _, ok := b.FrameworkByImport("python", long); ok {
		t.Error("read past 4096 bytes")
	}
	tail := "import other_fw" + strings.Repeat("x", 9985)
	if len(tail) != 10000 {
		t.Fatal("bad fixture")
	}
	if _, ok := b.FrameworkByImport("python", tail); !ok {
		t.Error("did not read the first 4096 bytes of a long line")
	}
}

func TestMatchAction(t *testing.T) {
	m := minimal()
	m["workflow_actions"] = []any{
		act("root", map[string]any{"actions": a("Acme/Agent")}),
		act("sub", map[string]any{"actions": a("acme/agent/review", "acme/tools/bots/fix"), "job": "agent"}),
	}
	b, err := Parse(marshal(t, m))
	if err != nil {
		t.Fatal(err)
	}
	for uses, want := range map[string][3]string{
		"acme/agent@v1":          {"root", "Acme/Agent", "v1"},
		"ACME/agent@main":        {"root", "Acme/Agent", "main"},
		"acme/agent":             {"root", "Acme/Agent", ""},
		" acme/agent@v1 ":        {"root", "Acme/Agent", "v1"},
		"acme/agent/@v1":         {"root", "Acme/Agent", "v1"},
		"acme\\agent@v1":         {"root", "Acme/Agent", "v1"},
		"acme/agent@feature/a":   {"root", "Acme/Agent", "feature/a"},
		"acme/agent/review@v1":   {"sub", "acme/agent/review", "v1"},
		"acme/agent/review/@v1":  {"sub", "acme/agent/review", "v1"},
		"acme/tools/bots/fix@v1": {"sub", "acme/tools/bots/fix", "v1"},
		"acme/agent/other@v1":    {},
		"acme/tools@v1":          {},
		"acme/tools/bots@v1":     {},
		"acme@v1":                {},
		"./acme/agent@v1":        {},
		"docker://acme/agent@v1": {},
		"https://acme/agent@v1":  {},
		"@v1":                    {},
		"":                       {},
	} {
		var got [3]string
		if m, ok := b.MatchAction(uses); ok {
			got = [3]string{m.Agent.ID, m.Action, m.Ref}
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", uses, got, want)
		}
	}
	if m, _ := b.MatchAction("acme/tools/bots/fix@v1"); m.Agent.Job != "agent" {
		t.Errorf("job %q, want agent", m.Agent.Job)
	}
}

func TestAIHostFor(t *testing.T) {
	b := matchBundle(t)
	for _, tc := range []struct {
		host, provider string
	}{
		{"API.Example.com", "ex"},
		{"api.example.com.", "ex"},
		{"eu.models.example.com", "exm"},
		{"a.eu.models.example.com", ""},
		{"models.example.com", ""},
		{"", ""},
	} {
		h, ok := b.AIHostFor(tc.host)
		if tc.provider == "" {
			if ok {
				t.Errorf("%q matched %q", tc.host, h.Provider)
			}
			continue
		}
		if !ok || h.Provider != tc.provider {
			t.Errorf("%q: %v %v", tc.host, h, ok)
		}
	}
}

func TestEnforcementProgramFor(t *testing.T) {
	b := matchBundle(t)
	for _, tc := range []struct {
		cmd string
		id  string
	}{
		{`"/opt/cupcake/bin/cupcake" eval`, "cupcake"},
		{`FOO=1 cupcake eval`, "cupcake"},
		{`C:\Tools\cupcake.exe eval`, "cupcake"},
		{`"C:\Program Files\x\cupcake.exe" eval`, "cupcake"},
		{`npx -y @scope/tool@1.2.0 check`, "scoped"},
		{`uvx cupcake@1.0`, "cupcake"},
		{`node /opt/kit-rules/hooks/pre.mjs`, "kit"},
		{`"C:\Program Files\nodejs\node.exe" "C:\Kit Tools\Kit-Rules\hooks\pre.mjs"`, "kit"},
		{`node --no-warnings /opt/kit-rules/hooks/pre.mjs --quiet`, "kit"},
		{`node kit-rules/hooks/pre.mjs`, "kit"},
		{`/opt/kit-rules/hooks/pre.mjs`, "kit"},
		{`node /opt/my-kit-rules/hooks/pre.mjs`, ""},
		{`node /opt/kit-rules/hooks/post.mjs`, ""},
		{`node wrap.mjs /opt/kit-rules/hooks/pre.mjs`, ""},
		{`cat /opt/kit-rules/hooks/pre.mjs`, ""},
		{`node`, ""},
		{`npx -y`, ""},
		{`echo hi`, ""},
		{``, ""},
		{`FOO=1`, ""},
		{`'unclosed cupcake`, ""},
	} {
		e, ok := b.EnforcementProgramFor(tc.cmd)
		if tc.id == "" {
			if ok {
				t.Errorf("%q matched %q", tc.cmd, e.ID)
			}
			continue
		}
		if !ok || e.ID != tc.id {
			t.Errorf("%q: %v %v", tc.cmd, e, ok)
		}
	}
}

func TestPolicyToolkits(t *testing.T) {
	m := minimal()
	addKit(m, toolkit(map[string]any{"calls": []any{
		toolkitCall(nil),
		toolkitCall(map[string]any{"effect": "decides", "pattern": `\bask\s*\(`}),
		toolkitCall(map[string]any{"effect": "logs", "pattern": `\bDRY_RUN\b`}),
	}}))
	b, err := Parse(marshal(t, m))
	if err != nil {
		t.Fatal(err)
	}
	kit, ok := b.ToolkitForFramework("kit")
	if !ok || kit.Mechanism != "agt" || len(kit.Policies) != 1 || len(kit.Clients) != 1 {
		t.Fatalf("the toolkit of kit: %+v %v", kit, ok)
	}
	if _, ok := b.ToolkitForFramework("claude"); ok {
		t.Error("a framework with no toolkit has one")
	}
	for line, want := range map[string]string{
		"safe = hold(tool)":                 "blocks",
		"if ask(tool):":                     "decides",
		"safe = hold(tool, mode=DRY_RUN)":   "blocks logs",
		"withhold(tool)":                    "",
		"hold = 1":                          "",
		strings.Repeat(" ", 5000) + "ask()": "",
	} {
		if got := strings.Join(kit.Effects("python", line), " "); got != want {
			t.Errorf("%.40q: effects %q, want %q", line, got, want)
		}
	}
	if got := kit.Effects("javascript", "hold(tool)"); len(got) != 0 {
		t.Errorf("another language: %v", got)
	}
	c, ok := kit.Client("claude")
	if !ok || c.Plugin != "kit-rules@kit-market" {
		t.Errorf("client claude: %+v %v", c, ok)
	}
	if _, ok := kit.Client("codex"); ok {
		t.Error("a client the toolkit does not list")
	}
}

func TestIsJunkDeviceValue(t *testing.T) {
	b := matchBundle(t)
	for v, want := range map[string]bool{"default STRING": true, " 0 ": true, "abc": false, "": false} {
		if got := b.IsJunkDeviceValue(v); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
	if b.KeyCap() != 20 {
		t.Errorf("KeyCap %d", b.KeyCap())
	}
}

func FuzzEnforcementProgramFor(f *testing.F) {
	for _, s := range []string{`"/opt/cupcake" eval`, `FOO=1 npx -y @s/t@1`, `'`, `"a b`, ``, `=`, `npx`} {
		f.Add(s)
	}
	raw, err := json.Marshal(minimal())
	if err != nil {
		f.Fatal(err)
	}
	b, err := Parse(raw)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b.EnforcementProgramFor(s)
	})
}

func TestFrameworkByID(t *testing.T) {
	b, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	f, ok := b.FrameworkByID("openai-agents")
	if !ok || len(f.Enforcement) != 1 || f.Enforcement[0] != "agt" {
		t.Fatalf("openai-agents: %+v %v", f, ok)
	}
	if _, ok := b.FrameworkByID("no-such"); ok {
		t.Error("FrameworkByID no-such")
	}
}
