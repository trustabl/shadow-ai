package code

import (
	"context"
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

// fixtureFinding is the setup list TestFind_FixtureRepo finds in its repo.
func fixtureFinding() *Finding {
	return &Finding{Setups: []SetupFiles{
		{"claude", []string{".claude/agents/reviewer-sub.md", ".claude/settings.json", ".claude/settings.local.json", ".claude/skills/deploy/SKILL.md", ".mcp.json"}},
		{"cursor", []string{".cursor/mcp.json"}},
		{"github-copilot", []string{".mcp.json"}},
	}}
}

func TestRepoSetups_Fixture(t *testing.T) {
	got := repoSetups(fixtureFinding(), loadFixture(t), embeddedBundle(t))
	if len(got) != 3 {
		t.Fatalf("setups: %+v", got)
	}
	cl := got[0]
	wantParts := []RepoPart{
		{Client: "claude", Path: ".claude/settings.json", Part: schema.Part{Type: "settings", Name: ".claude/settings.json", Scope: "project", Flags: []string{"shell_any"}},
			DefaultMode: "acceptedits", Rules: &RuleCounts{2, 0, 1}},
		{Client: "claude", Path: ".claude/settings.local.json", Part: schema.Part{Type: "settings", Name: ".claude/settings.local.json", Scope: "project", Flags: []string{"shell_any"}},
			DefaultMode: "bypasspermissions", Rules: &RuleCounts{1, 0, 0}},
		{Client: "claude", Path: ".claude/skills/deploy/SKILL.md", Part: schema.Part{Type: "skill", Name: "deploy", Scope: "project", Tools: []string{"Bash", "Read"}, Flags: []string{"shell_any"}}},
		{Client: "claude", Path: ".claude/agents/reviewer-sub.md", Part: schema.Part{Type: "subagent", Name: "reviewer-sub", Scope: "project", Tools: []string{"Bash", "Grep", "Read"}}, Model: "sonnet"},
	}
	if cl.Client != "claude" || !cl.PartsRead || !reflect.DeepEqual(cl.Parts, wantParts) {
		t.Errorf("claude: %+v", cl)
	}
	if cl.Findings != (schema.Findings{Low: 1, Critical: 1}) {
		t.Errorf("findings %+v", cl.Findings)
	}
	for _, s := range got[1:] {
		if len(s.Parts) != 0 || s.PartsRead || s.Findings != (schema.Findings{}) {
			t.Errorf("%s: %+v", s.Client, s)
		}
	}
	if got[1].Client != "cursor" || got[2].Client != "github-copilot" {
		t.Errorf("order: %s %s", got[1].Client, got[2].Client)
	}
}

func TestRepoSetups_BareBashDenyCancelsShellAny(t *testing.T) {
	a := loadFixture(t)
	for i := range a.Settings {
		if a.Settings[i].Path == ".claude/settings.local.json" {
			a.Settings[i].ShellDenyOrAsk = true
		}
	}
	cl := repoSetups(fixtureFinding(), a, embeddedBundle(t))[0]
	for _, p := range cl.Parts {
		has := len(p.Part.Flags) > 0
		if p.Part.Type == "settings" && has {
			t.Errorf("settings %s kept shell_any", p.Path)
		}
		if p.Part.Type == "skill" && !has {
			t.Errorf("skill lost shell_any")
		}
	}
}

func TestRepoSetups_NoAnalysisNoParts(t *testing.T) {
	got := repoSetups(fixtureFinding(), nil, embeddedBundle(t))
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	for _, s := range got {
		if len(s.Parts) != 0 || s.PartsRead || len(s.Files) == 0 {
			t.Errorf("%s: %+v", s.Client, s)
		}
	}
}

func TestRepoSetups_CodexHasNoParts(t *testing.T) {
	f := &Finding{Setups: []SetupFiles{{"codex", []string{".codex/config.toml"}}}}
	got := repoSetups(f, loadFixture(t), embeddedBundle(t))
	if len(got) != 1 || got[0].Client != "codex" || len(got[0].Parts) != 0 || got[0].PartsRead {
		t.Fatalf("%+v", got)
	}
}

// What a repo sets up is known without the Analyzer: how many files of each kind, and the MCP
// servers by name. A name that is an address gives its host. The list stays open when a file
// cannot be read, or when a name is a path, which is not shown.
func TestFinding_SeenSetups(t *testing.T) {
	b := embeddedBundle(t)
	f, err := find(context.Background(), writeRepo(t, map[string]string{
		".claude/settings.json":          `{}`,
		".claude/settings.local.json":    `{}`,
		".claude/skills/deploy/SKILL.md": "PLANTED",
		".codex/config.toml":             "[mcp_servers.docs]\ncommand = \"PLANTED\"\n",
		".cursor/mcp.json":               `{"mcpServers": {`,
		".mcp.json":                      `{"mcpServers":{"linear":{},"https://ci:PLANTED@mcp.corp.test/sse":{}}}`,
		".vscode/mcp.json":               `{"servers":{"/home/dana/bin/server":{},"linear":{}}}`,
	}), b, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	want := []SeenSetup{
		{Client: "claude", Files: map[string]int{"settings": 2, "skill": 1}, Servers: []string{"linear", "mcp.corp.test"}},
		{Client: "codex", Files: map[string]int{"settings": 1}, Servers: []string{"docs"}},
		{Client: "cursor", Files: map[string]int{}, Unread: true},
		{Client: "github-copilot", Files: map[string]int{}, Servers: []string{"linear", "mcp.corp.test"}, Unread: true},
	}
	if got := f.SeenSetups(b); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}
