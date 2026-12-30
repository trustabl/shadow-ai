package opentelemetry

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
)

// Without log records nothing says who uses a coding agent. The address on the spans of
// Claude Code is not read, and none of it comes out.
func TestSync_CodingAgentTraces(t *testing.T) {
	out := runLines(t, opentelemetrytest.CodingAgents(connectortest.Now))
	wantReported(t, out,
		"Claude Code in claude with mcp:orders model:claude-opus-4-1, last 2026-01-15T08:30:00Z",
		"GitHub Copilot in github-copilot with model:gpt-4o, last 2026-01-15T07:30:00Z",
		"Goose in goose with model:claude-sonnet-4-5, last 2026-01-15T04:30:00Z",
		"Gemini CLI in gemini-cli with model:gemini-3-pro, last 2026-01-15T01:30:00Z",
		"Qwen Code in qwen-code with model:qwen3-coder-plus, last 2026-01-14T21:30:00Z")
	wantAgents(t, out, map[string][]string{
		"claude/no-person":         {"lookup", "mcp:orders", "model:claude-opus-4-1"},
		"gemini-cli/no-person":     {"run_shell_command", "model:gemini-3-pro"},
		"github-copilot/no-person": {"bash", "readFile", "runSubagent", "searchFiles", "model:gpt-4o"},
		"goose/no-person":          {"developer__shell", "model:claude-sonnet-4-5"},
		"qwen-code/no-person":      {"agent", "grep_search", "model:qwen3-coder-plus"},
	})
	wantGaps(t, out, GapAgentParts, GapWithoutMachine, GapWithoutPerson)
	if n := counted(out, "sessions of coding agents"); n != 7 || counted(out, "log records") != -1 || len(out.Notes) != 0 || out.Unattributed != 0 {
		t.Errorf("%d sessions, want 7: counts %v, notes %q, %d left out", n, out.Counts, out.Notes, out.Unattributed)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sam@corp.test") || strings.Contains(string(raw), tracestest.Planted) {
		t.Errorf("the output says who ran a session: %s", raw)
	}
}

// The spans and the log records of one session are one agent, of the person that the log
// records name.
func TestSync_CodingAgentTracesAndLogs(t *testing.T) {
	for name, ago := range map[string]time.Duration{"the traces are newer": 0, "the log records are newer": time.Hour} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "traces.jsonl", opentelemetrytest.CodingAgents(connectortest.Now), ago)
			for name, lines := range opentelemetrytest.Logs(connectortest.Now) {
				write(t, dir, name, lines, time.Minute)
			}
			out := run(t, defaultLimits, dir)
			got := reported(out)
			got = slices.DeleteFunc(got, func(s string) bool { return strings.HasPrefix(s, "[") })
			if want := []string{
				"refund-bot in refund-bot with mcp:orders mcp:payments, last 2026-01-15T03:30:00Z",
				"Claude Code in device:sams-macbook-pro.local of sam@corp.test with mcp:claude.ai-Gmail mcp:github mcp:orders model:claude-opus-4-1, last 2026-01-15T08:30:00Z",
				"GitHub Copilot in github-copilot with model:gpt-4o, last 2026-01-15T07:30:00Z",
				"Claude Code in claude of dana@corp.test, last 2026-01-15T06:30:00Z",
				"Goose in goose with model:claude-sonnet-4-5, last 2026-01-15T04:30:00Z",
				"Codex in codex of lee@corp.test with mcp:docs mcp:linear, last 2026-01-15T03:30:00Z",
				"Gemini CLI in gemini-cli of kim@corp.test with mcp:figma mcp:github model:gemini-3-pro, last 2026-01-15T01:30:00Z",
				"Qwen Code in qwen-code of lin@corp.test with mcp:jira mcp:postgres model:qwen3-coder-plus, last 2026-01-14T21:30:00Z",
				"Qwen Code in qwen-code, last 2026-01-14T18:30:00Z",
				"Claude Code in claude, last 2026-01-14T13:30:00Z",
				"Codex in codex of dana@corp.test, last 2026-01-14T03:30:00Z",
			}; !slices.Equal(got, want) {
				t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
			}
			kim := record(t, out, "gemini-cli/person/"+shortHash("kim@corp.test"))
			if tools := kim.Evidence["tools"]; !slices.Equal(tools.([]string), []string{"run_shell_command"}) {
				t.Errorf("Kim's Gemini CLI used %v", tools)
			}
			wantGaps(t, out, GapAgentParts, GapWithoutMachine, GapWithoutPerson, GapPeopleNotNamed, GapServerNamesOff, GapPeopleNotListed)
			// Three of the seven sessions in the traces are in the log records too.
			if records, sessions := counted(out, "log records of coding agents"), counted(out, "sessions of coding agents"); records != 43 || sessions != 13 {
				t.Errorf("%d records and %d sessions, want 43 and 13", records, sessions)
			}
		})
	}
}

// A server that both the log records and the traces of a session name is listed once, by
// the name it has in the program's settings.
func TestPeople_ServersInTraces(t *testing.T) {
	batch := tracestest.Batch{Scope: "com.anthropic.claude_code.tracing", Resource: tracestest.Service("claude-code")}
	// The last one is a path, which can say whose machine it is.
	for i, server := range []string{"claude_ai_Gmail", "wiki", "/Users/dana/orders/server.js"} {
		batch.Spans = append(batch.Spans, tracestest.Span{Trace: "1", ID: strconv.Itoa(i), Kind: 1, Ago: time.Hour, Attrs: tracestest.Attrs{
			"session.id": "1", "gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "search", "anthropic.mcp.server.name": server}})
	}
	turn := string(must(json.Marshal(map[string]any{"resourceSpans": tracestest.Bare(connectortest.Now, batch)}))) + "\n"
	connected := func(server string) string {
		a := attrs{"event.name": "mcp_server_connection", "session.id": "1", "user.email": "dana@corp.test", "status": "connected"}
		if server != "" {
			a["server_name"] = server
		}
		return sent{2 * time.Hour, nil, a}.line()
	}
	for name, c := range map[string]struct {
		lines []string
		want  string
		gaps  []string
	}{
		"in both":                       {[]string{turn, connected("claude.ai Gmail")}, "of dana@corp.test with mcp:claude.ai-Gmail mcp:wiki", nil},
		"in the traces alone":           {[]string{turn}, "with mcp:claude_ai_Gmail mcp:wiki", []string{GapWithoutPerson}},
		"left out of the log records":   {[]string{turn, connected("")}, "of dana@corp.test with mcp:claude_ai_Gmail mcp:wiki", []string{GapServerNamesOff}},
		"another one in the log record": {[]string{turn, connected("docs")}, "of dana@corp.test with mcp:claude_ai_Gmail mcp:docs mcp:wiki", nil},
	} {
		t.Run(name, func(t *testing.T) {
			out := runLines(t, c.lines...)
			wantReported(t, out, "Claude Code in claude "+c.want+", last 2026-01-15T08:30:00Z")
			wantGaps(t, out, append(c.gaps, GapAgentParts, GapWithoutMachine, connector.GapValuesLeftOut)...)
		})
	}
}

// The page says by which names each coding agent is known in traces.
func TestTracers_AreOnThePage(t *testing.T) {
	raw, err := os.ReadFile("../../docs/connectors/opentelemetry.md")
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	b := bundle(t)
	for _, tracer := range b.Tracers {
		p, _ := b.MatchTracer(tracer.Scope, tracer.Services[0])
		row := "| " + p.Name + " | `" + tracer.Scope + "` | `" + strings.Join(tracer.Services, "`, `") + "` |"
		if !strings.Contains(page, row) {
			t.Errorf("the page has no line %s", row)
		}
	}
}

// Whose the spans of a session are.
func TestPeople_Traces(t *testing.T) {
	// session is one turn of Claude Code, an hour ago.
	session := func(id string) string {
		batch := tracestest.Batch{Scope: "com.anthropic.claude_code.tracing", Resource: tracestest.Service("claude-code"), Spans: []tracestest.Span{
			{Trace: id, ID: "a", Kind: 1, Ago: time.Hour, Attrs: tracestest.Attrs{"span.type": "interaction", "session.id": id, "gen_ai.request.model": "opus", "gen_ai.system": "anthropic"}}}}
		return string(must(json.Marshal(map[string]any{"resourceSpans": tracestest.Bare(connectortest.Now, batch)}))) + "\n"
	}
	prompt := func(session, person string) attrs {
		a := attrs{"event.name": "user_prompt", "session.id": session}
		if person != "" {
			a["user.email"] = person
		}
		return a
	}
	before := func(resource, a attrs) string { return sent{2 * time.Hour, resource, a}.line() }
	const seen = " with model:opus, last 2026-01-15T08:30:00Z"
	mac := attrs{"os.type": "darwin", "host.id": "12345678-1111-4222-8333-444444444444", "host.name": "mac-1"}
	team := attrs{"enduser.id": "team@corp.test"}
	for _, c := range []struct {
		name     string
		lines    []string
		want     []string
		sessions int
		gaps     []string
	}{
		{"of nobody", []string{session("1"), session("2")},
			[]string{"Claude Code in claude" + seen}, 2, []string{GapWithoutMachine, GapWithoutPerson}},
		{"of the person in its log records", []string{session("1"), before(nil, prompt("1", "dana@corp.test"))},
			[]string{"Claude Code in claude of dana@corp.test" + seen}, 1, []string{GapWithoutMachine}},
		{"of the address the company gave", []string{session("1"), before(team, prompt("1", ""))},
			[]string{"Claude Code in claude of team@corp.test" + seen}, 1, []string{GapWithoutMachine}},
		{"on a Mac", []string{session("1"), before(mac, prompt("1", "dana@corp.test"))},
			[]string{"Claude Code in device:mac-1 of dana@corp.test" + seen}, 1, nil},
		{"on a Mac whose log records name nobody", []string{session("1"), before(mac, prompt("1", ""))},
			[]string{"Claude Code in device:mac-1" + seen}, 1, []string{GapPeopleNotNamed}},
		{"of nobody, by its log records too", []string{session("1"), before(nil, prompt("1", ""))},
			[]string{"Claude Code in claude" + seen}, 1, []string{GapWithoutMachine, GapPeopleNotNamed}},
		{"another session than the one in the log records", []string{session("1"), before(nil, prompt("2", "dana@corp.test"))},
			[]string{"Claude Code in claude" + seen, "Claude Code in claude of dana@corp.test, last 2026-01-15T07:30:00Z"}, 2, []string{GapWithoutMachine, GapWithoutPerson}},
		{"a session of another program with the same id", []string{session("1"), logLine("", nil, attrs{"event.name": "codex.user_prompt", "conversation.id": "1", "user.email": "lee@corp.test"})},
			[]string{"Claude Code in claude" + seen, "Codex in codex of lee@corp.test, last 2026-01-15T08:30:00Z"}, 2, []string{GapWithoutMachine, GapWithoutPerson}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for range 2 {
				out := runLines(t, c.lines...)
				wantReported(t, out, c.want...)
				wantGaps(t, out, append(c.gaps, GapAgentParts)...)
				if n := counted(out, "sessions of coding agents"); n != c.sessions {
					t.Errorf("%d sessions, want %d", n, c.sessions)
				}
				slices.Reverse(c.lines)
			}
		})
	}
}
