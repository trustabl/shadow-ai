package endpoint

import (
	"bytes"
	"errors"
	"path"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/plist"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/endpoint/internal/yamlish"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// managedPrefs is where macOS keeps managed preferences. The bundle names
// only the domain; the folder is an OS fact.
const managedPrefs = "/Library/Managed Preferences/"

// userHive is the evidence path of a user's registry hive.
const userHive = "~/NTUSER.DAT"

// claudeSrc is one settings source and the path that evidences it.
type claudeSrc struct {
	src      parts.Source
	evidence string
	env      map[string]string // the policy files it names, see toolkitEnv
}

// plistDoc reads a managed preferences plist as a map.
func (s *scanner) plistDoc(p, class string) (map[string]any, readState) {
	data, st := s.readBytes(p, class)
	if st != readOK {
		return nil, st
	}
	v, err := plist.Parse(data)
	m, ok := v.(map[string]any)
	if err != nil || !ok {
		s.fs.Count(GapUnparsed, 1)
		return nil, readFailed
	}
	return m, readOK
}

// regSettings reads a registry value that holds a settings JSON string.
func (s *scanner) regSettings(root, keyPath, value string) (map[string]any, readState) {
	reg := s.env.Registry
	if reg == nil {
		return nil, readMissing
	}
	vals, err := reg.Values(root, keyPath, value)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return nil, readMissing
		}
		switch {
		case errors.Is(err, winreg.ErrDenied):
			s.fs.Count(schema.GapReadDenied(classManaged), 1)
		case errors.Is(err, winreg.ErrCap):
			s.fs.Count(schema.GapSkippedCap, 1)
		}
		return nil, readFailed
	}
	v := strings.TrimSpace(vals[value])
	if v == "" {
		return nil, readMissing
	}
	return s.parseJSONDoc([]byte(v))
}

// claudeMachine reads the machine-wide managed sources. ok is false when any
// of them could not be read in full.
func (s *scanner) claudeMachine(p *signatures.Product) (srcs []claudeSrc, ok bool) {
	ok = true
	s.fs.Account("", "")
	prog := s.programFunc()

	// The file source: the main file, then the folder's files in name order,
	// merged into one document.
	var docs []map[string]any
	evidence := ""
	add := func(fp string, doc map[string]any) {
		docs = append(docs, doc)
		if evidence == "" && len(doc) > 0 {
			evidence = reportPath(fp, nil)
		}
	}
	for _, l := range s.layouts(p, "settings", "managed") {
		if l.ManagedSource != "file" {
			continue
		}
		fp := s.machinePath(l.Path)
		switch l.Kind {
		case "file":
			doc, st := s.readJSONDoc(fp, classManaged)
			switch st {
			case readOK:
				add(fp, doc)
			case readFailed:
				ok = false
			}
		case "folder":
			ents, err := s.fs.ReadDir(fp, classManaged)
			if err != nil {
				if !fsMissing(err) {
					ok = false
				}
				continue
			}
			for _, e := range ents {
				if e.Dir || !strings.HasSuffix(strings.ToLower(e.Name), "."+l.Format) {
					continue
				}
				child := fp + "/" + e.Name
				doc, st := s.readJSONDoc(child, classManaged)
				switch st {
				case readOK:
					add(child, doc)
				case readFailed:
					ok = false
				}
			}
		}
	}
	if len(docs) > 0 {
		if evidence == "" {
			evidence = reportPath(s.firstManagedFile(p), nil)
		}
		doc := parts.MergeFiles(docs)
		srcs = append(srcs, claudeSrc{
			src:      parts.Source{Scope: "managed", ManagedSource: "file", Settings: parts.ReadSettings(doc, prog)},
			evidence: evidence,
			env:      s.toolkitEnv(p, doc),
		})
	}

	for _, l := range s.layouts(p, "settings", "managed") {
		var doc map[string]any
		var st readState
		var ev string
		switch {
		case l.Kind == "plist" && l.Domain != "":
			fp := managedPrefs + l.Domain + ".plist"
			doc, st = s.plistDoc(fp, classManaged)
			ev = fp
		case l.Kind == "registry" && l.ManagedSource == "mdm":
			root, kp := splitKey(l.Key)
			if root != winreg.HKLM {
				continue
			}
			doc, st = s.regSettings(root, kp, l.Value)
			ev = s.registryHive()
		default:
			continue
		}
		switch st {
		case readOK:
			srcs = append(srcs, claudeSrc{
				src:      parts.Source{Scope: "managed", ManagedSource: l.ManagedSource, Settings: parts.ReadSettings(doc, prog)},
				evidence: ev,
				env:      s.toolkitEnv(p, doc),
			})
		case readFailed:
			ok = false
		}
	}
	return srcs, ok
}

// firstManagedFile is the first managed file layout's path, the evidence
// when no read file held policy.
func (s *scanner) firstManagedFile(p *signatures.Product) string {
	for _, l := range s.layouts(p, "settings", "managed") {
		if l.ManagedSource == "file" && l.Kind == "file" {
			return s.machinePath(l.Path)
		}
	}
	return ""
}

// loadedSIDs returns the profile hives loaded under HKU, lower-cased.
func (s *scanner) loadedSIDs() map[string]bool {
	out := map[string]bool{}
	if s.env.Registry == nil {
		return out
	}
	if sids, err := s.env.Registry.SubKeys(winreg.HKU, ""); err == nil {
		for _, sid := range sids {
			out[strings.ToLower(sid)] = true
		}
	}
	return out
}

func (s *scanner) claudeParts(p *signatures.Product, out *agentOut) {
	machine, machineOK := s.claudeMachine(p)
	msrcs := make([]parts.Source, len(machine))
	for i, m := range machine {
		msrcs[i] = m.src
	}
	meff := parts.Resolve(msrcs)
	for _, m := range machine {
		s.claudeSourceParts(p, nil, m, meff, out)
	}
	out.setups = append(out.setups, Setup{Client: p.ID, Claude: &meff, ManagedRead: machineOK})
	if machineOK {
		s.claudeControls(p, machine, meff, out)
	}

	loaded := s.loadedSIDs()
	homes := make([][]claudeSrc, len(s.homes))
	for i := range s.homes {
		homes[i] = s.claudeHome(p, &s.homes[i], machine, machineOK, loaded, out)
	}
	if machineOK {
		s.toolkitControls(p, machine, homes, meff, out)
	}
}

// claudeControls derives the controls a managed policy proves (spec 5.8).
func (s *scanner) claudeControls(p *signatures.Product, machine []claudeSrc, eff parts.Effective, out *agentOut) {
	evidence := ""
	for _, m := range machine {
		if m.src.Scope == "managed" && m.src.ManagedSource == eff.ManagedFrom {
			evidence = m.evidence
		}
	}
	if eff.ManagedFrom == "" || evidence == "" {
		return
	}
	blocking := map[string]bool{}
	for _, e := range p.BlockingHookEvents {
		blocking[e] = true
	}
	strength := 0
	for _, h := range eff.ManagedHooks {
		if !blocking[h.Event] || h.Program == "" || h.Program == "other" || s.isToolkit(p, h.Program) {
			continue
		}
		v := 2
		if h.Trustabl {
			v = 3
		}
		strength = max(strength, v)
	}
	target := agentKey(p)
	if strength > 0 {
		out.controls = append(out.controls, Control{Client: p.ID, Mechanism: "hooks", Target: target, Evidence: evidence, Strength: strength})
	}
	if eff.WholeToolDeny {
		out.controls = append(out.controls, Control{Client: p.ID, Mechanism: "vendor-policy", Target: target, Evidence: evidence, Strength: 2})
	}
}

// claudeSourceParts emits the settings part and the hook parts of one source.
func (s *scanner) claudeSourceParts(p *signatures.Product, h *Home, m claudeSrc, eff parts.Effective, out *agentOut) {
	st := m.src.Settings
	scope, msrc, name := m.src.Scope, m.src.ManagedSource, "user settings"
	if scope == "managed" {
		name = "managed settings"
	} else {
		msrc = ""
	}
	if st.HasPolicy {
		a := newAttrs(p.ID, "settings", scope, name)
		a["rules"] = map[string]int{"allow": st.Rules.Allow, "ask": st.Rules.Ask, "deny": st.Rules.Deny}
		if dm := strings.ToLower(st.DefaultMode); modeShape.MatchString(dm) {
			a["default_mode"] = dm
		}
		var flags []string
		if st.ShellAnyAllowed && !st.ShellAnyStopped {
			flags = append(flags, "shell_any")
		}
		if strings.EqualFold(st.DefaultMode, "bypassPermissions") {
			flags = append(flags, "approvals_off")
		}
		if len(flags) > 0 {
			a["flags"] = flags
		}
		if scope == "managed" {
			a["managed_source"] = msrc
			if st.DisableAllHooks != nil {
				a["disable_all_hooks"] = *st.DisableAllHooks
			}
			if st.AllowManagedHooksOnly != nil {
				a["allow_managed_hooks_only"] = *st.AllowManagedHooksOnly
			}
		}
		out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: m.evidence, Attrs: a})
	}
	off := eff.UserHooksOff
	if scope == "managed" {
		off = eff.HooksOff || eff.ManagedFrom != msrc
	}
	for _, hk := range st.Hooks {
		if a, ok := s.hookPart(p.ID, hk, scope, msrc, "", "", off); ok {
			out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: m.evidence, Attrs: a})
		}
	}
}

// claudeHome reads one home: its user policy, user settings, skills,
// subagents and plugins, and builds the home's effective view. It returns the
// settings sources that apply there.
func (s *scanner) claudeHome(p *signatures.Product, h *Home, machine []claudeSrc, machineOK bool, loaded map[string]bool, out *agentOut) []claudeSrc {
	s.fs.Account(h.Account, h.Path)
	prog := s.programFunc()
	homeOK := true
	var local []claudeSrc

	// A user's own policy hive, read only when the profile is loaded. An
	// unloaded profile is counted by the apps reader, not here.
	if h.SID != "" && loaded[strings.ToLower(h.SID)] {
		for _, l := range s.layouts(p, "settings", "managed") {
			root, kp := splitKey(l.Key)
			if l.Kind != "registry" || l.ManagedSource != "user_policy" || root == "" {
				continue
			}
			doc, st := s.regSettings(winreg.HKU, h.SID+`\`+kp, l.Value)
			switch st {
			case readOK:
				local = append(local, claudeSrc{
					src:      parts.Source{Scope: "managed", ManagedSource: l.ManagedSource, Settings: parts.ReadSettings(doc, prog)},
					evidence: userHive,
					env:      s.toolkitEnv(p, doc),
				})
			case readFailed:
				homeOK = false
			}
		}
	}
	for _, l := range s.layouts(p, "settings", "user") {
		fp := s.homePath(*h, l.Path)
		if doc, st := s.readJSONDoc(fp, classConfig); st == readOK {
			local = append(local, claudeSrc{
				src:      parts.Source{Scope: "user", Settings: parts.ReadSettings(doc, prog)},
				evidence: reportPath(fp, h),
				env:      s.toolkitEnv(p, doc),
			})
		}
	}

	all := append(append([]claudeSrc{}, machine...), local...)
	srcs := make([]parts.Source, len(all))
	for i, m := range all {
		srcs[i] = m.src
	}
	eff := parts.Resolve(srcs)
	for _, m := range local {
		s.claudeSourceParts(p, h, m, eff, out)
	}
	out.setups = append(out.setups, Setup{Client: p.ID, Home: h, Claude: &eff, ManagedRead: machineOK && homeOK})

	hooksOff := eff.UserHooksOff
	for _, l := range s.layouts(p, "skill", "user") {
		for _, fp := range s.glob(s.homePath(*h, l.Path), classConfig) {
			s.addSkill(p, h, fp, "user", "", reportPath(fp, h), classConfig, hooksOff, out)
		}
	}
	for _, l := range s.layouts(p, "subagent", "user") {
		for _, fp := range s.glob(s.homePath(*h, l.Path), classConfig) {
			s.addSubagent(p, h, fp, "user", "", reportPath(fp, h), classConfig, out)
		}
	}
	s.claudePlugins(p, h, all, eff, out)
	return all
}

// headBytes is how much of a markdown file is read for its frontmatter.
const headBytes = 64 << 10

// readHead reads the head of a markdown file with frontmatter. A block that
// opens but does not close inside the head is counted as a size cap, not
// passed off as a file with no frontmatter.
func (s *scanner) readHead(fp, class string) ([]byte, bool) {
	data, err := s.fs.ReadHead(fp, class, headBytes)
	if err != nil {
		return nil, false
	}
	if len(data) >= headBytes && opensFrontmatter(data) {
		if _, closed := yamlish.Frontmatter(data); !closed {
			s.fs.Count(schema.GapSkippedCap, 1)
		}
	}
	return data, true
}

// opensFrontmatter reports whether the first line is the "---" fence.
func opensFrontmatter(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	line, _, _ := bytes.Cut(data, []byte("\n"))
	return string(bytes.TrimRight(line, " \t\r")) == "---"
}

func (s *scanner) addSkill(p *signatures.Product, h *Home, fp, scope, plugin, evidence, class string, hooksOff bool, out *agentOut) {
	data, ok := s.readHead(fp, class)
	if !ok {
		return
	}
	fallback := path.Base(path.Dir(fp))
	sk, err := parts.ReadSkill(data, fallback, s.programFunc())
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
	}
	name := sk.Name
	if !validLabel(name, 200) {
		name = fallback
		if !s.keepLabel(name, 200) {
			return
		}
	}
	a := newAttrs(p.ID, "skill", scope, name)
	if tools := s.keepTools(sk.Tools); len(tools) > 0 {
		a["tools"] = tools
	}
	if sk.ShellAny {
		a["flags"] = []string{"shell_any"}
	}
	if plugin != "" {
		a["plugin"] = plugin
	}
	out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: evidence, Attrs: a})
	for _, hk := range sk.Hooks {
		if ha, ok := s.hookPart(p.ID, hk, "skill", "", name+" ", plugin, hooksOff); ok {
			out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: evidence, Attrs: ha})
		}
	}
}

func (s *scanner) addSubagent(p *signatures.Product, h *Home, fp, scope, plugin, evidence, class string, out *agentOut) {
	data, ok := s.readHead(fp, class)
	if !ok {
		return
	}
	fallback := strings.TrimSuffix(path.Base(fp), path.Ext(fp))
	sa, err := parts.ReadSubagent(data, fallback)
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
	}
	name := sa.Name
	if !validLabel(name, 200) {
		name = fallback
		if !s.keepLabel(name, 200) {
			return
		}
	}
	a := newAttrs(p.ID, "subagent", scope, name)
	if tools := s.keepTools(sa.Tools); len(tools) > 0 {
		a["tools"] = tools
	}
	if sa.Model != "" && s.keepLabel(sa.Model, 128) {
		a["model"] = sa.Model
	}
	if plugin != "" {
		a["plugin"] = plugin
	}
	out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: evidence, Attrs: a})
}

// pluginEnabled finds a plugin's enabled flag: the winning managed source
// first, then the user's settings. nil when neither says.
func pluginEnabled(all []claudeSrc, eff parts.Effective, key string) *bool {
	var lists []map[string]bool
	for _, m := range all {
		if m.src.Scope == "managed" && m.src.ManagedSource == eff.ManagedFrom && m.src.Settings.HasPolicy {
			lists = append(lists, m.src.Settings.EnabledPlugins)
			break
		}
	}
	for _, m := range all {
		if m.src.Scope == "user" {
			lists = append(lists, m.src.Settings.EnabledPlugins)
		}
	}
	for _, l := range lists {
		if v, ok := l[key]; ok {
			return &v
		}
	}
	return nil
}

// insideDir reports whether p is below dir, compared without regard to case
// or slash direction, and free of ".." segments.
func insideDir(p, dir string) bool {
	fp := foldPath(p)
	for _, seg := range strings.Split(fp, "/") {
		if seg == ".." {
			return false
		}
	}
	return strings.HasPrefix(fp, foldPath(dir)+"/")
}

// claudePlugins reads a home's installed plugins and what they bundle.
func (s *scanner) claudePlugins(p *signatures.Product, h *Home, all []claudeSrc, eff parts.Effective, out *agentOut) {
	pl := s.layouts(p, "plugins", "user")
	if len(pl) == 0 {
		return
	}
	listPath := s.homePath(*h, pl[0].Path)
	evidence := reportPath(listPath, h)
	root := path.Dir(listPath)
	data, st := s.readBytes(listPath, classPlugins)
	if st != readOK {
		return
	}
	installed, err := parts.ReadInstalledPlugins(data)
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
		return
	}
	sources := map[string]string{}
	for _, ml := range s.layouts(p, "marketplaces", "user") {
		md, mst := s.readBytes(s.homePath(*h, ml.Path), classPlugins)
		if mst != readOK {
			continue
		}
		mkts, merr := parts.ReadMarketplaces(md)
		if merr != nil {
			s.fs.Count(GapUnparsed, 1)
			continue
		}
		for _, m := range mkts {
			if _, dup := sources[m.Name]; !dup {
				sources[m.Name] = m.Source
			}
		}
	}

	for _, ip := range installed {
		if ip.InstallPath != "" && !insideDir(ip.InstallPath, root) {
			s.fs.Count(GapOutside, 1)
			continue
		}
		if !s.keepLabel(ip.Name, 200) {
			continue
		}
		scope := "user"
		if ip.Scope == "project" || ip.Scope == "local" {
			scope = "project"
		}
		a := newAttrs(p.ID, "plugin", scope, ip.Name)
		if ip.Version != "" {
			if validVersion(ip.Version) {
				a["version"] = ip.Version
			} else {
				s.fs.Count(GapLabel, 1)
			}
		}
		if ip.Marketplace != "" && s.keepLabel(ip.Marketplace, 128) {
			a["marketplace"] = ip.Marketplace
			if src := sources[ip.Marketplace]; src != "" && s.keepLabel(src, 128) {
				a["marketplace_source"] = src
			}
		}
		key := ip.Name
		if ip.Marketplace != "" {
			key += "@" + ip.Marketplace
		}
		en := pluginEnabled(all, eff, key)
		if en != nil {
			a["enabled"] = *en
		}
		out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: evidence, Attrs: a})
		if ip.InstallPath != "" {
			off := eff.HooksOff || eff.UserHooksOff && !pluginForced(all, eff, key) || (en != nil && !*en)
			s.pluginComponents(p, h, ip, strings.TrimRight(strings.ReplaceAll(ip.InstallPath, `\`, "/"), "/"), evidence, off, out)
		}
	}
}

// uniqueSorted returns a sorted copy without repeats.
func uniqueSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// pluginComponents reads what one installed plugin bundles: skills,
// subagents, hooks and MCP servers.
func (s *scanner) pluginComponents(p *signatures.Product, h *Home, ip parts.InstalledPlugin, root, evidence string, off bool, out *agentOut) {
	prog := s.pluginPrograms(p, ip)
	var man parts.PluginManifest
	if data, st := s.readBytes(root+"/.claude-plugin/plugin.json", classPlugins); st == readOK {
		m, err := parts.ReadPluginManifest(data, prog)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
		} else {
			man = m
		}
	}

	skillPats := []string{root + "/skills/*/SKILL.md"}
	for _, d := range man.Skills {
		skillPats = append(skillPats, root+"/"+d+"/*/SKILL.md", root+"/"+d+"/SKILL.md")
	}
	var skills []string
	for _, pat := range skillPats {
		skills = append(skills, s.glob(pat, classPlugins)...)
	}
	for _, fp := range uniqueSorted(skills) {
		s.addSkill(p, h, fp, "plugin", ip.Name, evidence, classPlugins, off, out)
	}

	agentPats := []string{root + "/agents/*.md"}
	for _, d := range man.Agents {
		if strings.HasSuffix(strings.ToLower(d), ".md") {
			agentPats = append(agentPats, root+"/"+d)
		} else {
			agentPats = append(agentPats, root+"/"+d+"/*.md")
		}
	}
	var agents []string
	for _, pat := range agentPats {
		agents = append(agents, s.glob(pat, classPlugins)...)
	}
	for _, fp := range uniqueSorted(agents) {
		s.addSubagent(p, h, fp, "plugin", ip.Name, evidence, classPlugins, out)
	}

	hookFiles := []string{root + "/hooks/hooks.json"}
	for _, d := range man.Hooks {
		hookFiles = append(hookFiles, root+"/"+d)
	}
	hooks := append([]parts.Hook{}, man.InlineHooks...)
	for _, fp := range uniqueSorted(hookFiles) {
		data, st := s.readBytes(fp, classPlugins)
		if st != readOK {
			continue
		}
		hs, err := parts.ReadHooksFile(data, prog)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
			continue
		}
		hooks = append(hooks, hs...)
	}
	for _, hk := range hooks {
		if a, ok := s.hookPart(p.ID, hk, "plugin", "", "", ip.Name, off); ok {
			out.parts = append(out.parts, Part{Client: p.ID, Home: h, Evidence: evidence, Attrs: a})
		}
	}

	// MCP servers: the client's project-scope config location, under the
	// plugin root, plus any file or inline servers the manifest declares.
	for _, c := range s.bundle.MCPConfigs {
		if c.Client != p.ID || c.Scope != "project" {
			continue
		}
		files := []string{root + "/" + c.Path}
		for _, d := range man.MCP {
			files = append(files, root+"/"+d)
		}
		for _, fp := range uniqueSorted(files) {
			data, st := s.readBytes(fp, classPlugins)
			if st != readOK {
				continue
			}
			doc, err := decodeMCP(data, c.Format)
			if err != nil {
				s.fs.Count(GapUnparsed, 1)
				continue
			}
			for _, srv := range parts.MCPServers(doc, c.Key) {
				if u, keep := s.mcpUse(c.Client, h, evidence, srv); keep {
					out.uses = append(out.uses, u)
				}
			}
		}
		for _, srv := range man.InlineMCP {
			if u, keep := s.mcpUse(c.Client, h, evidence, srv); keep {
				out.uses = append(out.uses, u)
			}
		}
		break
	}
}
