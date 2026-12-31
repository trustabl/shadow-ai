package parts

import (
	"net/url"
	"regexp"
	"strings"
)

// InstalledPlugin is one entry of the installed plugins list.
type InstalledPlugin struct{ Name, Marketplace, Version, Scope, InstallPath string }

// ReadInstalledPlugins reads the installed plugins list, in its version 2
// form ({"plugins": {"name@mkt": [ {...} ]}}) and its version 1 form
// ({"plugins": {"name@mkt": {...}}}). Entries are sorted by key.
func ReadInstalledPlugins(data []byte) ([]InstalledPlugin, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	plugins := asMap(doc["plugins"])
	var out []InstalledPlugin
	for _, key := range sortedKeys(plugins) {
		name, mkt := key, ""
		if i := strings.LastIndex(key, "@"); i >= 0 {
			name, mkt = key[:i], key[i+1:]
		}
		var entries []map[string]any
		switch t := plugins[key].(type) {
		case []any:
			for _, e := range t {
				if m := asMap(e); m != nil {
					entries = append(entries, m)
				}
			}
		case map[string]any:
			entries = append(entries, t)
		}
		for _, m := range entries {
			out = append(out, InstalledPlugin{
				Name: name, Marketplace: mkt,
				Version: str(m["version"]), Scope: str(m["scope"]),
				InstallPath: str(m["installPath"]),
			})
		}
	}
	return out, nil
}

// ListedPlugin is one entry of the list VS Code keeps of the plugins it
// installed. Below is its folder as seen from the folder of the list, and
// Path the one it was put in: an older list has that one only.
type ListedPlugin struct{ Name, Marketplace, Below, Path string }

// ReadPluginList reads that list, in its own order.
func ReadPluginList(data []byte) ([]ListedPlugin, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	list, _ := doc["installed"].([]any)
	var out []ListedPlugin
	for _, e := range list {
		m := asMap(e)
		at, market := str(m["pluginUri"]), str(m["marketplace"])
		if at == "" || market == "" {
			continue // VS Code passes over it too
		}
		out = append(out, ListedPlugin{
			Name: str(m["name"]), Marketplace: marketplaceName(market),
			Below: str(m["relativePath"]), Path: filePath(at),
		})
	}
	return out, nil
}

// filePath is the path that a file address names, "" for any other address.
func filePath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Host != "" {
		return ""
	}
	if len(u.Path) > 2 && u.Path[0] == '/' && u.Path[2] == ':' {
		return u.Path[1:] // a drive
	}
	return u.Path
}

// marketplaceName is what a report calls the marketplace that VS Code took a
// plugin from: "owner/repo" for one on GitHub, and the host for any other
// address, with nothing else of it. A folder on the machine has no name.
func marketplaceName(raw string) string {
	raw, _, _ = strings.Cut(strings.TrimSpace(raw), "#") // a branch or a tag
	if repoRe.MatchString(raw) {
		return raw
	}
	host := hostOf(raw)
	if u, err := url.Parse(raw); err == nil && host == "github.com" {
		if repo := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git"); repoRe.MatchString(repo) {
			return repo
		}
	}
	return host
}

// Marketplace is one known plugin marketplace. Source is "owner/repo" for a
// GitHub source, the lower-case host for a git or URL source, else "".
type Marketplace struct{ Name, Source string }

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// ReadMarketplaces reads the known marketplaces file, sorted by name.
func ReadMarketplaces(data []byte) ([]Marketplace, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	var out []Marketplace
	for _, name := range sortedKeys(doc) {
		m := asMap(doc[name])
		out = append(out, Marketplace{Name: name, Source: marketplaceSource(asMap(m["source"]))})
	}
	return out, nil
}

func marketplaceSource(src map[string]any) string {
	if src == nil {
		return ""
	}
	switch str(src["source"]) {
	case "github":
		if r := str(src["repo"]); repoRe.MatchString(r) {
			return r
		}
	case "git", "url":
		return hostOf(str(src["url"]))
	}
	return ""
}

// PluginManifest is what a plugin's manifest declares. Component paths are
// relative to the plugin root; nil means the default layout.
type PluginManifest struct {
	Name, Version              string
	Skills, Agents, Hooks, MCP []string
	InlineHooks                []Hook
	InlineMCP                  []MCPServer
	// MoreMCP is true when the manifest declares a server that is neither in
	// InlineMCP nor in a file of MCP: it has another form, or comes packaged.
	MoreMCP bool
	// Open is true for the open Agent Plugins format, whose manifest cannot
	// move a component.
	Open bool

	fields map[string]bool // the component fields the manifest has
}

// Sets reports whether the manifest has a component field, whatever it says.
func (pm PluginManifest) Sets(field string) bool { return pm.fields[field] }

// ReadPluginManifest reads a plugin manifest. A component path is kept only
// when relative, slash-separated and free of "..".
func ReadPluginManifest(data []byte, program ProgramFunc) (PluginManifest, error) {
	return HookForm{}.ReadManifest(data, program)
}

// ReadManifest is ReadPluginManifest for a client that writes its hooks in
// this form.
func (f HookForm) ReadManifest(data []byte, program ProgramFunc) (PluginManifest, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return PluginManifest{}, err
	}
	pm := PluginManifest{Name: str(doc["name"]), Version: str(doc["version"]), fields: map[string]bool{}}
	if pm.Open = strings.HasPrefix(str(doc["$schema"]), "https://agent-plugins.org/schemas/"); pm.Open {
		return pm, nil
	}
	for _, field := range []string{"skills", "agents", "hooks", "mcpServers"} {
		_, pm.fields[field] = doc[field]
	}
	pm.Skills = componentPaths(doc["skills"])
	pm.Agents = componentPaths(doc["agents"])
	pm.Hooks = componentPaths(doc["hooks"])
	if h := asMap(doc["hooks"]); h != nil {
		if inner := asMap(h["hooks"]); inner != nil {
			h = inner
		}
		pm.InlineHooks = f.Read(h, program)
	}
	servers, ok := doc["mcpServers"].([]any)
	if !ok {
		servers = []any{doc["mcpServers"]}
	}
	for _, v := range servers {
		if none(v) {
			continue
		}
		if file, ok := v.(string); ok {
			if rel, ok := cleanRel(file); ok && !packagedRe.MatchString(file) {
				pm.MCP = append(pm.MCP, rel)
			} else {
				pm.MoreMCP = true
			}
			continue
		}
		s := asMap(v)
		if s == nil {
			pm.MoreMCP = true
		}
		if inner := asMap(s["mcpServers"]); inner != nil {
			s = inner
		}
		for _, name := range sortedKeys(s) {
			d := asMap(s[name])
			if d == nil {
				pm.MoreMCP = true
				continue
			}
			pm.InlineMCP = append(pm.InlineMCP, ServerFrom(name, d))
		}
	}
	return pm, nil
}

// packagedRe matches a server that a plugin takes from a package, on disk or on
// the web, instead of declaring it.
var packagedRe = regexp.MustCompile(`(?i)^https?://|\.(mcpb|dxt)$`)

func componentPaths(v any) []string {
	var raw []string
	switch t := v.(type) {
	case string:
		raw = []string{t}
	case []any:
		raw = stringList(t)
	default:
		return nil
	}
	var out []string
	for _, p := range raw {
		if c, ok := cleanRel(p); ok {
			out = append(out, c)
		}
	}
	return out
}

func cleanRel(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") {
		return "", false
	}
	if len(p) >= 2 && p[1] == ':' {
		return "", false
	}
	var parts []string
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "..":
			return "", false
		case "", ".":
		default:
			parts = append(parts, seg)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "/"), true
}
