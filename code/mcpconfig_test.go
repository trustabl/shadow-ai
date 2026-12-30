package code

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestMCPServerNames(t *testing.T) {
	cases := []struct {
		name, data, format, key string
		want                    []string
		read                    bool
	}{
		{"json", `{"mcpServers":{"github":{"command":"PLANTED npx x"},"db":{}}}`, "json", "mcpServers", []string{"db", "github"}, true},
		{"jsonc", "{\"servers\": {\"a\": {}, // note\n \"b\": {},}, /* c */}", "jsonc", "servers", []string{"a", "b"}, true},
		{"toml", "[mcp_servers.docs]\ncommand = \"x\"\n[mcp_servers.\"my srv\"]\n[mcp_servers.docs.env]\n", "toml", "mcp_servers.*", []string{"docs", "my srv"}, true},
		{"yaml", "name: x\n", "yaml", "mcpServers", nil, false},
		{"broken", `{"mcpServers": {`, "json", "mcpServers", nil, false},
	}
	for _, c := range cases {
		got, read := mcpServerNames([]byte(c.data), c.format, c.key)
		if !reflect.DeepEqual(got, c.want) || read != c.read {
			t.Errorf("%s: got %v %v, want %v %v", c.name, got, read, c.want, c.read)
		}
		if strings.Contains(strings.Join(got, ","), "PLANTED") {
			t.Errorf("%s: leaked a value", c.name)
		}
	}
}

// The places some clients use hold more than servers, or write them in another
// shape: a type tells a server from the rest, a key has a dot in its name, and
// a list of tables gives each server its name.
func TestMCPServerNames_OtherShapes(t *testing.T) {
	localRemote := []string{"local", "remote"}
	older := `{"mcp":{"files":{"type":"local","command":["PLANTED"]},"docs":{"type":"remote","url":"PLANTED"}}}`
	newer := `{"mcp":{"timeout":{"catalog":1},"servers":{"files":{"type":"local","command":["PLANTED"]}}}}`
	list := "[[mcp_servers]] # one\nname = \"files\"\ncommand = \"PLANTED\"\nenv = { name = \"PLANTED\" }\n[mcp_servers.auth]\nname = \"PLANTED\"\n" +
		"[[ mcp_servers ]]\ntransport = \"http\"\nname='my docs' # PLANTED\n[[models]]\nname = \"PLANTED\"\n"
	cases := []struct {
		name, data, format, key string
		types, want             []string
		read                    bool
	}{
		{"older place", older, "jsonc", "mcp", localRemote, []string{"docs", "files"}, true},
		{"older place, newer key", older, "jsonc", "mcp.servers", localRemote, nil, true},
		{"newer place", newer, "jsonc", "mcp.servers", localRemote, []string{"files"}, true},
		{"newer place, older key", newer, "jsonc", "mcp", localRemote, nil, true},
		{"a server named servers", `{"mcp":{"servers":{"type":"local","environment":{"PLANTED":"x"}}}}`, "jsonc", "mcp.servers", localRemote, nil, true},
		{"dot in the key", `{"amp.mcpServers":{"files":{}},"amp.tools":["PLANTED"]}`, "jsonc", "amp.mcpServers", nil, []string{"files"}, true},
		{"list of tables", list, "toml", "mcp_servers", nil, []string{"files", "my docs"}, true},
		{"empty list", "mcp_servers = [ ] # none\n[[models]]\nname = \"PLANTED\"\n", "toml", "mcp_servers", nil, nil, true},
		{"list on one line", "mcp_servers = [{ name = \"files\" }]\n", "toml", "mcp_servers", nil, nil, false},
		{"no list", "model = \"x\"\n", "toml", "mcp_servers", nil, nil, true},
	}
	for _, c := range cases {
		got, read := mcpServerNames([]byte(c.data), c.format, c.key, c.types...)
		if !reflect.DeepEqual(got, c.want) || read != c.read {
			t.Errorf("%s: got %v %v, want %v %v", c.name, got, read, c.want, c.read)
		}
	}
}

func TestMCPServerNames_CapAndLabels(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"mcpServers":{"bad\nname":{}`)
	for i := 0; i < 70; i++ {
		fmt.Fprintf(&sb, `,"srv%02d":{}`, i)
	}
	sb.WriteString("}}")
	got, read := mcpServerNames([]byte(sb.String()), "json", "mcpServers")
	if !read || len(got) != 64 {
		t.Fatalf("got %d names, read=%v", len(got), read)
	}
	for _, n := range got {
		if strings.Contains(n, "\n") {
			t.Fatalf("newline kept in %q", n)
		}
	}
}

func TestValidLabel(t *testing.T) {
	if !validLabel("My srv-1 (x)", 64) || validLabel("", 64) || validLabel(" a", 64) || validLabel("a ", 64) ||
		validLabel("a\tb", 64) || validLabel(strings.Repeat("a", 65), 64) || validLabel("a;b", 64) {
		t.Fatal("validLabel misjudged")
	}
}
