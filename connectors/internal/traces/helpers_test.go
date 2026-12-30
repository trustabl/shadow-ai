package traces

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
	"github.com/trustabl/shadow-ai/signatures"
)

type attrs = tracestest.Attrs

// testSpan is a tracestest.Span.
type testSpan struct {
	trace, id, parent string
	kind              int
	ago               time.Duration
	attrs             attrs
}

// line is one batch: the spans one service sent.
func line(service attrs, spans ...testSpan) string { return by("", service, spans...) }

// by is one batch that the tracer of this name wrote.
func by(tracer string, service attrs, spans ...testSpan) string {
	b := tracestest.Batch{Resource: service, Scope: tracer}
	for _, s := range spans {
		b.Spans = append(b.Spans, tracestest.Span{Trace: s.trace, ID: s.id, Parent: s.parent, Kind: s.kind, Ago: s.ago, Attrs: s.attrs})
	}
	return jsonOf(tracestest.Bare(connectortest.Now, b))
}

func jsonOf(resourceSpans []map[string]any) string {
	raw, err := json.Marshal(map[string]any{"resourceSpans": resourceSpans})
	if err != nil {
		panic(err)
	}
	return string(raw) + "\n"
}

func padded(id string, size int) string { return strings.Repeat("0", size-len(id)) + id }

func service(name string) attrs { return tracestest.Service(name) }

// agentRun is a run of a named agent.
func agentRun(id, parent, name string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: tracestest.Run(id, parent, name).Attrs}
}

// toolCall is a tool call that does not say whose it is, as the conventions
// allow.
func toolCall(id, parent, tool string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: tracestest.Tool(id, parent, tool).Attrs}
}

// oneAgent is a trace of one agent that calls one tool.
func oneAgent(trace, name, tool string) string {
	run, call := agentRun("a", "", name), toolCall("b", "a", tool)
	run.trace, call.trace = trace, trace
	return line(service("bot"), run, call)
}

func onKubernetes(service string, more attrs) attrs {
	a := attrs{"service.name": service, "k8s.cluster.name": "lab", "k8s.namespace.name": "agents", "k8s.deployment.name": "support", "k8s.container.name": "app"}
	maps.Copy(a, more)
	return a
}

// info is a source of traces, for the checks of its output.
var info = connector.Info{
	ID: "traces", Name: "Traces", Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryTelemetry, Mode: connector.ModeSnapshot,
}

var embedded = sync.OnceValues(signatures.Embedded)

// hold keeps the spans of the batches. The detection data is the embedded one.
func hold(t *testing.T, l Limits, bySession bool, lines ...string) *Spans {
	t.Helper()
	bundle, err := embedded()
	if err != nil {
		t.Fatal(err)
	}
	spans := New(l, bundle)
	spans.BySession = bySession
	for one := range strings.Lines(strings.Join(lines, "")) {
		b, ok := Parse([]byte(one))
		if !ok {
			t.Fatalf("a batch does not parse: %.100s", one)
		}
		spans.Add(b.Spans, connectortest.Now)
	}
	return spans
}

// run reads the batches with the limits and checks the output as a report would.
func run(t *testing.T, l Limits, lines ...string) *connector.Output {
	t.Helper()
	out := &connector.Output{}
	hold(t, l, false, lines...).Report(out, info.ID, connectortest.Now)
	connectortest.Check(t, info, out)
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), tracestest.Planted) {
		t.Errorf("the output holds content: %s", raw)
	}
	return out
}

func runLines(t *testing.T, lines ...string) *connector.Output {
	t.Helper()
	return run(t, DefaultLimits, lines...)
}

func wantGaps(t *testing.T, out *connector.Output, want ...string) {
	t.Helper()
	var got []string
	for _, g := range out.SortedGaps() {
		got = append(got, g.Name)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("gaps = %v, want %v", got, want)
	}
}

func counted(out *connector.Output, what string) int {
	for _, c := range out.Counts {
		if strings.HasPrefix(c.What, what) {
			return c.N
		}
	}
	return -1
}

// wantAgents checks each record's agent id with what its evidence lists.
func wantAgents(t *testing.T, out *connector.Output, want map[string][]string) {
	t.Helper()
	got := map[string][]string{}
	for _, o := range out.Observations {
		id := o.Evidence["agent_id"].(string)
		got[id] = []string{}
		for _, field := range []string{"tools", "connectors"} {
			if list, ok := o.Evidence[field].([]string); ok {
				got[id] = append(got[id], list...)
			}
		}
	}
	for id, uses := range want {
		if have, ok := got[id]; !ok {
			t.Errorf("no agent %s, have %v", id, got)
		} else if !slices.Equal(have, uses) {
			t.Errorf("%s used %v, want %v", id, have, uses)
		}
		delete(got, id)
	}
	for id := range got {
		t.Errorf("agent %s is not expected", id)
	}
}
