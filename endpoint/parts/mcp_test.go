package parts

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
	"github.com/trustabl/shadow-ai/endpoint/internal/tomlish"
	"github.com/trustabl/shadow-ai/endpoint/internal/yamlish"
)

func TestMCPServers(t *testing.T) {
	doc, err := jsonc.Decode([]byte(`{"mcpServers":{"a":{"command":"npx","args":["pkg-a"]}},
	  "projects":{"/p/one":{"mcpServers":{"b":{"url":"https://B.Corp.test/x"}}},"/p/two":{"other":1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := MCPServers(doc, "mcpServers"); len(got) != 1 || got[0].Name != "a" || got[0].Package != "pkg-a" {
		t.Fatalf("%+v", got)
	}
	if got, _ := MCPServers(doc, "projects.*.mcpServers"); len(got) != 1 || got[0].Name != "b" || got[0].Host != "b.corp.test" {
		t.Fatalf("%+v", got)
	}
	toml, err := tomlish.Parse([]byte("[mcp_servers.docs]\ncommand = \"uvx\"\nargs = [\"mcp-docs\"]\n[mcp_servers.web]\nurl = \"https://web.corp.test/mcp\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := MCPServers(toml, "mcp_servers.*")
	if len(got) != 2 || got[0].Name != "docs" || got[0].Package != "mcp-docs" || got[1].Host != "web.corp.test" {
		t.Fatalf("%+v", got)
	}
	cont, _ := jsonc.Decode([]byte(`{"mcpServers":[{"name":"c","command":"docker","args":["run","img/x"]},{"command":"x"}]}`))
	if got, _ := MCPServers(cont, "mcpServers"); len(got) != 1 || got[0].Name != "c" || got[0].Package != "img/x" {
		t.Fatalf("%+v", got)
	}
	vs, _ := jsonc.Decode([]byte(`{"servers":{"v":{"command":"pipx","args":["run","mcp-server-git"]}}}`))
	if got, _ := MCPServers(vs, "servers"); len(got) != 1 || got[0].Package != "mcp-server-git" {
		t.Fatalf("%+v", got)
	}
	if got, _ := MCPServers(doc, "nope.*"); got != nil {
		t.Fatalf("%+v", got)
	}
}

// The server file of a plugin may leave out the key around the servers.
func TestPluginServers(t *testing.T) {
	const db = `"db":{"command":"npx","args":["db-mcp"]}`
	for _, c := range []struct {
		doc   string
		names []string
		whole bool
	}{
		{`{"mcpServers":{` + db + `}}`, []string{"db"}, true},
		{`{` + db + `,"wiki":{"type":"http","url":"https://wiki.acme.test/mcp"}}`, []string{"db", "wiki"}, true},
		{`{"$schema":"https://acme.test/s.json","$comment":"ours",` + db + `}`, []string{"db"}, true},
		{`{` + db + `,"odd":"npx odd"}`, []string{"db"}, false},
		{`{"mcpServers":{},` + db + `}`, nil, true},
		{`{"servers":{` + db + `}}`, nil, false},
		{`{}`, nil, true},
		{`[]`, nil, false},
	} {
		doc, err := jsonc.Decode([]byte(c.doc))
		if err != nil {
			t.Fatal(err)
		}
		servers, whole := PluginServers(doc, "mcpServers")
		var names []string
		for _, s := range servers {
			names = append(names, s.Name)
		}
		if !reflect.DeepEqual(names, c.names) || whole != c.whole {
			t.Errorf("%s: %v, whole %v", c.doc, names, whole)
		}
	}
}

// Some clients write a server in a shape of their own: the command and its
// arguments as one list, "cmd" and "uri", a list of tables, or a key that has a
// dot in its name. Some keep other things in the same place, and there the type
// tells a server from them.
func TestMCPServers_OtherShapes(t *testing.T) {
	const (
		oneList = `{"files":{"type":"local","command":["npx","-y","@acme/files@1.2","PLANTED"],"environment":{"TOKEN":"PLANTED"}},
		  "docs":{"type":"remote","url":"https://MCP.corp.test/PLANTED?key=PLANTED","headers":{"Authorization":"PLANTED"}}}`
		cmdAndURI = `
extensions:
  developer:
    type: builtin
    name: developer
    enabled: true
  files:
    type: stdio
    name: PLANTED
    cmd: uvx
    args:
    - mcp-server-files
    - PLANTED
    envs:
      TOKEN: PLANTED
  docs:
    type: streamable_http
    uri: "https://mcp.corp.test/PLANTED?key=PLANTED"
    headers: {Authorization: PLANTED}
`
		tables = `
[[mcp_servers]]
name = "files"
transport = "stdio"
command = ["npx", "@acme/files", "PLANTED"]
env = { "TOKEN" = "PLANTED" }

[[mcp_servers]]
name = "docs"
transport = "http"
url = "https://mcp.corp.test/PLANTED"
headers = { "Authorization" = "PLANTED" }
`
		dotted = `{"amp.mcpServers":{"files":{"command":"npx","args":["@acme/files","PLANTED"]}},
		  "amp.tools.disable":["PLANTED"],"amp":{"mcpServers":{"docs":{"url":"https://mcp.corp.test/PLANTED"}}}}`
	)
	docs := MCPServer{Name: "docs", Host: "mcp.corp.test"}
	files := MCPServer{Name: "files", Launcher: "npx", Package: "@acme/files"}
	localRemote := []string{"local", "remote"}
	cases := []struct {
		name, format, text, key string
		types                   []string
		want                    []MCPServer
	}{
		{"one list", "jsonc", `{"mcp":{"servers":` + oneList + `}}`, "mcp.servers", localRemote, []MCPServer{docs, files}},
		{"one list, older place", "jsonc", `{"mcp":` + oneList + `}`, "mcp", localRemote, []MCPServer{docs, files}},
		{"newer place read as the older", "jsonc", `{"mcp":{"timeout":{"catalog":1},"servers":` + oneList + `}}`, "mcp", localRemote, nil},
		{"older place read as the newer", "jsonc", `{"mcp":{"servers":{"type":"local","command":["x"],"environment":{"A":"PLANTED"}}}}`, "mcp.servers", localRemote, nil},
		{"cmd and uri", "yaml", cmdAndURI, "extensions", []string{"stdio", "sse", "streamable_http"},
			[]MCPServer{docs, {Name: "files", Launcher: "uvx", Package: "mcp-server-files"}}},
		{"list of tables", "toml", tables, "mcp_servers", nil, []MCPServer{files, docs}},
		{"list in brackets", "toml", "mcp_servers = [\n  { name = \"files\", command = \"npx\", args = [\"@acme/files\", \"PLANTED\"] },\n" +
			"  { name = \"docs\", url = \"https://mcp.corp.test/PLANTED\" },\n]\n", "mcp_servers", nil, []MCPServer{files, docs}},
		{"dot in the key", "jsonc", dotted, "amp.mcpServers", nil, []MCPServer{docs, files}},
	}
	for _, c := range cases {
		var doc any
		var err error
		switch c.format {
		case "jsonc":
			doc, err = jsonc.Decode([]byte(c.text))
		case "yaml":
			doc, err = yamlish.Parse([]byte(c.text))
		case "toml":
			doc, err = tomlish.Parse([]byte(c.text))
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, _ := MCPServers(doc, c.key, c.types...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Something in another form is no server, and there can be one behind it.
func TestMCPServers_Whole(t *testing.T) {
	for _, c := range []struct {
		name, format, text, key string
		types                   []string
		want                    int
		whole                   bool
	}{
		{"all of them", "json", "\ufeff" + `{"mcpServers":{"a":{},"b":{}}}`, "mcpServers", nil, 2, true},
		{"none", "json", `{"mcpServers":{}}`, "mcpServers", nil, 0, true},
		{"no such key", "json", `{"other":1}`, "mcpServers", nil, 0, true},
		{"nothing in the file", "json", "\n", "mcpServers", nil, 0, true},
		{"nothing at the key", "yaml", "mcpServers:\n", "mcpServers", nil, 0, true},
		{"a null at the key", "yaml", "mcpServers: ~\n", "mcpServers", nil, 0, true},
		{"a null before the key", "yaml", "mcp: null\n", "mcp.servers", nil, 0, true},
		{"a text", "json", `{"mcpServers":"a"}`, "mcpServers", nil, 0, false},
		{"a text before the key", "jsonc", `{"mcp":"a"}`, "mcp.servers", nil, 0, false},
		{"a text for one", "json", `{"mcpServers":{"a":{},"b":"c"}}`, "mcpServers", nil, 1, false},
		{"one with no name", "yaml", "mcpServers:\n  - name: a\n  - url: b\n", "mcpServers", nil, 1, false},
		{"a list for tables", "toml", "[[mcp_servers]]\nname = \"a\"\n", "mcp_servers.*", nil, 0, false},
		{"other things of another type", "jsonc", `{"mcp":{"timeout":5,"a":{"type":"local"}}}`, "mcp", []string{"local"}, 1, true},
	} {
		doc, err := DecodeMCP([]byte(c.text), c.format)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, whole := MCPServers(doc, c.key, c.types...); len(got) != c.want || whole != c.whole {
			t.Errorf("%s: %+v, whole %v", c.name, got, whole)
		}
	}
}

func TestServerFrom(t *testing.T) {
	args := func(a ...string) map[string]any {
		l := make([]any, len(a))
		for i, s := range a {
			l[i] = s
		}
		return l2(l)
	}
	cases := []struct {
		decl     map[string]any
		launcher string
		pkg      string
	}{
		{map[string]any{"command": "npx", "args": args("-y", "@modelcontextprotocol/server-github@1.0")["args"]}, "npx", "@modelcontextprotocol/server-github"},
		{map[string]any{"command": "C:\\bin\\UVX.exe", "args": args("--from", "mcp-server-fetch==1.2", "x")["args"]}, "uvx", "mcp-server-fetch"},
		{map[string]any{"command": "pipx", "args": args("run", "mcp-server-git")["args"]}, "pipx", "mcp-server-git"},
		{map[string]any{"command": "docker", "args": args("run", "-i", "--rm", "-e", "TOKEN", "ghcr.io/acme/mcp:1.2")["args"]}, "docker", "ghcr.io/acme/mcp:1.2"},
		{map[string]any{"command": "npx.cmd", "args": args("-p", "other", "real-pkg")["args"]}, "npx", "real-pkg"},
		{map[string]any{"command": "node", "args": args("server.js")["args"]}, "node", ""},
		{map[string]any{"command": "npx", "args": args("-y", "bad pkg!")["args"]}, "npx", ""},
		{map[string]any{"command": args("npx", "-y")["args"], "args": args("@acme/files")["args"]}, "npx", "@acme/files"},
		{map[string]any{"command": args()["args"], "args": args("@acme/files")["args"]}, "", ""},
		{map[string]any{"command": args("")["args"]}, "", ""},
		{map[string]any{"cmd": "uvx", "args": args("mcp-server-fetch")["args"]}, "uvx", "mcp-server-fetch"},
	}
	for _, c := range cases {
		s := ServerFrom("n", c.decl)
		if s.Launcher != c.launcher || s.Package != c.pkg {
			t.Errorf("%v: %+v", c.decl, s)
		}
	}
	s := ServerFrom("r", map[string]any{"url": "https://mcp.acme.test/sse?key=" + planted})
	if s.Host != "mcp.acme.test" || strings.Contains(fmt.Sprintf("%+v", s), planted) {
		t.Fatalf("%+v", s)
	}
	s = ServerFrom("e", map[string]any{
		"command": "npx", "args": []any{"-y", "pkg", planted},
		"env":     map[string]any{"TOKEN": planted},
		"headers": map[string]any{"Authorization": planted},
	})
	if strings.Contains(fmt.Sprintf("%+v", s), planted) || !reflect.DeepEqual(s, MCPServer{Name: "e", Launcher: "npx", Package: "pkg"}) {
		t.Fatalf("%+v", s)
	}
}

func l2(l []any) map[string]any { return map[string]any{"args": l} }

func FuzzServerFrom(f *testing.F) {
	f.Add("npx", "-y", "@a/b@1", "https://h.test/x")
	f.Add("docker", "run", "-e", "x")
	f.Add("uvx", "--from", "p==1", "")
	f.Fuzz(func(t *testing.T, cmd, a1, a2, url string) {
		s := ServerFrom("n", map[string]any{
			"command": cmd, "args": []any{a1, a2, "--from"}, "url": url,
			"env": map[string]any{"K": planted}, "headers": map[string]any{"H": planted},
		})
		if s.Package != "" && !pkgRe.MatchString(s.Package) {
			t.Fatalf("bad package %q", s.Package)
		}
		if s.Host != "" && !hostRe.MatchString(s.Host) {
			t.Fatalf("bad host %q", s.Host)
		}
		if strings.Contains(fmt.Sprintf("%+v", s), planted) {
			t.Fatal("leak")
		}
		list := ServerFrom("n", map[string]any{"command": []any{cmd, a1, a2, "--from"}, "uri": url})
		if cmd != "" && list != s {
			t.Fatalf("one list reads as %+v, command and args as %+v", list, s)
		}
	})
}
