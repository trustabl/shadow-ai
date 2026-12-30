package traces

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	claudeTracer = "com.anthropic.claude_code.tracing"
	geminiTracer = "gemini-cli"
	gooseTracer  = "goose"
)

// of is the record of one agent.
func of(t *testing.T, all []schema.Observation, id string) schema.Observation {
	t.Helper()
	i := slices.IndexFunc(all, func(o schema.Observation) bool { return o.Evidence["agent_id"] == id })
	if i < 0 {
		t.Fatalf("no agent %s", id)
	}
	return all[i]
}

// Each program is one coding agent, whatever its spans call it, its subagents and its
// modes, and nothing that they say it used is left out.
func TestCodingAgents(t *testing.T) {
	var lines []string
	for _, trace := range tracestest.Coding() {
		lines = append(lines, jsonOf(tracestest.OTLP(connectortest.Now, trace...)))
	}
	out := runLines(t, lines...)
	wantAgents(t, out, map[string][]string{
		"claude/no-person":         {"lookup", "model:claude-opus-4-1"},
		"gemini-cli/no-person":     {"run_shell_command", "model:gemini-3-pro"},
		"github-copilot/no-person": {"bash", "readFile", "runSubagent", "searchFiles", "model:gpt-4o"},
		"goose/no-person":          {"developer__shell", "model:claude-sonnet-4-5"},
		"qwen-code/no-person":      {"agent", "grep_search", "model:qwen3-coder-plus"},
	})
	wantGaps(t, out, CodingAgentGaps...)
	if tied, read := counted(out, "spans tied"), counted(out, "spans read"); tied != read || out.Unattributed != 0 {
		t.Errorf("%d of %d spans are tied to an agent, and %d say something that is left out", tied, read, out.Unattributed)
	}
	const id = "github-copilot/no-person"
	o := of(t, out.Observations, id)
	if fp := "platform:traces:" + id; o.Fingerprint != fp || !slices.Equal(o.Keys, []string{fp}) || o.Name != "GitHub Copilot" ||
		o.AgentType != "coding_agent" || o.Layer != 2 || o.Source != "service:github-copilot" || o.Person != "" || o.ObservedAt != "2026-01-15T07:30:00Z" {
		t.Errorf("record = %+v", o)
	}
}

// A span is a coding agent's only when its tracer and its service both have the
// maker's own names, it runs as no workload, and no other agent runs it.
func TestCodingAgents_WhichSpans(t *testing.T) {
	chat := testSpan{id: "b", parent: "a", kind: 3, attrs: attrs{"gen_ai.system": "anthropic", "gen_ai.request.model": "opus"}}
	turn := testSpan{id: "a", kind: 1, attrs: attrs{"span.type": "interaction"}}
	below := func(s testSpan, parent string) testSpan { s.parent = parent; return s }
	for _, c := range []struct {
		name  string
		lines []string
		want  map[string][]string
		gaps  []string
	}{
		{"both names are the maker's",
			[]string{by(claudeTracer, service("claude-code"), turn, chat)},
			map[string][]string{"claude/no-person": {"model:opus"}}, CodingAgentGaps},
		{"a run in which it used nothing",
			[]string{by(claudeTracer, service("claude-code"), turn)},
			map[string][]string{"claude/no-person": {}}, CodingAgentGaps},
		{"an agent that a company built with its SDK, by the name of its service",
			[]string{by(claudeTracer, service("support-triage-agent"), turn, chat)},
			nil, []string{GapWithoutAgent}},
		{"another tracer, in a service of the same name",
			[]string{by("openinference.instrumentation.langchain", service("gemini-cli"), agentRun("a", "", "gemini-cli"))},
			map[string][]string{"gemini-cli/gemini-cli": {}}, nil},
		{"a program that runs in a cluster",
			[]string{by(geminiTracer, onKubernetes("gemini-cli", nil), agentRun("a", "", "gemini-cli"))},
			map[string][]string{"gemini-cli/gemini-cli@" + digest("resource:kubernetes:lab/agents/deployment/support/app")[:8]: {}}, nil},

		// Something else stands above it.
		{"a company's agent runs it, and what it used is that agent's",
			[]string{line(service("bot"), agentRun("1", "", "Triage")), by(claudeTracer, service("claude-code"), below(turn, "1"), chat)},
			map[string][]string{"bot/Triage": {"model:opus"}}, nil},
		{"a company's agent runs one that names itself",
			[]string{line(service("bot"), agentRun("1", "", "Triage")), by(gooseTracer, service("goose"), agentRun("a", "1", "goose"), toolCall("b", "a", "shell"))},
			map[string][]string{"bot/Triage": {}, "goose/goose": {"shell"}}, nil},
		{"a program that is no agent hosts it, as the agent host of VS Code does",
			[]string{line(service("vscode-agent-host"), plain("1", "")), by(claudeTracer, service("claude-code"), below(turn, "1"), chat)},
			map[string][]string{"claude/no-person": {"model:opus"}}, CodingAgentGaps},
		{"another coding agent runs it",
			[]string{by(gooseTracer, service("goose"), agentRun("1", "", "goose"), toolCall("2", "1", "shell")), by(claudeTracer, service("claude-code"), below(turn, "2"), chat)},
			map[string][]string{"goose/no-person": {"shell"}, "claude/no-person": {"model:opus"}}, CodingAgentGaps},

		// Another tracer of its own program writes below it.
		{"a server span of its own service is no other MCP server",
			[]string{by(geminiTracer, service("gemini-cli"), agentRun("a", "", "gemini-cli"), toolCall("b", "a", "shell")),
				by("http", service("gemini-cli"), plain("c", "b"), testSpan{id: "d", parent: "c", kind: 2, attrs: attrs{"mcp.method.name": "tools/call", "gen_ai.tool.name": "create"}})},
			map[string][]string{"gemini-cli/no-person": {"create", "shell"}}, CodingAgentGaps},
		{"a run with a name of its own, in its own service",
			[]string{by(claudeTracer, service("claude-code"), turn), by("helpers", service("claude-code"), agentRun("1", "a", "Helper"), toolCall("2", "1", "search"))},
			map[string][]string{"claude/no-person": {"search"}}, CodingAgentGaps},
		{"the same in the service of another program",
			[]string{by(claudeTracer, service("claude-code"), turn), by("helpers", service("goose"), agentRun("1", "a", "Helper"), toolCall("2", "1", "search"))},
			map[string][]string{"claude/no-person": {}, "goose/Helper": {"search"}}, CodingAgentGaps},

		// Something else stands below it.
		{"an MCP server that sends spans of its own",
			[]string{by(claudeTracer, service("claude-code"), turn), line(service("tickets-mcp"), testSpan{id: "b", parent: "a", kind: 2, attrs: attrs{"mcp.method.name": "tools/call", "gen_ai.tool.name": "create"}})},
			map[string][]string{"claude/no-person": {"create", "mcp:tickets-mcp"}}, CodingAgentGaps},
		{"an agent of another service",
			[]string{by(claudeTracer, service("claude-code"), turn, chat), line(service("bot"), agentRun("1", "a", "Triage"), toolCall("2", "1", "search"))},
			map[string][]string{"claude/no-person": {"model:opus"}, "bot/Triage": {"search"}}, CodingAgentGaps},
		{"another program of its own service, beside a run in which it used nothing",
			[]string{by(geminiTracer, service("gemini-cli"), agentRun("a", "", "gemini-cli")), by("tests", service("gemini-cli"), agentRun("1", "", "Helper"))},
			map[string][]string{"gemini-cli/no-person": {}, "gemini-cli/Helper": {}}, CodingAgentGaps},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A store gives the programs of a trace in any order.
			for range 2 {
				out := runLines(t, c.lines...)
				wantAgents(t, out, c.want)
				wantGaps(t, out, c.gaps...)
				for _, o := range out.Observations {
					if coding := strings.HasSuffix(o.Evidence["agent_id"].(string), "/no-person"); coding != (o.AgentType == "coding_agent") {
						t.Errorf("%s is a %s", o.Evidence["agent_id"], o.AgentType)
					}
				}
				slices.Reverse(c.lines)
			}
		})
	}
}

// Every span of a coding agent counts as its own, also one that says nothing this
// connector knows. Below another agent's run it counts as it would for any program.
func TestCodingAgents_CountsOfSpans(t *testing.T) {
	odd := func(id, parent string) testSpan {
		return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"span.type": "hook"}}
	}
	for name, c := range map[string]struct {
		lines                     []string
		tied, named, unrecognized int
	}{
		"its own":                 {[]string{by(claudeTracer, service("claude-code"), odd("a", ""), odd("b", "a"))}, 2, 0, 0},
		"of its second tracer":    {[]string{by(claudeTracer, service("claude-code"), odd("a", "")), by("http", service("claude-code"), odd("b", "a"), odd("c", ""))}, 2, 0, 1},
		"below a company's agent": {[]string{line(service("bot"), agentRun("1", "", "Triage")), by(claudeTracer, service("claude-code"), odd("a", "1"))}, 1, 0, 1},
	} {
		out := runLines(t, c.lines...)
		if tied, named, unrecognized := counted(out, "spans tied"), counted(out, "spans that name no agent"), counted(out, "spans not recognized"); tied != c.tied || named != c.named || unrecognized != c.unrecognized {
			t.Errorf("%s: %d tied, %d with no agent and %d not recognized, want %d, %d and %d", name, tied, named, unrecognized, c.tied, c.named, c.unrecognized)
		}
	}
}

// An agent that a coding agent calls keeps the key that makes it one with the workload
// that another source lists.
func TestCodingAgents_CallAWorkload(t *testing.T) {
	out := runLines(t,
		by(gooseTracer, service("goose"), agentRun("a", "", "goose"), toolCall("b", "a", "ask")),
		line(onKubernetes("support", nil), agentRun("1", "b", "Support"), agentRun("2", "1", "Refunds")))
	const place = "resource:kubernetes:lab/agents/deployment/support/app"
	for name, joined := range map[string]bool{"Support": true, "Refunds": false} {
		if o := of(t, out.Observations, "support/"+name+"@"+digest(place)[:8]); slices.Contains(o.Keys, place) != joined {
			t.Errorf("%s has the keys %v", name, o.Keys)
		}
	}
	wantGaps(t, out, CodingAgentGaps...)
}

// A source that can know whose a session is gets them one by one, and none is in the
// report by itself.
func TestCodingAgents_BySession(t *testing.T) {
	in := func(session string, s testSpan) testSpan {
		all := attrs{"session.id": session}
		for name, v := range s.attrs {
			all[name] = v
		}
		s.attrs = all
		return s
	}
	at := func(trace string, ago time.Duration, s testSpan) testSpan { s.trace, s.ago = trace, ago; return s }
	conversation := attrs{"gen_ai.conversation.id": "two", "gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "read"}
	onResource := service("gemini-cli")
	onResource["session.id"] = "one"

	spans := hold(t, DefaultLimits, true,
		by(gooseTracer, service("goose"),
			at("1", time.Hour, in("one", agentRun("a", "", "goose"))),
			at("1", time.Minute, toolCall("b", "a", "shell")), // says no session, so it is of the one above
			at("2", time.Hour, in("one", toolCall("a", "", "edit"))),
			at("3", time.Hour, testSpan{id: "a", kind: 1, attrs: conversation}),
			at("4", time.Hour, toolCall("a", "", "write"))),
		by(geminiTracer, onResource, at("5", 0, agentRun("a", "", "gemini-cli"))),
		oneAgent("6", "Triage", "search"))
	out := &connector.Output{}
	got := map[string][]string{}
	for _, s := range spans.Report(out, info.ID, connectortest.Now) {
		if s.Seen == 0 || len(s.Connectors) != 0 {
			t.Errorf("session = %+v", s)
		}
		name := "none"
		for _, id := range []string{"one", "two"} {
			if s.ID == SessionOf(s.Program, id) {
				name = id
			}
		}
		slices.Sort(s.Tools)
		got[s.Program.ID+" "+name] = s.Tools
	}
	want := map[string][]string{"goose one": {"edit", "shell"}, "goose two": {"read"}, "goose none": {"write"}, "gemini-cli one": nil}
	for name, tools := range want {
		if have, ok := got[name]; !ok || !slices.Equal(have, tools) {
			t.Errorf("%s used %v (%t), want %v", name, have, ok, tools)
		}
	}
	if len(got) != len(want) {
		t.Errorf("sessions = %v", got)
	}
	wantAgents(t, out, map[string][]string{"bot/Triage": {"search"}})
	wantGaps(t, out)
}

// The sessions are kept too, so they count towards what a run may keep.
func TestCodingAgents_SessionsHaveALimit(t *testing.T) {
	small := DefaultLimits
	small.Sayings = 10
	most := func(bySession bool) int {
		spans := hold(t, small, bySession)
		for i := range 100 {
			s := testSpan{id: "a", trace: hexOf(i + 1), kind: 1, attrs: attrs{"session.id": hexOf(i + 1)}}
			b, _ := Parse([]byte(by(claudeTracer, service("claude-code"), s)))
			if !spans.Add(b.Spans, connectortest.Now) {
				return i
			}
		}
		return 100
	}
	if one, all := most(true), most(false); one > small.Sayings || all != 100 {
		t.Errorf("%d sessions fit when each is kept, and %d when none is", one, all)
	}
}
