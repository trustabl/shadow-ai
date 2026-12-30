// Package storetest helps test the sources that read a trace store. It makes a pass over
// a fake server the way the command does, and checks what came of it.
package storetest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

type (
	attrs = tracestest.Attrs
	span  = tracestest.Span
	trace = tracestest.Trace
)

// Agent is a trace of one agent that calls one tool.
func Agent(id, service, agent, tool string, ago time.Duration) tracestest.Trace {
	run, call := tracestest.Run("a", "", agent), tracestest.Tool("b", "a", tool)
	run.Trace, call.Trace, run.Ago, call.Ago = id, id, ago, ago
	return trace{{Resource: tracestest.Service(service), Spans: []span{run, call}}}
}

// Web is a trace of a service that says nothing of agents.
func Web(id, service string, ago time.Duration) tracestest.Trace {
	s := tracestest.Web("a", "")
	s.Trace, s.Ago = id, ago
	return trace{{Resource: tracestest.Service(service), Spans: []span{s}}}
}

// Sample is a small store. An agent on Kubernetes answers a customer: it asks a model,
// calls tools and an MCP server, and hands a refund to a second agent. The MCP server's
// own span is of another service. A third agent ran the day before, and a shop has no
// agent.
func Sample() []tracestest.Trace {
	support := attrs{"service.name": "support-api", "deployment.environment.name": "production", "k8s.cluster.name": "lab",
		"k8s.namespace.name": "agents", "k8s.deployment.name": "support-agent", "k8s.container.name": "agent"}
	at := func(ago time.Duration, s span) span { s.Ago = ago; return s }
	const run, step = 2 * time.Hour, 2*time.Hour + time.Minute
	ticket := tracestest.Tool("d", "a", "create_ticket")
	ticket.Attrs["mcp.method.name"] = "tools/call"
	return []trace{{
		{Resource: support, Spans: []span{
			at(run, tracestest.Run("a", "", "Support")),
			at(step, span{ID: "b", Parent: "a", Kind: 3, Attrs: attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": "gpt-5"}}),
			at(step, tracestest.Tool("c", "a", "lookup_order")),
			at(step, ticket),
			at(step, tracestest.Run("e", "a", "Refunds")),
			at(step, tracestest.Tool("f", "e", "issue_refund")),
		}},
		{Resource: tracestest.Service("tickets-mcp"), Spans: []span{
			at(step, span{ID: "9", Parent: "d", Kind: 2, Attrs: attrs{"mcp.method.name": "tools/call"}}),
		}},
	}, Agent("2", "travel-web", "Concierge", "find_flights", 26*time.Hour), Web("3", "shop", 0)}
}

// Pass is one pass of a source.
type Pass struct {
	Settings, Credential map[string]string
	MaxBody              int64         // of one answer
	RequestTimeout       time.Duration // of one request
	Timeout              time.Duration // of the pass
}

// Result is how a pass went.
type Result struct {
	connector.Result
	t      testing.TB
	source connector.Info
}

var embedded = sync.OnceValues(signatures.Embedded)

// Run makes the pass, with the server's address as the url setting. Whatever the test
// is about, nothing that a trace holds besides names and ids may come out.
func (p Pass) Run(t testing.TB, c connector.Connector, address string) Result {
	t.Helper()
	client := connectortest.Options()
	client.MaxBody, client.Timeout = p.MaxBody, p.RequestTimeout
	settings := map[string]string{"url": address}
	for k, v := range p.Settings {
		settings[k] = v
	}
	bundle, err := embedded()
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	runner := connector.Runner{Client: client, Now: func() time.Time { return connectortest.Now }, Timeout: p.Timeout, Signatures: bundle,
		Log: slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	results, err := runner.Run(t.Context(), []connector.Job{{Connector: c, Settings: settings, Credential: p.Credential}})
	if err != nil {
		t.Fatal(err)
	}
	r := Result{Result: results[0], t: t, source: c.Info()}
	if r.Output != nil {
		connectortest.Check(t, r.source, r.Output)
	}
	raw, _ := json.Marshal(results[0])
	if all := string(raw) + log.String() + fmt.Sprintf("%+v %v", r.Output, r.Problem); strings.Contains(all, tracestest.Planted) {
		t.Errorf("content came out: %s", all)
	}
	return r
}

// Agents is each agent's id with the tools, servers and models it was seen using.
func (r Result) Agents() map[string][]string {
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

// WantAgents checks them.
func (r Result) WantAgents(want map[string][]string) {
	r.t.Helper()
	if got := r.Agents(); fmt.Sprint(got) != fmt.Sprint(want) {
		r.t.Errorf("agents = %v, want %v (%+v)", got, want, r.Problem)
	}
}

// WantCodingAgents checks the records of a pass over tracestest.Coding: one for each
// program.
func (r Result) WantCodingAgents() {
	r.t.Helper()
	r.WantAgents(map[string][]string{
		"claude/no-person":         {"lookup", "mcp:orders", "model:claude-opus-4-1"},
		"gemini-cli/no-person":     {"run_shell_command", "model:gemini-3-pro"},
		"github-copilot/no-person": {"bash", "readFile", "runSubagent", "searchFiles", "model:gpt-4o"},
		"goose/no-person":          {"developer__shell", "model:claude-sonnet-4-5"},
		"qwen-code/no-person":      {"agent", "grep_search", "model:qwen3-coder-plus"},
	})
	for _, o := range r.Output.Observations {
		if o.AgentType != "coding_agent" || o.Person != "" || !slices.Equal(o.Keys, []string{o.Fingerprint}) {
			r.t.Errorf("record = %+v", o)
		}
	}
	for _, name := range traces.CodingAgentGaps {
		if !slices.ContainsFunc(r.Gaps, func(g connector.Gap) bool { return g.Name == name }) {
			r.t.Errorf("no gap %s", name)
		}
	}
	r.WantGaps() // and none of those makes it partly read
}

// WantGaps checks the gaps beyond those the source always has and those that are only
// named, each as name=reason, and that the pass is partial when it has one.
func (r Result) WantGaps(want ...string) {
	r.t.Helper()
	var got []string
	for _, g := range r.Gaps {
		if !slices.Contains(r.source.Gaps, g.Name) && !slices.Contains(r.source.SideGaps, g.Name) {
			got = append(got, g.Name+"="+g.Reason)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.t.Errorf("gaps = %v, want %v", got, want)
	}
	status := connector.StatusUsed
	if len(want) > 0 {
		status = connector.StatusPartial
	}
	if r.Status != status {
		r.t.Errorf("status = %s, want %s (%+v)", r.Status, status, r.Problem)
	}
}

// WantProblem checks why a pass read nothing.
func (r Result) WantProblem(code, says string) {
	r.t.Helper()
	if r.Problem == nil || r.Problem.Code != code || !strings.Contains(r.Problem.Message, says) {
		r.t.Errorf("status %s, problem = %+v, want %s: %s", r.Status, r.Problem, code, says)
	}
}

// WantSample checks the records of a pass over Sample.
func (r Result) WantSample() {
	r.t.Helper()
	uses := map[string]string{}
	var support schema.Observation
	for _, o := range r.Output.Observations {
		uses[o.Name] = fmt.Sprint(o.Evidence["tools"], o.Evidence["connectors"])
		if o.Name == "Support" {
			support = o
		}
	}
	want := map[string]string{
		"Support":   "[create_ticket lookup_order] [mcp:tickets-mcp model:gpt-5]",
		"Refunds":   "[issue_refund] <nil>",
		"Concierge": "[find_flights] <nil>",
	}
	if fmt.Sprint(uses) != fmt.Sprint(want) {
		r.t.Errorf("agents used %v, want %v", uses, want)
	}
	const place = "resource:kubernetes:lab/agents/deployment/support-agent/agent"
	id := r.source.ID
	if !strings.HasPrefix(support.Fingerprint, "platform:"+id+":support-api/Support@") ||
		!slices.Equal(support.Keys, []string{support.Fingerprint, place}) || support.ObservedAt != "2026-01-15T07:30:00Z" ||
		support.Evidence["platform"] != id || support.Evidence["environment"] != "production" ||
		support.AgentType != "workload" || support.Source != "service:support-api" {
		r.t.Errorf("record = %+v", support)
	}
}
