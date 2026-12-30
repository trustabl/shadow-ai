package opentelemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
	"github.com/trustabl/shadow-ai/schema"
)

// The gaps of any run that reads log records of coding agents alone. None of them
// makes it partly read: a company that sends no traces has nothing to change.
var logGaps = []string{GapAgentParts, GapWithoutMachine}

// reported is each observation of a coding agent as one line: what it is, whose, where,
// its MCP servers and when it was seen. A part is the flag and when it was last off.
func reported(out *connector.Output) []string {
	var all []string
	for _, o := range out.Observations {
		where := strings.TrimPrefix(o.Source, "service:")
		if o.Kind == schema.KindPart {
			all = append(all, fmt.Sprintf("%s in %s, last %s", o.Attributes["flags"], where, o.ObservedAt))
			continue
		}
		s := o.Name + " in " + where
		if o.Person != "" {
			s += " of " + o.Person
		}
		if servers, ok := o.Evidence["connectors"].([]string); ok {
			s += " with " + strings.Join(servers, " ")
		}
		all = append(all, s+", last "+o.ObservedAt)
	}
	return all
}

func wantReported(t *testing.T, out *connector.Output, want ...string) {
	t.Helper()
	if got := reported(out); !slices.Equal(got, want) {
		t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
}

func TestSync_CodingAgents(t *testing.T) {
	dir := t.TempDir()
	for name, lines := range opentelemetrytest.Logs(connectortest.Now) {
		write(t, dir, name, lines, 0)
	}
	out := run(t, defaultLimits, dir)
	wantReported(t, out,
		"refund-bot in refund-bot with mcp:orders mcp:payments, last 2026-01-15T03:30:00Z",
		"Claude Code in device:sams-macbook-pro.local of sam@corp.test with mcp:claude.ai-Gmail mcp:github, last 2026-01-15T08:30:00Z",
		"[approvals_off] in device:sams-macbook-pro.local, last 2026-01-15T07:30:00Z",
		"Claude Code in claude of dana@corp.test, last 2026-01-15T06:30:00Z",
		"Codex in codex of lee@corp.test with mcp:docs mcp:linear, last 2026-01-15T03:30:00Z",
		"[approvals_off] in codex, last 2026-01-15T01:30:00Z",
		"[sandbox_off] in codex, last 2026-01-15T01:30:00Z",
		"Gemini CLI in gemini-cli of kim@corp.test with mcp:figma mcp:github, last 2026-01-15T01:30:00Z",
		"[approvals_off] in gemini-cli, last 2026-01-15T01:30:00Z",
		"Qwen Code in qwen-code of lin@corp.test with mcp:jira mcp:postgres, last 2026-01-14T21:30:00Z",
		"[approvals_off] in qwen-code, last 2026-01-14T20:30:00Z",
		"Qwen Code in qwen-code, last 2026-01-14T18:30:00Z",
		"Claude Code in claude, last 2026-01-14T13:30:00Z",
		"[approvals_off] in claude, last 2026-01-14T13:30:00Z",
		"Codex in codex of dana@corp.test, last 2026-01-14T03:30:00Z",
	)
	wantGaps(t, out, append(logGaps, GapPeopleNotNamed, GapServerNamesOff, GapPeopleNotListed)...)
	if len(out.Notes) != 2 || !strings.Contains(strings.Join(out.Notes, "\n"), "OTEL_LOG_TOOL_DETAILS=1, which also sends commands and tool inputs") {
		t.Errorf("notes = %q", out.Notes)
	}
	if records, sessions := counted(out, "log records of coding agents"), counted(out, "sessions of coding agents"); records != 43 || sessions != 9 {
		t.Errorf("%d records of %d sessions, want 43 of 9", records, sessions)
	}
	if n := counted(out, "log records of agents built with a coding agent"); n != 7 {
		t.Errorf("%d records of the company's own agent, want 7", n)
	}
	out.Observations = out.Observations[1:]

	// On a Mac it is the program that a scan of that machine finds, by a key both have.
	machine := devicekit.UUIDKey(bundle(t), "aaaaaaaa-1111-4222-8333-444444444444")
	mac := out.Observations[0]
	if mac.Kind != schema.KindAgent || mac.Role != schema.RoleFound || mac.AgentType != "coding_agent" || mac.Layer != 2 || mac.Confidence == 0 ||
		mac.Fingerprint != "process:claude" || !slices.Equal(mac.Keys, []string{"device-name:sams-macbook-pro.local", machine}) {
		t.Errorf("on the Mac: %+v", mac)
	}
	if _, ok := mac.Evidence["person_roles"]; ok {
		t.Error("who is signed in on a machine is taken for its owner")
	}
	// Elsewhere it is the person's own.
	person := out.Observations[2]
	if fp := "platform:opentelemetry:claude/person/" + shortHash("dana@corp.test"); person.Fingerprint != fp || !slices.Equal(person.Keys, []string{fp}) ||
		!slices.Equal(person.Evidence["person_roles"].([]string), []string{"device-owner"}) {
		t.Errorf("without a machine: %+v", person)
	}
	// A flag goes to the same agent, by its keys.
	for i, agent := range map[int]int{1: 0, 4: 3, 5: 3, 7: 6, 9: 8, 12: 11} {
		part, of := out.Observations[i], out.Observations[agent]
		if !slices.Equal(part.Keys, of.Keys) || part.Evidence["agent_id"] != of.Evidence["agent_id"] || part.Attributes["client"] != of.Evidence["agent_id"].(string)[:strings.Index(of.Evidence["agent_id"].(string), "/")] ||
			part.Attributes["part_type"] != "settings" || part.Attributes["scope"] != "user" || part.Attributes["name"] != "sessions" {
			t.Errorf("part %d is %+v, of %+v", i, part, of)
		}
	}
}

// Log records beside traces change nothing about the agents of the traces. A program that
// calls itself Gemini CLI or Qwen Code and has another tracer is an agent like any
// other, and anyone who can reach the Collector can send a log record in their name.
func TestSync_LogsBesideTraces(t *testing.T) {
	sample := opentelemetrytest.File(connectortest.Now) +
		line(service("gemini-cli"), agentRun("a1", "", "gemini-cli"), agentRun("a2", "a1", "helper")) +
		line(service("qwen-code"), agentRun("b1", "", "qwen-code"), agentRun("b2", "b1", "Explore")) +
		line(service("bot"), agentRun("c1", "", "gemini-cli"))
	alone := runLines(t, sample)
	for _, id := range []string{"gemini-cli/gemini-cli", "gemini-cli/helper", "qwen-code/qwen-code", "qwen-code/Explore", "bot/gemini-cli"} {
		record(t, alone, id)
	}
	dir := t.TempDir()
	write(t, dir, "traces.jsonl", sample, 0)
	logs := opentelemetrytest.Logs(connectortest.Now)
	delete(logs, "own-agent.jsonl") // an agent like those of the traces
	for name, lines := range logs {
		write(t, dir, name, lines, time.Minute)
	}
	both := run(t, defaultLimits, dir)
	want, _ := json.Marshal(alone.Observations)
	got, _ := json.Marshal(both.Observations[:len(alone.Observations)])
	if !bytes.Equal(got, want) {
		t.Errorf("beside log records the agents of the traces are\n%s\nand without them\n%s", got, want)
	}
	if len(both.Observations) != len(alone.Observations)+14 {
		t.Errorf("%d observations, want those of both", len(both.Observations))
	}
	for i, c := range alone.Counts {
		if both.Counts[i] != c {
			t.Errorf("count %v, want %v", both.Counts[i], c)
		}
	}
	wantGaps(t, both, GapAgentParts, GapWithoutMachine, GapPeopleNotNamed, GapServerNamesOff)

	// Both kinds in one line, and in one file.
	spans, records := strings.TrimSuffix(oneAgent("1", "A", "a"), "}\n"), strings.TrimPrefix(logLine(claudeLogs, attrs{"enduser.id": "dana@corp.test"}, event("user_prompt", nil)), "{")
	out := runLines(t, spans+","+records)
	wantAgents(t, out, map[string][]string{"bot/A": {"a"}, "claude/person/" + shortHash("dana@corp.test"): {}})
	wantGaps(t, out, GapAgentParts, GapWithoutMachine)
}

// Whoever has the files has the records of other programs too, and they are named.
func TestSync_LogsOfOthers(t *testing.T) {
	ours := logLine(claudeLogs, nil, event("user_prompt", attrs{"user.email": "dana@corp.test"}))
	out := runLines(t, ours, logLine("com.acme.shop", nil, attrs{"event.name": "order", "user.email": "kim@corp.test"}))
	wantReported(t, out, "Claude Code in claude of dana@corp.test, last 2026-01-15T08:30:00Z")
	wantGaps(t, out, append(logGaps, GapOtherLines)...)
}

// sent is a record of Claude Code, sent this long before the tests' now.
type sent struct {
	ago      time.Duration
	resource attrs
	attrs    attrs
}

func (s sent) line() string {
	line := logLine(claudeLogs, s.resource, s.attrs)
	from, to := connectortest.Now.Add(-time.Hour).UnixNano(), connectortest.Now.Add(-s.ago).UnixNano()
	return strings.ReplaceAll(line, fmt.Sprint(from), fmt.Sprint(to))
}

func TestPeople(t *testing.T) {
	prompt := func(session, person string) attrs {
		a := attrs{"event.name": "user_prompt", "session.id": session}
		if person != "" {
			a["user.email"] = person
		}
		return a
	}
	ten := func(person string) (lines []string) {
		for i := range 10 {
			lines = append(lines, sent{time.Duration(i+1) * time.Hour, nil, prompt(person+fmt.Sprint(i), person)}.line())
		}
		return lines
	}
	const hourAgo = ", last 2026-01-15T08:30:00Z"
	mac := attrs{"os.type": "darwin", "host.id": "12345678-1111-4222-8333-444444444444", "host.name": "mac-1"}
	team := attrs{"enduser.id": "team@corp.test"}
	for _, c := range []struct {
		name     string
		lines    []string
		want     []string
		sessions int
		gaps     []string
	}{
		{"ten sessions of one person", ten("dana@corp.test"), []string{"Claude Code in claude of dana@corp.test" + hourAgo}, 10, nil},
		{"two people", append(ten("dana@corp.test"), ten("kim@corp.test")...),
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo, "Claude Code in claude of kim@corp.test" + hourAgo}, 20, nil},
		{"one person written two ways", []string{sent{time.Hour, nil, prompt("s1", "Dana@Corp.test")}.line(), sent{2 * time.Hour, nil, prompt("s2", "dana@corp.test")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo}, 2, nil},
		{"the same session again", []string{sent{time.Hour, nil, prompt("s1", "dana@corp.test")}.line(), sent{time.Hour, nil, prompt("s1", "dana@corp.test")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo}, 1, nil},
		// The start of a session, before the person signed in.
		{"nobody first, then a person", []string{
			sent{2 * time.Hour, nil, attrs{"event.name": "mcp_server_connection", "session.id": "s1", "status": "connected", "server_name": "github"}}.line(),
			sent{time.Hour, nil, prompt("s1", "dana@corp.test")}.line(),
		}, []string{"Claude Code in claude of dana@corp.test with mcp:github" + hourAgo}, 1, nil},
		{"a person first, then nobody", []string{
			sent{2 * time.Hour, nil, prompt("s1", "dana@corp.test")}.line(),
			sent{time.Hour, nil, attrs{"event.name": "mcp_server_connection", "session.id": "s1", "status": "connected", "server_name": "github"}}.line(),
		}, []string{"Claude Code in claude of dana@corp.test with mcp:github" + hourAgo}, 1, nil},
		{"nobody at all", []string{sent{time.Hour, nil, prompt("s1", "")}.line(), sent{2 * time.Hour, nil, prompt("s2", "")}.line()},
			[]string{"Claude Code in claude" + hourAgo}, 2, []string{GapPeopleNotNamed}},
		{"no session either", []string{sent{time.Hour, nil, attrs{"event.name": "user_prompt"}}.line()},
			[]string{"Claude Code in claude" + hourAgo}, 0, []string{GapPeopleNotNamed}},
		{"somebody, and nobody", []string{sent{time.Hour, nil, prompt("s1", "dana@corp.test")}.line(), sent{2 * time.Hour, nil, prompt("s2", "")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo, "Claude Code in claude, last 2026-01-15T07:30:00Z"}, 2, []string{GapPeopleNotNamed}},
		{"on a Mac and without one", []string{sent{time.Hour, mac, prompt("s1", "dana@corp.test")}.line(), sent{2 * time.Hour, nil, prompt("s2", "dana@corp.test")}.line()},
			[]string{"Claude Code in device:mac-1 of dana@corp.test" + hourAgo, "Claude Code in claude of dana@corp.test, last 2026-01-15T07:30:00Z"}, 2, nil},
		{"two people on one Mac", []string{sent{time.Hour, mac, prompt("s1", "dana@corp.test")}.line(), sent{2 * time.Hour, mac, prompt("s2", "kim@corp.test")}.line()},
			[]string{"Claude Code in device:mac-1 of dana@corp.test" + hourAgo, "Claude Code in device:mac-1 of kim@corp.test, last 2026-01-15T07:30:00Z"}, 2, []string{"-" + GapWithoutMachine}},
		{"a Mac that got a new name", []string{
			sent{2 * time.Hour, attrs{"os.type": "darwin", "host.id": mac["host.id"], "host.name": "old-name"}, prompt("s1", "dana@corp.test")}.line(),
			sent{time.Hour, mac, prompt("s2", "dana@corp.test")}.line(),
		}, []string{"Claude Code in device:mac-1 of dana@corp.test" + hourAgo}, 2, []string{"-" + GapWithoutMachine}},
		// What the company told the program names a session only when none of its own
		// records names somebody.
		{"the company's address, then the sign-in", []string{sent{2 * time.Hour, team, prompt("s1", "")}.line(), sent{time.Hour, team, prompt("s1", "dana@corp.test")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo}, 1, nil},
		{"the sign-in, then the company's address", []string{sent{2 * time.Hour, team, prompt("s1", "dana@corp.test")}.line(), sent{time.Hour, team, prompt("s1", "")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo}, 1, nil},
		{"the company's address alone", []string{sent{time.Hour, team, prompt("s1", "")}.line(), sent{2 * time.Hour, team, prompt("s2", "")}.line()},
			[]string{"Claude Code in claude of team@corp.test" + hourAgo}, 2, nil},
		{"the company's address, and no session", []string{sent{time.Hour, team, attrs{"event.name": "user_prompt"}}.line()},
			[]string{"Claude Code in claude of team@corp.test" + hourAgo}, 0, nil},
		{"one session signed in, one not", []string{sent{time.Hour, team, prompt("s1", "dana@corp.test")}.line(), sent{2 * time.Hour, team, prompt("s2", "")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo, "Claude Code in claude of team@corp.test, last 2026-01-15T07:30:00Z"}, 2, nil},
		{"two who signed in to one session", []string{sent{time.Hour, nil, prompt("s1", "dana@corp.test")}.line(), sent{2 * time.Hour, nil, prompt("s1", "kim@corp.test")}.line()},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo, "Claude Code in claude of kim@corp.test, last 2026-01-15T07:30:00Z"}, 1, nil},
		{"one person on two programs", []string{sent{time.Hour, nil, prompt("s1", "dana@corp.test")}.line(), logLine("", nil, attrs{"event.name": "codex.user_prompt", "conversation.id": "s1", "user.email": "dana@corp.test"})},
			[]string{"Claude Code in claude of dana@corp.test" + hourAgo, "Codex in codex of dana@corp.test" + hourAgo}, 2, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			gaps := slices.Clone(logGaps)
			for _, g := range c.gaps {
				if not, ok := strings.CutPrefix(g, "-"); ok {
					gaps = slices.DeleteFunc(gaps, func(g string) bool { return g == not })
				} else {
					gaps = append(gaps, g)
				}
			}
			// In one file, in a file for each line, and the other way round.
			dir := t.TempDir()
			for i, l := range c.lines {
				write(t, dir, fmt.Sprintf("%02d.json", i), l, time.Duration(i)*time.Second)
			}
			backward := slices.Clone(c.lines)
			slices.Reverse(backward)
			for _, out := range []*connector.Output{runLines(t, c.lines...), run(t, defaultLimits, dir), runLines(t, backward...)} {
				wantReported(t, out, c.want...)
				wantGaps(t, out, gaps...)
				if n := counted(out, "sessions of coding agents"); n != c.sessions {
					t.Errorf("%d sessions, want %d", n, c.sessions)
				}
			}
		})
	}
}

// An agent that a company built with a coding agent is one of the company's, as its
// traces show it. Whom it worked for is in no output.
func TestSync_OwnAgent(t *testing.T) {
	const customer, seen = "kim@" + opentelemetrytest.Customers, ", last 2026-01-15T08:30:00Z"
	bot := func(name, customer string, more attrs) attrs {
		a := service(name)
		if customer != "" {
			a["enduser.id"] = customer
		}
		maps.Copy(a, more)
		return a
	}
	connected := func(server string, more attrs) attrs {
		return event("mcp_server_connection", merged(attrs{"status": "connected", "server_name": server}, more))
	}
	// Each record repeats what the company put on the resource.
	record := func(ago int, resource, a attrs) string {
		if who, ok := resource["enduser.id"]; ok {
			a = merged(a, attrs{"enduser.id": who})
		}
		return sent{time.Duration(ago) * time.Hour, resource, a}.line()
	}
	spans := line(service("support-bot"), testSpan{id: "a", kind: 1, ago: 2 * time.Hour, attrs: attrs{"gen_ai.operation.name": "invoke_agent", "session.id": "s1"}},
		toolCall("b", "a", "Bash"))
	spans = strings.Replace(spans, `"name":"tests"`, `"name":"com.anthropic.claude_code.tracing"`, 1)
	named := line(onKubernetes("support-bot", nil), agentRun("1", "", "Support"), toolCall("2", "1", "lookup"))
	pod := onKubernetes("claude-code", attrs{"enduser.id": customer})
	const cluster = "resource:kubernetes:lab/agents/deployment/support/app"

	for _, c := range []struct {
		name  string
		lines []string
		want  []string
		gaps  []string
		key   string
	}{
		{"two of its customers", []string{record(1, bot("support-bot", customer, nil), connected("orders", nil)), record(2, bot("support-bot", "lee@"+opentelemetrytest.Customers, nil), connected("payments", attrs{"session.id": "s2"}))},
			[]string{"support-bot in support-bot with mcp:orders mcp:payments" + seen}, []string{GapPeopleNotListed}, ""},
		{"nobody named", []string{record(1, bot("support-bot", "", nil), event("user_prompt", nil))},
			[]string{"support-bot in support-bot" + seen}, nil, ""},
		{"two agents", []string{record(1, bot("support-bot", "", nil), event("user_prompt", nil)), record(2, bot("refund-bot", "", nil), event("user_prompt", nil))},
			[]string{"refund-bot in refund-bot, last 2026-01-15T07:30:00Z", "support-bot in support-bot" + seen}, nil, ""},
		{"its traces too", []string{spans, record(1, bot("support-bot", customer, nil), connected("orders", nil))},
			[]string{"support-bot in support-bot with mcp:orders, last 2026-01-15T09:30:00Z"}, []string{GapPeopleNotListed}, ""},
		{"its traces too, which name it", []string{named, record(1, onKubernetes("support-bot", attrs{"enduser.id": customer}), connected("orders", nil))},
			[]string{"Support in support-bot with mcp:orders, last 2026-01-15T09:30:00Z"}, []string{GapPeopleNotListed}, cluster},
		{"in a pod, and no more is known of it", []string{record(1, attrs{"service.name": "claude-code", "k8s.pod.name": "support-7c9d8b6f5c-x2x7q", "enduser.id": customer}, connected("orders", nil))},
			[]string{"claude-code in claude-code with mcp:orders" + seen}, []string{GapPeopleNotListed}, ""},
		{"in a workload, by the name of the program", []string{record(1, pod, connected("orders", nil))},
			[]string{"claude-code in claude-code with mcp:orders" + seen}, []string{GapPeopleNotListed}, cluster},
		{"with no approvals, on a Mac", []string{record(1, bot("support-bot", "", attrs{"os.type": "darwin", "host.id": "12345678-1111-4222-8333-444444444444"}), event("tool_decision", attrs{"permission_mode": "bypassPermissions"}))},
			[]string{"support-bot in support-bot" + seen}, nil, ""},
		{"the names of its servers are off", []string{record(1, bot("support-bot", "", nil), event("mcp_server_connection", attrs{"status": "connected"}))},
			[]string{"support-bot in support-bot" + seen}, []string{GapServerNamesOff}, ""},
		{"beside a person's program", []string{record(1, bot("support-bot", customer, nil), connected("orders", nil)), record(1, bot("claude-code", "dana@corp.test", nil), connected("github", attrs{"session.id": "s2"}))},
			[]string{"support-bot in support-bot with mcp:orders" + seen, "Claude Code in claude of dana@corp.test with mcp:github" + seen}, append([]string{GapPeopleNotListed}, logGaps...), ""},
		// A company can give the program that its people use another name, too.
		{"a person who signed in", []string{record(1, bot("engineering-claude", "", nil), connected("github", attrs{"user.email": "dana@corp.test"}))},
			[]string{"Claude Code in claude of dana@corp.test with mcp:github" + seen}, logGaps, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			for range 2 {
				out := runLines(t, c.lines...)
				wantReported(t, out, c.want...)
				wantGaps(t, out, slices.Clone(c.gaps)...)
				if raw := string(must(json.Marshal(out))); strings.Contains(raw, opentelemetrytest.Customers) {
					t.Errorf("the output holds a customer: %s", raw)
				}
				if o := out.Observations[0]; o.AgentType == "workload" && c.key != "" && !slices.Contains(o.Keys, c.key) {
					t.Errorf("keys = %v, want %s among them", o.Keys, c.key)
				}
				slices.Reverse(c.lines)
			}
		})
	}
}

// merged is a with the attributes of b.
func merged(a, b attrs) attrs {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return all
}

// When approvals were off, and what a session with approvals on says about it.
func TestPeople_LastOff(t *testing.T) {
	mode := func(ago time.Duration, mode string) string {
		return sent{ago, nil, attrs{"event.name": "tool_decision", "session.id": "s1", "user.email": "dana@corp.test", "permission_mode": mode}}.line()
	}
	agent := "Claude Code in claude of dana@corp.test, last 2026-01-15T08:30:00Z"
	// The newest of the times they were off, and not the newest record.
	wantReported(t, runLines(t, mode(50*time.Hour, "bypassPermissions"), mode(26*time.Hour, "bypassPermissions"), mode(time.Hour, "default")),
		agent, "[approvals_off] in claude, last 2026-01-14T07:30:00Z")
	// Never seen off is not the same as always on, so nothing is said.
	out := runLines(t, mode(2*time.Hour, "default"), mode(time.Hour, "plan"))
	wantReported(t, out, agent)
	wantGaps(t, out, logGaps...)
}

// A server with no name is one that was not told, never none.
func TestPeople_ServerNamesOff(t *testing.T) {
	connected := func(ago time.Duration, more attrs) string {
		a := attrs{"event.name": "mcp_server_connection", "session.id": fmt.Sprint(ago), "user.email": "dana@corp.test", "status": "connected"}
		for k, v := range more {
			a[k] = v
		}
		return sent{ago, nil, a}.line()
	}
	for _, c := range []struct {
		name  string
		lines []string
		names string
		off   bool
	}{
		{"off", []string{connected(time.Hour, nil)}, "", true},
		{"on", []string{connected(time.Hour, attrs{"server_name": "github"})}, " with mcp:github", false},
		{"switched on since", []string{connected(3*time.Hour, nil), connected(time.Hour, attrs{"server_name": "github"})}, " with mcp:github", false},
		{"switched off since", []string{connected(3*time.Hour, attrs{"server_name": "github"}), connected(time.Hour, nil)}, " with mcp:github", true},
		{"one it could not reach", []string{connected(time.Hour, attrs{"status": "failed"})}, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := runLines(t, c.lines...)
			wantReported(t, out, "Claude Code in claude of dana@corp.test"+c.names+", last 2026-01-15T08:30:00Z")
			if want := slices.Clone(logGaps); c.off {
				wantGaps(t, out, append(want, GapServerNamesOff)...)
			} else {
				wantGaps(t, out, want...)
			}
			if got := slices.Contains(out.Notes, noteServerNames); got != c.off || len(noteServerNames) > 300 || len(notePeople) > 300 {
				t.Errorf("notes = %q", out.Notes)
			}
		})
	}
}

// Records can come from anyone who can reach the Collector.
func TestPeople_OddNames(t *testing.T) {
	key := "gh" + "p_" + strings.Repeat("a", 36)
	odd := []string{
		"/Users/dana/server.js", `C:\Users\dana\server.js`, "https://dana:pw@corp.test/x?key=" + key, key, strings.Repeat("long", 200),
		"Sup\x1b[31mport", "txt\u202eexe", "<img src=x onerror=alert(1)>", "node /home/dana/run.js", " ",
	}
	var lines []string
	for _, name := range append(odd, "good", "Google Drive") {
		// A machine's name is cleaned as in every source, so only a key is odd there.
		host := "mac-1"
		if name == key {
			host = key
		}
		lines = append(lines, sent{time.Hour, attrs{"os.type": "darwin", "host.id": "12345678-1111-4222-8333-444444444444", "host.name": host},
			attrs{"event.name": "mcp_server_connection", "session.id": name, "user.email": name + "@corp.test", "status": "connected", "server_name": name}}.line())
	}
	list := strings.Join(odd, ",") + ",good," + strings.Repeat("x", 70)
	lines = append(lines, logLine("", nil, attrs{"event.name": "codex.conversation_starts", "conversation.id": "c", "mcp_servers": list}),
		logLine("", nil, attrs{"event.name": "codex.conversation_starts", "conversation.id": "d", "mcp_servers": strings.Repeat("s,", maxServers)}))
	out := runLines(t, lines...)
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"/Users", "server.js", "dana:pw", "key=", key, "longlong", "[31m", "\u202e", "onerror", "alert", "run.js"} {
		if strings.Contains(string(raw), strings.Trim(string(must(json.Marshal(part))), `"`)) {
			t.Errorf("the output holds %q: %s", part, raw)
		}
	}
	for _, name := range []string{"mcp:good", "mcp:Google-Drive", "good@corp.test"} {
		if !strings.Contains(string(raw), name) {
			t.Errorf("the output has no %q: %s", name, raw)
		}
	}
	if !slices.Contains(gaps(out), connector.GapValuesLeftOut) {
		t.Errorf("gaps = %v: names were left out", gaps(out))
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A time that cannot be costs the time, not the record.
func TestPeople_OddTimes(t *testing.T) {
	const now, fileTime = "2026-01-15T09:30:00Z", "2026-01-15T06:30:00Z"
	at := func(ago time.Duration) string {
		return sent{ago, nil, attrs{"event.name": "tool_decision", "session.id": "s1", "user.email": "dana@corp.test", "permission_mode": "bypassPermissions"}}.line()
	}
	const decades = 40 * 365 * 24 * time.Hour
	for name, c := range map[string]struct {
		line    string
		file    time.Duration
		want    string
		leftOut bool
	}{
		"in the future":           {at(-decades), 3 * time.Hour, now, false},
		"none, so its file's":     {strings.ReplaceAll(at(time.Hour), "imeUnixNano", "ime"), 3 * time.Hour, fileTime, false},
		"before the report":       {at(decades), 3 * time.Hour, fileTime, false},
		"none, and its file's no": {at(decades), decades, now, true},
	} {
		t.Run(name, func(t *testing.T) {
			out := run(t, defaultLimits, write(t, t.TempDir(), "logs.json", c.line, c.file))
			wantReported(t, out, "Claude Code in claude of dana@corp.test, last "+c.want, "[approvals_off] in claude, last "+c.want)
			if got := slices.Contains(gaps(out), connector.GapValuesLeftOut); got != c.leftOut {
				t.Errorf("gaps = %v", gaps(out))
			}
		})
	}
}

// What a limit leaves out is the oldest.
func TestPeople_Limits(t *testing.T) {
	var lines []string
	for i := range 12 { // the oldest first, as in a file
		lines = append(lines, sent{time.Duration(12-i) * time.Hour, nil, attrs{"event.name": "mcp_server_connection", "session.id": fmt.Sprint(i),
			"user.email": fmt.Sprintf("p%02d@corp.test", i), "status": "connected", "server_name": fmt.Sprintf("server-%02d", i)}}.line())
	}
	path := write(t, t.TempDir(), "logs.json", strings.Join(lines, ""), 0)
	newest := func(n int) (want []string) {
		for i := 11; i > 11-n; i-- {
			want = append(want, fmt.Sprintf("Claude Code in claude of p%02d@corp.test with mcp:server-%02d, last %s", i, i, connectortest.Now.Add(-time.Duration(12-i)*time.Hour).Format(time.RFC3339)))
		}
		return want
	}
	for name, c := range map[string]struct {
		set  func(*limits)
		want []string
		gap  string
	}{
		// Each person here is a session, a person and a server.
		"what is kept": {func(l *limits) { l.spans = 9 }, newest(3), GapOlderTraces},
		"names":        {func(l *limits) { l.sayings = 3 }, nil, connector.GapValuesLeftOut},
		"agents":       {func(l *limits) { l.agents = 3 }, newest(3), GapAgentsLeftOut},
		"none":         {func(*limits) {}, newest(12), ""},
		"just enough":  {func(l *limits) { l.spans, l.sayings, l.agents = 36, 12, 12 }, newest(12), ""},
	} {
		t.Run(name, func(t *testing.T) {
			small := defaultLimits
			c.set(&small)
			out := run(t, small, path)
			if want := slices.Clone(logGaps); c.gap != "" {
				wantGaps(t, out, append(want, c.gap)...)
			} else {
				wantGaps(t, out, want...)
			}
			if c.want == nil { // everybody, and the names that fit
				c.want = newest(12)
				for i, s := range c.want[3:] {
					who, rest, _ := strings.Cut(s, " with ")
					_, last, _ := strings.Cut(rest, ",")
					c.want[3+i] = who + "," + last
				}
			}
			wantReported(t, out, c.want...)
		})
	}
}

// Of the servers of one coding agent, as many as a report takes are kept: the newest,
// and of one long list its first. The run says that some are missing.
func TestPeople_ManyServers(t *testing.T) {
	list := func(n int) (names []string) {
		for i := range n {
			names = append(names, fmt.Sprintf("server-%03d", i))
		}
		return names
	}
	record := func(names ...string) string {
		return logLine("", nil, attrs{"event.name": "codex.conversation_starts", "conversation.id": "c", "user.email": "dana@corp.test", "mcp_servers": strings.Join(names, ",")})
	}
	each := func(names []string) (lines []string) { // the oldest first
		for _, name := range names {
			lines = append(lines, record(name))
		}
		return lines
	}
	for name, c := range map[string]struct {
		lines []string
		from  int // the first that is kept
		all   bool
	}{
		"as many as fit in one record":  {[]string{record(list(200)...)}, 0, true},
		"one more":                      {[]string{record(list(201)...)}, 0, false},
		"as many as fit in all records": {each(list(200)), 0, true},
		"one record more":               {each(list(201)), 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			out := runLines(t, c.lines...)
			got, _ := out.Observations[0].Evidence["connectors"].([]string)
			if len(got) != 200 || got[0] != fmt.Sprintf("mcp:server-%03d", c.from) {
				t.Errorf("%d servers, the first is %v", len(got), got[:min(1, len(got))])
			}
			if want := slices.Clone(logGaps); c.all {
				wantGaps(t, out, want...)
			} else {
				wantGaps(t, out, append(want, connector.GapValuesLeftOut)...)
			}
		})
	}
	// The rest of a list is not even looked at.
	records, _ := readLogs([]byte(record(list(5000)...)), bundle(t))
	if n := len(records[0].servers); n != 200 {
		t.Errorf("%d servers of one record", n)
	}
}

// With a marked value in every place that is not on the list, the report is the same
// and holds none of them: not in the output, the notes, the log or an error.
func TestSync_NoContentOfLogsComesOut(t *testing.T) {
	sync := func(change func(string) string, l limits) (*connector.Output, string) {
		dir := t.TempDir()
		for name, lines := range opentelemetrytest.Logs(connectortest.Now) {
			write(t, dir, name, change(lines), 0)
		}
		var log bytes.Buffer
		in := connectortest.Input(map[string]string{"path": dir}, nil)
		in.Log, in.Signatures = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})), bundle(t)
		out, err := (&Connector{limits: l}).Sync(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		connectortest.Check(t, New().Info(), out)
		return out, log.String()
	}
	plain, _ := sync(func(s string) string { return s }, defaultLimits)
	all := func(lines string) string {
		var b strings.Builder
		for line := range strings.Lines(lines) {
			full, _ := swapped(t, line)
			b.WriteString(full)
		}
		return b.String()
	}
	small := defaultLimits
	small.line, small.block = 4000, 1000
	for name, c := range map[string]struct {
		change func(string) string
		limits limits
		same   bool
	}{
		"as it was sent":       {func(s string) string { return s }, defaultLimits, true},
		"in every other place": {all, defaultLimits, true},
		"broken lines": {func(s string) string {
			return all(s) + all(s)[:3000] + "\n{broken " + opentelemetrytest.Planted + "}\n"
		}, defaultLimits, true},
		"long lines": {all, small, false},
	} {
		t.Run(name, func(t *testing.T) {
			out, log := sync(c.change, c.limits)
			raw := string(must(json.Marshal(out)))
			for what, got := range map[string]string{"output": raw, "log": log, "Go's own print": fmt.Sprintf("%+v", out)} {
				if i := strings.Index(got, opentelemetrytest.Planted); i >= 0 {
					t.Errorf("the %s holds content: %.60s", what, got[i:])
				}
			}
			if a, b := reported(plain), reported(out); c.same && !slices.Equal(a, b) {
				t.Errorf("reported\n\t%s\nwant\n\t%s", strings.Join(b, "\n\t"), strings.Join(a, "\n\t"))
			}
			// Nor the ids that only tell sessions, accounts and installations apart.
			for _, id := range []string{opentelemetrytest.Customers, "66666666-aaaa", "11111111-aaaa", "22222222-aaaa", "0199a000-1111", "0a0a0a0a", "0b0b0b0b", "0c0c0c0c", "eeeeeeee-1111", "0f0f0f0f", "AAAAAAAA-1111", "aaaaaaaa-1111"} {
				if strings.Contains(raw, id) {
					t.Errorf("the output holds the id %s", id)
				}
			}
		})
	}
}
