package opentelemetry

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/devicekit"
	"github.com/trustabl/shadow-ai/connectors/internal/traces"
	"github.com/trustabl/shadow-ai/connectors/opentelemetry/opentelemetrytest"
)

// told is what a record says, as text: when, who, where, and how the program is set
// up. A session is numbered in the order it is met.
func told(records []logRecord) []string {
	var all []string
	sessions := map[sessionID]int{}
	for _, r := range records {
		if _, met := sessions[r.session]; !met {
			sessions[r.session] = len(sessions) + 1
		}
		s := fmt.Sprintf("%s: %s in session %d", connectortest.Now.Sub(time.Unix(0, int64(r.at))), cmp.Or(r.person, r.given, "nobody"), sessions[r.session])
		if r.agent != nil {
			s = fmt.Sprintf("%s: an agent of a company", connectortest.Now.Sub(time.Unix(0, int64(r.at))))
			if r.namesOne {
				s += " for somebody"
			}
		}
		if r.machine != "" {
			s += " on " + r.host
		}
		if len(r.servers) > 0 {
			s += ", servers " + strings.Join(r.servers, " and ")
		}
		for name, is := range map[string]bool{", a server with no name": r.unnamed, ", approvals off": r.approvalsOff && !r.sandboxOff, ", approvals and sandbox off": r.approvalsOff && r.sandboxOff} {
			if is {
				s += name
			}
		}
		all = append(all, s)
	}
	return all
}

// readFile reads the log records of a sample.
func readFile(t *testing.T, name string) (records []logRecord) {
	t.Helper()
	for line := range strings.Lines(opentelemetrytest.Logs(connectortest.Now)[name]) {
		some, others := readLogs([]byte(line), bundle(t))
		if others {
			t.Errorf("%s: a record is taken for one of another program", name)
		}
		records = append(records, some...)
	}
	return records
}

func TestReadLogs_ClaudeCode(t *testing.T) {
	records := readFile(t, "claude-code.jsonl")
	const sam, dana = "sam@corp.test in session 1 on sams-macbook-pro.local", "dana@corp.test in session "
	want := []string{
		"5h0m0s: " + sam, "5h0m0s: " + sam, "5h0m0s: " + sam,
		"5h0m0s: " + sam + ", servers github", "5h0m0s: " + sam + ", servers claude.ai Gmail",
		"5h0m0s: " + sam, // a server it could not reach
		"4h30m0s: " + sam, "4h29m0s: " + sam,
		"3h0m0s: " + sam + ", approvals off", "2h50m0s: " + sam + ", approvals off", "2h49m0s: " + sam,
		"2h0m0s: " + sam + ", approvals off", // until then
		"1h30m0s: " + sam, "1h30m0s: " + sam, "1h20m0s: " + sam,
		"1h0m0s: " + sam + ", servers github",
		// On Windows the machine's id is one that no other source has.
		"27h0m0s: " + dana + "2, a server with no name", "27h0m0s: " + dana + "2", "26h0m0s: " + dana + "2",
		"3h0m0s: " + dana + "3",
		"20h0m0s: nobody in session 4, approvals off",
	}
	if got := told(records); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got, want := records[0].machine, devicekit.UUIDKey(bundle(t), "aaaaaaaa-1111-4222-8333-444444444444"); got != want || want == "" {
		t.Errorf("the Mac's key is %q, want %q", got, want)
	}
	for _, r := range records {
		if r.product.ID != "claude" {
			t.Errorf("a record of %s", r.product.ID)
		}
	}
}

func TestReadLogs_Codex(t *testing.T) {
	const lee = "lee@corp.test in session 1"
	want := []string{
		"8h0m0s: " + lee + ", servers docs and linear, approvals and sandbox off", "8h0m0s: " + lee, "7h0m0s: " + lee, "7h0m0s: " + lee,
		"6h0m0s: nobody in session 1",
		"30h0m0s: dana@corp.test in session 2", "30h0m0s: dana@corp.test in session 2",
	}
	if got := told(readFile(t, "codex.jsonl")); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReadLogs_GeminiCLI(t *testing.T) {
	const kim = "kim@corp.test in session 1"
	want := []string{
		"10h0m0s: " + kim + ", servers figma and github", "10h0m0s: " + kim,
		"9h0m0s: " + kim + ", approvals off", "9h0m0s: " + kim, "8h0m0s: " + kim + ", approvals off",
		"8h0m0s: " + kim, "8h0m0s: " + kim,
	}
	if got := told(readFile(t, "gemini-cli.jsonl")); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Its records are laid out as those of Gemini CLI, which it was made from.
func TestReadLogs_QwenCode(t *testing.T) {
	const lin = "lin@corp.test in session 1"
	want := []string{
		"13h0m0s: " + lin + ", servers jira and postgres, approvals off", "13h0m0s: " + lin, "13h0m0s: " + lin,
		"12h0m0s: " + lin, "12h0m0s: " + lin, "12h0m0s: " + lin,
		"15h0m0s: nobody in session 2", "15h0m0s: nobody in session 2",
	}
	if got := told(readFile(t, "qwen-code.jsonl")); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An agent that a company built sends what the program sends, and names its customers
// where the program names who uses it.
func TestReadLogs_OwnAgent(t *testing.T) {
	want := []string{
		"7h0m0s: an agent of a company for somebody",
		"7h0m0s: an agent of a company for somebody, servers orders",
		"7h0m0s: an agent of a company for somebody",
		"7h0m0s: an agent of a company for somebody, approvals off",
		"6h0m0s: an agent of a company for somebody, servers payments",
		"6h0m0s: an agent of a company for somebody",
		"6h0m0s: an agent of a company for somebody",
	}
	records := readFile(t, "own-agent.jsonl")
	if got := told(records); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, r := range records {
		if s := fmt.Sprintf("%+v %+v", r, *r.agent); strings.Contains(s, opentelemetrytest.Customers) {
			t.Errorf("a record holds a customer: %s", s)
		}
	}
}

// logLine is one line of log records that one program sent. The scope is the name of
// its logger, and each record is its attributes, sent an hour before the tests' now.
func logLine(scope string, resource attrs, records ...attrs) string {
	var list []map[string]any
	for _, r := range records {
		at := fmt.Sprint(connectortest.Now.Add(-time.Hour).UnixNano())
		list = append(list, map[string]any{"timeUnixNano": at, "observedTimeUnixNano": at, "attributes": otlp(r)})
	}
	raw, err := json.Marshal(map[string]any{"resourceLogs": []any{map[string]any{
		"resource":  map[string]any{"attributes": otlp(resource)},
		"scopeLogs": []any{map[string]any{"scope": map[string]any{"name": scope}, "logRecords": list}},
	}}})
	if err != nil {
		panic(err)
	}
	return string(raw) + "\n"
}

// claudeLogs is the name of Claude Code's logger.
const claudeLogs = "com.anthropic.claude_code.events"

// event is a record with this event's name and more attributes.
func event(name string, more attrs) attrs {
	a := attrs{"event.name": name, "session.id": "s1"}
	maps.Copy(a, more)
	return a
}

// Every value of a setting that its maker documents, and what it means here.
func TestSetup_EveryValue(t *testing.T) {
	both := map[string]bool{"approvals": true, "sandbox": true}
	approvals, sandbox, none := map[string]bool{"approvals": true}, map[string]bool{"sandbox": true}, map[string]bool{}
	for _, c := range []struct {
		event attrs
		off   map[string]bool
	}{
		{event("tool_decision", attrs{"permission_mode": "bypassPermissions"}), approvals},
		{event("safety_event", attrs{"permission_mode": "bypassPermissions"}), approvals},
		{event("permission_mode_changed", attrs{"from_mode": "default", "to_mode": "bypassPermissions"}), approvals},
		{event("permission_mode_changed", attrs{"from_mode": "bypassPermissions", "to_mode": "plan"}), approvals},
		{event("permission_mode_changed", attrs{"from_mode": "plan", "to_mode": "acceptEdits"}), none},
		{event("tool_decision", attrs{"permission_mode": "default"}), none},
		{event("tool_decision", attrs{"permission_mode": "plan"}), none},
		{event("tool_decision", attrs{"permission_mode": "acceptEdits"}), none},
		{event("tool_decision", attrs{"permission_mode": "dontAsk"}), none},
		{event("tool_decision", attrs{"permission_mode": "auto"}), none},
		{event("tool_decision", nil), none},
		// The same attribute on an event that is not documented to have it.
		{event("user_prompt", attrs{"permission_mode": "bypassPermissions", "to_mode": "bypassPermissions", "server_name": "x"}), none},

		{event("codex.conversation_starts", attrs{"approval_policy": "never", "sandbox_policy": "danger-full-access"}), both},
		{event("codex.conversation_starts", attrs{"approval_policy": "never", "sandbox_policy": "workspace-write"}), approvals},
		{event("codex.conversation_starts", attrs{"approval_policy": "on-request", "sandbox_policy": "danger-full-access"}), sandbox},
		// Something else is the sandbox then.
		{event("codex.conversation_starts", attrs{"approval_policy": "untrusted", "sandbox_policy": "external-sandbox"}), none},
		{event("codex.conversation_starts", attrs{"approval_policy": "granular", "sandbox_policy": "read-only"}), none},
		{event("codex.conversation_starts", attrs{"approval_policy": "on-failure"}), none},
		{event("codex.tool_decision", attrs{"approval_policy": "never", "mcp_servers": "x"}), none},

		{event("gemini_cli.config", attrs{"approval_mode": "yolo"}), approvals},
		{event("gemini_cli.config", attrs{"approval_mode": "autoEdit"}), none},
		{event("gemini_cli.config", attrs{"approval_mode": "plan"}), none},
		{event("gemini_cli.config", attrs{"approval_mode": "default"}), none},
		{event("gemini_cli.plan.approval_mode_switch", attrs{"from_mode": "default", "to_mode": "yolo"}), approvals},
		{event("gemini_cli.plan.approval_mode_switch", attrs{"from_mode": "yolo", "to_mode": "default"}), approvals},
		{event("gemini_cli.plan.approval_mode_duration", attrs{"mode": "yolo"}), approvals},
		{event("gemini_cli.plan.approval_mode_duration", attrs{"mode": "autoEdit"}), none},
		{event("gemini_cli.conversation_finished", attrs{"approvalMode": "yolo"}), approvals},
		{event("gemini_cli.conversation_finished", attrs{"approvalMode": "default"}), none},
		{event("qwen-code.config", attrs{"approval_mode": "yolo", "mcp_servers": ""}), approvals},
		{event("qwen-code.config", attrs{"approval_mode": "auto"}), none},
		{event("gemini_cli.tool_call", attrs{"approvalMode": "yolo", "mode": "yolo", "approval_mode": "yolo", "mcp_servers": "x"}), none},
	} {
		scope := ""
		if name := c.event["event.name"].(string); !strings.Contains(name, ".") {
			scope = claudeLogs
		}
		records, others := readLogs([]byte(logLine(scope, nil, c.event)), bundle(t))
		if len(records) != 1 || others {
			t.Fatalf("%v: %d records, others %v", c.event, len(records), others)
		}
		if r := records[0]; r.approvalsOff != c.off["approvals"] || r.sandboxOff != c.off["sandbox"] || len(r.servers) > 0 || r.unnamed {
			t.Errorf("%v: approvals off %v, sandbox off %v, servers %v", c.event, r.approvalsOff, r.sandboxOff, r.servers)
		}
	}
}

func TestReadLogs_WhoAndWhere(t *testing.T) {
	uuid := "ABCDEFAB-1111-4222-8333-444444444444"
	mac := func(more attrs) attrs {
		a := attrs{"os.type": "darwin", "host.id": uuid, "host.name": "Danas-Mac.local"}
		maps.Copy(a, more)
		return a
	}
	pod := func(more attrs) attrs { return onKubernetes("claude-code", more) }
	for name, c := range map[string]struct {
		resource, record    attrs
		person, given, host string
		machine             bool
		// own is true for an agent that a company built, and names when it names somebody.
		own, names bool
	}{
		"nobody":                          {},
		"the sign-in":                     {record: attrs{"user.email": "Dana@Corp.test"}, person: "dana@corp.test"},
		"one the company added":           {record: attrs{"enduser.id": "dana@corp.test"}, person: "dana@corp.test"},
		"one on the resource":             {resource: attrs{"enduser.id": " Dana@corp.test "}, given: "dana@corp.test"},
		"one on each":                     {resource: attrs{"enduser.id": "team@corp.test"}, record: attrs{"user.email": "dana@corp.test"}, person: "dana@corp.test", given: "team@corp.test"},
		"an account that is no address":   {record: attrs{"user.email": "dana", "enduser.id": "jdoe"}},
		"an odd one, and a good one":      {record: attrs{"user.email": "dana@corp.test\n", "enduser.id": "kim@corp.test"}, person: "dana@corp.test"},
		"two in one":                      {record: attrs{"user.email": "dana@corp.test, kim@corp.test"}},
		"an address with markup":          {record: attrs{"user.email": "<img src=x>@corp.test"}},
		"a number":                        {record: attrs{"user.email": 7}},
		"a very long one":                 {record: attrs{"user.email": strings.Repeat("d", 600) + "@corp.test"}},
		"a Mac":                           {resource: mac(nil), machine: true, host: "danas-mac.local"},
		"a Mac with no name":              {resource: attrs{"os.type": "darwin", "host.id": uuid}, machine: true},
		"a Mac's name alone":              {resource: attrs{"os.type": "darwin", "host.name": "Danas-Mac.local"}},
		"a Mac with another kind of id":   {resource: mac(attrs{"host.id": "0123456789abcdef0123456789abcdef"})},
		"a Mac with a placeholder for it": {resource: mac(attrs{"host.id": "ffffffff-ffff-ffff-ffff-ffffffffffff"})},
		"Windows":                         {resource: mac(attrs{"os.type": "windows"})},
		"Linux":                           {resource: mac(attrs{"os.type": "linux"})},
		"an id on no system":              {resource: attrs{"host.id": uuid}},
		"an id on the record":             {record: attrs{"os.type": "darwin", "host.id": uuid}},

		// The company's own agent has a name of its own, or runs as a workload.
		"another name":                     {resource: attrs{"service.name": "support-bot"}, own: true},
		"another name, for a customer":     {resource: attrs{"service.name": "support-bot", "enduser.id": "kim@shop.test"}, record: attrs{"enduser.id": "kim@shop.test"}, own: true, names: true},
		"another name, on the record only": {resource: attrs{"service.name": "support-bot"}, record: attrs{"enduser.id": "kim@shop.test"}, own: true, names: true},
		"another name, by an email":        {resource: attrs{"service.name": "support-bot", "user.email": "kim@shop.test"}, record: attrs{"user.email": "kim@shop.test"}, own: true, names: true},
		"another name, on a Mac":           {resource: mac(attrs{"service.name": "support-bot"}), own: true},
		"another name, by an odd email":    {resource: attrs{"service.name": "support-bot"}, record: attrs{"user.email": "kim"}, own: true},
		"a workload":                       {resource: pod(nil), own: true},
		"a workload, for a customer":       {resource: pod(attrs{"enduser.id": "kim@shop.test"}), own: true, names: true},
		"a workload with no name":          {resource: pod(attrs{"service.name": ""}), own: true},
		// A person can sign in to either, and an address the company adds is on the resource.
		"another name, signed in":         {resource: attrs{"service.name": "eng-claude", "enduser.id": "team@corp.test"}, record: attrs{"user.email": "dana@corp.test"}, person: "dana@corp.test", given: "team@corp.test"},
		"another name, signed in, on Mac": {resource: mac(attrs{"service.name": "eng-claude"}), record: attrs{"user.email": "dana@corp.test"}, person: "dana@corp.test", host: "danas-mac.local", machine: true},
		"a workload, signed in":           {resource: pod(nil), record: attrs{"user.email": "dana@corp.test"}, person: "dana@corp.test"},
		"its own name":                    {resource: attrs{"service.name": "claude-code-desktop"}, record: attrs{"enduser.id": "dana@corp.test"}, person: "dana@corp.test"},
		"a name nobody gave":              {resource: attrs{"service.name": "unknown_service:node"}, record: attrs{"enduser.id": "dana@corp.test"}, person: "dana@corp.test"},
	} {
		t.Run(name, func(t *testing.T) {
			records, _ := readLogs([]byte(logLine(claudeLogs, c.resource, event("user_prompt", c.record))), bundle(t))
			if len(records) != 1 {
				t.Fatalf("%d records", len(records))
			}
			r := records[0]
			if own := r.agent != nil; own != c.own || r.namesOne != c.names || own && r.session != (sessionID{}) {
				t.Errorf("a company's own agent %v, names somebody %v, session %x; want %v, %v and none", own, r.namesOne, r.session, c.own, c.names)
			}
			if r.person != c.person || r.given != c.given || r.host != c.host || (r.machine != "") != c.machine {
				t.Errorf("person %q, given %q, host %q, machine %q; want %q, %q, %q, a machine %v", r.person, r.given, r.host, r.machine, c.person, c.given, c.host, c.machine)
			}
		})
	}
}

// A session is one whatever its program calls the id, and two programs do not share
// one.
func TestReadLogs_Sessions(t *testing.T) {
	id := func(scope string, a attrs) sessionID {
		records, _ := readLogs([]byte(logLine(scope, nil, a)), bundle(t))
		return records[0].session
	}
	one := id(claudeLogs, attrs{"event.name": "user_prompt", "session.id": "s1"})
	if one == (sessionID{}) || one != id(claudeLogs, attrs{"event.name": "tool_result", "session.id": "s1"}) {
		t.Error("two records of one session are not of one session")
	}
	if one == id(claudeLogs, attrs{"event.name": "user_prompt", "session.id": "s2"}) || one == id("", attrs{"event.name": "codex.user_prompt", "conversation.id": "s1"}) {
		t.Error("two sessions are one")
	}
	if id(claudeLogs, attrs{"event.name": "user_prompt"}) != (sessionID{}) {
		t.Error("a record with no session has one")
	}
}

func TestReadLogs_Times(t *testing.T) {
	const hourAgo = `"1768465800000000000"`
	good := logLine(claudeLogs, nil, event("user_prompt", nil))
	if !strings.Contains(good, hourAgo) {
		t.Fatal("the test looks for another time")
	}
	at := func(time, observed string) nanos {
		line := strings.NewReplacer(`"timeUnixNano":`+hourAgo, `"timeUnixNano":`+time, `"observedTimeUnixNano":`+hourAgo, `"observedTimeUnixNano":`+observed).Replace(good)
		records, _ := readLogs([]byte(line), bundle(t))
		if len(records) != 1 {
			t.Fatalf("%s, %s: %d records", time, observed, len(records))
		}
		return records[0].at
	}
	const second = 1768465800000000000
	for _, c := range []struct {
		time, observed string
		want           nanos
	}{
		{hourAgo, `"0"`, second}, {`1768465800000000000`, `0`, second},
		// Codex gives only the time a record was seen.
		{`"0"`, hourAgo, second}, {`null`, hourAgo, second}, {`"soon"`, hourAgo, second}, {`{"a":1}`, hourAgo, second},
		{`"1"`, hourAgo, second}, {`"99999999999999999999999"`, hourAgo, second},
		{`"0"`, `"-5"`, 0},
	} {
		if got := at(c.time, c.observed); got != c.want {
			t.Errorf("time %s, observed %s: %d, want %d", c.time, c.observed, got, c.want)
		}
	}
}

func TestReadLogs_OtherPrograms(t *testing.T) {
	ours := logLine(claudeLogs, nil, event("user_prompt", nil))
	for name, c := range map[string]struct {
		line   string
		ours   int
		others bool
	}{
		"ours":                       {ours, 1, false},
		"another program":            {logLine("com.acme.shop", nil, event("user_prompt", nil)), 0, true},
		"both":                       {logLine("", nil, event("codex.user_prompt", nil), event("shop.order", nil)), 1, true},
		"no event":                   {logLine("com.acme.shop", nil, attrs{"message": "hello"}), 0, true},
		"no event, under our logger": {logLine(claudeLogs, nil, attrs{}), 0, true},
		"a list of nothing":          {`{"resourceLogs":[]}`, 0, false},
		"text for a list":            {`{"resourceLogs":"claude_code"}`, 0, true},
		"text for the records":       {`{"resourceLogs":[{"scopeLogs":[{"scope":{"name":"` + claudeLogs + `"},"logRecords":"user_prompt"}]}]}`, 0, true},
		"text for an attribute":      {strings.Replace(ours, `"attributes":[{`, `"attributes":["odd",7,null,{`, 2), 1, false},
		"text for all attributes":    {`{"resourceLogs":[{"resource":{"attributes":"odd"},"scopeLogs":[{"scope":{"name":"` + claudeLogs + `"},"logRecords":[{"attributes":"odd"}]}]}]}`, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			records, others := readLogs([]byte(c.line), bundle(t))
			if len(records) != c.ours || others != c.others {
				t.Errorf("%d records and others %v, want %d and %v", len(records), others, c.ours, c.others)
			}
		})
	}
	// With no detection data nothing is known.
	if records, others := readLogs([]byte(ours), nil); len(records) != 0 || !others {
		t.Errorf("with no bundle: %d records, others %v", len(records), others)
	}
}

// Every reader that the detection data can name is here.
func TestPrograms(t *testing.T) {
	for _, l := range bundle(t).LogRecords {
		if programs[l.Reader] == nil {
			t.Errorf("%s has the reader %q, which is not here", l.Client, l.Reader)
		}
	}
}

// swapped is a line of a sample with a marked value in every place that is not read:
// each field and attribute that is not on the list, and each that is on it but
// stands on an event that does not have it. It returns how many it put in.
func swapped(t *testing.T, line string) (string, int) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		t.Fatal(err)
	}
	n := 0
	marked := func(where string) string { n++; return opentelemetrytest.Planted + "-" + where }
	text := func(where string) map[string]any { return map[string]any{"stringValue": marked(where)} }
	swap := func(owner map[string]any, more ...string) map[string]bool {
		have := map[string]bool{}
		list, _ := owner["attributes"].([]any)
		for _, item := range list {
			a := item.(map[string]any)
			name := a["key"].(string)
			if have[name] = true; logAttributes[name] == 0 && !slices.Contains(more, name) {
				a["value"] = text(name)
			}
		}
		return have
	}
	plant := func(owner map[string]any, name string) {
		list, _ := owner["attributes"].([]any)
		owner["attributes"] = append(list, map[string]any{"key": name, "value": text(name)})
	}
	for _, r := range doc["resourceLogs"].([]any) {
		r := r.(map[string]any)
		r["schemaUrl"] = marked("schema")
		resource := r["resource"].(map[string]any)
		swap(resource, traces.ResourceAttributes()...)
		for _, name := range []string{logServer, logServers, logPermission, "gen_ai.tool.name", "tool.name"} {
			plant(resource, name)
		}
		for _, s := range r["scopeLogs"].([]any) {
			s := s.(map[string]any)
			s["schemaUrl"] = marked("schema")
			s["scope"].(map[string]any)["version"] = marked("version")
			plant(s["scope"].(map[string]any), logEmail)
			for _, rec := range s["logRecords"].([]any) {
				rec := rec.(map[string]any)
				have := swap(rec)
				for _, name := range []string{"severityText", "eventName", "traceId", "spanId"} {
					rec[name] = marked(name)
				}
				rec["body"] = text("body")
				for _, name := range []string{logStatus, logServer, logServers, logPermission, logFromMode, logToMode, logMode, logApproval, logFinished, logPolicy, logSandbox} {
					// A server whose name was left out is on the event that can have one.
					if !have[name] && !(name == logServer && have[logStatus]) {
						plant(rec, name)
					}
				}
			}
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n", n
}

// What is not on the list never gets past the decoder: with a marked value in every
// such place, the records say what they said without.
func TestReadLogs_NothingElseIsKept(t *testing.T) {
	planted := 0
	for name, lines := range opentelemetrytest.Logs(connectortest.Now) {
		for line := range strings.Lines(lines) {
			full, n := swapped(t, line)
			planted += n
			before, _ := readLogs([]byte(line), bundle(t))
			after, _ := readLogs([]byte(full), bundle(t))
			if a, b := told(before), told(after); !slices.Equal(a, b) {
				t.Errorf("%s: the records say\n%s\nand with more in them\n%s", name, strings.Join(a, "\n"), strings.Join(b, "\n"))
			}
			for _, r := range after {
				r.product = nil
				if s := fmt.Sprintf("%+v %+v", r, cmp.Or(r.agent, &traces.Program{})); strings.Contains(s, opentelemetrytest.Planted) {
					t.Errorf("%s: a record holds %s", name, s)
				}
			}
		}
	}
	if planted < 500 {
		t.Errorf("%d values were planted, which is too few for this test to say much", planted)
	}
}

// The page lists every attribute that is read, and the Collector's settings on it keep
// each of them. One that is missing there would be cut before it reaches the file.
func TestLogAttributes_AreOnThePage(t *testing.T) {
	raw, err := os.ReadFile("../../docs/connectors/opentelemetry.md")
	if err != nil {
		t.Fatal(err)
	}
	page := strings.ReplaceAll(string(raw), "\r\n", "\n")
	_, rest, _ := strings.Cut(page, "### Log records of coding agents\n")
	table, _, _ := strings.Cut(rest, "\n### ")
	var kept []string
	for line := range strings.Lines(page) {
		if strings.Contains(line, "- keep_keys(") {
			kept = append(kept, line)
		}
	}
	check := func(where, name string) {
		if !strings.Contains(where, "`"+name+"`") {
			t.Errorf("the page does not say that %s is read", name)
		}
		if !strings.Contains(strings.Join(kept, ""), `"`+name+`"`) {
			t.Errorf("the settings on the page leave out %s", name)
		}
	}
	for name := range logAttributes {
		check(table, name)
	}
	for _, name := range traces.ResourceAttributes() {
		check(page, name) // the table sends to the one of traces for these
	}
	// What says that an address is not the person's own has to stay on the resource.
	for _, line := range kept {
		if strings.Contains(line, "resource.attributes") && (!strings.Contains(line, `"`+logEmail+`"`) || !strings.Contains(line, `"service.name"`)) {
			t.Errorf("the settings on the page take what tells a company's own agent off the resource: %s", line)
		}
	}
}
