package jaeger

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
	"github.com/trustabl/shadow-ai/connectors/internal/tracestore"
	fake "github.com/trustabl/shadow-ai/connectors/jaeger/jaegertest"
	"github.com/trustabl/shadow-ai/schema"
)

type (
	attrs = tracestest.Attrs
	span  = tracestest.Span
	batch = tracestest.Batch
	trace = tracestest.Trace
)

// oneAgent is a trace of one agent that calls one tool.
func oneAgent(id, service, agent, tool string, ago time.Duration) trace {
	run, call := tracestest.Run("a", "", agent), tracestest.Tool("b", "a", tool)
	run.Trace, call.Trace, run.Ago, call.Ago = id, id, ago, ago
	return trace{{Resource: tracestest.Service(service), Spans: []span{run, call}}}
}

// web is a trace of a service that says nothing of agents.
func web(id, service string, ago time.Duration) trace {
	s := tracestest.Web("a", "")
	s.Trace, s.Ago = id, ago
	return trace{{Resource: tracestest.Service(service), Spans: []span{s}}}
}

type setup struct {
	fixture    fake.Fixture
	settings   map[string]string
	credential map[string]string
	limits     limits
	client     connector.ClientOptions
	timeout    time.Duration
}

// run makes one pass over a fake server the way the command does.
func run(t *testing.T, s setup) (connector.Result, *fake.Fake) {
	t.Helper()
	s.fixture.Now = connectortest.Now
	server := fake.NewServer(s.fixture)
	t.Cleanup(server.Close)
	if s.limits == (limits{}) {
		s.limits = defaultLimits
	}
	client := connectortest.Options()
	client.MaxBody, client.Timeout = s.client.MaxBody, s.client.Timeout
	settings := map[string]string{"url": server.URL}
	for k, v := range s.settings {
		settings[k] = v
	}
	var log bytes.Buffer
	runner := connector.Runner{Client: client, Now: func() time.Time { return connectortest.Now }, Timeout: s.timeout,
		Log: slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	c := &Connector{limits: s.limits}
	results, err := runner.Run(t.Context(), []connector.Job{{Connector: c, Settings: settings, Credential: s.credential}})
	if err != nil {
		t.Fatal(err)
	}
	r := results[0]
	if r.Output != nil {
		connectortest.Check(t, c.Info(), r.Output)
	}
	// Whatever a test does, nothing a trace holds besides names and ids comes out.
	raw, _ := json.Marshal(r)
	if all := string(raw) + log.String() + fmt.Sprintf("%+v %v", r.Output, r.Problem); strings.Contains(all, tracestest.Planted) {
		t.Errorf("content came out: %s", all)
	}
	return r, server
}

// agentsOf is each agent's id with what it was seen using.
func agentsOf(r connector.Result) map[string][]string {
	all := map[string][]string{}
	if r.Output == nil {
		return all
	}
	for _, o := range r.Output.Observations {
		id := o.Evidence["agent_id"].(string)
		all[id] = []string{}
		for _, field := range []string{"tools", "connectors"} {
			list, _ := o.Evidence[field].([]string)
			all[id] = append(all[id], list...)
		}
	}
	return all
}

func wantAgents(t *testing.T, r connector.Result, want map[string][]string) {
	t.Helper()
	if got := agentsOf(r); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("agents = %v, want %v (%+v)", got, want, r.Problem)
	}
}

// wantGaps checks what a pass named beyond what is always named, as name=reason.
func wantGaps(t *testing.T, r connector.Result, want ...string) {
	t.Helper()
	var got []string
	for _, g := range r.Gaps {
		if !slices.Contains(New().Info().Gaps, g.Name) {
			got = append(got, g.Name+"="+g.Reason)
		}
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("gaps = %v, want %v", got, want)
	}
	status := connector.StatusUsed
	if len(want) > 0 {
		status = connector.StatusPartial
	}
	if r.Status != status {
		t.Errorf("status = %s, want %s", r.Status, status)
	}
}

const older = traces.GapOlderTraces + "=" + connector.CodeLimitReached

func TestInfo(t *testing.T) {
	info := New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Category != connector.CategoryTelemetry || info.Tested.Status() != "untested" {
		t.Errorf("info = %+v", info)
	}
}

// An agent on Kubernetes answers a customer: it asks a model, calls tools and an MCP
// server, and hands a refund to a second agent. The server's own spans are of another
// service.
func TestSync(t *testing.T) {
	support := attrs{"service.name": "support-api", "deployment.environment.name": "production", "k8s.cluster.name": "lab",
		"k8s.namespace.name": "agents", "k8s.deployment.name": "support-agent", "k8s.container.name": "agent"}
	at := func(s span, ago time.Duration, more attrs) span {
		s.Ago = ago
		for k, v := range more {
			s.Attrs[k] = v
		}
		return s
	}
	const minute = time.Minute
	conversation := trace{
		{Resource: support, Spans: []span{
			at(tracestest.Run("a", "", "Support"), 2*time.Hour, nil),
			at(span{ID: "b", Parent: "a", Kind: 3, Attrs: attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": "gpt-5"}}, 2*time.Hour+minute, nil),
			at(tracestest.Tool("c", "a", "lookup_order"), 2*time.Hour+minute, nil),
			at(tracestest.Tool("d", "a", "create_ticket"), 2*time.Hour+minute, attrs{"mcp.method.name": "tools/call"}),
			at(tracestest.Run("e", "a", "Refunds"), 2*time.Hour+minute, nil),
			at(tracestest.Tool("f", "e", "issue_refund"), 2*time.Hour+minute, nil),
		}},
		{Resource: tracestest.Service("tickets-mcp"), Spans: []span{
			at(span{ID: "9", Parent: "d", Kind: 2, Attrs: attrs{"mcp.method.name": "tools/call"}}, 2*time.Hour+minute, nil),
		}},
	}
	r, server := run(t, setup{fixture: fake.Fixture{Traces: []trace{conversation, oneAgent("2", "travel-web", "Concierge", "find_flights", 26*time.Hour), web("3", "shop", 0)}}})
	const place = "resource:kubernetes:lab/agents/deployment/support-agent/agent"
	var got schema.Observation
	uses := map[string]string{}
	for _, o := range r.Output.Observations {
		uses[o.Name] = strings.TrimSpace(fmt.Sprint(o.Evidence["tools"], " ", o.Evidence["connectors"]))
		if o.Name == "Support" {
			got = o
		}
	}
	for name, want := range map[string]string{
		"Support":   "[create_ticket lookup_order] [mcp:tickets-mcp model:gpt-5]",
		"Refunds":   "[issue_refund] <nil>",
		"Concierge": "[find_flights] <nil>",
	} {
		if uses[name] != want {
			t.Errorf("%s used %q, want %q", name, uses[name], want)
		}
	}
	if len(uses) != 3 {
		t.Errorf("agents = %v", uses)
	}
	if !strings.HasPrefix(got.Fingerprint, "platform:jaeger:support-api/Support@") || !slices.Equal(got.Keys, []string{got.Fingerprint, place}) ||
		got.ObservedAt != "2026-01-15T07:30:00Z" || got.Evidence["platform"] != "jaeger" || got.Evidence["environment"] != "production" ||
		got.AgentType != "workload" || got.Source != "service:support-api" {
		t.Errorf("record = %+v", got)
	}
	wantGaps(t, r)
	if want := []connector.Count{{What: "spans read", N: 10}, {What: "spans tied to an agent", N: 9}, {What: "spans that name no agent", N: 0}, {What: "spans not recognized", N: 1}}; !slices.Equal(r.Output.Counts, want) {
		t.Errorf("counts = %v", r.Output.Counts)
	}

	// The calls it makes: the services, and one question for each.
	var asked []string
	for _, u := range server.Asked() {
		q := u.Query()
		asked = append(asked, strings.TrimSpace(u.Path+" "+q.Get("query.service_name")))
		if u.Path == pathTraces && (q.Get("query.start_time_min") != "2026-01-08T09:30:00Z" || q.Get("query.start_time_max") != "2026-01-15T09:30:00Z" ||
			q.Get("query.num_traces") != "100" || len(q) != 4) {
			t.Errorf("asked for %v", q)
		}
	}
	if want := []string{pathServices, pathTraces + " shop", pathTraces + " support-api", pathTraces + " tickets-mcp", pathTraces + " travel-web"}; !slices.Equal(asked, want) {
		t.Errorf("asked %v, want %v", asked, want)
	}
}

func TestSync_SignsIn(t *testing.T) {
	keep := []trace{oneAgent("1", "bot", "Triage", "search", 0)}
	token, user := tracestest.SignIn{Token: "a.b.c"}, tracestest.SignIn{User: "discover", Password: "pw"}
	for _, c := range []struct {
		name       string
		takes      tracestest.SignIn
		credential map[string]string
		code, says string
	}{
		{"a token", token, map[string]string{"token": "a.b.c"}, "", ""},
		{"a user and a password", user, map[string]string{"user": "discover", "password": "pw"}, "", ""},
		{"an open server", tracestest.SignIn{}, nil, "", ""},
		{"the wrong token", token, map[string]string{"token": "x.y.z"}, connector.CodeCredentialRefused, "refused the credential"},
		{"none, where one is wanted", token, nil, connector.CodeNotConnected, "Give a token, or a user and a password"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := run(t, setup{fixture: fake.Fixture{SignIn: c.takes, Traces: keep}, credential: c.credential})
			if c.code == "" {
				wantAgents(t, r, map[string][]string{"bot/Triage": {"search"}})
				wantGaps(t, r)
			} else if r.Problem == nil || r.Problem.Code != c.code || !strings.Contains(r.Problem.Message, c.says) {
				t.Errorf("problem = %+v", r.Problem)
			}
		})
	}
}

// busy is a service whose agent runs once among many other requests, and was last seen
// before the newest traces.
func busy(more ...trace) []trace {
	all := []trace{oneAgent("ff", "shop", "Pricing", "quote", 48*time.Hour)}
	for i := range 9 {
		all = append(all, web(strconv.Itoa(i+1), "shop", time.Duration(i)*time.Minute))
	}
	return append(all, more...)
}

func TestSync_MoreTracesThanItReads(t *testing.T) {
	small := defaultLimits
	small.each = 4
	t.Run("asks again for those of agents", func(t *testing.T) {
		r, server := run(t, setup{fixture: fake.Fixture{Traces: busy()}, limits: small})
		wantAgents(t, r, map[string][]string{"shop/Pricing": {"quote"}})
		wantGaps(t, r, older)
		var wishes []string
		for _, u := range server.Asked() {
			if wish := u.Query().Get("query.attributes"); wish != "" {
				wishes = append(wishes, wish)
			}
		}
		if want := []string{`{"gen_ai.operation.name":"invoke_agent"}`, `{"openinference.span.kind":"AGENT"}`, `{"traceloop.span.kind":"agent"}`}; !slices.Equal(wishes, want) {
			t.Errorf("wishes = %v, want %v", wishes, want)
		}
	})
	t.Run("a version that does not look for attributes", func(t *testing.T) {
		r, server := run(t, setup{fixture: fake.Fixture{Traces: busy(busy2()...), Old: true}, limits: small})
		// What it holds is not known, which is never "no agents".
		wantAgents(t, r, map[string][]string{})
		wantGaps(t, r, older, traces.GapNotRecognized+"="+connector.CodeNotVisible)
		// One wish shows it, for the whole server.
		if n := len(server.Asked()); n != 4 {
			t.Errorf("%d requests, want 4: the services, two services and one wish", n)
		}
	})
	t.Run("a server that refuses the wish", func(t *testing.T) {
		var wishes int
		refuse := func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Query().Get("query.attributes") == "" {
				return false
			}
			wishes++
			fake.Refuse(w, http.StatusBadRequest, "malformed parameter")
			return true
		}
		keep := append(busy(busy2()...), oneAgent("fe", "zoo", "Keeper", "feed", 0))
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: keep, Answer: refuse}, limits: small})
		// The services after it are read all the same.
		wantAgents(t, r, map[string][]string{"zoo/Keeper": {"feed"}})
		wantGaps(t, r, older, tracestore.GapUnreadable+"="+connector.CodeProviderError)
		if wishes != maxMisses {
			t.Errorf("%d wishes, want %d", wishes, maxMisses)
		}
	})
	t.Run("just as many as it asks for", func(t *testing.T) {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: busy()[:4]}, limits: small})
		wantGaps(t, r, older)
	})
	t.Run("one fewer", func(t *testing.T) {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: busy()[:3]}, limits: small})
		wantAgents(t, r, map[string][]string{"shop/Pricing": {"quote"}})
		wantGaps(t, r)
	})
	t.Run("more spans than it keeps", func(t *testing.T) {
		tiny := defaultLimits
		tiny.Spans = 3
		r, server := run(t, setup{fixture: fake.Fixture{Traces: busy(busy2()...)}, limits: tiny})
		wantGaps(t, r, older, traces.GapNotRecognized+"="+connector.CodeNotVisible)
		if n := len(server.Asked()); n != 2 {
			t.Errorf("%d requests, want 2: it is full after the first service", n)
		}
	})
	t.Run("more services than it asks about", func(t *testing.T) {
		one := defaultLimits
		one.services = 1
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: []trace{oneAgent("1", "a", "A", "x", 0), oneAgent("2", "b", "B", "y", 0)}}, limits: one})
		wantAgents(t, r, map[string][]string{"a/A": {"x"}})
		wantGaps(t, r, GapServicesOverLimit+"="+connector.CodeLimitReached)
	})
}

// busy2 is the same as busy for another service.
func busy2() []trace {
	var all []trace
	for i := range 9 {
		all = append(all, web("a"+strconv.Itoa(i+1), "warehouse", time.Duration(i)*time.Minute))
	}
	return all
}

func TestSync_LooksBackAsFarAsItIsTold(t *testing.T) {
	keep := []trace{oneAgent("1", "bot", "Now", "a", time.Hour), oneAgent("2", "bot", "LastWeek", "b", 6*24*time.Hour), oneAgent("3", "bot", "LastMonth", "c", 20*24*time.Hour)}
	for days, want := range map[string]map[string][]string{
		"1":  {"bot/Now": {"a"}},
		"":   {"bot/Now": {"a"}, "bot/LastWeek": {"b"}},
		"30": {"bot/Now": {"a"}, "bot/LastWeek": {"b"}, "bot/LastMonth": {"c"}},
	} {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: keep}, settings: map[string]string{"days": days}})
		wantAgents(t, r, want)
		if !slices.ContainsFunc(r.Gaps, func(g connector.Gap) bool { return g.Name == tracestore.GapBeforeWindow }) {
			t.Error("what is older is always named")
		}
	}
}

func TestSync_NoAgents(t *testing.T) {
	t.Run("an empty server", func(t *testing.T) {
		r, _ := run(t, setup{})
		wantGaps(t, r, traces.GapNoSpans+"="+connector.CodeNotVisible)
	})
	t.Run("a service with no trace of late, which Jaeger answers with a 404", func(t *testing.T) {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: []trace{web("1", "shop", 20*24*time.Hour)}}})
		wantGaps(t, r, traces.GapNoSpans+"="+connector.CodeNotVisible)
	})
	t.Run("traces, and none of an agent", func(t *testing.T) {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: []trace{web("1", "shop", 0)}}})
		wantGaps(t, r, traces.GapNotRecognized+"="+connector.CodeNotVisible)
	})
}

func TestSync_NoJaegerThere(t *testing.T) {
	for name, c := range map[string]fake.Fixture{
		"a web page": {Page: "<!doctype html><title>Jaeger UI</title>" + tracestest.Planted},
		"another server": {Answer: func(w http.ResponseWriter, _ *http.Request, _ int) bool {
			http.NotFound(w, nil)
			return true
		}},
	} {
		if r, _ := run(t, setup{fixture: c}); r.Status != connector.StatusFailed || r.Problem == nil || r.Problem.Message != noAPI {
			t.Errorf("%s: %s, %+v", name, r.Status, r.Problem)
		}
	}
}

// fail answers the question for a service's traces with a status when it asks for more
// than most.
func fail(service string, status, most int) func(http.ResponseWriter, *http.Request, int) bool {
	return func(w http.ResponseWriter, r *http.Request, _ int) bool {
		n, _ := strconv.Atoi(r.URL.Query().Get("query.num_traces"))
		if r.URL.Path != pathTraces || service != "" && r.URL.Query().Get("query.service_name") != service || n <= most {
			return false
		}
		fake.Refuse(w, status, "it broke")
		return true
	}
}

func TestSync_WhatCannotBeRead(t *testing.T) {
	keep := []trace{oneAgent("1", "bot", "Triage", "search", 0), oneAgent("2", "shop", "Pricing", "quote", 0), web("3", "web", 0)}
	both := map[string][]string{"bot/Triage": {"search"}, "shop/Pricing": {"quote"}}
	t.Run("one service", func(t *testing.T) {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: keep, Answer: fail("shop", 500, 0)}})
		wantAgents(t, r, map[string][]string{"bot/Triage": {"search"}})
		wantGaps(t, r, tracestore.GapUnreadable+"="+connector.CodeProviderError)
	})
	t.Run("a service whose traces are too much for the server until fewer are asked for", func(t *testing.T) {
		r, server := run(t, setup{fixture: fake.Fixture{Traces: keep, Answer: fail("shop", 500, 25)}})
		wantAgents(t, r, both)
		wantGaps(t, r)
		if n := len(server.Asked()); n != 5 {
			t.Errorf("%d requests, want 5", n)
		}
	})
	t.Run("a question that takes too long until fewer are asked for", func(t *testing.T) {
		slow := func(_ http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Query().Get("query.num_traces") != "100" {
				return false
			}
			<-r.Context().Done()
			return true
		}
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: keep[:1], Answer: slow}, client: connector.ClientOptions{Timeout: 200 * time.Millisecond}})
		wantAgents(t, r, map[string][]string{"bot/Triage": {"search"}})
		wantGaps(t, r)
	})
	t.Run("an answer larger than one run reads", func(t *testing.T) {
		all := busy()
		one, _ := json.Marshal(tracestest.OTLP(connectortest.Now, web("1", "shop", 0)...))
		// Room for two of these traces.
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: all}, client: connector.ClientOptions{MaxBody: int64(5 * len(one) / 2)}})
		wantAgents(t, r, map[string][]string{"shop/Pricing": {"quote"}})
		wantGaps(t, r, older)
	})
	t.Run("a trace larger than one run reads", func(t *testing.T) {
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: keep[:1]}, client: connector.ClientOptions{MaxBody: 100}})
		if r.Status != connector.StatusFailed || r.Problem == nil || !strings.Contains(r.Problem.Message, "larger") {
			t.Errorf("%s, %+v", r.Status, r.Problem)
		}
	})
	t.Run("no service, so the server is left alone", func(t *testing.T) {
		r, server := run(t, setup{fixture: fake.Fixture{Traces: append(keep, web("4", "z1", 0), web("5", "z2", 0)), Answer: fail("", 403, 0)}})
		if r.Status != connector.StatusFailed || r.Problem == nil || r.Problem.Code != connector.CodeMissingPermission {
			t.Errorf("%s, %+v", r.Status, r.Problem)
		}
		if n := len(server.Asked()); n != 1+maxMisses {
			t.Errorf("%d requests, want %d", n, 1+maxMisses)
		}
	})
}

func TestSync_StopsWhenThePassEnds(t *testing.T) {
	keep := []trace{oneAgent("1", "a", "First", "x", 0), oneAgent("2", "b", "Second", "y", 0)}
	t.Run("no time left", func(t *testing.T) {
		slow := func(_ http.ResponseWriter, r *http.Request, n int) bool {
			if n == 3 {
				<-r.Context().Done()
				return true
			}
			return false
		}
		r, _ := run(t, setup{fixture: fake.Fixture{Traces: keep, Answer: slow}, timeout: time.Second})
		wantAgents(t, r, map[string][]string{"a/First": {"x"}})
		wantGaps(t, r, "pass-timeout="+connector.CodeTimeout)
	})
	t.Run("no requests left", func(t *testing.T) {
		in := connectortest.Input(nil, nil)
		o := connectortest.Options()
		o.Budgets = []connector.Budget{{API: api, Requests: 2}}
		in.Client = connector.NewClient(o)
		server := fake.NewServer(fake.Fixture{Now: connectortest.Now, Traces: keep})
		defer server.Close()
		in.Settings = map[string]string{"url": server.URL}
		out, err := New().Sync(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Observations) != 1 || !slices.Contains(out.Gaps, connector.Gap{Name: tracestore.GapUnreadable, Reason: connector.CodeBudgetSpent}) {
			t.Errorf("%d agents, gaps %v", len(out.Observations), out.Gaps)
		}
	})
}
