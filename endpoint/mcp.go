package endpoint

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/internal/tomlish"
	"github.com/trustabl/shadow-ai/endpoint/internal/yamlish"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/internal/servername"
	"github.com/trustabl/shadow-ai/signatures"
)

// Path classes for read_denied gaps.
const (
	classConfig  = "config"
	classManaged = "managed"
	classPlugins = "plugins"
)

// MCPUse is one MCP server a client declares. Only the declared identity is
// kept (see parts.MCPServer), never its environment, headers or arguments.
type MCPUse struct {
	Client string // the bundle's client id
	Home   *Home  // nil for a machine-wide config
	Config string // config path in report form
	Server parts.MCPServer
}

// decodeMCP decodes an MCP config by its declared format. An empty JSON file
// has no server in it, and is no damage: VS Code makes one by itself.
func decodeMCP(data []byte, format string) (any, error) {
	if strings.HasPrefix(format, "json") && jsonc.Blank(data) {
		return nil, nil
	}
	switch format {
	case "json":
		var v any
		err := json.Unmarshal(data, &v)
		return v, err
	case "jsonc":
		return jsonc.Decode(data)
	case "json5":
		return jsonc.Decode5(data)
	case "toml":
		return tomlish.Parse(data)
	case "yaml":
		return yamlish.Parse(data)
	}
	return nil, errors.New("unknown format")
}

// mcpGroup is the MCP configs of the bundle that name the same file: they
// differ in the key they read, so the file is decoded once for all of them.
type mcpGroup struct {
	scope, path, format string
	cfgs                []signatures.MCPConfig
}

// mcpConfigs reads every user and managed MCP config of the bundle. A server
// whose launched package the bundle knows also gives a Finding.
func (s *scanner) mcpConfigs() ([]MCPUse, []Finding) {
	var uses []MCPUse
	var finds []Finding
	seen := map[MCPUse]bool{}
	foundAt := map[string]bool{}

	// A file is decoded, every key of it is read, and the decoded document
	// is dropped before the next file.
	one := func(g mcpGroup, fp string, h *Home, class string) {
		data, err := s.fs.ReadFile(fp, class)
		if err != nil {
			return
		}
		doc, err := decodeMCP(data, g.format)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
			return
		}
		cfg := reportPath(fp, h)
		for _, c := range g.cfgs {
			for _, srv := range parts.MCPServers(doc, c.Key, c.Types...) {
				u, keep := s.mcpUse(c.Client, h, cfg, srv)
				if !keep || seen[u] {
					continue
				}
				seen[u] = true
				uses = append(uses, u)
				if f, ok := s.mcpFinding(u); ok {
					k := f.Product.ID + "\x00" + u.Config + "\x00" + homeKey(u.Home)
					if !foundAt[k] {
						foundAt[k] = true
						finds = append(finds, f)
					}
				}
			}
		}
	}

	var groups []*mcpGroup
	index := map[[3]string]*mcpGroup{}
	for _, c := range s.bundle.MCPConfigs {
		if !osMatches(c.OS, s.env.OS) {
			continue
		}
		k := [3]string{c.Scope, c.Path, c.Format}
		g := index[k]
		if g == nil {
			g = &mcpGroup{scope: c.Scope, path: c.Path, format: c.Format}
			index[k] = g
			groups = append(groups, g)
		}
		g.cfgs = append(g.cfgs, c)
	}

	for _, g := range groups {
		switch g.scope {
		case "user":
			for i := range s.homes {
				h := &s.homes[i]
				s.fs.Account(h.Account, h.Path)
				for _, fp := range s.glob(s.homePath(*h, g.path), classConfig) {
					one(*g, fp, h, classConfig)
				}
			}
		case "managed":
			s.fs.Account("", "")
			for _, fp := range s.glob(s.machinePath(g.path), classManaged) {
				one(*g, fp, nil, classManaged)
			}
		}
	}
	return uses, finds
}

// mcpUse builds a use, dropping a server whose name is not a valid label. One with a
// name that no touch can hold is kept, because the agent still reaches it.
func (s *scanner) mcpUse(client string, h *Home, cfg string, srv parts.MCPServer) (MCPUse, bool) {
	if !validLabel(srv.Name, 128) {
		s.fs.Count(GapLabel, 1)
		return MCPUse{}, false
	}
	if servername.Token(srv.Name) == "" {
		s.fs.Count(GapLabel, 1)
	}
	return MCPUse{Client: client, Home: h, Config: cfg, Server: srv}, true
}

// mcpFinding turns a server that launches a package the bundle knows into a
// finding, with the config as its evidence.
func (s *scanner) mcpFinding(u MCPUse) (Finding, bool) {
	if u.Server.Package == "" {
		return Finding{}, false
	}
	var kind string
	switch strings.ToLower(u.Server.Launcher) {
	case "npx":
		kind = signatures.RowNPM
	case "uvx", "pipx":
		kind = signatures.RowPython
	default:
		return Finding{}, false
	}
	m, ok := s.bundle.Match(signatures.Row{Kind: kind, Name: u.Server.Package})
	if !ok {
		return Finding{}, false
	}
	return Finding{Product: m.Product, Home: u.Home, Evidence: appEvidence("file", "path", u.Config)}, true
}

// fsMissing reports whether err means the file is simply not there.
func fsMissing(err error) bool { return errors.Is(err, safefs.ErrNotExist) }

func homeKey(h *Home) string {
	if h == nil {
		return ""
	}
	return h.Account + "\x00" + h.Path
}
