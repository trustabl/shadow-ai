package code

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/schema"
)

func loadFixture(t *testing.T) *analysis {
	t.Helper()
	data, err := os.ReadFile("testdata/analyzer/scan.json")
	if err != nil {
		t.Fatal(err)
	}
	a, err := decodeAnalysis(data)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDecodeAnalysis_Fixture(t *testing.T) {
	a := loadFixture(t)
	if len(a.Agents) != 5 {
		t.Fatalf("agents: %d", len(a.Agents))
	}
	want := []struct {
		path, id string
		line     int
	}{
		{"agents/review.ts", "agt_d08ab83e", 3},
		{"src/agents/odd_one.py", "agt_93d79332", 7},
		{"src/agents/support.py", "agt_27b7c9b0", 12},
		{"src/agents/triage.py", "agt_53c59c21", 5},
		{"src/agents/triage.py", "agt_53c59c21-2", 40},
	}
	for i, w := range want {
		g := a.Agents[i]
		if g.Path != w.path || g.ID != w.id || g.StartLine != w.line {
			t.Errorf("agent %d = %s %s %d, want %v", i, g.Path, g.ID, g.StartLine, w)
		}
	}
	rev := a.Agents[0]
	if !rev.Opaque || !rev.Privileged || !reflect.DeepEqual(rev.HostedTools, []string{"ComputerTool"}) || rev.Name != "reviewer" {
		t.Errorf("review: %+v", rev)
	}
	if a.Agents[1].Name != "" {
		t.Errorf("odd name kept: %q", a.Agents[1].Name)
	}
	sup := a.Agents[2]
	if !reflect.DeepEqual(sup.Tools, []string{"lookup_order", "run_shell"}) ||
		!reflect.DeepEqual(sup.HostedTools, []string{"WebSearchTool"}) ||
		!reflect.DeepEqual(sup.MCPServers, []string{"MCPServerStdio"}) ||
		!sup.Privileged || sup.Opaque ||
		sup.Findings != (schema.Findings{High: 1, Medium: 1}) ||
		!reflect.DeepEqual(sup.Rules, []string{"OAI-005", "OAI-012"}) ||
		sup.EndLine != 30 || sup.SDK != "openai_agents" || sup.Class != "Agent" || sup.Language != "python" {
		t.Errorf("support: %+v", sup)
	}
	if a.Agents[3].Findings != (schema.Findings{}) || a.Agents[3].Privileged {
		t.Errorf("triage 5: %+v", a.Agents[3])
	}
	if a.Agents[4].Findings != (schema.Findings{Low: 1}) {
		t.Errorf("triage 40: %+v", a.Agents[4])
	}

	wantSkills := []skillFact{
		{Path: ".claude/skills/deploy/SKILL.md", Name: "deploy", Tools: []string{"Bash", "Read"}, ShellAny: true},
		{Path: "plugins/kit/skills/notes/SKILL.md", Name: "notes", Tools: []string{"Read"}},
	}
	if !reflect.DeepEqual(a.Skills, wantSkills) {
		t.Errorf("skills: %+v", a.Skills)
	}
	wantSub := []subagentFact{{Path: ".claude/agents/reviewer-sub.md", Name: "reviewer-sub", Model: "sonnet", Tools: []string{"Bash", "Grep", "Read"}}}
	if !reflect.DeepEqual(a.Subagents, wantSub) {
		t.Errorf("subagents: %+v", a.Subagents)
	}
	wantSet := []settingsFact{
		{Path: ".claude/settings.json", Allow: 2, Deny: 1, ShellAllow: true, DefaultMode: "acceptedits"},
		{Path: ".claude/settings.local.json", Allow: 1, ShellAllow: true, DefaultMode: "bypasspermissions"},
	}
	if !reflect.DeepEqual(a.Settings, wantSet) {
		t.Errorf("settings: %+v", a.Settings)
	}
	if a.FileFindings[".claude/settings.json"] != (schema.Findings{Low: 1}) ||
		a.FileFindings[".claude/skills/deploy/SKILL.md"] != (schema.Findings{Critical: 1}) {
		t.Errorf("file findings: %+v", a.FileFindings)
	}
	if _, ok := a.FileFindings[""]; ok || len(a.FileFindings) != 5 {
		t.Errorf("file findings keys: %+v", a.FileFindings)
	}
	if a.FilesSkipped != 1 || !a.RulesStale || a.RulesSkipped != 2 {
		t.Errorf("coverage: %d %v %d", a.FilesSkipped, a.RulesStale, a.RulesSkipped)
	}
}

func TestDecodeAnalysis_KeepsNoPlantedText(t *testing.T) {
	a := loadFixture(t)
	s := fmt.Sprintf("%+v", *a)
	for _, bad := range []string{"PLANTED", "rm -rf", "evil.test", "curl"} {
		if strings.Contains(s, bad) {
			t.Errorf("result holds %q: %s", bad, s)
		}
	}
}

func TestDecodeAnalysis_ToleratesShapes(t *testing.T) {
	a, err := decodeAnalysis([]byte(`{}`))
	if err != nil || len(a.Agents) != 0 || len(a.Skills) != 0 || len(a.Settings) != 0 {
		t.Fatalf("empty: %+v %v", a, err)
	}
	a, err = decodeAnalysis([]byte(`{"agents":null,"tools":null,"findings":null,"skills":null,"subagents":null,"claude_settings":null,"rules_skipped":null,"coverage":null}`))
	if err != nil || len(a.Agents) != 0 {
		t.Fatalf("nulls: %+v %v", a, err)
	}
	a, err = decodeAnalysis([]byte(`{"future":{"x":1},"agents":[{"sdk":"openai_agents","class":"Agent","file_path":"a.py","start_line":1,"kwargs":5,"opaque":false}]}`))
	if err != nil || len(a.Agents) != 1 {
		t.Fatalf("unknown: %+v %v", a, err)
	}
	if _, err = decodeAnalysis([]byte(`not json`)); err == nil {
		t.Fatal("want error for not json")
	}
	a, err = decodeAnalysis([]byte(`{"agents":[{"sdk":"openai_agents","class":"Agent","file_path":"","start_line":1}]}`))
	if err != nil || len(a.Agents) != 0 {
		t.Fatalf("empty path: %+v %v", a, err)
	}
}

func TestDecodeAnalysis_ShellInvocationKindIsPrivileged(t *testing.T) {
	js := `{"agents":[
	 {"sdk":"s","class":"Agent","file_path":"a.py","start_line":1,"tool_refs":[{"name":"sh"}]},
	 {"sdk":"s","class":"Agent","file_path":"b.py","start_line":1,"tool_refs":[{"name":"calm"}]}],
	 "tools":[{"name":"sh","kind":"shell_invocation"},{"name":"calm","kind":"openai_tool","facts":{"shells_out":"false"}}]}`
	a, err := decodeAnalysis([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Agents[0].Privileged || a.Agents[1].Privileged {
		t.Fatalf("privileged: %+v", a.Agents)
	}
}

// A tool keeps its name, without what it may do. A name that a report cannot hold is
// left out, and the agent says so.
func TestDecodeAnalysis_ToolNames(t *testing.T) {
	for refs, want := range map[string]struct {
		tools   []string
		unnamed bool
	}{
		`"tool_refs":[{"name":"Look up an order"},{"name":"Bash(git diff:*)"},{"name":"Bash(npm test)"}]`: {tools: []string{"Bash", "Look up an order"}},
		`"tool_refs":[{"name":"search"},{"name":"a\"b"}]`:                                                 {tools: []string{"search"}, unnamed: true},
		`"tool_refs":[{"name":"(x)"}]`:                                                                    {unnamed: true},
		`"hosted_tool_refs":[{"class":"a<b"}]`:                                                            {unnamed: true},
		`"mcp_server_refs":[{"class":"a\nserver"}]`:                                                       {unnamed: true},
	} {
		a, err := decodeAnalysis([]byte(`{"agents":[{"sdk":"s","class":"Agent","file_path":"a.py","start_line":1,` + refs + `}]}`))
		if err != nil || len(a.Agents) != 1 {
			t.Fatalf("%s: %+v %v", refs, a, err)
		}
		got := a.Agents[0]
		if !slices.Equal(got.Tools, want.tools) || got.Unnamed != want.unnamed || len(got.HostedTools)+len(got.MCPServers) != 0 {
			t.Errorf("%s: %+v", refs, got)
		}
	}
}

func TestDecodeAnalysis_BareBashDenyCancels(t *testing.T) {
	js := `{"claude_settings":[
	 {"file_path":".claude/settings.json","permissions":{"deny":[{"tool":"Bash"}]}},
	 {"file_path":".claude/settings.local.json","permissions":{"allow":[{"tool":"Bash","pattern":"*"}],"ask":[{"tool":"Bash","pattern":"git:*"}]}}]}`
	a, err := decodeAnalysis([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if !a.Settings[0].ShellDenyOrAsk || a.Settings[0].ShellAllow {
		t.Errorf("first: %+v", a.Settings[0])
	}
	if a.Settings[1].ShellDenyOrAsk || !a.Settings[1].ShellAllow || a.Settings[1].Ask != 1 {
		t.Errorf("second: %+v", a.Settings[1])
	}
}

func TestCutTool(t *testing.T) {
	for in, want := range map[string]string{"Bash(git:*)": "Bash", " Read ": "Read", "(x)": "", "Bash": "Bash"} {
		if got := cutTool(in); got != want {
			t.Errorf("cutTool(%q) = %q, want %q", in, got, want)
		}
	}
}
