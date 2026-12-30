package parts

import (
	"encoding/base64"
	"strconv"
	"strings"
	"unicode"

	"github.com/trustabl/shadow-ai/endpoint/internal/tomlish"
)

// CodexConfig is what a Codex config declares. HasPolicy is true when the
// config has an approval_policy or sandbox_mode key of any shape.
type CodexConfig struct {
	ApprovalPolicy, SandboxMode string
	HasPolicy                   bool
	HooksOn                     *bool // the config's own switch for every hook

	hooks    any
	hooksOff map[string]bool // by codexHookKey
	skills   []codexSkillRule
}

// codexSkillRule switches skills on or off, by the path of one SKILL.md or by
// name.
type codexSkillRule struct {
	path, name string
	on         bool
}

// CodexRequirements is what a Codex requirements file allows. A list is nil
// when the file does not set it and non-nil (maybe empty) when it does.
type CodexRequirements struct {
	AllowedApprovals, AllowedSandboxModes []string
	HasPolicy                             bool
	HooksOn                               *bool // nobody can change the switch when it is set here
	ManagedHooksOnly                      *bool // a person's own hooks do not run

	hooks any
}

// codexHooksOn reads the switch for every hook. It has an older name too.
func codexHooksOn(doc map[string]any) *bool {
	features := asMap(doc["features"])
	if on := boolPtr(features["hooks"]); on != nil {
		return on
	}
	return boolPtr(features["codex_hooks"])
}

func codexConfigFrom(doc map[string]any) CodexConfig {
	c := CodexConfig{HooksOn: codexHooksOn(doc), hooks: doc["hooks"], hooksOff: map[string]bool{}}
	for key, v := range asMap(asMap(doc["hooks"])["state"]) {
		if on, ok := asMap(v)["enabled"].(bool); ok && !on {
			c.hooksOff[slashed(key)] = true
		}
	}
	rules, _ := asMap(doc["skills"])["config"].([]any)
	for _, r := range rules {
		m := asMap(r)
		rule := codexSkillRule{path: str(m["path"]), name: str(m["name"])}
		on, ok := m["enabled"].(bool)
		if rule.on = on; ok && (rule.path == "") != (rule.name == "") {
			c.skills = append(c.skills, rule)
		}
	}
	if v, ok := doc["approval_policy"]; ok {
		c.HasPolicy = true
		c.ApprovalPolicy = str(v) // a table value (granular) reads as ""
	}
	if v, ok := doc["sandbox_mode"]; ok {
		c.HasPolicy = true
		c.SandboxMode = str(v)
	}
	return c
}

func codexReqFrom(doc map[string]any) CodexRequirements {
	r := CodexRequirements{HooksOn: codexHooksOn(doc), ManagedHooksOnly: boolPtr(doc["allow_managed_hooks_only"]), hooks: doc["hooks"]}
	if v, ok := doc["allowed_approval_policies"].([]any); ok {
		r.AllowedApprovals = append([]string{}, stringList(v)...)
		r.HasPolicy = true
	}
	if v, ok := doc["allowed_sandbox_modes"].([]any); ok {
		r.AllowedSandboxModes = append([]string{}, stringList(v)...)
		r.HasPolicy = true
	}
	r.HasPolicy = r.HasPolicy || r.HooksOn != nil || r.ManagedHooksOnly != nil
	return r
}

// ReadCodexConfig reads a Codex config file.
func ReadCodexConfig(data []byte) (CodexConfig, error) {
	doc, err := tomlish.Parse(data)
	if err != nil {
		return CodexConfig{}, err
	}
	return codexConfigFrom(doc), nil
}

// ReadCodexRequirements reads a Codex requirements file.
func ReadCodexRequirements(data []byte) (CodexRequirements, error) {
	doc, err := tomlish.Parse(data)
	if err != nil {
		return CodexRequirements{}, err
	}
	return codexReqFrom(doc), nil
}

// ReadCodexPlist reads a managed-preferences document that holds
// config_toml_base64 and requirements_toml_base64.
func ReadCodexPlist(doc map[string]any) (cfg CodexConfig, req CodexRequirements, err error) {
	if s := str(doc["config_toml_base64"]); strings.TrimSpace(s) != "" {
		raw, derr := decodeB64(s)
		if derr != nil {
			return CodexConfig{}, CodexRequirements{}, derr
		}
		m, perr := tomlish.Parse(raw)
		if perr != nil {
			return CodexConfig{}, CodexRequirements{}, perr
		}
		cfg = codexConfigFrom(m)
	}
	if s := str(doc["requirements_toml_base64"]); strings.TrimSpace(s) != "" {
		raw, derr := decodeB64(s)
		if derr != nil {
			return CodexConfig{}, CodexRequirements{}, derr
		}
		m, perr := tomlish.Parse(raw)
		if perr != nil {
			return CodexConfig{}, CodexRequirements{}, perr
		}
		req = codexReqFrom(m)
	}
	return cfg, req, nil
}

func decodeB64(s string) ([]byte, error) {
	s = strings.Join(strings.Fields(s), "")
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

// CodexHooks is how Codex writes a hook on a system. A hook of a kind it does
// not run is not kept.
func CodexHooks(windows bool) HookForm {
	f := HookForm{Commands: []string{"command"}, Runs: []string{"command", "mcp_tool"}, Grouped: true}
	if windows {
		f.Commands = []string{"commandWindows", "command_windows", "command"}
	}
	return f
}

// HookForm is CodexHooks for a person's own file, with the hooks this config
// switches off. Codex knows a hook by its file, its event and its place.
func (c CodexConfig) HookForm(windows bool, file string) HookForm {
	f := CodexHooks(windows)
	f.Off = c.hooksOff
	f.Key = func(event string, entry, hook int) string {
		var snake strings.Builder
		for i, r := range event {
			if i > 0 && unicode.IsUpper(r) {
				snake.WriteByte('_')
			}
			snake.WriteRune(unicode.ToLower(r))
		}
		return slashed(file + ":" + snake.String() + ":" + strconv.Itoa(entry) + ":" + strconv.Itoa(hook))
	}
	return f
}

// slashed writes a path the same way on every system. Case does not matter in
// a path with a drive letter.
func slashed(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	if len(p) > 1 && p[1] == ':' {
		p = strings.ToLower(p)
	}
	return p
}

// Hooks reads the hooks a config holds itself.
func (c CodexConfig) Hooks(form HookForm, program ProgramFunc) []Hook {
	return form.Read(c.hooks, program)
}

// Hooks reads the hooks a requirements file holds itself.
func (r CodexRequirements) Hooks(form HookForm, program ProgramFunc) []Hook {
	return form.Read(r.hooks, program)
}

// SkillOff reports whether the config switches a skill off. The last rule
// that names the skill, or its file, wins.
func (c CodexConfig) SkillOff(name, file string) bool {
	off := false
	for _, r := range c.skills {
		if r.name != "" && r.name == name || r.path != "" && slashed(r.path) == slashed(file) {
			off = !r.on
		}
	}
	return off
}

// CodexAgent is one subagent file of Codex. Its instructions are never kept.
type CodexAgent struct{ Name, Model string }

// ReadCodexAgent reads a subagent file. The name in the file counts, not the
// file's own name.
func ReadCodexAgent(data []byte) (CodexAgent, error) {
	doc, err := tomlish.Parse(data)
	if err != nil {
		return CodexAgent{}, err
	}
	return CodexAgent{Name: strings.TrimSpace(str(doc["name"])), Model: strings.TrimSpace(str(doc["model"]))}, nil
}

// CodexEffective is the combined Codex view.
type CodexEffective struct {
	ApprovalsOff, SandboxOff bool

	HooksOff     bool // no hook runs
	UserHooksOff bool // no hook of a person runs
	HooksPinned  bool // hooks are on and a person cannot switch them off
}

// ResolveCodex combines configs given in priority order: the first config
// that sets each value wins. A requirements list that exists and lacks
// "never" (or "danger-full-access") clears that flag. Of the requirements the
// last one that sets a switch wins.
func ResolveCodex(configs []CodexConfig, reqs []CodexRequirements) CodexEffective {
	var approval, sandbox string
	var hooks, pinned, managedOnly *bool
	for _, c := range configs {
		if hooks == nil {
			hooks = c.HooksOn
		}
		if approval == "" {
			approval = c.ApprovalPolicy
		}
		if sandbox == "" {
			sandbox = c.SandboxMode
		}
	}
	e := CodexEffective{ApprovalsOff: approval == "never", SandboxOff: sandbox == "danger-full-access"}
	for _, r := range reqs {
		if r.AllowedApprovals != nil && !contains(r.AllowedApprovals, "never") {
			e.ApprovalsOff = false
		}
		if r.AllowedSandboxModes != nil && !contains(r.AllowedSandboxModes, "danger-full-access") {
			e.SandboxOff = false
		}
		if r.HooksOn != nil {
			pinned = r.HooksOn
		}
		if r.ManagedHooksOnly != nil {
			managedOnly = r.ManagedHooksOnly
		}
	}
	if pinned != nil {
		hooks = pinned
	}
	e.HooksOff = hooks != nil && !*hooks
	e.HooksPinned = pinned != nil && *pinned
	e.UserHooksOff = e.HooksOff || managedOnly != nil && *managedOnly
	return e
}

func contains(l []string, s string) bool {
	for _, e := range l {
		if e == s {
			return true
		}
	}
	return false
}
