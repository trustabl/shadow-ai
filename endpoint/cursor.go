package endpoint

import (
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/signatures"
)

// cursorPlugin is where the parts of a plugin are. One in the open Agent
// Plugins format brings skills and servers only.
var (
	cursorPlugin = pluginForm{
		skills:   []string{"skills/*/SKILL.md"},
		agents:   []string{"agents/*.md", "agents/*.mdc", "agents/*.markdown"},
		hooks:    []string{"hooks/hooks.json"},
		mcp:      []string{"mcp.json"},
		oneSkill: true,
	}
	cursorOpenPlugin = pluginForm{skills: []string{"skills/*/SKILL.md"}, mcp: []string{"mcp.json"}}
)

// cursorHooks is how Cursor writes a hook.
var cursorHooks = parts.HookForm{Runs: []string{"command", "prompt"}}

func (s *scanner) cursorParts(p *signatures.Product, out *agentOut) {
	s.fs.Account("", "")
	var managed []sourceHooks
	machineOK, held := s.managed(func() { managed = s.cursorHookFiles(machineWide(p, ""), out) })
	if machineOK && held {
		s.hooksControl(p, managed, out)
	}
	// Which commands and tools run without asking is mostly a setting of the
	// app, so what the files say is never the whole of it.
	out.setups = append(out.setups, Setup{Client: p.ID, ManagedRead: machineOK, Unseen: true, NoLocalPolicy: len(managed) == 0})

	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		w := ofPerson(p, h)
		st := Setup{Client: p.ID, Home: h, ManagedRead: machineOK, Unseen: true}
		for _, l := range s.layouts(p, "settings", "user") {
			fp := s.place(w, l.Path)
			doc, state := s.readSmallJSON(fp, w.class)
			if state != readOK {
				continue
			}
			set := parts.ReadCursorSettings(doc)
			if !set.HasPolicy {
				continue
			}
			var flags []string
			if set.SandboxOff {
				flags = append(flags, "sandbox_off")
			}
			if set.AnyMCPTool {
				flags = append(flags, "auto_approve")
			}
			st.Flags = append(st.Flags, flags...)
			rules := &set.Rules
			if set.Rules == (parts.Rules{}) {
				rules = nil
			}
			s.settingsPart(w.at(fp), strings.TrimSuffix(path.Base(fp), path.Ext(fp)), rules, "", flags, out)
		}
		out.setups = append(out.setups, st)

		s.cursorHookFiles(w, out)
		r := clientRules{skill: parts.SkillForm{NoTools: true, NoHooks: true}, hooks: cursorHooks}
		s.skillParts(w, r, out)
		s.subagentParts(w, r, out)
		s.instructionParts(w, nil, out)
		s.cursorPlugins(w, r, out)
	}
}

// cursorHookFiles adds the hooks of one place and returns them with their file.
func (s *scanner) cursorHookFiles(w where, out *agentOut) []sourceHooks {
	var found []sourceHooks
	for _, l := range s.layouts(w.p, "hooks", w.scope) {
		fp := s.place(w, l.Path)
		at := w.at(fp)
		at.managed = l.ManagedSource
		if hooks := s.hookFile(fp, w.class, cursorHooks); len(hooks) > 0 {
			s.hookParts(at, hooks, false, out)
			found = append(found, sourceHooks{hooks: hooks, evidence: at.evidence})
		}
	}
	return found
}

// cursorPlugins adds the plugins in a person's own folder and what they bring.
// The ones from a marketplace are kept by the app.
func (s *scanner) cursorPlugins(w where, r clientRules, out *agentOut) {
	w.class = classPlugins
	for _, l := range s.layouts(w.p, "plugins", w.scope) {
		for _, dir := range s.folders(s.place(w, l.Path), w.class) {
			man, fp, st := s.pluginManifest(dir, w.class, r.hooks, ".cursor-plugin/plugin.json", "plugin.json")
			if st != readOK {
				continue
			}
			form := cursorPlugin
			if fp == dir+"/plugin.json" {
				form, man = cursorOpenPlugin, parts.PluginManifest{Name: man.Name, Version: man.Version}
			}
			at := w.at(fp)
			if at.plugin = man.Name; at.plugin == "" {
				at.plugin = path.Base(dir)
			}
			if s.pluginPart(at, at.plugin, man.Version, "", nil, out) {
				s.pluginContents(at, dir, man, form, r, false, out)
			}
		}
	}
}
