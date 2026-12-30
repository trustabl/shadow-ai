// Package contextforge is the connector for IBM ContextForge, the open source MCP
// gateway: it reads the registry of one gateway and reports the agents and the
// virtual servers registered there, the tools and MCP servers they reach, and the
// person and the team that own them.
//
// ContextForge calls an MCP server behind it a gateway. This package calls it an
// upstream server, and calls ContextForge itself the gateway.
//
// ContextForge shows a token only the public records and those of one team, and does
// not say what it leaves out, so a short list proves nothing. Every report says so.
//
// Nothing here is a control: the limits ContextForge has sit in its plugins and in
// each token, and none of what is read says that an agent is held to one.
//
// Everything is read with GET, and nothing but names, ids, owners and whether a
// record is turned on is decoded: never a credential, a header, an address, a
// schema, a prompt or a description.
package contextforge

import (
	"context"
	"errors"
	"net/http"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
)

// ID names this connector.
const ID = "contextforge"

// What a viewer's token never shows, named in every report.
const (
	// GapHidden: a token sees the public records and those of its one team. The
	// records of other teams and other people's private ones are missing.
	GapHidden = "contextforge-hidden-items"
	// GapPeople: the role cannot list the people who use the gateway or their
	// tokens, so who reaches what is not known.
	GapPeople = "contextforge-people"
	// GapLimits: the limits in plugins, roles and tokens are not read.
	GapLimits = "contextforge-limits"
)

// The gaps a pass names when it meets them.
const (
	// GapRole: whether the token is an admin's could not be read.
	GapRole = "contextforge-role"
	// GapServers: the virtual servers could not be read in full.
	GapServers = "contextforge-servers"
	// GapTools: the tools could not be read in full, a virtual server offers a tool
	// that the token does not show, or an upstream server serves tools that the
	// gateway passes on without listing them.
	GapTools = "contextforge-tools"
	// GapUpstreams: the MCP servers behind the gateway could not be read in full.
	GapUpstreams = "contextforge-mcp-servers"
	// GapAgents: the agents could not be read in full, or a virtual server offers one
	// that the token does not show.
	GapAgents = "contextforge-agents"
)

const (
	adminToken = "this token is an admin's, which can change the gateway. " +
		"Use an API token of a user with the role platform_viewer"
	noGatewayAPI = "there is no ContextForge API at the url setting. " +
		"Check its host and path, and that the gateway runs version 1.0.5 or later"
)

// Connector is the ContextForge connector.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "IBM ContextForge",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess},
		Category: connector.CategoryGateway,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings: []connector.Field{{Name: "url", Required: true, Check: platform.CheckURL}},
			Credentials: []connector.CredentialForm{{Name: "api_token",
				Fields: []connector.Field{{Name: "token", Required: true, Check: platform.CheckToken}}}},
			AddressSettings: []string{"url"},
			Requirements:    []string{"ContextForge 1.0.5 or later"},
			Permissions: []string{"An API token of a user with the role platform_viewer, " +
				"scoped to servers.read, tools.read, gateways.read and a2a.read"},
		},
		Probes:  []connector.Probe{{Kind: connector.ProbeCommand, Name: "mcpgateway"}},
		Gaps:    []string{GapHidden, GapPeople, GapLimits},
		Budgets: []connector.Budget{{API: api, Requests: 5000}},
	}
}

// Detect reads nothing: the probe and the TRUSTABL_CONTEXTFORGE_* variables are the
// detect package's.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

// Sync reads the registry once. It fails only when none of it could be read, or when
// the credential could change the gateway.
func (*Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	token := in.Credential["token"]
	if token == "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "the token credential is not set")
	}
	base, err := in.Client.BaseURL(in.Settings["url"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the url setting is not usable: %v", err)
	}
	g := &gateway{client: in.Client, base: base, token: token}
	out := &connector.Output{}

	// A gateway that has no sign-in of its own does not answer who the token is, and
	// can still be read. One that refuses the token, or a host that does not answer as
	// ContextForge does, ends the pass.
	self, selfErr := g.self(ctx)
	var refused *connector.APIError
	if selfErr != nil && (!errors.As(selfErr, &refused) || refused.Status == http.StatusUnauthorized) {
		return nil, selfErr
	}
	if selfErr != nil {
		out.AddGap(GapRole, platform.GapReason(selfErr))
	} else if *self.IsAdmin {
		return nil, connector.Problemf(connector.CodeCredentialRefused, adminToken)
	}

	servers := g.servers(ctx)
	platform.Listed(out, GapServers, len(servers.rows), servers.cut, servers.err)
	tools := g.tools(ctx)
	platform.Listed(out, GapTools, len(tools.rows), tools.cut, tools.err)
	upstreams := g.upstreams(ctx)
	platform.Listed(out, GapUpstreams, len(upstreams.rows), upstreams.cut, upstreams.err)
	failed := servers.err != nil && tools.err != nil && upstreams.err != nil
	// A gateway with A2A turned off says so, and serves no agent.
	var agents result[agent]
	agentsOff := self.Features.A2A != nil && !*self.Features.A2A
	if !agentsOff {
		agents = g.agents(ctx)
		platform.Listed(out, GapAgents, len(agents.rows), agents.cut, agents.err)
		failed = failed && agents.err != nil
	}
	if failed && out.Read == 0 {
		if connector.IsStatus(selfErr, http.StatusNotFound) && connector.IsStatus(servers.err, http.StatusNotFound) {
			return nil, connector.Problemf(connector.CodeProviderError, noGatewayAPI)
		}
		return nil, servers.err
	}

	p := &pass{instance: platform.Instance(base), now: in.Now, out: out,
		servers: servers.rows, tools: tools.rows, upstreams: upstreams.rows, agents: agents.rows, agentsOff: agentsOff}
	p.write()
	return out, nil
}
