package endpoint

import (
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/signatures"
)

// codexSrc is one Codex file or plist: a config, a requirements set or both.
type codexSrc struct {
	cfg      parts.CodexConfig
	req      parts.CodexRequirements
	hasCfg   bool // it is a config, whatever it says
	hasReq   bool
	below    bool   // a person's own config wins over it
	managed  string // managed_source, "" for a user file
	evidence string
	file     string
}

// readCodexFile reads one TOML file. A file named requirements.toml bounds
// every config, any other is a config.
func (s *scanner) readCodexFile(fp, class, managed, evidence string) (codexSrc, readState) {
	data, st := s.readSmall(fp, class)
	if st != readOK {
		return codexSrc{}, st
	}
	src := codexSrc{managed: managed, evidence: evidence, file: fp}
	var err error
	if src.hasReq = strings.HasPrefix(path.Base(fp), "requirements."); src.hasReq {
		src.req, err = parts.ReadCodexRequirements(data)
	} else {
		src.hasCfg = true
		src.cfg, err = parts.ReadCodexConfig(data)
	}
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
		return codexSrc{}, readFailed
	}
	return src, readOK
}

// codexMachine reads the managed Codex sources in layout order.
func (s *scanner) codexMachine(p *signatures.Product) (srcs []codexSrc, ok bool) {
	ok = true
	s.fs.Account("", "")
	for _, l := range s.layouts(p, "settings", "managed") {
		switch {
		case l.Kind == "file":
			fp := s.machinePath(l.Path)
			src, st := s.readCodexFile(fp, classManaged, l.ManagedSource, reportPath(fp, nil))
			src.below = l.Defaults
			switch st {
			case readOK:
				srcs = append(srcs, src)
			case readFailed:
				ok = false
			}
		case l.Kind == "plist" && l.Domain != "":
			fp := managedPrefs + l.Domain + ".plist"
			doc, st := s.plistDoc(fp, classManaged)
			switch st {
			case readOK:
				cfg, req, err := parts.ReadCodexPlist(doc)
				if err != nil {
					s.fs.Count(GapUnparsed, 1)
					ok = false
					continue
				}
				srcs = append(srcs, codexSrc{cfg: cfg, req: req, hasCfg: true, hasReq: true,
					managed: l.ManagedSource, evidence: fp})
			case readFailed:
				ok = false
			}
		}
	}
	return srcs, ok
}

func (s *scanner) codexParts(p *signatures.Product, out *agentOut) {
	machine, machineOK := s.codexMachine(p)
	eff := parts.ResolveCodex(codexLists(nil, machine))
	form := parts.CodexHooks(s.env.OS == "windows")
	var managed []sourceHooks
	policy := false
	for _, m := range machine {
		at := machineWide(p, m.managed)
		at.evidence = m.evidence
		s.codexSourceParts(at, m, out)
		hooks := append(m.cfg.Hooks(form, s.programFunc()), m.req.Hooks(form, s.programFunc())...)
		s.hookParts(at, hooks, eff.HooksOff, out)
		managed = append(managed, sourceHooks{hooks: hooks, evidence: m.evidence})
		policy = policy || m.cfg.HasPolicy || m.req.HasPolicy
	}
	hooksOK := s.complete(func() {
		for _, l := range s.layouts(p, "hooks", "managed") {
			fp := s.machinePath(l.Path)
			at := machineWide(p, l.ManagedSource).at(fp)
			hooks := s.hookFile(fp, at.class, form)
			managed = append(managed, sourceHooks{hooks: hooks, evidence: at.evidence})
			s.hookParts(at, hooks, eff.HooksOff, out)
		}
	})
	// A person can switch every hook off, unless a requirement pins them on.
	machineOK = machineOK && hooksOK
	if machineOK && eff.HooksPinned {
		s.hooksControl(p, managed, out)
	}
	for _, m := range managed {
		policy = policy || len(m.hooks) > 0
	}
	s.skillParts(machineWide(p, ""), clientRules{skill: codexSkill}, out)
	out.setups = append(out.setups, Setup{Client: p.ID, Codex: &eff, ManagedRead: machineOK, NoLocalPolicy: !policy})

	for i := range s.homes {
		s.codexHome(p, &s.homes[i], machine, machineOK, out)
	}
}

// codexSkill is what Codex makes of a skill: its head lets no tool run without
// asking and brings no hooks.
var codexSkill = parts.SkillForm{NoTools: true, NoHooks: true}

// codexHome reads one home and builds its effective view.
func (s *scanner) codexHome(p *signatures.Product, h *Home, machine []codexSrc, machineOK bool, out *agentOut) {
	s.fs.Account(h.Account, h.Path)
	w := ofPerson(p, h)
	var user []codexSrc
	for _, l := range s.layouts(p, "settings", "user") {
		fp := s.homePath(*h, l.Path)
		if src, st := s.readCodexFile(fp, classConfig, "", reportPath(fp, h)); st == readOK {
			user = append(user, src)
		}
	}
	eff := parts.ResolveCodex(codexLists(user, machine))
	out.setups = append(out.setups, Setup{Client: p.ID, Home: h, Codex: &eff, ManagedRead: machineOK})

	// The person's config says which hooks and skills the person switched off.
	var own parts.CodexConfig
	windows := s.env.OS == "windows"
	for _, u := range user {
		s.codexSourceParts(w.at(u.file), u, out)
		own = u.cfg
		s.hookParts(w.at(u.file), own.Hooks(own.HookForm(windows, u.file), s.programFunc()), eff.UserHooksOff, out)
	}
	for _, fp := range s.partFiles(w, "hooks") {
		s.hookParts(w.at(fp), s.hookFile(fp, w.class, own.HookForm(windows, fp)), eff.UserHooksOff, out)
	}
	s.skillParts(w, clientRules{skill: codexSkill, skillOff: own.SkillOff}, out)
	for _, fp := range s.partFiles(w, "subagent") {
		data, st := s.readSmall(fp, w.class)
		if st != readOK {
			continue
		}
		a, err := parts.ReadCodexAgent(data)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
		}
		fallback := strings.TrimSuffix(path.Base(fp), path.Ext(fp))
		s.addSubagentPart(w.at(fp), parts.Subagent{Name: a.Name, Model: a.Model}, fallback, false, out)
	}
	s.instructionParts(w, nil, out)
}

// codexLists builds the lists ResolveCodex takes. A managed config wins over a
// person's, the last one first, and a person's wins over the system's. A
// requirements file in a person's home is never a restriction, so only
// managed requirements are passed.
func codexLists(user, machine []codexSrc) ([]parts.CodexConfig, []parts.CodexRequirements) {
	var above, below []parts.CodexConfig
	var reqs []parts.CodexRequirements
	for _, m := range machine {
		switch {
		case m.hasCfg && m.below:
			below = append(below, m.cfg)
		case m.hasCfg:
			above = append([]parts.CodexConfig{m.cfg}, above...)
		}
		if m.hasReq {
			reqs = append(reqs, m.req)
		}
	}
	for _, u := range user {
		above = append(above, u.cfg)
	}
	return append(above, below...), reqs
}

// codexSourceParts adds a config part and a requirements part for a source.
func (s *scanner) codexSourceParts(w where, src codexSrc, out *agentOut) {
	if src.cfg.HasPolicy {
		var flags []string
		if src.cfg.ApprovalPolicy == "never" {
			flags = append(flags, "approvals_off")
		}
		if src.cfg.SandboxMode == "danger-full-access" {
			flags = append(flags, "sandbox_off")
		}
		s.settingsPart(w, "config", nil, "", flags, out)
	}
	if src.req.HasPolicy {
		s.settingsPart(w, "requirements", nil, "", nil, out)
	}
}
