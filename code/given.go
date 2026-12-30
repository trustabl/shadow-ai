package code

import (
	"bytes"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The Analyzer lists the tools and MCP servers it could tie to an agent. It says little of
// what it could not: nothing of a list held in a variable, of a tool added by a decorator
// or of a server given under another name. So an agent with none listed has none only
// when its code shows that there is no more, which this file finds out.

func nameSet(names string) map[string]bool {
	out := map[string]bool{}
	for _, n := range strings.Fields(names) {
		out[n] = true
	}
	return out
}

// The tools that come with a framework or a provider, by the names the Analyzer gives
// them. A tool in none of these sets is known only when the Analyzer read its code.
var (
	// runsThings are the ones that run commands or code, or act on a machine.
	runsThings = nameSet(`
		ShellTool LocalShellTool ComputerTool CodeInterpreterTool ApplyPatchTool
		BashTool ExecuteBashTool RunSkillScriptTool RunSkillInlineScriptTool
		PythonREPL PythonREPLTool PythonAstREPLTool CodeExecutionTool
		shell python_repl use_computer load_tool cron
		anthropic.tools.bash anthropic.tools.computer anthropic.tools.codeExecution
		openai.tools.localShell openai.tools.computerUsePreview openai.tools.codeInterpreter
		google.tools.codeExecution`)

	// onlyReads are the ones that search, fetch or read.
	onlyReads = nameSet(`
		WebSearchTool FileSearchTool GoogleSearchTool VertexAiSearchTool DiscoveryEngineSearchTool
		EnterpriseSearchTool GoogleMapsGroundingTool UrlContextTool LoadWebPage ExitLoopTool
		FileReadTool DirectoryReadTool DirectorySearchTool ScrapeWebsiteTool SeleniumScrapingTool
		WebsiteSearchTool SerperDevTool JSONSearchTool PDFSearchTool CSVSearchTool RequestsGetTool`)

	// serverTools are the ones through which an agent uses an MCP server.
	serverTools = nameSet(`HostedMCPTool MCPToolset McpToolset`)

	// claudeReads are the tools of Claude Code that search, fetch, read or plan. An
	// agent of the Claude Agent SDK gets its tools by these names.
	claudeReads = nameSet(`Read Grep Glob LS NotebookRead WebFetch WebSearch TodoWrite`)
)

const claudeSDK = "claude_agent_sdk"

// serverLists are the arguments that give an agent a list of MCP servers.
var serverLists = nameSet(`mcp_servers mcpServers mcps`)

// declaration is how the code of one framework makes an agent.
type declaration struct {
	// needs is the argument that must be given by name for an agent with no tools listed to
	// have none. It is the first one: the Analyzer leaves out what is given by place, and
	// nothing is when that one has its name. Or it is tools, where an agent has every tool
	// there is unless some are named.
	needs string
	// plain are the arguments that give the agent no tool and no server.
	plain map[string]bool
}

// declarations are the kinds of agent whose code can name everything they are given. A
// framework that adds tools with a decorator, or some of its own, is not among them, nor
// is CrewAI, where a task can hand its agent other tools.
var declarations = map[string]declaration{
	"openai_agents Agent": {"name", nameSet(`
		name handoff_description instructions handoffs model model_settings mcp_config input_guardrails
		output_guardrails output_type hooks tool_use_behavior reset_tool_choice`)},
	claudeSDK + " AgentDefinition": {"tools", nameSet(`
		description prompt model disallowedTools initialPrompt maxTurns effort background`)},
	"google_adk LlmAgent": {"", nameSet(`
		name description model instruction global_instruction static_instruction sub_agents
		generate_content_config disallow_transfer_to_parent disallow_transfer_to_peers include_contents
		input_schema output_schema output_key planner before_agent_callback after_agent_callback
		before_model_callback after_model_callback on_model_error_callback before_tool_callback
		after_tool_callback on_tool_error_callback`)},
	"google_adk SequentialAgent": {"", adkFlow},
	"google_adk ParallelAgent":   {"", adkFlow},
	"google_adk LoopAgent":       {"", adkFlow},
	"langchain CreateAgent": {"model", nameSet(`
		model system_prompt response_format state_schema context_schema checkpointer store
		interrupt_before interrupt_after debug name cache`)},
	"langchain ReactAgent": {"model", nameSet(`
		model prompt response_format pre_model_hook post_model_hook state_schema context_schema
		config_schema checkpointer store interrupt_before interrupt_after debug version name
		llm output_parser tools_renderer stop_sequence`)},
	"langchain AgentExecutor": {"tools", nameSet(`
		agent verbose max_iterations max_execution_time early_stopping_method handle_parsing_errors
		return_intermediate_steps callbacks memory tags metadata trim_intermediate_steps name`)},
}

// adkFlow are the arguments of an agent that only runs others.
var adkFlow = nameSet(`name description sub_agents max_iterations before_agent_callback after_agent_callback`)

// argument is what the scan reads of one argument of the call that makes an agent: what
// kind of value it is, how many items a list has, and its parts by name. A prompt is such an
// argument too, so no value is read but True.
type argument struct {
	kind  string
	items int  // without comments
	named bool // a list, and each item is a name, a text or a call
	empty bool // None, or a list with nothing in it
	on    bool // True
	parts map[string]argument
}

// UnmarshalJSON never fails: what is in an odd shape says nothing, and the rest of the
// agent is read all the same.
func (a *argument) UnmarshalJSON(data []byte) error {
	var raw struct {
		Value struct {
			Kind string   `json:"kind"`
			Text trueText `json:"text"`
			List []item   `json:"list"`
		} `json:"value"`
		Children map[string]argument `json:"children"`
	}
	_ = json.Unmarshal(data, &raw)
	v := raw.Value
	*a = argument{kind: v.Kind, on: v.Kind == "literal_bool" && bool(v.Text), parts: raw.Children, named: v.Kind == "list"}
	for _, i := range v.List {
		if !i.comment {
			a.items++
			a.named = a.named && i.named
		}
	}
	a.empty = v.Kind == "literal_none" || v.Kind == "list" && a.items == 0
	return nil
}

// item is what is read of an item of a list.
type item struct{ comment, named bool }

func (i *item) UnmarshalJSON(data []byte) error {
	var raw struct{ Kind, Text string }
	_ = json.Unmarshal(data, &raw)
	*i = item{comment: isComment(raw.Text), named: raw.Kind == "name_ref" || raw.Kind == "literal_string" || raw.Kind == "call"}
	return nil
}

// isComment reports whether an item is a comment, which the Analyzer lists like any other.
func isComment(item string) bool {
	return strings.HasPrefix(item, "#") || strings.HasPrefix(item, "//") || strings.HasPrefix(item, "/*")
}

// counted is an item of a list of which only the length is read.
type counted struct{}

func (*counted) UnmarshalJSON([]byte) error { return nil }

// trueText is whether a text says true, which is all that is read of it.
type trueText bool

func (t *trueText) UnmarshalJSON(data []byte) error {
	*t = trueText(bytes.EqualFold(data, []byte(`"true"`)))
	return nil
}

// namesAll reports whether the code that makes the agent names every tool it gives it, and
// gives it nothing else that can bring a tool or a server. An agent in TypeScript never
// does: the Analyzer passes over { tools } and { ...options } without a word.
func (a rawAgent) namesAll() bool {
	d, ok := declarations[a.SDK+" "+a.Class]
	if !ok || a.Language != "python" || a.Opaque {
		return false
	}
	tools, given := a.Kwargs.parts["tools"]
	if given && tools.kind != "list" && !tools.empty || tools.items != len(a.ToolRefs)+len(a.HostedToolRefs) {
		return false
	}
	if tools.items == 0 && d.needs != "" {
		if first, ok := a.Kwargs.parts[d.needs]; !ok || first.empty {
			return false
		}
	}
	for name, arg := range a.Kwargs.parts {
		if name != "tools" && !d.plain[name] && !arg.empty {
			return false
		}
	}
	return true
}

// unlisted reports whether a list that the code gives the agent can hold more than the
// Analyzer ties to it: it is not written out there, or an item of it is worked out while the
// code runs. A framework can bring a tool in other ways too, such as a decorator, which this
// does not say.
func (a rawAgent) unlisted(inRepo repoTools) bool {
	tools, given := a.Kwargs.parts["tools"]
	switch {
	case a.Opaque:
		return true
	case a.SDK == claudeSDK && (!given || tools.empty): // it can have every tool there is
		return true
	case !given && a.Language != "python": // see namesAll
		return true
	case given && !tools.empty && (!tools.named || tools.items != len(a.ToolRefs)+len(a.HostedToolRefs)):
		return true
	}
	servers, listed := 0, false
	for name := range serverLists {
		if arg, given := a.Kwargs.parts[name]; given {
			if !arg.named && !arg.empty {
				return true
			}
			servers, listed = servers+arg.items, true
		}
	}
	if !listed { // { mcpServers } reads the same as none, and a server there can be the agent's
		return a.Language != "python" && inRepo.servers[a.SDK]
	}
	return servers != len(a.MCPServerRefs)
}

// runsCode reports whether the agent runs commands or code by what it is, with no tool that
// says so.
func (a rawAgent) runsCode() bool {
	switch a.SDK + " " + a.Class {
	case "autogen CodeExecutorAgent", "smolagents CodeAgent":
		return true
	case "openai_agents SandboxAgent":
		// It has a shell in its sandbox unless it is given other capabilities.
		_, given := a.Kwargs.parts["capabilities"]
		return !given && !a.Opaque
	case "google_adk LlmAgent":
		return a.Kwargs.parts["code_executor"].kind == "call"
	case "crewai Agent":
		return a.Kwargs.parts["allow_code_execution"].on
	}
	return false
}

// serverNames are the names the code gives the MCP servers of the main agent of a TypeScript
// program. The Analyzer lists such a server by its kind, and one with no kind not at all.
func (a rawAgent) serverNames() []string {
	if a.SDK != claudeSDK {
		return nil
	}
	return slices.Collect(maps.Keys(a.Kwargs.parts["options"].parts["mcpServers"].parts))
}

// toolAt is the file of a tool and its name there. The Analyzer's findings on it have both.
type toolAt struct{ path, name string }

// repoTool is a tool the Analyzer found in the code of the repo.
type repoTool struct {
	at   toolAt
	runs bool // its code runs commands or code
	read bool // its code was read
}

// repoTools are the tools of a repo by the name its code has for them. For a tool made by a
// call, as in search = StructuredTool.from_function(find), that is the variable that holds it.
// ofMCP are the ones made for an MCP server, by the name the server gives them. servers says for
// which frameworks code in JavaScript or TypeScript makes an MCP server.
type repoTools struct {
	byName, ofMCP map[string][]repoTool
	servers       map[string]bool
}

func toolsOf(raw []rawTool, servers []rawServer) repoTools {
	out := repoTools{map[string][]repoTool{}, map[string][]repoTool{}, map[string]bool{}}
	for _, s := range servers {
		if s.Language != "python" {
			out.servers[s.SDK] = true
		}
	}
	for _, t := range raw {
		// The Analyzer lists a tool made by a call also when it did not find the function
		// behind it. Such a tool has no parameters.
		tool := repoTool{at: toolAt{slashPath(t.FilePath), t.Name}, runs: t.Kind == "shell_invocation" || runsByFacts(t.Facts),
			read: t.VarName == "" || len(t.ParamNames) > 0}
		name := t.VarName
		if name == "" {
			name = t.Name
		}
		out.byName[name] = append(out.byName[name], tool)
		if t.Kind == "claude_sdk_tool" || t.Kind == "mcp_tool" {
			out.ofMCP[t.Name] = append(out.ofMCP[t.Name], tool)
		}
	}
	return out
}

// meant are the tools that the code of a file can mean, of the ones with the name it uses:
// those of that file, else all of them.
func meant(named []repoTool, path string) []repoTool {
	var here []repoTool
	for _, t := range named {
		if t.at.path == path {
			here = append(here, t)
		}
	}
	if len(here) > 0 {
		return here
	}
	return named
}

// behind returns what is known of tools of which an agent has one: where the findings on it can
// be, whether it runs commands or code, and whether its code was read. Tools that differ in
// what they run say neither.
func (r repoTools) behind(tools []repoTool) (at []toolAt, runs, read bool) {
	running := 0
	read = len(tools) > 0
	for _, t := range tools {
		at = append(at, t.at)
		itRuns := t.runs
		if !t.read {
			// The function behind it can be listed on its own, for the commands it runs.
			for _, f := range meant(r.byName[t.at.name], t.at.path) {
				at, itRuns = append(at, f.at), itRuns || f.runs
			}
		}
		if itRuns {
			running++
		}
		read = read && t.read
	}
	runs = running > 0 && running == len(tools)
	return at, runs, read && (runs || running == 0)
}

// runsByFacts reads what the Analyzer says of a tool's code: that it runs commands, or code
// it is handed. Each fact may be a string or a bool.
func runsByFacts(raw json.RawMessage) bool {
	var facts map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &facts) != nil {
		return false
	}
	for _, name := range []string{"shells_out", "code_exec"} {
		if strings.Trim(strings.TrimSpace(string(facts[name])), `"`) == "true" {
			return true
		}
	}
	return false
}

var (
	// pythonName is a name in Python code, such as search or shop.search.
	pythonName = regexp.MustCompile(`^[\pL_][\pL\pM\pN_]*(\.[\pL_][\pL\pM\pN_]*)*$`)

	// oneText is a text in its quotes, which 'a' if x else 'b' is not.
	oneText = regexp.MustCompile(`(?s)^("([^"\\]|\\.)*"|'([^'\\]|\\.)*')$`)

	// pythonTexts are the texts in a piece of Python code, and pythonCalls its round brackets
	// that hold no others, with what is in them.
	pythonTexts = regexp.MustCompile(`(?s)""".*?"""|'''.*?'''|"([^"\\]|\\.)*"|'([^'\\]|\\.)*'`)
	pythonCalls = regexp.MustCompile(`\([^()]*\)`)
)

// called is a piece of Python code without what its calls are given: make for make("a", f(b)).
// Brackets more than 16 deep stay.
func called(code string) string {
	code = pythonTexts.ReplaceAllString(code, `""`)
	for range 16 {
		code = pythonCalls.ReplaceAllString(code, "")
	}
	return strings.TrimSpace(code)
}

// spelled returns what the code names as a tool or a server, a call with what it is given, and
// "" when it names none. The Claude Agent SDK takes names as texts, whose quotes the Analyzer can
// keep. In any other agent's list a text names none. What is in a list in Python comes as it is
// written, so it can be an expression, such as search or browse, which is not the name of a tool.
func (a rawAgent) spelled(item string) string {
	switch {
	case a.SDK == claudeSDK && oneText.MatchString(item):
		return item[1 : len(item)-1]
	case strings.HasPrefix(item, `"`), strings.HasPrefix(item, "'"):
		return ""
	case a.Language == "python" && !pythonName.MatchString(called(item)):
		return ""
	}
	return item
}

// mcpTool splits the name Claude Code gives a tool of an MCP server, mcp__server__tool. The
// tool is empty when the name stands for every tool of the server.
func mcpTool(name string) (server, tool string, ok bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return "", "", false
	}
	server, tool, _ = strings.Cut(rest, "__")
	return server, tool, true
}

// readGiven fills in what the code gives the agent: its tools, its servers, whether it runs
// commands or code, and whether that is all. It returns where the findings on its tools
// are.
func readGiven(ag *Agent, ra rawAgent, inRepo repoTools) map[toolAt]bool {
	ra.ToolRefs = slices.DeleteFunc(ra.ToolRefs, func(r rawToolRef) bool { return isComment(r.Name) })
	ra.MCPServerRefs = slices.DeleteFunc(ra.MCPServerRefs, func(r rawClassRef) bool { return isComment(r.Class) })
	all, unlisted, runs := ra.namesAll(), ra.unlisted(inRepo), ra.runsCode()
	refs := map[toolAt]bool{}
	tools, hosted, servers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	// A name can come with more: what a tool may do, as in Bash(git:*), or the call that
	// makes a server, with its address. One that a report cannot hold is left out.
	keep := func(set map[string]bool, name string) {
		if name = cutTool(name); validLabel(name, 128) {
			set[name] = true
		} else {
			all, unlisted = false, true
		}
	}
	for _, r := range ra.ToolRefs {
		name := ra.spelled(r.Name)
		if name == "" {
			all, unlisted = false, true
			continue
		}
		named := inRepo.byName[name]
		server, tool, ofMCP := mcpTool(name)
		if ofMCP = ofMCP && ra.SDK == claudeSDK; ofMCP {
			keep(servers, server)
			named = inRepo.ofMCP[tool]
		}
		at, runsIt, read := inRepo.behind(meant(named, ag.Path))
		read = read && !r.External && !ofMCP
		if ra.SDK == claudeSDK {
			anyCommand := bareBashEntry(name)
			runsIt, read = runsIt || anyCommand, read || anyCommand || claudeReads[cutTool(name)]
		}
		if serverTools[cutTool(name)] {
			keep(servers, name)
			read = false
		} else {
			keep(tools, name)
		}
		for _, t := range at {
			refs[t] = true
		}
		runs, all = runs || runsIt, all && read
	}
	for _, h := range ra.HostedToolRefs {
		if serverTools[h.Class] {
			keep(servers, h.Class)
			all = false
			continue
		}
		keep(hosted, h.Class)
		runs, all = runs || runsThings[h.Class], all && (runsThings[h.Class] || onlyReads[h.Class])
	}
	named := ra.serverNames()
	if len(named) == 0 {
		for _, m := range ra.MCPServerRefs {
			named = append(named, m.Class)
		}
	}
	for _, name := range named {
		keep(servers, ra.spelled(name))
		all = false // what its tools do is not in the code
	}
	ag.Tools, ag.HostedTools, ag.MCPServers = sortedKeys(tools), sortedKeys(hosted), sortedKeys(servers)
	ag.Privileged, ag.AllRead, ag.Unlisted = runs, all, unlisted
	return refs
}
