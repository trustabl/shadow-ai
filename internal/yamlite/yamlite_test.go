package yamlite

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

const agentYAML = `mcs.metadata:
  componentName: HR helper
kind: GptComponentMetadata
displayName: HR helper
instructions: |
  You answer questions about HR policies and benefits.
  Send a summary by email when the person asks for one.
aISettings:
  model:
    modelNameHint: ModelOne
`

const connectorToolYAML = `kind: TaskDialog
inputs:
  - kind: AutomaticTaskInput
    propertyName: To
    description: Who receives the email
    entity: StringPrebuiltEntity
  - kind: AutomaticTaskInput
    propertyName: Subject
    description: The subject line
    entity: StringPrebuiltEntity
  - kind: AutomaticTaskInput
    propertyName: Body
    description: The message
    entity: StringPrebuiltEntity
modelDisplayName: Send an email
modelDescription: Sends an email from the signed-in person's mailbox.
outputs:
  - propertyName: Response
action:
  kind: InvokeConnectorTaskAction
  connectionReference: cr5e3_sharedmail_abc12
  connectionProperties:
    mode: Invoker
  operationId: SendEmail
outputMode: All
`

const mcpToolYAML = `kind: TaskDialog
modelDisplayName: Tracker
modelDescription: Reads issues and pull requests in the company's repositories.
action:
  kind: InvokeExternalAgentTaskAction
  connectionReference: cr5e3_toolhub_d4e5
  connectionProperties:
    mode: Invoker
  operationDetails:
    kind: ModelContextProtocolMetadata
    operationId: mcp_Tracker
`

const flowToolYAML = `kind: TaskDialog
modelDisplayName: Submit expense
modelDescription: Files an expense report through the finance flow.
action:
  kind: InvokeFlowTaskAction
  flowId: 7a1b2c3d-0000-4000-8000-0000000000f1
`

const sharePointYAML = `kind: KnowledgeSourceConfiguration
source:
  kind: SharePointSearchSource
  site: https://docs.corp.test/sites/HR/Shared%20Documents/Policies
`

const publicSiteYAML = `kind: KnowledgeSourceConfiguration
source:
  kind: PublicSiteSearchSource
  site: https://benefits.corp.test/guide
`

const topicYAML = `kind: AdaptiveDialog
beginDialog:
  kind: OnConversationStart
  id: main
  actions:
    - kind: SendActivity
      id: sendMessage_M0LuhV
      activity:
        text:
          - Hello, I'm {System.Bot.Name}. How can I help?
`

const kubeconfigYAML = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: ZmFrZS1jYS1kYXRhLW5vdC1hLXJlYWwtY2VydA==
    server: https://127.0.0.1:41753
  name: kind-acme
contexts:
- context:
    cluster: kind-acme
    user: kind-acme
  name: kind-acme
- context:
    cluster: kind-acme
    user: exec-user
  name: kind-acme-exec
current-context: kind-acme
kind: Config
preferences: {}
users:
- name: kind-acme
  user:
    client-certificate-data: ZmFrZS1jbGllbnQtY2VydC1kYXRh
    client-key-data: ZmFrZS1jbGllbnQta2V5LWRhdGE=
- name: exec-user
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      args:
      - get-token
      - --cluster-name
      - acme
      command: acme-auth
      env: null
      interactiveMode: IfAvailable
      provideClusterInfo: false
`

func mustParse(t *testing.T, in string) any {
	t.Helper()
	v, err := Parse([]byte(in))
	if err != nil {
		t.Fatalf("Parse: %v\ninput:\n%s", err, in)
	}
	return v
}

func mustFail(t *testing.T, name, in string) {
	t.Helper()
	if v, err := Parse([]byte(in)); err == nil {
		t.Errorf("%s: expected an error, got %#v", name, v)
	}
}

func m(kv ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func TestParse_AgentComponent(t *testing.T) {
	want := m(
		"mcs.metadata", m("componentName", "HR helper"),
		"kind", "GptComponentMetadata",
		"displayName", "HR helper",
		"instructions", "You answer questions about HR policies and benefits.\nSend a summary by email when the person asks for one.\n",
		"aISettings", m("model", m("modelNameHint", "ModelOne")),
	)
	if got := mustParse(t, agentYAML); !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v", got, want)
	}
}

func TestParse_ConnectorTool(t *testing.T) {
	got := mustParse(t, connectorToolYAML).(map[string]any)
	inputs := got["inputs"].([]any)
	if len(inputs) != 3 {
		t.Fatalf("inputs = %d", len(inputs))
	}
	second := inputs[1].(map[string]any)
	if second["propertyName"] != "Subject" || second["entity"] != "StringPrebuiltEntity" || second["kind"] != "AutomaticTaskInput" {
		t.Errorf("second input = %#v", second)
	}
	if got["modelDescription"] != "Sends an email from the signed-in person's mailbox." {
		t.Errorf("modelDescription = %q", got["modelDescription"])
	}
	act := got["action"].(map[string]any)
	if act["kind"] != "InvokeConnectorTaskAction" || act["connectionReference"] != "cr5e3_sharedmail_abc12" || act["operationId"] != "SendEmail" {
		t.Errorf("action = %#v", act)
	}
	if !reflect.DeepEqual(act["connectionProperties"], m("mode", "Invoker")) {
		t.Errorf("connectionProperties = %#v", act["connectionProperties"])
	}
	outs := got["outputs"].([]any)
	if !reflect.DeepEqual(outs, []any{m("propertyName", "Response")}) {
		t.Errorf("outputs = %#v", outs)
	}
	if got["outputMode"] != "All" {
		t.Errorf("outputMode = %v", got["outputMode"])
	}
}

func TestParse_MCPAndFlowTools(t *testing.T) {
	mcp := mustParse(t, mcpToolYAML).(map[string]any)
	act := mcp["action"].(map[string]any)
	details := act["operationDetails"].(map[string]any)
	if act["kind"] != "InvokeExternalAgentTaskAction" || details["kind"] != "ModelContextProtocolMetadata" || details["operationId"] != "mcp_Tracker" {
		t.Errorf("mcp action = %#v", act)
	}
	flow := mustParse(t, flowToolYAML).(map[string]any)
	fa := flow["action"].(map[string]any)
	if fa["kind"] != "InvokeFlowTaskAction" || fa["flowId"] != "7a1b2c3d-0000-4000-8000-0000000000f1" {
		t.Errorf("flow action = %#v", fa)
	}
}

func TestParse_KnowledgeSources(t *testing.T) {
	sp := mustParse(t, sharePointYAML)
	want := m("kind", "KnowledgeSourceConfiguration", "source", m(
		"kind", "SharePointSearchSource",
		"site", "https://docs.corp.test/sites/HR/Shared%20Documents/Policies"))
	if !reflect.DeepEqual(sp, want) {
		t.Errorf("sharepoint = %#v", sp)
	}
	pub := mustParse(t, publicSiteYAML).(map[string]any)
	if pub["source"].(map[string]any)["site"] != "https://benefits.corp.test/guide" {
		t.Errorf("public = %#v", pub)
	}
}

func TestParse_Topic(t *testing.T) {
	got := mustParse(t, topicYAML).(map[string]any)
	begin := got["beginDialog"].(map[string]any)
	actions := begin["actions"].([]any)
	if len(actions) != 1 {
		t.Fatalf("actions = %#v", actions)
	}
	a := actions[0].(map[string]any)
	text := a["activity"].(map[string]any)["text"].([]any)
	if a["id"] != "sendMessage_M0LuhV" || len(text) != 1 || text[0] != "Hello, I'm {System.Bot.Name}. How can I help?" {
		t.Errorf("action = %#v", a)
	}
}

func TestParse_BrokenComponentIsRefused(t *testing.T) {
	mustFail(t, "kind: [not, yaml", "kind: [not, yaml")
}

func TestParse_Kubeconfig(t *testing.T) {
	got := mustParse(t, kubeconfigYAML).(map[string]any)
	if got["current-context"] != "kind-acme" || got["kind"] != "Config" || got["apiVersion"] != "v1" {
		t.Errorf("top = %#v", got)
	}
	if !reflect.DeepEqual(got["preferences"], map[string]any{}) {
		t.Errorf("preferences = %#v", got["preferences"])
	}
	clusters := got["clusters"].([]any)
	c := clusters[0].(map[string]any)
	cl := c["cluster"].(map[string]any)
	if c["name"] != "kind-acme" || cl["server"] != "https://127.0.0.1:41753" ||
		cl["certificate-authority-data"] != "ZmFrZS1jYS1kYXRhLW5vdC1hLXJlYWwtY2VydA==" {
		t.Errorf("cluster = %#v", c)
	}
	ctxs := got["contexts"].([]any)
	if len(ctxs) != 2 || ctxs[1].(map[string]any)["context"].(map[string]any)["user"] != "exec-user" {
		t.Errorf("contexts = %#v", ctxs)
	}
	users := got["users"].([]any)
	u0 := users[0].(map[string]any)["user"].(map[string]any)
	if u0["client-certificate-data"] != "ZmFrZS1jbGllbnQtY2VydC1kYXRh" || u0["client-key-data"] != "ZmFrZS1jbGllbnQta2V5LWRhdGE=" {
		t.Errorf("user 0 = %#v", u0)
	}
	ex := users[1].(map[string]any)["user"].(map[string]any)["exec"].(map[string]any)
	if !reflect.DeepEqual(ex["args"], []any{"get-token", "--cluster-name", "acme"}) {
		t.Errorf("args = %#v", ex["args"])
	}
	if v, ok := ex["env"]; !ok || v != nil {
		t.Errorf("env = %#v, present %v", v, ok)
	}
	if ex["command"] != "acme-auth" || ex["provideClusterInfo"] != "false" {
		t.Errorf("exec = %#v", ex)
	}
}

func TestParse_ScalarsStayStrings(t *testing.T) {
	got := mustParse(t, "a: true\nb: 5\nc: 1.50\nd: null\ne: ~\nf:\ng: Null\nh: \"null\"\ni: 'x'\n")
	want := m("a", "true", "b", "5", "c", "1.50", "d", nil, "e", nil, "f", nil, "g", nil, "h", "null", "i", "x")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_Empty(t *testing.T) {
	for _, in := range []string{"", "\n\n", "# only a comment\n", "---\n", "--- # c\n"} {
		if got := mustParse(t, in); got != nil {
			t.Errorf("%q = %#v, want nil", in, got)
		}
	}
	if got := mustParse(t, "hello"); got != "hello" {
		t.Errorf("scalar document = %#v", got)
	}
}

func TestParse_LeadingDocumentMarker(t *testing.T) {
	got := mustParse(t, "# c\n---\na: 1\n")
	if !reflect.DeepEqual(got, m("a", "1")) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_QuotedScalars(t *testing.T) {
	got := mustParse(t, `a: "x \" \\ \n \t \u0041 \u00e9 \ud83d\ude00 y"
b: 'it''s # not a comment'
c: "q" # comment
"d e": 1
'f': 2
`)
	want := m("a", "x \" \\ \n \t A \u00e9 \U0001F600 y", "b", "it's # not a comment", "c", "q", "d e", "1", "f", "2")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_Comments(t *testing.T) {
	got := mustParse(t, "# top\na: b # trailing\nc: d#notacomment\n\n  # indented comment\ne:\n  # inside\n  - x # item\n")
	want := m("a", "b", "c", "d#notacomment", "e", []any{"x"})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_SequenceAtKeyIndent(t *testing.T) {
	got := mustParse(t, "a:\n- 1\n- 2\nb:\n  - 3\nc: d\n")
	want := m("a", []any{"1", "2"}, "b", []any{"3"}, "c", "d")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_Sequences(t *testing.T) {
	got := mustParse(t, "- a\n- - b\n  - c\n- k: v\n  k2: v2\n-\n  x: y\n-\n- ~\n")
	want := []any{"a", []any{"b", "c"}, m("k", "v", "k2", "v2"), m("x", "y"), nil, nil}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_BlockScalars(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"literal clip", "a: |\n  x\n  y\n\nb: 1\n", "x\ny\n"},
		{"literal strip", "a: |-\n  x\n  y\n\nb: 1\n", "x\ny"},
		{"literal keep", "a: |+\n  x\n\n\nb: 1\n", "x\n\n\n"},
		{"literal indent kept", "a: |\n  x\n    y\n  z\n", "x\n  y\nz\n"},
		{"literal blank inside", "a: |\n  x\n\n  y\n", "x\n\ny\n"},
		{"literal digit", "a: |2\n    x\n  y\n", "  x\ny\n"},
		{"literal digit then chomp", "a: |2-\n  x\n", "x"},
		{"folded", "a: >\n  x\n  y\n\n  z\n", "x y\nz\n"},
		{"folded more indented", "a: >\n  x\n   y\n  z\n", "x\n y\nz\n"},
		{"folded strip", "a: >-\n  x\n  y\n", "x y"},
		{"folded keep", "a: >+\n  x\n\nb: 1\n", "x\n\n"},
		{"header comment", "a: | # note\n  x\n", "x\n"},
		{"hash inside", "a: |\n  # not a comment\n  x\n", "# not a comment\nx\n"},
		{"empty", "a: |\nb: 1\n", ""},
		{"empty keep", "a: |+\n\n\nb: 1\n", "\n\n"},
	}
	for _, c := range cases {
		got := mustParse(t, c.in).(map[string]any)
		if got["a"] != c.want {
			t.Errorf("%s: a = %q, want %q", c.name, got["a"], c.want)
		}
	}
	got := mustParse(t, "- |\n  one\n  two\n- >\n  three\n  four\n").([]any)
	if got[0] != "one\ntwo\n" || got[1] != "three four\n" {
		t.Errorf("seq block scalars = %#v", got)
	}
	if got := mustParse(t, "|\n  top\n  level\n"); got != "top\nlevel\n" {
		t.Errorf("top-level literal = %#v", got)
	}
	if b := mustParse(t, "a: |\n  x\nb: 1\n").(map[string]any); b["b"] != "1" {
		t.Errorf("key after block = %#v", b)
	}
}

func TestParse_FlowCollections(t *testing.T) {
	got := mustParse(t, `a: [1, "two", three four, [x, y], {k: v}]
b: {p: q, "r s": [1], t: , u: ~}
c: []
d: {}
e: [a, b,]
f: [
  one,  # note
  two,
  {k: [3]}
]
g: {
  x: 1,
  y: 2
} # done
h: [http://corp.test/a, "a: b"]
`).(map[string]any)
	want := m(
		"a", []any{"1", "two", "three four", []any{"x", "y"}, m("k", "v")},
		"b", m("p", "q", "r s", []any{"1"}, "t", nil, "u", nil),
		"c", []any{},
		"d", map[string]any{},
		"e", []any{"a", "b"},
		"f", []any{"one", "two", m("k", []any{"3"})},
		"g", m("x", "1", "y", "2"),
		"h", []any{"http://corp.test/a", "a: b"},
	)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v", got, want)
	}
}

func TestParse_FlowInSequence(t *testing.T) {
	got := mustParse(t, "- [a, b]\n- {k: v}\n")
	if !reflect.DeepEqual(got, []any{[]any{"a", "b"}, m("k", "v")}) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_JSON(t *testing.T) {
	got := mustParse(t, "  \n{\"a\": 1, \"b\": true, \"c\": null, \"d\": [1.5, \"x\", false], \"e\": {\"f\": \"g\"}}\n")
	want := m("a", "1", "b", "true", "c", nil, "d", []any{"1.5", "x", "false"}, "e", m("f", "g"))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
	if got := mustParse(t, `["a", 2]`); !reflect.DeepEqual(got, []any{"a", "2"}) {
		t.Errorf("array = %#v", got)
	}
	mustFail(t, "json duplicate key", `{"a": 1, "a": 2}`)
	mustFail(t, "json trailing data", `{"a": 1} {"b": 2}`)
	mustFail(t, "json broken", `{"a": `)
}

func TestParse_Refusals(t *testing.T) {
	cases := []struct{ name, in string }{
		{"anchor value", "a: &x 1\n"},
		{"anchor key line", "&x a: 1\n"},
		{"anchor on item", "- &x a\n"},
		{"alias value", "a: *x\n"},
		{"alias item", "- *x\n"},
		{"alias in flow", "a: [*x]\n"},
		{"anchor in flow", "a: [&x 1]\n"},
		{"merge key", "<<: *base\n"},
		{"tag value", "a: !!str 1\n"},
		{"tag custom", "a: !thing 1\n"},
		{"tag in flow", "a: {k: !!str v}\n"},
		{"directive", "%YAML 1.2\n---\na: 1\n"},
		{"second document", "a: 1\n---\nb: 2\n"},
		{"content after document end", "a: 1\n...\nb: 2\n"},
		{"document start after end", "a: 1\n...\n---\nb: 2\n"},
		{"two markers", "---\na: 1\n---\nb: 2\n"},
		{"text after marker", "--- a: 1\n"},
		{"tab indentation", "a:\n\tb: 1\n"},
		{"tab after spaces", "a:\n  \tb: 1\n"},
		{"tab after dash", "-\ta\n"},
		{"tab after a later dash", "a:\n- b: 1\n-\tc: 2\n"},
		{"duplicate key", "a: 1\na: 2\n"},
		{"duplicate nested", "x:\n  a: 1\n  a: 2\n"},
		{"duplicate flow", "x: {a: 1, a: 2}\n"},
		{"duplicate quoted", "a: 1\n\"a\": 2\n"},
		{"flow key", "[a]: b\n"},
		{"flow map key", "{a: b}: c\n"},
		{"complex key", "? a\n: b\n"},
		{"flow key in flow", "x: {[a]: b}\n"},
		{"complex key in flow", "x: {? a: b}\n"},
		{"key mark in flow", "x: {?a: b}\n"},
		{"unterminated flow", "a: [1, 2\n"},
		{"unterminated flow map", "a: {k: v\nb: 1\n"},
		{"flow junk after", "a: [1] x\n"},
		{"flow empty element", "a: [1,,2]\n"},
		{"flow pair in seq", "a: [k: v]\n"},
		{"flow key without value", "a: {k}\n"},
		{"unterminated quote", "a: \"abc\n"},
		{"unterminated single", "a: 'abc\n"},
		{"junk after quote", "a: \"x\" y\n"},
		{"bad escape", "a: \"\\q\"\n"},
		{"bad unicode", "a: \"\\u12\"\n"},
		{"lone surrogate", "a: \"\\ud83d\"\n"},
		{"colon in plain value", "a: b: c\n"},
		{"trailing colon value", "a: b:\n"},
		{"unexpected indent", "a: 1\n  b: 2\n"},
		{"unexpected dedent", "a:\n    b: 1\n  c: 2\n"},
		{"seq item among keys", "a: 1\n- b\n"},
		{"key after seq at root", "- a\nb: 1\n"},
		{"extra top-level", "a\nb: 1\n"},
		{"empty key", ": a\n"},
		{"bad block header", "a: |x\n  y\n"},
		{"two chomps", "a: |+-\n  y\n"},
		{"two digits", "a: |12\n  y\n"},
		{"seq as value", "a: - b\n"},
		{"quoted continuation at key indent", "a: \"x\ny\"\n"},
		{"quoted continuation under-indented", "k:\n  a: \"x\n y\"\n"},
		{"multi-line quoted key", "\"a\n  b\": 1\n"},
		{"multi-line quote in flow", "a: [\"x\n y\"]\n"},
		{"reserved at", "a: @x\n"},
		{"reserved backtick", "a: `x\n"},
		{"invalid utf8", "a: \xff\n"},
		{"nul", "a: \x00\n"},
		{"percent value", "a: %x\n"},
	}
	for _, c := range cases {
		mustFail(t, c.name, c.in)
	}
}

func TestParse_ErrorsDoNotEchoValues(t *testing.T) {
	for _, in := range []string{
		"token: s3cr3t-value\ntoken: other-secret\n",
		"a: &anchor s3cr3t-value\n",
		"a: \"s3cr3t-value \\q\"\n",
		"a: s3cr3t-value: b\n",
	} {
		_, err := Parse([]byte(in))
		if err == nil {
			t.Errorf("%q: expected an error", in)
			continue
		}
		if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "other-secret") {
			t.Errorf("error echoes a value: %v", err)
		}
	}
}

func TestParse_Depth(t *testing.T) {
	nestedMaps := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString(strings.Repeat(" ", i))
			b.WriteString("k:\n")
		}
		b.WriteString(strings.Repeat(" ", n))
		b.WriteString("v\n")
		return b.String()
	}
	if _, err := Parse([]byte(nestedMaps(MaxDepth))); err != nil {
		t.Errorf("%d nested maps: %v", MaxDepth, err)
	}
	mustFail(t, "65 nested maps", nestedMaps(MaxDepth+1))
	mustFail(t, "500 nested maps", nestedMaps(500))

	items := func(n int) string { return strings.Repeat("- ", n) + "x\n" }
	if _, err := Parse([]byte(items(MaxDepth))); err != nil {
		t.Errorf("%d nested sequences: %v", MaxDepth, err)
	}
	mustFail(t, "65 nested sequences", items(MaxDepth+1))

	flow := func(n int) string { return "a: " + strings.Repeat("[", n) + strings.Repeat("]", n) + "\n" }
	if _, err := Parse([]byte(flow(MaxDepth - 1))); err != nil {
		t.Errorf("%d nested flow sequences: %v", MaxDepth-1, err)
	}
	mustFail(t, "deep flow", flow(MaxDepth))
	mustFail(t, "very deep flow", flow(5000))

	js := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	if _, err := Parse([]byte(js(MaxDepth))); err != nil {
		t.Errorf("%d nested JSON arrays: %v", MaxDepth, err)
	}
	mustFail(t, "deep json", js(MaxDepth+1))
}

func TestParse_CRLF(t *testing.T) {
	got := mustParse(t, "a: 1\r\nb:\r\n  - x\r\nc: |\r\n  l1\r\n  l2\r\n")
	want := m("a", "1", "b", []any{"x"}, "c", "l1\nl2\n")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

// A return alone ends a line too, so what follows it is not part of a comment
// or of the value before it.
func TestParse_LoneCR(t *testing.T) {
	got := mustParse(t, "a: 1\r# note\rb:\n  - x # note\r  - y\nc: |\r  l1\r  l2\r")
	if want := m("a", "1", "b", []any{"x", "y"}, "c", "l1\nl2\n"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v", got)
	}
}

func TestParse_BOM(t *testing.T) {
	if got := mustParse(t, "\ufeffa: 1\n"); !reflect.DeepEqual(got, m("a", "1")) {
		t.Errorf("got %#v", got)
	}
}

const gkeKubeconfigYAML = `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: ZmFrZS1na2UtY2EtZGF0YQ==
    server: https://203.0.113.10
  name: gke_acme-project_zone-a_acme-cluster
contexts:
- context:
    cluster: gke_acme-project_zone-a_acme-cluster
    user: gke_acme-project_zone-a_acme-cluster
  name: gke_acme-project_zone-a_acme-cluster
current-context: gke_acme-project_zone-a_acme-cluster
kind: Config
preferences: {}
users:
- name: gke_acme-project_zone-a_acme-cluster
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: gke-gcloud-auth-plugin
      installHint: Install gke-gcloud-auth-plugin for use with kubectl by following
        https://cloud.google.com/kubernetes-engine/docs/how-to/cluster-access-for-kubectl#install_plugin
      provideClusterInfo: true
      interactiveMode: IfAvailable
`

func TestParse_GKEKubeconfigWithAWrappedHint(t *testing.T) {
	got := mustParse(t, gkeKubeconfigYAML).(map[string]any)
	users := got["users"].([]any)
	ex := users[0].(map[string]any)["user"].(map[string]any)["exec"].(map[string]any)
	want := "Install gke-gcloud-auth-plugin for use with kubectl by following " +
		"https://cloud.google.com/kubernetes-engine/docs/how-to/cluster-access-for-kubectl#install_plugin"
	if ex["installHint"] != want {
		t.Errorf("installHint = %q", ex["installHint"])
	}
	if ex["command"] != "gke-gcloud-auth-plugin" || ex["provideClusterInfo"] != "true" ||
		ex["interactiveMode"] != "IfAvailable" || ex["apiVersion"] != "client.authentication.k8s.io/v1beta1" {
		t.Errorf("exec = %#v", ex)
	}
	if got["current-context"] != "gke_acme-project_zone-a_acme-cluster" {
		t.Errorf("current-context = %v", got["current-context"])
	}
}

func TestParse_FoldsMultiLinePlainScalars(t *testing.T) {
	got := mustParse(t, "a: one\n  two\n    three\nb: x\n\n  y\n\n\n  z\nc: end\nd:\n  lead\n  more\ne: tail  \n   spaced   \n\nf: last\n").(map[string]any)
	want := m("a", "one two three", "b", "x\ny\n\nz", "c", "end", "d", "lead more", "e", "tail spaced", "f", "last")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v", got, want)
	}
	// A line at the key's indent ends the value.
	got = mustParse(t, "a: one\nb: two\n").(map[string]any)
	if got["a"] != "one" || got["b"] != "two" {
		t.Errorf("same indent = %#v", got)
	}
	// Sequence items fold too, and a nested key's value stops at its own indent.
	seq := mustParse(t, "- one\n  two\n- k: v\n    w\n  k2: z\n- three\n").([]any)
	if seq[0] != "one two" || !reflect.DeepEqual(seq[1], m("k", "v w", "k2", "z")) || seq[2] != "three" {
		t.Errorf("seq = %#v", seq)
	}
}

func TestParse_PlainScalarComments(t *testing.T) {
	got := mustParse(t, "a: u\n  http://x/y#frag # note\nb: next\n").(map[string]any)
	if got["a"] != "u http://x/y#frag" || got["b"] != "next" {
		t.Errorf("got %#v", got)
	}
	// A comment line ends the scalar, so the deeper line after it is not a value.
	mustFail(t, "text after a comment line", "a: one\n# note\n  two\n")
	mustFail(t, "text after a trailing comment", "a: one # note\n  two\n")
	mustFail(t, "colon in a continuation", "a: one\n  two: three\n")
	mustFail(t, "colon at the end of a continuation", "a: one\n  two:\n")
}

func TestParse_FoldsMultiLineQuotedScalars(t *testing.T) {
	got := mustParse(t, "a: 'one\n  two\n\n  three  \n   four'\n"+
		"b: \"one\n  two   \n\n  three\"\n"+
		"c: \"join\\\n     ed  \\n kept\"\n"+
		"d: \"tab\\t \n  x\"\n"+
		"e: after\n").(map[string]any)
	want := m("a", "one two\nthree four", "b", "one two\nthree", "c", "joined  \n kept", "d", "tab\t x", "e", "after")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v", got, want)
	}
	seq := mustParse(t, "- \"x\n  y\"\n- 'p\n  q' # note\n").([]any)
	if !reflect.DeepEqual(seq, []any{"x y", "p q"}) {
		t.Errorf("seq = %#v", seq)
	}
	mustFail(t, "junk after multi-line quote", "a: \"x\n  y\" z\n")
	mustFail(t, "multi-line quote never closes", "a: \"x\n  y\nb: 1\n")
}

func TestParse_ErrorsNameTheirLine(t *testing.T) {
	cases := []struct {
		name, in string
		line     int
	}{
		{"colon in value", "a: b: c\n", 1},
		{"anchor on line 2", "x: 1\na: &anchor v\n", 2},
		{"alias", "x: 1\na: *a\n", 2},
		{"tag on a map value", "x: 1\na: !t v\n", 2},
		{"tag on an item", "k:\n- !t v\n", 2},
		{"anchor on an item", "- a\n- &a v\n", 2},
		{"nested colon", "a:\n  b: c: d\n", 2},
		{"wrapped continuation", "a: one\n  two\n  three: four\n", 3},
		{"duplicate key", "a: 1\nb: 2\na: 3\n", 3},
		{"duplicate after nesting", "x:\n  y: 1\nz: 1\nz: 2\n", 4},
		{"bad escape", "a: 1\nb: \"\\q\"\n", 2},
		{"tab", "a:\n  b: 1\n\tc: 2\n", 3},
		{"block header", "a: 1\nb: |x\n  y\n", 2},
		{"flow junk", "a: 1\nb: [1] x\n", 2},
		{"under-indented quote", "k:\n  a: \"x\n y\"\n", 3},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.in))
		if err == nil {
			t.Errorf("%s: expected an error", c.name)
			continue
		}
		want := fmt.Sprintf("yamlite: line %d: ", c.line)
		if !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: error %q, want prefix %q", c.name, err, want)
		}
	}
}

func TestParse_DocumentEndMarker(t *testing.T) {
	got := mustParse(t, "a: 1\n...\n\n# done\n")
	if !reflect.DeepEqual(got, m("a", "1")) {
		t.Fatalf("got %#v", got)
	}
	got = mustParse(t, "a: 1\n... # end\n")
	if !reflect.DeepEqual(got, m("a", "1")) {
		t.Fatalf("got %#v", got)
	}
}

func TestParse_RefusesInputOverTheLimit(t *testing.T) {
	big := []byte("a: " + strings.Repeat("x", MaxInput) + "\n")
	_, err := Parse(big)
	if err == nil {
		t.Fatal("want an error for oversized input")
	}
	if strings.Contains(err.Error(), "xxxx") {
		t.Fatalf("error leaks input: %v", err)
	}
	if _, err := Parse([]byte("a: " + strings.Repeat("x", 1000) + "\n")); err != nil {
		t.Fatal(err)
	}
}

func TestParse_RefusesUnsupportedEscapes(t *testing.T) {
	for _, e := range []string{`\0`, `\a`, `\b`, `\e`, `\f`, `\v`, `\N`, `\_`, `\L`, `\P`, `\x41`, `\U00000041`} {
		if _, err := Parse([]byte("a: \"" + e + "\"\n")); err == nil {
			t.Errorf("escape %s was read", e)
		}
	}
}

// Hostile inputs must finish in reasonable time. The bound is generous so a
// loaded runner does not flake; it only catches a runaway.
func TestParse_HostileInputsFinishQuickly(t *testing.T) {
	inputs := map[string]string{
		"deep flow":     "a: " + strings.Repeat("[", 5000) + "\n",
		"deep seq":      strings.Repeat("- ", 5000) + "a\n",
		"wide flow":     "a: [" + strings.Repeat("1,", 100000) + "1]\n",
		"many keys":     strings.Repeat("k: v\n", 20000),
		"long scalar":   "a: " + strings.Repeat("word ", 200000) + "\n",
		"unclosed deep": "a: " + strings.Repeat("{a:", 5000) + "\n",
	}
	for name, in := range inputs {
		start := time.Now()
		_, _ = Parse([]byte(in))
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: Parse took %v for %d bytes", name, d, len(in))
		}
	}
}
