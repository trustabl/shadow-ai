package onepassword

import (
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/signatures"
)

func testMatcher(t *testing.T) *matcher {
	t.Helper()
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	return newMatcher(b)
}

// An app is matched by its whole name, and by the tool and the way it was used
// through. What no name stands for keeps 1Password's own name for it, with less
// confidence.
func TestMatch_Installed(t *testing.T) {
	m := testMatcher(t)
	for _, tc := range []struct {
		app, surface, way string

		signature, name, agentType string
		confidence                 int
	}{
		{"Claude", "Claude Code", byCommand, "claude", "Claude Code", typeCoding, 85},
		{"Claude", "CLI", "", "claude", "Claude Code", typeCoding, 85},
		{"Claude", "claude", byCommand, "claude", "Claude Code", typeCoding, 85},
		{"Claude", "Claude Desktop", byDesktop, "claude-desktop", "Claude desktop app", typePersonal, 80},
		{"Claude", "Desktop app", "", "claude-desktop", "Claude desktop app", typePersonal, 80},
		{"Claude", "Visual Studio Code", byEditor, "claude", "Claude Code", typeCoding, 85},
		// The editor an app was used in is not the app.
		{"Claude", "Cursor", byEditor, "claude", "Claude Code", typeCoding, 85},
		{"Claude Code", "Terminal", byCommand, "claude", "Claude Code", typeCoding, 85},
		{"Anthropic Claude Code", "", "", "claude", "Claude Code", typeCoding, 85},
		{"ChatGPT", "Codex CLI", byCommand, "codex", "Codex", typeCoding, 85},
		{"ChatGPT desktop app", "", byDesktop, "chatgpt-desktop", "ChatGPT desktop app", typePersonal, 80},
		{"OpenAI Codex", "Visual Studio Code", byEditor, "codex", "Codex", typeCoding, 85},
		{"Cursor", "Cursor", byDesktop, "cursor", "Cursor", typeCoding, 85},
		{"Cursor", "Desktop app", "", "cursor", "Cursor", typeCoding, 85},
		{"Cursor", "CLI", "", "cursor-agent", "Cursor Agent", typeCoding, 85},
		{"Gemini", "gemini", byCommand, "gemini-cli", "Gemini CLI", typeCoding, 85},
		{"Gemini", "Gemini", byDesktop, "gemini-desktop", "Gemini desktop app", typePersonal, 80},
		{"Perplexity", "Perplexity", byDesktop, "perplexity-desktop", "Perplexity desktop app", typePersonal, 80},
		{"GitHub Copilot", "Visual Studio Code", byEditor, "github-copilot", "GitHub Copilot", typeCoding, 85},
		{"OpenClaw", "", "", "openclaw", "OpenClaw", typePersonal, 85},
		{"Goose", "goose", byCommand, "goose", "Goose", typeCoding, 85},
		{"Goose", "Cursor", byEditor, "goose", "Goose", typeCoding, 85},
		{"Kiro", "", byEditor, "kiro", "Kiro", typeCoding, 85},
		{"Devin", "", byCommand, "devin-cli", "Devin CLI", typeCoding, 85},

		// Its vendor has two coding agents, and its name says which one it is.
		{"Amazon Q Developer", "Visual Studio Code", byEditor, "amazon-q", "Amazon Q", typeCoding, 85},

		// A coding agent that a person signs in to is not another one of its vendor.
		{"Roomote", "CLI", "", "", "Roomote", typeCoding, 85},
		{"Devin", "", byEditor, "", "Devin", typeCoding, 85},
		// Nor is an agent that is a desktop app itself, and has none beside it.
		{"Claude Duet", "", byCommand, "", "Claude Duet", typeCoding, 85},
		{"WorkBuddy", "Visual Studio Code", byEditor, "", "WorkBuddy", typeCoding, 85},
		{"WorkBuddy", "", byDesktop, "workbuddy", "WorkBuddy", typePersonal, 80},

		// Nothing says how the agent was used, so it is only the agent.
		{"Claude", "Something new", "unknown", "", "Claude", typePersonal, 85},
		// Only 1Password lists these.
		{"Pieces", "pieces", byCommand, "", "Pieces", typeCoding, 60},
		{"Pieces", "Cursor", byEditor, "", "Pieces", typeCoding, 60},
		{"Granola", "Granola", byDesktop, "", "Granola", typePersonal, 60},
		// An app no name stands for is not the tool it was used in, also when the
		// signatures name no vendor of that tool.
		{"Granola", "oh-my-pi", byCommand, "", "Granola", typeCoding, 60},
		// A name that only holds a product's name is not that product.
		{"Copilot", "Visual Studio Code", byEditor, "", "Copilot", typeCoding, 60},
		{"Claude Monet Studio", "", byDesktop, "", "Claude Monet Studio", typePersonal, 60},
		{"", "", "", "", "", typePersonal, 60},
	} {
		got := m.installed(tc.app, tc.surface, tc.way)
		if got.signature != tc.signature || got.name != tc.name || got.agentType != tc.agentType || got.confidence != tc.confidence {
			t.Errorf("%q through %q (%s): %+v, want %s %q %s at %d", tc.app, tc.surface, tc.way, got, tc.signature, tc.name, tc.agentType, tc.confidence)
		}
		if personal := got.agentType == typePersonal && got.signature != "openclaw"; (got.layer == personalLayer) != personal {
			t.Errorf("%q through %q: layer %d for %s", tc.app, tc.surface, got.layer, got.agentType)
		}
	}
}

// A website is never a tool on a machine, even when the app is one.
func TestMatch_Visited(t *testing.T) {
	m := testMatcher(t)
	for app, want := range map[string]target{
		"Claude":          {name: "Claude", agentType: typePersonal, layer: 4, confidence: 85},
		"OpenAI ChatGPT":  {name: "ChatGPT", agentType: typePersonal, layer: 4, confidence: 85},
		"Muse":            {name: "Muse", agentType: typePersonal, layer: 4, confidence: 85},
		"Tabnine":         {name: "Tabnine", agentType: typePersonal, layer: 4, confidence: 60},
		"OpenAI Platform": {name: "OpenAI Platform", agentType: typePersonal, layer: 4, confidence: 60},
	} {
		if got := m.visited(app); got != want {
			t.Errorf("%s: %+v, want %+v", app, got, want)
		}
	}
}

// A vendor with several agents for the command line or an editor gives no hint
// of which one was used.
func TestMatch_VendorWithSeveralAgents(t *testing.T) {
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	more := *b
	more.Products = append(append([]signatures.Product{}, b.Products...),
		signatures.Product{ID: "second", Name: "Second", Vendor: "Anthropic", Kind: "agent", AgentType: typeCoding, Layer: 2, Confidence: 90},
		signatures.Product{ID: "third", Name: "Third", Vendor: "Anthropic", Kind: "agent", AgentType: typeCoding, Layer: 2, Confidence: 90})
	if got := newMatcher(&more).installed("Claude", "zsh", byCommand); got.signature != "" || got.name != "Claude" || got.agentType != typeCoding {
		t.Errorf("%+v, want Claude itself", got)
	}
}

func TestWayOf(t *testing.T) {
	for text, want := range map[string]string{
		"CLI": byCommand, "its CLI": byCommand, "Terminal": byCommand,
		"Desktop app": byDesktop, "desktop_app": byDesktop,
		"IDE extension": byEditor, "ide_extension": byEditor, "VS Code extension": byEditor,
		"Browser": byBrowser, "Web app": byBrowser, "Google Chrome": byBrowser, "Chrome extension": byBrowser,
		"iOS app": "", "Claude Code": "", "": "",
	} {
		if got := wayOf(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestServerToken(t *testing.T) {
	for name, want := range map[string]string{
		"github":                              "github",
		"acme/tickets":                        "acme/tickets",
		"@acme/files":                         "acme/files",
		"mcp.corp.test:8443":                  "mcp.corp.test:8443",
		" Google Drive ":                      "Google-Drive",
		"Sam’s notes":                         "Sam-s-notes",
		"Jira (staging)":                      "Jira-staging",
		"チケット":                                "",
		"--":                                  "",
		"https://mcp.corp.test/sse?key=value": "mcp.corp.test",
		"https://dana:pass@MCP.corp.test:8443/v1/abc": "mcp.corp.test",
		"https://pa/ss@mcp.corp.test/v1":              "",
		"file://files.corp.test/dana/server.js":       "",
		"/Users/dana/server.js":                       "",
		"C:/Users/dana/server.js":                     "",
		`C:\Users\dana\server.js`:                     "",
		"~/server.js":                                 "",
		"./dana/server.js":                            "",
		"node /home/dana/server.js":                   "",
		"files:/home/dana":                            "",
		"Users/dana/server.js":                        "",
		"mnt/c/users/dana/server.js":                  "",
		"dana/projects/server.py":                     "",
		"acme/next.js":                                "acme/next.js",
		"acme/tools/files":                            "acme/tools/files",
		"home-assistant":                              "home-assistant",
		"io.github.acme/files":                        "io.github.acme/files",
		"docs; echo done":                             "",
		"sk" + "-ant-" + strings.Repeat("a1", 20):     "",
	} {
		if got := serverToken(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
