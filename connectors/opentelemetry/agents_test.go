package opentelemetry

import (
	"strings"
	"testing"
	"time"
)

func modelCall(id, parent, model string) testSpan {
	return testSpan{id: id, parent: parent, kind: 3, attrs: attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": model}}
}

// plain is a span of no family, such as a web request.
func plain(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 3, attrs: attrs{"http.request.method": "POST"}}
}

// openInferenceRun is an agent's run that names no agent.
func openInferenceRun(id, parent string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"openinference.span.kind": "AGENT"}}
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

func TestAgents_AcrossFilesAndServices(t *testing.T) {
	dir := t.TempDir()
	call := toolCall("b", "a", "create_issue")
	call.kind, call.attrs["mcp.method.name"] = 3, "tools/call"
	served := toolCall("c", "b", "create_issue")
	served.kind, served.attrs["mcp.method.name"] = 2, "tools/call"
	// Each program's Collector wrote its own file.
	write(t, dir, "server.json", line(service("github-mcp"), served, modelCall("d", "c", "gpt-5-mini")), 0)
	write(t, dir, "bot.json", line(service("bot"), call, agentRun("a", "", "Triage")), time.Hour)

	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/Triage": {"create_issue", "mcp:github-mcp", "model:gpt-5-mini"}})
	wantGaps(t, out)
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
}

func TestAgents_OddTraces(t *testing.T) {
	t.Run("a loop of parents", func(t *testing.T) {
		out := runLines(t, line(service("bot"), toolCall("a", "b", "x"), toolCall("b", "a", "y"), toolCall("c", "c", "z")))
		wantAgents(t, out, nil)
		wantGaps(t, out, GapWithoutAgent)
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

// A retry and a copied file repeat spans, which count once.
func TestAgents_TheSameSpanTwice(t *testing.T) {
	dir := t.TempDir()
	one := oneAgent("1", "Triage", "search")
	write(t, dir, "data.json", one+one, 0)
	write(t, dir, "data-2026-01-15T09-00-00.000.json", one, time.Hour)
	out := run(t, defaultLimits, dir)
	wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
	if n := counted(out, "spans read"); n != 2 {
		t.Errorf("spans read = %d, want 2", n)
	}

	// Within the limit too: the copies take no room.
	small := defaultLimits
	small.spans = 2
	wantGaps(t, run(t, small, dir))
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
