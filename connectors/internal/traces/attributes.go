package traces

import (
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/schema"
)

// The attributes that are read. Together with the resource's below they are the
// whole allowlist: any other attribute is dropped while its batch is parsed,
// before its value is looked at. Every one holds a name or an id. A name that
// can hold what a person or a model wrote does not belong here.
const (
	// The GenAI semantic conventions.
	genOperation     = "gen_ai.operation.name"
	genProvider      = "gen_ai.provider.name"
	genSystem        = "gen_ai.system" // the provider's name in older versions
	genAgentName     = "gen_ai.agent.name"
	genAgentID       = "gen_ai.agent.id"
	genToolName      = "gen_ai.tool.name"
	genDataSource    = "gen_ai.data_source.id"
	genRequestModel  = "gen_ai.request.model"
	genResponseModel = "gen_ai.response.model"
	knowledgeBase    = "aws.bedrock.knowledge_base.id"

	// The MCP semantic conventions. They have no attribute for a server's name.
	mcpMethod     = "mcp.method.name"
	serverAddress = "server.address"
	serverPort    = "server.port"

	// Some give an MCP server's name an attribute of their own: Microsoft Agent
	// Framework, Google ADK, Claude Code, GitHub Copilot in VS Code and OpenClaw.
	microsoftServer = "microsoft.tool.server.name"
	googleServer    = "gcp.mcp.server.destination.id"
	claudeServer    = "anthropic.mcp.server.name"
	copilotServer   = "github.copilot.tool.parameters.mcp_server_name"
	clawServer      = "openclaw.mcp.server"

	// OpenInference.
	oiKind         = "openinference.span.kind"
	oiAgentName    = "agent.name"
	oiNodeName     = "graph.node.name"
	oiNodeID       = "graph.node.id"
	oiNodeParent   = "graph.node.parent_id"
	oiToolName     = "tool.name"
	oiModel        = "llm.model_name"
	oiRequestModel = "llm.request.model_name"
	oiEmbedding    = "embedding.model_name"
	oiReranker     = "reranker.model_name"
	oiProvider     = "llm.provider"

	// OpenLLMetry.
	tlKind     = "traceloop.span.kind"
	tlEntity   = "traceloop.entity.name"
	tlWorkflow = "traceloop.workflow.name"

	// The Vercel AI SDK.
	aiOperation = "ai.operationId"
	aiFunction  = "ai.telemetry.functionId"
	aiModel     = "ai.model.id"
	aiTool      = "ai.toolCall.name"
)

// The attributes that hold the session of a coding agent. The ids only tell its
// sessions apart, and are hashed at once. The first can be on the resource.
const (
	sessionID       = "session.id"
	genConversation = "gen_ai.conversation.id"
)

// The values that make a span an agent's run, one for each family that has one.
const (
	genInvokeAgent = "invoke_agent" // of genOperation
	oiAgent        = "AGENT"        // of oiKind
	tlAgent        = "agent"        // of tlKind
)

// The attributes read from a resource: which service sent the spans, and where
// it runs.
const (
	resService      = "service.name"
	resNamespace    = "service.namespace"
	resEnvironment  = "deployment.environment.name"
	resEnvironment0 = "deployment.environment" // its name in older versions
	resMainAgent    = "gen_ai.main_agent.name"
	resCluster      = "k8s.cluster.name"
	resK8sNamespace = "k8s.namespace.name"
	resContainer    = "k8s.container.name"
	resPod          = "k8s.pod.name"
	resImages       = "container.image.repo_digests"
	resRepo         = "vcs.repository.url.full"
	resCloudID      = "cloud.resource_id"
)

// families are the span attributes by the instrumentation that writes them. A
// span with one of them is recognized: it is an agent's run, or a call to a
// model, a tool, an MCP server or a data source.
var families = []struct {
	name  string
	attrs []string
}{
	{"GenAI semantic conventions", []string{genOperation, genProvider, genSystem, genAgentName, genAgentID,
		genToolName, genDataSource, genRequestModel, genResponseModel, knowledgeBase}},
	{"MCP semantic conventions", []string{mcpMethod}},
	{"names of MCP servers", []string{microsoftServer, googleServer, claudeServer, copilotServer, clawServer}},
	{"OpenInference", []string{oiKind, oiModel, oiRequestModel, oiEmbedding, oiReranker, oiProvider}},
	{"OpenLLMetry", []string{tlKind, tlEntity, tlWorkflow}},
	{"Vercel AI SDK", []string{aiOperation, aiFunction, aiModel, aiTool}},
}

// alongside are span attributes read only next to one of the families': other
// kinds of span use the same names for other things.
var alongside = []string{serverAddress, serverPort, oiAgentName, oiNodeName, oiNodeID, oiNodeParent, oiToolName}

// Sign is an attribute that names an agent, or that says a span is an agent's run. A
// store that can look for spans by their attributes is asked for these.
type Sign struct {
	// Attribute is on the resource when Resource is true, else on the span.
	Attribute string
	Resource  bool
	// Value is the value that is the sign. When it is empty, every value is, and it
	// is the agent's name.
	Value string
	// Names are the attributes that can hold the agent's name next to Value.
	Names []string
}

// Signs are all of them: a trace that has none names no agent.
var Signs = []Sign{
	{Attribute: genAgentName},
	{Attribute: resMainAgent, Resource: true},
	{Attribute: aiFunction},
	{Attribute: genOperation, Value: genInvokeAgent},
	{Attribute: oiKind, Value: oiAgent, Names: []string{oiAgentName, oiNodeName, oiNodeID}},
	{Attribute: tlKind, Value: tlAgent, Names: []string{tlEntity}},
}

// workloadKinds are the Kubernetes workloads a resource can name, each with the
// attribute that names it. A pod, a job and a replica set are not here: most of
// them are made by one of these under a new name each time, and an agent would
// look like a new one with every pod.
var workloadKinds = []struct{ kind, attr string }{
	{"deployment", "k8s.deployment.name"},
	{"statefulset", "k8s.statefulset.name"},
	{"daemonset", "k8s.daemonset.name"},
	{"cronjob", "k8s.cronjob.name"},
}

// inCluster are the attributes that each say by themselves that a program runs in a
// cluster. Its cluster and its node do not: a Collector can add its own to all that it
// passes on.
var inCluster = []string{resPod, resContainer}

// recognized and wanted are built from the lists above.
var (
	recognized = map[string]bool{}
	wanted     = map[string]bool{}
)

func init() {
	for _, w := range workloadKinds {
		inCluster = append(inCluster, w.attr)
	}
	for _, f := range families {
		for _, a := range f.attrs {
			recognized[a], wanted[a] = true, true
		}
	}
	for _, a := range append(alongside, sessionID, genConversation) {
		wanted[a] = true
	}
	for _, a := range ResourceAttributes() {
		wanted[a] = true
	}
}

// ResourceAttributes are the attributes that say which program a resource is and where
// it runs.
func ResourceAttributes() []string {
	return append([]string{resService, resNamespace, resEnvironment, resEnvironment0, resMainAgent,
		resCluster, resK8sNamespace, resImages, resRepo, resCloudID}, inCluster...)
}

// The kinds of thing an agent uses.
const (
	useTool = iota
	useServer
	useModel
	useData
	useKinds
)

// said is what one span says by itself. Most spans say one of a few things, so
// it is kept once and can be compared.
type said struct {
	// known is true when the span uses an attribute of one of the families.
	known bool
	// agent is the agent the span names, or empty.
	agent string
	// after is the agent that handed its work over to this one, as a name.
	after string
	// arn is the agent's ARN, when the span gives its id as one.
	arn string
	// run is true for an agent's run, named or not.
	run bool
	// called is true for a call to an agent, which can run elsewhere: a client's span of
	// its run, or one that names it and nothing it used.
	called bool
	// served is true for the span an MCP server wrote about a call it answered.
	served bool
	// uses names what the span used, by kind.
	uses [useKinds]string
}

// unusable stands in for a value that cannot be a name. No rule for a name takes
// it, so it is counted as left out and never shown.
const unusable = "\x00"

// noServer is what OpenClaw writes for an MCP server whose name it does not pass on.
const noServer = "_OTHER"

// OpenTelemetry's kinds of a span that answers a call, and of one that makes it.
const (
	kindServer = 2
	kindClient = 3
)

// mergedTools is what Google ADK writes as the tool of a span that covers
// several tool calls. Each call has a span of its own.
const mergedTools = "(merged tools)"

// madeUpID matches an id that is new for each run: long hexadecimal, or a UUID,
// with or without a word before it.
var madeUpID = regexp.MustCompile(`^(?:[A-Za-z]+[_-])?(?:[0-9A-Fa-f]{12,}|[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12})$`)

// CanName tells whether an agent can be called by this value of an attribute. The id of
// a node in OpenInference can be a name, or new for each run.
func CanName(attribute, value string) bool {
	return value != "" && (attribute != oiNodeID || !madeUpID.MatchString(value))
}

// read says what a span with these attributes says.
func read(a attributes, k kind) said {
	var s said
	for name := range a {
		if recognized[name] {
			s.known = true
			break
		}
	}
	if !s.known {
		return s
	}
	oi, tl := a.one(oiKind), a.one(tlKind)

	s.run = a.one(genOperation) == genInvokeAgent || oi == oiAgent || tl == tlAgent
	switch s.agent = a.one(genAgentName); {
	case s.agent != "":
	case oi == oiAgent:
		if s.agent = a.first(oiAgentName, oiNodeName); s.agent == "" {
			if id := a.one(oiNodeID); CanName(oiNodeID, id) {
				s.agent = id
			}
		}
	case tl == tlAgent:
		s.agent = a.one(tlEntity)
	default:
		s.agent = a.one(aiFunction)
	}
	if after := a.one(oiNodeParent); oi == oiAgent && after != s.agent {
		s.after = after
	}
	// Many frameworks make an agent's id up for each run, so an id counts only
	// as an ARN, which the provider keeps.
	if id := a.one(genAgentID); isARN(id) {
		s.arn = id
	}

	tool := a.first(genToolName, aiTool)
	if tool == "" && oi != "" {
		tool = a.one(oiToolName)
	}
	if tool == "" && tl == "tool" {
		tool = a.one(tlEntity)
	}
	if tool != mergedTools {
		s.uses[useTool] = tool
	}
	s.uses[useModel] = a.first(genRequestModel, genResponseModel, oiModel, oiRequestModel, oiEmbedding, oiReranker, aiModel)
	s.uses[useData] = a.first(genDataSource, knowledgeBase)
	s.served = k == kindServer && a.one(mcpMethod) != ""
	s.uses[useServer] = serverOf(a, s.served)
	// The span of a run can name the agent's model. That does not say who asks it.
	s.called = k == kindClient && (s.run || s.agent != "" && s.uses == [useKinds]string{})
	return s
}

// serverOf is the MCP server a span calls: its name when the span gives one, else
// its address, as a host with the port when that is not the usual one. A
// span may have the address of something else, such as the model's API, so the
// address counts only on a call that MCP's own attributes mark.
func serverOf(a attributes, served bool) string {
	if name := a.first(microsoftServer, googleServer, claudeServer, copilotServer, clawServer); name != "" && name != noServer {
		return name
	}
	host := strings.ToLower(strings.TrimSuffix(a.one(serverAddress), "."))
	if host == "" || served || a.one(mcpMethod) == "" {
		return ""
	}
	if !schema.KeepTouch("host", host) {
		return unusable
	}
	// Only a number is a port: whatever else is there is no part of a name.
	port, err := strconv.ParseUint(a.one(serverPort), 10, 16)
	if err != nil || port == 0 || port == 80 || port == 443 {
		return host
	}
	return net.JoinHostPort(host, strconv.FormatUint(port, 10))
}

func isARN(id string) bool {
	form, ok := schema.ParseKey(id)
	return ok && form == schema.KeyARN
}
