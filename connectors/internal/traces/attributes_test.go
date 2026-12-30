package traces

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
)

// Each case is a span as its instrumentation writes it, cut to the attributes
// that matter here, and what it says.
func TestRead_EachFamily(t *testing.T) {
	uses := func(tool, server, model, data string) [useKinds]string {
		return [useKinds]string{useTool: tool, useServer: server, useModel: model, useData: data}
	}
	const arn = "arn:aws:bedrock:us-east-1:111122223333:agent/ABCDEFGHIJ"
	for _, c := range []struct {
		name string
		kind int
		in   attrs
		want said
	}{
		{"GenAI: an agent's run", 1, attrs{"gen_ai.operation.name": "invoke_agent", "gen_ai.provider.name": "openai", "gen_ai.agent.name": "Support", "gen_ai.agent.id": "asst_123", "gen_ai.request.model": "gpt-5"},
			said{known: true, agent: "Support", run: true, uses: uses("", "", "gpt-5", "")}},
		{"GenAI: an agent with an ARN", 3, attrs{"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "Support", "gen_ai.agent.id": arn},
			said{known: true, agent: "Support", arn: arn, run: true, called: true}},
		{"GenAI: a run with no name", 1, attrs{"gen_ai.operation.name": "invoke_agent"},
			said{known: true, run: true}},
		{"GenAI: a tool call", 1, attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "refund", "gen_ai.tool.type": "function"},
			said{known: true, uses: uses("refund", "", "", "")}},
		{"GenAI: a chat, by the model asked for", 3, attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": "gpt-5", "gen_ai.response.model": "gpt-5-2026-08-07", "server.address": "api.openai.com", "server.port": 443},
			said{known: true, uses: uses("", "", "gpt-5", "")}},
		{"GenAI: the older name of the provider", 3, attrs{"gen_ai.system": "anthropic", "gen_ai.response.model": "claude-opus-4-1"},
			said{known: true, uses: uses("", "", "claude-opus-4-1", "")}},
		{"GenAI: a retrieval", 3, attrs{"gen_ai.operation.name": "retrieval", "gen_ai.data_source.id": "H7STPQYOND"},
			said{known: true, uses: uses("", "", "", "H7STPQYOND")}},
		{"GenAI: a Bedrock knowledge base", 3, attrs{"aws.bedrock.knowledge_base.id": "XFWUPB9PAW"},
			said{known: true, uses: uses("", "", "", "XFWUPB9PAW")}},

		{"MCP: a call to a server", 3, attrs{"mcp.method.name": "tools/call", "gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "create_issue", "server.address": "MCP.corp.test", "server.port": 443},
			said{known: true, uses: uses("create_issue", "mcp.corp.test", "", "")}},
		{"MCP: a server on a port of its own", 3, attrs{"mcp.method.name": "tools/list", "server.address": "mcp.corp.test", "server.port": 8443},
			said{known: true, uses: uses("", "mcp.corp.test:8443", "", "")}},
		{"MCP: a port that is none", 3, attrs{"mcp.method.name": "tools/list", "server.address": "mcp.corp.test", "server.port": "customer-jane-doe"},
			said{known: true, uses: uses("", "mcp.corp.test", "", "")}},
		{"MCP: a server on the same machine", 3, attrs{"mcp.method.name": "tools/call", "gen_ai.tool.name": "read_file"},
			said{known: true, uses: uses("read_file", "", "", "")}},
		{"MCP: the server's own span", 2, attrs{"mcp.method.name": "tools/call", "gen_ai.tool.name": "create_issue", "server.address": "0.0.0.0"},
			said{known: true, served: true, uses: uses("create_issue", "", "", "")}},
		{"MCP: an address that is none", 3, attrs{"mcp.method.name": "tools/call", "server.address": "https://user:pw@mcp.corp.test/path?key=1"},
			said{known: true, uses: uses("", unusable, "", "")}},
		{"Microsoft Agent Framework names the server", 3, attrs{"mcp.method.name": "tools/call", "gen_ai.tool.name": "search", "microsoft.tool.server.name": "GitHub", "server.address": "mcp.corp.test"},
			said{known: true, uses: uses("search", "GitHub", "", "")}},
		{"Google ADK names the server", 1, attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "search", "gcp.mcp.server.destination.id": "maps"},
			said{known: true, uses: uses("search", "maps", "", "")}},
		{"Claude Code names the server", 1, attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "lookup", "tool_name": "mcp__orders__lookup", "anthropic.mcp.server.name": "orders"},
			said{known: true, uses: uses("lookup", "orders", "", "")}},
		{"Copilot in VS Code names the server", 1, attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "mcp_github_search", "github.copilot.tool.parameters.mcp_server_name": "github"},
			said{known: true, uses: uses("mcp_github_search", "github", "", "")}},
		{"OpenClaw names the server", 3, attrs{"mcp.method.name": "tools/call", "gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "search", "openclaw.mcp.server": "Team notes"},
			said{known: true, uses: uses("search", "Team notes", "", "")}},
		{"OpenClaw leaves the server's name out", 3, attrs{"mcp.method.name": "tools/call", "gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "search", "openclaw.mcp.server": "_OTHER"},
			said{known: true, uses: uses("search", "", "", "")}},
		{"Google ADK: several calls in one span", 1, attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "(merged tools)"},
			said{known: true}},

		{"OpenInference: an agent by agent.name", 1, attrs{"openinference.span.kind": "AGENT", "agent.name": "Research", "graph.node.id": "9f8e7d6c5b4a3928", "graph.node.name": "node"},
			said{known: true, agent: "Research", run: true}},
		{"OpenInference: an agent by its node's id", 1, attrs{"openinference.span.kind": "AGENT", "graph.node.id": "Triage agent"},
			said{known: true, agent: "Triage agent", run: true}},
		{"OpenInference: a node id made up for the run", 1, attrs{"openinference.span.kind": "AGENT", "graph.node.id": "9f8e7d6c5b4a3928"},
			said{known: true, run: true}},
		{"OpenInference: a UUID with a word before it", 1, attrs{"openinference.span.kind": "AGENT", "graph.node.id": "agent_1b4e28ba-2fa1-41d2-883f-0016d3cca427"},
			said{known: true, run: true}},
		{"OpenInference: an agent with no name", 1, attrs{"openinference.span.kind": "AGENT"},
			said{known: true, run: true}},
		{"OpenInference: a tool", 1, attrs{"openinference.span.kind": "TOOL", "tool.name": "search"},
			said{known: true, uses: uses("search", "", "", "")}},
		{"OpenInference: a model", 1, attrs{"openinference.span.kind": "LLM", "llm.model_name": "gpt-5", "llm.provider": "openai"},
			said{known: true, uses: uses("", "", "gpt-5", "")}},
		{"OpenInference: an embedding", 1, attrs{"openinference.span.kind": "EMBEDDING", "embedding.model_name": "embed-3"},
			said{known: true, uses: uses("", "", "embed-3", "")}},
		{"OpenInference: a node that is no agent", 1, attrs{"openinference.span.kind": "CHAIN", "graph.node.id": "plan", "agent.name": "x"},
			said{known: true}},

		{"OpenLLMetry: an agent", 1, attrs{"traceloop.span.kind": "agent", "traceloop.entity.name": "Planner", "traceloop.workflow.name": "trip"},
			said{known: true, agent: "Planner", run: true}},
		{"OpenLLMetry: a tool", 1, attrs{"traceloop.span.kind": "tool", "traceloop.entity.name": "book"},
			said{known: true, uses: uses("book", "", "", "")}},
		{"OpenLLMetry: a workflow is no agent", 1, attrs{"traceloop.span.kind": "workflow", "traceloop.entity.name": "trip"},
			said{known: true}},

		{"Vercel AI SDK: a call with a function's name", 1, attrs{"ai.operationId": "ai.generateText", "ai.telemetry.functionId": "concierge", "ai.model.id": "gpt-5", "ai.model.provider": "openai.chat"},
			said{known: true, agent: "concierge", uses: uses("", "", "gpt-5", "")}},
		{"Vercel AI SDK: a tool", 1, attrs{"ai.operationId": "ai.toolCall", "ai.toolCall.name": "weather"},
			said{known: true, uses: uses("weather", "", "", "")}},

		{"a web request", 3, attrs{"http.request.method": "GET", "server.address": "api.corp.test", "url.full": "https://api.corp.test/a?b=c"},
			said{}},
		{"names that only mean something next to a family's", 1, attrs{"tool.name": "drill", "agent.name": "007", "graph.node.id": "x", "server.address": "h.corp.test"},
			said{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got said
			spans := decode(t, line(nil, testSpan{id: "a", kind: c.kind, attrs: c.in}))
			got = read(spans[0].Attributes, spans[0].Kind)
			if got != c.want {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// decode gives the spans of a line.
func decode(t *testing.T, l string) []span {
	t.Helper()
	b, ok := Parse([]byte(strings.TrimSpace(l)))
	if !ok {
		t.Fatal("the line does not parse")
	}
	return b.Spans[0].Scopes[0].Spans
}

func TestAllowlist_HoldsNoContent(t *testing.T) {
	for _, name := range tracestest.Content {
		if wanted[name] {
			t.Errorf("%s is read, and it can hold content", name)
		}
	}
	if len(wanted) > 54 {
		t.Errorf("%d attributes are read: is each a name or an id?", len(wanted))
	}
}
