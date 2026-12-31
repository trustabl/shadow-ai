package m365

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/entra"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Provider is this connector's provider name, and its id.
const Provider = "m365"

// The names of the gaps this connector reports.
const (
	GapAppPermissions        = "m365-app-permissions"
	GapAppPermissionsBacklog = "m365-app-permissions-backlog"
	GapTeamsConsents         = "m365-teams-consents"
	GapTeamsPartial          = "m365-teams-partial"
	GapTeamsBacklog          = "m365-teams-backlog"
	// GapChatAndUserConsents: a Teams app can also get consent in one chat and
	// for one person, and this reads only a team's. Every run has it.
	GapChatAndUserConsents = "chat-and-user-consents"
)

const (
	graphAppID = "00000003-0000-0000-c000-000000000000"
	apiGraph   = "graph"
	apiLogin   = "entra-login"

	maxPrincipalPage = 100
	maxAssignPages   = 20
	maxTeamPages     = 20
	maxGrantPages    = 20
)

// Connector reads a Microsoft 365 tenant.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

var guidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:   Provider,
		Name: "Microsoft 365",
		Roles: []connector.Role{
			connector.RoleFound, connector.RoleAccess,
		},
		Category: connector.CategorySaaS,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Spec:     spec(),
		Gaps:     []string{GapChatAndUserConsents},
		Probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "az"},
			{Kind: connector.ProbeFile, Name: "~/.azure/azureProfile.json"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_M365_TENANT_ID"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_ENTRA_TENANT_ID"},
			{Kind: connector.ProbeEnv, Name: "AZURE_TENANT_ID"},
		},
		Budgets: []connector.Budget{
			{API: apiLogin, Requests: 10},
			{API: apiGraph, Requests: 3000},
		},
	}
}

// spec is the Entra connector's (same tenant, same credential forms), with this
// connector's own requirements and permissions.
func spec() connector.Spec {
	s := entra.New().Info().Spec
	s.Requirements = []string{
		"Either an app registration in the tenant with a client secret, given these Microsoft Graph application permissions by an admin: Application.Read.All, Team.ReadBasic.All and TeamsAppInstallation.ReadForTeam.All. It can be the Entra connector's app registration with these added.",
		"Or a Microsoft Graph access token, such as the one az account get-access-token --resource-type ms-graph prints. It carries only the signed-in person's own rights, so the pass reads only what that person may, and it expires within the hour.",
		"Teams' resource-specific consents are read for the first two thousand teams, and the apps for the first ten thousand.",
	}
	s.Permissions = []string{"Application.Read.All", "Team.ReadBasic.All", "TeamsAppInstallation.ReadForTeam.All"}
	return s
}

type page[T any] struct {
	Value    []T    `json:"value"`
	NextLink string `json:"@odata.nextLink"`
}

type principal struct {
	ID          string `json:"id"`
	AppID       string `json:"appId"`
	DisplayName string `json:"displayName"`
	AppRoles    []struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	} `json:"appRoles"`
}

type assignment struct {
	AppRoleID  string `json:"appRoleId"`
	ResourceID string `json:"resourceId"`
}

type teamGrant struct {
	ClientAppID string `json:"clientAppId"`
	ClientID    string `json:"clientId"`
	Permission  string `json:"permission"`
}

type pass struct {
	in     connector.Input
	log    *slog.Logger
	graph  string
	token  string
	bundle *signatures.Bundle
	out    *connector.Output
	// agents are the known agents' service principals, by appId.
	agents map[string]*principal
	match  map[string]signatures.GrantMatch
	// scopes gathers what each agent app was given, by appId.
	scopes map[string]map[string]bool
}

// Sync does one pass.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	bundle, err := idkit.Bundle(in)
	if err != nil {
		return nil, err
	}
	graph := entra.GraphBase(in)
	if graph == "" {
		return nil, connector.Problemf(connector.CodeProviderError, "the Microsoft Graph address is not usable")
	}
	p := &pass{
		in: in, log: idkit.Logger(in.Log), graph: graph, bundle: bundle, out: &connector.Output{},
		agents: map[string]*principal{}, match: map[string]signatures.GrantMatch{}, scopes: map[string]map[string]bool{},
	}
	if p.token, err = entra.GraphToken(ctx, in); err != nil {
		return nil, err
	}
	p.readAppPermissions(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.readTeamsConsents(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.out.Observations = p.observations()
	return p.out, nil
}

// observations makes one record per agent app, from everything it was given.
func (p *pass) observations() []schema.Observation {
	sink := &idkit.Sink{Provider: Provider, ClientNamespace: "entra", Role: connector.RoleFound, Grants: true}
	appIDs := make([]string, 0, len(p.scopes))
	for id := range p.scopes {
		appIDs = append(appIDs, id)
	}
	sort.Strings(appIDs)
	tenant := strings.ToLower(p.in.Settings["tenant_id"])
	for _, id := range appIDs {
		all := make([]string, 0, len(p.scopes[id]))
		admin := false
		for s := range p.scopes[id] {
			all = append(all, s)
			if strings.HasPrefix(s, "application:") {
				admin = true
			}
		}
		sort.Strings(all)
		scopes, left := schema.ValidScopes(all)
		if left > 0 {
			p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
		}
		if len(scopes) == 0 {
			continue
		}
		m := p.match[id]
		sink.Add(schema.Observation{
			Kind:        schema.KindAgent,
			Source:      "saas:m365-" + tenant,
			ObservedAt:  idkit.UTCSecond(p.in.Now),
			Layer:       4,
			AgentType:   "personal_agent",
			Name:        m.Agent.Name + " (app permissions)",
			Fingerprint: "platform:entra:" + id,
			Confidence:  m.Confidence,
			Evidence:    schema.Evidence{"kind": "oauth_grant", "provider": Provider, "client_id": id, "scopes": scopes},
		}, idkit.Extra{App: m.Agent.Name, AdminConsent: admin})
	}
	return sink.Observations()
}

func (p *pass) gap(name, code, sentence string) {
	idkit.Gap(p.out, p.log, name, code, sentence)
}

// gapCode is the code of a gap a failed read leaves: credential_refused for a
// 401, missing_permission for another refusal, else what the failure was.
func gapCode(err error) string {
	switch {
	case connector.IsStatus(err, http.StatusUnauthorized):
		return connector.CodeCredentialRefused
	case entra.Denied(err):
		return connector.CodeMissingPermission
	}
	return idkit.ReadCode(err)
}

// get reads one Graph URL. A next link is followed only on Graph's own host.
func (p *pass) get(ctx context.Context, rawURL, template string, out any) error {
	if !connector.SameOrigin(p.graph, rawURL) {
		return connector.Problemf(connector.CodeProviderError, "Graph's next page pointed at another host, which was not followed")
	}
	_, err := p.in.Client.GetJSON(ctx, connector.Request{
		URL: rawURL, Template: template, API: apiGraph,
		Header: http.Header{"Authorization": {"Bearer " + p.token}},
	}, out)
	return err
}

// readPages reads a listing page by page, handing each page's items to each.
// more is true when the cap stopped it. Every record counts as read.
func readPages[T any](ctx context.Context, p *pass, first, template string, maxPages int, each func([]T)) (more bool, err error) {
	for i, next := 0, first; next != ""; i++ {
		if i == maxPages {
			return true, nil
		}
		var pg page[T]
		if err := p.get(ctx, next, template, &pg); err != nil {
			return false, err
		}
		p.out.Read += len(pg.Value)
		each(pg.Value)
		next = pg.NextLink
	}
	return false, nil
}

// add records that an agent app holds scope.
func (p *pass) add(appID, scope string) {
	if p.scopes[appID] == nil {
		p.scopes[appID] = map[string]bool{}
	}
	p.scopes[appID][scope] = true
}

// readAppPermissions finds the known agents' service principals, and reads the
// application permissions each was given.
func (p *pass) readAppPermissions(ctx context.Context) {
	const reason = "The credential could not read service principals (Application.Read.All), so agent apps' permissions for the whole tenant are not seen."
	more, err := readPages(ctx, p, p.graph+"/servicePrincipals?$select=id,appId,displayName&$top=100", "/servicePrincipals", maxPrincipalPage, func(items []principal) {
		for _, sp := range items {
			if !guidShape.MatchString(sp.AppID) {
				continue
			}
			if m, ok := p.bundle.MatchGrant(signatures.Grant{Provider: entra.Provider, ClientID: sp.AppID, Name: sp.DisplayName}); ok {
				id := strings.ToLower(sp.AppID)
				p.agents[id] = &sp
				p.match[id] = m
			}
		}
	})
	if err != nil {
		p.gap(GapAppPermissions, gapCode(err), reason)
		return
	}
	if more {
		p.gap(GapAppPermissionsBacklog, connector.CodeLimitReached, "The tenant has more than ten thousand apps; agent apps past them are not seen.")
	}
	ids := make([]string, 0, len(p.agents))
	for id := range p.agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	resources := map[string]*principal{}
	for _, appID := range ids {
		sp := p.agents[appID]
		var assigned []assignment
		more, err := readPages(ctx, p, p.graph+"/servicePrincipals/"+url.PathEscape(sp.ID)+"/appRoleAssignments", "/servicePrincipals/{id}/appRoleAssignments", maxAssignPages, func(items []assignment) {
			assigned = append(assigned, items...)
		})
		if err != nil {
			p.gap(GapAppPermissions, gapCode(err), reason)
			return
		}
		if more {
			p.gap(GapAppPermissionsBacklog, connector.CodeLimitReached, "An agent app holds more application permissions than one pass reads; the rest are not seen.")
		}
		for _, a := range assigned {
			res, err := p.resource(ctx, resources, a.ResourceID)
			if err != nil {
				p.gap(GapAppPermissions, gapCode(err), reason)
				return
			}
			p.add(appID, "application:"+roleName(res, a.AppRoleID))
		}
	}
	p.out.Read++
}

// resource reads the API an app role belongs to, with its roles, once a pass. An
// API that cannot be read, or is gone, leaves its roles named by id; a refused
// read also leaves a gap.
func (p *pass) resource(ctx context.Context, seen map[string]*principal, id string) (*principal, error) {
	if r, ok := seen[id]; ok {
		return r, nil
	}
	seen[id] = nil
	if !guidShape.MatchString(id) {
		return nil, nil
	}
	var r principal
	if err := p.get(ctx, p.graph+"/servicePrincipals/"+id+"?$select=id,appId,appRoles", "/servicePrincipals/{id}", &r); err != nil {
		if entra.Denied(err) {
			// The roles stay named by id, and the report says why.
			p.gap(GapAppPermissions, gapCode(err), "The credential could not read an API's app roles, so some application permissions are named by id.")
			return nil, nil
		}
		if connector.IsStatus(err, http.StatusNotFound) {
			return nil, nil
		}
		return nil, err
	}
	p.out.Read++
	seen[id] = &r
	return &r, nil
}

// roleName names an app role as its API calls it: Mail.Read for Microsoft
// Graph's, <the API's appId>/<role> for another API's, and the role's id when
// the API cannot be read.
func roleName(res *principal, roleID string) string {
	if res == nil {
		return roleID
	}
	for _, r := range res.AppRoles {
		if strings.EqualFold(r.ID, roleID) && r.Value != "" {
			if strings.EqualFold(res.AppID, graphAppID) {
				return r.Value
			}
			return res.AppID + "/" + r.Value
		}
	}
	return roleID
}

// readTeamsConsents reads the resource-specific consents on each team, and keeps
// those of known agents.
func (p *pass) readTeamsConsents(ctx context.Context) {
	const reason = "The credential could not read teams' resource-specific consents (Team.ReadBasic.All and TeamsAppInstallation.ReadForTeam.All), so agents consented to on a team are not seen."
	skipped := 0
	defer func() {
		if skipped > 0 {
			p.gap(GapTeamsPartial, connector.CodePartial, "Some teams' consents could not be read this pass; the next pass tries again.")
		}
	}()
	more := false
	next := p.graph + "/teams?$select=id&$top=100"
	for i := 0; next != ""; i++ {
		if i == maxTeamPages {
			more = true
			break
		}
		var teams page[struct {
			ID string `json:"id"`
		}]
		if err := p.get(ctx, next, "/teams", &teams); err != nil {
			p.gap(GapTeamsConsents, gapCode(err), reason)
			return
		}
		p.out.Read += len(teams.Value)
		for _, t := range teams.Value {
			var grants []teamGrant
			capped, err := readPages(ctx, p, p.graph+"/teams/"+url.PathEscape(t.ID)+"/permissionGrants", "/teams/{id}/permissionGrants", maxGrantPages, func(items []teamGrant) {
				grants = append(grants, items...)
			})
			if err != nil {
				if entra.Denied(err) {
					p.gap(GapTeamsConsents, gapCode(err), reason)
					return
				}
				if ctx.Err() != nil {
					return
				}
				// One team that cannot be read, gone or failing, does not cost
				// the others: it is counted, and said.
				skipped++
				continue
			}
			if capped {
				skipped++
			}
			for _, g := range grants {
				appID := p.agentApp(g.ClientAppID, g.ClientID)
				if appID == "" || g.Permission == "" {
					continue
				}
				p.add(appID, "rsc:"+g.Permission)
			}
		}
		next = teams.NextLink
	}
	if more {
		p.gap(GapTeamsBacklog, connector.CodeLimitReached, "The tenant has more than two thousand teams; consents on teams past the first two thousand are not seen.")
	}
	p.out.Read++
}

// agentApp finds which known agent a consent is for. Graph documents
// clientAppId and clientId the wrong way round in places, so either may hold
// the app's id.
func (p *pass) agentApp(ids ...string) string {
	for _, id := range ids {
		id = strings.ToLower(id)
		if _, ok := p.agents[id]; ok {
			return id
		}
		if !guidShape.MatchString(id) {
			continue
		}
		if m, ok := p.bundle.MatchGrant(signatures.Grant{Provider: entra.Provider, ClientID: id}); ok {
			p.match[id] = m
			return id
		}
	}
	return ""
}
