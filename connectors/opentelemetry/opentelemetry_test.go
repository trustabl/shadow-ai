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
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	digestA    = "sha256:4a2225c775a2e8735f73d9e61fa1aade5a26554e8ea6dd088bf3c2b7b86d05db"
	runtimeARN = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/support_agent-a1B2c3D4e5"
)

func TestInfo(t *testing.T) {
	info := New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.Tested != (connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted}) {
		t.Errorf("Tested = %+v", info.Tested)
	}
	if len(info.Spec.Credentials) != 0 || len(info.Probes) != 0 {
		t.Error("the source asks for no credential and looks for nothing by itself")
	}
	// What a person can change makes a run partial, and what no record says does not.
	if want := []string{GapAgentParts, GapWithoutMachine, GapWithoutPerson, GapPeopleNotListed}; !slices.Equal(info.SideGaps, want) {
		t.Errorf("side gaps = %v, want %v", info.SideGaps, want)
	}
}

func TestSync_TheSample(t *testing.T) {
	out := runLines(t, opentelemetrytest.File(connectortest.Now))
	place := "resource:kubernetes:lab/agents/deployment/support-agent/agent"
	mark := "@" + digest(place)[:8]
	wantAgents(t, out, map[string][]string{
		"support-api/Support" + mark: {"create_ticket", "lookup_order", "data-source:refund-policy", "mcp:mcp.corp.test", "model:gpt-5"},
		"support-api/Refunds" + mark: {"issue_refund", "model:gpt-5-mini"},
		"travel-web/concierge":       {"find_flights", "model:claude-sonnet-4-5"},
	})
	wantGaps(t, out)

	o := record(t, out, "support-api/Support"+mark)
	want := schema.Observation{
		Kind: schema.KindAgent, Source: "service:support-api", ObservedAt: "2026-01-15T09:29:59Z", Layer: 2, AgentType: "workload",
		Name: "Support", Fingerprint: "platform:opentelemetry:support-api/Support" + mark, Confidence: 90, Role: schema.RoleFound,
		Keys: []string{"platform:opentelemetry:support-api/Support" + mark, place},
	}
	if o.Kind != want.Kind || o.Source != want.Source || o.ObservedAt != want.ObservedAt || o.Layer != want.Layer || o.AgentType != want.AgentType ||
		o.Name != want.Name || o.Fingerprint != want.Fingerprint || o.Confidence != want.Confidence || o.Role != want.Role || !slices.Equal(o.Keys, want.Keys) {
		t.Errorf("record = %+v\nwant     %+v", o, want)
	}
	if o.Evidence["platform"] != "opentelemetry" || o.Evidence["environment"] != "production" {
		t.Errorf("evidence = %v", o.Evidence)
	}
	// The second agent runs in the same workload, for the first.
	if o := record(t, out, "support-api/Refunds"+mark); slices.Contains(o.Keys, place) {
		t.Error("the workload's key was given to an agent another one runs")
	}
	if o := record(t, out, "travel-web/concierge"); o.ObservedAt != "2026-01-15T08:30:00Z" {
		t.Errorf("last seen %s", o.ObservedAt)
	}
}

// Everything a trace file can hold besides names and ids is planted here, and none
// of it may come out: not in the output, the notes, the log or an error.
func TestSync_NoContentComesOut(t *testing.T) {
	sample := opentelemetrytest.File(connectortest.Now)
	secret := func(where string) string { return opentelemetrytest.Planted + "-" + where }
	dir := t.TempDir()
	write(t, dir, "traces.json", sample+"{broken "+secret("bad line")+"}\n"+sample[:len(sample)/3], 0)
	write(t, dir, "logs.json", `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"`+secret("log service")+
		`"}}]},"scopeLogs":[{"logRecords":[{"severityText":"`+secret("severity")+`","body":{"stringValue":"`+secret("log body")+
		`"},"attributes":[{"key":"gen_ai.tool.name","value":{"stringValue":"`+secret("log tool")+`"}}]}]}]}]}`+"\n", 0)
	write(t, dir, "metrics.json", `{"resourceMetrics":[{"scopeMetrics":[{"metrics":[{"name":"`+secret("metric")+`"}]}]}]}`+"\n", 0)
	write(t, dir, "zstd.json", "\x28\xB5\x2F\xFD"+secret("compressed"), 0)
	write(t, dir, "proto.json", "\x00\x00\x00\x40\x0A"+secret("protobuf"), 0)
	write(t, dir, "notes.txt", secret("text file"), 0)
	write(t, dir, "wrong-types.json", `{"resourceSpans":[{"resource":"`+secret("resource")+`","scopeSpans":[{"spans":[{"traceId":7,"spanId":"`+secret("span id")+
		`","kind":"`+secret("kind")+`","startTimeUnixNano":"`+secret("time")+`","attributes":[{"key":"gen_ai.tool.name","value":"`+secret("value")+`"},"`+secret("attribute")+
		`"]},"`+secret("span")+`"]}]}]}`+"\n", 0)
	write(t, dir, "wrong-shape.json", `{"resourceSpans":"`+secret("spans")+`"}`+"\n", 0)

	small := defaultLimits
	var log bytes.Buffer
	in := connectortest.Input(map[string]string{"path": dir}, nil)
	in.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for _, set := range []func(){func() {}, func() { small.line = 500 }, func() { small.bytes, small.block = 9000, 1000 }} {
		set()
		out, err := (&Connector{limits: small}).Sync(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		connectortest.Check(t, New().Info(), out)
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		for what, got := range map[string]string{"output": string(raw), "notes": strings.Join(out.Notes, "\n"), "log": log.String(), "Go's own print": fmt.Sprintf("%+v", out)} {
			if i := strings.Index(got, opentelemetrytest.Planted); i >= 0 {
				t.Errorf("the %s holds content: %.60s", what, got[i:])
			}
		}
		if small.line == defaultLimits.line {
			if len(out.Observations) != 3 {
				t.Errorf("%d agents, want 3: the files were not read", len(out.Observations))
			}
			wantGaps(t, out, GapFilesCompressed, GapFilesProtobuf, GapFilesNotTraces, GapLinesUnreadable, GapOtherLines)
		}
	}
}

// A name in a trace is whatever its author typed. The record stands, and what the
// report does not take is left out of it and named as a gap.
func TestSync_OddNames(t *testing.T) {
	key := "gh" + "p_" + strings.Repeat("a", 36)
	for name, bad := range map[string]string{
		"very long":         strings.Repeat("long ", 400),
		"longer than text":  strings.Repeat("x", maxText+1),
		"control character": "Sup\x1b[31mport\r\n",
		"an address":        "https://user:pw@corp.test/agents/1?key=secret",
		"a key":             key,
		"a direction mark":  "Support\u202etxt.exe",
	} {
		t.Run(name, func(t *testing.T) {
			call := toolCall("b", "a", bad)
			call.attrs["gen_ai.request.model"], call.attrs["gen_ai.data_source.id"] = bad, bad
			out := runLines(t, line(attrs{"service.name": "bot", "deployment.environment.name": bad}, agentRun("a", "", bad), call, toolCall("c", "a", "fine")))
			if len(out.Observations) != 1 {
				t.Fatalf("%d records, want 1", len(out.Observations))
			}
			wantGaps(t, out, connector.GapValuesLeftOut)
			raw, _ := json.Marshal(out)
			for _, part := range []string{"long long", "xxxxxxxx", "[31m", "user:pw", "secret", key, "\u202e", "txt.exe"} {
				if strings.Contains(string(raw), part) {
					t.Errorf("the output holds %q: %s", part, raw)
				}
			}
			if tools := out.Observations[0].Evidence["tools"]; !slices.Equal(tools.([]string), []string{"fine"}) {
				t.Errorf("tools = %v", tools)
			}
		})
	}
	t.Run("a service", func(t *testing.T) {
		out := runLines(t, line(service("My Service / "+key), agentRun("a", "", "Customer Support")))
		o := out.Observations[0]
		if o.Name != "Customer Support" || strings.Contains(fmt.Sprintf("%+v", o), key) {
			t.Errorf("record = %+v", o)
		}
	})
}

func TestSync_TimesThatCannotBe(t *testing.T) {
	const now, fileTime, decades = "2026-01-15T09:30:00Z", "2026-01-15T06:30:00Z", 40 * 365 * 24 * time.Hour
	noTime := func(l string) string { return strings.ReplaceAll(l, "TimeUnixNano", "Time") }
	for name, c := range map[string]struct {
		change func(string) string
		file   time.Duration // how long ago it was written
		want   string
		gaps   []string
	}{
		"in the future":           {func(l string) string { return l }, 3 * time.Hour, now, nil},
		"none, so its file's":     {noTime, 3 * time.Hour, fileTime, nil},
		"before the report":       {func(l string) string { return strings.ReplaceAll(l, `Nano":"1`, `Nano":"`) }, 3 * time.Hour, fileTime, nil},
		"none, and its file's no": {noTime, decades, now, []string{connector.GapValuesLeftOut}},
	} {
		t.Run(name, func(t *testing.T) {
			span := agentRun("a", "", "Support")
			span.ago = -time.Hour
			out := run(t, defaultLimits, write(t, t.TempDir(), "traces.json", c.change(line(service("bot"), span)), c.file))
			if got := out.Observations[0].ObservedAt; got != c.want {
				t.Errorf("last seen %s, want %s", got, c.want)
			}
			wantGaps(t, out, c.gaps...)
		})
	}
	// A span with no end was cut short, and its start is still a sighting.
	run := agentRun("a", "", "Support")
	run.ago = time.Hour
	out := runLines(t, strings.ReplaceAll(line(service("bot"), run), "endTimeUnixNano", "end"))
	if got := out.Observations[0].ObservedAt; got != "2026-01-15T08:29:59Z" {
		t.Errorf("last seen %s", got)
	}
}

func onKubernetes(service string, more attrs) attrs {
	a := attrs{"service.name": service, "k8s.cluster.name": "lab", "k8s.namespace.name": "agents", "k8s.deployment.name": "support", "k8s.container.name": "app"}
	maps.Copy(a, more)
	return a
}

func TestKeys(t *testing.T) {
	const place = "resource:kubernetes:lab/agents/deployment/support/app"
	keysOf := func(t *testing.T, lines ...string) map[string][]string {
		t.Helper()
		all := map[string][]string{}
		for _, o := range runLines(t, lines...).Observations {
			for _, k := range o.Keys {
				if k != o.Fingerprint {
					all[o.Name] = append(all[o.Name], k)
				}
			}
		}
		return all
	}
	want := func(t *testing.T, got, want map[string][]string) {
		t.Helper()
		if !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("keys = %v, want %v", got, want)
		}
	}

	t.Run("a service's name is no key", func(t *testing.T) {
		want(t, keysOf(t, line(service("support"), agentRun("a", "", "Support"))), map[string][]string{})
	})
	t.Run("a workload", func(t *testing.T) {
		want(t, keysOf(t, line(onKubernetes("support", nil), agentRun("a", "", "Support"))), map[string][]string{"Support": {place}})
	})
	t.Run("a workload that is only partly named", func(t *testing.T) {
		for _, missing := range []string{"k8s.cluster.name", "k8s.namespace.name", "k8s.container.name", "k8s.deployment.name"} {
			some := onKubernetes("support", attrs{"k8s.pod.name": "support-7c9d8b6f5c-x2x7q"})
			delete(some, missing)
			want(t, keysOf(t, line(some, agentRun("a", "", "Support"))), map[string][]string{})
		}
	})
	t.Run("an image and a repository", func(t *testing.T) {
		some := attrs{"service.name": "support", "container.image.repo_digests": []string{"not a digest", "ghcr.io/acme/support@" + digestA},
			"vcs.repository.url.full": "https://github.com/acme/support.git"}
		want(t, keysOf(t, line(some, agentRun("a", "", "Support"))), map[string][]string{"Support": {"image:" + digestA, "repo:github.com/acme/support"}})
	})
	t.Run("an AgentCore runtime, with its endpoint", func(t *testing.T) {
		some := attrs{"service.name": "support", "cloud.resource_id": runtimeARN + "/runtime-endpoint/DEFAULT:DEFAULT"}
		want(t, keysOf(t, line(some, agentRun("a", "", "Support"))), map[string][]string{"Support": {runtimeARN}})
	})
	t.Run("another cloud resource", func(t *testing.T) {
		some := attrs{"service.name": "support", "cloud.resource_id": "arn:aws:lambda:us-east-1:111122223333:function:support"}
		want(t, keysOf(t, line(some, agentRun("a", "", "Support"))), map[string][]string{})
	})
	withID := func(run testSpan, arn string) testSpan {
		run.attrs["gen_ai.agent.id"] = arn
		return run
	}
	const arn = "arn:aws:bedrock:us-east-1:111122223333:agent/ABCDEFGHIJ"
	t.Run("an agent with an ARN of its own", func(t *testing.T) {
		want(t, keysOf(t, line(service("support"), withID(agentRun("a", "", "Support"), arn))), map[string][]string{"Support": {arn}})
	})
	t.Run("an agent with an ARN, called by two services", func(t *testing.T) {
		want(t, keysOf(t, line(service("web"), withID(agentRun("a", "", "Support"), arn)), line(service("mail"), withID(agentRun("b", "", "Support"), arn))),
			map[string][]string{"Support": {arn, arn}})
	})
	// Some programs give every agent the ARN of the runtime they are in.
	t.Run("two agents with one ARN", func(t *testing.T) {
		triage, billing := withID(agentRun("a", "", "Triage"), runtimeARN), withID(agentRun("b", "", "Billing"), runtimeARN)
		want(t, keysOf(t, line(service("support"), triage, billing)), map[string][]string{})
		wantGaps(t, runLines(t, line(service("support"), triage, billing)), GapNotJoined)

		billing.parent = "a"
		want(t, keysOf(t, line(service("support"), triage, billing)), map[string][]string{"Triage": {runtimeARN}})
		wantGaps(t, runLines(t, line(service("support"), triage, billing)))
	})
	t.Run("a runtime of two agents, which one gives as its id", func(t *testing.T) {
		inRuntime := attrs{"service.name": "support", "cloud.resource_id": runtimeARN}
		want(t, keysOf(t, line(inRuntime, agentRun("a", "", "Triage"), withID(agentRun("b", "", "Billing"), runtimeARN))), map[string][]string{})
	})
	t.Run("an agent whose id changed", func(t *testing.T) {
		old := withID(agentRun("a", "", "Support"), arn+"OLD")
		old.ago = time.Hour
		want(t, keysOf(t, line(service("support"), old), line(service("support"), withID(agentRun("b", "", "Support"), arn))), map[string][]string{"Support": {arn}})
	})
}

// One key makes records one agent, so a workload's key goes to one agent only.
func TestKeys_SeveralAgentsInOneWorkload(t *testing.T) {
	const place = "resource:kubernetes:lab/agents/deployment/support/app"
	holders := func(out *connector.Output) []string {
		var names []string
		for _, o := range out.Observations {
			if slices.Contains(o.Keys, place) {
				names = append(names, o.Name)
			}
		}
		return names
	}
	t.Run("one runs the others", func(t *testing.T) {
		out := runLines(t, line(onKubernetes("support", nil), openInferenceRun("a", ""), agentRun("b", "a", "Triage"), agentRun("c", "b", "Billing"), agentRun("d", "c", "Refunds")))
		if got := holders(out); !slices.Equal(got, []string{"Triage"}) {
			t.Errorf("the key went to %v", got)
		}
		wantGaps(t, out)
	})
	// As OpenInference writes a handoff of the OpenAI Agents SDK: side by side.
	node := func(id, name, parent string) testSpan {
		s := openInferenceRun(id, "a")
		s.attrs["graph.node.id"], s.attrs["graph.node.parent_id"] = name, parent
		return s
	}
	t.Run("one hands over to the other", func(t *testing.T) {
		out := runLines(t, line(onKubernetes("support", nil), step("a", ""), node("b", "Refunds", "Triage"), node("c", "Triage", ""), node("d", "Triage", "Refunds")))
		if got := holders(out); !slices.Equal(got, []string{"Triage"}) {
			t.Errorf("the key went to %v", got)
		}
		wantGaps(t, out)
	})
	t.Run("a parent that is no agent here", func(t *testing.T) {
		out := runLines(t, line(onKubernetes("support", nil), step("a", ""), node("b", "Triage", "main")))
		if got := holders(out); !slices.Equal(got, []string{"Triage"}) {
			t.Errorf("the key went to %v", got)
		}
	})
	t.Run("two side by side", func(t *testing.T) {
		out := runLines(t, line(onKubernetes("support", nil), agentRun("a", "", "Triage"), agentRun("b", "", "Billing")))
		if got := holders(out); len(got) != 0 {
			t.Errorf("the key went to %v", got)
		}
		wantGaps(t, out, GapNotJoined)
	})
	t.Run("one works for another workload's agent", func(t *testing.T) {
		out := runLines(t,
			line(onKubernetes("front", attrs{"k8s.deployment.name": "front"}), agentRun("a", "", "Front")),
			line(onKubernetes("support", nil), agentRun("b", "a", "Support")))
		if got := holders(out); !slices.Equal(got, []string{"Support"}) {
			t.Errorf("the key went to %v", got)
		}
	})
	t.Run("the same agent in two workloads", func(t *testing.T) {
		out := runLines(t,
			line(onKubernetes("support", nil), agentRun("a", "", "Support")),
			line(onKubernetes("support", attrs{"k8s.cluster.name": "staging"}), agentRun("b", "", "Support")))
		if len(out.Observations) != 2 || out.Observations[0].Fingerprint == out.Observations[1].Fingerprint {
			t.Errorf("agents = %v", agentsOf(out))
		}
	})
}

func TestSync_AgentsOfTheSameNameInTwoServices(t *testing.T) {
	out := runLines(t, line(service("shop"), agentRun("a", "", "Support")), line(service("bank"), agentRun("b", "", "Support")),
		line(attrs{"service.name": "bank", "service.namespace": "eu"}, agentRun("c", "", "Support")))
	wantAgents(t, out, map[string][]string{"shop/Support": {}, "bank/Support": {}, "eu/bank/Support": {}})
}

// The environment comes from the newest traces.
func TestSync_NewestResourceWins(t *testing.T) {
	old, now := agentRun("a", "", "Support"), agentRun("b", "", "Support")
	old.ago = time.Hour
	at := func(env string) attrs { return attrs{"service.name": "bot", "deployment.environment.name": env} }
	for _, lines := range [][]string{{line(at("staging"), old), line(at("production"), now)}, {line(at("production"), now), line(at("staging"), old)}} {
		if got := runLines(t, lines...).Observations[0].Evidence["environment"]; got != "production" {
			t.Errorf("environment = %v", got)
		}
	}
}

// Two runs over the same files give the same report.
func TestSync_IsTheSameEachTime(t *testing.T) {
	path := write(t, t.TempDir(), "t.json", opentelemetrytest.File(connectortest.Now), 0)
	first, _ := json.Marshal(run(t, defaultLimits, path))
	for range 5 {
		if again, _ := json.Marshal(run(t, defaultLimits, path)); !bytes.Equal(first, again) {
			t.Fatalf("got %s\nthen %s", first, again)
		}
	}
}
