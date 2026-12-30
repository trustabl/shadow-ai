package traces

import (
	"maps"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func modelCall(id, parent, model string) testSpan {
	return testSpan{id: id, parent: parent, kind: 3, attrs: attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": model}}
}

func retrieval(id, parent, source string) testSpan {
	return testSpan{id: id, parent: parent, kind: 3, attrs: attrs{"gen_ai.operation.name": "retrieval", "gen_ai.data_source.id": source}}
}

// plain is a span of no family, such as a web request.
func plain(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 3, attrs: attrs{"http.request.method": "POST"}}
}

// openInferenceRun is an agent's run that names no agent.
func openInferenceRun(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"openinference.span.kind": "AGENT"}}
}

// step is a part of a workflow that is no agent.
func step(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"openinference.span.kind": "CHAIN"}}
}

func TestAgents_ACallBelongsToTheNearestAgentAbove(t *testing.T) {
	out := runLines(t, line(service("bot"),
		// A child ends first, so it is written first.
		toolCall("d", "c", "refund"),
		plain("c", "b"),
		modelCall("e", "b", "gpt-5"),
		agentRun("b", "a", "Billing"),
		toolCall("f", "a", "route"),
		agentRun("a", "", "Triage"),
	))
	wantAgents(t, out, map[string][]string{
		"bot/Billing": {"refund", "model:gpt-5"},
		"bot/Triage":  {"route"},
	})
	wantGaps(t, out)
	for what, want := range map[string]int{"spans read": 6, "spans tied": 5, "spans that name": 0, "spans not": 1} {
		if got := counted(out, what); got != want {
			t.Errorf("%s = %d, want %d", what, got, want)
		}
	}
}

// LangGraph puts an agent's tools beside its runs, under the graph.
func TestAgents_ACallBesideAnAgent(t *testing.T) {
	t.Run("belongs to the only agent of its workflow", func(t *testing.T) {
		out := runLines(t, line(service("research"),
			step("a", ""),
			openInferenceRun("b", "a"), modelCall("c", "b", "gpt-5"),
			step("d", "a"), toolCall("e", "d", "search_papers"),
			openInferenceRun("f", "a"),
		))
		wantAgents(t, out, map[string][]string{"research/research": {"search_papers", "model:gpt-5"}})
		wantGaps(t, out)
		if n := counted(out, "spans tied"); n != 6 {
			t.Errorf("spans tied = %d, want 6", n)
		}
	})
	t.Run("belongs to none of two", func(t *testing.T) {
		out := runLines(t, line(service("bot"),
			step("a", ""), toolCall("b", "a", "shared"),
			step("c", "a"), agentRun("d", "c", "Triage"), toolCall("e", "c", "route"),
			agentRun("f", "a", "Billing"),
		))
		wantAgents(t, out, map[string][]string{"bot/Triage": {"route"}, "bot/Billing": {}})
		wantGaps(t, out, GapWithoutAgent)
		if n := counted(out, "spans that name no agent"); n != 2 {
			t.Errorf("spans that name no agent = %d, want 2", n)
		}
	})
	t.Run("to a model or data is the workflow's own", func(t *testing.T) {
		out := runLines(t, line(service("rag"),
			step("a", ""), modelCall("b", "a", "gpt-5-nano"), retrieval("c", "a", "handbook"),
			step("d", "a"), modelCall("e", "d", "gpt-5-mini"),
			agentRun("f", "a", "Triage"), modelCall("1", "f", "gpt-5"),
			toolCall("2", "a", "search"), modelCall("3", "2", "embed-3"),
		))
		wantAgents(t, out, map[string][]string{"rag/Triage": {"search", "model:embed-3", "model:gpt-5"}})
		wantGaps(t, out, GapWithoutAgent)
		if tied, untied := counted(out, "spans tied"), counted(out, "spans that name no agent"); tied != 6 || untied != 3 {
			t.Errorf("tied = %d and untied = %d, want 6 and 3", tied, untied)
		}
	})
	t.Run("in the run of an agent nothing names is that one's", func(t *testing.T) {
		out := runLines(t, line(service(""), step("a", ""), openInferenceRun("b", "a"), toolCall("c", "b", "x"), agentRun("d", "a", "Triage")))
		wantAgents(t, out, map[string][]string{"unknown_service/Triage": {}})
		wantGaps(t, out, GapWithoutAgent, GapServicesNotNamed)
		if n := counted(out, "spans that name no agent"); n != 2 {
			t.Errorf("spans that name no agent = %d, want 2", n)
		}
	})
	t.Run("in the same web request is not the agent's", func(t *testing.T) {
		out := runLines(t, line(service("bot"), plain("a", ""), agentRun("b", "a", "Triage"), modelCall("c", "a", "gpt-5")))
		wantAgents(t, out, map[string][]string{"bot/Triage": {}})
		wantGaps(t, out, GapWithoutAgent)
	})
	t.Run("in another service's workflow is not the agent's", func(t *testing.T) {
		out := runLines(t, line(service("web"), step("a", ""), toolCall("b", "a", "charge")), line(service("bot"), agentRun("c", "a", "Triage")))
		wantAgents(t, out, map[string][]string{"bot/Triage": {}})
		wantGaps(t, out, GapWithoutAgent)
	})
}

// What surrounds the runs of agents and used nothing is no loss. A run of an agent
// that cannot be named is one, whatever it used.
func TestAgents_WhatIsLost(t *testing.T) {
	two := map[string][]string{"bot/Triage": {}, "bot/Billing": {}}
	for name, tc := range map[string]struct {
		service string
		around  testSpan
		alone   bool
		want    map[string][]string
		gaps    []string
	}{
		"a step around two agents":                   {"bot", step("a", ""), false, two, nil},
		"an unnamed run around two agents":           {"bot", openInferenceRun("a", ""), false, two, nil},
		"the same in a service with no name":         {"", openInferenceRun("a", ""), false, map[string][]string{"unknown_service/Triage": {}, "unknown_service/Billing": {}}, []string{GapServicesNotNamed}},
		"an unnamed run in a service with no name":   {"", openInferenceRun("a", ""), true, nil, []string{GapWithoutAgent}},
		"a step of a workflow with no agent, unused": {"bot", step("a", ""), true, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			spans := []testSpan{tc.around}
			if !tc.alone {
				spans = append(spans, agentRun("b", "a", "Triage"), agentRun("c", "a", "Billing"))
			}
			out := runLines(t, line(service(tc.service), spans...))
			wantAgents(t, out, tc.want)
			wantGaps(t, out, tc.gaps...)
		})
	}
}

func TestAgents_AcrossBatchesAndServices(t *testing.T) {
	call := toolCall("b", "a", "create_issue")
	call.kind, call.attrs["mcp.method.name"] = 3, "tools/call"
	served := toolCall("c", "b", "create_issue")
	served.kind, served.attrs["mcp.method.name"] = 2, "tools/call"
	out := runLines(t, line(service("github-mcp"), served, modelCall("d", "c", "gpt-5-mini")), line(service("bot"), call, agentRun("a", "", "Triage")))
	wantAgents(t, out, map[string][]string{"bot/Triage": {"create_issue", "mcp:github-mcp", "model:gpt-5-mini"}})
	wantGaps(t, out)
}

// The two sides of a call each have a span, and both can say which server it is.
func TestAgents_AnMCPServerHasOneName(t *testing.T) {
	for name, tc := range map[string]struct {
		call attrs
		want string
		gaps []string
	}{
		"the address the call says":              {attrs{"server.address": "weather.corp.test", "server.port": 8080}, "mcp:weather.corp.test:8080", nil},
		"the name a framework gives it":          {attrs{"microsoft.tool.server.name": "Weather"}, "mcp:Weather", nil},
		"a name with a space in it":              {attrs{"microsoft.tool.server.name": "Weather (EU)"}, "mcp:Weather-EU", nil},
		"its service's when the call says none":  {nil, "mcp:weather-server", nil},
		"its service's when the address is none": {attrs{"server.address": "/run/mcp.sock"}, "mcp:weather-server", []string{connector.GapValuesLeftOut}},
	} {
		t.Run(name, func(t *testing.T) {
			call := toolCall("b", "a", "forecast")
			call.kind, call.attrs["mcp.method.name"] = 3, "tools/call"
			maps.Copy(call.attrs, tc.call)
			served := toolCall("e", "d", "forecast")
			served.kind, served.attrs["mcp.method.name"] = 2, "tools/call"
			// The web request that carries the call has its own two spans.
			out := runLines(t, line(service("bot"), agentRun("a", "", "Triage"), call, plain("c", "b")),
				line(service("weather-server"), plain("d", "c"), served))
			wantAgents(t, out, map[string][]string{"bot/Triage": {"forecast", tc.want}})
			wantGaps(t, out, tc.gaps...)
		})
	}
}

// A path can say whose machine it is.
func TestAgents_AnMCPServerNamedByItsPath(t *testing.T) {
	call := toolCall("b", "a", "forecast")
	call.attrs["microsoft.tool.server.name"] = "/Users/dana/weather/server.js"
	out := runLines(t, line(service("bot"), agentRun("a", "", "Triage"), call))
	wantAgents(t, out, map[string][]string{"bot/Triage": {"forecast"}})
	wantGaps(t, out, connector.GapValuesLeftOut)
}

func TestAgents_AnotherServicesAgentIsItsOwn(t *testing.T) {
	out := runLines(t,
		line(service("bot"), agentRun("a", "", "Triage"), plain("b", "a")),
		// This service runs an agent and does not name it.
		line(service("billing"), openInferenceRun("c", "b"), toolCall("d", "c", "refund")),
	)
	wantAgents(t, out, map[string][]string{"bot/Triage": {}, "billing/billing": {"refund"}})
}

func TestAgents_ARunWithNoName(t *testing.T) {
	t.Run("has its service's name", func(t *testing.T) {
		out := runLines(t, line(service("bot"), openInferenceRun("a", ""), toolCall("b", "a", "search")))
		wantAgents(t, out, map[string][]string{"bot/bot": {"search"}})
		wantGaps(t, out)
	})
	t.Run("around named agents is none of its own", func(t *testing.T) {
		out := runLines(t, line(service("bot"), openInferenceRun("a", ""), agentRun("b", "a", "Triage"), toolCall("c", "b", "search")))
		wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
		wantGaps(t, out)
		if n := counted(out, "spans tied"); n != 3 {
			t.Errorf("spans tied = %d, want 3", n)
		}
	})
	t.Run("inside a named agent is that agent", func(t *testing.T) {
		out := runLines(t, line(service("bot"), agentRun("a", "", "Triage"), openInferenceRun("b", "a"), toolCall("c", "b", "search")))
		wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
	})
	t.Run("in a service with no name is not known", func(t *testing.T) {
		for _, name := range []string{"", "unknown_service", "unknown_service:python"} {
			out := runLines(t, line(service(name), openInferenceRun("a", ""), toolCall("b", "a", "search")))
			wantAgents(t, out, nil)
			wantGaps(t, out, GapWithoutAgent)
			if out.Unattributed != 2 || counted(out, "spans that name no agent") != 2 {
				t.Errorf("unattributed = %d, counts = %v", out.Unattributed, out.Counts)
			}
		}
	})
	t.Run("has the main agent of its program", func(t *testing.T) {
		main := attrs{"service.name": "bot", "gen_ai.main_agent.name": "Concierge"}
		out := runLines(t, line(main, openInferenceRun("a", ""), toolCall("b", "a", "search"), modelCall("c", "", "gpt-5")))
		wantAgents(t, out, map[string][]string{"bot/Concierge": {"search", "model:gpt-5"}})
	})
}

// The SDK's stand-in for a service's name names no agent, and does not hide one
// that has a name.
func TestAgents_AnUnnamedService(t *testing.T) {
	out := runLines(t, line(service("unknown_service:python"), agentRun("a", "", "Triage"), toolCall("b", "a", "search")))
	wantAgents(t, out, map[string][]string{"unknown_service/Triage": {"search"}})
	if o := out.Observations[0]; o.Name != "Triage" || o.Source != "service:unknown_service" {
		t.Errorf("name = %q, source = %q", o.Name, o.Source)
	}
	// Another program with no name may have an agent of the same name.
	wantGaps(t, out, GapServicesNotNamed)
	// One in a workload that is known is not taken for another's.
	wantGaps(t, runLines(t, line(onKubernetes("", nil), agentRun("a", "", "Triage"))))
}

func TestAgents_OddTraces(t *testing.T) {
	t.Run("a loop of parents", func(t *testing.T) {
		out := runLines(t, line(service("bot"), toolCall("a", "b", "x"), toolCall("b", "a", "y"), toolCall("c", "c", "z")))
		wantAgents(t, out, nil)
		wantGaps(t, out, GapWithoutAgent)
	})
	t.Run("a loop of parents around an agent", func(t *testing.T) {
		out := runLines(t, line(service("bot"), step("a", "b"), step("b", "a"), agentRun("c", "b", "Triage"), toolCall("d", "a", "x")))
		wantAgents(t, out, map[string][]string{"bot/Triage": {"x"}})
	})
	t.Run("a parent that is not there", func(t *testing.T) {
		out := runLines(t, line(service("bot"), toolCall("a", "dead", "x"), agentRun("b", "beef", "Triage")))
		wantAgents(t, out, map[string][]string{"bot/Triage": {}})
		wantGaps(t, out, GapWithoutAgent)
	})
	t.Run("the same ids in another trace", func(t *testing.T) {
		other := toolCall("b", "a", "x")
		other.trace = "2"
		out := runLines(t, line(service("bot"), agentRun("a", "", "Triage"), other))
		wantAgents(t, out, map[string][]string{"bot/Triage": {}})
	})
	t.Run("ids that are not hexadecimal", func(t *testing.T) {
		l := oneAgent("1", "Triage", "search")
		for _, id := range []string{padded("a", 16), padded("b", 16)} {
			l = strings.ReplaceAll(l, id, "id-"+id[15:])
		}
		wantAgents(t, runLines(t, l), map[string][]string{"bot/Triage": {"search"}})
	})
	t.Run("ids in capitals", func(t *testing.T) {
		l := line(service("bot"), agentRun("a", "", "Triage"))
		child := strings.ToUpper(padded("a", 16))
		l += strings.ReplaceAll(line(service("bot"), toolCall("b", "a", "x")), padded("a", 16), child)
		wantAgents(t, runLines(t, l), map[string][]string{"bot/Triage": {"x"}})
	})
	t.Run("a very long chain", func(t *testing.T) {
		spans := []testSpan{agentRun("1", "", "Triage")}
		const deep = 20000
		for i := 2; i < deep; i++ {
			spans = append(spans, plain(hexOf(i), hexOf(i-1)))
		}
		spans = append(spans, toolCall(hexOf(deep), hexOf(deep-1), "x"))
		wantAgents(t, runLines(t, line(service("bot"), spans...)), map[string][]string{"bot/Triage": {"x"}})
	})
}

func hexOf(i int) string {
	const digits = "0123456789abcdef"
	var out string
	for ; i > 0; i /= 16 {
		out = string(digits[i%16]) + out
	}
	return out
}

// A retry, a copied file and a store that gives a trace for each service in it
// repeat spans, which count once.
func TestAgents_TheSameSpanTwice(t *testing.T) {
	one := oneAgent("1", "Triage", "search")
	out := runLines(t, one, one, one)
	wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
	if n := counted(out, "spans read"); n != 2 {
		t.Errorf("spans read = %d, want 2", n)
	}

	// Within the limit too: the copies take no room.
	small := DefaultLimits
	small.Spans = 2
	spans := New(small, nil)
	b, _ := Parse([]byte(one))
	for range 3 {
		if !spans.Add(b.Spans, connectortest.Now) {
			t.Error("a copy took room")
		}
	}
}

// Spans nobody here knows never read as "no agents".
func TestAgents_NothingRecognized(t *testing.T) {
	out := runLines(t, line(service("shop"), plain("a", ""), plain("b", "a")))
	wantAgents(t, out, nil)
	wantGaps(t, out, GapNotRecognized)
	if counted(out, "spans read") != 2 || counted(out, "spans not recognized") != 2 {
		t.Errorf("counts = %v", out.Counts)
	}
}

func TestAgents_CallsOfNoAgent(t *testing.T) {
	out := runLines(t, line(service("shop"), plain("a", ""), modelCall("b", "a", "gpt-5")), oneAgent("2", "Triage", "search"))
	wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
	wantGaps(t, out, GapWithoutAgent)
	for what, want := range map[string]int{"spans read": 4, "spans tied": 2, "spans that name": 1, "spans not": 1} {
		if got := counted(out, what); got != want {
			t.Errorf("%s = %d, want %d", what, got, want)
		}
	}
}
