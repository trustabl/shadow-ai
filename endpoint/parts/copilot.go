package parts

import (
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/jsonc"
)

// CopilotSettings is what one settings source says about Copilot: its own
// settings, VS Code's settings, or the settings an organization manages.
type CopilotSettings struct {
	HasPolicy bool
	Rules     Rules
	Mode      string // manual, assisted or allow-all; "" when not set
	NoBypass  bool   // sessions with every approval off are not allowed
	AutoTools bool   // VS Code approves every tool by itself
	HooksOff  *bool  // no hook of a person or a repository runs
	// ManagedHooksOnly is true when only the organization's hooks may run.
	ManagedHooksOnly bool

	SkillFolders int // more folders of skills it names, anywhere on the disk
	// PluginFolders are the plugins that VS Code's settings name by their
	// folder, with a path from the root or from the home ("~/").
	PluginFolders []string

	skillsOff map[string]bool
	plugins   map[string]bool
	hooks     any
}

// CopilotKeys are the settings read from a source that holds each of them as
// a value of its own, named by its path.
var CopilotKeys = []string{
	"permissions.defaultMode", "permissions.disableBypassPermissionsMode",
	"permissions.allow", "permissions.ask", "permissions.deny",
	"allowManagedHooksOnly", "strictPluginOnlyCustomization", "disableAllHooks",
	"enabledPlugins", "disabledSkills", "hooks",
}

// CopilotDoc builds one document from settings held as values of their own.
// A text is written as it is, everything else as JSON.
func CopilotDoc(values map[string]string) map[string]any {
	doc := map[string]any{}
	for _, key := range CopilotKeys {
		raw, ok := values[key]
		if !ok {
			continue
		}
		var v any = raw
		// The reader takes an object, so the value goes in one.
		if m, err := jsonc.Object([]byte(`{"v":` + raw + `}`)); err == nil && len(m) == 1 {
			v = m["v"]
		}
		at := doc
		section, name, nested := strings.Cut(key, ".")
		if nested {
			if asMap(doc[section]) == nil {
				doc[section] = map[string]any{}
			}
			at = asMap(doc[section])
		} else {
			name = section
		}
		at[name] = v
	}
	return doc
}

// ReadCopilotSettings reads one decoded settings document. Copilot's own
// settings, VS Code's and the managed ones share no key that means two
// things, so one reader takes all three.
func ReadCopilotSettings(doc map[string]any) CopilotSettings {
	var c CopilotSettings
	p := asMap(doc["permissions"])
	c.Rules = Rules{Allow: len(stringList(p["allow"])), Ask: len(stringList(p["ask"])), Deny: len(stringList(p["deny"]))}
	c.Mode = firstWord(str(p["defaultMode"]), str(doc["defaultPermissionMode"]))
	// Copilot takes a word it does not know as the strictest one.
	c.NoBypass = strings.TrimSpace(str(p["disableBypassPermissionsMode"])) != ""

	// VS Code's settings. The first holds for every tool in every workspace,
	// the other two are what a new session starts with.
	c.AutoTools, _ = doc["chat.tools.global.autoApprove"].(bool)
	switch str(asMap(doc["chat.defaultConfiguration"])["approvals"]) {
	case "allowAll":
		c.Mode = "allow-all"
	case "manual", "assisted":
		c.Mode = str(asMap(doc["chat.defaultConfiguration"])["approvals"])
	}
	switch str(doc["chat.permissions.default"]) {
	case "autoApprove", "autopilot":
		c.Mode = "allow-all"
	}
	if on, ok := doc["chat.tools.terminal.enableAutoApprove"].(bool); !ok || on {
		for _, v := range asMap(doc["chat.tools.terminal.autoApprove"]) {
			switch v {
			case true:
				c.Rules.Allow++
			case false:
				c.Rules.Ask++
			}
		}
	}
	c.HasPolicy = c.Rules != (Rules{}) || c.Mode != "" || c.NoBypass || c.AutoTools

	c.HooksOff = boolPtr(doc["disableAllHooks"])
	only, _ := doc["allowManagedHooksOnly"].(bool)
	switch v := doc["strictPluginOnlyCustomization"].(type) {
	case bool:
		only = only || v
	case []any:
		only = only || slices.Contains(stringList(v), "hooks")
	}
	c.ManagedHooksOnly = only
	c.HasPolicy = c.HasPolicy || c.HooksOff != nil || only

	c.SkillFolders = len(stringList(doc["skillDirectories"]))
	folders := asMap(doc["chat.pluginLocations"])
	for _, key := range sortedKeys(folders) {
		if dir := strings.TrimSpace(key); dir != "" && folders[key] != false {
			c.PluginFolders = append(c.PluginFolders, dir)
		}
	}
	c.skillsOff = map[string]bool{}
	for _, name := range stringList(doc["disabledSkills"]) {
		c.skillsOff[name] = true
	}
	c.plugins = map[string]bool{}
	for key, v := range asMap(doc["enabledPlugins"]) {
		if on, ok := v.(bool); ok {
			c.plugins[key] = on
		}
	}
	c.hooks = doc["hooks"]
	return c
}

func firstWord(list ...string) string {
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// Flags are the approvals this source switches off, when no managed setting
// stands in its way.
func (c CopilotSettings) Flags() []string {
	return CopilotView{Own: []CopilotSettings{c}}.Flags()
}

// CopilotView is every settings source of one person: what the organization
// manages, highest first, and the person's own files.
type CopilotView struct{ Managed, Own []CopilotSettings }

// Flags are the approvals all sources switch off together. A managed mode
// beats a person's, and a session with every approval off can be forbidden.
func (v CopilotView) Flags() []string {
	mode := ""
	for _, c := range v.Managed {
		if c.NoBypass {
			return nil
		}
		if mode == "" {
			mode = c.Mode
		}
	}
	allowAll, autoTools := mode == "allow-all", false
	for _, c := range v.Own {
		allowAll = allowAll || mode == "" && c.Mode == "allow-all"
		autoTools = autoTools || c.AutoTools
	}
	var flags []string
	if allowAll {
		flags = append(flags, "approvals_off")
	}
	if autoTools {
		flags = append(flags, "auto_approve")
	}
	return flags
}

// HooksOff reports whether no hook of a person runs. The hooks of a policy
// folder run all the same.
func (v CopilotView) HooksOff() bool {
	for _, c := range v.Managed {
		if c.ManagedHooksOnly {
			return true
		}
	}
	for _, c := range slices.Concat(v.Managed, v.Own) {
		if c.HooksOff != nil {
			return *c.HooksOff
		}
	}
	return false
}

// SkillOff reports whether a source switches a skill off.
func (v CopilotView) SkillOff(name string) bool {
	for _, c := range slices.Concat(v.Managed, v.Own) {
		if c.skillsOff[name] {
			return true
		}
	}
	return false
}

// Plugin is a plugin's switch, nil when no source has one. A plugin goes by
// its name, or by name@marketplace.
func (v CopilotView) Plugin(name, marketplace string) *bool {
	for _, c := range slices.Concat(v.Managed, v.Own) {
		for _, key := range []string{name + "@" + marketplace, name} {
			if on, ok := c.plugins[key]; ok {
				return &on
			}
		}
	}
	return nil
}

// CopilotHooks is how Copilot writes a hook on a system. A hook has a command
// for each shell, or one for all of them.
func CopilotHooks(windows bool) HookForm {
	f := HookForm{Commands: []string{"bash", "command", "exec"}, Runs: []string{"command", "http", "prompt"}, FileSwitch: true}
	if windows {
		f.Commands[0] = "powershell"
	}
	return f
}

// Hooks reads the hooks a settings source holds itself.
func (c CopilotSettings) Hooks(form HookForm, program ProgramFunc) []Hook {
	return form.Read(c.hooks, program)
}

// CopilotAnyShell reports whether an entry of a skill's allowed-tools lets
// every shell command run.
func CopilotAnyShell(entry string) bool {
	e := strings.ToLower(strings.TrimSpace(entry))
	for _, all := range []string{"(*)", "(:*)"} {
		e = strings.TrimSuffix(e, all)
	}
	return e == "*" || e == "shell" || e == "bash" || e == "powershell"
}
