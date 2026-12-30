package parts

import (
	"reflect"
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
	if !reflect.DeepEqual(m.MCP, []string{"m.json"}) || len(m.InlineMCP) != 2 || m.InlineMCP[0].Name != "gh" || m.InlineMCP[1].Host != "wiki.acme.test" {
		t.Errorf("servers: %+v", m)
	}
	if !m.Sets("skills") || !m.Sets("mcpServers") || m.Sets("hooks") || m.Sets("agents") {
		t.Errorf("fields: %+v", m)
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
