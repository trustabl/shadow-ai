package endpoint

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const planted = "planted-value-never-printed"

func danaHome() []Home {
	return []Home{{Account: "dana", Path: "/home/dana", Person: true}}
}

func TestMCP_ClaudeJSON(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.claude.json": `{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_TOKEN":"` + planted + `"}}},
		  "projects":{"/work/app":{"mcpServers":{"docs":{"url":"https://mcp.acme.test/sse","headers":{"Authorization":"` + planted + `"}}}}}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	uses, _ := s.mcpConfigs()
	if len(uses) != 2 {
		t.Fatalf("uses %+v", uses)
	}
	byName := map[string]MCPUse{}
	for _, u := range uses {
		byName[u.Server.Name] = u
		if u.Client != "claude" || u.Home == nil || u.Home.Account != "dana" || u.Config != "~/.claude.json" {
			t.Errorf("use %+v", u)
		}
	}
	if byName["github"].Server.Package != "@modelcontextprotocol/server-github" || byName["docs"].Server.Host != "mcp.acme.test" {
		t.Errorf("servers %+v", byName)
	}
	if strings.Contains(fmt.Sprintf("%+v", uses), planted) {
		t.Error("planted value leaked")
	}
}

func TestMCP_CodexTOMLAndGlob(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.codex/config.toml":      "[mcp_servers.x]\ncommand = \"npx\"\nargs = [\"pkg-a\"]\n",
		"home/dana/.codex/work.config.toml": "[mcp_servers.y]\nurl = \"https://y.acme.test/mcp\"\n",
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	uses, _ := s.mcpConfigs()
	if len(uses) != 2 {
		t.Fatalf("uses %+v", uses)
	}
	got := map[string]string{}
	for _, u := range uses {
		got[u.Server.Name] = u.Config
	}
	if got["x"] != "~/.codex/config.toml" || got["y"] != "~/.codex/work.config.toml" {
		t.Errorf("configs %v", got)
	}
}

func TestMCP_ProductServerIsFinding(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.claude.json": `{"mcpServers":{"fetch":{"command":"uvx","args":["mcp-server-fetch"]}}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	_, finds := s.mcpConfigs()
	if len(finds) != 1 || finds[0].Product.ID != "fetch-mcp-server" {
		t.Fatalf("finds %+v", finds)
	}
	ev := finds[0].Evidence
	if ev["kind"] != "file" || ev["path"] != "~/.claude.json" {
		t.Errorf("evidence %v", ev)
	}
}

func TestMCP_BigClaudeJSON(t *testing.T) {
	env, root := testEnv(t, "linux")
	pad := strings.Repeat("x", 6<<20)
	writeTree(t, root, map[string]string{
		"home/dana/.claude.json": `{"projects":{"/big":{"history":"` + pad + `"}},"mcpServers":{"one":{"command":"npx","args":["pkg-one"]}}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	uses, _ := s.mcpConfigs()
	if len(uses) != 1 || uses[0].Server.Name != "one" {
		t.Fatalf("uses %+v gaps %v", uses, s.fs.Gaps())
	}
}

// makersFiles holds settings files laid out as the makers' pages show them, by
// client and key: a server "files" that runs on the machine and a server "docs"
// that does not. PLANTED stands wherever a secret can. A client that has no
// file of its own here writes the common one of its key, and one that takes the
// same list in two formats has the format after its key.
var makersFiles = map[string]string{
	"mcpServers": `{"mcpServers":{
	  "files":{"command":"npx","args":["-y","@acme/files","--key","PLANTED"],"env":{"TOKEN":"PLANTED"}},
	  "docs":{"type":"http","url":"https://mcp.corp.test/PLANTED?key=PLANTED","headers":{"Authorization":"Bearer PLANTED"}}}}`,
	"projects.*.mcpServers": `{"projects":{"/work/PLANTED":{"mcpServers":{
	  "files":{"command":"node","args":["server.js","PLANTED"]},"docs":{"url":"https://mcp.corp.test/PLANTED"}}}}}`,
	"servers": `{"inputs":[{"id":"PLANTED"}],"servers":{ // VS Code
	  "files":{"command":"npx","args":["@acme/files"],"env":{"TOKEN":"PLANTED"}},"docs":{"type":"http","url":"https://mcp.corp.test/PLANTED"}}}`,
	"mcp_servers.*": `
[mcp_servers.files]
command = "npx"
args = ["-y", "@acme/files", "PLANTED"]
env = { TOKEN = "PLANTED" }
startup_timeout_sec = 30

[mcp_servers.docs]
url = "https://mcp.corp.test/PLANTED"
headers = { "x-session" = "PLANTED" }
`,
	"server": `{"manifest_version":"0.3","name":"acme-files","display_name":"files","version":"1.0.0",
	  "description":"PLANTED","author":{"name":"PLANTED","email":"PLANTED"},"server":{"type":"node","entry_point":"server/index.js",
	  "mcp_config":{"command":"node","args":["${__dirname}/server/index.js","PLANTED"],"env":{"TOKEN":"PLANTED"}}},
	  "tools":[{"name":"PLANTED"}],"user_config":{"key":{"type":"string","title":"PLANTED","default":"PLANTED"}}}`,
	"antigravity mcpServers": `{"mcpServers":{
	  "files":{"command":"node","args":["/usr/local/bin/files.js","PLANTED"],"env":{"DB_PATH":"PLANTED"}},
	  "docs":{"serverUrl":"https://mcp.corp.test/PLANTED/","headers":{"Authorization":"Bearer PLANTED"},"timeoutSeconds":600}}}`,
	"windsurf mcpServers": `{"mcpServers":{
	  "files":{"command":"npx","args":["-y","@acme/files"],"env":{"TOKEN":"PLANTED"}},
	  "docs":{"serverUrl":"https://mcp.corp.test/PLANTED","headers":{"API_KEY":"Bearer PLANTED"}}}}`,
	"kiro mcpServers": `{"name":"review","prompt":"PLANTED","tools":["read"],"mcpServers":{
	  "files":{"command":"npx","args":["@acme/files"],"env":{"TOKEN":"PLANTED"},"disabled":false,"autoApprove":["PLANTED"]},
	  "docs":{"url":"https://mcp.corp.test/PLANTED","headers":{"Authorization":"PLANTED"}}}}`,
	"qwen-code mcpServers": `{ // comments are allowed
	  "security":{"auth":{"apiKey":"PLANTED"}},"mcpServers":{
	  "files":{"command":"npx","args":["@acme/files","PLANTED"],"env":{"TOKEN":"PLANTED"},"trust":false,},
	  "docs":{"httpUrl":"https://mcp.corp.test/PLANTED","headers":{"Authorization":"PLANTED"}},},}`,
	"devin-cli mcpServers": `// mcp_config.json
	{"mcpServers":{"files":{"command":"npx","args":["-y","@acme/files"],"env":{"TOKEN":"PLANTED"}},
	  "docs":{"url":"https://mcp.corp.test/PLANTED","transport":"http"}}}`,
	"goose extensions": `
GOOSE_PROVIDER: "anthropic"
extensions:
  developer:
    bundled: true
    enabled: true
    name: developer
    timeout: 300
    type: builtin
  computercontroller:
    type: platform
    name: computercontroller
    display_name: Computer Controller
  files:
    type: stdio
    name: files
    enabled: true
    cmd: npx
    args:
    - -y
    - "@acme/files"
    - PLANTED
    envs: {TOKEN: PLANTED}
    env_keys:
    - PLANTED
  docs:
    type: streamable_http
    name: docs
    uri: https://mcp.corp.test/PLANTED
    headers:
      Authorization: Bearer PLANTED
`,
	"mcp.servers": `{ "$schema": "https://corp.test/config.json",
	  "mcp": { "timeout": {"catalog": 5000}, "servers": {
	    "files": {"type": "local", "command": ["npx", "-y", "@acme/files", "PLANTED"], "cwd": ".", "environment": {"TOKEN": "PLANTED"}},
	    "docs": {"type": "remote", "url": "https://mcp.corp.test/PLANTED", "oauth": false, "headers": {"API_KEY": "PLANTED"}, },
	  } } }`,
	"mcp": `{ "provider": {"options": {"apiKey": "PLANTED"}}, "mcp": {
	    "files": {"type": "local", "command": ["npx", "-y", "@acme/files"], "enabled": true, "environment": {"TOKEN": "PLANTED"}},
	    "docs": {"type": "remote", "url": "https://mcp.corp.test/PLANTED", "headers": {"Authorization": "Bearer PLANTED"}},
	  } }`,
	"amp.mcpServers": `{ "amp.proxy": "https://PLANTED@proxy.corp.test", "amp.mcpServers": {
	    "files": {"command": "npx", "args": ["-y", "@acme/files"], "env": {"TOKEN": "PLANTED"}},
	    "docs": {"url": "https://mcp.corp.test/PLANTED", "headers": {"Authorization": "Bearer PLANTED"}}, // note
	  } }`,
	"mistral-vibe mcp_servers": `
active_model = "devstral"

[[mcp_servers]]
name = "docs"
transport = "streamable-http"
url = "https://mcp.corp.test/PLANTED"

[mcp_servers.auth]
type = "static"
headers = { "X-Client" = "PLANTED" }
api_key_env = "PLANTED"

[[mcp_servers]]
name = "files"
transport = "stdio"
command = "uvx"
args = ["mcp-server-files", "PLANTED"]
env = { "TOKEN" = "PLANTED" }

[[models]]
name = "PLANTED"
`,
	"hermes-agent mcp_servers": `---
model:
  default: "acme/model"
mcp_servers:
  files:
    command: "npx"
    args: ["-y", "@acme/files", "PLANTED"]
    env:
      TOKEN: "PLANTED"
  docs:
    url: "https://mcp.corp.test/PLANTED"
    headers:
      Authorization: "Bearer PLANTED"
`,
	"continue mcpServers yaml": `--- # made by hand
name: local
mcpServers:
  - name: files
    command: npx
    args:
      - "@acme/files"
    env:
      TOKEN: PLANTED
  - name: docs
    type: streamable-http
    url: https://mcp.corp.test/PLANTED
`,
	"amazon-q mcpServers": `{"name":"review","description":"PLANTED","prompt":"PLANTED","mcpServers":{
	  "files":{"command":"npx","args":["-y","@acme/files","PLANTED"],"env":{"TOKEN":"PLANTED"},"timeout":60000,"disabled":false},
	  "docs":{"type":"http","url":"https://mcp.corp.test/PLANTED","headers":{"Authorization":"Bearer PLANTED"}}},
	  "tools":["fsRead","@files"],"allowedTools":["@files/PLANTED"],"resources":["file://PLANTED"],"useLegacyMcpJson":true}`,
	"openclaw mcp.servers": `// ~/.openclaw/openclaw.json (JSON5)
{
  gateway: { port: 18789, auth: { mode: 'token', token: 'PLANTED' } },
  channels: { telegram: { botToken: "PLANTED", allowFrom: ['tg:PLANTED'], }, },
  mcp: {
    sessionIdleTtlMs: 600000,
    servers: {
      files: { command: 'npx', args: ['-y', "@acme/files", 'PLANTED'], env: { TOKEN: 'PLANTED' }, },
      docs: {
        url: 'https://mcp.corp.test/PLANTED?key=PLANTED', // over HTTP
        transport: 'streamable-http',
        headers: { Authorization: "Bearer PLANTED" },
        toolFilter: { include: ["search", "read_*"], },
      },
    },
  },
}
`,
}

// Every user and managed place of the bundle gives the servers of a file laid
// out as its maker shows, on each system the place is for, and nothing else of
// the file.
func TestMCP_EveryPlaceOfTheBundle(t *testing.T) {
	b := testBundle(t)
	keys := map[string]bool{}
	for _, c := range b.MCPConfigs {
		keys[c.Key] = true
	}
	for _, osName := range []string{"darwin", "linux", "windows"} {
		for key := range keys {
			env, root := testEnv(t, osName)
			s := newTestScanner(t, env)
			s.homes = []Home{env.Current}
			files, want := map[string]string{}, map[string][]string{}
			for _, c := range b.MCPConfigs {
				if c.Key != key || c.Scope == "project" || !osMatches(c.OS, osName) {
					continue
				}
				text := makersFiles[key]
				for _, own := range []string{c.Client + " " + key, c.Client + " " + key + " " + c.Format} {
					if s := makersFiles[own]; s != "" {
						text = s
					}
				}
				if text == "" {
					t.Fatalf("%s: no file with its key %q", c.Client, key)
				}
				shown := strings.ReplaceAll(s.machinePath(c.Path), "*", "work")
				full := shown
				if c.Scope == "user" {
					full = env.Current.Path + shown[1:]
				}
				full = strings.TrimPrefix(strings.Replace(full, ":", "", 1), "/")
				files[full] = strings.ReplaceAll(text, "PLANTED", planted)
				want[c.Client+" "+shown] = []string{"docs", "files"}
				if c.Format == "mcpb" { // an extension is one server, and its settings are beside it
					delete(want, c.Client+" "+shown)
					want[c.Client+" "+strings.TrimSuffix(shown, "/work/manifest.json")] = []string{"files"}
					files[strings.TrimSuffix(full, "/work/manifest.json")+" Settings/work.json"] = `{"isEnabled":true,"userConfig":{"key":"` + planted + `"}}`
				}
			}
			writeTree(t, root, files)
			uses, _ := s.mcpConfigs()
			got := map[string][]string{}
			for _, u := range uses {
				k := u.Client + " " + u.Config
				got[k] = append(got[k], u.Server.Name)
			}
			for _, names := range got {
				slices.Sort(names)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, key %s:\ngot  %v\nwant %v", osName, key, got, want)
			}
			if strings.Contains(fmt.Sprintf("%+v", uses), planted) {
				t.Errorf("%s, key %s: a planted value came through", osName, key)
			}
			if g := s.fs.Gaps(); len(g) != 0 {
				t.Errorf("%s, key %s: gaps %v", osName, key, g)
			}
		}
	}
}

// The files in a home where the makers of editor agents and of OpenClaw say the
// servers go. Two agents can read one file.
func TestMCP_PlacesInAHome(t *testing.T) {
	const (
		list   = `{"mcpServers":{"docs":{"url":"https://mcp.corp.test"}}}`
		yaml   = "name: local\nmcpServers:\n  - name: docs\n    url: https://mcp.corp.test\n"
		claw   = `{ mcp: { servers: { docs: { url: 'https://mcp.corp.test' } } } }`
		pyMCP  = "/PyCharm2026.3/mcp.json"
		assist = "gemini-code-assist"
	)
	type place struct{ path, text, clients string }
	common := []place{
		{".aws/amazonq/default.json", list, "amazon-q"},
		{".aws/amazonq/agents/default.json", list, "amazon-q"},
		{".aws/amazonq/mcp.json", list, "amazon-q"},
		{".aws/amazonq/cli-agents/review.json", list, "amazon-q"},
		{".junie/mcp/mcp.json", list, "junie"},
		{".jetbrains/mcp/mcp.json", list, "jetbrains-air"},
		{".tabnine/mcp_servers.json", list, "tabnine"},
		{".cursor/mcp.json", list, "cursor cursor-agent"},
		{".gemini/settings.json", list, "gemini-cli " + assist},
		{".continue/mcpServers/team.json", "// the team's\n" + list, "continue"},
		{".continue/mcpServers/local.yaml", yaml, "continue"},
		{".continue/mcpServers/other.yml", yaml, "continue"},
		{".openclaw/openclaw.json", claw, "openclaw"},
		{".openclaw-work/openclaw.json", claw, "openclaw"},
	}
	for osName, own := range map[string][]place{
		"darwin":  {{"Library/Application Support/JetBrains" + pyMCP, list, assist}, {".gitlab/duo/mcp.json", list, "gitlab-duo"}},
		"linux":   {{".config/JetBrains" + pyMCP, list, assist}, {".gitlab/duo/mcp.json", list, "gitlab-duo"}, {".config/gitlab/duo/mcp.json", list, "gitlab-duo"}},
		"windows": {{"AppData/Roaming/JetBrains" + pyMCP, list, assist}, {"AppData/Roaming/GitLab/duo/mcp.json", list, "gitlab-duo"}},
	} {
		env, root := testEnv(t, osName)
		home := strings.TrimPrefix(strings.Replace(env.Current.Path, ":", "", 1), "/")
		files, want := map[string]string{}, []string{}
		for _, p := range append(common[:len(common):len(common)], own...) {
			files[home+"/"+p.path] = p.text
			for _, c := range strings.Fields(p.clients) {
				want = append(want, c+" ~/"+p.path+" docs")
			}
		}
		writeTree(t, root, files)
		s := newTestScanner(t, env)
		s.homes = []Home{env.Current}
		uses, _ := s.mcpConfigs()
		var got []string
		for _, u := range uses {
			got = append(got, u.Client+" "+u.Config+" "+u.Server.Name)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\ngot  %q\nwant %q", osName, got, want)
		}
	}
}

// A server of no name cannot be listed, and neither can one in a form the scan
// does not know. The report says that something was left out.
func TestMCP_ServerWithNoName(t *testing.T) {
	const plugins = "home/dana/.claude/plugins/"
	for _, c := range []struct {
		name          string
		files         map[string]string
		servers, left int
	}{
		{"a hub block beside a server", map[string]string{"home/dana/.continue/config.yaml": "mcpServers:\n  - uses: acme/memory\n  - name: browser\n    command: npx\n"}, 1, 1},
		{"hub blocks only", map[string]string{"home/dana/.continue/config.yaml": "mcpServers:\n  - uses: acme/memory\n  - uses: acme/search\n"}, 0, 1},
		{"a text in a file of the machine", map[string]string{"etc/claude-code/managed-mcp.json": `{"mcpServers":"see the wiki"}`}, 0, 1},
		{"a plugin of Cursor", map[string]string{
			"home/dana/.cursor/plugins/local/p/.cursor-plugin/plugin.json": `{"name":"p"}`,
			"home/dana/.cursor/plugins/local/p/mcp.json":                   `{"mcpServers":{"ok":{"command":"x"},"odd":"x"}}`,
		}, 1, 1},
		{"a plugin of Cursor, in its manifest", map[string]string{
			"home/dana/.cursor/plugins/local/p/.cursor-plugin/plugin.json": `{"name":"p","mcpServers":{"ok":{"command":"x"},"odd":"x"}}`,
		}, 1, 1},
		{"an extension of Gemini CLI", map[string]string{
			"home/dana/.gemini/extensions/x/" + geminiManifest: `{"name":"x","mcpServers":{"ok":{"command":"x"},"odd":"x"}}`,
		}, 1, 1},
		{"a plugin of Claude Code", map[string]string{
			plugins + "installed_plugins.json":          `{"version":2,"plugins":{"lint@acme":[{"scope":"user","installPath":"/` + plugins + `cache/acme/lint/1.0.0"}]}}`,
			plugins + "cache/acme/lint/1.0.0/.mcp.json": `{"mcpServers":{"ok":{"command":"x"},"odd":"x"}}`,
		}, 1, 1},
		{"a name for each", map[string]string{"home/dana/.continue/config.yaml": "mcpServers:\n  - name: browser\n    command: npx\n"}, 1, 0},
		{"no servers", map[string]string{"home/dana/.continue/config.yaml": "models: []\n"}, 0, 0},
	} {
		env, root := testEnv(t, "linux")
		writeTree(t, root, c.files)
		s := newTestScanner(t, env)
		s.homes = danaHome()
		uses, _ := s.mcpConfigs()
		_, _, _, brought := s.agentParts()
		if got := len(uses) + len(brought); got != c.servers {
			t.Errorf("%s: %d servers, want %d: %+v %+v", c.name, got, c.servers, uses, brought)
		}
		if got := s.fs.Gaps()[GapLabel]; got != c.left {
			t.Errorf("%s: %s is %d, want %d", c.name, GapLabel, got, c.left)
		}
	}
}

// An extension of the Claude desktop app is an MCP server for as long as it is turned on.
func TestMCP_DesktopExtensions(t *testing.T) {
	const (
		folder   = "Library/Application Support/Claude/Claude Extensions"
		on       = `{"isEnabled":true,"userConfig":{"key":"` + planted + `"}}`
		manifest = `{"name":"acme-files","display_name":"Acme Files","server":{"type":"node","mcp_config":{"command":"node","args":["server.js"]}}}`
		named    = `{"name":"acme-files","display_name":"%s","server":{"mcp_config":{"command":"node"}}}`
	)
	for _, c := range []struct{ name, manifest, settings, want, gap string }{
		{"on", manifest, on, "Acme Files node", ""},
		{"off", manifest, `{"isEnabled":false}`, "", ""},
		{"no settings", manifest, "", "", ""},
		{"settings that do not say", manifest, `{"userConfig":{}}`, "", ""},
		{"settings of another form", manifest, `{"isEnabled":"yes"}`, "", GapUnparsed},
		{"settings with a byte order mark", manifest, "\ufeff" + on, "Acme Files node", ""},
		{"no name for people", `{"name":"acme-files","server":{"mcp_config":{"command":"node"}}}`, on, "acme-files node", ""},
		{"a name that does not fit", fmt.Sprintf(named, "Acme [Files]"), on, "acme-files node", ""},
		{"a name in another script", fmt.Sprintf(named, "チケット"), on, "acme-files node", ""},
		{"a blank name", fmt.Sprintf(named, "  "), on, "acme-files node", ""},
		{"another program on this system", `{"name":"acme-files","server":{"mcp_config":{"command":"npx","args":["mcp-server-fetch"],
		  "platform_overrides":{"darwin":{"command":"uvx"},"win32":{"command":"node"}}}}}`, on, "acme-files uvx mcp-server-fetch", ""},
		{"nothing on how to start it", `{"name":"acme-files","server":{"type":"uv","entry_point":"main.py"}}`, on, "acme-files", ""},
		{"no name", `{"server":{"mcp_config":{"command":"node"}}}`, on, "", GapLabel},
		{"no server", `{"name":"acme-files"}`, on, "", GapLabel},
		{"no manifest", "PK", on, "", GapUnparsed},
		{"no manifest, and off", "PK", `{"isEnabled":false}`, "", ""},
	} {
		env, root := testEnv(t, "darwin")
		home := strings.TrimPrefix(env.Current.Path, "/") + "/"
		files := map[string]string{home + folder + "/local.mcpb.dana-doe.acme-files/manifest.json": c.manifest}
		if c.settings != "" {
			files[home+folder+" Settings/local.mcpb.dana-doe.acme-files.json"] = c.settings
		}
		writeTree(t, root, files)
		s := newTestScanner(t, env)
		s.homes = []Home{env.Current}
		uses, finds := s.mcpConfigs()
		var got, want []string
		for _, u := range uses {
			got = append(got, strings.TrimSpace(u.Client+" "+u.Config+" "+u.Server.Name+" "+u.Server.Launcher+" "+u.Server.Package))
		}
		if c.want != "" {
			want = []string{"claude-desktop ~/" + folder + " " + c.want}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", c.name, got, want)
		}
		gaps := map[string]int{}
		if c.gap != "" {
			gaps[c.gap] = 1
		}
		if g := s.fs.Gaps(); !maps.Equal(g, gaps) {
			t.Errorf("%s: gaps %v, want %v", c.name, g, gaps)
		}
		// The folder of an extension that came from a file has its author in its name.
		for _, never := range []string{planted, "dana-doe"} {
			if strings.Contains(fmt.Sprintf("%+v %+v", uses, finds), never) {
				t.Errorf("%s: %q came through", c.name, never)
			}
		}
	}
}

func TestMCP_BadNameAndBadFile(t *testing.T) {
	env, root := testEnv(t, "linux")
	writeTree(t, root, map[string]string{
		"home/dana/.claude.json":           `{"mcpServers":{"a<b":{"command":"npx"},"ok":{"command":"npx"},"チケット":{"command":"npx"}}}`,
		"home/dana/.codex/config.toml":     "this is = = not toml [",
		"etc/claude-code/managed-mcp.json": `{"mcpServers":{"corp":{"url":"https://corp.test/mcp"}}}`,
	})
	s := newTestScanner(t, env)
	s.homes = danaHome()
	uses, _ := s.mcpConfigs()
	names := map[string]bool{}
	for _, u := range uses {
		names[u.Server.Name] = true
	}
	if len(uses) != 3 || !names["ok"] || !names["corp"] || !names["チケット"] {
		t.Fatalf("uses %+v", uses)
	}
	g := s.fs.Gaps()
	if g[GapLabel] != 2 || g[GapUnparsed] != 1 {
		t.Errorf("gaps %v", g)
	}
	for _, u := range uses {
		if u.Server.Name == "corp" && (u.Home != nil || u.Config != "/etc/claude-code/managed-mcp.json") {
			t.Errorf("managed use %+v", u)
		}
	}
}
