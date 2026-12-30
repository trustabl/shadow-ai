package n8n_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/n8n"
	"github.com/trustabl/shadow-ai/connectors/n8n/n8ntest"
	"github.com/trustabl/shadow-ai/schema"
)

func settings(s *n8ntest.Server) map[string]string { return map[string]string{"url": s.URL} }

func sync(t *testing.T, f n8ntest.Fixture) (*connector.Output, *n8ntest.Server) {
	t.Helper()
	s := n8ntest.NewServer(f)
	t.Cleanup(s.Close)
	in := connectortest.Input(settings(s), map[string]string{"api_key": n8ntest.SampleAPIKey})
	got, err := n8n.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, n8n.New().Info(), got)
	return got, s
}

func byName(got *connector.Output) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range got.Observations {
		out[o.Name] = o
	}
	return out
}

func list(v any) []string {
	l, _ := v.([]string)
	return l
}

func host(s *n8ntest.Server) string {
	u, _ := url.Parse(s.URL)
	return u.Host
}

func gapNames(got *connector.Output) []string {
	var out []string
	for _, g := range got.Gaps {
		out = append(out, g.Name)
	}
	return out
}

// workflow is the sample's workflow of an id, to change in a test.
func workflow(f n8ntest.Fixture, id string) map[string]any {
	for _, w := range f.Workflows {
		if w["id"] == id {
			return w
		}
	}
	panic("no workflow " + id)
}

func TestInfo_IsValid(t *testing.T) {
	info := n8n.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != n8n.ID || len(info.Gaps) != 0 {
		t.Fatalf("info = %+v", info)
	}
	if field, why := connector.CheckSettings(info.Spec, map[string]string{"url": "https://n8n.corp.test"}, map[string]string{"api_key": "k"}); why != "" {
		t.Fatalf("spec refuses a good input: %s %s", field, why)
	}
	if _, why := connector.CheckSettings(info.Spec, map[string]string{}, nil); why == "" {
		t.Fatal("spec takes no url")
	}
}

func TestDetect_IsZero(t *testing.T) {
	env := connectortest.FakeEnv{Vars: map[string]string{"TRUSTABL_N8N_URL": "https://n8n.corp.test", "TRUSTABL_N8N_API_KEY": "k"}}.Env()
	got, err := n8n.New().Detect(context.Background(), env)
	if err != nil {
		t.Fatal(err)
	}
	if got.Detected || got.Credential != nil || got.Settings != nil || got.From != "" || got.Validated {
		t.Fatalf("Detect = %+v", got)
	}
}

// The recording of a real n8n 2.46.6: each agent is an observation with a platform
// fingerprint, its tools by the names the model sees, the kinds of credential it
// uses and the hosts its tools call. A workflow with no agent, and an agent node
// with no model, are not agents. Every observation passes the schema.
func TestSync_ReadsTheRecordedInstance(t *testing.T) {
	got, s := sync(t, n8ntest.Sample())
	agents := byName(got)
	if len(agents) != 3 {
		t.Fatalf("agents = %d, want 3 (two in the expense workflow, one in support; Old reviewer has no model)", len(agents))
	}

	support := agents["Customer support agent"]
	wantFP := "platform:n8n:" + host(s) + "/" + n8ntest.SampleSupportWorkflow + "/" + n8ntest.SampleSupportAgent
	if support.Fingerprint != wantFP {
		t.Errorf("fingerprint = %q, want %q", support.Fingerprint, wantFP)
	}
	if !slices.Equal(support.Keys, []string{wantFP}) {
		t.Errorf("keys = %v", support.Keys)
	}
	if support.AgentType != "builder_agent" || support.Layer != 3 || support.Source != "platform:n8n" || support.Role != schema.RoleFound {
		t.Errorf("observation = %+v", support)
	}
	if support.Evidence["agent_id"] != n8ntest.SampleSupportWorkflow+"/"+n8ntest.SampleSupportAgent || support.Evidence["environment"] != host(s) {
		t.Errorf("evidence = %v", support.Evidence)
	}
	if want := []string{"Get weather", "Issue refund", "Look up order", "Post to Slack", "Ticket tools"}; !slices.Equal(list(support.Evidence["tools"]), want) {
		t.Errorf("tools = %v", support.Evidence["tools"])
	}
	if want := []string{"credential:openAiApi", "credential:slackApi", "http:api.weather.gov", "mcp:mcp.tickets.example.com", "model:openai"}; !slices.Equal(list(support.Evidence["connectors"]), want) {
		t.Errorf("connectors = %v", support.Evidence["connectors"])
	}

	supervisor := agents["Expense triage / Supervisor"]
	if !slices.Equal(list(supervisor.Evidence["tools"]), []string{"Policy checker"}) ||
		!slices.Equal(list(supervisor.Evidence["connectors"]), []string{"credential:anthropicApi", "model:anthropic"}) {
		t.Errorf("supervisor evidence = %v", supervisor.Evidence)
	}
	checker := agents["Expense triage / Policy checker"]
	if !slices.Equal(list(checker.Evidence["tools"]), []string{"Currency rates"}) {
		t.Errorf("the published version's tool = %v", checker.Evidence["tools"])
	}
	if !slices.Equal(list(checker.Evidence["connectors"]), []string{"credential:openAiApi", "http:api.frankfurter.app", "model:openai"}) {
		t.Errorf("checker connectors = %v", checker.Evidence["connectors"])
	}

	if want := []string{n8n.GapSubWorkflows, n8n.GapExpressionURLs}; !slices.Equal(gapNames(got), want) {
		t.Errorf("gaps = %v, want %v (Issue refund runs another workflow, Look up order's address is an expression)", gapNames(got), want)
	}
	for _, g := range got.Gaps {
		if g.Reason != connector.CodeNotVisible {
			t.Errorf("gap %+v", g)
		}
	}
	if got.Read != 5 {
		t.Errorf("read = %d, want 3 workflows, the listing, the empty agents listing", got.Read)
	}
}

// A published workflow runs its published version, so that is what is read, whatever
// its draft holds; a workflow never published is read as its draft.
func TestSync_APublishedWorkflowIsReadAsPublished(t *testing.T) {
	f := n8ntest.Sample()
	workflow(f, n8ntest.SampleExpenseWorkflow)["nodes"] = []any{}
	got, _ := sync(t, f)
	if _, ok := byName(got)["Expense triage / Supervisor"]; !ok {
		t.Error("the draft is empty, the published version is not")
	}

	f = n8ntest.Sample()
	expense := workflow(f, n8ntest.SampleExpenseWorkflow)
	expense["activeVersionId"] = nil
	expense["activeVersion"] = nil
	expense["nodes"] = []any{}
	got, _ = sync(t, f)
	if _, ok := byName(got)["Expense triage / Supervisor"]; ok {
		t.Error("unpublished, the draft is what there is")
	}
}

// An archived workflow and a disabled agent do not run, so they are not reported; a
// disabled tool is not the agent's.
func TestSync_SkipsWhatDoesNotRun(t *testing.T) {
	f := n8ntest.Sample()
	workflow(f, n8ntest.SampleSupportWorkflow)["isArchived"] = true
	got, _ := sync(t, f)
	if _, ok := byName(got)["Customer support agent"]; ok {
		t.Error("an archived workflow's agent was reported")
	}

	f = n8ntest.Sample()
	for _, n := range workflow(f, n8ntest.SampleSupportWorkflow)["nodes"].([]any) {
		if node := n.(map[string]any); node["name"] == "Post to Slack" {
			node["disabled"] = true
		}
	}
	active := workflow(f, n8ntest.SampleExpenseWorkflow)["activeVersion"].(map[string]any)
	for _, n := range active["nodes"].([]any) {
		if node := n.(map[string]any); node["name"] == "Policy checker" {
			node["disabled"] = true
		}
	}
	got, _ = sync(t, f)
	agents := byName(got)
	support := agents["Customer support agent"]
	if slices.Contains(list(support.Evidence["tools"]), "Post to Slack") || slices.Contains(list(support.Evidence["connectors"]), "credential:slackApi") {
		t.Errorf("a disabled tool is the agent's: %v", support.Evidence)
	}
	if _, ok := agents["Expense triage / Policy checker"]; ok {
		t.Error("a disabled agent was reported")
	}
	if _, ok := agents["Expense triage"]; !ok {
		t.Error("one agent left, named by its workflow")
	}
}

// A tool's address is kept as its host only: never a user, a path or a query.
func TestSync_KeepsAnAddressAsItsHostOnly(t *testing.T) {
	f := n8ntest.Sample()
	for _, n := range workflow(f, n8ntest.SampleSupportWorkflow)["nodes"].([]any) {
		if node := n.(map[string]any); node["name"] == "Get weather" {
			node["parameters"].(map[string]any)["url"] = "https://svc:hunter2@API.Internal.example.com:8443/v1/hr/salaries?token=abc"
		}
	}
	got, _ := sync(t, f)
	connectors := list(byName(got)["Customer support agent"].Evidence["connectors"])
	if !slices.Contains(connectors, "http:api.internal.example.com") {
		t.Errorf("connectors = %v", connectors)
	}
	for _, c := range connectors {
		for _, bad := range []string{"hunter2", "salaries", "token"} {
			if strings.Contains(c, bad) {
				t.Errorf("connector %q holds %q", c, bad)
			}
		}
	}
}

// Every page is read, by cursor, without pinned data.
func TestSync_FollowsTheCursor(t *testing.T) {
	f := n8ntest.Sample()
	f.PageSize = 1
	got, s := sync(t, f)
	if len(got.Observations) != 3 || s.Requests != 3 {
		t.Fatalf("observations = %d, requests = %d", len(got.Observations), s.Requests)
	}
	q, err := url.ParseQuery(s.LastQuery)
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("excludePinnedData") != "true" || q.Get("limit") != "25" || q.Get("cursor") == "" {
		t.Errorf("query = %v", q)
	}
}

// A vector store tool reaches what is attached behind it: the store's credential and
// its embeddings' are the agent's connectors, and the store is a knowledge source. A
// placeholder or an address with no host is a gap, not a silence; a published
// workflow whose published version the listing left out is read as its draft and
// named.
func TestSync_WalksBehindATool(t *testing.T) {
	f := n8ntest.Sample()
	support := workflow(f, n8ntest.SampleSupportWorkflow)
	support["nodes"] = append(support["nodes"].([]any),
		map[string]any{"id": "aaaaaaaa-0000-4000-8000-000000000001", "name": "Policy search", "type": "@n8n/n8n-nodes-langchain.toolVectorStore", "typeVersion": 1, "parameters": map[string]any{}},
		map[string]any{"id": "aaaaaaaa-0000-4000-8000-000000000002", "name": "Pinecone", "type": "@n8n/n8n-nodes-langchain.vectorStorePinecone", "typeVersion": 1,
			"parameters": map[string]any{}, "credentials": map[string]any{"pineconeApi": map[string]any{"id": "p1", "name": "Pinecone"}}},
		map[string]any{"id": "aaaaaaaa-0000-4000-8000-000000000003", "name": "Embeddings", "type": "@n8n/n8n-nodes-langchain.embeddingsCohere", "typeVersion": 1,
			"parameters": map[string]any{}, "credentials": map[string]any{"cohereApi": map[string]any{"id": "c1", "name": "Cohere"}}},
	)
	conns := support["connections"].(map[string]any)
	conns["Policy search"] = map[string]any{"ai_tool": []any{[]any{map[string]any{"node": "AI Agent", "type": "ai_tool", "index": 0}}}}
	conns["Pinecone"] = map[string]any{"ai_vectorStore": []any{[]any{map[string]any{"node": "Policy search", "type": "ai_vectorStore", "index": 0}}}}
	conns["Embeddings"] = map[string]any{"ai_embedding": []any{[]any{map[string]any{"node": "Pinecone", "type": "ai_embedding", "index": 0}}}}
	for _, n := range support["nodes"].([]any) {
		if node := n.(map[string]any); node["name"] == "Get weather" {
			node["parameters"].(map[string]any)["url"] = "https://{region}.weather.example.com/forecast"
		}
	}
	workflow(f, n8ntest.SampleExpenseWorkflow)["activeVersion"] = nil

	got, _ := sync(t, f)
	agent := byName(got)["Customer support agent"]
	connectors := list(agent.Evidence["connectors"])
	for _, want := range []string{"credential:pineconeApi", "credential:cohereApi"} {
		if !slices.Contains(connectors, want) {
			t.Errorf("connectors %v lack %s", connectors, want)
		}
	}
	if slices.Contains(connectors, "http:api.weather.gov") {
		t.Error("the placeholder address was read as a host")
	}
	if !slices.Equal(list(agent.Evidence["knowledge"]), []string{"vector-store"}) {
		t.Errorf("knowledge = %v", agent.Evidence["knowledge"])
	}
	names := gapNames(got)
	if !slices.Contains(names, n8n.GapExpressionURLs) || !slices.Contains(names, n8n.GapPublishedVersionUnread) {
		t.Errorf("gaps = %v", names)
	}
	if _, ok := byName(got)["Expense triage / Supervisor"]; !ok {
		t.Error("the unpublished version's workflow is read from its draft")
	}
}

// The same instance read twice is the same content.
func TestSync_ARepeatIsTheSameContent(t *testing.T) {
	s := n8ntest.NewServer(n8ntest.Sample())
	defer s.Close()
	run := func(now time.Time) *connector.Output {
		in := connectortest.Input(settings(s), map[string]string{"api_key": n8ntest.SampleAPIKey})
		in.Now = now
		got, err := n8n.New().Sync(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first, second := run(connectortest.Now), run(connectortest.Now.Add(time.Hour))
	if len(first.Observations) != len(second.Observations) {
		t.Fatalf("%d then %d observations", len(first.Observations), len(second.Observations))
	}
	for i := range first.Observations {
		a, b := first.Observations[i], second.Observations[i]
		a.ObservedAt, b.ObservedAt = "", ""
		if a.Fingerprint != b.Fingerprint || a.Name != b.Name || !slices.Equal(list(a.Evidence["tools"]), list(b.Evidence["tools"])) {
			t.Errorf("observation %d differs", i)
		}
	}
}

// A real instance is https unless the client allows plain http, and a setting with a
// credential in it is refused without repeating it.
func TestSync_RefusesBadSettings(t *testing.T) {
	strict := connectortest.Input(nil, nil)
	strict.Client = connector.NewClient(connector.ClientOptions{})
	cases := []map[string]string{
		{"url": "http://n8n.corp.test"},
		{"url": ""},
		{"url": "https://admin:pw@n8n.corp.test"},
	}
	for _, s := range cases {
		strict.Settings = s
		strict.Credential = map[string]string{"api_key": "k"}
		_, err := n8n.New().Sync(context.Background(), strict)
		p := connector.ProblemOf(err)
		if err == nil || p.Code != connector.CodeNotConnected {
			t.Errorf("settings %v: err = %v", s, err)
			continue
		}
		if strings.Contains(p.Message, "pw") && strings.Contains(s["url"], "pw") {
			t.Errorf("the problem repeats the setting: %s", p.Message)
		}
	}
	strict.Settings = map[string]string{"url": "https://n8n.corp.test"}
	strict.Credential = nil
	if _, err := n8n.New().Sync(context.Background(), strict); connector.ProblemOf(err).Code != connector.CodeNotConnected {
		t.Errorf("no key: %v", err)
	}
}

func runner(log *slog.Logger) connector.Runner {
	return connector.Runner{Client: connectortest.Options(), Now: func() time.Time { return connectortest.Now }, Log: log}
}

func TestRunner_ReadsTheInstance(t *testing.T) {
	s := n8ntest.NewServer(n8ntest.Sample())
	defer s.Close()
	r := runner(nil)
	results, err := r.Run(context.Background(), []connector.Job{{
		Connector:  n8n.New(),
		Settings:   settings(s),
		Credential: map[string]string{"api_key": n8ntest.SampleAPIKey},
	}})
	if err != nil || len(results) != 1 {
		t.Fatalf("run = %d results, %v", len(results), err)
	}
	res := results[0]
	if res.Status != connector.StatusPartial || res.Output == nil || len(res.Output.Observations) != 3 {
		t.Fatalf("status = %s, problem = %v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, n8n.New().Info(), res.Output)
	eps := res.Interactions.Endpoints()
	var templates []string
	for _, e := range eps {
		templates = append(templates, e.Template)
	}
	slices.Sort(templates)
	if !slices.Equal(templates, []string{"/api/v1/agents", "/api/v1/workflows"}) {
		t.Errorf("endpoints = %+v", eps)
	}
}

func TestRunner_AnEmptyInstanceIsUsed(t *testing.T) {
	f := n8ntest.Sample()
	f.Workflows = nil
	s := n8ntest.NewServer(f)
	defer s.Close()
	r := runner(nil)
	results, err := r.Run(context.Background(), []connector.Job{{
		Connector:  n8n.New(),
		Settings:   settings(s),
		Credential: map[string]string{"api_key": n8ntest.SampleAPIKey},
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusUsed || res.Output == nil || res.Output.Read < 1 || len(res.Output.Observations) != 0 {
		t.Fatalf("status = %s, problem = %v, output = %+v", res.Status, res.Problem, res.Output)
	}
	connectortest.Check(t, n8n.New().Info(), res.Output)
}

// A key the instance refuses fails the pass, and neither the problem nor the log
// holds the key.
func TestRunner_ARefusedKeyFailsWithoutEchoing(t *testing.T) {
	s := n8ntest.NewServer(n8ntest.Sample())
	defer s.Close()
	var logs bytes.Buffer
	r := runner(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	const key = "not-the-key-12345"
	results, err := r.Run(context.Background(), []connector.Job{{
		Connector:  n8n.New(),
		Settings:   settings(s),
		Credential: map[string]string{"api_key": key},
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := results[0]
	if res.Status != connector.StatusFailed || res.Problem == nil || res.Problem.Code != connector.CodeCredentialRefused {
		t.Fatalf("status = %s, problem = %+v", res.Status, res.Problem)
	}
	if strings.Contains(res.Problem.Message, key) || strings.Contains(logs.String(), key) {
		t.Error("the key reached the problem or the log")
	}
}

func syncURL(t *testing.T, base string) (*connector.Output, error) {
	t.Helper()
	in := connectortest.Input(map[string]string{"url": base}, map[string]string{"api_key": n8ntest.SampleAPIKey})
	return n8n.New().Sync(context.Background(), in)
}

// Archived workflows are read too: a page of them then a failing page is a
// partial pass with a count, not an error.
func TestSync_ArchivedWorkflowsCountAsRead(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"w1","name":"a","isArchived":true},{"id":"w2","name":"b","isArchived":true}],"nextCursor":"c2"}`))
	}))
	defer srv.Close()
	got, err := syncURL(t, srv.URL)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if got.Read != 2 || len(got.Observations) != 0 {
		t.Errorf("read %d, observations %d", got.Read, len(got.Observations))
	}
	if !slices.Contains(gapNames(got), n8n.GapWorkflows) {
		t.Errorf("gaps %v", gapNames(got))
	}
}

// A next cursor that was already used ends the listing as incomplete, as the
// page cap does, instead of paging on.
func TestSync_ARepeatedCursorStopsTheListing(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/workflows" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		calls++
		if calls > 20 {
			http.Error(w, "too many", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"w1","name":"a"}],"nextCursor":"same"}`))
	}))
	defer srv.Close()
	got, err := syncURL(t, srv.URL)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if calls != 2 {
		t.Errorf("%d requests, want 2 (the first page, then the page the cursor named once)", calls)
	}
	var reason string
	for _, g := range got.Gaps {
		if g.Name == n8n.GapWorkflows {
			reason = g.Reason
		}
	}
	if reason != connector.CodeLimitReached {
		t.Errorf("gap reason %q, gaps %v", reason, gapNames(got))
	}
}

// Two instances under different path prefixes on one host are different
// instances: their agents do not share an id.
func TestSync_InstancesUnderPathPrefixesDiffer(t *testing.T) {
	h := n8ntest.Handler(n8ntest.Sample())
	mux := http.NewServeMux()
	mux.Handle("/a/", http.StripPrefix("/a", h))
	mux.Handle("/b/", http.StripPrefix("/b", h))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ids := map[string]bool{}
	for _, prefix := range []string{"/a", "/b/"} {
		got, err := syncURL(t, srv.URL+prefix)
		if err != nil {
			t.Fatalf("Sync %s: %v", prefix, err)
		}
		connectortest.Check(t, n8n.New().Info(), got)
		for _, o := range got.Observations {
			if ids[o.Fingerprint] {
				t.Errorf("%s repeats a fingerprint of the other instance", prefix)
			}
			ids[o.Fingerprint] = true
		}
		if len(got.Observations) == 0 || !strings.Contains(got.Observations[0].Fingerprint, "/"+strings.Trim(prefix, "/")+"/") {
			t.Errorf("%s: fingerprint %v", prefix, got.Observations)
		}
	}
}
