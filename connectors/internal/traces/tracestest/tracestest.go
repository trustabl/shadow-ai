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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector/connectortest"
)

// Planted marks the values that no output may show.
const Planted = "PLANTEDSECRET"

// Content lists attributes that hold what a person, a model or a tool wrote, or
// that say who a person is or where they are. None may be read.
var Content = []string{
	"gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.system_instructions", "gen_ai.tool.definitions",
	"gen_ai.tool.call.arguments", "gen_ai.tool.call.result", "gen_ai.tool.call.id", "gen_ai.tool.description",
	"gen_ai.agent.description", "gen_ai.main_agent.description", "gen_ai.conversation.id",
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
	"client.address", "client.port", "user.id", "user.email", "enduser.id", "session.id", "source.address",
	"url.full", "url.query", "http.url", "http.request.header.authorization", "db.statement", "db.query.text",
	"exception.message", "exception.stacktrace", "process.command_line", "process.command_args", "process.owner",
	"host.name", "host.ip",
}

// Attrs are attributes by name: a string, an int or a list of strings.
type Attrs = map[string]any

// Span is one span. Its ids are short hexadecimal, and its trace is "1" unless it
// says otherwise. It ran for a second, which ended Ago before the tests' now.
type Span struct {
	Trace, ID, Parent string
	Kind              int
	Ago               time.Duration
	Attrs             Attrs
}

// Start is when the span began.
func (s Span) Start() time.Time { return connectortest.Now.Add(-s.Ago - time.Second) }

// Batch is spans that one program sent.
type Batch struct {
	Resource Attrs
	Spans    []Span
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

// TraceID is a short trace id at its full length, in hexadecimal.
func TraceID(short string) string { return padded(cmp.Or(short, "1"), 32) }

func padded(id string, size int) string {
	if id == "" {
		return ""
	}
	return strings.Repeat("0", size-len(id)) + id
}

type object = map[string]any

// OTLP is the batches as OTLP JSON has them: the value of "resourceSpans".
func OTLP(batches ...Batch) []object { return write(batches, inHex, byNumber, true) }

// Bare is the same with nothing but names and ids in it, for tests with many spans.
func Bare(batches ...Batch) []object { return write(batches, inHex, byNumber, false) }

// Protobuf is the same as OTLP the way Grafana Tempo writes it: ids in base64 and
// kinds by name.
func Protobuf(batches ...Batch) []object { return write(batches, inBase64, byName, true) }

func inHex(id string, size int) string { return padded(id, size) }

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

func write(batches []Batch, id func(short string, size int) string, kind func(int) any, plant bool) []object {
	out := []object{}
	for _, b := range batches {
		spans := []object{}
		for _, s := range b.Spans {
			at := func(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }
			one := object{
				"traceId": id(cmp.Or(s.Trace, "1"), 32), "spanId": id(s.ID, 16), "name": "a span", "kind": kind(s.Kind),
				"startTimeUnixNano": at(s.Start()), "endTimeUnixNano": at(s.Start().Add(time.Second)), "attributes": attributes(s.Attrs),
			}
			if s.Parent != "" {
				one["parentSpanId"] = id(s.Parent, 16)
			}
			if plant {
				one["name"], one["traceState"] = secret("span name"), "vendor="+secret("trace state")
				one["attributes"] = append(attributes(s.Attrs), planted()...)
				one["events"] = []object{{"timeUnixNano": at(s.Start()), "name": secret("event name"), "attributes": append(planted(), attributes(Attrs{"gen_ai.tool.name": secret("event")})...)}}
				one["links"] = []object{{"traceId": id("1", 32), "spanId": id("1", 16), "attributes": planted()}}
				one["status"] = object{"code": 2, "message": secret("status")}
			}
			spans = append(spans, one)
		}
		resource, scope := attributes(b.Resource), object{"name": "a library"}
		if plant {
			resource = append(resource, attributes(Attrs{"process.command_line": secret("command line"), "host.name": secret("host")})...)
			scope = object{"name": secret("scope"), "version": secret("version"), "attributes": planted()}
		}
		out = append(out, object{"resource": object{"attributes": resource}, "scopeSpans": []object{{"scope": scope, "spans": spans}}})
	}
	return out
}

func secret(where string) string { return Planted + "-" + where }

func planted() []object {
	all := Attrs{}
	for _, name := range Content {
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
