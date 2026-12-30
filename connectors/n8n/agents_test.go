package n8n_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/n8n"
	"github.com/trustabl/shadow-ai/connectors/n8n/n8ntest"
)

func gapReason(got *connector.Output, name string) string {
	for _, g := range got.Gaps {
		if g.Name == name {
			return g.Reason
		}
	}
	return ""
}

func standaloneAgents(got *connector.Output) int {
	n := 0
	for _, o := range got.Observations {
		if id, _ := o.Evidence["agent_id"].(string); strings.HasPrefix(id, "agents/") {
			n++
		}
	}
	return n
}

// agentOf is the fixture's agent of an id, to change in a test.
func agentOf(f n8ntest.Fixture, id string) n8ntest.Agent {
	for _, a := range f.Agents {
		if a.Listed["id"] == id {
			return a
		}
	}
	panic("no agent " + id)
}

// extraAgent adds a published agent with a config to the fixture.
func extraAgent(f *n8ntest.Fixture, id, name string, config map[string]any, tools map[string]any) {
	if tools == nil {
		tools = map[string]any{}
	}
	f.Agents = append(f.Agents, n8ntest.Agent{
		Listed: map[string]any{"id": id, "name": name, "isArchived": false, "availableInMCP": false, "versionId": "v1", "activeVersionId": "v1"},
		Versions: map[string]map[string]any{"v1": {
			"agentId": id, "versionId": "v1", "config": config, "tools": tools,
		}},
	})
}

// The recording of a real n8n 3.6.5: each standalone agent is read in the version it
// runs, by the names its tools have, the model providers it uses, the hosts its tools
// reach and the channels it is on. An agent with no model is not reported.
func TestSync_ReadsStandaloneAgents(t *testing.T) {
	got, s := sync(t, n8ntest.AgentSample())
	agents := byName(got)

	orders := agents["Lab orders agent"]
	wantFP := "platform:n8n:" + host(s) + "/agents/" + n8ntest.SampleOrdersAgent
	if orders.Fingerprint != wantFP || !slices.Equal(orders.Keys, []string{wantFP}) {
		t.Errorf("fingerprint = %q, keys = %v", orders.Fingerprint, orders.Keys)
	}
	if orders.Evidence["agent_id"] != "agents/"+n8ntest.SampleOrdersAgent {
		t.Errorf("agent_id = %v", orders.Evidence["agent_id"])
	}
	if want := []string{"lookup_order", "refund_policy", "tickets"}; !slices.Equal(list(orders.Evidence["tools"]), want) {
		t.Errorf("tools = %v", orders.Evidence["tools"])
	}
	if want := []string{"http:orders.lab.test", "mcp:mcp.lab.test", "model:openai"}; !slices.Equal(list(orders.Evidence["connectors"]), want) {
		t.Errorf("connectors = %v (the published version, not the draft)", orders.Evidence["connectors"])
	}

	mcp := agents["Lab MCP agent"]
	if !slices.Equal(list(mcp.Evidence["channels"]), []string{"mcp"}) ||
		!slices.Equal(list(mcp.Evidence["tools"]), []string{"kb_answer"}) ||
		!slices.Equal(list(mcp.Evidence["connectors"]), []string{"model:anthropic"}) {
		t.Errorf("mcp agent evidence = %v", mcp.Evidence)
	}

	helpdesk, ok := agents["Lab helpdesk agent"]
	if !ok || !slices.Equal(list(helpdesk.Evidence["connectors"]), []string{"model:anthropic"}) {
		t.Errorf("a draft agent is reported: %v", helpdesk.Evidence)
	}
	if _, ok := agents["Lab unconfigured agent"]; ok {
		t.Error("an agent with no model was reported")
	}

	if n := standaloneAgents(got); n != 3 {
		t.Errorf("standalone agents = %d, want 3", n)
	}
	if slices.Contains(gapNames(got), n8n.GapAgents) {
		t.Errorf("gaps = %v", gapNames(got))
	}
	if got.Read != 8 {
		t.Errorf("read = %d, want 2 workflows, the listing, 4 agents, the agents listing", got.Read)
	}
}

// An agent never published runs its draft.
func TestSync_ReadsTheDraftOfAnUnpublishedAgent(t *testing.T) {
	f := n8ntest.AgentSample()
	agentOf(f, n8ntest.SampleOrdersAgent).Listed["activeVersionId"] = nil
	got, _ := sync(t, f)
	orders := byName(got)["Lab orders agent"]
	if !slices.Contains(list(orders.Evidence["tools"]), "draft_only_lookup") ||
		!slices.Contains(list(orders.Evidence["connectors"]), "http:draft.lab.test") {
		t.Errorf("evidence = %v", orders.Evidence)
	}
}

// Instructions, tool code, credential and project ids, people's names and paths are
// never kept.
func TestSync_KeepsNoInstructionsOrCode(t *testing.T) {
	f := n8ntest.AgentSample()
	got, _ := sync(t, f)
	raw, err := json.Marshal(got.Observations)
	if err != nil {
		t.Fatal(err)
	}
	bad := []string{"export default", "0UQBuU1lNhPpcyiU", "HYkfintkOkEH00jS", "Sample Owner", "/api/orders"}
	for _, a := range f.Agents {
		for _, v := range a.Versions {
			if c, ok := v["config"].(map[string]any); ok {
				if ins, _ := c["instructions"].(string); ins != "" {
					bad = append(bad, ins)
				}
			}
		}
	}
	for _, b := range bad {
		if strings.Contains(string(raw), b) {
			t.Errorf("the observations hold %q", b)
		}
	}
}

// An archived agent does not run, and a disabled tool is not the agent's.
func TestSync_SkipsAgentsThatDoNotRun(t *testing.T) {
	f := n8ntest.AgentSample()
	agentOf(f, n8ntest.SampleOrdersAgent).Listed["isArchived"] = true
	got, _ := sync(t, f)
	if _, ok := byName(got)["Lab orders agent"]; ok {
		t.Error("an archived agent was reported")
	}

	f = n8ntest.AgentSample()
	published := agentOf(f, n8ntest.SampleOrdersAgent).Versions["e0de99f0-1f1f-4ca2-9268-00d6b984fd27"]
	for _, tool := range published["config"].(map[string]any)["tools"].([]any) {
		if m := tool.(map[string]any); m["name"] == "lookup_order" {
			m["enabled"] = false
		}
	}
	got, _ = sync(t, f)
	orders := byName(got)["Lab orders agent"]
	if slices.Contains(list(orders.Evidence["tools"]), "lookup_order") || slices.Contains(list(orders.Evidence["connectors"]), "http:orders.lab.test") {
		t.Errorf("a disabled tool is the agent's: %v", orders.Evidence)
	}
}

// Every part of a config that names a tool, a model, a host, a knowledge source, a
// link to another agent or a channel is read.
func TestSync_ReadsEveryPartOfAnAgentConfig(t *testing.T) {
	f := n8ntest.AgentSample()
	f.Agents = nil
	extraAgent(&f, "aaaaaaaaaaaaaaa1", "Full agent", map[string]any{
		"model": "azure-openai/gpt-4o",
		"tools": []any{
			map[string]any{"type": "workflow", "workflow": "Nightly report", "name": "run_report"},
			map[string]any{"type": "node", "name": "post_update", "node": map[string]any{
				"nodeType":    "n8n-nodes-base.slackTool",
				"credentials": map[string]any{"slackApi": map[string]any{"id": "x", "name": "Slack"}},
			}},
			map[string]any{"type": "custom", "id": "lookup"},
			map[string]any{"type": "node", "name": "off", "enabled": false, "node": map[string]any{"nodeType": "n8n-nodes-base.httpRequestTool"}},
		},
		"mcpServers":   []any{map[string]any{"name": "dyn", "url": "={{ $json.url }}"}},
		"vectorStores": []any{map[string]any{"provider": "pinecone", "name": "policy-docs", "embedding": map[string]any{"model": "openai/text-embedding-3-small"}}},
		"subAgents": map[string]any{
			"agents": []any{
				map[string]any{"agentId": "bbbbbbbbbbbbbbb2"},
				map[string]any{"agentId": "ccccccccccccccc3", "enabled": false},
			},
			"modelsByDifficulty": map[string]any{"high": map[string]any{"model": "anthropic/claude-opus-5"}},
		},
		"memory":        map[string]any{"enabled": true, "observationalMemory": map[string]any{"observerModel": map[string]any{"model": "google/gemini-2.5-flash"}}},
		"integrations":  []any{map[string]any{"type": "slack"}, map[string]any{"type": "n8n_chat"}},
		"providerTools": map[string]any{"openai.image_generation": map[string]any{}},
		"config":        map[string]any{"webSearch": map[string]any{"enabled": true}},
	}, map[string]any{"lookup": map[string]any{"descriptor": map[string]any{"name": "find_customer"}}})

	got, _ := sync(t, f)
	a := byName(got)["Full agent"]
	checks := map[string][]string{
		"tools":      {"dyn", "find_customer", "openai.image_generation", "post_update", "run_report", "search_policy_docs", "web_search"},
		"connectors": {"credential:slackApi", "model:anthropic", "model:azure-openai", "model:google", "model:openai", "n8n-agent:bbbbbbbbbbbbbbb2"},
		"knowledge":  {"vector-store"},
		"channels":   {"n8n-chat", "slack"},
	}
	for field, want := range checks {
		if !slices.Equal(list(a.Evidence[field]), want) {
			t.Errorf("%s = %v, want %v", field, a.Evidence[field], want)
		}
	}
	names := gapNames(got)
	if !slices.Contains(names, n8n.GapSubWorkflows) || !slices.Contains(names, n8n.GapExpressionURLs) {
		t.Errorf("gaps = %v", names)
	}
}

// A key without the agent scopes still reads the workflows, and the gap says what is
// missing.
func TestSync_AKeyWithoutAgentScopesStillReadsWorkflows(t *testing.T) {
	f := n8ntest.AgentSample()
	f.NoAgentScopes = true
	got, _ := sync(t, f)
	workflowAgents := 0
	for _, o := range got.Observations {
		id, _ := o.Evidence["agent_id"].(string)
		if strings.HasPrefix(id, n8ntest.SampleDeskWorkflow+"/") {
			workflowAgents++
		}
	}
	if workflowAgents == 0 {
		t.Error("the workflows' agents were not read")
	}
	if n := standaloneAgents(got); n != 0 {
		t.Errorf("standalone agents = %d", n)
	}
	if r := gapReason(got, n8n.GapAgents); r != connector.CodeMissingPermission {
		t.Errorf("gap reason %q, gaps %v", r, gapNames(got))
	}
}

// An n8n with no Agents API is no gap, and nothing is counted for it.
func TestSync_AnInstanceWithoutTheAgentsAPIHasNoGap(t *testing.T) {
	f := n8ntest.AgentSample()
	f.NoAgentsAPI = true
	got, _ := sync(t, f)
	if slices.Contains(gapNames(got), n8n.GapAgents) {
		t.Errorf("gaps = %v", gapNames(got))
	}
	if got.Read != 3 {
		t.Errorf("read = %d, want 2 workflows and the listing", got.Read)
	}
}

func TestSync_FollowsTheAgentsCursor(t *testing.T) {
	f := n8ntest.AgentSample()
	f.AgentPageSize = 1
	got, s := sync(t, f)
	if n := standaloneAgents(got); n != 3 || s.AgentRequests != 8 {
		t.Fatalf("standalone agents = %d, requests = %d, want 3 and 8 (4 pages, 4 versions)", n, s.AgentRequests)
	}
	q, err := url.ParseQuery(s.LastAgentQuery)
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("limit") != "100" || q.Get("cursor") == "" {
		t.Errorf("query = %v", q)
	}
}

// A key that lists agents but cannot read one gets the same refusal for each, so
// the first stops the reads.
func TestSync_StopsAtTheFirstVersionItCannotRead(t *testing.T) {
	var versions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/workflows":
			_, _ = w.Write([]byte(`{"data":[],"nextCursor":null}`))
		case r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`{"data":[{"id":"a1","name":"a","versionId":"v1"},{"id":"a2","name":"b","versionId":"v2"},{"id":"a3","name":"c","versionId":"v3"}],"nextCursor":null}`))
		default:
			versions.Add(1)
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		}
	}))
	defer srv.Close()
	got, err := syncURL(t, srv.URL)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if versions.Load() != 1 {
		t.Errorf("%d version requests, want 1", versions.Load())
	}
	if r := gapReason(got, n8n.GapAgents); r != connector.CodeMissingPermission {
		t.Errorf("gap reason %q, gaps %v", r, gapNames(got))
	}
}

func TestSync_ARepeatedAgentsCursorIsALimit(t *testing.T) {
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/workflows":
			_, _ = w.Write([]byte(`{"data":[],"nextCursor":null}`))
		case "/api/v1/agents":
			if lists.Add(1) > 20 {
				http.Error(w, "too many", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"a1","name":"a"}],"nextCursor":"same"}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	got, err := syncURL(t, srv.URL)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if lists.Load() != 2 {
		t.Errorf("%d listing requests, want 2", lists.Load())
	}
	if r := gapReason(got, n8n.GapAgents); r != connector.CodeLimitReached {
		t.Errorf("gap reason %q, gaps %v", r, gapNames(got))
	}
}

// A tool type n8n adds later is skipped and a model that is not a token is left out,
// both without an error.
func TestSync_AnUnknownToolOrOddModelIsNoError(t *testing.T) {
	f := n8ntest.AgentSample()
	f.Agents = nil
	extraAgent(&f, "ddddddddddddddd4", "Odd agent", map[string]any{
		"model": "Some Vendor/x",
		"tools": []any{map[string]any{"type": "future", "name": "x"}},
	}, nil)
	got, _ := sync(t, f)
	odd, ok := byName(got)["Odd agent"]
	if !ok {
		t.Fatal("the agent was not reported")
	}
	if odd.Evidence["tools"] != nil || odd.Evidence["connectors"] != nil {
		t.Errorf("evidence = %v", odd.Evidence)
	}
	if !slices.Contains(gapNames(got), connector.GapValuesLeftOut) {
		t.Errorf("gaps = %v", gapNames(got))
	}
}

// A first workflow page that fails fails the pass before any agent request, so an
// address that is not an instance is dialled once.
func TestSync_AFailedFirstWorkflowPageReadsNoAgents(t *testing.T) {
	var agents atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/agents") {
			agents.Add(1)
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := syncURL(t, srv.URL); err == nil {
		t.Fatal("Sync succeeded")
	}
	if agents.Load() != 0 {
		t.Errorf("%d agent requests", agents.Load())
	}
}

// A version that is not found (the agent was deleted after the listing, say) skips
// only that agent: the others are still read, and the gap names what was missed.
func TestSync_AMissingVersionSkipsOnlyThatAgent(t *testing.T) {
	f := n8ntest.AgentSample()
	mcp := agentOf(f, n8ntest.SampleMCPAgent)
	for id := range mcp.Versions {
		delete(mcp.Versions, id)
	}
	got, _ := sync(t, f)
	agents := byName(got)
	if _, ok := agents["Lab MCP agent"]; ok {
		t.Error("an agent whose version was not found was reported")
	}
	for _, name := range []string{"Lab orders agent", "Lab helpdesk agent"} {
		if _, ok := agents[name]; !ok {
			t.Errorf("%s was not read after the missing version", name)
		}
	}
	if r := gapReason(got, n8n.GapAgents); r != connector.CodeProviderError {
		t.Errorf("gap reason %q, gaps %v", r, gapNames(got))
	}
}

// Only the first page's 404 means an instance with no Agents API. A later page that
// is not found cuts the listing short, and the gap says so.
func TestSync_ALaterAgentsPageNotFoundIsAGap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/workflows":
			_, _ = w.Write([]byte(`{"data":[],"nextCursor":null}`))
		case r.URL.Path == "/api/v1/agents" && r.URL.Query().Get("cursor") == "":
			_, _ = w.Write([]byte(`{"data":[{"id":"a1","name":"First agent","versionId":"v1"}],"nextCursor":"c2"}`))
		case r.URL.Path == "/api/v1/agents/a1/versions/v1":
			_, _ = w.Write([]byte(`{"config":{"model":"openai/gpt-4.1-mini"},"tools":{}}`))
		default:
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	got, err := syncURL(t, srv.URL)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if _, ok := byName(got)["First agent"]; !ok {
		t.Error("the first page's agent was not reported")
	}
	if r := gapReason(got, n8n.GapAgents); r != connector.CodeProviderError {
		t.Errorf("gap reason %q, gaps %v", r, gapNames(got))
	}
}
