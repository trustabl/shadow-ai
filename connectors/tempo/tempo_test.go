package tempo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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
	"github.com/trustabl/shadow-ai/connectors/internal/tracestore/storetest"
	fake "github.com/trustabl/shadow-ai/connectors/tempo/tempotest"
)

type trace = tracestest.Trace

type setup struct {
	fixture tracestest.Fixture
	limits  limits
	storetest.Pass
}

// run makes one pass over a fake server.
func run(t *testing.T, s setup) (storetest.Result, *tracestest.Server) {
	t.Helper()
	s.fixture.Now = connectortest.Now
	server := fake.NewServer(s.fixture)
	t.Cleanup(server.Close)
	if s.limits == (limits{}) {
		s.limits = defaultLimits
	}
	return s.Run(t, &Connector{limits: s.limits}, server.URL), server
}

// asked lists what a server was asked for at a path, by one part of the question.
func asked(server *tracestest.Server, path, part string) []string {
	var all []string
	for _, u := range server.Asked() {
		if strings.HasPrefix(u.Path, path) {
			all = append(all, u.Query().Get(part))
		}
	}
	return all
}

const (
	day        = 24 * time.Hour
	older      = traces.GapOlderTraces + "=" + connector.CodeLimitReached
	notAsked   = GapNotLookedFor + "="
	unreadable = tracestore.GapUnreadable + "="
	lost       = GapNoTraces + "=" + connector.CodePartial
	tracePath  = "/api/v2/traces/"
)

func TestInfo(t *testing.T) {
	info := New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Category != connector.CategoryTelemetry || info.Tested != (connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted}) {
		t.Errorf("info = %+v", info)
	}
	for tenant, good := range map[string]bool{
		"acme": true, "acme-prod|acme-dev": true, "12345": true, "": false, "a b": false, "a||b": false, "..": false,
		"a\r\nX-Other: b": false, strings.Repeat("a", 151): false,
	} {
		if why := checkTenant(tenant); (why == "") != good {
			t.Errorf("tenant %q: %q", tenant, why)
		}
	}
}

// Coding agents send traces of themselves, and each program is one agent.
func TestSync_CodingAgents(t *testing.T) {
	r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: tracestest.Coding()}})
	r.WantCodingAgents()
}

func TestSync(t *testing.T) {
	r, server := run(t, setup{fixture: tracestest.Fixture{Traces: storetest.Sample()}})
	r.WantSample()
	r.WantGaps()
	// The shop's trace is not asked for.
	if want := []connector.Count{{What: "spans read", N: 9}, {What: "spans tied to an agent", N: 9}, {What: "spans that name no agent", N: 0}, {What: "spans not recognized", N: 0}}; !slices.Equal(r.Output.Counts, want) {
		t.Errorf("counts = %v", r.Output.Counts)
	}

	// The calls it makes, each over the whole time to read.
	var lists []string
	for _, u := range server.Asked() {
		q := u.Query()
		if tag, ok := strings.CutPrefix(u.Path, "/api/v2/search/tag/"); ok {
			lists = append(lists, strings.TrimSuffix(tag, "/values")+" "+q.Get("q"))
		}
		if strings.HasSuffix(u.Path, "/values") && (q.Get("start") != "1767864600" || q.Get("end") != "1768469400") {
			t.Errorf("asked %s for %v", u.Path, q)
		}
	}
	const service, name = "resource.service.name", "span.gen_ai.agent.name"
	if want := []string{
		service + ` { span.gen_ai.agent.name =~ ".+" }`,
		name + ` { resource.service.name = "support-api" }`,
		name + ` { resource.service.name = "travel-web" }`,
		service + ` { resource.gen_ai.main_agent.name =~ ".+" }`,
		service + ` { span.ai.telemetry.functionId =~ ".+" }`,
		service + ` { span.gen_ai.operation.name = "invoke_agent" }`,
		service + ` { span.openinference.span.kind = "AGENT" }`,
		service + ` { span.traceloop.span.kind = "agent" }`,
	}; !slices.Equal(lists, want) {
		t.Errorf("lists:\n%s\nwant:\n%s", strings.Join(lists, "\n"), strings.Join(want, "\n"))
	}
	searches := asked(server, pathSearch, "q")
	if want := []string{
		`{ resource.service.name = "support-api" && span.gen_ai.agent.name = "Refunds" }`,
		`{ resource.service.name = "support-api" && span.gen_ai.agent.name = "Support" }`,
		`{ resource.service.name = "support-api" && span.gen_ai.operation.name = "invoke_agent" }`,
		`{ resource.service.name = "travel-web" && span.gen_ai.agent.name = "Concierge" }`,
		`{ resource.service.name = "travel-web" && span.gen_ai.operation.name = "invoke_agent" }`,
	}; !slices.Equal(slices.Compact(slices.Sorted(slices.Values(searches))), want) {
		t.Errorf("searches:\n%s", strings.Join(searches, "\n"))
	}
	// Each is asked for the last hour, the rest of the day, and the rest of the week.
	if want := []string{"1768465800", "1768383000", "1767864600"}; !slices.Equal(asked(server, pathSearch, "start")[:3], want) || len(searches) != 15 {
		t.Errorf("%d searches, from %v", len(searches), asked(server, pathSearch, "start"))
	}
	// One trace holds two of the agents, and is read once.
	if n := len(asked(server, tracePath, "")); n != 2 {
		t.Errorf("%d traces asked for, want 2", n)
	}
}

func TestSync_SignsIn(t *testing.T) {
	keep := []trace{storetest.Agent("1", "bot", "Triage", "search", 0)}
	token, tenant := tracestest.SignIn{Token: "a.b.c"}, map[string]string{"tenant": "acme"}
	for _, c := range []struct {
		name       string
		fixture    tracestest.Fixture
		pass       storetest.Pass
		code, says string
	}{
		{"a token", tracestest.Fixture{SignIn: token}, storetest.Pass{Credential: map[string]string{"token": "a.b.c"}}, "", ""},
		{"a user, a password and a tenant", tracestest.Fixture{SignIn: tracestest.SignIn{User: "123", Password: "pw"}, Tenant: "acme"},
			storetest.Pass{Credential: map[string]string{"user": "123", "password": "pw"}, Settings: tenant}, "", ""},
		{"a tenant alone", tracestest.Fixture{Tenant: "acme"}, storetest.Pass{Settings: tenant}, "", ""},
		{"no tenant, where one is wanted", tracestest.Fixture{Tenant: "acme"}, storetest.Pass{}, connector.CodeNotConnected, "Give its id in the tenant setting"},
		{"no sign-in, where one is wanted", tracestest.Fixture{SignIn: token}, storetest.Pass{}, connector.CodeNotConnected, "Give a token, or a user and a password"},
		{"the wrong token", tracestest.Fixture{SignIn: token}, storetest.Pass{Credential: map[string]string{"token": "x"}}, connector.CodeCredentialRefused, "refused the credential"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.fixture.Traces = keep
			r, _ := run(t, setup{fixture: c.fixture, Pass: c.pass})
			if c.code == "" {
				r.WantAgents(map[string][]string{"bot/Triage": {"search"}})
				r.WantGaps()
			} else {
				r.WantProblem(c.code, c.says)
			}
		})
	}
	t.Run("another tenant, which has nothing", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Tenant: "acme", Traces: keep}, Pass: storetest.Pass{Settings: map[string]string{"tenant": "other"}}})
		r.WantGaps(traces.GapNoSpans + "=" + connector.CodeNotVisible)
	})
}

// often is an agent that ran n times, every five minutes.
func often(service, agent string, n int, newest time.Duration) []trace {
	var all []trace
	for i := range n {
		id := fmt.Sprintf("%x%03x", service+agent, i)
		all = append(all, storetest.Agent(id[max(0, len(id)-32):], service, agent, "tool_"+strconv.Itoa(i), newest+time.Duration(i)*5*time.Minute))
	}
	return all
}

// named is a trace that names an agent and has no span for its run, so only its name
// finds it.
func named(id, service, agent string) trace {
	t := storetest.Agent(id, service, agent, "x", 0)
	t[0].Spans[0].Attrs["gen_ai.operation.name"] = "chat"
	return t
}

// wantSeen checks when an agent was last seen, which may be early by some.
func wantSeen(t *testing.T, r storetest.Result, agent string, ago, by time.Duration) {
	t.Helper()
	for _, o := range r.Output.Observations {
		at, _ := time.Parse(time.RFC3339, o.ObservedAt)
		if off := connectortest.Now.Sub(at) - ago; o.Name == agent && (off < 0 || off > by) {
			t.Errorf("%s was last seen %s, which is off by %s", agent, o.ObservedAt, off)
		}
	}
}

// Every agent an instrumentation can name is found, whichever way it does.
func TestSync_EachWayToNameAnAgent(t *testing.T) {
	one := func(id string, resource, span tracestest.Attrs) trace {
		resource["service.name"] = "svc" + id
		return trace{{Resource: resource, Spans: []tracestest.Span{{Trace: id, ID: "a", Kind: 1, Attrs: span}}}}
	}
	type a = tracestest.Attrs
	r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: []trace{
		one("1", a{}, a{"gen_ai.agent.name": "Named", "gen_ai.operation.name": "chat"}),
		one("2", a{"gen_ai.main_agent.name": "Main"}, a{"gen_ai.operation.name": "chat", "gen_ai.request.model": "m"}),
		one("3", a{}, a{"ai.telemetry.functionId": "function", "ai.operationId": "ai.generateText"}),
		one("4", a{}, a{"gen_ai.operation.name": "invoke_agent"}),
		one("5", a{}, a{"openinference.span.kind": "AGENT", "agent.name": "ByName"}),
		one("6", a{}, a{"openinference.span.kind": "AGENT", "graph.node.name": "ByNode"}),
		one("7", a{}, a{"openinference.span.kind": "AGENT"}),
		one("8", a{}, a{"traceloop.span.kind": "agent", "traceloop.entity.name": "entity"}),
		one("9", a{}, a{"gen_ai.operation.name": "chat", "gen_ai.request.model": "m"}), // of no agent
	}}})
	var got []string
	for id := range r.Agents() {
		got = append(got, id)
	}
	slices.Sort(got)
	if want := []string{"svc1/Named", "svc2/Main", "svc3/function", "svc4/svc4", "svc5/ByName", "svc6/ByNode", "svc7/svc7", "svc8/entity"}; !slices.Equal(got, want) {
		t.Errorf("agents = %v, want %v", got, want)
	}
}

func TestSync_MoreTracesThanItReads(t *testing.T) {
	small := defaultLimits
	small.each = 4
	names := func(r storetest.Result) []string {
		var all []string
		for id := range r.Agents() {
			all = append(all, id)
		}
		slices.Sort(all)
		return all
	}
	t.Run("an agent that rarely runs beside a busy one", func(t *testing.T) {
		busy := often("shop", "Busy", 300, 10*time.Minute)
		r, server := run(t, setup{limits: small, fixture: tracestest.Fixture{Traces: append(busy, storetest.Agent("fff", "shop", "Rare", "quote", 5*day))}})
		if got := names(r); !slices.Equal(got, []string{"shop/Busy", "shop/Rare"}) {
			t.Errorf("agents = %v", got)
		}
		r.WantGaps(older)
		wantSeen(t, r, "Busy", 10*time.Minute, time.Hour)
		// One for the busy agent, one for any run in its service, and three to go
		// back as far as the other.
		if n := len(asked(server, pathSearch, "q")); n != 5 {
			t.Errorf("%d searches, want 5", n)
		}
		if n := len(asked(server, tracePath, "")); n > 12 {
			t.Errorf("%d traces asked for", n)
		}
	})
	t.Run("an agent that was busy until some days ago", func(t *testing.T) {
		r, server := run(t, setup{limits: small, fixture: tracestest.Fixture{Traces: often("shop", "Busy", 300, 3*day)}})
		r.WantGaps(older)
		wantSeen(t, r, "Busy", 3*day, 8*time.Hour)
		if n := len(asked(server, pathSearch, "q")); n > 2*(3+4) {
			t.Errorf("%d searches", n)
		}
	})
	t.Run("just as many as it reads", func(t *testing.T) {
		r, _ := run(t, setup{limits: small, fixture: tracestest.Fixture{Traces: often("shop", "Busy", 4, 0)}})
		r.WantAgents(map[string][]string{"shop/Busy": {"tool_0", "tool_1", "tool_2", "tool_3"}})
		r.WantGaps(older) // there might be more: Tempo does not say
	})
	t.Run("one fewer", func(t *testing.T) {
		r, _ := run(t, setup{limits: small, fixture: tracestest.Fixture{Traces: often("shop", "Busy", 3, 0)}})
		r.WantAgents(map[string][]string{"shop/Busy": {"tool_0", "tool_1", "tool_2"}})
		r.WantGaps()
	})
	t.Run("just as many, of which a search gives two once more", func(t *testing.T) {
		all := append(often("shop", "Busy", 2, 0), often("shop", "Busy too", 2, 6*day)...)
		for _, one := range all[2:] {
			one[0].Spans[0].Attrs["gen_ai.agent.name"] = "Busy"
		}
		r, _ := run(t, setup{limits: small, fixture: tracestest.Fixture{Traces: all}})
		r.WantAgents(map[string][]string{"shop/Busy": {"tool_0", "tool_1"}})
		r.WantGaps() // as the search asks for so many more, it is clear that there are no others
	})
	t.Run("the first of each agent before the second of any", func(t *testing.T) {
		few := defaultLimits
		few.traces = 3
		all := slices.Concat(often("a", "A", 5, 0), often("b", "B", 5, 0), often("c", "C", 5, 0))
		r, _ := run(t, setup{limits: few, fixture: tracestest.Fixture{Traces: all}})
		r.WantAgents(map[string][]string{"a/A": {"tool_0"}, "b/B": {"tool_0"}, "c/C": {"tool_0"}})
		r.WantGaps(older, notAsked+connector.CodeLimitReached) // runs with no name, in two of the services
	})
	t.Run("more agents than it looks for", func(t *testing.T) {
		few := defaultLimits
		few.asks = 3
		all := []trace{named("9", "zoo", "Keeper")}
		for i := range 5 {
			all = append(all, named(strconv.Itoa(i+1), "a", "A"+strconv.Itoa(i)))
		}
		r, _ := run(t, setup{limits: few, fixture: tracestest.Fixture{Traces: all}})
		// The many of one service do not keep the one of another out.
		if got := names(r); !slices.Equal(got, []string{"a/A0", "a/A1", "zoo/Keeper"}) {
			t.Errorf("agents = %v", got)
		}
		r.WantGaps(notAsked + connector.CodeLimitReached)
	})
	t.Run("more services than it asks for names", func(t *testing.T) {
		few := defaultLimits
		few.asks = 2
		r, _ := run(t, setup{limits: few, fixture: tracestest.Fixture{Traces: []trace{storetest.Agent("1", "a", "A", "x", 0),
			storetest.Agent("2", "b", "B", "x", 0), storetest.Agent("3", "c", "C", "x", 0)}}})
		if got := names(r); !slices.Equal(got, []string{"a/A", "b/B"}) {
			t.Errorf("agents = %v", got)
		}
		r.WantGaps(notAsked + connector.CodeLimitReached)
	})
	t.Run("more names than anyone has agents", func(t *testing.T) {
		few := defaultLimits
		few.asks = 3
		many := func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if !strings.HasSuffix(r.URL.Path, "/values") {
				return false
			}
			list := []map[string]string{}
			for i := range 5000 {
				list = append(list, map[string]string{"type": "string", "value": fmt.Sprintf("n%04d", i)})
			}
			tracestest.JSON(w, 200, map[string]any{"tagValues": list})
			return true
		}
		r, server := run(t, setup{limits: few, fixture: tracestest.Fixture{Answer: many}})
		r.WantGaps(notAsked+connector.CodeLimitReached, lost, traces.GapNoSpans+"="+connector.CodeNotVisible)
		if n := len(asked(server, "/api/v2/search/tag/", "q")); n != 6+3 {
			t.Errorf("%d lists asked for, want one for each sign and one for each of 3 services", n)
		}
		// What is kept of a list does not grow with it.
		s := fake.NewServer(tracestest.Fixture{Now: connectortest.Now, Answer: many})
		defer s.Close()
		store, err := tracestore.Open(connectortest.Input(map[string]string{"url": s.URL}, nil), api, nil)
		if err != nil {
			t.Fatal(err)
		}
		p := &pass{server: store, limits: few, from: connectortest.Now.Add(-day), to: connectortest.Now, out: &connector.Output{}}
		if names := p.values(t.Context(), "span.", "gen_ai.agent.name"); !slices.Equal(names, []string{"n0000", "n0001", "n0002", "n0003"}) {
			t.Errorf("%d names kept", len(names))
		}
	})
	t.Run("a list that Tempo ended at its own limit", func(t *testing.T) {
		// Ids that are new for each run fill it, so a real name can be among the rest.
		full := func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != "/api/v2/search/tag/span.graph.node.id/values" {
				return false
			}
			list := []map[string]string{}
			for i := range 1_000_000 / len("string5b1c9f0e-3d2a-4c1b-9e8f-000000000000") {
				list = append(list, map[string]string{"type": "string", "value": fmt.Sprintf("5b1c9f0e-3d2a-4c1b-9e8f-%012d", i)})
			}
			tracestest.JSON(w, 200, map[string]any{"tagValues": list})
			return true
		}
		run1 := tracestest.Span{ID: "a", Kind: 1, Attrs: tracestest.Attrs{"openinference.span.kind": "AGENT", "agent.name": "Planner"}}
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: []trace{{{Resource: tracestest.Service("svc"), Spans: []tracestest.Span{run1}}}}, Answer: full}})
		r.WantAgents(map[string][]string{"svc/Planner": {}})
		r.WantGaps(notAsked + connector.CodeLimitReached)
	})
	t.Run("more spans than it keeps, before it is through", func(t *testing.T) {
		tiny := defaultLimits
		tiny.Spans = 3
		r, _ := run(t, setup{limits: tiny, fixture: tracestest.Fixture{Traces: slices.Concat(often("a", "A", 1, 0), often("b", "B", 1, 0), often("c", "C", 1, 0))}})
		if got := names(r); !slices.Equal(got, []string{"a/A", "b/B"}) {
			t.Errorf("agents = %v", got)
		}
		r.WantGaps(older, notAsked+connector.CodeLimitReached)
	})
	t.Run("more spans than it keeps", func(t *testing.T) {
		tiny := defaultLimits
		tiny.Spans = 3
		r, server := run(t, setup{limits: tiny, fixture: tracestest.Fixture{Traces: often("shop", "Busy", 6, 0)}})
		if got := names(r); !slices.Equal(got, []string{"shop/Busy"}) {
			t.Errorf("agents = %v", got)
		}
		r.WantGaps(older)
		if n := len(asked(server, tracePath, "")); n != 2 {
			t.Errorf("%d traces asked for, want 2", n)
		}
	})
}

func TestSync_LooksBackAsFarAsItIsTold(t *testing.T) {
	keep := []trace{storetest.Agent("1", "bot", "Now", "a", time.Hour), storetest.Agent("2", "bot", "LastWeek", "b", 6*day),
		storetest.Agent("3", "bot", "LastMonth", "c", 20*day), storetest.Agent("4", "bot", "Now", "d", 10*day)}
	for days, want := range map[string]map[string][]string{
		"1":  {"bot/Now": {"a"}},
		"":   {"bot/Now": {"a"}, "bot/LastWeek": {"b"}},
		"30": {"bot/Now": {"a", "d"}, "bot/LastWeek": {"b"}, "bot/LastMonth": {"c"}},
	} {
		t.Run(days+" days", func(t *testing.T) {
			// No question may cover more than a week, which the fake refuses.
			r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep}, Pass: storetest.Pass{Settings: map[string]string{"days": days}}})
			r.WantAgents(want)
			r.WantGaps()
			if !slices.ContainsFunc(r.Gaps, func(g connector.Gap) bool { return g.Name == tracestore.GapBeforeWindow }) {
				t.Error("what is older is always named")
			}
		})
	}
}

func TestSync_OddNames(t *testing.T) {
	names := []string{`He said "hi"`, `back\slash`, "two\nlines", "Kundenservice für Köln", "{ } || nil", "tab\there", "東京 agent"}
	for _, old := range []bool{false, true} {
		var all []trace
		for i, name := range names {
			all = append(all, named(strconv.Itoa(i+1), "my service", name), named("a"+strconv.Itoa(i+1), name, "Plain"))
		}
		all = append(all, named("ff", "my service", strings.Repeat("long ", 200)))
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: all, Old: old}})
		if n := len(r.Agents()); n != 2*len(names) {
			t.Errorf("old %v: %d agents, want %d: %v", old, n, 2*len(names), r.Agents())
		}
		if !slices.Contains(r.Gaps, connector.Gap{Name: connector.GapValuesLeftOut, Reason: connector.CodeValuesLeftOut}) {
			t.Errorf("old %v: gaps = %v", old, r.Gaps)
		}
	}
}

// Tempo lists what an agent is called as soon as it has a trace, and its search gives the
// trace some time later, or never when it was sent long after it ended. An agent that is
// not in the report for that is never passed over in silence.
func TestSync_ListedAndNotFound(t *testing.T) {
	// hide keeps the traces from a search that asks for this.
	hide := func(part string) func(http.ResponseWriter, *http.Request, int) bool {
		return func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != pathSearch || !strings.Contains(r.URL.Query().Get("q"), part) {
				return false
			}
			tracestest.JSON(w, 200, map[string]any{"traces": []any{}})
			return true
		}
	}
	unnamed := storetest.Agent("2", "b", "", "y", 0)
	keep := []trace{storetest.Agent("1", "a", "Early", "x", 0), storetest.Agent("2", "b", "Late", "y", 0)}
	same := []trace{named("1", "a", "Same"), named("2", "b", "Same")}
	for _, c := range []struct {
		name   string
		traces []trace
		old    bool
		hidden string
		agents map[string][]string
		gaps   []string
	}{
		{"one agent", keep, false, `"b"`, map[string][]string{"a/Early": {"x"}}, []string{lost}},
		{"all of them", keep, false, `{`, map[string][]string{}, []string{lost, traces.GapNoSpans + "=" + connector.CodeNotVisible}},
		{"a run with no name", []trace{keep[0], unnamed}, false, `"b"`, map[string][]string{"a/Early": {"x"}}, []string{lost}},
		{"one of two with the same name", same, false, `"b"`, map[string][]string{"a/Same": {"x"}}, []string{lost}},
		{"the name of an agent in another service, which an old version lists too",
			[]trace{storetest.Agent("1", "my shop", "Early", "x", 0), storetest.Agent("2", "my desk", "Late", "y", 0)}, true, "none",
			map[string][]string{"my desk/Late": {"y"}, "my shop/Early": {"x"}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: c.traces, Old: c.old, Answer: hide(c.hidden)}})
			r.WantGaps(c.gaps...)
			if len(c.agents) != len(r.Agents()) {
				t.Errorf("agents = %v, want %v", r.Agents(), c.agents)
			}
		})
	}
}

// Tempo files a trace that was sent long after it ended under the time it came. A question
// finds it only when it covers that time and the one of the trace.
func TestSync_TracesThatCameLate(t *testing.T) {
	late := func(w http.ResponseWriter, r *http.Request, _ int) bool {
		if r.URL.Path != pathSearch || r.URL.Query().Get("end") == strconv.FormatInt(connectortest.Now.Unix(), 10) {
			return false
		}
		tracestest.JSON(w, 200, map[string]any{"traces": []any{}})
		return true
	}
	for _, days := range []string{"7", "30"} {
		r, server := run(t, setup{fixture: tracestest.Fixture{Answer: late, Traces: []trace{
			storetest.Agent("1", "a", "Hours", "x", 5*time.Hour), storetest.Agent("2", "b", "Days", "y", 3*day)}},
			Pass: storetest.Pass{Settings: map[string]string{"days": days}}})
		r.WantAgents(map[string][]string{"a/Hours": {"x"}, "b/Days": {"y"}})
		r.WantGaps()
		for _, u := range server.Asked() {
			from, _ := strconv.ParseInt(u.Query().Get("start"), 10, 64)
			to, _ := strconv.ParseInt(u.Query().Get("end"), 10, 64)
			if time.Duration(to-from)*time.Second > oneQuestion {
				t.Errorf("%s days: asked for more than a week: %v", days, u)
			}
		}
	}
	// Of more than one search gives, the newest is still looked for.
	small := defaultLimits
	small.each = 4
	r, _ := run(t, setup{limits: small, fixture: tracestest.Fixture{Answer: late, Traces: often("shop", "Busy", 40, 2*time.Hour)}})
	r.WantGaps(older)
	wantSeen(t, r, "Busy", 2*time.Hour, time.Hour)
}

// OpenInference can give an agent's name twice, and the id of its node can be new for each
// run. Neither is one more agent to look for.
func TestSync_NamesThatAreNoOtherAgent(t *testing.T) {
	var all []trace
	for i := range 10 {
		all = append(all, trace{{Resource: tracestest.Service("svc"), Spans: []tracestest.Span{{Trace: strconv.Itoa(i + 1), ID: "a", Kind: 1, Attrs: tracestest.Attrs{
			"openinference.span.kind": "AGENT", "agent.name": "Planner", "graph.node.name": "Planner", "graph.node.id": fmt.Sprintf("5b1c9f0e-3d2a-4c1b-9e8f-%012d", i)}}}}})
	}
	few := defaultLimits
	few.asks = 2
	r, server := run(t, setup{limits: few, fixture: tracestest.Fixture{Traces: all}})
	r.WantAgents(map[string][]string{"svc/Planner": {}})
	r.WantGaps()
	const run = `{ resource.service.name = "svc" && span.openinference.span.kind = "AGENT"`
	searches := slices.Compact(slices.Sorted(slices.Values(asked(server, pathSearch, "q"))))
	if want := []string{run + ` && span.agent.name = "Planner" }`, run + ` }`}; !slices.Equal(searches, want) {
		t.Errorf("searches:\n%s", strings.Join(searches, "\n"))
	}
}

func TestSync_NoAgents(t *testing.T) {
	t.Run("an empty server", func(t *testing.T) {
		r, _ := run(t, setup{})
		r.WantGaps(traces.GapNoSpans + "=" + connector.CodeNotVisible)
	})
	t.Run("traces, and none of an agent", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: []trace{storetest.Web("1", "shop", 0)}}})
		r.WantAgents(map[string][]string{})
		r.WantGaps(traces.GapNotRecognized + "=" + connector.CodeNotVisible)
	})
}

// refuse answers what is asked for under a path with a status.
func refuse(path string, status int, text string) func(http.ResponseWriter, *http.Request, int) bool {
	return func(w http.ResponseWriter, r *http.Request, _ int) bool {
		if !strings.HasPrefix(r.URL.Path, path) {
			return false
		}
		http.Error(w, text+" "+tracestest.Planted, status)
		return true
	}
}

func TestSync_WhatCannotBeRead(t *testing.T) {
	keep := []trace{storetest.Agent("1", "a", "A", "x", 0), storetest.Agent("2", "b", "B", "y", 0), storetest.Agent("3", "c", "C", "z", 0), storetest.Agent("4", "d", "D", "z", 0)}
	three := map[string][]string{"b/B": {"y"}, "c/C": {"z"}, "d/D": {"z"}}
	for _, c := range []struct {
		name       string
		answer     func(http.ResponseWriter, *http.Request, int) bool
		code, says string // when nothing is read
		gap        string // when the rest is
		requests   int
	}{
		{"no Tempo there", refuse("/", 404, "page"), connector.CodeProviderError, "no Tempo API at the url setting", "", 1},
		{"days that one question may not cover", refuse("/", 400, "range specified by start and end exceeds 24h0m0s."), connector.CodeNotConnected, "smaller number in the days setting", "", 1},
		{"a server in trouble", refuse("/", 500, "it broke"), connector.CodeProviderError, "had an error", "", 3},
		{"a version that does not give traces this way", refuse(tracePath, 404, "404 page not found"), connector.CodeProviderError, "needs Tempo 2.6 or later", "", 0},
		{"no right to read a trace", refuse(tracePath, 403, "no"), connector.CodeMissingPermission, "lacks a permission", "", 0},
		{"no right to search", refuse(pathSearch, 403, "no"), connector.CodeMissingPermission, "lacks a permission", "", 0},
		{"one trace that is gone", refuse(tracePath+"1", 404, "trace not found"), "", "", unreadable + connector.CodePartial, 0},
		{"one trace that is gone, as older versions say it", func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != tracePath+"1" {
				return false
			}
			tracestest.JSON(w, 200, map[string]any{"trace": map[string]any{}, "metrics": map[string]any{}})
			return true
		}, "", "", unreadable + connector.CodePartial, 0},
		{"one trace that breaks the server", refuse(tracePath+"1", 500, "it broke"), "", "", unreadable + connector.CodeProviderError, 0},
		{"the search for one agent", func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != pathSearch || !strings.Contains(r.URL.Query().Get("q"), `"a"`) {
				return false
			}
			http.Error(w, "it broke "+tracestest.Planted, 500)
			return true
		}, "", "", unreadable + connector.CodeProviderError, 0},
		{"the names of one service", func(w http.ResponseWriter, r *http.Request, n int) bool {
			if !strings.HasSuffix(r.URL.Path, "/values") || !strings.Contains(r.URL.Query().Get("q"), `"a"`) {
				return false
			}
			http.Error(w, "it broke "+tracestest.Planted, 500)
			return true
		}, "", "", notAsked + connector.CodeProviderError, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, server := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: c.answer}})
			if c.gap == "" {
				r.WantProblem(c.code, c.says)
			} else {
				got := r.Agents()
				delete(got, "a/A") // found all the same when only its name was not given
				if fmt.Sprint(got) != fmt.Sprint(three) {
					t.Errorf("agents = %v, want %v", got, three)
				}
				r.WantGaps(c.gap)
			}
			if n := len(server.Asked()); c.requests > 0 && n != c.requests {
				t.Errorf("%d requests, want %d", n, c.requests)
			}
		})
	}
	t.Run("a web page", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Page: "<!doctype html>" + tracestest.Planted}})
		r.WantProblem(connector.CodeProviderError, "no Tempo API at the url setting")
	})
	t.Run("a trace of which a part is given", func(t *testing.T) {
		part := func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != tracePath+"1" {
				return false
			}
			fake.Give(w, tracestest.Protobuf(connectortest.Now, keep[0]...), "PARTIAL")
			return true
		}
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: part}})
		r.WantAgents(map[string][]string{"a/A": {"x"}, "b/B": {"y"}, "c/C": {"z"}, "d/D": {"z"}})
		r.WantGaps(unreadable + connector.CodePartial)
	})
	t.Run("traces larger than one run reads", func(t *testing.T) {
		all := keep[2:]
		for _, id := range []string{"5", "6", "7", "8"} {
			all = append(all, append(storetest.Agent(id, "a"+id, "Large", "x", 0), storetest.Agent(id, "b", "Large", "x", 0)...))
		}
		one, _ := json.Marshal(tracestest.Protobuf(connectortest.Now, keep[0]...))
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: all}, Pass: storetest.Pass{MaxBody: int64(3 * len(one) / 2)}})
		r.WantAgents(map[string][]string{"c/C": {"z"}, "d/D": {"z"}})
		r.WantGaps(unreadable + connector.CodeLimitReached)
	})
	t.Run("answers that are not as documented", func(t *testing.T) {
		for path, answer := range map[string]string{
			pathSearch:            `{"traces":{}}`,
			"/api/v2/search/tag/": `{"tagValues":"none"}`,
			tracePath + "1":       `{"trace":{"resourceSpans":{}}}`,
		} {
			odd := func(w http.ResponseWriter, r *http.Request, _ int) bool {
				if !strings.HasPrefix(r.URL.Path, path) {
					return false
				}
				_, _ = w.Write([]byte(answer))
				return true
			}
			r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: odd}})
			if r.Status != connector.StatusPartial || !slices.Contains(r.Gaps, connector.Gap{Name: tracestore.GapUnreadable, Reason: connector.CodePartial}) {
				t.Errorf("%s: status %s, gaps %v", answer, r.Status, r.Gaps)
			}
		}
	})
	t.Run("an id that is none", func(t *testing.T) {
		odd := func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != pathSearch {
				return false
			}
			tracestest.JSON(w, 200, map[string]any{"traces": []any{map[string]any{"traceID": "../../config"}, map[string]any{"traceID": "2"}}})
			return true
		}
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: keep[:2], Answer: odd}})
		r.WantGaps(unreadable + connector.CodePartial)
		for _, u := range server.Asked() {
			if strings.Contains(u.Path, "config") {
				t.Errorf("asked for %s", u.Path)
			}
		}
	})
}

func TestSync_StopsWhenThePassEnds(t *testing.T) {
	keep := []trace{storetest.Agent("1", "a", "First", "x", 0), storetest.Agent("2", "b", "Second", "y", 0)}
	t.Run("no time left", func(t *testing.T) {
		slow := func(_ http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Path != tracePath+"2" {
				return false
			}
			<-r.Context().Done()
			return true
		}
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: slow}, Pass: storetest.Pass{Timeout: time.Second}})
		r.WantAgents(map[string][]string{"a/First": {"x"}})
		r.WantGaps("pass-timeout=" + connector.CodeTimeout)
	})
	t.Run("no requests left", func(t *testing.T) {
		full := fake.NewServer(tracestest.Fixture{Now: connectortest.Now, Traces: keep})
		defer full.Close()
		pass := func(requests int) *connector.Output {
			o := connectortest.Options()
			o.Budgets = []connector.Budget{{API: api, Requests: requests}}
			in := connectortest.Input(map[string]string{"url": full.URL}, nil)
			in.Client = connector.NewClient(o)
			out, err := New().Sync(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		pass(100)
		first := slices.IndexFunc(full.Asked(), func(u *url.URL) bool { return strings.HasPrefix(u.Path, tracePath) }) + 1
		out := pass(first)
		for _, gap := range []string{tracestore.GapUnreadable, GapNotLookedFor} {
			if len(out.Observations) != 1 || !slices.Contains(out.Gaps, connector.Gap{Name: gap, Reason: connector.CodeBudgetSpent}) {
				t.Errorf("%d agents, gaps %v", len(out.Observations), out.Gaps)
			}
		}
	})
}
