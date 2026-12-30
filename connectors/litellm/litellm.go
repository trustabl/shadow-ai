// Package litellm is the connector for LiteLLM, the open source AI gateway: it
// reads a proxy's management API and reports the agents registered there, who
// holds its keys, the models and MCP servers each may use, and which of them the
// gateway holds to a limit.
//
// An agent registered in the gateway is an agent. A key is not: a key that names
// an agent adds what it may use, and its limits, to that agent, and the other keys
// make one record for each person, service or team that holds them. The gateway is
// an MCP server itself when it serves any.
//
// A limit is a budget, a rate, a list of models or a list of tools that LiteLLM
// holds the key to. It becomes a control only when no key of the agent, or of the
// holder, is without one.
//
// Everything is read with GET, and nothing but names, ids and which limits are set
// is decoded: never a key, a header, an address, a prompt or a description.
package litellm

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID names this connector.
const ID = "litellm"

// What a key of a viewer never shows, named in every report.
const (
	// GapHiddenAgents: LiteLLM lists only the agents a viewer's key was granted, so an
	// agent that no key names and that was not granted to this one is missing.
	GapHiddenAgents = "litellm-hidden-agents"
	// GapOtherRules: what an organization, a project, an end user, a person's own
	// MCP list or the gateway's config file allows or limits is not read.
	GapOtherRules = "litellm-other-rules"
)

// The gaps a pass names when it meets them.
const (
	// GapRole: the key's role is not proxy_admin_viewer, or cannot be read, so the
	// gateway may leave out what the key may not see, without saying so.
	GapRole = "litellm-role"
	// GapKeys: the keys could not be read in full. What an agent's unread key may use
	// is not known, so no limit is counted from the keys that were read.
	GapKeys = "litellm-keys"
	// GapOtherKeys: a key names no agent, person or team, so nobody can be named.
	GapOtherKeys = "litellm-other-keys"
	// GapPeople: the people behind the keys could not be read in full.
	GapPeople = "litellm-people"
	// GapTeams: the team of a key could not be read, so what it grants and limits is
	// not known.
	GapTeams = "litellm-teams"
	// GapAgents: the agents could not be read in full, or one that a key names could
	// not be read.
	GapAgents = "litellm-agents"
	// GapServers: the MCP servers could not be read in full, or the key's own scope
	// makes the gateway cut them.
	GapServers = "litellm-mcp-servers"
	// GapAccessGroups: a key, a team or an agent also uses models or MCP servers
	// through an access group or a toolset, which is not followed.
	GapAccessGroups = "litellm-access-groups"
)

// The reasons a credential is refused. Each names the one to use.
const (
	useViewer    = "Use a virtual key of a user with the role proxy_admin_viewer"
	adminKey     = "this key is an admin's, which can change the gateway. " + useViewer
	notVirtual   = "LiteLLM does not know this as a virtual key, so it is the master key or a sign-in token. " + useViewer
	noGatewayAPI = "there is no LiteLLM API at the url setting. Check its host and path"
)

// Connector is the LiteLLM connector.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "LiteLLM",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess, connector.RoleControl},
		Category: connector.CategoryGateway,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-30", Tenant: connector.TenantSelfHosted},
		Spec: connector.Spec{
			Settings: []connector.Field{{Name: "url", Required: true, Check: platform.CheckURL}},
			Credentials: []connector.CredentialForm{{Name: "api_key",
				Fields: []connector.Field{{Name: "api_key", Required: true, Check: platform.CheckToken}}}},
			AddressSettings: []string{"url"},
			Requirements:    []string{"A LiteLLM proxy with a database"},
			Permissions:     []string{"A virtual key of a user with the role proxy_admin_viewer, on no team and with no scope of its own"},
		},
		Probes:  []connector.Probe{{Kind: connector.ProbeEnv, Name: "LITELLM_PROXY_URL"}},
		Gaps:    []string{GapHiddenAgents, GapOtherRules},
		Budgets: []connector.Budget{{API: api, Requests: 5000}},
	}
}

// Detect reads nothing: the probe and the TRUSTABL_LITELLM_* variables are the
// detect package's.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

// pass is what one pass read, and what it writes.
type pass struct {
	in       connector.Input
	instance string
	out      *connector.Output
	leftOut  int

	users    map[string]user
	allUsers bool // every person was read
	teams    map[string]*team
	agents   map[string]*agent
	servers  *registry
	// allKeys is true when the gateway showed every key it has. Only then can a pass
	// say that no key of an agent is without a limit, or that one person holds them all.
	allKeys bool
}

// Sync reads the gateway once. It fails only when neither its keys nor its agents
// could be read, or when the credential could change the gateway.
func (*Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	key := in.Credential["api_key"]
	if key == "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "the api_key credential is not set")
	}
	base, err := in.Client.BaseURL(in.Settings["url"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the url setting is not usable: %v", err)
	}
	g := &gateway{client: in.Client, base: base, key: key}
	p := &pass{in: in, instance: platform.Instance(base), out: &connector.Output{},
		users: map[string]user{}, teams: map[string]*team{}, agents: map[string]*agent{}}

	// A key that may not read its own record can still read the rest, but one that
	// LiteLLM refuses, or a host that does not answer as LiteLLM does, ends the pass.
	self, selfErr := g.self(ctx)
	var refused *connector.APIError
	if selfErr != nil && (!errors.As(selfErr, &refused) || refused.Status == http.StatusUnauthorized) {
		return nil, selfErr
	}
	// The key's own user comes first: a key that can change the gateway reads nothing
	// more, and the listing of everyone can end before that row.
	me := g.user(ctx, self.UserID)
	if me.Role == roleAdmin || self.UserID == builtInAdmin {
		return nil, connector.Problemf(connector.CodeCredentialRefused, adminKey)
	}
	users := g.users(ctx)
	if connector.IsStatus(selfErr, http.StatusNotFound) {
		if connector.IsStatus(users.err, http.StatusNotFound) {
			return nil, connector.Problemf(connector.CodeProviderError, noGatewayAPI)
		}
		return nil, connector.Problemf(connector.CodeCredentialRefused, notVirtual)
	}
	for _, u := range users.rows {
		p.users[u.ID] = u
	}
	p.allUsers = platform.Listed(p.out, GapPeople, len(users.rows), users.cut, users.err)
	if me.ID == "" {
		if me = p.users[self.UserID]; me.Role == roleAdmin {
			return nil, connector.Problemf(connector.CodeCredentialRefused, adminKey)
		}
	}
	viewer := me.Role == roleViewer
	if !viewer {
		p.out.AddGap(GapRole, connector.CodeNotVisible)
	}

	keys := g.keys(ctx)
	p.allKeys = platform.Listed(p.out, GapKeys, len(keys.rows), keys.cut, keys.err) && viewer
	agents := g.agents(ctx)
	platform.Listed(p.out, GapAgents, len(agents.rows), agents.cut, agents.err)
	if keys.err != nil && agents.err != nil && len(keys.rows)+len(agents.rows) == 0 {
		return nil, keys.err
	}
	for i := range agents.rows {
		p.agents[agents.rows[i].ID] = &agents.rows[i]
	}
	servers := g.servers(ctx)
	whole := platform.Listed(p.out, GapServers, len(servers.rows), servers.cut, servers.err)
	if !viewer || self.narrowed() || me.OwnRules != "" {
		p.out.AddGap(GapServers, connector.CodeNotVisible)
		whole = false
	}
	p.servers = newRegistry(servers.rows, whole)

	others := p.others(g, keys.rows)
	p.readAgents(ctx, g, others, connector.IsStatus(agents.err, http.StatusNotFound))
	p.write(p.readTeams(ctx, g, p.live(others)))
	return p.out, nil
}

// others is the keys without the one the gateway is read with, and without those a
// sign-in to LiteLLM's dashboard makes.
func (p *pass) others(g *gateway, keys []virtualKey) []virtualKey {
	own := g.ownDigest()
	return slices.DeleteFunc(slices.Clone(keys), func(k virtualKey) bool {
		return k.Token == own || k.TeamID == dashboardTeam
	})
}

// live is the keys that work today, as far as their own records say.
func (p *pass) live(keys []virtualKey) []virtualKey {
	return slices.DeleteFunc(slices.Clone(keys), func(k virtualKey) bool {
		return k.Blocked || !k.Expires.IsZero() && !k.Expires.After(p.in.Now)
	})
}

// readTeams reads the teams of the keys and returns the keys whose team is not
// blocked. The listing leaves out what a team is granted, and on some versions the
// teams the viewer is not in, so those are read one at a time. A refused listing
// is a gap only when a team cannot be read that way either.
func (p *pass) readTeams(ctx context.Context, g *gateway, keys []virtualKey) []virtualKey {
	var ids []string
	for _, k := range keys {
		if k.TeamID != "" {
			ids = append(ids, k.TeamID)
		}
	}
	ids = sorted(ids)
	if len(ids) == 0 {
		return keys
	}
	listing := g.teams(ctx)
	for i := range listing.rows {
		t := &listing.rows[i]
		t.readFrom = pathTeams
		p.teams[t.ID] = t
	}
	p.out.Read += len(listing.rows)
	if listing.whole() {
		p.out.Read++
	}
	for _, id := range ids {
		if t := p.teams[id]; t != nil && t.PermissionID == "" {
			continue
		}
		t, err := g.team(ctx, id)
		if err != nil {
			p.out.AddGap(GapTeams, platform.GapReason(err))
			continue
		}
		p.out.Read++
		p.teams[id] = &t
	}
	return slices.DeleteFunc(keys, func(k virtualKey) bool {
		t := p.teams[k.TeamID]
		return t != nil && t.Blocked
	})
}

// readAgents reads each agent that a key names and the listing left out, whether
// the key still works or not: the agent is registered either way. One the gateway
// does not know any more is gone, and its key falls to who holds it. One that
// cannot be read stays an agent, known by its id alone.
func (p *pass) readAgents(ctx context.Context, g *gateway, keys []virtualKey, noAPI bool) {
	var ids []string
	for _, k := range keys {
		if k.AgentID != "" && p.agents[k.AgentID] == nil {
			ids = append(ids, k.AgentID)
		}
	}
	for _, id := range sorted(ids) {
		if noAPI {
			p.agents[id] = &agent{ID: id}
			continue
		}
		a, err := g.agent(ctx, id)
		switch {
		case connector.IsStatus(err, http.StatusNotFound):
		case err != nil:
			p.out.AddGap(GapAgents, platform.GapReason(err))
			p.agents[id] = &agent{ID: id}
		default:
			p.out.Read++
			p.agents[id] = &a
		}
	}
}

// addressOf is the address of a key's holder, or "": the one on their row, else
// their id when it is one.
func (p *pass) addressOf(id string) string {
	for _, address := range []string{p.users[id].Email, id} {
		if address = strings.ToLower(strings.TrimSpace(address)); schema.ValidPerson(address) {
			return address
		}
	}
	return ""
}

func sorted(ids []string) []string {
	slices.Sort(ids)
	return slices.Compact(ids)
}
