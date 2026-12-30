package signatures

import (
	"strings"
	"testing"
)

func TestMatchTracer(t *testing.T) {
	b, _ := loadData(t)
	for _, tt := range []struct{ scope, service, product string }{
		{"com.anthropic.claude_code.tracing", "claude-code", "claude"},
		{"com.anthropic.claude_code.tracing", "claude-code-desktop", "claude"},
		{"gemini-cli", "gemini-cli", "gemini-cli"},
		{"qwen-code", "qwen-code", "qwen-code"},
		{"copilot-chat", "copilot-chat", "github-copilot"},
		{"github.copilot", "github-copilot", "github-copilot"},
		{"goose", "goose", "goose"},
		// Agents that a company built with the program's SDK, or named itself.
		{"com.anthropic.claude_code.tracing", "support-triage-agent", ""},
		{"github.copilot", "support-bot", ""},
		{"com.anthropic.claude_code.tracing", "", ""},
		// Other programs, and names that only look alike.
		{"openinference.instrumentation.langchain", "gemini-cli", ""},
		{"", "gemini-cli", ""},
		{"gemini-cli", "Gemini-CLI", ""},
		{"gemini-cli.extra", "gemini-cli", ""},
		{"", "", ""},
	} {
		got := ""
		if p, ok := b.MatchTracer(tt.scope, tt.service); ok {
			got = p.ID
		}
		if got != tt.product {
			t.Errorf("MatchTracer(%q, %q) = %q, want %q", tt.scope, tt.service, got, tt.product)
		}
	}
	if _, ok := (*Bundle)(nil).MatchTracer("goose", "goose"); ok {
		t.Error("no bundle matches a program")
	}
}

func TestMatchService(t *testing.T) {
	b, _ := loadData(t)
	for service, product := range map[string]string{
		"claude-code-desktop": "claude", "copilot-chat": "github-copilot", "github-copilot": "github-copilot", "goose": "goose",
		"support-bot": "", "Goose": "", "": "",
	} {
		got := ""
		if p, ok := b.MatchService(service); ok {
			got = p.ID
		}
		if got != product {
			t.Errorf("MatchService(%q) = %q, want %q", service, got, product)
		}
	}
	if _, ok := (*Bundle)(nil).MatchService("goose"); ok {
		t.Error("no bundle matches a service")
	}
}

func TestOwnService(t *testing.T) {
	b, _ := loadData(t)
	for _, tt := range []struct {
		client, service string
		own             bool
	}{
		{"claude", "claude-code", true},
		{"claude", "claude-code-desktop", true},
		{"claude", "support-bot", false},
		{"claude", "gemini-cli", false},
		{"claude", "Claude-Code", false},
		{"claude", "", false},
		{"gemini-cli", "gemini-cli", true},
		// It names its service after the program that started it, and no list has those.
		{"codex", "codex_exec", true},
	} {
		p, ok := b.ProductByID(tt.client)
		if !ok {
			t.Fatalf("no product %s", tt.client)
		}
		if own := b.OwnService(p, tt.service); own != tt.own {
			t.Errorf("%s with the service %q: %v, want %v", tt.client, tt.service, own, tt.own)
		}
	}
	if !(*Bundle)(nil).OwnService(nil, "support-bot") {
		t.Error("with no bundle, nothing is known of a service")
	}
}

func TestParse_Tracers(t *testing.T) {
	entry := func(extra map[string]any) map[string]any {
		return with(map[string]any{"client": "claude", "scope": "com.acme", "services": []any{"acme-cli"}, "sources": src()}, extra)
	}
	parse := func(entries ...any) error {
		m := minimal()
		m["products"] = append(m["products"].([]any), product("acme-agent", nil))
		m["tracers"] = entries
		_, err := Parse(marshal(t, m))
		return err
	}
	if err := parse(entry(nil), entry(map[string]any{"scope": "com.acme.two"})); err != nil {
		t.Fatalf("two tracers of one client are refused: %v", err)
	}
	for _, tt := range []struct {
		name    string
		entries []any
		want    string
	}{
		{"a client that is no product", []any{entry(map[string]any{"client": "nobody"})}, "tracers[0].client"},
		{"a tracer twice", []any{entry(nil), entry(map[string]any{"services": []any{"other"}})}, "tracers[1].scope"},
		{"no tracer", []any{entry(map[string]any{"scope": nil})}, "tracers[0]"},
		{"a tracer with a space", []any{entry(map[string]any{"scope": "acme agent"})}, "tracers[0]"},
		{"no service", []any{entry(map[string]any{"services": []any{}})}, "tracers[0].services"},
		{"a service with no name", []any{entry(map[string]any{"services": []any{"acme-cli", ""}})}, "tracers[0]"},
		{"a service of two clients", []any{entry(nil), entry(map[string]any{"client": "acme-agent", "scope": "com.acme.two"})}, "tracers[1].services"},
		{"no source", []any{entry(map[string]any{"sources": []any{}})}, "tracers[0].sources"},
		{"an unknown key", []any{entry(map[string]any{"service": "x"})}, "tracers[0]"},
	} {
		if err := parse(tt.entries...); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error %v, want one that names %s", tt.name, err, tt.want)
		}
	}
}
