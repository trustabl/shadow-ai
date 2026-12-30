// Package opentelemetrytest holds a sample trace file for tests, as a Collector's
// file exporter writes one. An agent on Kubernetes answers a customer: it asks a
// model, calls tools, an MCP server and a knowledge base, and hands a refund to a
// second agent. Another program uses the Vercel AI SDK.
//
// Every place in it that can hold content holds a marked value, which no output
// may show.
package opentelemetrytest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
)

// Planted marks the values that no output may show.
const Planted = tracestest.Planted

// Workload is the Kubernetes workload the sample's agent runs in: its cluster,
// namespace, deployment and container.
var Workload = [4]string{"lab", "agents", "support-agent", "agent"}

// Content lists attributes that hold what a person, a model or a tool wrote, or
// that say who a person is or where they are. None may be read, and the sample
// holds each of them.
var Content = tracestest.Content

type object = map[string]any

func text(name, value string) object {
	return object{"key": name, "value": object{"stringValue": value}}
}

// secret is a marked value that says where it was planted.
func secret(where string) string { return Planted + "-" + where }

// content is every attribute of Content, each with a marked value.
func content() []object {
	var list []object
	for _, name := range Content {
		list = append(list, text(name, secret(name)))
	}
	// A name that is read, with a value of a type that is not.
	return append(list,
		object{"key": "gen_ai.data_source.id", "value": object{"kvlistValue": object{"values": []object{text("id", secret("kvlist"))}}}},
		object{"key": "gen_ai.data_source.id", "value": object{"bytesValue": base64.StdEncoding.EncodeToString([]byte(secret("bytes")))}},
		text(secret("name of an attribute"), "x"))
}

type span struct {
	id, parent string
	kind       int
	// before is how long before the file's end the span ended.
	before     time.Duration
	attributes []object
}

func line(end time.Time, resource []object, spans ...span) string {
	resource = append(resource, text("process.command_line", secret("command line")), text("host.name", secret("host")),
		text("user.email", secret("person")), text("telemetry.sdk.language", "python"))
	var list []object
	for _, s := range spans {
		ended := end.Add(-s.before)
		one := object{
			"traceId":           "5b8efff798038103d269b633813fc60c",
			"spanId":            s.id,
			"name":              secret("span name"),
			"kind":              s.kind,
			"traceState":        "vendor=" + secret("trace state"),
			"startTimeUnixNano": strconv.FormatInt(ended.Add(-time.Second).UnixNano(), 10),
			"endTimeUnixNano":   strconv.FormatInt(ended.UnixNano(), 10),
			"attributes":        append(s.attributes, content()...),
			"events": []object{{
				"timeUnixNano": strconv.FormatInt(ended.UnixNano(), 10),
				"name":         secret("event name"),
				"attributes":   append(content(), text("gen_ai.tool.name", secret("tool name in an event"))),
			}},
			"links":  []object{{"traceId": s.id + s.id, "spanId": s.id, "attributes": content()}},
			"status": object{"code": 2, "message": secret("status")},
		}
		if s.parent != "" {
			one["parentSpanId"] = s.parent
		}
		list = append(list, one)
	}
	raw, err := json.Marshal(object{"resourceSpans": []object{{
		"resource":  object{"attributes": resource},
		"schemaUrl": "https://schemas.corp.test/" + secret("schema"),
		"scopeSpans": []object{{
			"scope": object{"name": secret("scope"), "version": secret("version"), "attributes": content()},
			"spans": list,
		}},
	}}})
	if err != nil {
		panic(fmt.Sprintf("opentelemetrytest: %v", err))
	}
	return string(raw) + "\n"
}

// CodingAgents is a file with the traces that coding agents send of themselves, one
// export a line. Three of their sessions are in Logs too.
func CodingAgents(now time.Time) string {
	var lines strings.Builder
	for _, trace := range tracestest.Coding() {
		raw, err := json.Marshal(object{"resourceSpans": tracestest.OTLP(now, trace...)})
		if err != nil {
			panic(fmt.Sprintf("opentelemetrytest: %v", err))
		}
		lines.Write(append(raw, '\n'))
	}
	return lines.String()
}

// File is a trace file whose newest span ended at end. It holds the agents
// Support and Refunds of the service support-api, which runs in Workload, and the
// agent concierge of the service travel-web.
func File(end time.Time) string {
	support := []object{
		text("service.name", "support-api"),
		text("deployment.environment.name", "production"),
		text("k8s.cluster.name", Workload[0]), text("k8s.namespace.name", Workload[1]),
		text("k8s.deployment.name", Workload[2]), text("k8s.container.name", Workload[3]),
		text("k8s.pod.name", Workload[2]+"-7c9d8b6f5c-x2x7q"),
	}
	return strings.Join([]string{
		line(end, support,
			// OpenInference's span around a trace of the OpenAI Agents SDK.
			span{"a000000000000001", "", 1, 0, []object{text("openinference.span.kind", "AGENT")}},
			span{"a000000000000002", "a000000000000001", 1, time.Second, []object{text("openinference.span.kind", "AGENT"), text("graph.node.id", "Support")}},
			span{"a000000000000003", "a000000000000002", 3, 9 * time.Second, []object{text("openinference.span.kind", "LLM"), text("llm.model_name", "gpt-5"), text("llm.provider", "openai")}},
			span{"a000000000000004", "a000000000000002", 1, 8 * time.Second, []object{text("openinference.span.kind", "TOOL"), text("tool.name", "lookup_order")}},
			span{"a000000000000005", "a000000000000002", 3, 7 * time.Second, []object{text("mcp.method.name", "tools/call"), text("gen_ai.operation.name", "execute_tool"),
				text("gen_ai.tool.name", "create_ticket"), text("server.address", "mcp.corp.test")}},
			span{"a000000000000006", "a000000000000002", 3, 6 * time.Second, []object{text("gen_ai.operation.name", "retrieval"), text("gen_ai.data_source.id", "refund-policy")}},
			span{"a000000000000007", "a000000000000002", 1, 2 * time.Second, []object{text("gen_ai.operation.name", "invoke_agent"), text("gen_ai.agent.name", "Refunds")}},
		),
		line(end, support,
			span{"a000000000000008", "a000000000000007", 3, 5 * time.Second, []object{text("gen_ai.operation.name", "chat"), text("gen_ai.provider.name", "openai"), text("gen_ai.request.model", "gpt-5-mini")}},
			span{"a000000000000009", "a000000000000007", 1, 4 * time.Second, []object{text("gen_ai.operation.name", "execute_tool"), text("gen_ai.tool.name", "issue_refund")}},
			// A web request, which says nothing of agents.
			span{"a00000000000000a", "a000000000000009", 3, 4 * time.Second, []object{text("http.request.method", "POST"), text("server.address", "payments.corp.test")}},
		),
		line(end, []object{text("service.name", "travel-web")},
			span{"b000000000000001", "", 1, time.Hour, []object{text("ai.operationId", "ai.generateText"), text("ai.telemetry.functionId", "concierge"), text("ai.model.id", "claude-sonnet-4-5")}},
			span{"b000000000000002", "b000000000000001", 1, time.Hour + time.Second, []object{text("ai.operationId", "ai.toolCall"), text("ai.toolCall.name", "find_flights")}},
		),
	}, "")
}
