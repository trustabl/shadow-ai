package endpoint

import (
	"errors"
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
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

	add := func(client string, h *Home, cfg string, srv parts.MCPServer) {
		u, keep := s.mcpUse(client, h, cfg, srv)
		if !keep || seen[u] {
			return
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

	// A file is decoded, every key of it is read, and the decoded document
	// is dropped before the next file.
	one := func(g mcpGroup, fp string, h *Home, class string) {
		cfg := reportPath(fp, h)
		if g.format == "mcpb" {
			if srv, ok := s.desktopExtension(fp, class); ok {
				// The folder of an extension can hold the name of its author, so the
				// report gets the one that holds them all.
				for _, c := range g.cfgs {
					add(c.Client, h, path.Dir(path.Dir(cfg)), srv)
				}
			}
			return
		}
		data, err := s.fs.ReadFile(fp, class)
		if err != nil {
			return
		}
		doc, err := parts.DecodeMCP(data, g.format)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
			return
		}
		for _, c := range g.cfgs {
			servers, whole := parts.MCPServers(doc, c.Key, c.Types...)
			if !whole {
				s.fs.Count(GapLabel, 1)
			}
			for _, srv := range servers {
				add(c.Client, h, cfg, srv)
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

// desktopExtension reads one installed extension of the Claude desktop app. ok is false for
// one that is turned off or that cannot be read. The app keeps whether an extension is on in
// a file of its own, in a folder beside the one that holds them all, and takes one without
// that file for turned off. When the file is there and the scan cannot open it, the
// extension is listed, because it may be on.
func (s *scanner) desktopExtension(manifest, class string) (srv parts.MCPServer, ok bool) {
	dir := path.Dir(manifest)
	set, err := s.fs.ReadFile(path.Dir(dir)+" Settings/"+path.Base(dir)+".json", class)
	if fsMissing(err) {
		return srv, false
	}
	if err == nil {
		on, err := parts.ExtensionOn(set)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
		}
		if !on {
			return srv, false
		}
	}
	data, err := s.fs.ReadFile(manifest, class)
	if err != nil {
		return srv, false
	}
	srv, ok, err = parts.DesktopExtension(data, s.env.OS, func(name string) bool {
		return validLabel(name, 128) && servername.Token(name) != ""
	})
	switch {
	case err != nil:
		s.fs.Count(GapUnparsed, 1)
	case !ok:
		s.fs.Count(GapLabel, 1)
	}
	return srv, ok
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
