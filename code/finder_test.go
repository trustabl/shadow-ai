package code

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/report"
)

const hexA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const hexB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const acArn = "arn:aws:bedrock-agentcore:us-east-1:123456789012:runtime/support_agent-AbCdE12345"

func TestFind_FixtureRepo(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"src/agents/support.py":                    "from agents import Agent, Runner\n",
		"pyproject.toml":                           "[project]\nname = \"x\"\ndependencies = [\"openai-agents\"]\n",
		"node_modules/@openai/agents/package.json": `{"name":"@openai/agents"}`,
		".claude/settings.json":                    "{}",
		".claude/settings.local.json":              "{}",
		".claude/skills/deploy/SKILL.md":           "# deploy\n",
		".claude/agents/reviewer-sub.md":           "# reviewer\n",
		".mcp.json":                                `{"mcpServers":{"github":{}}}`,
		".cursor/mcp.json":                         `{"mcpServers":{"docs":{}}}`,
		".github/CODEOWNERS":                       "* dana@corp.test\n",
		"public/.well-known/agent.json":            `{"name":"x"}`,
		"deploy/k8s.yaml":                          "image: ghcr.io/acme/agents@sha256:" + hexA + "\n",
		".bedrock_agentcore.yaml":                  "agent_arn: " + acArn + "\n",
		"package-lock.json":                        `{"x":"@sha256:` + hexB + `"}`,
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if want := []FrameworkHit{{"openai-agents", "agent_framework", "pyproject.toml", "python"}}; !reflect.DeepEqual(f.Frameworks, want) {
		t.Errorf("frameworks %+v", f.Frameworks)
	}
	wantMCP := []MCPConfigFile{
		{Path: ".cursor/mcp.json", Client: "cursor", Servers: []string{"docs"}, ServersRead: true},
		{Path: ".mcp.json", Client: "claude", Servers: []string{"github"}, ServersRead: true},
		{Path: ".mcp.json", Client: "github-copilot", Servers: []string{"github"}, ServersRead: true},
	}
	if !reflect.DeepEqual(f.MCPConfigs, wantMCP) {
		t.Errorf("mcp %+v", f.MCPConfigs)
	}
	wantSetups := []SetupFiles{
		{"claude", []string{".claude/agents/reviewer-sub.md", ".claude/settings.json", ".claude/settings.local.json", ".claude/skills/deploy/SKILL.md", ".mcp.json"}},
		{"cursor", []string{".cursor/mcp.json"}},
		{"github-copilot", []string{".mcp.json"}},
	}
	if !reflect.DeepEqual(f.Setups, wantSetups) {
		t.Errorf("setups %+v", f.Setups)
	}
	if !reflect.DeepEqual(f.A2ACards, []string{"public/.well-known/agent.json"}) {
		t.Errorf("a2a %v", f.A2ACards)
	}
	keys := strings.Join(f.LinkKeys, " ")
	if !strings.Contains(keys, "image:sha256:"+hexA) || !strings.Contains(keys, acArn) || strings.Contains(keys, hexB) {
		t.Errorf("keys %v", f.LinkKeys)
	}
	if f.CodeOwnersPath != ".github/CODEOWNERS" || f.SkippedDirs != 1 || !f.Candidate() {
		t.Errorf("owners=%q skipped=%d", f.CodeOwnersPath, f.SkippedDirs)
	}
	p, fw, lang := f.candidateFile()
	if p != "pyproject.toml" || fw != "openai-agents" || lang != "python" {
		t.Errorf("candidateFile %q %q %q", p, fw, lang)
	}
}

// Two entries read one file of one client, one for each layout the client
// takes. The repo has one config then, with the servers of both.
func TestFind_TwoLayoutsInOneFile(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"opencode.json": `{"mcp":{"timeout":{"catalog":5000},"servers":{"docs":{"type":"remote","url":"https://mcp.corp.test"},` +
			`"files":{"type":"local","command":["npx","@acme/files"]}}}}`,
		".opencode/opencode.jsonc": `{"mcp":{ // the older layout, and one server in the newer
			"tickets":{"type":"remote","url":"https://mcp.corp.test"},"servers":{"docs":{"type":"remote","url":"https://mcp.corp.test"}}}}`,
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	want := []MCPConfigFile{
		{Path: ".opencode/opencode.jsonc", Client: "opencode", Servers: []string{"docs", "tickets"}, ServersRead: true},
		{Path: "opencode.json", Client: "opencode", Servers: []string{"docs", "files"}, ServersRead: true},
	}
	if !reflect.DeepEqual(f.MCPConfigs, want) {
		t.Errorf("mcp %+v", f.MCPConfigs)
	}
	if len(f.Setups) != 1 || f.Setups[0].Client != "opencode" || len(f.Setups[0].Paths) != 2 {
		t.Errorf("setups %+v", f.Setups)
	}
}

// The files in a project where the makers of editor agents say the servers go.
func TestFind_ServerFilesOfEditorAgents(t *testing.T) {
	places := map[string]string{
		".amazonq/default.json":           "amazon-q",
		".amazonq/agents/default.json":    "amazon-q",
		".amazonq/mcp.json":               "amazon-q",
		".amazonq/cli-agents/review.json": "amazon-q",
		".continue/mcpServers/docs.yml":   "continue",
		".gitlab/duo/mcp.json":            "gitlab-duo",
		".junie/mcp/mcp.json":             "junie",
		".tabnine/mcp_servers.json":       "tabnine",
		".trae/mcp.json":                  "trae",
	}
	files := map[string]string{}
	for p := range places {
		files[p] = `{"mcpServers":{"docs":{"url":"https://mcp.corp.test"}}}`
	}
	f, err := find(context.Background(), writeRepo(t, files), embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range f.MCPConfigs {
		want := []string{"docs"}
		if m.Client == "continue" { // a YAML file counts, but its servers are not read
			want = nil
		}
		if m.ServersRead != (want != nil) || !reflect.DeepEqual(m.Servers, want) {
			t.Errorf("%+v", m)
		}
		got[m.Path] = m.Client
	}
	if !reflect.DeepEqual(got, places) || len(f.MCPConfigs) != len(places) {
		t.Errorf("mcp %+v", f.MCPConfigs)
	}
	if len(f.Setups) != 6 || !f.Candidate() {
		t.Errorf("setups %+v", f.Setups)
	}
}

func TestFind_NotACandidate(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"README.md":       "hi\n",
		"deploy/k8s.yaml": "image: ghcr.io/acme/agents@sha256:" + hexA + "\n",
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if f.Candidate() || !reflect.DeepEqual(f.LinkKeys, []string{"image:sha256:" + hexA}) {
		t.Fatalf("%+v", f)
	}
	if p, _, _ := f.candidateFile(); p != "" {
		t.Fatalf("candidateFile %q", p)
	}
}

func TestFind_CodeOwnersOrder(t *testing.T) {
	cases := []struct {
		files []string
		want  string
	}{
		{[]string{"CODEOWNERS", "docs/CODEOWNERS"}, "CODEOWNERS"},
		{[]string{"CODEOWNERS", "docs/CODEOWNERS", ".github/CODEOWNERS"}, ".github/CODEOWNERS"},
		{[]string{".gitlab/CODEOWNERS"}, ".gitlab/CODEOWNERS"},
	}
	for _, c := range cases {
		files := map[string]string{}
		for _, p := range c.files {
			files[p] = "* dana@corp.test\n"
		}
		f, err := find(context.Background(), writeRepo(t, files), embeddedBundle(t), DefaultLimits())
		if err != nil || f.CodeOwnersPath != c.want {
			t.Errorf("%v: got %q err %v", c.files, f.CodeOwnersPath, err)
		}
	}
}

func TestFind_LinkKeysCapped(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 70; i++ {
		fmt.Fprintf(&sb, "img%d: x@sha256:%064x\n", i, i+1)
	}
	root := writeRepo(t, map[string]string{"deploy/app.yaml": sb.String()})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.LinkKeys) != 30 || !reflect.DeepEqual(f.Gaps, []string{"skipped_cap"}) {
		t.Fatalf("keys=%d gaps=%v", len(f.LinkKeys), f.Gaps)
	}
}

func TestFind_NestedSetupIgnored(t *testing.T) {
	root := writeRepo(t, map[string]string{"packages/x/.claude/settings.json": "{}"})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil || len(f.Setups) != 0 || f.Candidate() {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestReadHead(t *testing.T) {
	root := writeRepo(t, map[string]string{"a.txt": "0123456789", "b.txt": "0123456789"})
	g := gaps{}
	r := newRepoFS(root, DefaultLimits(), g)
	data, ok := r.readHead("a.txt", 4)
	if !ok || string(data) != "0123" || len(g) != 0 {
		t.Fatalf("got %q %v %v", data, ok, g.list())
	}

	g = gaps{}
	lim := DefaultLimits()
	lim.MaxTotalBytes = 6
	r = newRepoFS(root, lim, g)
	if _, ok := r.readHead("a.txt", 4); !ok {
		t.Fatal("first head refused")
	}
	if _, ok := r.readHead("b.txt", 4); ok || !reflect.DeepEqual(g.list(), []string{"skipped_cap"}) {
		t.Fatalf("second head ok=%v gaps=%v", ok, g.list())
	}

	g = gaps{}
	r = newRepoFS(root, DefaultLimits(), g)
	if err := os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "l.txt")); err != nil {
		t.Skip("no symlinks")
	}
	if _, ok := r.readHead("l.txt", 4); ok || !reflect.DeepEqual(g.list(), []string{"skipped_special_file"}) {
		t.Fatalf("link ok=%v gaps=%v", ok, g.list())
	}
}

func TestFind_LargeSourceFileReadsItsHead(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"big.py": "import claude_agent_sdk\n" + strings.Repeat("# filler line of comments\n", 12000),
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Frameworks) != 1 || len(f.Gaps) != 0 {
		t.Fatalf("frameworks=%+v gaps=%v", f.Frameworks, f.Gaps)
	}
}

func TestFind_DockerfileGivesNoImageKey(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"deploy/Dockerfile": "FROM python@sha256:" + hexA + "\nCOPY --from=x@sha256:" + hexB + " /a /a\n# " + acArn + "\n",
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.LinkKeys, []string{acArn}) {
		t.Fatalf("keys %v", f.LinkKeys)
	}
}

func TestFind_ARNsDoNotPushImageKeysOut(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "arn:aws:bedrock:us-east-1:123456789012:agent/AGENT%05d\n", i)
	}
	fmt.Fprintf(&sb, "image: x@sha256:%064x\n", 1)
	root := writeRepo(t, map[string]string{"deploy/app.yaml": sb.String()})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	images, arns := 0, 0
	for _, k := range f.LinkKeys {
		if strings.HasPrefix(k, "image:") {
			images++
		} else {
			arns++
		}
	}
	if images != 1 || arns != 30 || !reflect.DeepEqual(f.Gaps, []string{"skipped_cap"}) || !sort.StringsAreSorted(f.LinkKeys) {
		t.Fatalf("images=%d arns=%d gaps=%v", images, arns, f.Gaps)
	}
}

// A run that keeps its report inside the repo must not read it on the next
// run: the report names images other sources saw, and the repo's agents would
// be linked to all of them. Its default folder is never entered, so a large
// report there adds no gap either, and a Discover report kept under any other
// folder gives no keys. A deploy file beside them still does.
func TestFind_ReadsNoDiscoverReport(t *testing.T) {
	const hexC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const hexD = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	report := `{"agents":[],"observations":[{"evidence":{"image":"ghcr.io/acme/bot@sha256:` + hexB + `"}}],` +
		`"schema_version":"2","tool":{"name":"trustabl-discover","version":"1.0.0"}}`
	root := writeRepo(t, map[string]string{
		"deploy/k8s.yaml":                       "image: ghcr.io/acme/agents@sha256:" + hexA + "\n",
		"ecs/task.json":                         `{"image":"ghcr.io/acme/worker@sha256:` + hexC + `","tool":{"name":"other"}}`,
		"trustabl-discover-report/report.json":  report + strings.Repeat(" ", 1<<20),
		"reports/2026-12-17/report.json":        report,
		"reports/2026-12-17/report.sarif":       report,
		"tools/trustabl-discover-settings.json": `{"note":"trustabl-discover","image":"x@sha256:` + hexD + `"}`,
	})
	f, err := find(context.Background(), root, embeddedBundle(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"image:sha256:" + hexA, "image:sha256:" + hexC, "image:sha256:" + hexD}
	if !reflect.DeepEqual(f.LinkKeys, want) {
		t.Errorf("keys %v, want %v", f.LinkKeys, want)
	}
	if len(f.Gaps) != 0 {
		t.Errorf("gaps %v, want none", f.Gaps)
	}
}

// The walker's skip list holds the report package's default folder, so the
// two names cannot drift apart.
func TestSkipDirs_HoldTheDefaultReportFolder(t *testing.T) {
	if !skipDirs[report.DefaultDir] {
		t.Fatalf("skipDirs does not hold %q", report.DefaultDir)
	}
}
