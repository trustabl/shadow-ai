package parts

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/endpoint/internal/tomlish"
)

// Gemini CLI decides a tool call by the highest rule that fits it. A rule
// comes from a policy file or from a list in settings.json, and each place has
// a rank of its own. These are the ranks of packages/core/src/policy/config.ts
// in Gemini CLI's source, in thousandths.
const (
	geminiAdminFile   = 5000 // plus the rule's own priority, 0 to 999
	geminiMCPExcluded = 4900
	geminiExclude     = 4400
	geminiConfirm     = 4350
	geminiAllowed     = 4300
	geminiNarrowed    = 4290
	geminiCore        = 4250
	geminiCoreRest    = 4240
	geminiTrusted     = 4200
	geminiMCPAllowed  = 4100
	geminiPersonFile  = 4000 // plus the rule's own priority, 0 to 999
)

// The decisions a rule can take.
const (
	geminiAllow = "allow"
	geminiDeny  = "deny"
	geminiAsk   = "ask_user"
)

const (
	geminiShell      = "run_shell_command"
	geminiAnyMCPTool = "mcp_*"
)

// geminiNotPlanning are the modes a rule from an allow list holds in.
var geminiNotPlanning = []string{"default", "autoEdit", "yolo"}

// geminiRule is a rule that holds for every call of the tools it names. A rule
// for some calls only (a command prefix, one subagent) is counted, not kept.
type geminiRule struct {
	tool     string   // a tool's name, a pattern for MCP tools, or "*" for every tool
	server   string   // the MCP server it is for, "*" for every one, "" for no server
	decision string   // allow, deny or ask_user
	rank     int      // the highest wins
	modes    []string // the modes it holds in, empty for all
}

// GeminiSettings is what one settings.json of Gemini CLI says, or several of
// them together. The names it lists do not leave the package.
type GeminiSettings struct {
	HasPolicy    bool // it says something about approvals
	Mode         string
	Rules        Rules
	ContextFiles []string // the names of the instruction files, nil for the default

	hooksOn, skillsOn, agentsOn                              *bool
	allowed, core, confirm, exclude, mcpAllowed, mcpExcluded []string        // nil when not set
	servers                                                  map[string]bool // MCP server: trusted
	hooksOff, skillsOff                                      map[string]bool
	agentsOff                                                map[string]bool // subagent: switched off
	hooks                                                    any
}

// ReadGeminiSettings reads one decoded settings.json.
func ReadGeminiSettings(doc map[string]any) GeminiSettings {
	list := func(section, key string) []string {
		v, ok := asMap(doc[section])[key].([]any)
		if !ok {
			return nil
		}
		return append([]string{}, stringList(v)...)
	}
	set := func(section, key string) map[string]bool {
		out := map[string]bool{}
		for _, name := range list(section, key) {
			out[name] = true
		}
		return out
	}
	g := GeminiSettings{
		Mode:        strings.TrimSpace(str(asMap(doc["general"])["defaultApprovalMode"])),
		hooksOn:     boolPtr(asMap(doc["hooksConfig"])["enabled"]),
		skillsOn:    boolPtr(asMap(doc["skills"])["enabled"]),
		agentsOn:    boolPtr(asMap(doc["experimental"])["enableAgents"]),
		allowed:     list("tools", "allowed"),
		core:        list("tools", "core"),
		confirm:     list("tools", "confirmationRequired"),
		exclude:     list("tools", "exclude"),
		mcpAllowed:  list("mcp", "allowed"),
		mcpExcluded: list("mcp", "excluded"),
		servers:     map[string]bool{},
		hooksOff:    set("hooksConfig", "disabled"),
		skillsOff:   set("skills", "disabled"),
		agentsOff:   map[string]bool{},
		hooks:       doc["hooks"],
	}
	trusted := 0
	for name, v := range asMap(doc["mcpServers"]) {
		trust, _ := asMap(v)["trust"].(bool)
		g.servers[name] = trust
		if trust {
			trusted++
		}
	}
	for name, v := range asMap(asMap(doc["agents"])["overrides"]) {
		if on, ok := asMap(v)["enabled"].(bool); ok {
			g.agentsOff[name] = !on
		}
	}
	switch v := asMap(doc["context"])["fileName"].(type) {
	case string:
		g.ContextFiles = []string{v}
	case []any:
		g.ContextFiles = stringList(v)
	}
	g.Rules = Rules{
		Allow: len(g.allowed) + len(g.core) + len(g.mcpAllowed) + trusted,
		Ask:   len(g.confirm),
		Deny:  len(g.exclude) + len(g.mcpExcluded),
	}
	g.HasPolicy = g.Mode != "" || g.Rules != (Rules{}) || g.core != nil
	return g
}

// MergeGemini puts settings together as Gemini CLI does, the later ones over
// the earlier: a value or a list replaces the one before it, the lists of what
// is switched off or left out add up, and an MCP server is replaced by name.
func MergeGemini(list ...GeminiSettings) GeminiSettings {
	out := GeminiSettings{servers: map[string]bool{}, hooksOff: map[string]bool{}, skillsOff: map[string]bool{}, agentsOff: map[string]bool{}}
	flag := func(to **bool, from *bool) {
		if from != nil {
			*to = from
		}
	}
	names := func(to *[]string, from []string) {
		if from != nil {
			*to = from
		}
	}
	add := func(to, from map[string]bool) {
		for name, v := range from {
			to[name] = v
		}
	}
	for _, g := range list {
		if g.Mode != "" {
			out.Mode = g.Mode
		}
		flag(&out.hooksOn, g.hooksOn)
		flag(&out.skillsOn, g.skillsOn)
		flag(&out.agentsOn, g.agentsOn)
		names(&out.ContextFiles, g.ContextFiles)
		names(&out.allowed, g.allowed)
		names(&out.core, g.core)
		names(&out.confirm, g.confirm)
		names(&out.mcpAllowed, g.mcpAllowed)
		names(&out.mcpExcluded, g.mcpExcluded)
		out.exclude = append(out.exclude, g.exclude...)
		add(out.servers, g.servers)
		add(out.hooksOff, g.hooksOff)
		add(out.skillsOff, g.skillsOff)
		add(out.agentsOff, g.agentsOff)
	}
	return out
}

// geminiCall is the older way to write a tool in a list: name(arguments).
var geminiCall = regexp.MustCompile(`^([a-zA-Z0-9_-]+)\((.*)\)$`)

// rules turns the lists into rules, as Gemini CLI does.
func (g GeminiSettings) rules() []geminiRule {
	var out []geminiRule
	add := func(tool, server, decision string, rank int, modes []string) {
		out = append(out, geminiRule{tool: tool, server: server, decision: decision, rank: rank, modes: modes})
	}
	for _, name := range g.mcpExcluded {
		add("*", name, geminiDeny, geminiMCPExcluded, nil)
	}
	for _, tool := range g.exclude {
		add(geminiTool(tool), "", geminiDeny, geminiExclude, nil)
	}
	for _, tool := range g.confirm {
		add(geminiTool(tool), "", geminiAsk, geminiConfirm, nil)
	}
	for _, tool := range g.allowed {
		m := geminiCall.FindStringSubmatch(tool)
		switch {
		case m == nil:
			add(geminiTool(tool), "", geminiAllow, geminiAllowed, nil)
		case geminiTool(m[1]) == geminiShell:
			// Some commands only: every other command is refused.
			add(geminiShell, "", geminiDeny, geminiNarrowed, nil)
		default:
			add(m[1], "", geminiAllow, geminiAllowed, nil)
		}
	}
	for _, tool := range g.core {
		m := geminiCall.FindStringSubmatch(tool)
		switch {
		case m == nil:
			add(geminiTool(tool), "", geminiAllow, geminiCore, geminiNotPlanning)
		case geminiTool(m[1]) != geminiShell:
			add(m[1], "", geminiAllow, geminiCore, geminiNotPlanning)
		}
	}
	if g.core != nil {
		add("*", "", geminiDeny, geminiCoreRest, geminiNotPlanning)
	}
	for name, trusted := range g.servers {
		if trusted {
			add("*", name, geminiAllow, geminiTrusted, geminiNotPlanning)
		}
	}
	for _, name := range g.mcpAllowed {
		add("*", name, geminiAllow, geminiMCPAllowed, geminiNotPlanning)
	}
	return out
}

// geminiTool is a tool's name in a rule. The shell tool has an older name too.
func geminiTool(name string) string {
	if name == "ShellTool" {
		return geminiShell
	}
	return name
}

// Flags are the approvals these settings and policy files switch off together,
// in the mode a session starts in.
func (g GeminiSettings) Flags(policies ...GeminiPolicy) []string {
	var rules []geminiRule
	for _, p := range policies {
		rules = append(rules, p.rules...)
	}
	rules = append(rules, g.rules()...)
	mode := g.Mode
	switch mode {
	case "":
		mode = "default"
	case "auto_edit":
		mode = "autoEdit"
	}
	every := func(r geminiRule) bool { return r.tool == "*" && r.server == "" }
	var flags []string
	if geminiTop(rules, mode, func(r geminiRule) bool { return every(r) || r.tool == geminiShell && r.server == "" }) == geminiAllow {
		flags = append(flags, "shell_any")
	}
	if geminiTop(rules, mode, every) == geminiAllow {
		return append(flags, "approvals_off")
	}
	if geminiTop(rules, mode, func(r geminiRule) bool {
		return every(r) || r.tool == geminiAnyMCPTool || r.tool == "*" && r.server == "*"
	}) == geminiAllow {
		flags = append(flags, "auto_approve")
	}
	return flags
}

// geminiTop is the decision of the highest rule that fits, "" when none does.
// Of two rules with one rank the first wins.
func geminiTop(rules []geminiRule, mode string, fits func(geminiRule) bool) string {
	best, decision := -1, ""
	for _, r := range rules {
		if r.rank > best && (len(r.modes) == 0 || slices.Contains(r.modes, mode)) && fits(r) {
			best, decision = r.rank, r.decision
		}
	}
	return decision
}

// HookForm is how Gemini CLI writes a hook, with the hooks these settings
// switch off by name. A plugin's hooks are switched off the same way.
func (g GeminiSettings) HookForm() HookForm {
	return HookForm{Grouped: true, Runs: []string{"command"}, Off: g.hooksOff}
}

// Hooks reads the hooks of one settings.json in the given form.
func (g GeminiSettings) Hooks(form HookForm, program ProgramFunc) []Hook {
	return form.Read(g.hooks, program)
}

// HooksOff reports whether no hook runs at all.
func (g GeminiSettings) HooksOff() bool { return g.hooksOn != nil && !*g.hooksOn }

// SkillOff reports whether a skill is switched off. Case does not matter.
func (g GeminiSettings) SkillOff(name string) bool {
	if g.skillsOn != nil && !*g.skillsOn {
		return true
	}
	for off := range g.skillsOff {
		if strings.EqualFold(off, name) {
			return true
		}
	}
	return false
}

// AgentOff reports whether a subagent is switched off.
func (g GeminiSettings) AgentOff(name string) bool {
	return g.agentsOn != nil && !*g.agentsOn || g.agentsOff[name]
}

// GeminiPolicy is what one policy file holds.
type GeminiPolicy struct {
	Rules Rules
	rules []geminiRule
}

var errGeminiRule = errors.New("a rule is not valid")

// ReadGeminiPolicy reads one policy file. Gemini CLI takes nothing from a file
// with a rule that is not valid, so that is an error here too. admin is true
// for a file in the machine's folder, whose rules beat a person's.
func ReadGeminiPolicy(data []byte, admin bool) (GeminiPolicy, error) {
	doc, err := tomlish.Parse(data)
	if err != nil {
		return GeminiPolicy{}, err
	}
	base := geminiPersonFile
	if admin {
		base = geminiAdminFile
	}
	var p GeminiPolicy
	entries, ok := doc["rule"].([]any)
	if !ok && doc["rule"] != nil {
		return GeminiPolicy{}, errGeminiRule
	}
	for _, e := range entries {
		r := asMap(e)
		tools := stringList(r["toolName"])
		if t, ok := r["toolName"].(string); ok {
			tools = []string{t}
		}
		priority, ok := geminiPriority(r["priority"])
		if len(tools) == 0 || !ok {
			return GeminiPolicy{}, errGeminiRule
		}
		decision := str(r["decision"])
		switch decision {
		case geminiAllow:
			p.Rules.Allow++
		case geminiAsk:
			p.Rules.Ask++
		case geminiDeny:
			p.Rules.Deny++
		default:
			return GeminiPolicy{}, errGeminiRule
		}
		if geminiForSomeCalls(r) {
			continue
		}
		for _, tool := range tools {
			if tool != "" {
				p.rules = append(p.rules, geminiRule{tool: geminiTool(tool), server: str(r["mcpName"]),
					decision: decision, rank: base + priority, modes: stringList(r["modes"])})
			}
		}
	}
	return p, nil
}

func geminiPriority(v any) (int, bool) {
	n, ok := v.(int64)
	return int(n), ok && n >= 0 && n <= 999
}

// geminiForSomeCalls reports whether a rule holds only for some calls of its
// tool: for a command, an argument, a subagent, a kind of tool, or a run with
// nobody there.
func geminiForSomeCalls(r map[string]any) bool {
	for _, key := range []string{"argsPattern", "commandPrefix", "commandRegex", "subagent", "toolAnnotations"} {
		if _, ok := r[key]; ok {
			return true
		}
	}
	interactive, ok := r["interactive"].(bool)
	return ok && !interactive
}

// RefusesTool reports whether the machine's policy files refuse a whole tool,
// and none of their own rules lifts that.
func RefusesTool(admin []GeminiPolicy) bool {
	var rules []geminiRule
	for _, p := range admin {
		rules = append(rules, p.rules...)
	}
	for _, deny := range rules {
		if deny.decision != geminiDeny || len(deny.modes) > 0 {
			continue
		}
		if geminiTop(rules, "default", func(r geminiRule) bool {
			return r.tool == "*" && r.server == "" || r.tool == deny.tool && r.server == deny.server
		}) == geminiDeny {
			return true
		}
	}
	return false
}

// GeminiExtension is what the manifest of an extension says.
type GeminiExtension struct {
	Name, Version string
	ContextFiles  []string // nil for the default
	MCP           []MCPServer
}

// ReadGeminiExtension reads gemini-extension.json.
func ReadGeminiExtension(data []byte) (GeminiExtension, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return GeminiExtension{}, err
	}
	x := GeminiExtension{Name: str(doc["name"]), Version: str(doc["version"]), MCP: MCPServers(doc, "mcpServers")}
	switch v := doc["contextFileName"].(type) {
	case string:
		x.ContextFiles = []string{v}
	case []any:
		x.ContextFiles = stringList(v)
	}
	return x, nil
}

// GeminiLinked reports whether an extension's install file says that its real
// folder is somewhere else.
func GeminiLinked(data []byte) (bool, error) {
	doc, err := decodeObject(data)
	return str(doc["type"]) == "link", err
}

// GeminiExtensionsOff reads extension-enablement.json: the extensions that are
// switched off for work in dir. An extension is on until a rule says
// otherwise, and the last rule that fits the folder wins.
func GeminiExtensionsOff(data []byte, dir string) (map[string]bool, error) {
	doc, err := decodeObject(data)
	if err != nil {
		return nil, err
	}
	dir = strings.Trim(strings.ReplaceAll(dir, `\`, "/"), "/")
	dir = "/" + dir + "/"
	off := map[string]bool{}
	for name, v := range doc {
		for _, rule := range stringList(asMap(v)["overrides"]) {
			folder, disable := strings.CutPrefix(rule, "!")
			below, subfolders := strings.CutSuffix(folder, "*")
			if folder == dir || subfolders && strings.HasPrefix(dir, below) {
				off[name] = disable
			}
		}
	}
	return off, nil
}
