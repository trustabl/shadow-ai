package parts

import (
	"reflect"
	"strings"
	"testing"
)

func TestReadInstalledPlugins(t *testing.T) {
	v2 := `{"version":2,"plugins":{"lint@acme":[{"scope":"user","installPath":"/x/y","version":"1.0"}],"solo":[{"scope":"project"}]}}`
	got, err := ReadInstalledPlugins([]byte(v2))
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got[0] != (InstalledPlugin{Name: "lint", Marketplace: "acme", Version: "1.0", Scope: "user", InstallPath: "/x/y"}) {
		t.Fatalf("%+v", got[0])
	}
	if got[1].Name != "solo" || got[1].Marketplace != "" {
		t.Fatalf("%+v", got[1])
	}
	v1 := `{"plugins":{"a@b@acme":{"version":"2","installPath":"p"}}}`
	got, err = ReadInstalledPlugins([]byte(v1))
	if err != nil || len(got) != 1 || got[0].Name != "a@b" || got[0].Marketplace != "acme" || got[0].Version != "2" {
		t.Fatalf("%+v %v", got, err)
	}
}

// TestReadPluginList names a marketplace without what else its address holds,
// and reads a path as each system writes it.
func TestReadPluginList(t *testing.T) {
	for _, c := range []struct{ uri, below, market, path, name string }{
		{"file:///home/dana/p", "github.com/acme/p", "acme/plugins#v2", "/home/dana/p", "acme/plugins"},
		{"file:///home/dana/my%20plugins/p", "", "https://dana:s3cret@GitHub.com/acme/p.git#main", "/home/dana/my plugins/p", "acme/p"},
		{"file:///c%3A/Users/dana/p", "", "https://s3cret@git.corp.test/x/y.git", "c:/Users/dana/p", "git.corp.test"},
		{"file://server/share/p", "", "git@git.corp.test:x/y.git", "", "git.corp.test"},
		{"vscode-remote://box/p", "", "file:///home/dana/work", "", ""},
	} {
		src := `{"version": 1, "installed": [{"pluginUri": "` + c.uri + `", "relativePath": "` + c.below + `", "marketplace": "` + c.market + `", "name": "p"}]}`
		got, err := ReadPluginList([]byte(src))
		if want := (ListedPlugin{Name: "p", Marketplace: c.name, Below: c.below, Path: c.path}); err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("%s: %+v %v", src, got, err)
		}
	}
	got, err := ReadPluginList([]byte(`{"installed": ["x", {"pluginUri": "file:///p"}, {"marketplace": "a/b"}]}`))
	if err != nil || got != nil {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := ReadPluginList([]byte(`{`)); err == nil {
		t.Error("no error for a broken list")
	}
}

func TestReadMarketplaces(t *testing.T) {
	src := `{
	 "gh":{"source":{"source":"github","repo":"acme/tools"}},
	 "git":{"source":{"source":"git","url":"https://Git.Corp.Test/x/y.git"}},
	 "ssh":{"source":{"source":"git","url":"git@git.corp.test:x/y.git"}},
	 "dir":{"source":{"source":"directory","path":"/home/dana/m"}},
	 "bad":{"source":{"source":"github","repo":"no slash"}}}`
	got, err := ReadMarketplaces([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"gh": "acme/tools", "git": "git.corp.test", "ssh": "git.corp.test", "dir": "", "bad": ""}
	for _, m := range got {
		if want[m.Name] != m.Source {
			t.Errorf("%s: %q", m.Name, m.Source)
		}
	}
	if len(got) != 5 {
		t.Fatalf("%d", len(got))
	}
}

func TestReadPluginManifest(t *testing.T) {
	src := `{"name":"lint","version":"1.2","skills":"./skills","agents":["agents/a","../x","/abs"],
	 "hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"c"}]}]},
	 "mcpServers":{"gh":{"command":"npx","args":["-y","acme-mcp@1"]}}}`
	m, err := ReadPluginManifest([]byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "lint" || m.Version != "1.2" || !reflect.DeepEqual(m.Skills, []string{"skills"}) || !reflect.DeepEqual(m.Agents, []string{"agents/a"}) {
		t.Fatalf("%+v", m)
	}
	if len(m.InlineHooks) != 1 || m.Hooks != nil || len(m.InlineMCP) != 1 || m.InlineMCP[0].Package != "acme-mcp" || m.MCP != nil {
		t.Fatalf("%+v", m)
	}
	m, _ = ReadPluginManifest([]byte(`{"hooks":"hooks/h.json","mcpServers":["./m.json"]}`), nil)
	if !reflect.DeepEqual(m.Hooks, []string{"hooks/h.json"}) || !reflect.DeepEqual(m.MCP, []string{"m.json"}) {
		t.Fatalf("%+v", m)
	}
}

// Files and servers can stand in one list, and a field that is there counts
// even when nothing in it can be used.
func TestReadPluginManifest_Fields(t *testing.T) {
	m, err := ReadPluginManifest([]byte(`{"name":"lint","skills":null,"mcpServers":["./m.json",{"gh":{"command":"npx"}},{"mcpServers":{"wiki":{"url":"https://wiki.acme.test/x"}}},7]}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m.MCP, []string{"m.json"}) || len(m.InlineMCP) != 2 || m.InlineMCP[0].Name != "gh" || m.InlineMCP[1].Host != "wiki.acme.test" || !m.MoreMCP {
		t.Errorf("servers: %+v", m)
	}
	if !m.Sets("skills") || !m.Sets("mcpServers") || m.Sets("hooks") || m.Sets("agents") {
		t.Errorf("fields: %+v", m)
	}
}

// A server that comes packaged, or from outside the plugin, is not read.
func TestReadPluginManifest_ServersNotRead(t *testing.T) {
	for v, more := range map[string]bool{
		`"./servers/db.mcpb"`: true, `["a.json","b.DXT"]`: true, `"https://acme.test/db.mcpb"`: true,
		`"../db.json"`: true, `7`: true, `{"db":"npx db"}`: true,
		`"./db.json"`: false, `null`: false, `""`: false, `{}`: false, `{"db":{"command":"x"}}`: false,
	} {
		m, err := ReadPluginManifest([]byte(`{"name":"lint","mcpServers":`+v+`}`), nil)
		if err != nil || m.MoreMCP != more {
			t.Errorf("%s: more %v, files %v, %v", v, m.MoreMCP, m.MCP, err)
		}
		for _, f := range m.MCP {
			if !strings.HasSuffix(f, ".json") {
				t.Errorf("%s: file %s", v, f)
			}
		}
	}
}

// The open format's manifest names the plugin and moves nothing.
func TestReadPluginManifest_Open(t *testing.T) {
	m, err := ReadPluginManifest([]byte(`{"$schema":"https://agent-plugins.org/schemas/plugin.json","name":"lint","version":"1.2","skills":"./other","mcpServers":{"gh":{"command":"npx"}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Open || m.Name != "lint" || m.Version != "1.2" || m.Skills != nil || m.InlineMCP != nil || m.Sets("skills") || m.Sets("mcpServers") {
		t.Errorf("%+v", m)
	}
}
