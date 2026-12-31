// Package agentcore reads an AWS account's Amazon Bedrock AgentCore control
// plane in the regions named, and reports each agent runtime and each gateway.
//
// A runtime is code the customer deployed, so it is a workload, or an MCP
// server when it serves MCP; which tools its code calls is in the code, which
// the control plane does not show. A gateway is a managed MCP server, whose
// targets are the tools it offers, with what each target reaches. Both are
// named by their ARN: platform:bedrock-agentcore:<ARN>, which holds the account
// and the region. The ARN is also a key, and so is the digest of a runtime's
// container image when its image is named by digest.
package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/awsread"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID is the connector's id and the platform its observations are named by.
const ID = "bedrock-agentcore"

// The gaps this connector names.
const (
	// GapRuntimeTools: which tools, models and gateways a runtime's code calls
	// is in the code; the control plane does not show it. Always named.
	GapRuntimeTools = "runtime-tools"
	// GapUnlistedRegions: only the regions named are read. Always named.
	GapUnlistedRegions = "unlisted-regions"
	// GapRuntimesUnreadable, GapGatewaysUnreadable and GapTargetsUnreadable:
	// AWS refused the identity that part of a region, so it is not reported.
	// A region that refuses both runtimes and gateways is not read at all.
	GapRuntimesUnreadable = "runtimes-unreadable"
	GapGatewaysUnreadable = "gateways-unreadable"
	GapTargetsUnreadable  = "gateway-targets-unreadable"
	// GapRegionsUnreadable: a region could not be read after another had been.
	GapRegionsUnreadable = "regions-unreadable"
	// GapUnrecognisedResources: a runtime, gateway or target whose id or ARN
	// is not of the shape AWS documents was left out rather than put in a URL.
	GapUnrecognisedResources = "unrecognised-resources"
	// GapGatewaysWithoutMCP: a gateway with nothing behind it that serves MCP,
	// such as one for model traffic, is no MCP server and no agent, so it is not
	// listed.
	GapGatewaysWithoutMCP = "gateways-without-mcp"
)

const (
	layer      = 3
	confidence = 100
	source     = "platform:" + ID
	pageSize   = 100
	maxPages   = 1000
)

var (
	regionShape    = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]{1,2}$`)
	runtimeIDShape = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,99}-[a-zA-Z0-9]{10}$`)
	gatewayIDShape = regexp.MustCompile(`^([0-9a-z][-]?){1,100}-[0-9a-z]{10}$`)
	targetIDShape  = regexp.MustCompile(`^[0-9a-zA-Z]{10}$`)
	arnShape       = regexp.MustCompile(`^arn:aws[a-z-]*:bedrock-agentcore:([a-z0-9-]+):([0-9]{12}):(runtime|gateway)/[A-Za-z0-9_-]+$`)
	digestShape    = regexp.MustCompile(`@(sha256:[0-9a-f]{64})$`)
)

// protocolMCP is how AWS writes that a runtime, a gateway or a passthrough
// target speaks MCP.
const protocolMCP = "MCP"

// awsConnectors are the built-in connectors that AWS runs itself. Every other
// one is the hosted MCP server of another company.
var awsConnectors = map[string]bool{
	"aws-marketplace": true, "bedrock-knowledge-bases": true, "states": true, "web-answer": true, "web-search": true,
}

// Connector is the AgentCore connector.
type Connector struct {
	// rolesOnly reads AWS with an IAM role only (awsread.RolesOnly).
	rolesOnly bool
}

// New returns the connector. Settings and the credential arrive with each pass.
func New() *Connector { return &Connector{} }

// NewRolesOnly returns the connector as the Docker image has it: it reads with
// the IAM role of its task, pod or instance, and takes no key and no profile.
func NewRolesOnly() *Connector { return &Connector{rolesOnly: true} }

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	info := connector.Info{
		ID:       ID,
		Name:     "Amazon Bedrock AgentCore",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryCloud,
		Mode:     connector.ModeSnapshot,
		Spec: connector.Spec{
			Settings:    awsread.Settings(),
			Credentials: awsread.CredentialForms(),
			Ambient:     awsread.Ambient,
			Requirements: []string{
				"An AWS account that runs Amazon Bedrock AgentCore",
			},
			Permissions: []string{
				"Read-only access to AgentCore: bedrock-agentcore:ListAgentRuntimes, GetAgentRuntime, ListGateways, GetGateway, ListGatewayTargets and GetGatewayTarget",
			},
		},
		Probes:   awsread.Probes(),
		Gaps:     []string{GapRuntimeTools, GapUnlistedRegions},
		SideGaps: []string{GapGatewaysWithoutMCP},
	}
	if c.rolesOnly {
		return awsread.RolesOnly(info)
	}
	return info
}

// Detect reads local signals only: the AWS variables, files and profile.
func (c *Connector) Detect(_ context.Context, env connector.Env) (connector.Availability, error) {
	if c.rolesOnly {
		return awsread.DetectRole(env), nil
	}
	return awsread.Detect(env), nil
}

type runtimeSummary struct {
	ARN    string `json:"agentRuntimeArn"`
	ID     string `json:"agentRuntimeId"`
	Name   string `json:"agentRuntimeName"`
	Status string `json:"status"`
}

type runtimeDetail struct {
	Protocol struct {
		ServerProtocol string `json:"serverProtocol"`
	} `json:"protocolConfiguration"`
	Artifact struct {
		Container struct {
			URI string `json:"containerUri"`
		} `json:"containerConfiguration"`
	} `json:"agentRuntimeArtifact"`
}

type gatewaySummary struct {
	ID     string `json:"gatewayId"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type gatewayDetail struct {
	ARN string `json:"gatewayArn"`
	// Protocol is MCP for a gateway that takes MCP targets only. Without it, the
	// targets say what the gateway serves.
	Protocol string `json:"protocolType"`
}

type targetSummary struct {
	ID         string `json:"targetId"`
	Name       string `json:"name"`
	TargetType string `json:"targetType"`
}

type targetDetail struct {
	Configuration struct {
		// MCP is a target whose tools the gateway offers as its own.
		MCP *struct {
			MCPServer *struct {
				Endpoint string `json:"endpoint"`
			} `json:"mcpServer"`
			Lambda *struct {
				ARN string `json:"lambdaArn"`
			} `json:"lambda"`
			OpenAPI    json.RawMessage `json:"openApiSchema"`
			Smithy     json.RawMessage `json:"smithyModel"`
			APIGateway *struct {
				RestAPIID string `json:"restApiId"`
			} `json:"apiGateway"`
			Connector *struct {
				Source struct {
					ID string `json:"connectorId"`
				} `json:"source"`
			} `json:"connector"`
		} `json:"mcp"`
		// HTTP and Inference are web and model traffic that the gateway passes on.
		HTTP *struct {
			Runtime *struct {
				ARN string `json:"arn"`
			} `json:"agentcoreRuntime"`
			Passthrough *struct {
				Endpoint string `json:"endpoint"`
				Protocol string `json:"protocolType"`
			} `json:"passthrough"`
		} `json:"http"`
		Inference *struct{} `json:"inference"`
	} `json:"targetConfiguration"`
}

// offersTools reports whether a client gets a target's tools from the gateway,
// which makes the gateway an MCP server: an MCP target, or a runtime or a
// passthrough that serves MCP. A kind of target that is not known here counts too,
// so that no server is missed.
func (r *region) offersTools(d targetDetail) bool {
	c := d.Configuration
	switch {
	case c.MCP != nil:
		return true
	case c.HTTP != nil && c.HTTP.Runtime != nil:
		return r.mcpRuntimes[c.HTTP.Runtime.ARN]
	case c.HTTP != nil:
		return c.HTTP.Passthrough != nil && c.HTTP.Passthrough.Protocol == protocolMCP
	}
	return c.Inference == nil
}

// offersNoTools reports whether the list alone says that a target has no tools for
// a client. A passthrough and a built-in connector can be either, and so can a
// runtime when one of the region's serves MCP.
func (r *region) offersNoTools(t targetSummary) bool {
	switch t.TargetType {
	case "AGENTCORE_RUNTIME":
		return len(r.mcpRuntimes) == 0
	case "HTTP_CONNECTOR", "PROVIDER":
		return true
	}
	return false
}

// pass is what one read gathers across regions.
type pass struct {
	out     *connector.Output
	now     time.Time
	gaps    map[string]string
	leftOut int
}

// gap names a gap once, with the first reason.
func (p *pass) gap(name, reason string) {
	if _, ok := p.gaps[name]; !ok {
		p.gaps[name] = reason
	}
}

func (p *pass) add(o schema.Observation, dropped int) {
	p.out.Observations = append(p.out.Observations, o)
	p.leftOut += dropped
}

// Sync reads every region once, whatever order they are named in. A region
// that cannot be read is a gap; when nothing could be read in any region the
// pass fails with the first error.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	regions, err := regionsOf(in)
	if err != nil {
		return nil, err
	}
	authFrom := awsread.AuthFrom
	if c.rolesOnly {
		authFrom = awsread.RoleAuthFrom
	}
	auth, err := authFrom(in)
	if err != nil {
		return nil, err
	}
	creds, err := awsread.Credentials(ctx, auth)
	if err != nil {
		return nil, err
	}
	override := in.Endpoint("agentcore", "")
	p := &pass{out: &connector.Output{}, now: in.Now, gaps: map[string]string{}}
	var firstErr error
	for _, name := range regions {
		endpoint := override
		if endpoint == "" {
			endpoint = "https://bedrock-agentcore-control." + name + ".amazonaws.com"
			if strings.HasPrefix(name, "cn-") {
				endpoint += ".cn"
			}
		}
		base, err := in.Client.BaseURL(endpoint)
		if err != nil {
			return nil, connector.Problemf(connector.CodeNotConnected, "the AgentCore address for %s is not usable", name)
		}
		r := &region{name: name, mcpRuntimes: map[string]bool{}, aws: &awsread.Client{
			HTTP: in.Client, Creds: creds, Service: SigningName, Region: name, API: "agentcore", Base: base}}
		before := len(p.out.Observations)
		if err := r.collect(ctx, p); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
			p.gap(GapRegionsUnreadable, platform.GapReason(err))
			if in.Log != nil {
				in.Log.Warn("a region could not be read", "connector", ID, "code", connector.ProblemOf(err).Code)
			}
			continue
		}
		if in.Log != nil {
			in.Log.Debug("read a region", "connector", ID, "observations", len(p.out.Observations)-before)
		}
	}
	if firstErr != nil && p.out.Read == 0 {
		return nil, firstErr
	}
	names := make([]string, 0, len(p.gaps))
	for name := range p.gaps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p.out.AddGap(name, p.gaps[name])
	}
	if p.leftOut > 0 {
		p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	return p.out, nil
}

// regionsOf is the regions setting, each checked and named once.
func regionsOf(in connector.Input) ([]string, error) {
	var regions []string
	seen := map[string]bool{}
	for _, r := range in.List(awsread.SettingRegions) {
		if !regionShape.MatchString(r) {
			return nil, connector.Problemf(connector.CodeNotConnected, "the %s setting names something that is not an AWS region", awsread.SettingRegions)
		}
		if !seen[r] {
			seen[r] = true
			regions = append(regions, r)
		}
	}
	if len(regions) == 0 {
		return nil, connector.Problemf(connector.CodeNotConnected, "the %s setting names no region", awsread.SettingRegions)
	}
	return regions, nil
}

func (r *region) collect(ctx context.Context, p *pass) error {
	runtimesRefused, err := r.runtimes(ctx, p)
	if err != nil {
		return err
	}
	gatewaysRefused, err := r.gateways(ctx, p)
	if err != nil {
		return err
	}
	if runtimesRefused != nil && gatewaysRefused != nil {
		// The refusal says what kind: a credential AWS does not take, or a
		// permission the identity lacks.
		return gatewaysRefused
	}
	return nil
}

// complete notes a listing that was read in full, or the gap of one that was cut.
func (p *pass) complete(ok bool, err error, gapName string) error {
	switch {
	case ok:
		p.out.Read++
		return nil
	case errors.Is(err, errMorePages):
		p.gap(gapName, connector.CodeLimitReached)
		return nil
	}
	return err
}

// runtimes reports the region's runtimes, and the refusal when AWS refused to
// list them.
func (r *region) runtimes(ctx context.Context, p *pass) (error, error) {
	var runtimes []runtimeSummary
	ok, err := r.pages(ctx, http.MethodPost, "/runtimes/", "/runtimes/", func(raw []byte) (string, error) {
		var page struct {
			Items []runtimeSummary `json:"agentRuntimes"`
			Next  string           `json:"nextToken"`
		}
		err := json.Unmarshal(raw, &page)
		runtimes = append(runtimes, page.Items...)
		return page.Next, err
	})
	if refused(err) {
		p.gap(GapRuntimesUnreadable, platform.GapReason(err))
		return err, nil
	}
	if err := p.complete(ok, err, GapRuntimesUnreadable); err != nil {
		return nil, err
	}
	for _, rt := range runtimes {
		p.out.Read++
		// A runtime that never came up, or is going, runs nothing.
		if rt.Status == "CREATE_FAILED" || rt.Status == "DELETING" {
			continue
		}
		if !runtimeIDShape.MatchString(rt.ID) || !arnShape.MatchString(rt.ARN) {
			p.gap(GapUnrecognisedResources, connector.CodePartial)
			continue
		}
		var d runtimeDetail
		err := r.do(ctx, http.MethodGet, "/runtimes/"+rt.ID+"/", "/runtimes/{id}/", nil, &d)
		if gone(err) {
			continue // deleted since the list
		}
		if err != nil {
			return nil, err
		}
		agentType := "workload"
		if d.Protocol.ServerProtocol == protocolMCP {
			agentType = "mcp_server"
			r.mcpRuntimes[rt.ARN] = true
		}
		var extra []string
		if m := digestShape.FindStringSubmatch(d.Artifact.Container.URI); m != nil {
			extra = append(extra, "image:"+m[1])
		}
		p.add(observation(rt.ARN, rt.ID, schema.NameOr(rt.ID, rt.Name), agentType, nil, nil, extra, p.now))
	}
	return nil, nil
}

// gateways reports the region's gateways, and the refusal when AWS refused to
// list them.
func (r *region) gateways(ctx context.Context, p *pass) (error, error) {
	var gateways []gatewaySummary
	ok, err := r.pages(ctx, http.MethodGet, "/gateways/", "/gateways/", func(raw []byte) (string, error) {
		var page struct {
			Items []gatewaySummary `json:"items"`
			Next  string           `json:"nextToken"`
		}
		err := json.Unmarshal(raw, &page)
		gateways = append(gateways, page.Items...)
		return page.Next, err
	})
	if refused(err) {
		p.gap(GapGatewaysUnreadable, platform.GapReason(err))
		return err, nil
	}
	if err := p.complete(ok, err, GapGatewaysUnreadable); err != nil {
		return nil, err
	}
	for _, gw := range gateways {
		p.out.Read++
		if gw.Status == "DELETING" {
			continue
		}
		if !gatewayIDShape.MatchString(gw.ID) {
			p.gap(GapUnrecognisedResources, connector.CodePartial)
			continue
		}
		var d gatewayDetail
		err := r.do(ctx, http.MethodGet, "/gateways/"+gw.ID+"/", "/gateways/{id}/", nil, &d)
		if gone(err) {
			continue // deleted since the list
		}
		if err != nil {
			return nil, err
		}
		if !arnShape.MatchString(d.ARN) {
			p.gap(GapUnrecognisedResources, connector.CodePartial)
			continue
		}
		tools, connectors, servesMCP, err := r.targets(ctx, gw.ID, p)
		if err != nil {
			return nil, err
		}
		if d.Protocol != protocolMCP && !servesMCP {
			p.gap(GapGatewaysWithoutMCP, connector.CodePartial)
			continue
		}
		p.add(observation(d.ARN, gw.ID, schema.NameOr(gw.ID, gw.Name), "mcp_server", tools, connectors, nil, p.now))
	}
	return nil, nil
}

// targets reads a gateway's targets. One that serves MCP is a tool the gateway
// offers (an OpenAPI or Smithy target offers its operations under the target's
// name), and every target adds what it reaches. servesMCP is false when all of
// them were read and none serves MCP. Targets AWS will not show leave the gateway
// without them, and a gap.
func (r *region) targets(ctx context.Context, gatewayID string, p *pass) (tools, connectors []string, servesMCP bool, err error) {
	var summaries []targetSummary
	ok, err := r.pages(ctx, http.MethodGet, "/gateways/"+gatewayID+"/targets/", "/gateways/{id}/targets/", func(raw []byte) (string, error) {
		var page struct {
			Items []targetSummary `json:"items"`
			Next  string          `json:"nextToken"`
		}
		err := json.Unmarshal(raw, &page)
		summaries = append(summaries, page.Items...)
		return page.Next, err
	})
	if refused(err) {
		p.gap(GapTargetsUnreadable, platform.GapReason(err))
		return nil, nil, true, nil
	}
	if err := p.complete(ok, err, GapTargetsUnreadable); err != nil {
		return nil, nil, false, err
	}
	servesMCP = !ok // a target past the page cap may be one
	for _, t := range summaries {
		p.out.Read++
		if !targetIDShape.MatchString(t.ID) {
			p.gap(GapUnrecognisedResources, connector.CodePartial)
			servesMCP = servesMCP || !r.offersNoTools(t)
			continue
		}
		var d targetDetail
		err := r.do(ctx, http.MethodGet, "/gateways/"+gatewayID+"/targets/"+t.ID+"/", "/gateways/{id}/targets/{id}/", nil, &d)
		switch {
		case gone(err):
			continue // deleted since the list
		case refused(err):
			// Named by the list, but what it reaches is not known.
			p.gap(GapTargetsUnreadable, platform.GapReason(err))
			if !r.offersNoTools(t) {
				servesMCP = true
				tools = append(tools, t.Name)
			}
			continue
		case err != nil:
			return nil, nil, false, err
		}
		if r.offersTools(d) {
			servesMCP = true
			tools = append(tools, t.Name)
		}
		if reach := reachOf(d, t.TargetType); reach != "" {
			connectors = append(connectors, reach)
		}
	}
	return tools, connectors, servesMCP, nil
}

// reachOf is what a target reaches, as a connector: a host, a function's name,
// an API's id or the name of a hosted MCP server, never a path or a query; or the
// target's kind when it names no more.
func reachOf(d targetDetail, targetType string) string {
	if m := d.Configuration.MCP; m != nil {
		switch {
		case m.MCPServer != nil:
			return hostOf("mcp", m.MCPServer.Endpoint)
		case m.Lambda != nil:
			if i := strings.LastIndex(m.Lambda.ARN, ":function:"); i >= 0 {
				name, _, _ := strings.Cut(m.Lambda.ARN[i+len(":function:"):], ":")
				return "lambda:" + name
			}
			return "lambda"
		case m.APIGateway != nil && m.APIGateway.RestAPIID != "":
			return "api-gateway:" + m.APIGateway.RestAPIID
		case len(m.OpenAPI) > 0:
			return "openapi"
		case len(m.Smithy) > 0:
			return "smithy"
		case m.Connector != nil && awsConnectors[m.Connector.Source.ID]:
			return m.Connector.Source.ID
		case m.Connector != nil && m.Connector.Source.ID != "":
			return "mcp:" + m.Connector.Source.ID
		}
	}
	if h := d.Configuration.HTTP; h != nil {
		switch {
		case h.Runtime != nil:
			if i := strings.LastIndex(h.Runtime.ARN, "runtime/"); i >= 0 {
				return "agentcore-runtime:" + h.Runtime.ARN[i+len("runtime/"):]
			}
			return "agentcore-runtime"
		case h.Passthrough != nil && h.Passthrough.Protocol == protocolMCP:
			return hostOf("mcp", h.Passthrough.Endpoint)
		case h.Passthrough != nil:
			return hostOf("http", h.Passthrough.Endpoint)
		}
	}
	if d.Configuration.Inference != nil {
		return "model-provider"
	}
	return strings.ToLower(strings.ReplaceAll(targetType, "_", "-"))
}

func hostOf(kind, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return kind
	}
	return kind + ":" + strings.ToLower(u.Hostname())
}

// observation is one runtime or gateway as the schema's object, and how many
// values it left out. The environment is the ARN's account and region. Its keys
// are its platform key, its ARN, and any key in extra. A key the schema refuses
// is dropped and counted.
func observation(arn, id, name, agentType string, tools, connectors, extra []string, now time.Time) (schema.Observation, int) {
	m := arnShape.FindStringSubmatch(arn)
	evidence := schema.Evidence{"kind": "platform_record", "platform": ID, "agent_id": id, "environment": m[2] + ":" + m[1]}
	dropped := 0
	fields := map[string][]string{"tools": tools, "connectors": connectors}
	names := make([]string, 0, len(fields))
	for f := range fields {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, field := range names {
		kept, left := schema.KeepEvidenceValues("platform_record", field, fields[field])
		dropped += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	fingerprint := "platform:" + ID + ":" + arn
	var keys []string
	for _, k := range append([]string{fingerprint, arn}, extra...) {
		if _, ok := schema.ParseKey(k); ok {
			keys = append(keys, k)
		} else {
			dropped++
		}
	}
	return schema.Observation{
		Kind:        schema.KindAgent,
		Source:      source,
		ObservedAt:  now.UTC().Format(time.RFC3339),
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
