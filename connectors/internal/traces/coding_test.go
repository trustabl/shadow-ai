package traces

import (
	"encoding/json"
	"maps"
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
		"claude/no-person":         {"lookup", "mcp:orders", "model:claude-opus-4-1"},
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

		{"a program that runs in a pod, and no more is known of it",
			[]string{by(claudeTracer, attrs{"service.name": "claude-code", "k8s.pod.name": "support-7c9d8b6f5c-x2x7q"}, agentRun("a", "", "Support"), chat)},
			map[string][]string{"claude-code/Support": {"model:opus"}}, nil},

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

// programOf is the program that this resource describes.
func programOf(t *testing.T, resource attrs) Program {
	t.Helper()
	b, err := embedded()
	if err != nil {
		t.Fatal(err)
	}
	var batch struct {
		Spans []struct {
			Resource struct {
				Attributes json.RawMessage `json:"attributes"`
			} `json:"resource"`
		} `json:"resourceSpans"`
	}
	if err := json.Unmarshal([]byte(line(resource)), &batch); err != nil {
		t.Fatal(err)
	}
	return ProgramOf(batch.Spans[0].Resource.Attributes, b)
}

// A program is a coding agent as people use it when nothing on its resource says that a
// company runs it as an agent of its own.
func TestProgram_Is(t *testing.T) {
	b, err := embedded()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		client   string
		resource attrs
		want     bool
	}{
		{"claude", service("claude-code"), true},
		{"claude", nil, true},
		{"claude", service("unknown_service:node"), true},
		{"claude", service("support-bot"), false},
		{"claude", service("gemini-cli"), false},
		{"claude", onKubernetes("claude-code", nil), false},
		{"claude", attrs{"service.name": "claude-code", "cloud.resource_id": "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/support_agent-a1B2c3D4e5"}, false},
		// What the Collector adds for a pod on its own names no cluster and no container.
		{"claude", attrs{"service.name": "claude-code", "k8s.namespace.name": "agents", "k8s.pod.name": "support-7c9d8b6f5c-x2x7q", "k8s.deployment.name": "support"}, false},
		{"claude", attrs{"service.name": "claude-code", "k8s.pod.name": "nightly-28394720-x2x7q"}, false},
		{"claude", attrs{"service.name": "claude-code", "k8s.statefulset.name": "support"}, false},
		{"claude", attrs{"service.name": "claude-code", "k8s.container.name": "app"}, false},
		{"claude", attrs{"k8s.pod.name": "support-7c9d8b6f5c-x2x7q"}, false},
		// These can be of the Collector itself.
		{"claude", attrs{"service.name": "claude-code", "k8s.cluster.name": "lab", "k8s.node.name": "node-1"}, true},
		{"gemini-cli", service("gemini-cli"), true},
		{"codex", service("codex_exec"), true},
	} {
		p, _ := b.ProductByID(c.client)
		if got := programOf(t, c.resource).Is(p, b); got != c.want {
			t.Errorf("%s with the resource %v: %v, want %v", c.client, c.resource, got, c.want)
		}
	}
	for _, raw := range []string{"", "null", "{}", `"text"`, `[{"key":7}]`, "[", `[{"key":"service.name","value":{"intValue":"7"}}]`} {
		_ = ProgramOf([]byte(raw), b) // no odd resource stops a run
	}
}

// What something else than a span tells of a run is of the agent that the spans show.
func TestAddRun(t *testing.T) {
	const place, never = "resource:kubernetes:lab/agents/deployment/support/app", -1
	type run struct {
		resource attrs
		hours    int // ago
		servers  []string
	}
	bot, pod, orders := service("support-bot"), onKubernetes("support-bot", nil), []string{"orders"}
	at := "@" + digest(place)[:8]
	turn := testSpan{id: "a", kind: 1, ago: time.Hour, attrs: attrs{"gen_ai.operation.name": "invoke_agent"}}
	calls := func(server string) testSpan {
		s := toolCall("of-"+server, "a", "search")
		s.attrs = merge(s.attrs, attrs{"anthropic.mcp.server.name": server})
		return s
	}
	for _, c := range []struct {
		name  string
		lines []string
		runs  []run
		want  map[string][]string
		seen  string // the hour that each agent was seen last
		// joined is the agent that has the key of the workload.
		joined string
		gaps   []string
		lost   int
	}{
		{"alone", nil, []run{{bot, 2, []string{"orders", "payments"}}},
			map[string][]string{"support-bot/support-bot": {"mcp:orders", "mcp:payments"}}, "07:30", "", []string{GapNoSpans}, 0},
		{"with no server", nil, []run{{bot, 2, nil}},
			map[string][]string{"support-bot/support-bot": {}}, "07:30", "", []string{GapNoSpans}, 0},
		{"at no time", nil, []run{{bot, never, nil}},
			map[string][]string{"support-bot/support-bot": {}}, "09:30", "", []string{GapNoSpans, connector.GapValuesLeftOut}, 0},
		{"of a program that says its main agent", nil, []run{{attrs{"service.name": "support-bot", "gen_ai.main_agent.name": "Support"}, 2, orders}},
			map[string][]string{"support-bot/Support": {"mcp:orders"}}, "07:30", "", []string{GapNoSpans}, 0},
		{"two of one program, in two environments", nil, []run{{bot, 3, orders}, {merge(bot, attrs{"deployment.environment.name": "prod"}), 2, []string{"payments"}}},
			map[string][]string{"support-bot/support-bot": {"mcp:orders", "mcp:payments"}}, "07:30", "", []string{GapNoSpans}, 0},

		// The spans show one agent.
		{"beside older spans", []string{by(claudeTracer, bot, turn, toolCall("b", "a", "Bash"))}, []run{{bot, 0, orders}},
			map[string][]string{"support-bot/support-bot": {"Bash", "mcp:orders"}}, "09:30", "", nil, 0},
		{"beside newer ones", []string{by(claudeTracer, bot, turn)}, []run{{bot, 2, orders}},
			map[string][]string{"support-bot/support-bot": {"mcp:orders"}}, "08:30", "", nil, 0},
		{"that name a server in another form", []string{by(claudeTracer, bot, turn, calls("Team_notes_v2"), calls("wiki"))}, []run{{bot, 2, []string{"Team-notes.v2", "orders"}}},
			map[string][]string{"support-bot/support-bot": {"search", "mcp:Team-notes.v2", "mcp:orders", "mcp:wiki"}}, "09:30", "", nil, 0},
		{"that name the agent", []string{line(bot, ago(agentRun("1", "", "Refunder"), 3), ago(toolCall("2", "1", "lookup"), 3))}, []run{{bot, 1, orders}},
			map[string][]string{"support-bot/Refunder": {"lookup", "mcp:orders"}}, "08:30", "", nil, 0},
		{"that name the agent, and the run has no server", []string{line(bot, ago(agentRun("1", "", "Refunder"), 3))}, []run{{bot, 1, nil}},
			map[string][]string{"support-bot/Refunder": {}}, "08:30", "", nil, 0},
		{"in a workload", []string{line(pod, turn)}, []run{{pod, 2, orders}},
			map[string][]string{"support-bot/support-bot" + at: {"mcp:orders"}}, "08:30", "support-bot/support-bot" + at, nil, 0},
		{"that name the agent, in a workload", []string{line(pod, agentRun("1", "", "Refunder"))}, []run{{pod, 2, orders}},
			map[string][]string{"support-bot/Refunder" + at: {"mcp:orders"}}, "09:30", "support-bot/Refunder" + at, nil, 0},
		{"of another service in its workload", []string{line(onKubernetes("api", nil), agentRun("1", "", "Refunder"))}, []run{{onKubernetes("claude-code", nil), 2, orders}},
			map[string][]string{"api/Refunder" + at: {"mcp:orders"}}, "09:30", "api/Refunder" + at, nil, 0},
		{"in a workload that the run does not say", []string{line(pod, agentRun("1", "", "Refunder"))}, []run{{bot, 2, orders}},
			map[string][]string{"support-bot/Refunder" + at: {"mcp:orders"}}, "09:30", "support-bot/Refunder" + at, nil, 0},
		{"of another service", []string{line(service("api"), agentRun("1", "", "Refunder"))}, []run{{bot, 0, orders}},
			map[string][]string{"api/Refunder": {}, "support-bot/support-bot": {"mcp:orders"}}, "09:30", "", nil, 0},
		{"of the same service in another namespace", []string{line(merge(bot, attrs{"service.namespace": "shop"}), agentRun("1", "", "Refunder"))}, []run{{bot, 0, orders}},
			map[string][]string{"shop/support-bot/Refunder": {}, "support-bot/support-bot": {"mcp:orders"}}, "09:30", "", nil, 0},
		{"of a coding agent that a person uses", []string{by(claudeTracer, service("claude-code"), ago(turn, 0))}, []run{{attrs{"service.name": "claude-code", "k8s.pod.name": "bot-1"}, 0, orders}},
			map[string][]string{"claude/no-person": {}, "claude-code/claude-code": {"mcp:orders"}}, "09:30", "", CodingAgentGaps, 0},

		// They show several.
		{"of which one starts the other", []string{line(pod, agentRun("1", "", "Triage"), agentRun("2", "1", "Refunder"))}, []run{{pod, 2, orders}},
			map[string][]string{"support-bot/Triage" + at: {"mcp:orders"}, "support-bot/Refunder" + at: {}}, "09:30", "support-bot/Triage" + at, nil, 0},
		{"of which none starts another", []string{line(pod, agentRun("1", "", "Triage"), agentRun("2", "", "Refunder"))}, []run{{pod, 0, orders}},
			map[string][]string{"support-bot/Triage" + at: {}, "support-bot/Refunder" + at: {}, "support-bot/support-bot" + at: {"mcp:orders"}}, "09:30", "", []string{GapNotJoined}, 0},
		{"of which none starts another, and the run has no server", []string{line(bot, agentRun("1", "", "Triage"), agentRun("2", "", "Refunder"))}, []run{{bot, 2, nil}},
			map[string][]string{"support-bot/Triage": {}, "support-bot/Refunder": {}}, "09:30", "", nil, 0},
		{"of which one has the name of the program", []string{line(bot, agentRun("1", "", "Triage"), agentRun("2", "", "support-bot"))}, []run{{bot, 2, orders}},
			map[string][]string{"support-bot/Triage": {}, "support-bot/support-bot": {"mcp:orders"}}, "09:30", "", nil, 0},
		{"in two workloads that the run does not say", []string{line(pod, agentRun("1", "", "Refunder")), line(onKubernetes("support-bot", attrs{"k8s.cluster.name": "test"}), agentRun("2", "", "Refunder"))}, []run{{bot, 0, orders}},
			map[string][]string{"support-bot/Refunder" + at: {}, "support-bot/Refunder@" + digest("resource:kubernetes:test/agents/deployment/support/app")[:8]: {}, "support-bot/support-bot": {"mcp:orders"}}, "09:30", "support-bot/Refunder" + at, nil, 0},

		// The program says no name.
		{"with no name", nil, []run{{onKubernetes("", nil), 2, []string{"orders", "payments"}}}, nil, "", "", []string{GapNoSpans, GapWithoutAgent}, 1},
		{"with no name, in the workload of an agent", []string{line(pod, agentRun("1", "", "Refunder"))}, []run{{onKubernetes("", nil), 2, orders}},
			map[string][]string{"support-bot/Refunder" + at: {"mcp:orders"}}, "09:30", "support-bot/Refunder" + at, nil, 0},
		{"with no name, beside an agent of a program that says none", []string{line(nil, agentRun("1", "", "Refunder"))}, []run{{attrs{"k8s.pod.name": "bot-1"}, 2, orders}},
			map[string][]string{"unknown_service/Refunder": {}}, "09:30", "", []string{GapServicesNotNamed, GapWithoutAgent}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			for range 2 {
				spans, out := hold(t, DefaultLimits, false, c.lines...), &connector.Output{}
				for _, r := range c.runs {
					seen := int64(0)
					if r.hours != never {
						seen = connectortest.Now.Add(-time.Duration(r.hours) * time.Hour).UnixNano()
					}
					spans.AddRun(programOf(t, r.resource), seen, r.servers)
				}
				spans.Report(out, info.ID, connectortest.Now)
				if n := counted(out, "spans read"); n != len(spans.spans) || out.Read != n || out.Unattributed != c.lost {
					t.Errorf("%d spans, %d read and %d lost, want %d and %d", n, out.Read, out.Unattributed, len(spans.spans), c.lost)
				}
				out.Read++ // a source counts what told of the run itself
				connectortest.Check(t, info, out)
				wantAgents(t, out, c.want)
				wantGaps(t, out, slices.Clone(c.gaps)...)
				for _, o := range out.Observations {
					id := o.Evidence["agent_id"].(string)
					if o.ObservedAt != "2026-01-15T"+c.seen+":00Z" || o.Person != "" {
						t.Errorf("record = %+v, want it seen at %s", o, c.seen)
					}
					if joined := slices.Contains(o.Keys, place); joined != (id == c.joined) {
						t.Errorf("%s has the keys %v", id, o.Keys)
					}
				}
				slices.Reverse(c.lines)
				slices.Reverse(c.runs)
			}
		})
	}
}

// Where an agent runs is what its newest span says. A run that something else tells of
// says it only for an agent with no span.
func TestAddRun_WhereItRuns(t *testing.T) {
	in := func(environment, repo string) attrs {
		return merge(service("support-bot"), attrs{"deployment.environment.name": environment, "vcs.repository.url.full": "https://github.com/acme/" + repo})
	}
	hour := func(ago int) int64 { return connectortest.Now.Add(-time.Duration(ago) * time.Hour).UnixNano() }
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"with spans":    {[]string{line(in("prod", "bot"), ago(agentRun("1", "", "Refunder"), 5))}, "prod repo:github.com/acme/bot"},
		"with no spans": {nil, "test repo:github.com/acme/tests"},
	} {
		spans, out := hold(t, DefaultLimits, false, c.lines...), &connector.Output{}
		spans.AddRun(programOf(t, in("old", "old")), hour(3), nil)
		spans.AddRun(programOf(t, in("test", "tests")), hour(1), nil)
		spans.AddRun(programOf(t, in("older", "older")), hour(4), nil)
		spans.Report(out, info.ID, connectortest.Now)
		o := out.Observations[0]
		if got := o.Evidence["environment"].(string) + " " + o.Keys[1]; len(out.Observations) != 1 || len(o.Keys) != 2 || got != c.want || o.ObservedAt != "2026-01-15T08:30:00Z" {
			t.Errorf("%s: %+v, want %s", name, out.Observations, c.want)
		}
	}
}

// A program tells of its own runs, so it names what the agent runs in. For an agent that
// has spans, those do.
func TestAddRun_WhoseRuntimeIsKnown(t *testing.T) {
	bot, pod := service("support-bot"), attrs{"service.name": "support-bot", "k8s.pod.name": "bot-1"}
	for name, c := range map[string]struct {
		lines []string
		run   attrs
		want  int
	}{
		"in a pod":       {nil, pod, 1},
		"nowhere":        {nil, bot, 0},
		"spans in a pod": {[]string{line(pod, agentRun("1", "", "Refunder"))}, bot, 1},
		"spans nowhere":  {[]string{line(bot, agentRun("1", "", "Refunder"))}, pod, 0},
	} {
		spans, out := hold(t, DefaultLimits, false, c.lines...), &connector.Output{}
		spans.AddRun(programOf(t, c.run), connectortest.Now.UnixNano(), []string{"orders"})
		spans.Report(out, info.ID, connectortest.Now)
		if len(out.Observations) != 1 || len(out.RuntimeKnown) != c.want {
			t.Errorf("%s: the runtime of %v is known, want %d of %+v", name, out.RuntimeKnown, c.want, out.Observations)
		}
	}
}

func ago(s testSpan, hours int) testSpan {
	s.ago = time.Duration(hours) * time.Hour
	return s
}

func merge(a, b attrs) attrs {
	a = maps.Clone(a)
	maps.Copy(a, b)
	return a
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
