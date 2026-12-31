package endpoint

import (
	"errors"
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// The files Gemini CLI keeps in a folder of extensions.
const (
	geminiManifest = "gemini-extension.json"
	geminiInstall  = ".gemini-extension-install.json"
	geminiSwitches = "extension-enablement.json"
)

// geminiExtension is where the parts of an extension are.
var geminiExtension = pluginForm{
	skills: []string{"skills/SKILL.md", "skills/*/SKILL.md"},
	agents: []string{"agents/*.md"},
	hooks:  []string{"hooks/hooks.json"},
}

// geminiSrc is one settings file.
type geminiSrc struct {
	w   where
	set parts.GeminiSettings
}

// geminiPlace is what one place holds: the machine, or one home.
type geminiPlace struct {
	defaults, settings []geminiSrc
	policies           []parts.GeminiPolicy
	policyFiles        []string // the path of each policy, in report form
}

// together puts settings files in one list, in the order given.
func together(lists ...[]geminiSrc) parts.GeminiSettings {
	var all []parts.GeminiSettings
	for _, l := range lists {
		for _, src := range l {
			all = append(all, src.set)
		}
	}
	return parts.MergeGemini(all...)
}

func (s *scanner) geminiParts(p *signatures.Product, out *agentOut) {
	s.fs.Account("", "")
	var machine geminiPlace
	machineOK, held := s.managed(func() {
		machine = s.geminiPlace(machineWide(p, ""), out)
		s.policiesElsewhere(machine, machine)
	})
	// Only a policy file of the machine is out of a person's reach. A person can
	// switch any hook off by its name, and lift what a settings file refuses.
	if i := parts.Refusal(machine.policies); machineOK && held && i >= 0 {
		out.controls = append(out.controls, Control{Client: p.ID, Mechanism: "vendor-policy",
			Target: agentKey(p), Evidence: machine.policyFiles[i], Strength: 2})
	}
	all := together(machine.defaults, machine.settings)
	s.geminiHooks(all, out, machine.defaults, machine.settings)
	out.setups = append(out.setups, Setup{
		Client: p.ID, Flags: all.Flags(machine.policies...), ManagedRead: machineOK,
		NoLocalPolicy: len(machine.defaults)+len(machine.settings)+len(machine.policies) == 0,
	})

	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		w := ofPerson(p, h)
		var user geminiPlace
		userOK := s.complete(func() {
			user = s.geminiPlace(w, out)
			s.policiesElsewhere(user, machine)
		})
		all := together(machine.defaults, user.settings, machine.settings)
		s.geminiHooks(all, out, user.settings)
		out.setups = append(out.setups, Setup{
			Client: p.ID, Home: h, ManagedRead: machineOK, Unseen: !userOK,
			Flags: all.Flags(append(append([]parts.GeminiPolicy{}, machine.policies...), user.policies...)...),
		})
		r := clientRules{
			skill:      parts.SkillForm{NoTools: true, NoHooks: true},
			skillOff:   func(name, _ string) bool { return all.SkillOff(name) },
			agentTools: true,
			agentHead:  true,
			agentOff:   all.AgentOff,
			hooks:      all.HookForm(),
			hooksOff:   all.HooksOff(),
		}
		s.skillParts(w, r, out)
		s.subagentParts(w, r, out)
		s.instructionParts(w, all.ContextFiles, out)
		s.geminiExtensions(w, r, out)
	}
}

// geminiPlace reads the settings and the policy files of one place, and adds
// what they say about approvals.
func (s *scanner) geminiPlace(w where, out *agentOut) geminiPlace {
	var g geminiPlace
	for _, l := range s.layouts(w.p, "settings", w.scope) {
		fp := s.place(w, l.Path)
		doc, st := s.readSmallJSON(fp, w.class)
		if st != readOK {
			continue
		}
		src := geminiSrc{w: w.at(fp), set: parts.ReadGeminiSettings(doc)}
		src.w.managed = l.ManagedSource
		name, to := "user settings", &g.settings
		switch {
		case l.Defaults:
			name, to = "system defaults", &g.defaults
		case w.h == nil:
			name = "managed settings"
		}
		*to = append(*to, src)
		if src.set.HasPolicy {
			s.settingsPart(src.w, name, &src.set.Rules, src.set.Mode, src.set.Flags(), out)
		}
	}
	left := s.limits.rules
	for _, l := range s.layouts(w.p, "policy", w.scope) {
		pattern := s.place(w, l.Path)
		files := s.files(pattern, w.class)
		// Gemini CLI takes no policy from a folder of the machine that a person
		// can write to.
		ignored := w.h == nil && len(files) > 0 && !s.adminOnly(path.Dir(pattern))
		for _, fp := range files {
			data, st := s.readSmall(fp, w.class)
			if st != readOK {
				continue
			}
			pol, err := parts.ReadGeminiPolicy(data, w.h == nil, left)
			switch {
			case errors.Is(err, parts.ErrTooMany):
				s.fs.Count(schema.GapSkippedCap, 1)
				continue
			case err != nil:
				s.fs.Count(GapUnparsed, 1)
				continue
			}
			left -= pol.Size()
			at := w.at(fp)
			at.managed = l.ManagedSource
			name := "policy " + strings.TrimSuffix(path.Base(fp), path.Ext(fp))
			if ignored {
				if a := s.settingsPart(at, name, &pol.Rules, "", nil, out); a != nil {
					a["enabled"] = false
				}
				continue
			}
			s.settingsPart(at, name, &pol.Rules, "", parts.GeminiSettings{}.Flags(pol), out)
			g.policies = append(g.policies, pol)
			g.policyFiles = append(g.policyFiles, at.evidence)
		}
	}
	return g
}

// policiesElsewhere counts the policy files that the settings of a place name
// in another one. The scan does not go there.
func (s *scanner) policiesElsewhere(g, machine geminiPlace) {
	for _, l := range [][]geminiSrc{g.defaults, g.settings} {
		for _, src := range l {
			s.fs.Count(GapOutside, src.set.PolicyPaths)
			if len(machine.policies) == 0 {
				s.fs.Count(GapOutside, src.set.AdminPolicyPaths)
			}
		}
	}
}

// geminiHooks adds the hooks of settings files. all is every settings file
// together: it says which hooks a person has switched off.
func (s *scanner) geminiHooks(all parts.GeminiSettings, out *agentOut, lists ...[]geminiSrc) {
	for _, l := range lists {
		for _, src := range l {
			s.hookParts(src.w, src.set.Hooks(all.HookForm(), s.programFunc()), all.HooksOff(), out)
		}
	}
}

// geminiExtensions adds the extensions of one home and what they bring.
func (s *scanner) geminiExtensions(w where, r clientRules, out *agentOut) {
	w.class = classPlugins
	for _, l := range s.layouts(w.p, "plugins", w.scope) {
		root := s.place(w, l.Path)
		var off map[string]bool
		if data, st := s.readSmall(root+"/"+geminiSwitches, w.class); st == readOK {
			var err error
			if off, err = parts.GeminiExtensionsOff(data, w.h.Path); err != nil {
				s.fs.Count(GapUnparsed, 1)
			}
		}
		for _, dir := range s.folders(root, w.class) {
			s.geminiExtension(w, dir, off, r, out)
		}
	}
}

func (s *scanner) geminiExtension(w where, dir string, off map[string]bool, r clientRules, out *agentOut) {
	enabled := func(name string) *bool {
		if off[name] {
			return new(bool)
		}
		return nil
	}
	fp := dir + "/" + geminiManifest
	data, st := s.readSmall(fp, w.class)
	if st == readMissing {
		// An extension somebody works on is only named here. Its folder can be
		// anywhere, so it is not read.
		fp = dir + "/" + geminiInstall
		if data, st = s.readSmall(fp, w.class); st != readOK {
			return
		}
		linked, err := parts.GeminiLinked(data)
		if err != nil {
			s.fs.Count(GapUnparsed, 1)
		}
		if linked {
			s.fs.Count(GapOutside, 1)
			s.pluginPart(w.at(fp), path.Base(dir), "", "", enabled(path.Base(dir)), out)
		}
		return
	}
	if st != readOK {
		return
	}
	x, err := parts.ReadGeminiExtension(data)
	if err != nil {
		s.fs.Count(GapUnparsed, 1)
		return
	}
	if x.Name == "" {
		x.Name = path.Base(dir)
	}
	on := enabled(x.Name)
	if !s.pluginPart(w.at(fp), x.Name, x.Version, "", on, out) {
		return
	}
	w = w.at(fp)
	w.plugin = x.Name
	s.pluginContents(w, dir, parts.PluginManifest{}, geminiExtension, r, on != nil, out)
	if x.ContextFiles == nil {
		x.ContextFiles = []string{"GEMINI.md"}
	}
	w.scope = "plugin"
	s.namedInstructions(w, dir, x.ContextFiles, on != nil, out)
	if on == nil {
		s.pluginServers(w, x.MCP, !x.MoreMCP, out)
	}
}
