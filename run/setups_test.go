package run

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/trustabl/shadow-ai/code"
	"github.com/trustabl/shadow-ai/report"
)

// setUp is a repo that holds files alone.
func setUp(t *testing.T, name string, files map[string]string) code.RepoInput {
	t.Helper()
	dir := t.TempDir()
	for file, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return code.RepoInput{Path: dir, Name: name}
}

// A run knows what a repo sets up without the Analyzer, though its report cannot hold it.
func TestDiscover_SetupsWithoutTheAnalyzer(t *testing.T) {
	o := options(t)
	o.NoAnalyze = true
	o.Repos = []code.RepoInput{setUp(t, "github.com/acme/shop", map[string]string{".cursor/mcp.json": `{"mcpServers":{"docs":{}}}`})}
	res, err := Discover(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := []report.PageSetup{{Repo: "github.com/acme/shop", Client: "cursor", Files: map[string]int{}, Servers: []string{"docs"}}}
	if len(res.Report.Setups) != 0 || !reflect.DeepEqual(res.Setups, want) {
		t.Errorf("in the report %+v, in the run %+v", res.Report.Setups, res.Setups)
	}
}

// One repo that was read twice, here and at its provider, has one setup for a client, with
// what either of them saw. One whose name is not known is left out, as it is from the report,
// and counted when it sets one up.
func TestSetupsSeen(t *testing.T) {
	b := embeddedBundle(t)
	scan := func(repos ...code.RepoInput) *code.Result {
		t.Helper()
		res, err := code.Scan(context.Background(), code.Options{Repos: repos, Bundle: b, NoAnalyze: true})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	skill := map[string]string{".claude/skills/a/SKILL.md": "x", ".claude/skills/b/SKILL.md": "x", ".cursor/mcp.json": `{"mcpServers":{"docs":{}}}`}
	here := scan(setUp(t, "github.com/acme/shop", skill), setUp(t, "", skill), setUp(t, "", map[string]string{"README.md": "x"}))
	delete(skill, ".claude/skills/b/SKILL.md")
	skill[".cursor/mcp.json"], skill[".claude/settings.json"] = `{"mcpServers":{"crm":{},"/srv/tool.js":{}}}`, `{}`
	there := scan(setUp(t, "github.com/acme/shop", skill))
	other := scan(setUp(t, "github.com/acme/desk", map[string]string{".codex/config.toml": ""}))

	want := []report.PageSetup{
		{Repo: "github.com/acme/desk", Client: "codex", Files: map[string]int{"settings": 1}},
		{Repo: "github.com/acme/shop", Client: "claude", Files: map[string]int{"settings": 1, "skill": 2}},
		{Repo: "github.com/acme/shop", Client: "cursor", Files: map[string]int{}, Servers: []string{"crm", "docs"}, Unread: true},
	}
	if got, noName := setupsSeen([]*code.Result{nil, here, there, other}, b); !reflect.DeepEqual(got, want) || noName != 1 {
		t.Errorf("got  %+v\nwant %+v, %d of no name", got, want, noName)
	}
}
