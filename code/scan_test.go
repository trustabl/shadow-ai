package code

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var scanNow = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func fixtureFiles() map[string]string {
	return map[string]string{
		"src/agents/support.py":                    "from agents import Agent, Runner\n",
		"pyproject.toml":                           "[project]\nname = \"x\"\ndependencies = [\"openai-agents\"]\n",
		"node_modules/@openai/agents/package.json": `{"name":"@openai/agents"}`,
		".claude/settings.json":                    "{}",
		".claude/settings.local.json":              "{}",
		".claude/skills/deploy/SKILL.md":           "# deploy\n",
		".claude/agents/reviewer-sub.md":           "# reviewer\n",
		".mcp.json":                                `{"mcpServers":{"github":{}}}`,
		".cursor/mcp.json":                         `{"mcpServers":{"docs":{}}}`,
		".github/CODEOWNERS":                       "* @acme/platform\n/src/agents/ dana@corp.test\n",
		"public/.well-known/agent.json":            `{"name":"x"}`,
		"deploy/k8s.yaml":                          "image: ghcr.io/acme/agents@sha256:" + hexA + "\n",
		".bedrock_agentcore.yaml":                  "agent_arn: " + acArn + "\n",
		"package-lock.json":                        `{"x":"@sha256:` + hexB + `"}`,
		"agents/review.ts":                         "export const reviewer = {}\n",
		"src/agents/triage.py":                     "x = 1\n",
		"src/agents/odd_one.py":                    "x = 1\n",
		"src/tools.py":                             "def run_shell(): pass\n",
		"src/a.txt":                                "a\n",
	}
}

func scanFixture(t *testing.T) string {
	t.Helper()
	files := fixtureFiles()
	var dana, sam = map[string]string{}, map[string]string{}
	for k, v := range files {
		if k == "agents/review.ts" {
			sam[k] = v
		} else if k != "src/a.txt" {
			dana[k] = v
		}
	}
	return gitRepo(t, nil, "https://github.com/acme/agents.git", []testCommit{
		{"dana@corp.test", "2026-11-20T00:00:00Z", dana},
		{"dana@corp.test", "2026-11-21T00:00:00Z", map[string]string{"src/a.txt": "a\n"}},
		{"sam@corp.test", "2026-11-25T00:00:00Z", sam},
	})
}

func fixtureJSONPath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("testdata/analyzer/scan.json")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func scanOpts(t *testing.T, exe string, repos ...RepoInput) Options {
	return Options{Repos: repos, Bundle: embeddedBundle(t), AnalyzerPath: exe, Now: scanNow}
}

func readLog(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestScan_WithAnalyzer(t *testing.T) {
	repo := scanFixture(t)
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": fixtureJSONPath(t)})
	res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: repo, Local: true}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Repos) != 1 || res.AnalyzerVersion != "0.1.17" {
		t.Fatalf("result %+v", res)
	}
	r := res.Repos[0]
	if r.Name != "github.com/acme/agents" || r.Analyzer != AnalyzerOK || r.Candidate != nil || r.Finding == nil {
		t.Fatalf("repo %+v", r)
	}
	if len(r.Agents) != 5 {
		t.Fatalf("agents %d", len(r.Agents))
	}
	dana := OwnerClaim{Via: "codeowners", Person: "dana@corp.test", OwnerLooked: true}
	sam := OwnerClaim{Via: "committer", Person: "sam@corp.test", OwnerLooked: true}
	for _, a := range r.Agents {
		want := dana
		if a.Path == "agents/review.ts" {
			want = sam
		}
		if a.Owner != want {
			t.Errorf("%s owner %+v, want %+v", a.Path, a.Owner, want)
		}
	}
	if len(r.Setups) != 3 {
		t.Errorf("setups %d", len(r.Setups))
	}
	keys := strings.Join(r.LinkKeys, " ")
	if !strings.Contains(keys, "sha256:"+hexA) || !strings.Contains(keys, acArn) {
		t.Errorf("link keys %v", r.LinkKeys)
	}
	want := []string{GapAnalyzerFilesSkipped, GapAnalyzerRulesSkipped, GapAnalyzerRulesStale, GapSetupPartsNotRead}
	if !reflect.DeepEqual(r.Gaps, want) || !reflect.DeepEqual(res.Gaps, want) {
		t.Errorf("gaps %v / %v", r.Gaps, res.Gaps)
	}
}

func TestScan_NoAnalyze(t *testing.T) {
	repo := scanFixture(t)
	log := filepath.Join(t.TempDir(), "log")
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_LOG": log})
	o := scanOpts(t, exe, RepoInput{Path: repo, Local: true})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	want := &Candidate{Path: "pyproject.toml", Framework: "openai-agents", Language: "python",
		Owner: OwnerClaim{Via: "committer", Person: "dana@corp.test", OwnerLooked: true}}
	if r.Analyzer != AnalyzerSkipped || len(r.Agents) != 0 || len(r.Setups) != 0 || !reflect.DeepEqual(r.Candidate, want) {
		t.Fatalf("repo %+v cand %+v", r, r.Candidate)
	}
	if !reflect.DeepEqual(res.Gaps, []string{GapAnalyzerSkipped}) {
		t.Errorf("gaps %v", res.Gaps)
	}
	if l := readLog(t, log); len(l) != 0 {
		t.Errorf("analyzer called: %v", l)
	}
}

func TestScan_AnalyzerMissing(t *testing.T) {
	repo := scanFixture(t)
	t.Setenv("PATH", t.TempDir())
	o := scanOpts(t, "", RepoInput{Path: repo, Name: "github.com/acme/agents"})
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Analyzer != AnalyzerUnavailable || r.Candidate == nil || res.AnalyzerVersion != "" ||
		!reflect.DeepEqual(res.Gaps, []string{GapAnalyzerNotInstalled}) {
		t.Fatalf("%+v gaps %v", r, res.Gaps)
	}

	// Nothing but the tests is left for the Analyzer.
	tests := writeRepo(t, map[string]string{"testdata/desk.py": "from claude_agent_sdk import query\n"})
	res, err = Scan(context.Background(), scanOpts(t, "", RepoInput{Path: tests, Name: "github.com/acme/desk"}))
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Repos[0]; r.Analyzer != AnalyzerNotNeeded || r.Candidate != nil || !reflect.DeepEqual(res.Gaps, []string{GapTestsLeftOut}) {
		t.Fatalf("only tests: %+v gaps %v", r, res.Gaps)
	}
}

func TestScan_AnalyzerFailsInOneRepo(t *testing.T) {
	repo := scanFixture(t)
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_EXIT": "2", "CODE_FAKE_STDERR": "none cached locally"})
	res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: repo, Local: true}))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Analyzer != AnalyzerFailed || r.Candidate == nil || !reflect.DeepEqual(r.Gaps, []string{GapAnalyzerRulesNotCached}) {
		t.Fatalf("%+v", r)
	}
}

// An agent that the Analyzer passes over is not lost: a repo that uses an agent framework, or
// holds an A2A card, and in which it lists none is a candidate. What a coding agent or an MCP
// client reads there, and an MCP server, are no sign of an agent.
func TestScan_NoAgentListed(t *testing.T) {
	answer := filepath.Join(t.TempDir(), "scan.json")
	if err := os.WriteFile(answer, []byte(`{"agents":null,"tools":[{"name":"find","kind":"mcp_tool"}],"findings":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": answer})
	others := map[string]string{
		"a_server.py":           "from mcp.server.fastmcp import FastMCP\n",
		".claude/settings.json": "{}\n",
		".mcp.json":             `{"mcpServers":{"orders":{"command":"orders"}}}`,
	}
	const (
		query = "from claude_agent_sdk import query\n"
		card  = ".well-known/agent-card.json"
	)
	maybe := func(path string) *Candidate {
		return &Candidate{Path: path, Framework: "claude-agent-sdk", Language: "python"}
	}
	for name, tc := range map[string]struct {
		code map[string]string
		want *Candidate
	}{
		"with a framework": {map[string]string{"src/desk.py": query}, maybe("src/desk.py")},
		// The walk comes to desk/a.py first.
		"with two files that show it": {map[string]string{"desk/a.py": query, "desk-b.py": query}, maybe("desk-b.py")},
		"with a card":                 {map[string]string{"web/" + card: "{}", "Main.java": "class Main {}\n"}, &Candidate{Path: "web/" + card}},
		"with both":                   {map[string]string{card: "{}", "src/desk.py": query}, maybe("src/desk.py")},
		"with none":                   {map[string]string{"src/desk.py": "import json\n"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			files := maps.Clone(others)
			maps.Copy(files, tc.code)
			res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: writeRepo(t, files), Name: "github.com/acme/desk"}))
			if err != nil {
				t.Fatal(err)
			}
			r := res.Repos[0]
			if r.Candidate != nil {
				r.Candidate.Owner = OwnerClaim{}
			}
			if r.Analyzer != AnalyzerOK || len(r.Agents) != 0 || !reflect.DeepEqual(r.Candidate, tc.want) {
				t.Errorf("Analyzer %q, %d agents, candidate %+v, want %+v", r.Analyzer, len(r.Agents), r.Candidate, tc.want)
			}
		})
	}
}

// The sample agents of a repo's tests are not listed, and the report says how many there
// are. What only a test file shows does not make the repo one that may hold agents.
func TestScan_AgentsInTests(t *testing.T) {
	const agents = `{"agents":[
		{"sdk":"claude_agent_sdk","class":"ClaudeAgentOptions","name":"desk","language":"python","file_path":"src/desk.py","start_line":3,"end_line":9},
		{"sdk":"claude_agent_sdk","class":"ClaudeAgentOptions","name":"desk","language":"python","file_path":"src/tests/helpers.py","start_line":3,"end_line":9},
		{"sdk":"claude_agent_sdk","class":"ClaudeAgentOptions","name":"sample","language":"python","file_path":"testdata\\\\corpus\\\\agent.py","start_line":3,"end_line":9}]}`
	const query = "from claude_agent_sdk import query\n"
	desk := map[string]string{"src/desk.py": query, "testdata/corpus/agent.py": query}
	onlyTests := map[string]string{"testdata/corpus/agent.py": query, "e2e/.well-known/agent-card.json": "{}"}
	for name, tc := range map[string]struct {
		answer    string // of the Analyzer; empty: it does not run
		files     map[string]string
		agents    []string
		inTests   int
		candidate string
		gaps      []string
	}{
		"beside a real one": {agents, desk, []string{"src/desk.py"}, 2, "", []string{GapTestsLeftOut}},
		"the only ones":     {strings.Replace(agents, "src/desk.py", "tests/desk.py", 1), onlyTests, nil, 3, "", []string{GapTestsLeftOut}},
		// The Analyzer passes over the agent in src.
		"and a framework in the code": {strings.Replace(agents, "src/desk.py", "tests/desk.py", 1), desk, nil, 3, "src/desk.py", []string{GapTestsLeftOut}},
		"none listed":                 {`{"agents":null}`, onlyTests, nil, 0, "", []string{GapTestsLeftOut}},
		// Nothing but the tests is left for the Analyzer.
		"not analyzed":                  {"", onlyTests, nil, 0, "", []string{GapTestsLeftOut}},
		"not analyzed, with a real one": {"", desk, nil, 0, "src/desk.py", []string{GapAnalyzerSkipped}},
	} {
		t.Run(name, func(t *testing.T) {
			answer := filepath.Join(t.TempDir(), "scan.json")
			if err := os.WriteFile(answer, []byte(tc.answer), 0o600); err != nil {
				t.Fatal(err)
			}
			o := scanOpts(t, fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": answer}),
				RepoInput{Path: writeRepo(t, tc.files), Name: "github.com/acme/desk"})
			o.NoAnalyze = tc.answer == ""
			res, err := Scan(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			r := res.Repos[0]
			var agents []string
			for _, a := range r.Agents {
				agents = append(agents, a.Path)
			}
			candidate := ""
			if r.Candidate != nil {
				candidate = r.Candidate.Path
			}
			if !reflect.DeepEqual(agents, tc.agents) || r.InTests != tc.inTests || res.InTests() != tc.inTests || candidate != tc.candidate || !reflect.DeepEqual(res.Gaps, tc.gaps) {
				t.Errorf("agents %v, %d in tests, candidate %q, gaps %v; want %v, %d, %q, %v",
					agents, r.InTests, candidate, res.Gaps, tc.agents, tc.inTests, tc.candidate, tc.gaps)
			}
		})
	}
}

func TestInTests(t *testing.T) {
	for rel, want := range map[string]bool{
		"tests/desk.py": true, "src/Tests/a/desk.py": true, "pkg/testdata/x/agent.go": true, "web/__tests__/a.ts": true, "web/__mocks__/a.ts": true,
		"testing/a.py": true, "e2e/a.ts": true, "a/fixtures/b.py": true, "a/test/b.py": true,
		"src/test_desk.py": true, "src/desk_test.py": true, "desk_test.go": true, "conftest.py": true, "app/tests.py": true,
		"web/desk.test.ts": true, "web/desk.spec.tsx": true, "web/desk.test.mjs": true, "src/DeskTest.cs": true, "src/DeskTests.cs": true, "src/DeskTest.php": true,

		"src/desk.py": false, "test.py": false, "src/latest.py": false, "src/contest.py": false, "src/Latest.cs": false, "contests/a.py": false,
		"examples/desk.py": false, "demo/desk.py": false, "claude-settings-fixture/a.py": false, "test-utils/a.py": false, "spec/a.py": false,
		// A path that is not one inside the repo says nothing of the repo.
		"/home/dana/tests/repo/desk.py": false, "../tests/desk.py": false, "C:/tests/desk.py": false, "": false,
	} {
		if got := inTests(rel); got != want {
			t.Errorf("%q: %v, want %v", rel, got, want)
		}
	}
}

// The agent that a workflow starts says nothing of the agents in the code beside it.
func TestScan_OnlyAWorkflowAgentListed(t *testing.T) {
	answer := filepath.Join(t.TempDir(), "scan.json")
	if err := os.WriteFile(answer, []byte(`{"agents":null,"tools":null,"findings":null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_STDOUT_FILE": answer})
	repo := writeRepo(t, map[string]string{workflowPath: claudeWorkflow, "desk.py": "from claude_agent_sdk import query\n"})
	res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: repo, Name: "github.com/acme/desk"}))
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Repos[0]; len(r.Agents) != 1 || r.Candidate == nil || r.Candidate.Path != "desk.py" {
		t.Errorf("%d agents, candidate %+v, want the workflow's agent and desk.py", len(r.Agents), r.Candidate)
	}
}

func TestScan_NotACandidate(t *testing.T) {
	repo := writeRepo(t, map[string]string{"README.md": "hi\n"})
	log := filepath.Join(t.TempDir(), "log")
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_LOG": log})
	res, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: repo, Name: "github.com/acme/docs"}))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Analyzer != AnalyzerNotNeeded || r.Candidate != nil || len(r.Agents) != 0 {
		t.Fatalf("%+v", r)
	}
	if l := readLog(t, log); len(l) != 0 {
		t.Errorf("analyzer called: %v", l)
	}
}

func TestScan_LocatesTheAnalyzerOnce(t *testing.T) {
	a := scanFixture(t)
	b := scanFixture(t)
	log := filepath.Join(t.TempDir(), "log")
	exe := fakeAnalyzer(t, map[string]string{"CODE_FAKE_LOG": log, "CODE_FAKE_STDOUT_FILE": fixtureJSONPath(t)})
	if _, err := Scan(context.Background(), scanOpts(t, exe, RepoInput{Path: a, Local: true}, RepoInput{Path: b, Name: "github.com/acme/two"})); err != nil {
		t.Fatal(err)
	}
	var versions, scans int
	for _, l := range readLog(t, log) {
		switch {
		case strings.HasPrefix(l, "version|"):
			versions++
		case strings.HasPrefix(l, "scan|"):
			scans++
		}
	}
	if versions != 1 || scans != 2 {
		t.Errorf("versions %d scans %d", versions, scans)
	}
}

func TestScan_NoRemote(t *testing.T) {
	repo := gitRepo(t, fixtureFiles(), "", []testCommit{{"dana@corp.test", "2026-11-20T00:00:00Z", nil}})
	o := scanOpts(t, "", RepoInput{Path: repo, Local: true})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Name != "" || r.Finding == nil || !contains(r.Gaps, GapRepoNoRemote) {
		t.Fatalf("%+v", r)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestScan_NameGiven(t *testing.T) {
	repo := writeRepo(t, fixtureFiles())
	o := scanOpts(t, "", RepoInput{Path: repo, Name: "https://github.com/Acme/Agents.git"})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Name != "github.com/acme/agents" {
		t.Errorf("name %q", r.Name)
	}
	if r.Candidate == nil || r.Candidate.Owner != (OwnerClaim{OwnerLooked: true}) {
		t.Errorf("candidate %+v", r.Candidate)
	}
	if contains(r.Gaps, GapGitFailed) || contains(r.Gaps, GapRepoNoRemote) {
		t.Errorf("gaps %v", r.Gaps)
	}
}

func TestScan_PlainFolderIsNotAGitFailure(t *testing.T) {
	repo := writeRepo(t, map[string]string{"pyproject.toml": fixtureFiles()["pyproject.toml"]})
	for d := filepath.Dir(repo); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			t.Skip("a parent of the temp folder holds .git, so it is not a plain folder")
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	o := scanOpts(t, "", RepoInput{Path: repo, Local: true})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Name != "" || !contains(r.Gaps, GapRepoNoRemote) || contains(r.Gaps, GapGitFailed) || contains(r.Gaps, GapGitNotInstalled) {
		t.Errorf("gaps %v name %q", r.Gaps, r.Name)
	}
	if r.Candidate == nil || r.Candidate.Owner != (OwnerClaim{OwnerLooked: true}) {
		t.Errorf("candidate %+v", r.Candidate)
	}
}

func TestScan_OwnerNotLookedWhenGitIsMissing(t *testing.T) {
	files := fixtureFiles()
	files[".github/CODEOWNERS"] = "* @acme/platform\n"
	repo := gitRepo(t, files, "https://github.com/acme/agents.git", []testCommit{{"dana@corp.test", "2026-11-20T00:00:00Z", nil}})
	t.Setenv("PATH", t.TempDir())
	o := scanOpts(t, "", RepoInput{Path: repo, Local: true})
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if r.Candidate == nil || r.Candidate.Owner != (OwnerClaim{}) || !contains(r.Gaps, GapGitNotInstalled) {
		t.Fatalf("%+v gaps %v", r.Candidate, r.Gaps)
	}
}

func TestScan_Errors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := embeddedBundle(t)
	cases := map[string]Options{
		"nil bundle": {Repos: []RepoInput{{Path: dir}}},
		"no repos":   {Bundle: b},
		"missing":    {Bundle: b, Repos: []RepoInput{{Path: filepath.Join(dir, "nope")}}},
		"file":       {Bundle: b, Repos: []RepoInput{{Path: file}}},
	}
	for name, o := range cases {
		if _, err := Scan(context.Background(), o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, Options{Bundle: b, Repos: []RepoInput{{Path: dir}}}); err == nil {
		t.Error("cancelled: no error")
	}
}

func TestScan_SymlinkedRepoRoot(t *testing.T) {
	repo := writeRepo(t, map[string]string{"pyproject.toml": fixtureFiles()["pyproject.toml"]})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skip("symlinks are not available: " + err.Error())
	}
	scan := func(p string) *RepoResult {
		o := scanOpts(t, "", RepoInput{Path: p, Name: "github.com/acme/agents"})
		o.NoAnalyze = true
		res, err := Scan(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		return &res.Repos[0]
	}
	direct, viaLink := scan(repo), scan(link)
	if direct.Candidate == nil || !reflect.DeepEqual(direct.Candidate, viaLink.Candidate) {
		t.Fatalf("direct %+v, via link %+v", direct.Candidate, viaLink.Candidate)
	}
	if viaLink.Path != link {
		t.Errorf("Path %q, want the input path %q", viaLink.Path, link)
	}
}

func TestScan_RepoWithNoCommitsIsNotAGitFailure(t *testing.T) {
	repo := gitRepo(t, fixtureFiles(), "https://github.com/acme/agents.git", nil)
	o := scanOpts(t, "", RepoInput{Path: repo, Local: true})
	o.NoAnalyze = true
	res, err := Scan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	r := res.Repos[0]
	if contains(r.Gaps, GapGitFailed) || r.Candidate == nil || r.Candidate.Owner != (OwnerClaim{OwnerLooked: true}) {
		t.Fatalf("gaps %v candidate %+v", r.Gaps, r.Candidate)
	}
}

func TestOwnerLookup_BadPathDoesNotBreakGit(t *testing.T) {
	repo := gitRepo(t, nil, "", []testCommit{
		{"dana@corp.test", "2026-11-20T00:00:00Z", map[string]string{"a.py": "x = 1\n"}},
	})
	g := gaps{}
	git := gitOrSkip(t, repo)
	o := newOwnerLookup(context.Background(), Options{Now: scanNow, Limits: DefaultLimits()},
		RepoInput{Path: repo, Local: true}, repo, &Finding{}, git, true, true, g)
	for _, bad := range []string{"../a.py", "/etc/passwd", "x/../../a.py", `C:\a.py`} {
		if c := o.claim(bad); c != (OwnerClaim{}) {
			t.Errorf("%q: claim %+v", bad, c)
		}
	}
	if contains(g.list(), GapGitFailed) || o.broken {
		t.Fatalf("a bad path marked git as broken: %v", g.list())
	}
	want := OwnerClaim{Via: ViaCommitter, Person: "dana@corp.test", OwnerLooked: true}
	if c := o.claim("a.py"); c != want {
		t.Fatalf("claim %+v, want %+v", c, want)
	}
}

func TestOwnerLookup_CachesByPath(t *testing.T) {
	repo := gitRepo(t, nil, "", []testCommit{
		{"dana@corp.test", "2026-11-20T00:00:00Z", map[string]string{"a.py": "x = 1\n"}},
	})
	git := gitOrSkip(t, repo)
	o := newOwnerLookup(context.Background(), Options{Now: scanNow, Limits: DefaultLimits()},
		RepoInput{Path: repo, Local: true}, repo, &Finding{}, git, true, true, gaps{})
	for i := 0; i < 10; i++ {
		if c := o.claim("a.py"); c.Person != "dana@corp.test" {
			t.Fatalf("claim %+v", c)
		}
	}
	if o.lookups != 1 {
		t.Fatalf("%d lookups for one path", o.lookups)
	}
}
