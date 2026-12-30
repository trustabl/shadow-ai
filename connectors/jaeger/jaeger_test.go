package jaeger

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/trustabl/shadow-ai/connectors/internal/tracestore/storetest"
	fake "github.com/trustabl/shadow-ai/connectors/jaeger/jaegertest"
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

const (
	older   = traces.GapOlderTraces + "=" + connector.CodeLimitReached
	notRead = GapServicesNotRead + "="
)

func TestInfo(t *testing.T) {
	info := New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Category != connector.CategoryTelemetry || info.Tested != (connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted}) {
		t.Errorf("info = %+v", info)
	}
}

func TestSync(t *testing.T) {
	r, server := run(t, setup{fixture: tracestest.Fixture{Traces: storetest.Sample()}})
	r.WantSample()
	r.WantGaps()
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

// Coding agents send traces of themselves, and each program is one agent.
func TestSync_CodingAgents(t *testing.T) {
	r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: tracestest.Coding()}})
	r.WantCodingAgents()
}

func TestSync_SignsIn(t *testing.T) {
	keep := []trace{storetest.Agent("1", "bot", "Triage", "search", 0)}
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
			r, _ := run(t, setup{fixture: tracestest.Fixture{SignIn: c.takes, Traces: keep}, Pass: storetest.Pass{Credential: c.credential}})
			if c.code == "" {
				r.WantAgents(map[string][]string{"bot/Triage": {"search"}})
				r.WantGaps()
			} else {
				r.WantProblem(c.code, c.says)
			}
		})
	}
}

func TestSync_ServerWithTenants(t *testing.T) {
	r, _ := run(t, setup{fixture: tracestest.Fixture{Tenant: "team-a"}})
	r.WantProblem(connector.CodeNotConnected, "names no tenant")
}

// busy is a service whose agent runs once among many other requests, and was last seen
// before the newest traces.
func busy(more ...trace) []trace {
	all := []trace{storetest.Agent("ff", "shop", "Pricing", "quote", 48*time.Hour)}
	for i := range 9 {
		all = append(all, storetest.Web(strconv.Itoa(i+1), "shop", time.Duration(i)*time.Minute))
	}
	return append(all, more...)
}

func TestSync_MoreTracesThanItReads(t *testing.T) {
	small := defaultLimits
	small.each = 4
	t.Run("asks again for those of agents", func(t *testing.T) {
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: busy()}, limits: small})
		r.WantAgents(map[string][]string{"shop/Pricing": {"quote"}})
		r.WantGaps(older)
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
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: busy(busy2()...), Old: true}, limits: small})
		// What it holds is not known, which is never "no agents".
		r.WantAgents(map[string][]string{})
		r.WantGaps(older, traces.GapNotRecognized+"="+connector.CodeNotVisible)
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
		keep := append(busy(busy2()...), storetest.Agent("fe", "zoo", "Keeper", "feed", 0))
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: refuse}, limits: small})
		// The services after it are read all the same.
		r.WantAgents(map[string][]string{"zoo/Keeper": {"feed"}})
		r.WantGaps(older, tracestore.GapUnreadable+"="+connector.CodeProviderError)
		if wishes != maxMisses {
			t.Errorf("%d wishes, want %d", wishes, maxMisses)
		}
	})
	t.Run("just as many as it asks for", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: busy()[:4]}, limits: small})
		r.WantGaps(older)
	})
	t.Run("one fewer", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: busy()[:3]}, limits: small})
		r.WantAgents(map[string][]string{"shop/Pricing": {"quote"}})
		r.WantGaps()
	})
	t.Run("more spans than it keeps", func(t *testing.T) {
		tiny := defaultLimits
		tiny.Spans = 3
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: busy(busy2()...)}, limits: tiny})
		r.WantGaps(older, notRead+connector.CodeLimitReached, traces.GapNotRecognized+"="+connector.CodeNotVisible)
		if n := len(server.Asked()); n != 2 {
			t.Errorf("%d requests, want 2: it is full after the first service", n)
		}
	})
	t.Run("more services than it asks about", func(t *testing.T) {
		one := defaultLimits
		one.services = 1
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: []trace{storetest.Agent("1", "a", "A", "x", 0), storetest.Agent("2", "b", "B", "y", 0)}}, limits: one})
		r.WantAgents(map[string][]string{"a/A": {"x"}})
		r.WantGaps(notRead + connector.CodeLimitReached)
	})
}

// busy2 is the same as busy for another service.
func busy2() []trace {
	var all []trace
	for i := range 9 {
		all = append(all, storetest.Web("a"+strconv.Itoa(i+1), "warehouse", time.Duration(i)*time.Minute))
	}
	return all
}

// long is a trace with n spans of one service.
func long(id, service string, n int, ago time.Duration) trace {
	t := storetest.Web(id, service, ago)
	for i := range n - 1 {
		more := t[0].Spans[0]
		more.ID = "b" + strconv.Itoa(i)
		t[0].Spans = append(t[0].Spans, more)
	}
	return t
}

// With Cassandra as its storage, Jaeger gives fewer traces than it is asked for when they
// are long, and does not say that there are more.
func TestSync_LongTraces(t *testing.T) {
	small := defaultLimits
	small.each = 4
	// The agent ran once, before the long traces.
	keep := []trace{storetest.Agent("ff", "shop", "Pricing", "quote", 48*time.Hour), long("1", "shop", 6, 0), long("2", "shop", 6, time.Hour)}
	for _, cassandra := range []bool{false, true} {
		t.Run(fmt.Sprintf("all of them, Cassandra %v", cassandra), func(t *testing.T) {
			r, server := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Cassandra: cassandra}, limits: small})
			r.WantAgents(map[string][]string{"shop/Pricing": {"quote"}})
			r.WantGaps()
			if n := len(server.Asked()); n != 3 {
				t.Errorf("%d requests, want 3: the services, the newest traces and once more for many", n)
			}
		})
	}
	small.wide = 5
	longer := append(keep, long("3", "shop", 6, 2*time.Hour))
	t.Run("more than it may ask for", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: longer, Cassandra: true}, limits: small})
		// Those with an agent's run are asked for by themselves.
		r.WantAgents(map[string][]string{"shop/Pricing": {"quote"}})
		r.WantGaps(older)
	})
	t.Run("a server that does not give many", func(t *testing.T) {
		for name, answer := range map[string]func(http.ResponseWriter, *http.Request, int) bool{
			"breaks": fail("", 500, small.each),
			"stops":  fail("", 400, small.each),
		} {
			wide := 0
			count := func(w http.ResponseWriter, r *http.Request, n int) bool {
				if answer(w, r, n) {
					wide++
					return true
				}
				return false
			}
			both := append(longer, long("4", "zoo", 6, 0), long("5", "zoo", 6, 0))
			r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: both, Cassandra: true, Answer: count}, limits: small})
			r.WantAgents(map[string][]string{"shop/Pricing": {"quote"}})
			r.WantGaps(older)
			if wide != 1 {
				t.Errorf("%s: %d questions for many, want 1 for the whole server", name, wide)
			}
		}
	})
}

func TestSync_LooksBackAsFarAsItIsTold(t *testing.T) {
	keep := []trace{storetest.Agent("1", "bot", "Now", "a", time.Hour), storetest.Agent("2", "bot", "LastWeek", "b", 6*24*time.Hour), storetest.Agent("3", "bot", "LastMonth", "c", 20*24*time.Hour)}
	for days, want := range map[string]map[string][]string{
		"1":  {"bot/Now": {"a"}},
		"":   {"bot/Now": {"a"}, "bot/LastWeek": {"b"}},
		"30": {"bot/Now": {"a"}, "bot/LastWeek": {"b"}, "bot/LastMonth": {"c"}},
	} {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep}, Pass: storetest.Pass{Settings: map[string]string{"days": days}}})
		r.WantAgents(want)
		if !slices.ContainsFunc(r.Gaps, func(g connector.Gap) bool { return g.Name == tracestore.GapBeforeWindow }) {
			t.Error("what is older is always named")
		}
	}
}

func TestSync_NoAgents(t *testing.T) {
	t.Run("an empty server", func(t *testing.T) {
		r, _ := run(t, setup{})
		r.WantGaps(traces.GapNoSpans + "=" + connector.CodeNotVisible)
	})
	t.Run("a service with no trace of late, which Jaeger answers with a 404", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: []trace{storetest.Web("1", "shop", 20*24*time.Hour)}}})
		r.WantGaps(traces.GapNoSpans + "=" + connector.CodeNotVisible)
	})
	t.Run("traces, and none of an agent", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: []trace{storetest.Web("1", "shop", 0)}}})
		r.WantGaps(traces.GapNotRecognized + "=" + connector.CodeNotVisible)
	})
}

func TestSync_NoJaegerThere(t *testing.T) {
	for name, c := range map[string]tracestest.Fixture{
		"a web page": {Page: "<!doctype html><title>Jaeger UI</title>" + tracestest.Planted},
		"another server": {Answer: func(w http.ResponseWriter, _ *http.Request, _ int) bool {
			http.NotFound(w, nil)
			return true
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := run(t, setup{fixture: c})
			r.WantProblem(connector.CodeProviderError, noAPI)
		})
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
	keep := []trace{storetest.Agent("1", "bot", "Triage", "search", 0), storetest.Agent("2", "shop", "Pricing", "quote", 0), storetest.Web("3", "web", 0)}
	both := map[string][]string{"bot/Triage": {"search"}, "shop/Pricing": {"quote"}}
	t.Run("one service", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: fail("shop", 500, 0)}})
		r.WantAgents(map[string][]string{"bot/Triage": {"search"}})
		r.WantGaps(tracestore.GapUnreadable + "=" + connector.CodeProviderError)
	})
	t.Run("a service whose traces are too much for the server until fewer are asked for", func(t *testing.T) {
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: fail("shop", 500, 25)}})
		r.WantAgents(both)
		r.WantGaps()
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
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep[:1], Answer: slow}, Pass: storetest.Pass{RequestTimeout: 200 * time.Millisecond}})
		r.WantAgents(map[string][]string{"bot/Triage": {"search"}})
		r.WantGaps()
	})
	t.Run("an answer larger than one run reads", func(t *testing.T) {
		all := busy()
		one, _ := json.Marshal(tracestest.OTLP(connectortest.Now, storetest.Web("1", "shop", 0)...))
		// Room for two of these traces.
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: all}, Pass: storetest.Pass{MaxBody: int64(5 * len(one) / 2)}})
		r.WantAgents(map[string][]string{"shop/Pricing": {"quote"}})
		r.WantGaps(older)
	})
	t.Run("a trace larger than one run reads", func(t *testing.T) {
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep[:1]}, Pass: storetest.Pass{MaxBody: 100}})
		r.WantProblem(connector.CodeProviderError, "larger")
	})
	t.Run("an answer that is not as documented", func(t *testing.T) {
		odd := func(w http.ResponseWriter, r *http.Request, _ int) bool {
			if r.URL.Query().Get("query.service_name") != "shop" {
				return false
			}
			tracestest.JSON(w, 200, map[string]any{"result": map[string]any{"resourceSpans": map[string]any{}}})
			return true
		}
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: odd}})
		r.WantAgents(map[string][]string{"bot/Triage": {"search"}})
		r.WantGaps(tracestore.GapUnreadable + "=" + connector.CodePartial)
	})
	t.Run("a server that stops answering", func(t *testing.T) {
		all := []trace{storetest.Agent("1", "a", "First", "x", 0)}
		for i := range 5 {
			all = append(all, storetest.Agent(strconv.Itoa(i+2), "b"+strconv.Itoa(i), "Later", "y", 0))
		}
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: all, Answer: func(w http.ResponseWriter, _ *http.Request, n int) bool {
			if n > 2 {
				fake.Refuse(w, 403, "no more")
			}
			return n > 2
		}}})
		r.WantAgents(map[string][]string{"a/First": {"x"}})
		r.WantGaps(tracestore.GapUnreadable+"="+connector.CodeMissingPermission, notRead+connector.CodeMissingPermission)
		if n := len(server.Asked()); n != 2+maxMisses {
			t.Errorf("%d requests, want %d", n, 2+maxMisses)
		}
	})
	t.Run("no service, so the server is left alone", func(t *testing.T) {
		r, server := run(t, setup{fixture: tracestest.Fixture{Traces: append(keep, storetest.Web("4", "z1", 0), storetest.Web("5", "z2", 0)), Answer: fail("", 403, 0)}})
		r.WantProblem(connector.CodeMissingPermission, "lacks a permission")
		if n := len(server.Asked()); n != 1+maxMisses {
			t.Errorf("%d requests, want %d", n, 1+maxMisses)
		}
	})
}

func TestSync_StopsWhenThePassEnds(t *testing.T) {
	keep := []trace{storetest.Agent("1", "a", "First", "x", 0), storetest.Agent("2", "b", "Second", "y", 0)}
	t.Run("no time left", func(t *testing.T) {
		slow := func(_ http.ResponseWriter, r *http.Request, n int) bool {
			if n == 3 {
				<-r.Context().Done()
				return true
			}
			return false
		}
		r, _ := run(t, setup{fixture: tracestest.Fixture{Traces: keep, Answer: slow}, Pass: storetest.Pass{Timeout: time.Second}})
		r.WantAgents(map[string][]string{"a/First": {"x"}})
		r.WantGaps("pass-timeout=" + connector.CodeTimeout)
	})
	t.Run("no requests left", func(t *testing.T) {
		in := connectortest.Input(nil, nil)
		o := connectortest.Options()
		o.Budgets = []connector.Budget{{API: api, Requests: 2}}
		in.Client = connector.NewClient(o)
		server := fake.NewServer(tracestest.Fixture{Now: connectortest.Now, Traces: append(keep, storetest.Agent("3", "c", "Third", "z", 0))})
		defer server.Close()
		in.Settings = map[string]string{"url": server.URL}
		out, err := New().Sync(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		for _, gap := range []string{tracestore.GapUnreadable, GapServicesNotRead} {
			if len(out.Observations) != 1 || !slices.Contains(out.Gaps, connector.Gap{Name: gap, Reason: connector.CodeBudgetSpent}) {
				t.Errorf("%d agents, gaps %v", len(out.Observations), out.Gaps)
			}
		}
	})
}
