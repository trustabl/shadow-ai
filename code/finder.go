package code

import (
	"bytes"
	"context"
	"encoding/json"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// maxLinkKeys is how many image keys, and how many ARNs, one repo keeps; an
// observation holds 32 and only image keys are reported.
const maxLinkKeys = 30

// Finding is what the light finder saw in one repo: names, paths and keys
// only, never file contents.
type Finding struct {
	Frameworks     []FrameworkHit
	MCPConfigs     []MCPConfigFile
	Setups         []SetupFiles
	A2ACards       []string
	LinkKeys       []string
	CodeOwnersPath string
	// InTests is true when a test file shows an agent framework or an agent card.
	// Frameworks and A2ACards leave out what only test files show.
	InTests     bool
	Files       int
	SkippedDirs int
	Gaps        []string

	// WorkflowAgents are the agents the repo's workflow files start. They are
	// read here in full, so they do not make the repo a candidate.
	WorkflowAgents []Agent

	toolkits toolkitSigns
}

// FrameworkHit is an agent framework and the file with the smallest path that shows it,
// of those that are not tests.
type FrameworkHit struct {
	ID, Kind, Path, Language string
}

// MCPConfigFile is an MCP client config found at the repo root. ServersRead is
// false when it can hold more servers than Servers names.
type MCPConfigFile struct {
	Path, Client string
	Servers      []string
	ServersRead  bool
}

// SetupFiles lists the files of one coding-agent client's setup.
type SetupFiles struct {
	Client string
	Paths  []string
}

// Candidate reports whether the repo may hold agents outside its tests.
func (f *Finding) Candidate() bool {
	return len(f.Frameworks) > 0 || len(f.MCPConfigs) > 0 || len(f.Setups) > 0 || len(f.A2ACards) > 0
}

// candidateFile picks the file a lead points at: the smallest path among the
// framework hits, else setup files, MCP configs, then A2A cards. It returns an
// empty path when the repo is not a candidate.
func (f *Finding) candidateFile() (p, framework, language string) {
	for _, h := range f.Frameworks {
		if p == "" || h.Path < p {
			p, framework, language = h.Path, h.ID, h.Language
		}
	}
	if p != "" {
		return p, framework, language
	}
	for _, s := range f.Setups {
		for _, sp := range s.Paths {
			if p == "" || sp < p {
				p = sp
			}
		}
	}
	if p != "" {
		return p, "", ""
	}
	for _, m := range f.MCPConfigs {
		if p == "" || m.Path < p {
			p = m.Path
		}
	}
	if p != "" {
		return p, "", ""
	}
	for _, c := range f.A2ACards {
		if p == "" || c < p {
			p = c
		}
	}
	return p, "", ""
}

// agentFramework returns the agent framework with the smallest path. An MCP SDK is none: with
// it a repo makes a server, or uses one.
func (f *Finding) agentFramework() (hit FrameworkHit, ok bool) {
	for _, h := range f.Frameworks {
		if h.Kind == "agent_framework" && (!ok || h.Path < hit.Path) {
			hit, ok = h, true
		}
	}
	return hit, ok
}

type setupPattern struct {
	client, pattern string
}

type mcpPattern struct {
	client, pattern, format, key string
	types                        []string
}

var codeOwnersOrder = []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS", ".gitlab/CODEOWNERS"}

var lockFiles = map[string]bool{"package-lock.json": true, "npm-shrinkwrap.json": true, "pnpm-lock.yaml": true}

func isA2ACard(rel string) bool {
	return strings.HasSuffix(rel, ".well-known/agent.json") ||
		strings.HasSuffix(rel, ".well-known/agent-card.json") ||
		path.Base(rel) == "agent-card.json"
}

func isDockerfile(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	return base == "dockerfile" || base == "containerfile" ||
		strings.HasPrefix(base, "dockerfile.") || strings.HasSuffix(base, ".dockerfile")
}

func isDeployFile(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	if lockFiles[base] {
		return false
	}
	if isDockerfile(rel) {
		return true
	}
	switch path.Ext(base) {
	case ".yaml", ".yml", ".json", ".tf":
		return true
	}
	return false
}

// isDiscoverReport reports whether a JSON file is a report this tool wrote,
// kept in the repo under any folder name. It names the images and ARNs other
// sources saw at run time; read as a deploy file, it would link every agent
// in the repo to them on the next run.
func isDiscoverReport(rel string, data []byte) bool {
	if path.Ext(strings.ToLower(rel)) != ".json" || !bytes.Contains(data, []byte(`"`+ToolName+`"`)) {
		return false
	}
	var head struct {
		Tool struct {
			Name string `json:"name"`
		} `json:"tool"`
	}
	return json.Unmarshal(data, &head) == nil && head.Tool.Name == ToolName
}

// find walks one repo and reports what it may hold, within lim.
func find(ctx context.Context, root string, b *signatures.Bundle, lim Limits) (*Finding, error) {
	g := gaps{}
	r := newRepoFS(root, lim, g)

	var layouts []setupPattern
	var mcps []mcpPattern
	if b != nil {
		for _, p := range b.Products {
			for _, l := range p.Layouts {
				if (l.Scope == "project" || l.Scope == "local") && l.Kind == "file" && l.Path != "" {
					layouts = append(layouts, setupPattern{p.ID, l.Path})
				}
			}
		}
		for _, m := range b.MCPConfigs {
			if m.Scope == "project" && m.Path != "" {
				mcps = append(mcps, mcpPattern{m.Client, m.Path, m.Format, m.Key, m.Types})
			}
		}
	}

	f := &Finding{}
	frameworks := map[string]FrameworkHit{}
	setups := map[string]map[string]bool{}
	keys := map[string]bool{}
	owners := map[string]bool{}
	workflows := 0
	addSetup := func(client, rel string) {
		if setups[client] == nil {
			setups[client] = map[string]bool{}
		}
		setups[client][rel] = true
	}
	addFramework := func(fw *signatures.Framework, rel, lang string) {
		if inTests(rel) {
			f.InTests = true
			return
		}
		if h, ok := frameworks[fw.ID]; !ok || rel < h.Path {
			frameworks[fw.ID] = FrameworkHit{ID: fw.ID, Kind: fw.Kind, Path: rel, Language: lang}
		}
	}

	st, err := r.walk(ctx, func(rel string, size int64) {
		for _, c := range codeOwnersOrder {
			if rel == c {
				owners[rel] = true
			}
		}
		if isA2ACard(rel) {
			if inTests(rel) {
				f.InTests = true
			} else {
				f.A2ACards = append(f.A2ACards, rel)
			}
		}
		for _, l := range layouts {
			if ok, _ := path.Match(l.pattern, rel); ok {
				addSetup(l.client, rel)
			}
		}
		var matched []mcpPattern
		for _, m := range mcps {
			if ok, _ := path.Match(m.pattern, rel); ok {
				matched = append(matched, m)
				addSetup(m.client, rel)
			}
		}

		if isProjectFile(rel) {
			f.toolkits.addFolder(rel)
		}
		manifest := isManifest(rel)
		language := importLanguage(rel)
		if language != "" && !manifest {
			if data, ok := r.readHead(rel, lim.MaxSourceBytes); ok {
				for _, fw := range scanImports(data, language, b) {
					addFramework(fw, rel, language)
					f.toolkits.addCode(b, fw, rel, language, data)
				}
			}
		}
		if !manifest && len(matched) == 0 && !isDeployFile(rel) {
			return
		}
		data, ok := r.read(rel, lim.MaxFileBytes)
		if manifest && ok && b != nil {
			eco, names := manifestPackages(rel, data)
			for _, n := range names {
				if fw, found := b.FrameworkByPackage(eco, n); found {
					addFramework(fw, rel, ecosystemLanguage(eco))
					f.toolkits.addPackage(b, fw, rel, ecosystemLanguage(eco))
				}
			}
		}
		for i, m := range matched {
			mc := MCPConfigFile{Path: rel, Client: m.client}
			if ok {
				mc.Servers, mc.ServersRead = mcpServerNames(data, m.format, m.key, m.types...)
			}
			// A client can keep its servers in two places in one file.
			if i > 0 && matched[i-1].client == m.client {
				last := &f.MCPConfigs[len(f.MCPConfigs)-1]
				last.Servers = append(last.Servers, mc.Servers...)
				slices.Sort(last.Servers)
				last.Servers = slices.Compact(last.Servers)
				last.ServersRead = last.ServersRead && mc.ServersRead && len(last.Servers) <= maxServerNames
				last.Servers = last.Servers[:min(len(last.Servers), maxServerNames)]
				continue
			}
			f.MCPConfigs = append(f.MCPConfigs, mc)
		}
		if isWorkflow(rel) && b != nil {
			g.add(GapWorkflowScriptsNotRead)
			workflows++
			read := false
			if ok && workflows <= maxWorkflowFiles {
				var agents []Agent
				agents, read = workflowAgents(rel, data, b)
				f.WorkflowAgents = append(f.WorkflowAgents, agents...)
			}
			if !read {
				g.add(GapWorkflowFilesNotRead)
			}
		}
		if ok && isDeployFile(rel) && !isDiscoverReport(rel, data) {
			// A digest in a Dockerfile names a base or build image, never the
			// image the repo deploys, so only deploy files give image keys.
			for _, k := range linkKeys(data, !isDockerfile(rel)) {
				keys[k] = true
			}
			if b != nil {
				f.toolkits.addPolicy(b, rel, data)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	f.Files, f.SkippedDirs = st.Files, st.SkippedDirs
	f.toolkits.sort()

	for _, h := range frameworks {
		f.Frameworks = append(f.Frameworks, h)
	}
	sort.Slice(f.Frameworks, func(i, j int) bool { return f.Frameworks[i].ID < f.Frameworks[j].ID })
	sort.Slice(f.MCPConfigs, func(i, j int) bool {
		if f.MCPConfigs[i].Path != f.MCPConfigs[j].Path {
			return f.MCPConfigs[i].Path < f.MCPConfigs[j].Path
		}
		return f.MCPConfigs[i].Client < f.MCPConfigs[j].Client
	})
	for client, set := range setups {
		s := SetupFiles{Client: client}
		for p := range set {
			s.Paths = append(s.Paths, p)
		}
		sort.Strings(s.Paths)
		f.Setups = append(f.Setups, s)
	}
	sort.Slice(f.Setups, func(i, j int) bool { return f.Setups[i].Client < f.Setups[j].Client })
	sort.Strings(f.A2ACards)
	assignIDs(f.WorkflowAgents)
	// Images and ARNs are capped apart, so ARNs (never reported) cannot push
	// image keys out.
	var images, arns []string
	for k := range keys {
		if strings.HasPrefix(k, "image:") {
			images = append(images, k)
		} else {
			arns = append(arns, k)
		}
	}
	for _, list := range []*[]string{&images, &arns} {
		sort.Strings(*list)
		if len(*list) > maxLinkKeys {
			*list = (*list)[:maxLinkKeys]
			g.add(schema.GapSkippedCap)
		}
		f.LinkKeys = append(f.LinkKeys, *list...)
	}
	sort.Strings(f.LinkKeys)
	for _, c := range codeOwnersOrder {
		if owners[c] {
			f.CodeOwnersPath = c
			break
		}
	}
	f.Gaps = g.list()
	return f, nil
}
