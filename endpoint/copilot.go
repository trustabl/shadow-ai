package endpoint

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/winreg"
	"github.com/trustabl/shadow-ai/endpoint/parts"
	"github.com/trustabl/shadow-ai/signatures"
)

// Copilot has two kinds of plugin: the open Agent Plugins format, with
// Copilot's own parts in a folder of their own, and an older format whose
// manifest has several places.
var (
	copilotPlugin = pluginForm{
		skills:   []string{"skills/*/SKILL.md"},
		agents:   []string{"agents/*.md"},
		hooks:    []string{"hooks.json", "hooks/hooks.json"},
		mcp:      []string{".mcp.json", ".github/mcp.json"},
		oneSkill: true,
	}
	copilotOpenPlugin = pluginForm{
		skills: []string{"skills/*/SKILL.md"},
		agents: []string{"com.github.copilot/agents/*.md"},
		hooks:  []string{"com.github.copilot/hooks/hooks.json"},
		mcp:    []string{"mcp.json"},
	}
)

// copilotParts reads GitHub Copilot: its command line tool, and its settings
// in VS Code. One record stands for Copilot in every editor, and a policy of
// the machine reaches only some of them. So a policy gives no control, and
// with one there what holds Copilot back is not known.
func (s *scanner) copilotParts(p *signatures.Product, out *agentOut) {
	form := parts.CopilotHooks(s.env.OS == "windows")
	s.fs.Account("", "")
	var managed []parts.CopilotSettings
	policy := false
	machineOK := s.complete(func() {
		managed = s.copilotManaged(p, form, out)
		policy = s.copilotPolicyHooks(p, form, out)
	})
	policy = policy || len(managed) > 0
	// Copilot keeps the approvals a person saves, and those of an editor other
	// than VS Code, where the scan does not look.
	setup := Setup{Client: p.ID, Flags: parts.CopilotView{Managed: managed}.Flags(),
		ManagedRead: machineOK && !policy, AppHeld: true, NoLocalPolicy: !policy}
	out.setups = append(out.setups, setup)

	for i := range s.homes {
		h := &s.homes[i]
		s.fs.Account(h.Account, h.Path)
		w := ofPerson(p, h)
		view := parts.CopilotView{Managed: managed}
		type source struct {
			w     where
			hooks []parts.Hook
		}
		var inline []source
		for _, l := range s.layouts(p, "settings", "user") {
			for _, fp := range s.files(s.place(w, l.Path), w.class) {
				doc, st := s.readSmallJSON(fp, w.class)
				if st != readOK {
					continue
				}
				set := parts.ReadCopilotSettings(doc)
				view.Own = append(view.Own, set)
				name := "user settings"
				if strings.Contains(fp, "/Code/User/") {
					name = "VS Code settings"
				}
				if set.HasPolicy {
					s.settingsPart(w.at(fp), name, &set.Rules, set.Mode, set.Flags(), out)
				}
				if set.SkillFolders > 0 {
					s.fs.Count(GapOutside, set.SkillFolders)
				}
				inline = append(inline, source{w: w.at(fp), hooks: set.Hooks(form, s.programFunc())})
			}
		}
		out.setups = append(out.setups, Setup{Client: p.ID, Home: h, Flags: view.Flags(), ManagedRead: setup.ManagedRead, AppHeld: true})

		r := clientRules{
			skill:       parts.SkillForm{NoHooks: true, AnyShell: parts.CopilotAnyShell},
			skillOff:    func(name, _ string) bool { return view.SkillOff(name) },
			agentTools:  true,
			agentSuffix: ".agent",
			hooks:       form,
			hooksOff:    view.HooksOff(),
		}
		for _, src := range inline {
			s.hookParts(src.w, src.hooks, r.hooksOff, out)
		}
		for _, fp := range s.partFiles(w, "hooks") {
			s.hookParts(w.at(fp), s.hookFile(fp, w.class, form), r.hooksOff, out)
		}
		s.skillParts(w, r, out)
		s.subagentParts(w, r, out)
		s.instructionParts(w, nil, out)
		s.copilotPlugins(w, view, r, out)
	}
}

// copilotManaged reads the settings an organization puts on the machine, the
// highest first: a device policy, then the file.
func (s *scanner) copilotManaged(p *signatures.Product, form parts.HookForm, out *agentOut) []parts.CopilotSettings {
	var device, file []parts.CopilotSettings
	for _, l := range s.layouts(p, "settings", "managed") {
		w := machineWide(p, l.ManagedSource)
		var doc map[string]any
		st := readMissing
		switch l.Kind {
		case "file":
			fp := s.place(w, l.Path)
			w = w.at(fp)
			doc, st = s.readSmallJSON(fp, w.class)
		case "plist":
			w.evidence = managedPrefs + l.Domain + ".plist"
			var prefs map[string]any
			if prefs, st = s.plistDoc(w.evidence, w.class); st == readOK {
				doc = parts.CopilotDoc(plistTexts(prefs))
			}
		case "registry":
			w.evidence = s.registryHive()
			root, key := splitKey(l.Key)
			var vals map[string]string
			if vals, st = s.regValues(root, key, parts.CopilotKeys...); st == readOK {
				doc = parts.CopilotDoc(vals)
			}
		}
		if st != readOK || len(doc) == 0 {
			continue
		}
		set := parts.ReadCopilotSettings(doc)
		if l.Kind == "file" {
			file = append(file, set)
		} else {
			device = append(device, set)
		}
		if set.HasPolicy {
			a := s.settingsPart(w, "managed settings", &set.Rules, set.Mode, set.Flags(), out)
			if a != nil && set.HooksOff != nil {
				a["disable_all_hooks"] = *set.HooksOff
			}
			if a != nil && set.ManagedHooksOnly {
				a["allow_managed_hooks_only"] = true
			}
		}
		s.hookParts(w, set.Hooks(form, s.programFunc()), false, out)
	}
	return append(device, file...)
}

// plistTexts writes each value of a managed preferences file as text, the way
// a registry value holds it.
func plistTexts(prefs map[string]any) map[string]string {
	out := map[string]string{}
	for _, key := range parts.CopilotKeys {
		switch v := prefs[key].(type) {
		case nil:
		case string:
			out[key] = v
		default:
			if b, err := json.Marshal(v); err == nil {
				out[key] = string(b)
			}
		}
	}
	return out
}

// copilotPolicyHooks adds the hooks of the machine's policy folder and of its
// device policy, and reports whether there are any.
func (s *scanner) copilotPolicyHooks(p *signatures.Product, form parts.HookForm, out *agentOut) bool {
	found := false
	for _, l := range s.layouts(p, "hooks", "managed") {
		w := machineWide(p, l.ManagedSource)
		if l.Kind == "file" {
			for _, fp := range s.files(s.place(w, l.Path), w.class) {
				hooks := s.hookFile(fp, w.class, form)
				found = found || len(hooks) > 0
				s.hookParts(w.at(fp), hooks, false, out)
			}
			continue
		}
		// Each key below this one holds a hooks file as text.
		root, key := splitKey(strings.TrimSuffix(l.Key, `\*`))
		if l.Kind != "registry" || root != winreg.HKLM || s.env.Registry == nil {
			continue
		}
		subs, err := s.env.Registry.SubKeys(root, key)
		if err != nil {
			s.regFailed(err)
			continue
		}
		w.evidence = s.registryHive()
		for _, sub := range subs {
			vals, st := s.regValues(root, key+`\`+sub, l.Value)
			if st != readOK || strings.TrimSpace(vals[l.Value]) == "" {
				continue
			}
			hooks, err := form.ReadFile([]byte(vals[l.Value]), s.programFunc())
			if err != nil {
				s.fs.Count(GapUnparsed, 1)
			}
			found = found || len(hooks) > 0
			s.hookParts(w, hooks, false, out)
		}
	}
	return found
}

// copilotPlugins adds the plugins of one home, by the marketplace each came
// from, and what they bring.
func (s *scanner) copilotPlugins(w where, view parts.CopilotView, r clientRules, out *agentOut) {
	w.class = classPlugins
	for _, l := range s.layouts(w.p, "plugins", w.scope) {
		for _, market := range s.folders(s.place(w, l.Path), w.class) {
			marketplace := path.Base(market)
			if marketplace == "_direct" {
				marketplace = "" // installed straight from its source
			}
			for _, dir := range s.folders(market, w.class) {
				s.copilotPlugin(w, dir, marketplace, view, r, out)
			}
		}
	}
}

func (s *scanner) copilotPlugin(w where, dir, marketplace string, view parts.CopilotView, r clientRules, out *agentOut) {
	// A manifest of the open format at the root comes before every other. One
	// of the older format there comes second.
	form := copilotOpenPlugin
	man, fp, st := s.pluginManifest(dir, w.class, r.hooks, "plugin.json")
	if !man.Open {
		form = copilotPlugin
		if m, f, state := s.pluginManifest(dir, w.class, r.hooks, ".plugin/plugin.json"); state != readMissing {
			man, fp, st = m, f, state
		}
		if st == readMissing {
			man, fp, st = s.pluginManifest(dir, w.class, r.hooks, ".github/plugin/plugin.json", ".claude-plugin/plugin.json")
		}
	}
	if st != readOK {
		return
	}
	w = w.at(fp)
	if w.plugin = man.Name; w.plugin == "" {
		w.plugin = path.Base(dir)
	}
	on := view.Plugin(w.plugin, marketplace)
	if s.pluginPart(w, w.plugin, man.Version, marketplace, on, out) {
		s.pluginContents(w, dir, man, form, r, on != nil && !*on, out)
	}
}
