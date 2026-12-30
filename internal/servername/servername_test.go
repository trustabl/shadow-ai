package servername

import (
	"slices"
	"strings"
	"testing"
)

func TestWithout(t *testing.T) {
	for _, tc := range []struct {
		name              string
		seen, given, want []string
	}{
		{"the same server", []string{"Team_notes_v2", "orders"}, []string{"Team-notes.v2"}, []string{"orders"}},
		{"with a slash and a colon", []string{"my_odd_srv"}, []string{"my/odd:srv"}, nil},
		{"with a mark at the end", []string{"Jira__staging_"}, []string{"Jira-staging"}, nil},
		{"with letters of another script", []string{"_____v2"}, []string{"v2"}, nil},
		{"the same name", []string{"orders"}, []string{"orders"}, []string{"orders"}},
		{"an underscore stays one", []string{"orders-db"}, []string{"orders_db"}, []string{"orders-db"}},
		{"another case", []string{"team_notes"}, []string{"Team-notes"}, []string{"team_notes"}},
		{"two that people named", []string{"a_b"}, []string{"a_b", "a.b"}, nil},
		{"two in the traces", []string{"a-b", "a_b"}, []string{"a-b"}, []string{"a-b", "a_b"}},
		{"two in the traces, one of them in another form", []string{"a-b", "a_b"}, []string{"a-b", "a.b"}, []string{"a-b"}},
		{"nothing else names one", []string{"Team_notes_v2"}, nil, []string{"Team_notes_v2"}},
	} {
		if got := Without(tc.seen, tc.given); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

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
		"____":                                "",
		"_____v2":                             "_____v2",
		"https://mcp.corp.test/sse?key=value": "mcp.corp.test",
		"https://dana:pass@MCP.corp.test:8443/v1/abc": "mcp.corp.test",
		"https://pa/ss@mcp.corp.test/v1":              "",
		"10.0.0.5:8080":                               "10.0.0.5:8080",
		"::1":                                         "",
		"[::1]":                                       "",
		"[::1]:8080":                                  "",
		"::ffff:10.0.0.5":                             "",
		"http://[::1]:3000/mcp":                       "",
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
