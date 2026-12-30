// Package tracestest builds traces for the tests and the fakes of the sources that
// read them, the way a Collector and Jaeger write them and the way Grafana Tempo
// does.
//
// Every place in them that can hold content holds a marked value, which no output
// may show, but for those that Bare writes.
package tracestest

import (
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"iter"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Planted marks the values that no output may show.
const Planted = "PLANTEDSECRET"

// Content lists attributes that hold what a person, a model or a tool wrote, or
// that say who a person is or where they are. None may be read.
var Content = []string{
	"gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.system_instructions", "gen_ai.tool.definitions",
	"gen_ai.tool.call.arguments", "gen_ai.tool.call.result", "gen_ai.tool.call.id", "gen_ai.tool.description",
	"gen_ai.agent.description", "gen_ai.main_agent.description",
	"gen_ai.retrieval.query.text", "gen_ai.retrieval.documents", "gen_ai.memory.records", "gen_ai.memory.query.text",
	"gen_ai.prompt", "gen_ai.prompt.0.content", "gen_ai.prompt.name", "gen_ai.prompt.variables",
	"gen_ai.completion", "gen_ai.completion.0.content", "gen_ai.completion.0.tool_calls.0.arguments",
	"gen_ai.evaluation.explanation", "gen_ai.headers", "gen_ai.user", "gen_ai.openai.api_base",
	"gen_ai.task.input", "gen_ai.task.output",
	"gcp.vertex.agent.llm_request", "gcp.vertex.agent.llm_response", "gcp.vertex.agent.tool_call_args",
	"gcp.vertex.agent.tool_response", "gcp.vertex.agent.data",
	"mcp.resource.uri", "mcp.session.id", "mcp.request.argument", "mcp.response.value", "mcp.session.init_options",
	"input.value", "output.value", "llm.input_messages", "llm.input_messages.0.message.content",
	"llm.output_messages.0.message.content", "llm.prompts", "llm.tools.0.tool.json_schema", "llm.invocation_parameters",
	"llm.prompt_template.template", "llm.prompt_template.variables", "llm.headers", "llm.user",
	"tool.description", "tool.parameters", "tool.json_schema", "metadata", "retrieval.documents.0.document.content",
	"traceloop.entity.input", "traceloop.entity.output", "traceloop.association.properties.user_id",
	"traceloop.prompt.template", "traceloop.prompt.template_variables",
	"ai.prompt", "ai.prompt.messages", "ai.prompt.tools", "ai.response.text", "ai.response.toolCalls", "ai.response.object",
	"ai.toolCall.args", "ai.toolCall.result", "ai.request.headers.authorization", "ai.settings.maxRetries",
	"ai.telemetry.metadata.userId", "ai.value", "ai.values", "ai.embedding", "ai.schema",
	"client.address", "client.port", "user.id", "user.email", "enduser.id", "source.address",
	"url.full", "url.query", "http.url", "http.request.header.authorization", "db.statement", "db.query.text",
	"exception.message", "exception.stacktrace", "process.command_line", "process.command_args", "process.owner",
	"host.name", "host.ip",
}

// Sessions lists the attributes that hold the id of a conversation. They are read of
// coding agents alone, and no output may show one.
var Sessions = []string{"gen_ai.conversation.id", "session.id"}

// Attrs are attributes by name: a string, an int or a list of strings.
type Attrs = map[string]any

// Span is one span. Its ids are short hexadecimal, and its trace is "1" unless it
// says otherwise. It ran for a second, which ended Ago before now.
type Span struct {
	Trace, ID, Parent string
	Kind              int
	Ago               time.Duration
	Attrs             Attrs
}

// Start is when the span began.
func (s Span) Start(now time.Time) time.Time { return now.Add(-s.Ago - time.Second) }

// Batch is spans that one program sent.
type Batch struct {
	Resource Attrs
	// Scope is the name of the tracer that wrote them, when it matters.
	Scope string
	Spans []Span
}

// Trace is one trace, by what each program sent of it.
type Trace []Batch

// ID is the trace's id at its full length, in hexadecimal.
func (t Trace) ID() string { return padded(cmp.Or(t[0].Spans[0].Trace, "1"), 32) }

// Start is when its first span began, and End is when its last one did end.
func (t Trace) Start(now time.Time) time.Time { start, _ := t.times(now); return start }
func (t Trace) End(now time.Time) time.Time   { _, end := t.times(now); return end }

func (t Trace) times(now time.Time) (start, end time.Time) {
	for _, s := range t.Spans() {
		at := s.Start(now)
		if start.IsZero() || at.Before(start) {
			start = at
		}
		if at = at.Add(time.Second); at.After(end) {
			end = at
		}
	}
	return start, end
}

// Spans are its spans, each with the resource of its program.
func (t Trace) Spans() iter.Seq2[Attrs, Span] {
	return func(yield func(Attrs, Span) bool) {
		for _, b := range t {
			for _, s := range b.Spans {
				if !yield(b.Resource, s) {
					return
				}
			}
		}
	}
}

// Count is how many of its spans have what is asked of them.
func (t Trace) Count(which func(resource Attrs, s Span) bool) int {
	n := 0
	for resource, s := range t.Spans() {
		if which(resource, s) {
			n++
		}
	}
	return n
}

// Service is the resource of a program with a name.
func Service(name string) Attrs { return Attrs{"service.name": name} }

// Run is a run of a named agent.
func Run(id, parent, agent string) Span {
	return Span{ID: id, Parent: parent, Kind: 1, Attrs: Attrs{"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": agent}}
}

// Tool is a call of a tool that does not say whose it is, as the conventions allow.
func Tool(id, parent, tool string) Span {
	return Span{ID: id, Parent: parent, Kind: 1, Attrs: Attrs{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": tool}}
}

// Web is a span that says nothing of agents.
func Web(id, parent string) Span {
	return Span{ID: id, Parent: parent, Kind: 2, Attrs: Attrs{"http.request.method": "POST"}}
}

// Demo is what a small store keeps: an agent in a pod that asks a model, and calls a tool
// of its own and one of an MCP server, and a shop with no agent.
func Demo(service, agent, tool, server, serverTool string) []Trace {
	ask := Span{ID: "b", Parent: "a", Kind: 3, Attrs: Attrs{"gen_ai.operation.name": "chat", "gen_ai.request.model": "gpt-5"}}
	call := Tool("d", "a", serverTool)
	call.Attrs["mcp.method.name"], call.Attrs["server.address"] = "tools/call", server
	visit := Web("a", "")
	visit.Trace = "2"
	inPod := Service(service)
	inPod["k8s.pod.name"] = service + "-7c9d8b6f5c-x2x7q"
	return []Trace{
		{{Resource: inPod, Spans: []Span{Run("a", "", agent), ask, Tool("c", "a", tool), call}}},
		{{Resource: Service("web-shop"), Spans: []Span{visit}}},
	}
}

func padded(id string, size int) string {
	if id == "" {
		return ""
	}
	return strings.Repeat("0", size-len(id)) + id
}

type object = map[string]any

// OTLP is the batches as OTLP JSON has them: the value of "resourceSpans".
func OTLP(now time.Time, batches ...Batch) []object {
	return write(now, batches, padded, byNumber, true)
}

// Bare is the same with nothing but names and ids in it, for tests with many spans.
func Bare(now time.Time, batches ...Batch) []object {
	return write(now, batches, padded, byNumber, false)
}

// Protobuf is the same as OTLP the way Grafana Tempo writes it: ids in base64 and
// kinds by name.
func Protobuf(now time.Time, batches ...Batch) []object {
	return write(now, batches, inBase64, byName, true)
}

func inBase64(id string, size int) string {
	raw, err := hex.DecodeString(padded(id, size))
	if err != nil {
		panic("tracestest: " + err.Error())
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func byNumber(kind int) any { return kind }

func byName(kind int) any {
	return []string{"SPAN_KIND_UNSPECIFIED", "SPAN_KIND_INTERNAL", "SPAN_KIND_SERVER", "SPAN_KIND_CLIENT", "SPAN_KIND_PRODUCER", "SPAN_KIND_CONSUMER"}[kind]
}

func write(now time.Time, batches []Batch, id func(short string, size int) string, kind func(int) any, plant bool) []object {
	out := []object{}
	for _, b := range batches {
		spans := []object{}
		for _, s := range b.Spans {
			at := func(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }
			one := object{
				"traceId": id(cmp.Or(s.Trace, "1"), 32), "spanId": id(s.ID, 16), "name": "a span", "kind": kind(s.Kind),
				"startTimeUnixNano": at(s.Start(now)), "endTimeUnixNano": at(s.Start(now).Add(time.Second)), "attributes": attributes(s.Attrs),
			}
			if s.Parent != "" {
				one["parentSpanId"] = id(s.Parent, 16)
			}
			if plant {
				one["name"], one["traceState"] = secret("span name"), "vendor="+secret("trace state")
				one["attributes"] = append(attributes(s.Attrs), planted(s.Attrs)...)
				one["events"] = []object{{"timeUnixNano": at(s.Start(now)), "name": secret("event name"), "attributes": append(planted(nil), attributes(Attrs{"gen_ai.tool.name": secret("event")})...)}}
				one["links"] = []object{{"traceId": id("1", 32), "spanId": id("1", 16), "attributes": planted(nil)}}
				one["status"] = object{"code": 2, "message": secret("status")}
			}
			spans = append(spans, one)
		}
		resource, scope := attributes(b.Resource), object{"name": cmp.Or(b.Scope, "a library")}
		if plant {
			resource = append(resource, attributes(Attrs{"process.command_line": secret("command line"), "host.name": secret("host")})...)
			scope = object{"name": cmp.Or(b.Scope, secret("scope")), "version": secret("version"), "attributes": planted(nil)}
		}
		out = append(out, object{"resource": object{"attributes": resource}, "scopeSpans": []object{{"scope": scope, "spans": spans}}})
	}
	return out
}

func secret(where string) string { return Planted + "-" + where }

// planted has a marked value for everything that can hold content, and for the session
// when the span itself gives none.
func planted(own Attrs) []object {
	names := Content
	if !slices.ContainsFunc(Sessions, func(name string) bool { return own[name] != nil }) {
		names = slices.Concat(Content, Sessions)
	}
	all := Attrs{}
	for _, name := range names {
		all[name] = secret(name)
	}
	return attributes(all)
}

// attributes writes them in the order of their names.
func attributes(a Attrs) []object {
	list := []object{}
	for name, v := range a {
		var value object
		switch v := v.(type) {
		case string:
			value = object{"stringValue": v}
		case int:
			value = object{"intValue": strconv.Itoa(v)}
		case []string:
			items := []object{}
			for _, s := range v {
				items = append(items, object{"stringValue": s})
			}
			value = object{"arrayValue": object{"values": items}}
		}
		list = append(list, object{"key": name, "value": value})
	}
	slices.SortFunc(list, func(a, b object) int { return strings.Compare(a["key"].(string), b["key"].(string)) })
	return list
}
