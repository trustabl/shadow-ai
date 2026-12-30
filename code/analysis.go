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
	Agents []struct {
		SDK       string `json:"sdk"`
		Class     string `json:"class"`
		Language  string `json:"language"`
		FilePath  string `json:"file_path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		Name      string `json:"name"`
		ToolRefs  []struct {
			Name string `json:"name"`
		} `json:"tool_refs"`
		HostedToolRefs []struct {
			Class string `json:"class"`
		} `json:"hosted_tool_refs"`
		MCPServerRefs []struct {
			Class string `json:"class"`
		} `json:"mcp_server_refs"`
		Opaque bool `json:"opaque"`
	} `json:"agents"`
	Tools []struct {
		Name  string          `json:"name"`
		Kind  string          `json:"kind"`
		Facts json.RawMessage `json:"facts"`
	} `json:"tools"`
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
	Findings []struct {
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

type rawRule struct {
	Tool    string `json:"tool"`
	Pattern string `json:"pattern"`
}

var slugShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// hostedShell names hosted tools that run commands or act on a machine.
var hostedShell = map[string]bool{
	"ShellTool": true, "LocalShellTool": true, "ComputerTool": true,
	"CodeInterpreterTool": true, "ApplyPatchTool": true,
}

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

// shellsOut reads the Analyzer's shells_out fact, which may be a string or a bool.
func shellsOut(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	v := strings.Trim(strings.TrimSpace(string(m["shells_out"])), `"`)
	return v == "true"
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

	privTool := map[string]bool{}
	for _, t := range raw.Tools {
		if t.Kind == "shell_invocation" || shellsOut(t.Facts) {
			privTool[t.Name] = true
		}
	}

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
		refs := map[string]bool{}
		tools, hosted, mcp := map[string]bool{}, map[string]bool{}, map[string]bool{}
		for _, r := range ra.ToolRefs {
			refs[r.Name] = true
			if privTool[r.Name] {
				ag.Privileged = true
			}
			// A tool can come with what it may do, as in Bash(git:*).
			if tool := cutTool(r.Name); validLabel(tool, 128) {
				tools[tool] = true
			} else {
				ag.Unnamed = true
			}
		}
		for _, h := range ra.HostedToolRefs {
			if hostedShell[h.Class] {
				ag.Privileged = true
			}
			if validLabel(h.Class, 128) {
				hosted[h.Class] = true
			} else {
				ag.Unnamed = true
			}
		}
		for _, m := range ra.MCPServerRefs {
			if validLabel(m.Class, 128) {
				mcp[m.Class] = true
			} else {
				ag.Unnamed = true
			}
		}
		ag.Tools, ag.HostedTools, ag.MCPServers = sortedKeys(tools), sortedKeys(hosted), sortedKeys(mcp)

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
				hit = refs[f.tool]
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
