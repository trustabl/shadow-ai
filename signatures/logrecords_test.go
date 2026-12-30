package signatures

import (
	"strings"
	"testing"
)

func TestMatchLogRecord(t *testing.T) {
	b, _ := loadData(t)
	for _, tt := range []struct{ scope, event, product, reader, name string }{
		{"com.anthropic.claude_code.events", "tool_decision", "claude", "claude", "tool_decision"},
		{"com.anthropic.claude_code", "user_prompt", "claude", "claude", "user_prompt"},
		{"codex_otel", "codex.conversation_starts", "codex", "codex", "conversation_starts"},
		{"", "codex.user_prompt", "codex", "codex", "user_prompt"},
		{"gemini-cli", "gemini_cli.config", "gemini-cli", "gemini", "config"},
		{"gemini-cli", "gemini_cli.plan.approval_mode_switch", "gemini-cli", "gemini", "plan.approval_mode_switch"},
		{"", "gemini_cli.config", "gemini-cli", "gemini", "config"},
		// It also writes events with the names of OpenTelemetry's own conventions.
		{"gemini-cli", "gen_ai.client.inference.operation.details", "gemini-cli", "gemini", "gen_ai.client.inference.operation.details"},
		{"qwen-code", "qwen-code.config", "qwen-code", "gemini", "config"},
		{"", "qwen-code.config", "qwen-code", "gemini", "config"},
		{"qwen-code", "session.start", "qwen-code", "gemini", "session.start"},
		// Other programs, and names that only look alike.
		{scope: "com.acme.app", event: "tool_decision"},
		{event: "codex"},
		{event: "codexplus.config"},
		{scope: "codex.conversation_starts"},
		{event: "com.anthropic.claude_code"},
		{},
	} {
		m, ok := b.MatchLogRecord(tt.scope, tt.event)
		got := ""
		if ok {
			got = m.Product.ID
		}
		if got != tt.product || m.Reader != tt.reader || m.Event != tt.name {
			t.Errorf("MatchLogRecord(%q, %q) = %q, %q, %q, want %q, %q, %q", tt.scope, tt.event,
				got, m.Reader, m.Event, tt.product, tt.reader, tt.name)
		}
	}
	if _, ok := (*Bundle)(nil).MatchLogRecord("com.anthropic.claude_code", "x"); ok {
		t.Error("no bundle matches a program")
	}
}

func TestSpanService(t *testing.T) {
	b, _ := loadData(t)
	for id, want := range map[string]string{"gemini-cli": "gemini-cli", "qwen-code": "qwen-code", "claude": "", "codex": "", "cursor": ""} {
		p, ok := b.ProductByID(id)
		if got := b.SpanService(p); !ok || got != want {
			t.Errorf("the spans of %s come from the service %q, want %q", id, got, want)
		}
	}
	if p, _ := b.ProductByID("gemini-cli"); (*Bundle)(nil).SpanService(p) != "" {
		t.Error("no bundle knows a service")
	}
}

func TestParse_LogRecords(t *testing.T) {
	entry := func(client string, extra map[string]any) map[string]any {
		return with(map[string]any{"client": client, "reader": "codex", "event": "acme.", "sources": src()}, extra)
	}
	parse := func(entries ...any) error {
		m := minimal()
		m["products"] = append(m["products"].([]any), product("other", nil))
		m["log_records"] = entries
		_, err := Parse(marshal(t, m))
		return err
	}
	if err := parse(entry("claude", nil), entry("other", map[string]any{"event": nil, "scope": "acme."})); err != nil {
		t.Fatalf("good entries are refused: %v", err)
	}
	if err := parse(entry("claude", map[string]any{"scope": "com.acme"})); err != nil {
		t.Fatalf("an entry with both signs is refused: %v", err)
	}
	if err := parse(entry("claude", map[string]any{"service": "acme-agent"})); err != nil {
		t.Fatalf("an entry with a service is refused: %v", err)
	}
	for _, tt := range []struct {
		name    string
		entries []any
		want    string
	}{
		{"a client that is no product", []any{entry("nobody", nil)}, "log_records[0].client"},
		{"a client twice", []any{entry("claude", nil), entry("claude", map[string]any{"event": "other."})}, "log_records[1].client"},
		{"no reader", []any{entry("claude", map[string]any{"reader": nil})}, "log_records[0].reader"},
		{"a reader nobody wrote", []any{entry("claude", map[string]any{"reader": "copilot"})}, "log_records[0].reader"},
		{"no sign", []any{entry("claude", map[string]any{"event": nil})}, "log_records[0]"},
		{"a short sign", []any{entry("claude", map[string]any{"event": "a.b"})}, "log_records[0]"},
		{"a sign with a space", []any{entry("claude", map[string]any{"scope": "acme agent"})}, "log_records[0]"},
		{"a service with a space", []any{entry("claude", map[string]any{"service": "acme agent"})}, "log_records[0].service"},
		{"a service twice", []any{entry("claude", map[string]any{"service": "acme-agent"}), entry("other", map[string]any{"event": "other.", "service": "acme-agent"})}, "log_records[1].service"},
		{"no source", []any{entry("claude", map[string]any{"sources": []any{}})}, "log_records[0].sources"},
		{"an unknown key", []any{entry("claude", map[string]any{"logger": "x"})}, "log_records[0]"},
		{"one that begins with another's", []any{entry("claude", nil), entry("other", map[string]any{"event": "acme.agent."})}, "log_records[1]"},
		{"one that another's begins with", []any{entry("claude", map[string]any{"event": "acme.agent."}), entry("other", nil)}, "log_records[1]"},
		{"the same logger twice", []any{entry("claude", map[string]any{"scope": "com.acme"}), entry("other", map[string]any{"event": nil, "scope": "com.acme"})}, "log_records[1]"},
	} {
		if err := parse(tt.entries...); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error %v, want one that names %s", tt.name, err, tt.want)
		}
	}
}
