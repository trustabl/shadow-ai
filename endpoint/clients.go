package endpoint

import (
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/safefs"
	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// This file holds what the readers of Codex, Copilot, Cursor and Gemini CLI
// share. The files they read are untrusted: each one, each list and each
// folder has a limit, and what is over it is counted as not read.

// partLimits bound what the readers of a client's parts take in.
type partLimits struct {
	file  int64 // bytes of one settings, hooks, policy or manifest file
	depth int   // folders a "**" is followed down
	names int   // files or folders that one list in a file names
	rules int   // rules kept of the policy files of one place
	parts int   // parts kept of one client in one home, or machine-wide
	homes int   // parts kept of all homes together
}

// A report holds 1,000 observations, so no client has more parts to show.
var defaultPartLimits = partLimits{file: 1 << 20, depth: 5, names: 100, rules: 20_000, parts: schema.MaxObservations, homes: 20_000}

// tally counts what is kept of each client in each home, parts or servers.
// Each has a share of its own, so what one person leaves in a folder cannot
// push out the parts of another client, or those of the machine.
type tally struct {
	each  map[share]int
	homes int
}

type share struct {
	client string
	home   *Home
}

// take counts one more for w, when it fits.
func (t *tally) take(w where, lim partLimits) bool {
	k := share{w.p.ID, w.h}
	if t.each[k] >= lim.parts || w.h != nil && t.homes >= lim.homes {
		return false
	}
	if t.each == nil {
		t.each = map[share]int{}
	}
	t.each[k]++
	if w.h != nil {
		t.homes++
	}
	return true
}

// where says which agent a part belongs to, and where it was found.
type where struct {
	p        *signatures.Product
	h        *Home  // nil for the whole machine
	scope    string // managed, user, project or plugin
	managed  string // the managed source, for the settings and hooks of a machine
	plugin   string // the plugin that brings the part
	evidence string // path in report form
	class    string // path class for a refused read
}

// at is the same place with another file as its evidence.
func (w where) at(fp string) where {
	w.evidence = reportPath(fp, w.h)
	return w
}

// machineWide is the place of a part every person on the machine gets.
func machineWide(p *signatures.Product, managedSource string) where {
	return where{p: p, scope: "managed", managed: managedSource, class: classManaged}
}

// ofPerson is the place of a part in one home.
func ofPerson(p *signatures.Product, h *Home) where {
	return where{p: p, h: h, scope: "user", class: classConfig}
}

// clientRules is what a client makes of the files in one home. A nil func
// switches nothing off.
type clientRules struct {
	skill    parts.SkillForm
	skillOff func(name, file string) bool

	agentTools  bool   // the head of a subagent limits its tools
	agentHead   bool   // a file with no head, or named _x, is not a subagent
	agentSuffix string // the end of a file's name that is no part of the subagent's
	agentOff    func(name string) bool

	hooks    parts.HookForm
	hooksOff bool // no hook of a person runs
}

// addPart keeps a part, up to the limits.
func (s *scanner) addPart(w where, a schema.Attributes, out *agentOut) {
	if !out.partTally.take(w, s.limits) {
		s.fs.Count(schema.GapSkippedCap, 1)
		return
	}
	out.parts = append(out.parts, Part{Client: w.p.ID, Home: w.h, Evidence: w.evidence, Attrs: a})
}

// complete runs read and reports whether everything it came to was read. A
// label a report cannot hold is not a file that was missed.
func (s *scanner) complete(read func()) bool {
	missed := func() int {
		n := 0
		for code, c := range s.fs.Gaps() {
			if code != GapLabel {
				n += c
			}
		}
		return n
	}
	before := missed()
	read()
	return missed() == before && !s.fs.Expired()
}

// managed runs read, which reads what the machine says about a client. all is
// true when everything it came to was read, and held when no person can change
// a file it read. A control needs both.
func (s *scanner) managed(read func()) (all, held bool) {
	before := s.loose
	all = s.complete(read)
	return all, s.loose == before
}

// adminOnly reports whether only an administrator can change a file, or what
// is in a folder. When that cannot be told, it is counted and the answer is no.
func (s *scanner) adminOnly(fp string) bool {
	if s.env.AdminOnly == nil {
		return true
	}
	only, err := s.env.AdminOnly(s.fs.Real(fp))
	if err != nil {
		s.fs.Count(schema.GapReadDenied(classManaged), 1)
	}
	return only && err == nil
}

// noteManaged counts a managed file that a person can change.
func (s *scanner) noteManaged(fp, class string) {
	if class == classManaged && !s.adminOnly(fp) {
		s.loose++
	}
}

// few keeps the first names of a list in a file, each once, up to the limit.
func (s *scanner) few(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range names {
		if seen[name] {
			continue
		}
		if len(out) >= s.limits.names {
			s.fs.Count(schema.GapSkippedCap, 1)
			break
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// fewPlaces keeps the lists of a plugin's manifest within the limit.
func (s *scanner) fewPlaces(man parts.PluginManifest) parts.PluginManifest {
	for _, list := range []*[]string{&man.Skills, &man.Agents, &man.Hooks, &man.MCP} {
		*list = s.few(*list)
	}
	return man
}

// readSmall reads a whole file that somebody writes by hand. A larger one is
// counted, not cut.
func (s *scanner) readSmall(fp, class string) ([]byte, readState) {
	data, err := s.fs.ReadHead(fp, class, s.limits.file+1)
	switch {
	case errors.Is(err, safefs.ErrNotExist):
		return nil, readMissing
	case errors.Is(err, safefs.ErrSkipped), errors.Is(err, safefs.ErrDenied), errors.Is(err, safefs.ErrDeadline):
		return nil, readFailed // counted by safefs
	case err != nil:
		s.fs.Count(schema.GapReadDenied(class), 1)
		return nil, readFailed
	case int64(len(data)) > s.limits.file:
		s.fs.Count(schema.GapSkippedCap, 1)
		return nil, readFailed
	}
	s.noteManaged(fp, class)
	return data, readOK
}

// readSmallJSON reads such a file as one JSON object, comments allowed.
func (s *scanner) readSmallJSON(fp, class string) (map[string]any, readState) {
	data, st := s.readSmall(fp, class)
	if st != readOK {
		return nil, st
	}
	return s.parseJSONDoc(data)
}

// place is a layout's path on this machine: in the home of w, or machine-wide.
func (s *scanner) place(w where, tmpl string) string {
	if w.h == nil {
		return s.machinePath(tmpl)
	}
	return s.homePath(*w.h, tmpl)
}

// files lists the regular files a layout's path names. A "**" stands for any
// number of folders, or none, down to a limit. A name that starts with a dot
// is left out, and so is node_modules: neither holds what a person wrote. A
// link is counted, not followed.
func (s *scanner) files(pattern, class string) []string {
	var out []string
	root, name, nested := strings.Cut(pattern, "/**/")
	if !nested {
		for _, fp := range s.glob(pattern, class) {
			if e, err := s.fs.Stat(fp); err == nil && e.Regular {
				out = append(out, fp)
			}
		}
		return out
	}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		ents, err := s.fs.ReadDir(dir, class)
		if err != nil {
			return
		}
		for _, e := range ents {
			match, _ := path.Match(name, e.Name)
			switch {
			case strings.HasPrefix(e.Name, "."), e.Name == "node_modules":
			case e.Link:
				s.fs.Count(safefs.GapLink, 1)
			case e.Dir && depth >= s.limits.depth:
				s.fs.Count(schema.GapSkippedCap, 1)
			case e.Dir:
				walk(dir+"/"+e.Name, depth+1)
			case e.Regular && match:
				out = append(out, dir+"/"+e.Name)
			}
		}
	}
	walk(root, 0)
	return out
}

// folders lists the folders in dir, without those that start with a dot.
func (s *scanner) folders(dir, class string) []string {
	ents, err := s.fs.ReadDir(dir, class)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		switch {
		case strings.HasPrefix(e.Name, "."):
		case e.Link:
			s.fs.Count(safefs.GapLink, 1)
		case e.Dir:
			out = append(out, dir+"/"+e.Name)
		}
	}
	return out
}

// partFiles are the files of the layouts of one part, for the place w. A
// folder that several clients read counts for a client only when the client
// was found on the machine.
func (s *scanner) partFiles(w where, part string) []string {
	var out []string
	for _, l := range s.layouts(w.p, part, w.scope) {
		if l.Kind == "file" && (!l.Shared || s.found[w.p.ID]) {
			out = append(out, s.files(s.place(w, l.Path), w.class)...)
		}
	}
	return out
}

// partName is the name a file gives a part, else the fallback. It is refused
// when a report cannot hold either.
func (s *scanner) partName(name, fallback string) (string, bool) {
	if validLabel(name, 200) {
		return name, true
	}
	return fallback, s.keepLabel(fallback, 200)
}

// skillPart adds the skill in the file fp, and the hooks it brings.
func (s *scanner) skillPart(w where, fp string, r clientRules, off bool, out *agentOut) {
	data, ok := s.readHead(fp, w.class)
	if !ok {
		return
	}
	fallback := path.Base(path.Dir(fp))
	sk, err := r.skill.Read(data, fallback, s.programFunc())
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
	}
	name, ok := s.partName(sk.Name, fallback)
	if !ok {
		return
	}
	a := newAttrs(w.p.ID, "skill", w.scope, name)
	if tools := s.keepTools(sk.Tools); len(tools) > 0 {
		a["tools"] = tools
	}
	if sk.ShellAny {
		a["flags"] = []string{"shell_any"}
	}
	if w.plugin != "" {
		a["plugin"] = w.plugin
	}
	if off || r.skillOff != nil && r.skillOff(sk.Name, fp) {
		a["enabled"] = false
	}
	s.addPart(w, a, out)
	for _, hk := range sk.Hooks {
		if ha, ok := s.hookPart(w.p.ID, hk, "skill", "", name+" ", w.plugin, r.hooksOff); ok {
			s.addPart(w, ha, out)
		}
	}
}

// subagentPart adds the subagent in the markdown file fp.
func (s *scanner) subagentPart(w where, fp string, r clientRules, off bool, out *agentOut) {
	if r.agentHead && strings.HasPrefix(path.Base(fp), "_") {
		return
	}
	data, ok := s.readHead(fp, w.class)
	if !ok || r.agentHead && !opensFrontmatter(data) {
		return
	}
	fallback := strings.TrimSuffix(path.Base(fp), path.Ext(fp))
	fallback = strings.TrimSuffix(fallback, r.agentSuffix)
	sa, err := parts.ReadSubagent(data, fallback)
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
	}
	if !r.agentTools {
		sa.Tools = nil
	}
	s.addSubagentPart(w, sa, fallback, off || r.agentOff != nil && r.agentOff(sa.Name), out)
}

// addSubagentPart adds a subagent that is read.
func (s *scanner) addSubagentPart(w where, sa parts.Subagent, fallback string, off bool, out *agentOut) {
	name, ok := s.partName(sa.Name, fallback)
	if !ok {
		return
	}
	a := newAttrs(w.p.ID, "subagent", w.scope, name)
	if tools := s.keepTools(sa.Tools); len(tools) > 0 {
		a["tools"] = tools
	}
	if sa.Model != "" && s.keepLabel(sa.Model, 128) {
		a["model"] = sa.Model
	}
	if w.plugin != "" {
		a["plugin"] = w.plugin
	}
	if off {
		a["enabled"] = false
	}
	s.addPart(w, a, out)
}

// hookParts adds the hooks of one source.
func (s *scanner) hookParts(w where, hooks []parts.Hook, off bool, out *agentOut) {
	for _, hk := range hooks {
		if a, ok := s.hookPart(w.p.ID, hk, w.scope, w.managed, "", w.plugin, off); ok {
			s.addPart(w, a, out)
		}
	}
}

// hookFile reads one hooks file in the client's form.
func (s *scanner) hookFile(fp, class string, form parts.HookForm) []parts.Hook {
	data, st := s.readSmall(fp, class)
	if st != readOK {
		return nil
	}
	hooks, err := form.ReadFile(data, s.programFunc())
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
	}
	return hooks
}

// instructionParts names the instruction files a client reads by itself.
// names replaces the file names of the layouts, for a client whose settings
// change them.
func (s *scanner) instructionParts(w where, names []string, out *agentOut) {
	for _, l := range s.layouts(w.p, "instructions", w.scope) {
		fp := s.place(w, l.Path)
		if names == nil {
			s.instructionFiles(w, fp, false, out)
			continue
		}
		s.namedInstructions(w, path.Dir(fp), names, false, out)
	}
}

// allInstructions names the instruction files of the machine and of each home.
func (s *scanner) allInstructions(p *signatures.Product, out *agentOut) {
	s.fs.Account("", "")
	s.instructionParts(machineWide(p, ""), nil, out)
	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		s.instructionParts(ofPerson(p, h), nil, out)
	}
}

// namedInstructions adds the instruction files a settings file names. A name
// is one file in dir: one with a folder or a wildcard is left out.
func (s *scanner) namedInstructions(w where, dir string, names []string, off bool, out *agentOut) {
	for _, name := range s.few(names) {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\*:\x00") {
			s.fs.Count(GapOutside, 1)
			continue
		}
		s.instructionFiles(w, dir+"/"+name, off, out)
	}
}

// instructionFiles adds the instruction files a path names. A file is never
// opened: its text is a prompt.
func (s *scanner) instructionFiles(w where, pattern string, off bool, out *agentOut) {
	for _, fp := range s.files(pattern, w.class) {
		name := path.Base(fp)
		if !s.keepLabel(name, 200) {
			continue
		}
		a := newAttrs(w.p.ID, "instructions", w.scope, name)
		if w.plugin != "" {
			a["plugin"] = w.plugin
		}
		if off {
			a["enabled"] = false
		}
		s.addPart(w.at(fp), a, out)
	}
}

// skillParts and subagentParts add those a person, or the machine, has.
func (s *scanner) skillParts(w where, r clientRules, out *agentOut) {
	for _, fp := range s.partFiles(w, "skill") {
		s.skillPart(w.at(fp), fp, r, false, out)
	}
}

func (s *scanner) subagentParts(w where, r clientRules, out *agentOut) {
	for _, fp := range s.partFiles(w, "subagent") {
		s.subagentPart(w.at(fp), fp, r, false, out)
	}
}

// settingsPart adds what one settings source says about approvals.
func (s *scanner) settingsPart(w where, name string, rules *parts.Rules, mode string, flags []string, out *agentOut) schema.Attributes {
	if !s.keepLabel(name, 200) {
		return nil
	}
	a := newAttrs(w.p.ID, "settings", w.scope, name)
	if w.managed != "" {
		a["managed_source"] = w.managed
	}
	if rules != nil {
		a["rules"] = map[string]int{"allow": rules.Allow, "ask": rules.Ask, "deny": rules.Deny}
	}
	if mode = strings.ReplaceAll(strings.ToLower(mode), "_", "-"); modeShape.MatchString(mode) {
		a["default_mode"] = mode
	}
	if len(flags) > 0 {
		a["flags"] = flags
	}
	s.addPart(w, a, out)
	return a
}

// pluginForm is where the parts of a plugin are, below its own folder, unless
// its manifest names other places.
type pluginForm struct {
	skills, agents, hooks, mcp []string
	oneSkill                   bool // a plugin with no skills folder can be a skill itself
}

// pluginPart adds a plugin. enabled is nil when no setting says.
func (s *scanner) pluginPart(w where, name, version, marketplace string, enabled *bool, out *agentOut) bool {
	if !s.keepLabel(name, 128) {
		return false
	}
	a := newAttrs(w.p.ID, "plugin", "user", name)
	if version != "" {
		if validVersion(version) {
			a["version"] = version
		} else {
			s.fs.Count(GapLabel, 1)
		}
	}
	if marketplace != "" && s.keepLabel(marketplace, 128) {
		a["marketplace"] = marketplace
	}
	if enabled != nil {
		a["enabled"] = *enabled
	}
	s.addPart(w, a, out)
	return true
}

// pluginManifest reads the first manifest of a plugin that is there.
func (s *scanner) pluginManifest(dir, class string, form parts.HookForm, places ...string) (parts.PluginManifest, string, readState) {
	for _, name := range places {
		fp := dir + "/" + name
		data, st := s.readSmall(fp, class)
		if st == readMissing {
			continue
		}
		if st != readOK {
			return parts.PluginManifest{}, fp, st
		}
		man, err := form.ReadManifest(data, s.programFunc())
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
			return parts.PluginManifest{}, fp, readFailed
		}
		return s.fewPlaces(man), fp, readOK
	}
	return parts.PluginManifest{}, "", readMissing
}

// pluginContents adds what the plugin in the folder root brings. The parts of
// a plugin that is off are named as off, and its servers are left out.
func (s *scanner) pluginContents(w where, root string, man parts.PluginManifest, f pluginForm, r clientRules, off bool, out *agentOut) {
	w.scope = "plugin"
	below := func(patterns []string) []string {
		var found []string
		for _, pat := range patterns {
			found = append(found, s.files(root+"/"+pat, w.class)...)
		}
		return uniqueSorted(found)
	}

	skills := f.skills
	if man.Sets("skills") {
		skills = nil
		for _, d := range man.Skills {
			skills = append(skills, d+"/SKILL.md", d+"/*/SKILL.md")
		}
	}
	files := below(skills)
	if len(files) == 0 && f.oneSkill && !man.Sets("skills") {
		files = below([]string{"SKILL.md"})
	}
	for _, fp := range files {
		s.skillPart(w.at(fp), fp, r, off, out)
	}

	agents := f.agents
	if man.Sets("agents") {
		agents = nil
		for _, d := range man.Agents {
			agents = append(agents, d) // one file, or the folder that holds them
			for _, pat := range f.agents {
				agents = append(agents, d+"/"+path.Base(pat))
			}
		}
	}
	for _, fp := range below(agents) {
		s.subagentPart(w.at(fp), fp, r, off, out)
	}

	// Of the usual places for hooks and for servers the first that is there
	// counts.
	first := func(places []string) []string {
		for _, pat := range places {
			if found := below([]string{pat}); len(found) > 0 {
				return found
			}
		}
		return nil
	}
	hooks := first(f.hooks)
	if man.Sets("hooks") {
		hooks = below(man.Hooks)
		s.hookParts(w, man.InlineHooks, off || r.hooksOff, out)
	}
	for _, fp := range hooks {
		s.hookParts(w.at(fp), s.hookFile(fp, w.class, r.hooks), off || r.hooksOff, out)
	}

	if off {
		return
	}
	servers := first(f.mcp)
	if man.Sets("mcpServers") {
		servers = below(man.MCP)
		s.pluginServers(w, man.InlineMCP, !man.MoreMCP, out)
	}
	for _, fp := range servers {
		if doc, st := s.readSmallJSON(fp, w.class); st == readOK {
			servers, whole := parts.PluginServers(doc, "mcpServers")
			s.pluginServers(w.at(fp), servers, whole, out)
		}
	}
}

// pluginServers adds the MCP servers a plugin brings. whole is false when it
// declares more, such as a server of no name.
func (s *scanner) pluginServers(w where, servers []parts.MCPServer, whole bool, out *agentOut) {
	if !whole {
		s.fs.Count(GapLabel, 1)
	}
	for _, srv := range servers {
		u, keep := s.mcpUse(w.p.ID, w.h, w.evidence, srv)
		if !keep {
			continue
		}
		if !out.useTally.take(w, s.limits) {
			s.fs.Count(schema.GapSkippedCap, 1)
			return
		}
		out.uses = append(out.uses, u)
	}
}

// sourceHooks are the hooks of one managed source.
type sourceHooks struct {
	hooks    []parts.Hook
	evidence string
}

// canStop reports whether a hook can stop an action: it runs at an event that
// can, and the agent waits for its answer.
func canStop(p *signatures.Product, h parts.Hook) bool {
	return slices.Contains(p.BlockingHookEvents, h.Event) && !h.Async && !h.Off
}

// hookStrength is the strength of the control a managed hook proves, or 0. The
// hook has to run a program the bundle knows, and be able to stop an action. A
// policy toolkit is a control of its own.
func (s *scanner) hookStrength(p *signatures.Product, h parts.Hook) int {
	switch {
	case !canStop(p, h) || h.Program == "" || h.Program == "other" || s.isToolkit(h.Program):
		return 0
	case h.Trustabl:
		return 3
	}
	return 2
}

// hooksControl adds the control the managed hooks of a client prove, with the
// file of the strongest one as its evidence.
func (s *scanner) hooksControl(p *signatures.Product, sources []sourceHooks, out *agentOut) {
	c := Control{Client: p.ID, Mechanism: "hooks", Target: agentKey(p)}
	for _, src := range sources {
		for _, h := range src.hooks {
			if v := s.hookStrength(p, h); v > c.Strength {
				c.Strength, c.Evidence = v, src.evidence
			}
		}
	}
	if c.Strength > 0 {
		out.controls = append(out.controls, c)
	}
}

// keepControlMarks takes the control mark off the hooks of a client that got
// no control from its hooks: a mark says what the report's controls say.
func keepControlMarks(ps []Part, controls []Control) {
	for _, c := range controls {
		if c.Mechanism == "hooks" {
			return
		}
	}
	for _, p := range ps {
		delete(p.Attrs, "control")
	}
}

// regValues reads the named text values of a registry key.
func (s *scanner) regValues(root, keyPath string, names ...string) (map[string]string, readState) {
	reg := s.env.Registry
	if reg == nil {
		return nil, readMissing
	}
	vals, err := reg.Values(root, keyPath, names...)
	if err != nil {
		return nil, s.regFailed(err)
	}
	return vals, readOK
}

// regFailed counts why a managed registry key was not read. One that is not
// there is no gap.
func (s *scanner) regFailed(err error) readState {
	switch {
	case errors.Is(err, winreg.ErrNotExist):
		return readMissing
	case errors.Is(err, winreg.ErrDenied):
		s.fs.Count(schema.GapReadDenied(classManaged), 1)
	case errors.Is(err, winreg.ErrCap):
		s.fs.Count(schema.GapSkippedCap, 1)
	default:
		s.fs.Count(GapUnparsed, 1)
	}
	return readFailed
}
