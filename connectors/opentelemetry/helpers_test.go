package opentelemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// attrs are attributes by name: a string, an int or a list of strings.
type attrs map[string]any

// testSpan is one span. Its ids are short hexadecimal, and its trace is "1"
// unless it says otherwise. It ends seconds before the tests' now.
type testSpan struct {
	trace, id, parent string
	kind              int
	ago               time.Duration
	attrs             attrs
}

func padded(id string, size int) string {
	if id == "" {
		return ""
	}
	return strings.Repeat("0", size-len(id)) + id
}

// otlp writes attributes as OTLP JSON does.
func otlp(a attrs) []map[string]any {
	list := []map[string]any{}
	for name, v := range a {
		var value map[string]any
		switch v := v.(type) {
		case string:
			value = map[string]any{"stringValue": v}
		case int:
			value = map[string]any{"intValue": strconv.Itoa(v)}
		case []string:
			items := []map[string]any{}
			for _, s := range v {
				items = append(items, map[string]any{"stringValue": s})
			}
			value = map[string]any{"arrayValue": map[string]any{"values": items}}
		}
		list = append(list, map[string]any{"key": name, "value": value})
	}
	return list
}

// line is one line of a trace file: the spans one service sent.
func line(service attrs, spans ...testSpan) string {
	var list []map[string]any
	for _, s := range spans {
		if s.trace == "" {
			s.trace = "1"
		}
		end := connectortest.Now.Add(-s.ago)
		list = append(list, map[string]any{
			"traceId":           padded(s.trace, 32),
			"spanId":            padded(s.id, 16),
			"parentSpanId":      padded(s.parent, 16),
			"name":              "a span",
			"kind":              s.kind,
			"startTimeUnixNano": strconv.FormatInt(end.Add(-time.Second).UnixNano(), 10),
			"endTimeUnixNano":   strconv.FormatInt(end.UnixNano(), 10),
			"attributes":        otlp(s.attrs),
		})
	}
	raw, err := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": otlp(service)},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "tests"}, "spans": list}},
	}}})
	if err != nil {
		panic(err)
	}
	return string(raw) + "\n"
}

func service(name string) attrs { return attrs{"service.name": name} }

// agentRun is a run of a named agent.
func agentRun(id, parent, name string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": name}}
}

// toolCall is a tool call that does not say whose it is, as the conventions
// allow.
func toolCall(id, parent, tool string) testSpan {
	return testSpan{id: id, parent: parent, kind: 1, attrs: attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": tool}}
}

var embedded = sync.OnceValues(signatures.Embedded)

// bundle is the detection data that a run is given.
func bundle(t testing.TB) *signatures.Bundle {
	t.Helper()
	b, err := embedded()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// write puts content in a file under dir, making folders on the way, and sets
// when it was changed.
func write(t *testing.T, dir, name, content string, ago time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	changed := connectortest.Now.Add(-ago)
	if err := os.Chtimes(path, changed, changed); err != nil {
		t.Fatal(err)
	}
	return path
}

// run reads path with the limits and checks the output as a report would.
func run(t *testing.T, l limits, path string) *connector.Output {
	t.Helper()
	c := &Connector{limits: l}
	in := connectortest.Input(map[string]string{"path": path}, nil)
	in.Signatures = bundle(t)
	out, err := c.Sync(t.Context(), in)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	connectortest.Check(t, c.Info(), out)
	return out
}

// runLines reads lines from one file.
func runLines(t *testing.T, lines ...string) *connector.Output {
	t.Helper()
	return run(t, defaultLimits, write(t, t.TempDir(), "traces.json", strings.Join(lines, ""), 0))
}

func gaps(out *connector.Output) []string {
	var names []string
	for _, g := range out.SortedGaps() {
		names = append(names, g.Name)
	}
	return names
}

func wantGaps(t *testing.T, out *connector.Output, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := gaps(out); !slices.Equal(got, want) {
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

// agentsOf is each record's agent id with what its evidence lists.
func agentsOf(out *connector.Output) map[string][]string {
	all := map[string][]string{}
	for _, o := range out.Observations {
		id := o.Evidence["agent_id"].(string)
		all[id] = []string{}
		for _, field := range []string{"tools", "connectors"} {
			if list, ok := o.Evidence[field].([]string); ok {
				all[id] = append(all[id], list...)
			}
		}
	}
	return all
}

func wantAgents(t *testing.T, out *connector.Output, want map[string][]string) {
	t.Helper()
	got := agentsOf(out)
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

func record(t *testing.T, out *connector.Output, id string) schema.Observation {
	t.Helper()
	for _, o := range out.Observations {
		if o.Evidence["agent_id"] == id {
			return o
		}
	}
	t.Fatalf("no agent %s, have %v", id, agentsOf(out))
	return schema.Observation{}
}
