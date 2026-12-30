// Package n8n is the connector for n8n: it reads an n8n instance's workflows
// through its public API and reports each AI agent in them, with the tools it
// can call and the systems those reach. It reads n8n 3's standalone agents too.
//
// An n8n agent is a node in a workflow: an AI Agent (or an agent used as another
// agent's tool, or an OpenAI Assistant) with a chat model attached. Its tools are the
// nodes attached to it as ai_tool, by the names the model sees. A published workflow
// runs its published version, so that is the one read; a workflow never published is
// read as its draft. An agent is platform:n8n:<instance>/<workflow id>/<node id>.
//
// A standalone agent comes from the Agents API, in the version it runs (published,
// else the draft), and is platform:n8n:<instance>/agents/<agent id>.
package n8n

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID names this connector.
const ID = "n8n"

// The gaps this connector names, when a pass meets them.
const (
	// GapSubWorkflows: an agent calls another workflow as a tool, and what that
	// workflow reaches is not followed.
	GapSubWorkflows = "sub-workflow-tools"
	// GapExpressionURLs: an HTTP or MCP tool's address is an expression, or not one
	// a host can be read from, so it is known only when the workflow runs.
	GapExpressionURLs = "expression-urls"
	// GapPublishedVersionUnread: a workflow is published, but the listing did not
	// carry its published version, so its draft was read, which may differ.
	GapPublishedVersionUnread = "published-version-unread"
	// GapWorkflows: the listing stopped before its end.
	GapWorkflows = "workflows"
	// GapAgents: the Agents API listing, or an agent's version, could not be read in
	// full.
	GapAgents = "agents"
	// GapExpressionAgents: a message-an-agent node names its agent, or holds its
	// inline agent, as an expression, so which agent it is is known only when the
	// workflow runs.
	GapExpressionAgents = "expression-agents"
)

const (
	layer      = 3
	agentType  = "builder_agent"
	confidence = 100
	source     = "platform:" + ID
	api        = "n8n"
	// pageSize keeps a page well inside the body limit: a published workflow comes
	// with its draft and its published version, each with every node's parameters.
	pageSize = 25
	maxPages = 4000
	// maxWalk bounds how far behind a tool the walk goes for what backs it: a vector
	// store tool, its store, the store's embeddings.
	maxWalk = 3

	langchain = "@n8n/n8n-nodes-langchain."

	// messageAgent and messageAgentTool are the nodes that message an n8n agent, one
	// that is referenced or one defined inline.
	messageAgent     = "n8n-nodes-base.messageAnAgent"
	messageAgentTool = "n8n-nodes-base.messageAnAgentTool"
)

// agentNodes are the node types that are an agent. An agent, an agent used as a
// tool and a Databricks AI Agent take a chat model through ai_languageModel; an
// OpenAI Assistant brings its own.
var agentNodes = map[string]bool{
	langchain + "agent":             true,
	langchain + "agentTool":         true,
	langchain + "openAiAssistant":   true,
	langchain + "databricksAiAgent": true,
}

// Connector is the n8n connector.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "n8n",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryBuilder,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-18", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings:        []connector.Field{{Name: "url", Required: true, Check: platform.CheckURL}},
			Credentials:     []connector.CredentialForm{{Name: "api_key", Fields: []connector.Field{{Name: "api_key", Required: true}}}},
			AddressSettings: []string{"url"},
			Requirements:    []string{"An n8n instance with its public API enabled"},
			Permissions:     []string{"An API key with workflow:list, workflow:read, agent:list and agent:read, an owner's or an admin's so every project's workflows and agents are read"},
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeProcess, Name: "n8n"},
			{Kind: connector.ProbeFile, Name: "~/.n8n"},
		},
	}
}

// Detect reads nothing: the probes and the TRUSTABL_N8N_* variables are the
// detect package's.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

type node struct {
	ID          string                     `json:"id"`
	Name        string                     `json:"name"`
	Type        string                     `json:"type"`
	Disabled    bool                       `json:"disabled"`
	Parameters  map[string]json.RawMessage `json:"parameters"`
	Credentials map[string]json.RawMessage `json:"credentials"`
}

// connections are keyed by the source node's name, then the connection's type, then
// the source's output; each holds the nodes it leads to.
type connections map[string]map[string][][]struct {
	Node string `json:"node"`
}

type definition struct {
	Nodes       []node      `json:"nodes"`
	Connections connections `json:"connections"`
}

type workflow struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	IsArchived      bool        `json:"isArchived"`
	ActiveVersionID string      `json:"activeVersionId"`
	ActiveVersion   *definition `json:"activeVersion"`
	definition
}

type page struct {
	Data       []workflow `json:"data"`
	NextCursor string     `json:"nextCursor"`
}

// Sync reads the instance once, a page at a time: only each page's agents are
// kept, never the workflows.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	key := in.Credential["api_key"]
	if key == "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "the api_key credential is not set")
	}
	base, err := in.Client.BaseURL(in.Settings["url"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the url setting is not usable: %v", err)
	}
	instance := platform.Instance(base)

	out := &connector.Output{}
	gaps := map[string]bool{}
	leftOut := 0
	each := func(wf workflow) {
		out.Read++
		if wf.IsArchived || wf.ID == "" {
			return
		}
		def := wf.definition
		if wf.ActiveVersionID != "" {
			if wf.ActiveVersion != nil {
				def = *wf.ActiveVersion
			} else {
				gaps[GapPublishedVersionUnread] = true
			}
		}
		agents := agentsOf(def, gaps)
		for _, a := range agents {
			name := schema.NameOr(a.node.ID, wf.Name, a.node.Name)
			if len(agents) > 1 {
				name = schema.NameOr(a.node.ID, wf.Name+" / "+a.node.Name, a.node.Name)
			}
			o, dropped := observe(instance, wf.ID+"/"+a.node.ID, name, a, in)
			out.Observations = append(out.Observations, o)
			leftOut += dropped
		}
	}

	complete, err := workflows(ctx, in.Client, base, key, each)
	if err != nil {
		if out.Read == 0 {
			return nil, err
		}
		out.AddGap(GapWorkflows, platform.GapReason(err))
	} else if !complete {
		out.AddGap(GapWorkflows, connector.CodeLimitReached)
	} else {
		out.Read++
	}

	eachAgent := func(la listedAgent, v *agentVersion) {
		out.Read++
		if v == nil || la.ID == "" {
			return
		}
		customNames := make(map[string]string, len(v.Tools))
		for id, t := range v.Tools {
			customNames[id] = t.Descriptor.Name
		}
		var a agent
		if !a.fromConfig(v.Config, customNames, gaps) {
			return
		}
		if la.AvailableInMCP {
			a.channels = append(a.channels, "mcp")
		}
		o, dropped := observe(instance, "agents/"+la.ID, schema.NameOr(la.ID, la.Name), a, in)
		out.Observations = append(out.Observations, o)
		leftOut += dropped
	}
	complete, err = standalone(ctx, in.Client, base, key, eachAgent)
	switch {
	case errors.Is(err, errNoAgentsAPI):
	case err != nil:
		out.AddGap(GapAgents, platform.GapReason(err))
	case !complete:
		out.AddGap(GapAgents, connector.CodeLimitReached)
	default:
		out.Read++
	}
	for _, g := range []string{GapSubWorkflows, GapExpressionURLs, GapExpressionAgents, GapPublishedVersionUnread} {
		if gaps[g] {
			out.AddGap(g, connector.CodeNotVisible)
		}
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	return out, nil
}

// workflows hands each of the instance's workflows to each, a page at a time, without
// their pinned data. It reports whether the listing was read to its end. A page that
// counts is one whose workflows were handed over, so a later failure keeps them.
func workflows(ctx context.Context, client *connector.Client, base *url.URL, key string, each func(workflow)) (bool, error) {
	cursor := ""
	used := map[string]bool{}
	for range maxPages {
		u := *base
		u.Path = base.Path + "/api/v1/workflows"
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "excludePinnedData": {"true"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		u.RawQuery = q.Encode()
		var p page
		_, err := client.GetJSON(ctx, connector.Request{
			URL:      u.String(),
			Template: "/api/v1/workflows",
			API:      api,
			Header:   http.Header{"X-N8N-API-KEY": {key}},
		}, &p)
		if err != nil {
			return false, err
		}
		for _, wf := range p.Data {
			each(wf)
		}
		if p.NextCursor == "" {
			return true, nil
		}
		// A cursor already used would page forever: the listing is cut short.
		if used[p.NextCursor] {
			return false, nil
		}
		used[p.NextCursor] = true
		cursor = p.NextCursor
	}
	return false, nil
}

// agent is one agent node with what is attached to it.
type agent struct {
	node                                   node
	tools, connectors, knowledge, channels []string
}

// agentsOf finds a workflow's agents, marking the gaps it meets.
func agentsOf(def definition, gaps map[string]bool) []agent {
	byName := make(map[string]node, len(def.Nodes))
	for _, n := range def.Nodes {
		byName[n.Name] = n
	}
	// attached[target][kind] lists the nodes attached to target through kind.
	attached := map[string]map[string][]node{}
	for source, kinds := range def.Connections {
		src, ok := byName[source]
		if !ok || src.Disabled {
			continue
		}
		for kind, outputs := range kinds {
			for _, targets := range outputs {
				for _, t := range targets {
					if attached[t.Node] == nil {
						attached[t.Node] = map[string][]node{}
					}
					attached[t.Node][kind] = append(attached[t.Node][kind], src)
				}
			}
		}
	}
	var out []agent
	for _, n := range def.Nodes {
		if n.Disabled || n.ID == "" {
			continue
		}
		if n.Type == messageAgent || n.Type == messageAgentTool {
			if a, ok := inlineAgent(n, gaps); ok {
				out = append(out, a)
			}
			continue
		}
		if !agentNodes[n.Type] {
			continue
		}
		in := attached[n.Name]
		// An agent with no chat model cannot run; an OpenAI Assistant brings its own.
		if n.Type != langchain+"openAiAssistant" && len(in["ai_languageModel"]) == 0 {
			continue
		}
		a := agent{node: n}
		a.connectors = append(a.connectors, credentialsOf(n)...)
		if n.Type == langchain+"openAiAssistant" {
			a.connectors = append(a.connectors, "model:openai")
		}
		for kind, nodes := range in {
			if !strings.HasPrefix(kind, "ai_") {
				continue
			}
			for _, sub := range nodes {
				a.connectors = append(a.connectors, credentialsOf(sub)...)
				if kind == "ai_languageModel" {
					if p := chatModelProvider(sub.Type); p != "" {
						a.connectors = append(a.connectors, "model:"+p)
					}
				}
				if kind == "ai_tool" {
					a.tools = append(a.tools, sub.Name)
					a.reach(sub, gaps)
					// What backs a tool is attached to it in turn: a vector store
					// tool's store and the store's embeddings. Another agent used as
					// a tool is an agent of its own, reported with what it reaches.
					if !agentNodes[sub.Type] {
						a.behind(sub, attached, maxWalk)
					}
				}
			}
		}
		out = append(out, a)
	}
	return out
}

// inlineAgent is the agent a Message an Agent node defines in itself, read as a
// config. It is not one when the node references an agent, when the definition is
// broken, or when its config has no model. An expression names no agent, and the
// gap says so: text that starts with = is one, and so is text that is not JSON
// but holds {{ }}.
func inlineAgent(n node, gaps map[string]bool) (agent, bool) {
	var source string
	if json.Unmarshal(n.Parameters["agentSource"], &source) != nil || source != "inline" {
		return agent{}, false
	}
	raw := n.Parameters["inlineAgent"]
	var text string
	quoted := json.Unmarshal(raw, &text) == nil
	if quoted {
		if strings.HasPrefix(text, "=") {
			gaps[GapExpressionAgents] = true
			return agent{}, false
		}
		raw = json.RawMessage(text)
	}
	var def struct {
		Config agentConfig `json:"config"`
	}
	if json.Unmarshal(raw, &def) != nil {
		if quoted && strings.Contains(text, "{{") {
			gaps[GapExpressionAgents] = true
		}
		return agent{}, false
	}
	a := agent{node: n}
	if !a.fromConfig(def.Config, nil, gaps) {
		return agent{}, false
	}
	return a, true
}

// behind adds what is attached to n through ai_ connections, and to those, up to depth
// steps away: their credentials, and a vector store as a knowledge source.
func (a *agent) behind(n node, attached map[string]map[string][]node, depth int) {
	if depth == 0 {
		return
	}
	for kind, nodes := range attached[n.Name] {
		if !strings.HasPrefix(kind, "ai_") {
			continue
		}
		for _, sub := range nodes {
			a.connectors = append(a.connectors, credentialsOf(sub)...)
			if strings.HasPrefix(sub.Type, langchain+"vectorStore") {
				a.knowledge = append(a.knowledge, "vector-store")
			}
			a.behind(sub, attached, depth-1)
		}
	}
}

// credentialsOf names the kinds of credential a node uses, never which one.
func credentialsOf(n node) []string {
	var out []string
	for kind := range n.Credentials {
		out = append(out, "credential:"+kind)
	}
	return out
}

// reach adds what a tool reaches: the host of an HTTP or MCP tool, a vector store as
// a knowledge source, and the gap of a tool that runs another workflow.
func (a *agent) reach(tool node, gaps map[string]bool) {
	t := tool.Type
	switch {
	case t == langchain+"toolHttpRequest" || t == "n8n-nodes-base.httpRequestTool":
		a.address("http", tool, gaps, "url")
	case t == langchain+"mcpClientTool":
		a.address("mcp", tool, gaps, "endpointUrl", "sseEndpoint")
	case t == messageAgentTool:
		a.linkAgent(tool, gaps)
	case t == langchain+"toolWorkflow" || t == "n8n-nodes-base.executeWorkflowTool":
		gaps[GapSubWorkflows] = true
	case t == langchain+"toolVectorStore" || strings.HasPrefix(t, langchain+"vectorStore"):
		a.knowledge = append(a.knowledge, "vector-store")
	}
}

// linkAgent adds the standalone agent a message-an-agent tool calls, by its id. An
// inline agent is an agent of its own and adds nothing here.
func (a *agent) linkAgent(tool node, gaps map[string]bool) {
	var source string
	if raw, ok := tool.Parameters["agentSource"]; ok && json.Unmarshal(raw, &source) != nil {
		return
	}
	if source != "" && source != "referenced" {
		return
	}
	raw := tool.Parameters["agentId"]
	var id string
	var locator struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(raw, &id) != nil {
		if json.Unmarshal(raw, &locator) != nil {
			return
		}
		id = locator.Value
	}
	switch {
	case id == "":
	case strings.HasPrefix(id, "=") || strings.Contains(id, "{{"):
		gaps[GapExpressionAgents] = true
	default:
		a.connectors = append(a.connectors, "n8n-agent:"+id)
	}
}

// address adds the host of the first of a tool's URL parameters that is set.
func (a *agent) address(kind string, tool node, gaps map[string]bool, params ...string) {
	for _, p := range params {
		var raw string
		if json.Unmarshal(tool.Parameters[p], &raw) != nil || raw == "" {
			continue
		}
		a.addHost(kind, raw, gaps)
		return
	}
}

// addHost adds the host of an address: a host only, never a path or a query. An
// expression, a placeholder or an address with no host is known only when the
// agent runs, and the gap says so. An empty address adds nothing.
func (a *agent) addHost(kind, raw string, gaps map[string]bool) {
	if raw == "" {
		return
	}
	u, err := url.Parse(raw)
	if strings.HasPrefix(raw, "=") || strings.ContainsAny(raw, "{}") || err != nil || u.Hostname() == "" {
		gaps[GapExpressionURLs] = true
		return
	}
	a.connectors = append(a.connectors, kind+":"+strings.ToLower(u.Hostname()))
}

// observe is the agent of an id as the schema's object, and how many values it left
// out.
func observe(instance, id, name string, a agent, in connector.Input) (schema.Observation, int) {
	evidence := schema.Evidence{"kind": "platform_record", "platform": ID, "agent_id": id, "environment": instance}
	dropped := 0
	for field, values := range map[string][]string{"tools": a.tools, "connectors": a.connectors, "knowledge": a.knowledge, "channels": a.channels} {
		kept, left := schema.KeepEvidenceValues("platform_record", field, values)
		dropped += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	fingerprint := "platform:" + ID + ":" + instance + "/" + id
	var keys []string
	if _, ok := schema.ParseKey(fingerprint); ok {
		keys = []string{fingerprint}
	} else {
		dropped++
	}
	return schema.Observation{
		Kind:        schema.KindAgent,
		Source:      source,
		ObservedAt:  in.Now.UTC().Format("2006-01-02T15:04:05Z"),
		Layer:       layer,
		AgentType:   agentType,
		Name:        name,
		Fingerprint: fingerprint,
		Confidence:  confidence,
		Evidence:    evidence,
		Role:        string(connector.RoleFound),
		Keys:        keys,
	}, dropped
}
