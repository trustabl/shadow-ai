package repos

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/signatures"
)

func TestManifestKind(t *testing.T) {
	cases := map[string]string{
		"package.json":              "npm",
		"svc/pyproject.toml":        "pypi",
		"Pipfile":                   "pypi",
		"requirements-dev.txt":      "pypi",
		"requirements/base.txt":     "pypi",
		"requirements-dev.in":       "pypi",
		"requirements/base.in":      "pypi",
		"setup.py":                  "pypi",
		"pkg/setup.cfg":             "pypi",
		"setup.md":                  "",
		"notes.in":                  "",
		"go.mod":                    "go",
		"pom.xml":                   "maven",
		"build.gradle":              "maven",
		"app/build.gradle.kts":      "maven",
		"gradle/libs.versions.toml": "maven",
		"App.csproj":                "nuget",
		"Directory.Packages.props":  "nuget",
		"packages.config":           "nuget",
		"README.md":                 "",
		"requirements.md":           "",
		"package.json.bak":          "",
	}
	for p, want := range cases {
		if got := manifestKind(p); got != want {
			t.Errorf("manifestKind(%q) = %q, want %q", p, got, want)
		}
	}
}

var pfNameCases = []struct {
	name string
	path string
	data string
	want []string
}{
	{"npm", "package.json", `{"dependencies":{"@openai/agents":"1"},"devDependencies":{"zod":"3"},"peerDependencies":{"a-peer":"1"},"optionalDependencies":{"an-opt":"1"}}`,
		[]string{"@openai/agents", "a-peer", "an-opt", "zod"}},
	{"npm fallback", "package.json", `{ "dependencies": { "@modelcontextprotocol/sdk": "1.0", }`,
		[]string{"@modelcontextprotocol/sdk", "dependencies"}},
	{"requirements", "requirements.txt", "# top\n\n-r other.txt\nhttps://x.corp.test/a.whl\nlangchain-core>=0.2 ; python_version>\"3.9\"\nrequests # http\n",
		[]string{"langchain-core", "requests"}},
	{"pyproject", "pyproject.toml", "[project]\ndependencies = [\"openai-agents>=0.1\", \"pydantic\"]\n[tool.poetry.dependencies]\ncrewai = \"^0.80\"\n",
		[]string{"crewai", "openai-agents", "pydantic"}},
	{"go.mod", "go.mod", "module acme/x\n\nrequire github.com/tmc/langchaingo v0.1.13\n\nrequire (\n\tgolang.org/x/net v0.1.0\n)\n",
		[]string{"github.com/tmc/langchaingo", "golang.org/x/net"}},
	{"pom", "pom.xml", `<project><dependencies><dependency><groupId>dev.langchain4j</groupId><artifactId>langchain4j</artifactId></dependency></dependencies></project>`,
		[]string{"dev.langchain4j:langchain4j"}},
	{"gradle", "build.gradle.kts", `implementation("dev.langchain4j:langchain4j:1.0.0")`,
		[]string{"dev.langchain4j:langchain4j"}},
	{"csproj", "App.csproj", `<Project><ItemGroup><PackageReference Include="Microsoft.Agents.AI" Version="1.0.0" /></ItemGroup></Project>`,
		[]string{"Microsoft.Agents.AI"}},
}

func TestManifestNames(t *testing.T) {
	for _, c := range pfNameCases {
		t.Run(c.name, func(t *testing.T) {
			got := manifestNames(c.path, []byte(c.data))
			for _, w := range c.want {
				found := false
				for _, g := range got {
					if g == w {
						found = true
					}
				}
				if !found {
					t.Errorf("manifestNames = %v, missing %q", got, w)
				}
			}
			seen := map[string]bool{}
			prev := ""
			for _, g := range got {
				if seen[g] || g < prev {
					t.Errorf("not sorted and distinct: %v", got)
				}
				seen[g], prev = true, g
			}
		})
	}
}

func TestManifestNames_MatchTheBundle(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	skip := map[string]bool{"pydantic": true, "zod": true, "crewai": true, "langchain-core": true}
	for _, c := range pfNameCases {
		eco := manifestKind(c.path)
		for _, n := range c.want {
			if skip[n] || n == "a-peer" || n == "an-opt" || n == "dependencies" || n == "requests" || n == "golang.org/x/net" {
				continue
			}
			if _, ok := b.FrameworkByPackage(eco, n); !ok {
				t.Errorf("%s %q is not in the bundle", eco, n)
			}
		}
	}
}

func TestMarkers_FromBundle(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	got := markers(b)
	set := map[string]bool{}
	for _, m := range got {
		set[m] = true
		if strings.HasPrefix(m, "/") || strings.HasPrefix(m, "~") || strings.HasPrefix(m, "%") {
			t.Errorf("marker %q is not repo relative", m)
		}
	}
	for _, w := range []string{".claude", ".codex", ".gemini", ".mcp.json", ".well-known/agent.json", ".well-known/agent-card.json", "agent-card.json", ".claude/agents/*.md", ".cursor/mcp.json", ".vscode/mcp.json", ".continue/mcpServers/*.yaml"} {
		if !set[w] {
			t.Errorf("marker %q missing", w)
		}
	}
	if len(markers(nil)) == 0 {
		t.Error("nil bundle gives no fixed markers")
	}
}

func TestHasMarker(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	marks := markers(b)
	cases := []struct {
		p   string
		hit bool
	}{
		{".mcp.json", true},
		{"services/bot/.claude/settings.json", true},
		{".vscode/settings.json", false},
		{".continue/mcpServers/db.yaml", true},
		{"node_modules/x/.claude/a.md", false},
		{"docs/agent-card.json", true},
	}
	for _, c := range cases {
		_, ok := hasMarker([]string{c.p}, marks)
		if ok != c.hit {
			t.Errorf("hasMarker(%q) = %v, want %v", c.p, ok, c.hit)
		}
	}
}

func TestPickManifests(t *testing.T) {
	got := pickManifests([]string{"a/b/package.json", "package.json", "node_modules/x/package.json", "z/go.mod"})
	want := []string{"package.json", "z/go.mod", "a/b/package.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pickManifests = %v, want %v", got, want)
	}
}

type pfReader struct {
	files map[string]string
	calls int
}

func (r *pfReader) read(_ context.Context, p string) ([]byte, error) {
	r.calls++
	if s, ok := r.files[p]; ok {
		return []byte(s), nil
	}
	return nil, &connector.APIError{Status: 404}
}

func TestPrefilter(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	fw, ok := b.FrameworkByPackage("pypi", "openai-agents")
	if !ok {
		t.Fatal("openai-agents missing from the bundle")
	}
	many := []string{}
	for i := 0; i < 11; i++ {
		many = append(many, fmt.Sprintf("m%d/package.json", i))
	}
	manyWorkflows := []string{}
	for i := 0; i < 11; i++ {
		manyWorkflows = append(manyWorkflows, fmt.Sprintf(".github/workflows/w%d.yml", i))
	}
	const wf = ".github/workflows/review.yml"
	uses := func(action string) map[string]string {
		return map[string]string{wf: "jobs:\n  a:\n    steps:\n      - uses: " + action + "\n", "requirements.txt": "requests\n"}
	}
	cases := []struct {
		name     string
		paths    []string
		complete bool
		files    map[string]string
		bundle   *signatures.Bundle
		want     verdict
		calls    int
	}{
		{"marker", []string{".mcp.json", "package.json"}, true, nil, b, verdict{true, "marker:.mcp.json"}, 0},
		{"cut", []string{"package.json"}, false, nil, b, verdict{true, "cut"}, 0},
		{"many", many, true, nil, b, verdict{true, "many"}, 0},
		{"framework", []string{"requirements.txt"}, true, map[string]string{"requirements.txt": "openai-agents>=0.1\n"}, b, verdict{true, "framework:" + fw.ID}, 1},
		{"setup.py", []string{"setup.py"}, true, map[string]string{"setup.py": "setup(install_requires=[\"openai-agents>=0.1\", \"requests\"])\n"}, b, verdict{true, "framework:" + fw.ID}, 1},
		{"setup.cfg", []string{"setup.cfg"}, true, map[string]string{"setup.cfg": "[options]\ninstall_requires =\n    openai-agents>=0.1\n    requests\n"}, b, verdict{true, "framework:" + fw.ID}, 1},
		{"requirements in", []string{"requirements-dev.in"}, true, map[string]string{"requirements-dev.in": "openai-agents>=0.1\n"}, b, verdict{true, "framework:" + fw.ID}, 1},
		{"plain", []string{"requirements.txt"}, true, map[string]string{"requirements.txt": "requests\n"}, b, verdict{false, "none"}, 1},
		{"unread", []string{"requirements.txt"}, true, nil, b, verdict{true, "unread"}, 1},
		{"nobundle", []string{"requirements.txt"}, true, nil, nil, verdict{true, "nobundle"}, 0},
		{"nobundle bundle marker", []string{".mcp.json"}, true, nil, nil, verdict{true, "nobundle"}, 0},
		{"nobundle cut", []string{"README.md"}, false, nil, nil, verdict{true, "nobundle"}, 0},
		{"nobundle fixed marker", []string{".claude/agents/a.md"}, true, nil, nil, verdict{true, "marker:.claude"}, 0},
		{"nothing", []string{"README.md"}, true, nil, b, verdict{false, "none"}, 0},
		{"workflow", []string{"README.md", wf}, true, uses("anthropics/claude-code-action@v1"), b, verdict{true, "workflow:claude-code-action"}, 1},
		{"workflow with quotes", []string{wf}, true, uses("'OpenAI/Codex-Action@v1'"), b, verdict{true, "workflow:codex-action"}, 1},
		{"workflow with a path", []string{wf}, true, uses("sst/opencode/github@latest"), b, verdict{true, "workflow:opencode-action"}, 1},
		{"workflow with empty parts", []string{wf}, true, uses("anthropics//claude-code-action/@v1"), b, verdict{true, "workflow:claude-code-action"}, 1},
		{"workflow with an escape", []string{wf}, true, uses(`"openai\/codex-action@v1"`), b, verdict{true, "workflow:codex-action"}, 1},
		{"workflow after a manifest", []string{wf, "requirements.txt"}, true, uses("openai/codex-action@v1"), b, verdict{true, "workflow:codex-action"}, 2},
		{"workflow with no agent", []string{wf}, true, uses("actions/checkout@v6"), b, verdict{false, "none"}, 1},
		{"workflow unread", []string{wf}, true, nil, b, verdict{true, "unread"}, 1},
		{"workflow in another folder", []string{"docs/" + wf, ".github/workflows/old/a.yml", ".github/workflows/a.md"}, true, nil, b, verdict{false, "none"}, 0},
		{"many workflows", manyWorkflows, true, nil, b, verdict{true, "many"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &pfReader{files: c.files}
			got, err := prefilter(context.Background(), c.paths, c.complete, r.read, c.bundle)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("verdict = %+v, want %+v", got, c.want)
			}
			if r.calls != c.calls {
				t.Errorf("read called %d times, want %d", r.calls, c.calls)
			}
		})
	}
}

func TestPrefilter_StopsOnFatal(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		err   error
		fatal bool
	}{
		{"budget", fmt.Errorf("x: %w", connector.ErrBudgetSpent), true},
		{"canceled", context.Canceled, true},
		{"refused", &connector.APIError{Status: 401}, true},
		{"forbidden", &connector.APIError{Status: 403}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			read := func(context.Context, string) ([]byte, error) { return nil, c.err }
			_, err := prefilter(context.Background(), []string{"package.json"}, true, read, b)
			if c.fatal {
				if err == nil || !errors.Is(err, c.err) && !fatal(err) {
					t.Errorf("err = %v, want the read error", err)
				}
			} else if err != nil {
				t.Errorf("err = %v, want nil", err)
			}
		})
	}
}
