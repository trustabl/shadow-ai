package signatures

import (
	"encoding/json"
	"strings"
	"testing"
)

func minimal() map[string]any {
	return map[string]any{
		"format":  1,
		"version": "2026-12-15",
		"products": []any{map[string]any{
			"id": "claude", "name": "Claude Code", "kind": "agent", "layer": 2,
			"agent_type": "coding_agent", "confidence": 90,
			"npm":     []any{"@anthropic-ai/claude-code"},
			"sources": []any{"https://www.npmjs.com/package/@anthropic-ai/claude-code"},
		}},
		"correlation": map[string]any{"junk_values": []any{"0"}, "key_cap": 20},
	}
}

func product(id string, extra map[string]any) map[string]any {
	p := map[string]any{
		"id": id, "name": id, "kind": "agent", "layer": 2,
		"agent_type": "coding_agent", "confidence": 90,
		"process": []any{id},
		"sources": []any{"https://example.com/" + id},
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func act(id string, extra map[string]any) map[string]any {
	a := map[string]any{"id": id, "name": id, "actions": []any{"acme/agent"}, "sources": src()}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

func src() []any { return []any{"https://example.com/x"} }

// with is a copy of m with the keys of extra put over it. A nil value leaves the
// key out.
func with(m, extra map[string]any) map[string]any {
	out := map[string]any{}
	for _, from := range []map[string]any{m, extra} {
		for k, v := range from {
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = v
		}
	}
	return out
}

func toolkitCall(extra map[string]any) map[string]any {
	return with(map[string]any{"language": "python", "effect": "blocks", "pattern": `\bhold\s*\(`, "sources": src()}, extra)
}

func toolkitPolicy(extra map[string]any) map[string]any {
	return with(map[string]any{
		"key": "apiVersion", "values": []any{"kit/v1"}, "default_key": "default_action", "rules_key": "rules",
		"action_keys": []any{"effect", "action"}, "passes": []any{"allow", "log"}, "limit_key": "limit",
		"enabled_key": "enabled", "extends_key": "extends", "sources": src(),
	}, extra)
}

func toolkitClient(extra map[string]any) map[string]any {
	return with(map[string]any{
		"client": "claude", "program": "kit", "plugin": "kit-rules@kit-market", "policy": "~/.claude/kit/policy.json",
		"policy_env": "KIT_POLICY", "mode_key": "mode", "log_modes": []any{"advisory"}, "sources": src(),
	}, extra)
}

func toolkit(extra map[string]any) map[string]any {
	return with(map[string]any{
		"mechanism": "agt", "framework": "kit",
		"calls": []any{toolkitCall(nil)}, "policies": []any{toolkitPolicy(nil)}, "clients": []any{toolkitClient(nil)},
	}, extra)
}

// addKit gives m the framework and the program the test toolkits name.
func addKit(m map[string]any, kits ...map[string]any) {
	m["frameworks"] = []any{map[string]any{
		"id": "kit", "name": "Kit", "kind": "agent_framework",
		"packages": map[string]any{"pypi": []any{"kit"}}, "imports": map[string]any{"python": []any{`^import\s+kit\b`}}, "sources": src(),
	}}
	m["enforcement_programs"] = []any{map[string]any{
		"id": "kit", "name": "Kit", "scripts": []any{"kit-rules/hooks/pre.mjs"}, "agents": []any{"claude"}, "sources": src(),
	}}
	list := []any{}
	for _, k := range kits {
		list = append(list, k)
	}
	m["policy_toolkits"] = list
}

func marshal(t *testing.T, m map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func firstProduct(m map[string]any) map[string]any {
	return m["products"].([]any)[0].(map[string]any)
}

func TestParse_Minimal(t *testing.T) {
	b, err := Parse(marshal(t, minimal()))
	if err != nil {
		t.Fatal(err)
	}
	if b.Version != "2026-12-15" {
		t.Errorf("version %q", b.Version)
	}
	if len(b.Products) != 1 {
		t.Errorf("%d products, want 1", len(b.Products))
	}
}

func TestParse_Refuses(t *testing.T) {
	// Each case changes the minimal bundle and names the text the error holds.
	layout := func(extra map[string]any) func(m map[string]any) {
		return func(m map[string]any) {
			l := map[string]any{"part": "settings", "scope": "user", "kind": "file", "path": "~/.claude/settings.json", "format": "json", "sources": src()}
			for k, v := range extra {
				l[k] = v
			}
			firstProduct(m)["layouts"] = []any{l}
		}
	}
	setP := func(k string, v any) func(m map[string]any) {
		return func(m map[string]any) { firstProduct(m)[k] = v }
	}
	addP := func(extra map[string]any) func(m map[string]any) {
		return func(m map[string]any) {
			m["products"] = append(m["products"].([]any), product("other", extra))
		}
	}
	set := func(k string, v any) func(m map[string]any) {
		return func(m map[string]any) { m[k] = v }
	}
	mcp := func(extra map[string]any) func(m map[string]any) {
		return func(m map[string]any) {
			c := map[string]any{"client": "claude", "scope": "user", "path": "~/.claude.json", "format": "json", "key": "mcpServers", "sources": src()}
			for k, v := range extra {
				c[k] = v
			}
			m["mcp_configs"] = []any{c}
		}
	}
	host := func(h string) func(m map[string]any) {
		return set("ai_hosts", []any{map[string]any{"host": h, "provider": "x", "sources": src()}})
	}
	pa := func(lead string) map[string]any {
		return map[string]any{"id": "pa-" + lead, "name": "A " + lead, "lead_signatures": []any{lead}, "sources": src()}
	}
	kits := func(list ...map[string]any) func(m map[string]any) {
		return func(m map[string]any) { addKit(m, list...) }
	}
	call := func(extra map[string]any) func(m map[string]any) {
		return kits(toolkit(map[string]any{"calls": []any{toolkitCall(extra)}}))
	}
	policy := func(extra map[string]any) func(m map[string]any) {
		return kits(toolkit(map[string]any{"policies": []any{toolkitPolicy(extra)}}))
	}
	client := func(extra map[string]any) func(m map[string]any) {
		return kits(toolkit(map[string]any{"clients": []any{toolkitClient(extra)}}))
	}
	program := func(extra map[string]any) func(m map[string]any) {
		return set("enforcement_programs", []any{with(map[string]any{"id": "a", "name": "A", "sources": src()}, extra)})
	}
	cases := []struct {
		name   string
		change func(m map[string]any)
		want   string
	}{
		{"format 2", set("format", 2), "format"},
		{"bad date", set("version", "2026-02-30"), "version"},
		{"unknown top key", set("extra", 1), "extra"},
		{"unknown product key", setP("extra", 1), "products[0]"},
		{"product id upper", setP("id", "Claude"), "products[0].id"},
		{"product id repeated", addP(map[string]any{"id": "claude", "npm": []any{"b"}}), "products[1].id"},
		{"bad kind", setP("kind", "tool"), "products[0].kind"},
		{"layer 5", setP("layer", 5), "products[0].layer"},
		{"agent type", setP("agent_type", "bot"), "products[0].agent_type"},
		{"confidence 0", setP("confidence", 0), "products[0].confidence"},
		{"capability", setP("capabilities", []any{"fly"}), "products[0].capabilities[0]"},
		{"no recognizer", func(m map[string]any) { delete(firstProduct(m), "npm") }, "products[0]"},
		{"shared npm name", addP(map[string]any{"npm": []any{"@Anthropic-AI/claude-code"}}), "products[1].npm[0]"},
		{"python pep503", func(m map[string]any) {
			firstProduct(m)["python"] = []any{"aider-chat"}
			addP(map[string]any{"python": []any{"Aider_Chat"}})(m)
		}, "products[1].python[0]"},
		{"process exe", setP("process", []any{"claude.exe"}), "products[0].process[0]"},
		{"process repeated", setP("process", []any{"foo", "foo"}), "products[0].process[1]"},
		{"pattern open paren", setP("paths", []any{"("}), "products[0].paths[0]"},
		{"two groups", setP("paths", []any{"(a)(b)"}), "products[0].paths[0]"},
		{"own flags", setP("paths", []any{"(?-i)claude"}), "products[0].paths[0]"},
		{"named group", setP("paths", []any{"(?P<v>x)"}), "products[0].paths[0]"},
		{"config no slash", setP("configs", []any{"settings.json"}), "products[0].configs[0]"},
		{"http source", setP("sources", []any{"http://example.com"}), "products[0].sources[0]"},
		{"no sources", setP("sources", []any{}), "products[0].sources"},
		{"managed no source", layout(map[string]any{"scope": "managed", "path": "/etc/x"}), "products[0].layouts[0].managed_source"},
		{"managed_source on user", layout(map[string]any{"managed_source": "file"}), "products[0].layouts[0].managed_source"},
		{"user path not home", layout(map[string]any{"path": ".claude/settings.json"}), "products[0].layouts[0].path"},
		{"project path home", layout(map[string]any{"scope": "project", "path": "~/x"}), "products[0].layouts[0].path"},
		{"dotdot", layout(map[string]any{"path": "~/a/../b"}), "products[0].layouts[0].path"},
		{"double star", layout(map[string]any{"path": "~/**/b"}), "products[0].layouts[0].path"},
		{"plist on windows", layout(map[string]any{"kind": "plist", "path": nil, "domain": "com.example.app", "os": []any{"windows"}, "format": "plist"}), "products[0].layouts[0].os"},
		{"registry key slash", layout(map[string]any{"kind": "registry", "path": nil, "key": "HKLM/SOFTWARE", "value": "v", "os": []any{"windows"}}), "products[0].layouts[0].key"},
		{"registry key star inside", layout(map[string]any{"kind": "registry", "path": nil, "key": `HKLM\SOFTWARE\*\Policy`, "value": "v", "os": []any{"windows"}}), "products[0].layouts[0].key"},
		{"two double stars", layout(map[string]any{"path": "~/a/**/b/**/c.md"}), "products[0].layouts[0].path"},
		{"double star in a project", layout(map[string]any{"scope": "project", "path": "a/**/b.md"}), "products[0].layouts[0].path"},
		{"double star folder", layout(map[string]any{"kind": "folder", "path": "~/a/**/b"}), "products[0].layouts[0].path"},
		{"defaults of a person", layout(map[string]any{"defaults": true}), "products[0].layouts[0].defaults"},
		{"shared settings", layout(map[string]any{"shared": true}), "products[0].layouts[0].shared"},
		{"shared managed skill", layout(map[string]any{"part": "skill", "scope": "managed", "managed_source": "file", "path": "/etc/x/SKILL.md", "shared": true}), "products[0].layouts[0].shared"},
		{"no reader", layout(nil), "products[0].reader"},
		{"unknown reader", func(m map[string]any) { layout(nil)(m); setP("reader", "other")(m) }, "products[0].reader"},
		{"reader with no layout", setP("reader", "claude"), "products[0].reader"},
		{"reader of a project layout", func(m map[string]any) {
			layout(map[string]any{"scope": "project", "path": ".x/settings.json"})(m)
			setP("reader", "claude")(m)
		}, "products[0].reader"},
		{"mcp client", mcp(map[string]any{"client": "nope"}), "mcp_configs[0].client"},
		{"mcp key", mcp(map[string]any{"key": "a..b"}), "mcp_configs[0].key"},
		{"mcp extension in a project", mcp(map[string]any{"scope": "project", "path": "manifest.json", "format": "mcpb"}), "mcp_configs[0].format"},
		{"mcp type", mcp(map[string]any{"types": []any{"local", "a b"}}), "mcp_configs[0].types[1]"},
		{"mcp type twice", mcp(map[string]any{"types": []any{"local", "local"}}), "mcp_configs[0].types[1]"},
		{"mcp types", mcp(map[string]any{"types": []any{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}), "mcp_configs[0].types"},
		{"host star tld", host("*.com"), "ai_hosts[0].host"},
		{"host two stars", host("a*b*.example.com"), "ai_hosts[0].host"},
		{"personal lead", set("personal_agents", []any{pa("nope")}), "personal_agents[0].lead_signatures[0]"},
		{"personal lead shared", set("personal_agents", []any{pa("claude"), map[string]any{"id": "two", "name": "Two", "lead_signatures": []any{"claude"}, "sources": src()}}), "personal_agents[1].lead_signatures[0]"},
		{"framework empty", set("frameworks", []any{map[string]any{"id": "fw", "name": "Fw", "kind": "mcp_sdk", "sources": src()}}), "frameworks[0]"},
		{"maven no colon", set("frameworks", []any{map[string]any{"id": "fw", "name": "Fw", "kind": "mcp_sdk", "packages": map[string]any{"maven": []any{"a.b"}}, "sources": src()}}), "frameworks[0].packages.maven[0]"},
		{"action with no repo", set("workflow_actions", []any{act("a", map[string]any{"actions": []any{"acme"}})}), "workflow_actions[0].actions[0]"},
		{"action with a ref", set("workflow_actions", []any{act("a", map[string]any{"actions": []any{"acme/agent@v1"}})}), "workflow_actions[0].actions[0]"},
		{"action of the repo itself", set("workflow_actions", []any{act("a", map[string]any{"actions": []any{"./agent"}})}), "workflow_actions[0].actions[0]"},
		{"action shared", set("workflow_actions", []any{act("a", nil), act("b", map[string]any{"actions": []any{"Acme/Agent"}})}), "workflow_actions[1].actions[0]"},
		{"action id repeated", set("workflow_actions", []any{act("a", nil), act("a", map[string]any{"actions": []any{"acme/other"}})}), "workflow_actions[1].id"},
		{"action id of a framework", func(m map[string]any) {
			m["frameworks"] = []any{map[string]any{"id": "a", "name": "A", "kind": "mcp_sdk", "packages": map[string]any{"npm": []any{"a"}}, "sources": src()}}
			m["workflow_actions"] = []any{act("a", nil)}
		}, "workflow_actions[0].id"},
		{"no action", set("workflow_actions", []any{act("a", map[string]any{"actions": []any{}})}), "workflow_actions[0].actions"},
		{"action job", set("workflow_actions", []any{act("a", map[string]any{"job": "a b"})}), "workflow_actions[0].job"},
		{"action enforcement", set("workflow_actions", []any{act("a", map[string]any{"enforcement": []any{"luck"}})}), "workflow_actions[0].enforcement[0]"},
		{"action sources", set("workflow_actions", []any{act("a", map[string]any{"sources": []any{}})}), "workflow_actions[0].sources"},
		{"secret type shape", set("secret_types", []any{map[string]any{"type": "OpenAI key", "provider": "openai", "sources": src()}}), "secret_types[0].type"},
		{"secret type twice", set("secret_types", []any{
			map[string]any{"type": "acme_api_key", "provider": "acme", "sources": src()},
			map[string]any{"type": "acme_api_key", "provider": "other", "sources": src()},
		}), "secret_types[1].type"},
		{"secret type provider", set("secret_types", []any{map[string]any{"type": "acme_api_key", "provider": "Acme!", "sources": src()}}), "secret_types[0].provider"},
		{"programs shared", set("enforcement_programs", []any{
			map[string]any{"id": "a", "name": "A", "programs": []any{"tool"}, "sources": src()},
			map[string]any{"id": "b", "name": "B", "programs": []any{"tool"}, "sources": src()},
		}), "enforcement_programs[1].programs[0]"},
		{"program with nothing to run", program(nil), "enforcement_programs[0]"},
		{"script with a backslash", program(map[string]any{"scripts": []any{`a\hooks\pre.mjs`}}), "enforcement_programs[0].scripts[0]"},
		{"script from the root", program(map[string]any{"scripts": []any{"/a/pre.mjs"}}), "enforcement_programs[0].scripts[0]"},
		{"script with no folder", program(map[string]any{"scripts": []any{"pre.mjs"}}), "enforcement_programs[0].scripts[0]"},
		{"scripts shared", set("enforcement_programs", []any{
			map[string]any{"id": "a", "name": "A", "scripts": []any{"a/pre.mjs"}, "sources": src()},
			map[string]any{"id": "b", "name": "B", "scripts": []any{"A/Pre.mjs"}, "sources": src()},
		}), "enforcement_programs[1].scripts[0]"},
		{"toolkit mechanism", kits(toolkit(map[string]any{"mechanism": "luck"})), "policy_toolkits[0].mechanism"},
		{"toolkit twice", kits(toolkit(nil), toolkit(nil)), "policy_toolkits[1].mechanism"},
		{"toolkit framework", kits(toolkit(map[string]any{"framework": "nope"})), "policy_toolkits[0].framework"},
		{"toolkit empty", kits(toolkit(map[string]any{"calls": nil, "policies": nil, "clients": nil})), "policy_toolkits[0]"},
		{"toolkit call language", call(map[string]any{"language": "cobol"}), "policy_toolkits[0].calls[0].language"},
		{"toolkit call no import", call(map[string]any{"language": "javascript"}), "policy_toolkits[0].calls[0].language"},
		{"toolkit call effect", call(map[string]any{"effect": "hopes"}), "policy_toolkits[0].calls[0].effect"},
		{"toolkit call pattern", call(map[string]any{"pattern": "("}), "policy_toolkits[0].calls[0].pattern"},
		{"toolkit call sources", call(map[string]any{"sources": nil}), "policy_toolkits[0].calls[0].sources"},
		{"toolkit policy key", policy(map[string]any{"key": "a b"}), "policy_toolkits[0].policies[0].key"},
		{"toolkit policy value", policy(map[string]any{"values": []any{""}}), "policy_toolkits[0].policies[0].values[0]"},
		{"toolkit policy action keys", policy(map[string]any{"action_keys": nil}), "policy_toolkits[0].policies[0].action_keys"},
		{"toolkit policy passes", policy(map[string]any{"passes": nil}), "policy_toolkits[0].policies[0].passes"},
		{"toolkit policy default", policy(map[string]any{"default_key": nil}), "policy_toolkits[0].policies[0].default_key"},
		{"toolkit policy with no rules", policy(map[string]any{"rules_key": nil}), "policy_toolkits[0].policies[0].rules_key"},
		{"toolkit policy sources", policy(map[string]any{"sources": nil}), "policy_toolkits[0].policies[0].sources"},
		{"toolkit client", client(map[string]any{"client": "nope"}), "policy_toolkits[0].clients[0].client"},
		{"toolkit client twice", kits(toolkit(map[string]any{"clients": []any{toolkitClient(nil), toolkitClient(nil)}})), "policy_toolkits[0].clients[1].client"},
		{"toolkit client program", client(map[string]any{"program": "nope"}), "policy_toolkits[0].clients[0].program"},
		{"toolkit client plugin", client(map[string]any{"plugin": "kit-rules"}), "policy_toolkits[0].clients[0].plugin"},
		{"toolkit client policy", client(map[string]any{"policy": "/etc/kit.json"}), "policy_toolkits[0].clients[0].policy"},
		{"toolkit client env", client(map[string]any{"policy_env": "KIT POLICY"}), "policy_toolkits[0].clients[0].policy_env"},
		{"toolkit client mode", client(map[string]any{"mode_key": nil}), "policy_toolkits[0].clients[0].mode_key"},
		{"toolkit client log modes", client(map[string]any{"log_modes": nil}), "policy_toolkits[0].clients[0].log_modes"},
		{"toolkit client sources", client(map[string]any{"sources": nil}), "policy_toolkits[0].clients[0].sources"},
		{"key cap 0", set("correlation", map[string]any{"junk_values": []any{"0"}, "key_cap": 0}), "correlation.key_cap"},
		{"owner file", set("owner_fields", []any{map[string]any{"id": "git", "files": []any{"/etc/gitconfig"}, "format": "gitconfig", "key": "email", "sources": src()}}), "owner_fields[0].files[0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := minimal()
			c.change(m)
			// A nil value in a change means the key is left out.
			for _, l := range []any{firstProduct(m)["layouts"]} {
				if ls, ok := l.([]any); ok {
					for _, e := range ls {
						for k, v := range e.(map[string]any) {
							if v == nil {
								delete(e.(map[string]any), k)
							}
						}
					}
				}
			}
			_, err := Parse(marshal(t, m))
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q lacks %q", err, c.want)
			}
		})
	}
}

// TestParse_Layouts accepts the forms a machine layout can take.
func TestParse_Layouts(t *testing.T) {
	m := minimal()
	firstProduct(m)["reader"] = "copilot"
	firstProduct(m)["layouts"] = []any{
		map[string]any{"part": "instructions", "scope": "user", "kind": "file", "path": "~/.x/rules/**/*.md", "format": "markdown", "sources": src()},
		map[string]any{"part": "skill", "scope": "user", "kind": "file", "path": "~/.agents/skills/*/SKILL.md", "format": "markdown", "shared": true, "sources": src()},
		map[string]any{"part": "settings", "scope": "managed", "managed_source": "file", "kind": "file", "path": "/etc/x/defaults.json", "format": "json", "defaults": true, "sources": src()},
		map[string]any{"part": "hooks", "scope": "managed", "managed_source": "mdm", "os": []any{"windows"}, "kind": "registry", "key": `HKLM\Software\Policies\X\*`, "value": "Policy", "format": "json", "sources": src()},
		map[string]any{"part": "policy", "scope": "managed", "managed_source": "file", "kind": "file", "path": "/etc/x/policies/*.toml", "format": "toml", "sources": src()},
	}
	b, err := Parse(marshal(t, m))
	if err != nil {
		t.Fatal(err)
	}
	p := b.Products[0]
	if p.Reader != "copilot" || len(p.Layouts) != 5 || !p.Layouts[1].Shared || !p.Layouts[2].Defaults {
		t.Errorf("%+v", p)
	}
}

func TestParse_DuplicateKey(t *testing.T) {
	raw := `{"format":1,"version":"2026-12-15","products":[{"id":"claude","name":"C","kind":"agent","layer":2,"agent_type":"coding_agent","confidence":90,"npm":["a"],"npm":["b"],"sources":["https://example.com"]}],"correlation":{"junk_values":[],"key_cap":20}}`
	_, err := Parse([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), `duplicate key "npm"`) {
		t.Fatalf("got %v", err)
	}
}

func TestParse_TooLarge(t *testing.T) {
	_, err := Parse(make([]byte, MaxSize+1))
	if err == nil || !strings.Contains(err.Error(), "larger than 4 MiB") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_Trailing(t *testing.T) {
	raw := append(marshal(t, minimal()), []byte(` {}`)...)
	if _, err := Parse(raw); err == nil {
		t.Fatal("trailing data accepted")
	}
}

func TestParse_Indexes(t *testing.T) {
	m := minimal()
	firstProduct(m)["process"] = []any{"grok"}
	m["products"] = append(m["products"].([]any), product("grok-b", map[string]any{"process": []any{"grok"}}))
	b, err := Parse(marshal(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(b.processes["grok"]); got != 2 {
		t.Errorf("%d products share grok, want 2", got)
	}
	if b.exact["npm"]["@anthropic-ai/claude-code"] == nil {
		t.Error("npm index misses the package")
	}
}

func FuzzParse(f *testing.F) {
	if raw, err := embeddedFile.ReadFile("signatures.json"); err == nil {
		f.Add(raw)
	}
	f.Add([]byte(`{`))
	f.Add([]byte(`{"format":1,"format":1}`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _ = Parse(raw)
	})
}
