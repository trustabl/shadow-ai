package code

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/signatures"
)

func TestImportLanguage(t *testing.T) {
	for rel, want := range map[string]string{
		"a.py": "python", "a.js": "javascript", "a.jsx": "javascript", "a.mjs": "javascript",
		"a.cjs": "javascript", "a.ts": "javascript", "a.tsx": "javascript", "a.mts": "javascript",
		"a.cts": "javascript", "a.go": "go", "a.java": "java", "a.kt": "java", "a.kts": "java",
		"a.cs": "csharp", "README.md": "", "Makefile": "",
	} {
		if got := importLanguage(rel); got != want {
			t.Errorf("%s: got %q want %q", rel, got, want)
		}
	}
}

func ids(fs []*signatures.Framework) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.ID)
	}
	return out
}

func TestScanImports(t *testing.T) {
	b := embeddedBundle(t)
	tests := []struct {
		name, lang, src string
		want            []string
	}{
		{"python", "python", "from claude_agent_sdk import query\n", []string{"claude-agent-sdk"}},
		{"python comment", "python", "# from claude_agent_sdk import query\n", nil},
		{"javascript", "javascript", `import { Agent } from "@openai/agents";` + "\n", []string{"openai-agents"}},
		{"javascript over lines", "javascript", "import {\n  CopilotClient,\n  approveAll,\n} from \"@microsoft/copilot-sdk\";\n", []string{"copilot-sdk"}},
		{"javascript export", "javascript", `export { Agent } from "@mastra/core/agent";` + "\n", []string{"mastra"}},
		{"javascript comment", "javascript", "// the list comes from \"agents\"\n", nil},
		{"go", "go", "\t\"github.com/mark3labs/mcp-go/server\"\n", []string{"mcp-go-mark3labs"}},
		{"java", "java", "import dev.langchain4j.service.AiServices;\n", []string{"langchain4j"}},
		{"kotlin", "java", "import ai.koog.agents.core.agent.AIAgent\n", []string{"koog"}},
		{"csharp", "csharp", "using Microsoft.SemanticKernel;\n", []string{"semantic-kernel"}},
		{"two twice", "python",
			"import crewai\nfrom claude_agent_sdk import query\nfrom crewai import Agent\nimport claude_agent_sdk\n", []string{"crewai", "claude-agent-sdk"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ids(scanImports([]byte(tc.src), tc.lang, b))
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestScanImports_LongLineIsCut(t *testing.T) {
	b := embeddedBundle(t)
	if got := scanImports([]byte(strings.Repeat("x", 2<<20)), "python", b); got != nil {
		t.Fatalf("got %v", got)
	}
	long := "import " + strings.Repeat("y", 2<<20) + "\nfrom claude_agent_sdk import query\n"
	if got := ids(scanImports([]byte(long), "python", b)); len(got) != 1 || got[0] != "claude-agent-sdk" {
		t.Fatalf("got %v", got)
	}
}
