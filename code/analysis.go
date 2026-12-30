package code

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// skillFact is what the scan keeps of a Claude Code skill.
type skillFact struct {
	Path     string
	Name     string
	Tools    []string
	ShellAny bool
}

// subagentFact is what the scan keeps of a Claude Code subagent.
type subagentFact struct {
	Path  string
	Name  string
	Model string
	Tools []string
}

// settingsFact is what the scan keeps of one Claude Code settings file.
type settingsFact struct {
	Path           string
	Allow, Ask     int
	Deny           int
	ShellAllow     bool // allow list has a bare Bash or Bash(*)
	ShellDenyOrAsk bool // deny or ask list has a bare Bash or Bash(*)
	DefaultMode    string
}

// analysis is the allow-listed part of the Analyzer's JSON.
type analysis struct {
	Agents       []Agent
	Skills       []skillFact
	Subagents    []subagentFact
	Settings     []settingsFact
	FileFindings map[string]schema.Findings
	FilesSkipped int
	RulesStale   bool
	RulesSkipped int
}

// The raw shapes below list only the fields the scan reads. Everything else
// in the Analyzer's output is never decoded, so it cannot reach a report.
type rawScan struct {
	Agents    []rawAgent `json:"agents"`
	Tools     []rawTool  `json:"tools"`
	Subagents []struct {
		Name     string   `json:"name"`
		Tools    []string `json:"tools"`
		Model    string   `json:"model"`
		FilePath string   `json:"file_path"`
	} `json:"subagents"`
	Skills []struct {
		Name         string   `json:"name"`
		AllowedTools []string `json:"allowed_tools"`
		FilePath     string   `json:"file_path"`
	} `json:"skills"`
	ClaudeSettings []struct {
		FilePath    string `json:"file_path"`
		Permissions struct {
			Allow []rawRule `json:"allow"`
			Ask   []rawRule `json:"ask"`
			Deny  []rawRule `json:"deny"`
		} `json:"permissions"`
		DefaultMode string `json:"default_mode"`
	} `json:"claude_settings"`
	MCPServers []rawServer `json:"mcp_servers"`
	Findings   []struct {
		RuleID    string `json:"rule_id"`
		Scope     string `json:"scope"`
		Severity  string `json:"severity"`
		ToolName  string `json:"tool_name"`
		FilePath  string `json:"file_path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	} `json:"findings"`
	Coverage struct {
		FilesSkipped int `json:"files_skipped"`
	} `json:"coverage"`
	RulesStale   bool              `json:"rules_stale"`
	RulesSkipped []json.RawMessage `json:"rules_skipped"`
}

type rawAgent struct {
	SDK       string `json:"sdk"`
	Class     string `json:"class"`
	Language  string `json:"language"`
	FilePath  string `json:"file_path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Name      string `json:"name"`
	// Kwargs has the arguments of the call that makes the agent as its parts.
	Kwargs         argument      `json:"kwargs"`
	ToolRefs       []rawToolRef  `json:"tool_refs"`
	HostedToolRefs []rawClassRef `json:"hosted_tool_refs"`
	MCPServerRefs  []rawClassRef `json:"mcp_server_refs"`
	Opaque         bool          `json:"opaque"`
}

// rawServer is an MCP server that the code makes for its agents.
type rawServer struct {
	SDK      string `json:"sdk"`
	Language string `json:"language"`
}

type rawToolRef struct {
	Name string `json:"name"`
	// External is true for a tool that is not in the code of the repo, or that the
	// Analyzer does not know there.
	External bool `json:"external"`
}

type rawClassRef struct {
	Class string `json:"class"`
}

type rawTool struct {
	Name string `json:"name"`
	// VarName is the variable that holds a tool made by a call.
	VarName    string          `json:"var_name"`
	FilePath   string          `json:"file_path"`
	Kind       string          `json:"kind"`
	ParamNames []counted       `json:"param_names"`
	Facts      json.RawMessage `json:"facts"`
}

type rawRule struct {
	Tool    string `json:"tool"`
	Pattern string `json:"pattern"`
}

var slugShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// cutTool returns the text before the first "(", trimmed.
func cutTool(s string) string {
	if i := strings.IndexByte(s, '('); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func slashPath(p string) string { return strings.ReplaceAll(p, `\`, "/") }

// bareBash reports whether a permission rule is a bare Bash or Bash(*).
func bareBash(r rawRule) bool {
	return r.Tool == "Bash" && (r.Pattern == "" || r.Pattern == "*")
}

// bareBashEntry reports whether an allowed-tools entry is a bare Bash or Bash(*).
func bareBashEntry(s string) bool {
	s = strings.TrimSpace(s)
	return s == "Bash" || s == "Bash(*)"
}

// toolSet cuts each entry at its first "(", keeps the label-safe ones and
// returns them as a sorted set.
func toolSet(in []string) []string {
	set := map[string]bool{}
	for _, s := range in {
		if c := cutTool(s); validLabel(c, 128) {
			set[c] = true
		}
	}
	return sortedKeys(set)
}

func sortedKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func labelOrEmpty(s string) string {
	if validLabel(s, 128) {
		return s
	}
	return ""
}

func addCount(f *schema.Findings, sev string) {
	switch strings.ToLower(sev) {
	case "low":
		f.Low++
	case "medium":
		f.Medium++
	case "high":
		f.High++
	case "critical":
		f.Critical++
	}
}

// decodeAnalysis reads the Analyzer's JSON and keeps only the allow-listed facts.
func decodeAnalysis(data []byte) (*analysis, error) {
	var raw rawScan
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	a := &analysis{
		FileFindings: map[string]schema.Findings{},
		FilesSkipped: raw.Coverage.FilesSkipped,
		RulesStale:   raw.RulesStale,
		RulesSkipped: len(raw.RulesSkipped),
	}

	inRepo := toolsOf(raw.Tools, raw.MCPServers)

	type finding struct {
		rule, scope, tool, path string
		start, end              int
		sev                     string
	}
	var fs []finding
	for _, f := range raw.Findings {
		sev := strings.ToLower(f.Severity)
		if sev != "low" && sev != "medium" && sev != "high" && sev != "critical" {
			continue
		}
		fl := finding{rule: f.RuleID, scope: f.Scope, tool: f.ToolName, path: slashPath(f.FilePath),
			start: f.StartLine, end: f.EndLine, sev: sev}
		fs = append(fs, fl)
		if fl.path != "" {
			c := a.FileFindings[fl.path]
			addCount(&c, sev)
			a.FileFindings[fl.path] = c
		}
	}

	for _, ra := range raw.Agents {
		path := slashPath(ra.FilePath)
		if path == "" {
			continue
		}
		ag := Agent{
			ID:        AgentID(ra.SDK, ra.Class, path, ra.Name),
			SDK:       labelOrEmpty(ra.SDK),
			Class:     labelOrEmpty(ra.Class),
			Language:  labelOrEmpty(ra.Language),
			Path:      path,
			Name:      labelOrEmpty(ra.Name),
			StartLine: ra.StartLine,
			EndLine:   ra.EndLine,
			Opaque:    ra.Opaque,
		}
		refs := readGiven(&ag, ra, inRepo)

		rules := map[string]bool{}
		for _, f := range fs {
			hit := false
			switch f.scope {
			case "agent":
				if f.path == path {
					if ra.EndLine == 0 {
						hit = f.start == ra.StartLine
					} else {
						hit = f.start >= ra.StartLine && f.start <= ra.EndLine
					}
				}
			case "tool":
				hit = refs[toolAt{f.path, f.tool}]
			}
			if hit {
				addCount(&ag.Findings, f.sev)
				if validLabel(f.rule, 64) {
					rules[f.rule] = true
				}
			}
		}
		ag.Rules = sortedKeys(rules)
		a.Agents = append(a.Agents, ag)
	}
	assignIDs(a.Agents)

	for _, s := range raw.Skills {
		path := slashPath(s.FilePath)
		if path == "" {
			continue
		}
		f := skillFact{Path: path, Name: labelOrEmpty(s.Name), Tools: toolSet(s.AllowedTools)}
		for _, t := range s.AllowedTools {
			if bareBashEntry(t) {
				f.ShellAny = true
			}
		}
		a.Skills = append(a.Skills, f)
	}
	for _, s := range raw.Subagents {
		path := slashPath(s.FilePath)
		if path == "" {
			continue
		}
		a.Subagents = append(a.Subagents, subagentFact{Path: path, Name: labelOrEmpty(s.Name),
			Model: labelOrEmpty(s.Model), Tools: toolSet(s.Tools)})
	}
	for _, s := range raw.ClaudeSettings {
		path := slashPath(s.FilePath)
		if path == "" {
			continue
		}
		p := s.Permissions
		f := settingsFact{Path: path, Allow: len(p.Allow), Ask: len(p.Ask), Deny: len(p.Deny)}
		for _, r := range p.Allow {
			if bareBash(r) {
				f.ShellAllow = true
			}
		}
		for _, r := range append(append([]rawRule{}, p.Deny...), p.Ask...) {
			if bareBash(r) {
				f.ShellDenyOrAsk = true
			}
		}
		if m := strings.ToLower(s.DefaultMode); slugShape.MatchString(m) {
			f.DefaultMode = m
		}
		a.Settings = append(a.Settings, f)
	}
	return a, nil
}
