package servername

import (
	"strings"
	"testing"
)

func TestToken(t *testing.T) {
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
		if got := Token(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}
