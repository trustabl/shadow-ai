package n8n_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connectors/n8n"
	"github.com/trustabl/shadow-ai/connectors/n8n/n8ntest"
)

// activeNode is the node of an id in a workflow's published version, to change in a
// test.
func activeNode(f n8ntest.Fixture, workflowID, nodeID string) map[string]any {
	active := workflow(f, workflowID)["activeVersion"].(map[string]any)
	for _, n := range active["nodes"].([]any) {
		if m := n.(map[string]any); m["id"] == nodeID {
			return m
		}
	}
	panic("no node " + nodeID)
}

func hasGap(names []string, want string) bool { return slices.Contains(names, want) }

// The Databricks AI Agent node is an agent: it needs a chat model, as the AI Agent
// does, and its model provider is named.
func TestSync_CountsTheDatabricksAgentNode(t *testing.T) {
	got, s := sync(t, n8ntest.AgentSample())
	a := byName(got)["Databricks desk"]
	if want := "platform:n8n:" + host(s) + "/" + n8ntest.SampleDatabricksWorkflow + "/" + n8ntest.SampleDatabricksAnalyst; a.Fingerprint != want {
		t.Fatalf("fingerprint = %q, want %q", a.Fingerprint, want)
	}
	if want := []string{"query_metrics"}; !slices.Equal(list(a.Evidence["tools"]), want) {
		t.Errorf("tools = %v", a.Evidence["tools"])
	}
	if want := []string{"credential:databricksOAuth2Api", "http:metrics.lab.test", "model:databricks"}; !slices.Equal(list(a.Evidence["connectors"]), want) {
		t.Errorf("connectors = %v", a.Evidence["connectors"])
	}

	f := n8ntest.AgentSample()
	active := workflow(f, n8ntest.SampleDatabricksWorkflow)["activeVersion"].(map[string]any)
	delete(active["connections"].(map[string]any), "Databricks Chat Model")
	got, _ = sync(t, f)
	if _, ok := byName(got)["Databricks desk"]; ok {
		t.Error("a Databricks agent with no chat model is reported")
	}
}

// A message-an-agent tool that names a standalone agent links the caller to it
// with a connector value; the called agent is still one observation.
func TestSync_LinksAMessageAnAgentToolToItsAgent(t *testing.T) {
	got, _ := sync(t, n8ntest.AgentSample())
	router := byName(got)["Agent desk / Desk router"]
	if want := []string{"ask_inline_helper", "ask_orders_agent"}; !slices.Equal(list(router.Evidence["tools"]), want) {
		t.Errorf("tools = %v", router.Evidence["tools"])
	}
	if want := []string{"credential:openAiApi", "model:openai", "n8n-agent:" + n8ntest.SampleOrdersAgent}; !slices.Equal(list(router.Evidence["connectors"]), want) {
		t.Errorf("connectors = %v", router.Evidence["connectors"])
	}
	called := 0
	for _, o := range got.Observations {
		if o.Evidence["agent_id"] == "agents/"+n8ntest.SampleOrdersAgent {
			called++
		}
	}
	if called != 1 {
		t.Errorf("the called agent is %d observations, want 1", called)
	}

	// An expression names no agent: a gap, no link.
	f := n8ntest.AgentSample()
	params := activeNode(f, n8ntest.SampleDeskWorkflow, "17978d8a-a176-401c-8cc0-e73aa784664d")["parameters"].(map[string]any)
	params["agentId"] = map[string]any{"__rl": true, "mode": "id", "value": "={{ $json.agent }}"}
	got, _ = sync(t, f)
	router = byName(got)["Agent desk / Desk router"]
	if slices.Contains(list(router.Evidence["connectors"]), "n8n-agent:"+n8ntest.SampleOrdersAgent) || strings.Contains(strings.Join(list(router.Evidence["connectors"]), ","), "n8n-agent:") {
		t.Errorf("connectors = %v", router.Evidence["connectors"])
	}
	if !hasGap(gapNames(got), n8n.GapExpressionAgents) || gapReason(got, n8n.GapExpressionAgents) != "not_visible" {
		t.Errorf("gaps = %v", got.Gaps)
	}

	// A plain string id links too.
	f = n8ntest.AgentSample()
	params = activeNode(f, n8ntest.SampleDeskWorkflow, "17978d8a-a176-401c-8cc0-e73aa784664d")["parameters"].(map[string]any)
	params["agentId"] = n8ntest.SampleOrdersAgent
	got, _ = sync(t, f)
	router = byName(got)["Agent desk / Desk router"]
	if !slices.Contains(list(router.Evidence["connectors"]), "n8n-agent:"+n8ntest.SampleOrdersAgent) {
		t.Errorf("connectors = %v", router.Evidence["connectors"])
	}
	if hasGap(gapNames(got), n8n.GapExpressionAgents) {
		t.Errorf("gaps = %v", gapNames(got))
	}
}

// A Message an Agent node with an inline agent runs an agent defined in the node: it
// is a workflow agent of its own, read as a config, without its instructions.
func TestSync_ReadsAnInlineAgent(t *testing.T) {
	const helper = "cc9ca10a-6a84-4157-b2ed-7c40bdcd0d7f"
	got, s := sync(t, n8ntest.AgentSample())
	a, ok := byName(got)["Agent desk / ask_inline_helper"]
	if !ok {
		t.Fatalf("no inline agent in %v", byName(got))
	}
	if want := "platform:n8n:" + host(s) + "/" + n8ntest.SampleDeskWorkflow + "/" + n8ntest.SampleInlineHelper; a.Fingerprint != want {
		t.Errorf("fingerprint = %q, want %q", a.Fingerprint, want)
	}
	if want := []string{"inline_lookup"}; !slices.Equal(list(a.Evidence["tools"]), want) {
		t.Errorf("tools = %v", a.Evidence["tools"])
	}
	if want := []string{"http:inline.lab.test", "model:openai"}; !slices.Equal(list(a.Evidence["connectors"]), want) {
		t.Errorf("connectors = %v", a.Evidence["connectors"])
	}
	for _, o := range got.Observations {
		b, _ := json.Marshal(o)
		if strings.Contains(string(b), "Help with lab shipping questions") {
			t.Errorf("instructions kept in %s", o.Name)
		}
	}

	inline := func(mutate func(p map[string]any)) (names map[string]bool, gaps []string) {
		f := n8ntest.AgentSample()
		mutate(activeNode(f, n8ntest.SampleDeskWorkflow, helper)["parameters"].(map[string]any))
		out, _ := sync(t, f)
		names = map[string]bool{}
		for _, o := range out.Observations {
			names[o.Name] = true
		}
		return names, gapNames(out)
	}
	// As a JSON string: the same agent.
	names, _ := inline(func(p map[string]any) {
		b, _ := json.Marshal(p["inlineAgent"])
		p["inlineAgent"] = string(b)
	})
	if !names["Agent desk / ask_inline_helper"] {
		t.Error("an inline agent given as a JSON string is not read")
	}
	// An expression is a gap, and nothing is reported, with or without its = sign.
	for _, expr := range []string{"={{ $json.agent }}", "{{ $json.agent }}"} {
		names, gaps := inline(func(p map[string]any) { p["inlineAgent"] = expr })
		if names["Agent desk / ask_inline_helper"] || !hasGap(gaps, n8n.GapExpressionAgents) {
			t.Errorf("expression %q: names = %v, gaps = %v", expr, names, gaps)
		}
	}
	// JSON whose text holds {{ }} is still read: only text that is not JSON is taken
	// for an expression.
	names, _ = inline(func(p map[string]any) {
		def := p["inlineAgent"].(map[string]any)
		def["config"].(map[string]any)["instructions"] = "Answer {{ $json.question }}"
		b, _ := json.Marshal(def)
		p["inlineAgent"] = string(b)
	})
	if !names["Agent desk / ask_inline_helper"] {
		t.Error("an inline agent whose text holds {{ }} is not read")
	}
	// Broken JSON is skipped.
	names, _ = inline(func(p map[string]any) { p["inlineAgent"] = "{broken" })
	if names["Agent desk / ask_inline_helper"] {
		t.Error("broken JSON is reported")
	}
	// No model: it cannot run.
	names, _ = inline(func(p map[string]any) {
		p["inlineAgent"].(map[string]any)["config"].(map[string]any)["model"] = ""
	})
	if names["Agent desk / ask_inline_helper"] {
		t.Error("an inline agent with no model is reported")
	}
}

// The chat model's node type names the provider; a type not in the table is named
// by what follows lmChat, and an OpenAI Assistant is OpenAI.
func TestSync_NamesTheChatModelProvider(t *testing.T) {
	cases := map[string]string{
		"lmChatAzureOpenAi":  "azure-openai",
		"lmChatGoogleGemini": "google",
		"lmChatAwsBedrock":   "aws-bedrock",
		"lmChatXAiGrok":      "xai",
		"lmChatNewVendor":    "newvendor",
	}
	for nodeType, provider := range cases {
		f := n8ntest.Sample()
		for _, n := range workflow(f, n8ntest.SampleSupportWorkflow)["nodes"].([]any) {
			if m := n.(map[string]any); m["type"] == "@n8n/n8n-nodes-langchain.lmChatOpenAi" {
				m["type"] = "@n8n/n8n-nodes-langchain." + nodeType
			}
		}
		got, _ := sync(t, f)
		if c := list(byName(got)["Customer support agent"].Evidence["connectors"]); !slices.Contains(c, "model:"+provider) {
			t.Errorf("%s: connectors = %v, want model:%s", nodeType, c, provider)
		}
	}

	f := n8ntest.Sample()
	for _, n := range workflow(f, n8ntest.SampleSupportWorkflow)["nodes"].([]any) {
		if m := n.(map[string]any); m["id"] == n8ntest.SampleSupportAgent {
			m["type"] = "@n8n/n8n-nodes-langchain.openAiAssistant"
		}
	}
	got, _ := sync(t, f)
	if c := list(byName(got)["Customer support agent"].Evidence["connectors"]); !slices.Contains(c, "model:openai") {
		t.Errorf("assistant connectors = %v", c)
	}
}
