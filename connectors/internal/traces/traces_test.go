package traces

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/traces/tracestest"
)

// An agent carries the id of the source that read it, so the same one in two sources
// stays two records until a key joins them.
func TestReport_NamesItsSource(t *testing.T) {
	out := runLines(t, line(service("bot"), agentRun("a", "", "Triage")), line(service("bot"), agentRun("b", "", strings.Repeat("odd name ", 20))))
	for _, o := range out.Observations {
		id := o.Evidence["agent_id"].(string)
		if o.Evidence["platform"] != info.ID || o.Fingerprint != "platform:"+info.ID+":"+id || !slices.Equal(o.Keys, []string{o.Fingerprint}) {
			t.Errorf("record %+v", o)
		}
	}
	if len(out.Observations) != 2 {
		t.Errorf("%d agents, want 2", len(out.Observations))
	}
}

// The report takes neither name, and still has the agent.
func TestReport_OddServiceAndOddAgent(t *testing.T) {
	out := runLines(t, line(service("My Service"), agentRun("a", "", "two\nlines"), agentRun("b", "", `a "quoted" one`)))
	for _, o := range out.Observations {
		if !strings.HasPrefix(o.Name, "agent ") || len(o.Name) != len("agent ")+8 {
			t.Errorf("name = %q", o.Name)
		}
	}
	if len(out.Observations) != 2 {
		t.Errorf("%d agents, want 2", len(out.Observations))
	}
	wantGaps(t, out, connector.GapValuesLeftOut)
}

// A record has no place for what its agent runs in, so the pass names the agents whose
// traces say it.
func TestReport_WhoseRuntimeIsKnown(t *testing.T) {
	in := func(more attrs) attrs { return merge(service("support"), more) }
	withID := func(arn string) testSpan {
		s := agentRun("a", "", "Support")
		s.attrs["gen_ai.agent.id"] = arn
		return s
	}
	support := agentRun("a", "", "Support")
	call := func(s testSpan, more attrs) testSpan {
		s.kind, s.attrs = 3, merge(s.attrs, more)
		return s
	}
	web := onKubernetes("web", nil)
	for name, c := range map[string]struct {
		line string
		want []string
	}{
		"nothing":                 {line(service("support"), support), nil},
		"an environment and repo": {line(in(attrs{"deployment.environment.name": "prod", "vcs.repository.url.full": "https://github.com/acme/bot"}), support), nil},
		"a workload":              {line(onKubernetes("support", nil), support), []string{"Support"}},
		"a pod and no more":       {line(in(attrs{"k8s.pod.name": "support-7c9d8b6f5c-x2x7q"}), support), []string{"Support"}},
		"an image":                {line(in(attrs{"container.image.repo_digests": []string{"ghcr.io/acme/support@sha256:" + strings.Repeat("ab", 32)}}), support), []string{"Support"}},
		// A Collector can add the resource that it runs in itself to all that it passes on.
		"a cloud function":     {line(in(attrs{"cloud.resource_id": "arn:aws:lambda:us-east-1:111122223333:function:support"}), support), nil},
		"a runtime as its id":  {line(service("support"), withID("arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/support-AbCdEf1234")), []string{"Support"}},
		"an id that is no ARN": {line(service("support"), withID("asst_123")), nil},
		// Neither gets the workload's key, which would make them one agent.
		"two agents in one workload": {line(onKubernetes("support", nil), agentRun("a", "", "Triage"), agentRun("b", "", "Billing")), []string{"Billing", "Triage"}},
		"a coding agent's image": {by(claudeTracer, merge(service("claude-code"), attrs{"container.image.repo_digests": []string{"ghcr.io/acme/dev@sha256:" + strings.Repeat("ab", 32)}}),
			testSpan{id: "a", kind: 1, attrs: attrs{"span.type": "interaction"}}), nil},
		"one agent of two services": {line(onKubernetes("support", nil), support) + line(service("mail"), agentRun("b", "", "Mailer")), []string{"Support"}},
		"an agent whose MCP server says where it runs itself": {line(service("support"), support) + line(onKubernetes("tickets-mcp", nil),
			testSpan{id: "b", parent: "a", kind: 2, attrs: attrs{"mcp.method.name": "tools/call"}}), nil},
		// A client's span is a call to an agent, and names what the caller runs in.
		"an agent that is called":            {line(web, call(support, attrs{"gen_ai.agent.id": "asst_123"})), nil},
		"an agent that is called, its model": {line(web, call(support, attrs{"gen_ai.request.model": "gpt-5"})), nil},
		"an agent that is created":           {line(web, call(support, attrs{"gen_ai.operation.name": "create_agent"})), nil},
		"an agent that is called, its id":    {line(web, call(withID("arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/support-AbCdEf1234"), nil)), []string{"Support"}},
		"an agent that calls another":        {line(web, agentRun("b", "", "Triage"), call(agentRun("a", "b", "Support"), nil)), []string{"Triage"}},
		// Some libraries write a run in their own program as a call too. What the agent
		// does there is below it.
		"a run as a call, with a model": {line(web, call(support, nil), modelCall("b", "a", "gpt-5")), []string{"Support"}},
		"a run as a call, with a tool":  {line(web, call(support, nil), toolCall("b", "a", "lookup")), []string{"Support"}},
		"a run as a call, with a call to a server that nothing names": {line(web, call(support, nil),
			testSpan{id: "b", parent: "a", kind: 3, attrs: attrs{"mcp.method.name": "tools/list"}}), []string{"Support"}},
	} {
		out := runLines(t, c.line)
		var got []string
		for _, o := range out.Observations {
			if slices.Contains(out.RuntimeKnown, o.Fingerprint) {
				got = append(got, o.Name)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) || len(out.RuntimeKnown) != len(c.want) {
			t.Errorf("%s: the runtime of %v is known, want %v", name, got, c.want)
		}
	}
}

func TestReport_MoreAgentsThanOneReportTakes(t *testing.T) {
	old, now := agentRun("a", "", "Old"), agentRun("b", "", "New")
	old.ago = time.Hour
	small := DefaultLimits
	small.Agents = 1
	out := run(t, small, line(service("bot"), old, now))
	wantAgents(t, out, map[string][]string{"bot/New": {}})
	wantGaps(t, out, GapAgentsLeftOut)
}

func TestAdd_StopsAtALimit(t *testing.T) {
	b, _ := Parse([]byte(line(service("bot"), agentRun("a", "", "A"), toolCall("b", "a", "x"), toolCall("c", "a", "y"))))
	for _, l := range []Limits{{Spans: 2, Sayings: 100, Agents: 1}, {Spans: 100, Sayings: 2, Agents: 1}} {
		if New(l, nil).Add(b.Spans, connectortest.Now) {
			t.Errorf("%+v let three spans in", l)
		}
	}
}

// Grafana Tempo writes ids in base64 and kinds by their names. What comes out is the
// same.
func TestParse_AsTempoWritesIt(t *testing.T) {
	batches := []tracestest.Batch{
		{Resource: onKubernetes("support", nil), Spans: []tracestest.Span{
			tracestest.Run("a", "", "Support"),
			tracestest.Tool("b", "a", "lookup"),
			{ID: "c", Parent: "a", Kind: 3, Attrs: attrs{"mcp.method.name": "tools/call", "gen_ai.tool.name": "create_ticket"}},
		}},
		{Resource: service("tickets-mcp"), Spans: []tracestest.Span{{ID: "d", Parent: "c", Kind: 2, Attrs: attrs{"mcp.method.name": "tools/call"}}}},
	}
	want, got := runLines(t, jsonOf(tracestest.OTLP(connectortest.Now, batches...))), runLines(t, jsonOf(tracestest.Protobuf(connectortest.Now, batches...)))
	if len(want.Observations) != 1 || !slices.Contains(want.Observations[0].Evidence["connectors"].([]string), "mcp:tickets-mcp") {
		t.Fatalf("records = %+v", want.Observations)
	}
	if !reflect.DeepEqual(want, got) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestKind(t *testing.T) {
	for raw, want := range map[string]kind{
		"2": kindServer, `"SPAN_KIND_SERVER"`: kindServer, "3": 3, `"SPAN_KIND_CLIENT"`: 3,
		`"2"`: 0, "null": 0, "2.5": 0, "{}": 0, "[2]": 0, "99999999999999999999": 0,
	} {
		k := kind(7)
		if err := json.Unmarshal([]byte(raw), &k); err != nil && raw != "null" {
			t.Errorf("%s: %v, and an odd kind must not cost the span", raw, err)
		}
		if raw == "null" {
			continue // leaves it as it was, which is no kind for a new span
		}
		if k != want {
			t.Errorf("%s = %d, want %d", raw, k, want)
		}
	}
}

func TestCanName(t *testing.T) {
	const id = "5b1c9f0e-3d2a-4c1b-9e8f-0123456789ab"
	for _, c := range []struct {
		attribute, value string
		want             bool
	}{
		{oiNodeID, "Triage", true}, {oiNodeID, id, false}, {oiNodeID, "agent_" + id, false}, {oiNodeID, "", false},
		{genAgentName, "Triage", true}, {genAgentName, id, true}, {genAgentName, "", false},
	} {
		if got := CanName(c.attribute, c.value); got != c.want {
			t.Errorf("%s = %q: %v", c.attribute, c.value, got)
		}
	}
}

func TestSpansOf(t *testing.T) {
	b, _ := Parse([]byte(line(service("bot"), agentRun("a", "", "A"), plain("b", "a"))))
	other, _ := Parse([]byte(line(service("shop"), plain("c", "a"))))
	all := append(b.Spans, other.Spans...)
	for name, want := range map[string]int{"bot": 2, "shop": 1, "none": 0} {
		if n := SpansOf(all, name); n != want {
			t.Errorf("%d spans of %s, want %d", n, name, want)
		}
	}
}

func TestCountAndAllHave(t *testing.T) {
	first, second, third := agentRun("a", "", "A"), plain("b", ""), toolCall("c", "b", "x")
	second.trace, third.trace = "2", "2"
	b, _ := Parse([]byte(line(service("bot"), first, second, third)))
	if n := Count(b.Spans); n != 2 {
		t.Errorf("%d traces, want 2", n)
	}
	sign := Sign{Attribute: genOperation, Value: genInvokeAgent}
	if AllHave(b.Spans, sign) {
		t.Error("the second trace has no run")
	}
	b, _ = Parse([]byte(line(service("bot"), first, plain("d", "a"))))
	if !AllHave(b.Spans, sign) || AllHave(b.Spans, Sign{Attribute: oiKind, Value: oiAgent}) || !AllHave(nil, sign) {
		t.Error("one trace, which has a run")
	}
}

// The newest is added first, whatever order a store gives them in: the ARN that an
// agent gives as its id is the newest one.
func TestSort(t *testing.T) {
	const arn = "arn:aws:bedrock:us-east-1:111122223333:agent/ABCDEFGHIJ"
	at := func(id, arn string, ago time.Duration) testSpan {
		s := agentRun(id, "", "Support")
		s.ago, s.attrs["gen_ai.agent.id"] = ago, arn
		return s
	}
	old, _ := Parse([]byte(line(service("bot"), at("a", arn+"OLD", time.Hour))))
	now, _ := Parse([]byte(line(service("bot"), at("b", arn, 0))))
	batches := append(old.Spans, now.Spans...)
	Sort(batches)
	spans := New(DefaultLimits, nil)
	spans.Add(batches, connectortest.Now)
	out := &connector.Output{}
	spans.Report(out, info.ID, connectortest.Now)
	if len(out.Observations) != 1 || !slices.Contains(out.Observations[0].Keys, arn) {
		t.Errorf("records = %+v", out.Observations)
	}
}

// Each attribute by which read names an agent, or knows its run, is a sign. A store
// is asked for the signs alone, so one that is missing here is an agent not found.
func TestSigns_CoverWhatNamesAnAgent(t *testing.T) {
	signs := map[string]Sign{}
	for _, s := range Signs {
		if !wanted[s.Attribute] {
			t.Errorf("%s is a sign that is not read", s.Attribute)
		}
		for _, name := range s.Names {
			if !wanted[name] {
				t.Errorf("%s names an agent and is not read", name)
			}
		}
		signs[s.Attribute] = s
	}
	names := func(a attributes) bool { s := read(a, 1); return s.agent != "" || s.run }
	for name := range recognized {
		if names(attributes{name: {"x"}}) != (signs[name].Attribute != "" && signs[name].Value == "") {
			t.Errorf("%s: a name for an agent and a sign should go together", name)
		}
	}
	for _, s := range Signs {
		if s.Resource {
			continue // TestAgents_ARunWithNoName has the main agent of a program
		}
		if s.Value == "" {
			continue
		}
		if !names(attributes{s.Attribute: {s.Value}}) {
			t.Errorf("%s = %s is no run", s.Attribute, s.Value)
		}
		for _, name := range s.Names {
			if got := read(attributes{s.Attribute: {s.Value}, name: {"Support"}}, 1).agent; got != "Support" {
				t.Errorf("next to %s, %s gives the name %q", s.Attribute, name, got)
			}
		}
		// What names the agent next to the value is known in full.
		for name := range wanted {
			byItself := signs[name].Attribute != "" && signs[name].Value == ""
			if read(attributes{s.Attribute: {s.Value}, name: {"Support"}}, 1).agent == "Support" && !byItself && !slices.Contains(s.Names, name) {
				t.Errorf("next to %s, %s names the agent and is not listed", s.Attribute, name)
			}
		}
	}
}
