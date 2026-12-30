package code

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// repoToolsJSON are the tools the Analyzer found in the repo of these tests, whose agent is in
// a.py. The ones with a variable are made by a call, and of two of those it did not find the
// function. A few names are in more than one file.
const repoToolsJSON = `[
	{"name":"lookup","kind":"openai_tool","file_path":"t.py","param_names":["order"]},
	{"name":"no_arguments","kind":"openai_tool","file_path":"t.py"},
	{"name":"run_it","kind":"openai_tool","file_path":"t.py","param_names":["cmd"],"facts":{"shells_out":"true"}},
	{"name":"evaluate","kind":"openai_tool","file_path":"t.py","param_names":["code"],"facts":{"code_exec":true}},
	{"name":"find_order","var_name":"finder","kind":"langchain_tool","file_path":"t.py","param_names":["order"]},
	{"name":"wrapped_shell","var_name":"wrapped","kind":"langchain_tool","file_path":"t.py","param_names":["cmd"],"facts":{"shells_out":"true"}},
	{"name":"elsewhere","var_name":"imported","kind":"langchain_tool","file_path":"t.py"},
	{"name":"remote_shell","var_name":"imported_shell","kind":"langchain_tool","file_path":"t.py"},
	{"name":"remote_shell","kind":"shell_invocation","file_path":"u.py","param_names":["cmd"],"facts":{"shells_out":"true"}},
	{"name":"deploy","kind":"claude_sdk_tool","file_path":"t.py","param_names":["args"],"facts":{"shells_out":"true"}},
	{"name":"search","kind":"shell_invocation","file_path":"t.py","param_names":["query"],"facts":{"shells_out":"true"}},
	{"name":"local","kind":"openai_tool","file_path":"a.py","param_names":["order"]},
	{"name":"other","var_name":"local","kind":"langchain_tool","file_path":"t.py","param_names":["cmd"],"facts":{"shells_out":"true"}},
	{"name":"either","kind":"openai_tool","file_path":"t.py","param_names":["order"]},
	{"name":"either","kind":"openai_tool","file_path":"u.py","param_names":["order"],"facts":{"shells_out":"true"}}]`

// given is an agent as the scan reads it from the Analyzer's answer. kind is its SDK and its
// class, after "typescript " for one that is not in Python. args are its arguments, each with
// the kind of its value, a list with its length. refs are the tools the Analyzer ties to it:
// "~name" is one it does not know, "#class" one that comes with a framework or a provider, and
// "@class" an MCP server.
func given(t *testing.T, kind, args string, refs ...string) Agent {
	t.Helper()
	language := "python"
	if rest, ok := strings.CutPrefix(kind, "typescript "); ok {
		language, kind = "typescript", rest
	}
	sdk, class, _ := strings.Cut(kind, " ")
	children := map[string]any{}
	for _, a := range strings.Fields(args) {
		name, value, _ := strings.Cut(a, "=")
		v := map[string]any{"kind": value, "text": "PLANTED"}
		if text, ok := strings.CutPrefix(value, "bool:"); ok {
			v["kind"], v["text"] = "literal_bool", text
		} else if n, ok := strings.CutPrefix(value, "list:"); ok {
			items, _ := strconv.Atoi(n)
			v["kind"], v["list"] = "list", make([]map[string]string, items)
		}
		children[name] = map[string]any{"value": v}
	}
	tools, hosted, servers := []any{}, []any{}, []any{}
	for _, r := range refs {
		switch r[0] {
		case '~':
			tools = append(tools, map[string]any{"name": r[1:], "external": true})
		case '#':
			hosted = append(hosted, map[string]any{"class": r[1:]})
		case '@':
			servers = append(servers, map[string]any{"class": r[1:]})
		default:
			tools = append(tools, map[string]any{"name": r, "external": false})
		}
	}
	data, err := json.Marshal(map[string]any{
		"agents": []any{map[string]any{"sdk": sdk, "class": class, "language": language, "file_path": "a.py", "start_line": 1,
			"kwargs": map[string]any{"children": children}, "tool_refs": tools, "hosted_tool_refs": hosted, "mcp_server_refs": servers}},
		"tools": json.RawMessage(repoToolsJSON),
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := decodeAnalysis(data)
	if err != nil || len(a.Agents) != 1 {
		t.Fatalf("%s: %+v %v", data, a, err)
	}
	return a.Agents[0]
}

// An agent has no more than what is listed only when its code names all of it. The
// Analyzer says nothing of the rest.
func TestGiven_AllRead(t *testing.T) {
	const (
		openai  = "openai_agents Agent"
		claude  = "claude_agent_sdk AgentDefinition"
		adk     = "google_adk LlmAgent"
		created = "langchain CreateAgent"
	)
	for name, tc := range map[string]struct {
		kind, args string
		refs       []string
		want       bool
	}{
		"no tools":                             {openai, "name=literal_string instructions=literal_string model=name_ref", nil, true},
		"tools=None, mcp_servers=[]":           {openai, "name=literal_string tools=literal_none mcp_servers=list:0", nil, true},
		"tools of the repo":                    {openai, "name=literal_string tools=list:3", []string{"lookup", "no_arguments", "run_it"}, true},
		"one of its file, named elsewhere too": {openai, "name=literal_string tools=list:1", []string{"local"}, true},
		"one of two that differ":               {openai, "name=literal_string tools=list:1", []string{"either"}, false},
		"a web search and a shell":             {openai, "name=literal_string tools=list:2", []string{"#WebSearchTool", "#ShellTool"}, true},
		"tools=TOOLS":                          {openai, "name=literal_string tools=name_ref", nil, false},
		"tools=[lookup, *more]":                {openai, "name=literal_string tools=list:2", []string{"lookup", "~*more"}, false},
		"an item that is not listed":           {openai, "name=literal_string tools=list:2", []string{"lookup"}, false},
		"tools=[lookup, lookup or run_it]":     {openai, "name=literal_string tools=list:2", []string{"lookup", "lookup or run_it"}, false},
		"a tool from a package":                {openai, "name=literal_string tools=list:1", []string{"~other.search"}, false},
		"a name no report can hold":            {openai, "name=literal_string tools=list:1", []string{"~a\"b"}, false},
		"a tool that uses other tools":         {openai, "name=literal_string tools=list:1", []string{"#ToolSearchTool"}, false},
		"an MCP server":                        {openai, "name=literal_string mcp_servers=list:1", []string{"@MCPServerStdio"}, false},
		"mcp_servers=servers":                  {openai, "name=literal_string mcp_servers=name_ref", nil, false},
		"a prompt kept at the provider":        {openai, "name=literal_string prompt=unknown", nil, false},
		"the name given by place":              {openai, "instructions=literal_string", nil, false},
		"a tool made by a call":                {created, "model=literal_string tools=list:1", []string{"finder"}, true},
		"a tool made by a call from elsewhere": {created, "model=literal_string tools=list:1", []string{"imported"}, false},
		"middleware":                           {created, "model=literal_string tools=list:0 middleware=list:1", nil, false},
		"the model given by place":             {created, "system_prompt=literal_string", nil, false},
		"an executor":                          {"langchain AgentExecutor", "agent=name_ref tools=list:1", []string{"lookup"}, true},
		"an executor with no tools":            {"langchain AgentExecutor", "agent=name_ref", nil, false},
		"a flow of agents":                     {"google_adk SequentialAgent", "name=literal_string sub_agents=list:2", nil, true},
		"code_executor=executor":               {adk, "name=literal_string code_executor=name_ref", nil, false},
		"code_executor=None":                   {adk, "name=literal_string code_executor=literal_none", nil, true},
		"a text among the tools":               {adk, "name=literal_string tools=list:1", []string{`~'lookup'`}, false},
		"tools that a task can add to":         {"crewai Agent", "role=literal_string tools=list:1", []string{"lookup"}, false},
		"a subagent that reads":                {claude, "description=literal_string prompt=literal_string tools=list:2", []string{`~"Read"`, `~'Grep'`}, true},
		"a subagent with no tools named":       {claude, "description=literal_string prompt=literal_string", nil, false},
		"a subagent that writes files":         {claude, "description=literal_string tools=list:1", []string{`~"Write"`}, false},
		"a subagent with a tool of a server":   {claude, "description=literal_string tools=list:1", []string{`~"mcp__shop__lookup"`}, false},
		"a subagent with some commands":        {claude, "description=literal_string tools=list:1", []string{`~"Bash(git:*)"`}, false},
		"tools added by a decorator":           {"pydantic_ai PydanticAgent", "model=literal_string", nil, false},
		"a framework that is not known":        {"new_sdk Agent", "name=literal_string", nil, false},
	} {
		if got := given(t, tc.kind, tc.args, tc.refs...); got.AllRead != tc.want {
			t.Errorf("%s: %+v, want all read %v", name, got, tc.want)
		}
	}
}

// inLists is an agent whose lists of tools and servers have these entries, each with the kind that
// the Analyzer gives it, as in "name_ref lookup". In Python it ties every entry to the agent, also a
// comment, and in TypeScript only those that it knows.
func inLists(t *testing.T, language, kind string, tools, servers []string) Agent {
	t.Helper()
	sdk, class, _ := strings.Cut(kind, " ")
	text := map[string]any{"value": map[string]string{"kind": "literal_string", "text": "PLANTED"}}
	children := map[string]any{"name": text}
	if sdk == claudeSDK {
		children = map[string]any{"description": text}
	}
	list := func(argument, key string, entries []string) []any {
		if entries == nil {
			return nil
		}
		items, refs := []any{}, []any{}
		for _, e := range entries {
			kind, text, _ := strings.Cut(e, " ")
			items = append(items, map[string]string{"kind": kind, "text": text})
			if language == "python" || kind == "name_ref" {
				refs = append(refs, map[string]any{key: text, "external": text != "lookup" && text != "no_arguments"})
			}
		}
		children[argument] = map[string]any{"value": map[string]any{"kind": "list", "text": "PLANTED", "list": items}}
		return refs
	}
	data, err := json.Marshal(map[string]any{
		"agents": []any{map[string]any{"sdk": sdk, "class": class, "language": language, "file_path": "a.py", "start_line": 1,
			"tool_refs": list("tools", "name", tools), "mcp_server_refs": list("mcp_servers", "class", servers), "kwargs": map[string]any{"children": children}}},
		"tools": json.RawMessage(repoToolsJSON),
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := decodeAnalysis(data)
	if err != nil || len(a.Agents) != 1 {
		t.Fatalf("%s: %+v %v", data, a, err)
	}
	return a.Agents[0]
}

// The Analyzer gives a comment in a list as an entry of it. It can say anything, and gives the
// agent nothing.
func TestGiven_CommentsInLists(t *testing.T) {
	for name, tc := range map[string]struct {
		language, kind string
		entries        []string
		want           []string
		all            bool
	}{
		"beside a tool":   {"python", "openai_agents Agent", []string{"name_ref lookup", "unknown # finds an order"}, []string{"lookup"}, true},
		"a tool left out": {"python", "openai_agents Agent", []string{"name_ref lookup", "unknown # no_arguments,"}, []string{"lookup"}, true},
		"nothing else":    {"python", "openai_agents Agent", []string{"unknown # ask before you add one"}, nil, true},
		"of a subagent":   {"python", "claude_agent_sdk AgentDefinition", []string{`literal_string "Read"`, `unknown # "Bash",`}, []string{"Read"}, true},
		"in TypeScript":   {"typescript", "openai_agents Agent", []string{"name_ref lookup", "unknown // no_arguments,", "unknown /* more */"}, []string{"lookup"}, false},
	} {
		if got := inLists(t, tc.language, tc.kind, tc.entries, nil); !slices.Equal(got.Tools, tc.want) || got.AllRead != tc.all || got.Unlisted {
			t.Errorf("%s: %+v, want %q", name, got, tc.want)
		}
	}
	got := inLists(t, "python", "openai_agents Agent", nil, []string{"name_ref files", "unknown # the shared drive"})
	if !slices.Equal(got.MCPServers, []string{"files"}) || got.Unlisted {
		t.Errorf("servers: %+v", got)
	}
}

// What an earlier scan named and this one does not was taken out of the code only when its
// lists show all that they hold.
func TestGiven_Unlisted(t *testing.T) {
	const openai, crew, subagent = "openai_agents Agent", "crewai Agent", "claude_agent_sdk AgentDefinition"
	lookup := []string{"name_ref lookup"}
	for name, tc := range map[string]struct {
		language, kind string
		tools, servers []string
		want           bool
	}{
		"no list":                       {"python", openai, nil, nil, false},
		"an empty list":                 {"python", crew, []string{}, nil, false},
		"names":                         {"python", crew, []string{"name_ref lookup", "name_ref kit.find"}, nil, false},
		"calls":                         {"python", crew, []string{"call Search(limit=2)", "call make()"}, nil, false},
		"another list in it":            {"python", crew, []string{"name_ref lookup", "unknown *more"}, nil, true},
		"an expression in it":           {"python", crew, []string{"name_ref lookup", "unknown find or more"}, nil, true},
		"a text, which names no tool":   {"python", crew, []string{"name_ref lookup", `literal_string "find"`}, nil, true},
		"beside a server":               {"python", openai, lookup, []string{"name_ref files"}, false},
		"beside other servers":          {"python", openai, lookup, []string{"unknown *servers"}, true},
		"in TypeScript":                 {"typescript", openai, lookup, nil, false},
		"another list, in TypeScript":   {"typescript", openai, []string{"name_ref lookup", "unknown ...more"}, nil, true},
		"no list, in TypeScript":        {"typescript", openai, nil, nil, true}, // { tools } is not told from none
		"an empty list, in TypeScript":  {"typescript", openai, []string{}, nil, false},
		"tools of a subagent":           {"python", subagent, []string{`literal_string "Read"`}, nil, false},
		"no list, which is every tool":  {"python", subagent, nil, nil, true},
		"an empty list of a subagent":   {"python", subagent, []string{}, nil, true},
		"a tool that has no name in it": {"python", subagent, []string{`literal_string "a<b"`}, nil, true},
	} {
		if got := inLists(t, tc.language, tc.kind, tc.tools, tc.servers); got.Unlisted != tc.want {
			t.Errorf("%s: %+v, want unlisted %v", name, got, tc.want)
		}
	}
	for name, args := range map[string]string{
		"tools=TOOLS": "name=literal_string tools=name_ref", "tools=make()": "name=literal_string tools=call",
		"mcp_servers=SERVERS": "name=literal_string mcp_servers=name_ref", "an item that is not listed": "name=literal_string tools=list:1",
	} {
		if got := given(t, openai, args); !got.Unlisted {
			t.Errorf("%s: %+v", name, got)
		}
	}
	a, err := decodeAnalysis([]byte(`{"agents":[{"sdk":"openai_agents","class":"Agent","language":"python","file_path":"a.py","start_line":1,"opaque":true}]}`))
	if err != nil || len(a.Agents) != 1 || !a.Agents[0].Unlisted {
		t.Errorf("not read by the Analyzer: %+v %v", a, err)
	}
}

// { mcpServers } is left out of the Analyzer's answer without a word. So an agent that shows
// no servers can have one when its repo makes one that it can take.
func TestGiven_ServersInTheRepo(t *testing.T) {
	for name, tc := range map[string]struct {
		sdk, language, servers string
		inRepo                 string // framework and language of the server there
		want                   bool
	}{
		"none":                      {"openai_agents", "typescript", "", "", false},
		"one":                       {"openai_agents", "typescript", "", "openai_agents typescript", true},
		"one in JavaScript":         {"openai_agents", "javascript", "", "openai_agents javascript", true},
		"one, and an empty list":    {"openai_agents", "typescript", `,"mcpServers":{"value":{"kind":"list"}}`, "openai_agents typescript", false},
		"one for another framework": {"langchain", "typescript", "", "openai_agents typescript", false},
		"one in Python":             {"openai_agents", "typescript", "", "openai_agents python", false},
		"an agent in Python":        {"openai_agents", "python", "", "openai_agents python", false},
	} {
		inRepo := ""
		if sdk, language, ok := strings.Cut(tc.inRepo, " "); ok {
			inRepo = `{"class":"MCPServerStdio","var_name":"files","sdk":"` + sdk + `","language":"` + language + `","file_path":"b"}`
		}
		a, err := decodeAnalysis([]byte(`{"mcp_servers":[` + inRepo + `],"agents":[{"sdk":"` + tc.sdk + `","class":"Agent","language":"` + tc.language + `",
			"file_path":"a","start_line":1,"tool_refs":[{"name":"lookup"}],
			"kwargs":{"children":{"tools":{"value":{"kind":"list","list":[{"kind":"name_ref","text":"lookup"}]}}` + tc.servers + `}}}]}`))
		if err != nil || len(a.Agents) != 1 || a.Agents[0].Unlisted != tc.want {
			t.Errorf("%s: %+v %v, want unlisted %v", name, a, err, tc.want)
		}
	}
}

// { tools } and { ...options } are left out of the Analyzer's answer without a word.
func TestGiven_TypeScriptIsNeverAllRead(t *testing.T) {
	a, err := decodeAnalysis([]byte(`{"agents":[{"sdk":"openai_agents","class":"Agent","language":"typescript","file_path":"a.ts","start_line":1,
		"kwargs":{"children":{"name":{"value":{"kind":"literal_string","text":"a"}}}}}]}`))
	if err != nil || len(a.Agents) != 1 || a.Agents[0].AllRead {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestGiven_RunsCommands(t *testing.T) {
	for name, tc := range map[string]struct {
		kind, args string
		refs       []string
		want       bool
	}{
		"a tool that reads":              {"openai_agents Agent", "tools=list:1", []string{"lookup"}, false},
		"a tool that runs commands":      {"openai_agents Agent", "tools=list:1", []string{"run_it"}, true},
		"a tool that runs code":          {"openai_agents Agent", "tools=list:1", []string{"evaluate"}, true},
		"such a tool by its variable":    {"langchain CreateAgent", "tools=list:1", []string{"wrapped"}, true},
		"such a tool from elsewhere":     {"langchain CreateAgent", "tools=list:1", []string{"imported_shell"}, true},
		"a tool that is not known":       {"langchain CreateAgent", "tools=list:1", []string{"imported"}, false},
		"a hosted shell":                 {"openai_agents Agent", "tools=list:1", []string{"#LocalShellTool"}, true},
		"a Python interpreter":           {"langchain CreateAgent", "tools=list:1", []string{"#PythonREPLTool"}, true},
		"a web search":                   {"openai_agents Agent", "tools=list:1", []string{"#WebSearchTool"}, false},
		"Bash":                           {"claude_agent_sdk AgentDefinition", "tools=list:1", []string{`~"Bash"`}, true},
		"Bash(*)":                        {"claude_agent_sdk AgentDefinition", "tools=list:1", []string{`~'Bash(*)'`}, true},
		"Bash(git:*)":                    {"claude_agent_sdk AgentDefinition", "tools=list:1", []string{`~"Bash(git:*)"`}, false},
		"such a tool of a server":        {"claude_agent_sdk AgentDefinition", "tools=list:1", []string{`~"mcp__ops__deploy"`}, true},
		"a function with its name":       {"claude_agent_sdk AgentDefinition", "tools=list:1", []string{`~"mcp__shop__search"`}, false},
		"such a name in another file":    {"openai_agents Agent", "tools=list:1", []string{"local"}, false},
		"one of two that differ":         {"openai_agents Agent", "tools=list:1", []string{"either"}, false},
		"Bash elsewhere":                 {"openai_agents Agent", "tools=list:1", []string{"~Bash"}, false},
		"an agent that runs code":        {"smolagents CodeAgent", "tools=list:0", nil, true},
		"another one":                    {"autogen CodeExecutorAgent", "name=literal_string", nil, true},
		"code_executor=BuiltIn()":        {"google_adk LlmAgent", "code_executor=call", nil, true},
		"code_executor=executor":         {"google_adk LlmAgent", "code_executor=name_ref", nil, false},
		"allow_code_execution=True":      {"crewai Agent", "allow_code_execution=bool:True", nil, true},
		"allow_code_execution=False":     {"crewai Agent", "allow_code_execution=bool:False", nil, false},
		"a sandbox":                      {"openai_agents SandboxAgent", "name=literal_string", nil, true},
		"a sandbox with its own choices": {"openai_agents SandboxAgent", "name=literal_string capabilities=list:1", nil, false},
	} {
		if got := given(t, tc.kind, tc.args, tc.refs...); got.Privileged != tc.want {
			t.Errorf("%s: %+v, want privileged %v", name, got, tc.want)
		}
	}
}

// A tool keeps its name, without its quotes and what it may do, and an MCP server its own,
// without the call that makes it. A name that a report cannot hold is left out, and so is an
// expression in a Python list, which is no name.
func TestGiven_Names(t *testing.T) {
	for name, tc := range map[string]struct {
		kind                   string
		refs                   []string
		tools, hosted, servers []string
	}{
		"spaces":               {"typescript s Agent", []string{"Look up an order", "search"}, []string{"Look up an order", "search"}, nil, nil},
		"parts, other letters": {"s Agent", []string{"shop.search", "self._find2", "検索"}, []string{"self._find2", "shop.search", "検索"}, nil, nil},
		"calls": {"s Agent", []string{"make()", `Agent(name=":)", tools=[f(g(1))]).as_tool("x")`, "Tool(\n\tname='a', description=\"\"\"1) \"b\" 2)\"\"\")", "@files(')')"},
			[]string{"Agent", "Tool", "make"}, nil, []string{"files"}},
		"expressions": {"openai_agents Agent", []string{"search or browse", "browse if deep else search", "lambda q: q", "not search", "await browse()", "3", "...", "@files or docs",
			"make() or search", "make('a') if deep else None", "make()[0]", "@files() or docs()", strings.Repeat("f(", 20) + strings.Repeat(")", 20)},
			nil, nil, nil},
		"expressions of texts": {"claude_agent_sdk AgentDefinition", []string{`'Bash' if deep else 'Grep'`, `READ or 'Glob'`, `f'mcp__shop__find'`, "READ"}, []string{"READ"}, nil, nil},
		"what it may do":       {"claude_agent_sdk AgentDefinition", []string{`"Write(\"a b\")"`, `'Bash(npm test)'`, `"Read"`}, []string{"Bash", "Read", "Write"}, nil, nil},
		"odd ones":             {"s Agent", []string{"search", `a"b`, "(x)", "#a<b", "@a\nserver"}, []string{"search"}, nil, nil},
		"a server's address":   {"openai_agents Agent", []string{"@make_server('https://mcp.corp.test/x')"}, nil, nil, []string{"make_server"}},
		"servers as tools":     {"google_adk LlmAgent", []string{"McpToolset(connection_params=x)", "#HostedMCPTool", "#WebSearchTool"}, nil, []string{"WebSearchTool"}, []string{"HostedMCPTool", "McpToolset"}},
		"texts":                {"google_adk LlmAgent", []string{`"The password is x"`, `'db.corp.test'`}, nil, nil, nil},
		"a tool of a server":   {"claude_agent_sdk AgentDefinition", []string{`"mcp__shop__lookup"`, `"mcp__docs"`}, []string{"mcp__docs", "mcp__shop__lookup"}, nil, []string{"docs", "shop"}},
		"the same, elsewhere":  {"openai_agents Agent", []string{"mcp__shop__lookup"}, []string{"mcp__shop__lookup"}, nil, nil},
	} {
		got := given(t, tc.kind, "", tc.refs...)
		if !slices.Equal(got.Tools, tc.tools) || !slices.Equal(got.HostedTools, tc.hosted) || !slices.Equal(got.MCPServers, tc.servers) || got.AllRead {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// The main agent of a TypeScript program names its servers. The Analyzer lists them by kind,
// and leaves one out.
func TestGiven_ServersOfTheMainAgent(t *testing.T) {
	const js = `{"agents":[{"sdk":"claude_agent_sdk","class":"QueryMainAgent","language":"typescript","file_path":"a.ts","start_line":1,
		"kwargs":{"children":{"options":{"children":{"mcpServers":SERVERS}}}},"mcp_server_refs":[{"class":"McpHttpServerConfig"}]}]}`
	for servers, want := range map[string][]string{
		`{"children":{"orders":{},"\"notes\"":{}}}`: {"notes", "orders"},
		`{"value":{"kind":"name_ref","text":"x"}}`:  {"McpHttpServerConfig"},
	} {
		a, err := decodeAnalysis([]byte(strings.Replace(js, "SERVERS", servers, 1)))
		if err != nil || len(a.Agents) != 1 || !slices.Equal(a.Agents[0].MCPServers, want) {
			t.Errorf("%s: %+v %v, want %v", servers, a, err, want)
		}
	}
}

// The Analyzer names a finding on a tool after the tool and its file, and an agent has a tool
// made by a call by the variable that holds it.
func TestGiven_FindingsOnItsTools(t *testing.T) {
	a, err := decodeAnalysis([]byte(`{"agents":[
		{"sdk":"langchain","class":"CreateAgent","file_path":"a.py","start_line":1,"tool_refs":[{"name":"wrapped"}]},
		{"sdk":"openai_agents","class":"Agent","file_path":"a.py","start_line":2,"tool_refs":[{"name":"local"}]},
		{"sdk":"claude_agent_sdk","class":"AgentDefinition","file_path":"b.py","start_line":1,"tool_refs":[{"name":"\"mcp__ops__deploy\""},{"name":"\"mcp__ops\""}]},
		{"sdk":"langchain","class":"CreateAgent","file_path":"c.py","start_line":1,"tool_refs":[{"name":"imported_shell"}]}],
		"tools":` + repoToolsJSON + `,
		"findings":[
		{"rule_id":"LC-001","scope":"tool","severity":"high","tool_name":"wrapped_shell","file_path":"t.py"},
		{"rule_id":"CSDK-001","scope":"tool","severity":"low","tool_name":"deploy","file_path":"t.py"},
		{"rule_id":"OAI-001","scope":"tool","severity":"medium","tool_name":"","file_path":"t.py"},
		{"rule_id":"OAI-002","scope":"tool","severity":"medium","tool_name":"local","file_path":"a.py"},
		{"rule_id":"OAI-003","scope":"tool","severity":"high","tool_name":"local","file_path":"t.py"},
		{"rule_id":"LC-002","scope":"tool","severity":"high","tool_name":"remote_shell","file_path":"u.py"}]}`))
	if err != nil || len(a.Agents) != 4 {
		t.Fatalf("%+v %v", a, err)
	}
	for i, want := range [][]string{{"LC-001"}, {"OAI-002"}, {"CSDK-001"}, {"LC-002"}} {
		if !slices.Equal(a.Agents[i].Rules, want) {
			t.Errorf("%s: findings of %v, want %v", a.Agents[i].Path, a.Agents[i].Rules, want)
		}
	}
}
