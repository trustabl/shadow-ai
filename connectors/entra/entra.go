package entra

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Provider is this connector's provider name, and its id.
const Provider = "entra"

// The names of the gaps this connector reports.
const (
	GapGrants         = "entra-grants"
	GapGrantsBacklog  = "entra-grants-backlog"
	GapApps           = "entra-apps"
	GapUsers          = "entra-users"
	GapSignIns        = "entra-sign-ins"
	GapSignInsLicence = "entra-sign-ins-licence"
	GapSignInsBacklog = "entra-sign-ins-backlog"
)

const (
	licenceErrorCode = "Authentication_RequestFromNonPremiumTenantOrB2CTenant"
	graphAppID       = "00000003-0000-0000-c000-000000000000"
	defaultLoginURL  = "https://login.microsoftonline.com"
	defaultGraphURL  = "https://graph.microsoft.com/v1.0"

	apiLogin = "entra-login"
	apiGraph = "graph"

	signInLookback = 7 * 24 * time.Hour
	// signInLatency is how late a sign-in can reach the log. Each pass reads
	// back at least this far, and what it reads twice it stores once.
	signInLatency      = 2 * time.Hour
	signInPagesPerPass = 50
	maxGrantPages      = 200
)

// Connector reads an Entra tenant.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

var (
	tenantShape = regexp.MustCompile(`^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+)$`)
	guidShape   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	secretShape = regexp.MustCompile(`^[\x21-\x7e]{16,256}$`)
)

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:   Provider,
		Name: "Microsoft Entra ID",
		Roles: []connector.Role{
			connector.RoleFound, connector.RoleIdentity, connector.RoleAccess,
		},
		Category: connector.CategoryIdentity,
		Free:     true,
		Mode:     connector.ModeIncremental,
		Spec:     spec(),
		Probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "az"},
			{Kind: connector.ProbeFile, Name: "~/.azure/azureProfile.json"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_ENTRA_TENANT_ID"},
			{Kind: connector.ProbeEnv, Name: "AZURE_TENANT_ID"},
		},
		Gaps:     []string{"entra-non-interactive-sign-ins"},
		SideGaps: []string{connector.GapRecordsLeftOut},
		Budgets: []connector.Budget{
			{API: apiLogin, Requests: 10},
			{API: apiGraph, Requests: 5000},
		},
	}
}

func spec() connector.Spec {
	return connector.Spec{
		Settings: []connector.Field{
			{Name: "tenant_id", Required: true, Check: func(v string) string {
				if !tenantShape.MatchString(v) {
					return "must be the tenant's ID (a GUID) or its primary domain, in lowercase"
				}
				return ""
			}},
			{Name: "client_id", Check: func(v string) string {
				if !guidShape.MatchString(v) {
					return "must be the app registration's Application (client) ID"
				}
				return ""
			}},
		},
		Credentials: []connector.CredentialForm{
			{Name: "client_secret", Fields: []connector.Field{{Name: "client_secret", Required: true, Check: func(v string) string {
				if !secretShape.MatchString(v) {
					return "must be the app registration's client secret value"
				}
				return ""
			}}}},
			{Name: "access_token", Fields: []connector.Field{{Name: "access_token", Required: true, Check: func(v string) string {
				if !validToken(v) {
					return "must be a Microsoft Graph access token"
				}
				return ""
			}}}},
		},
		FormSettings:    map[string][]string{"client_secret": {"client_id"}},
		AddressSettings: []string{"tenant_id"},
		Requirements: []string{
			"Either an app registration in the tenant with a client secret, given these Microsoft Graph application permissions by an admin: Directory.Read.All, Application.Read.All, User.Read.All and AuditLog.Read.All.",
			"Or a Microsoft Graph access token, such as the one az account get-access-token --resource-type ms-graph prints. It carries only the signed-in person's own rights, so the pass reads only what that person may, and it expires within the hour.",
			"Sign-in logs need Microsoft Entra ID P1 or P2. Without either, grants are still read and the report names sign-ins as not read.",
			"Graph's v1.0 sign-in log holds interactive sign-ins only, and a run reads the last 7 days.",
		},
		Permissions: []string{"Directory.Read.All", "Application.Read.All", "User.Read.All", "AuditLog.Read.All"},
	}
}

// cursor is where the last pass stopped: the time of the newest sign-in read.
type cursor struct {
	SignInsSince string `json:"sign_ins_since,omitempty"`
}

type page[T any] struct {
	Value    []T    `json:"value"`
	NextLink string `json:"@odata.nextLink"`
}

type grant struct {
	ClientID    string `json:"clientId"`
	ConsentType string `json:"consentType"`
	PrincipalID string `json:"principalId"`
	ResourceID  string `json:"resourceId"`
	Scope       string `json:"scope"`
}

type servicePrincipal struct {
	ID          string `json:"id"`
	AppID       string `json:"appId"`
	DisplayName string `json:"displayName"`
}

type user struct {
	UserPrincipalName string `json:"userPrincipalName"`
	Mail              string `json:"mail"`
}

type signIn struct {
	CreatedDateTime   string `json:"createdDateTime"`
	UserPrincipalName string `json:"userPrincipalName"`
	AppID             string `json:"appId"`
	AppDisplayName    string `json:"appDisplayName"`
	Status            struct {
		ErrorCode int `json:"errorCode"`
	} `json:"status"`
}

// pass holds what one pass has read so far.
type pass struct {
	in     connector.Input
	log    *slog.Logger
	graph  string
	tenant string
	token  string
	bundle *signatures.Bundle
	sink   *idkit.Sink
	out    *connector.Output

	sps map[string]*servicePrincipal // by object id; nil when unreadable
	// spStop is the gap code once service principals can no longer be read:
	// after one refusal the rest would be refused too.
	spStop    string
	users     map[string]string // object id to address, "" when unknown
	usersStop bool
}

// Detect finds a credential in Azure's own variables or the Azure CLI's session.
func (c *Connector) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	return FindCredential(ctx, env)
}

// Sync does one pass.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	bundle, err := idkit.Bundle(in)
	if err != nil {
		return nil, err
	}
	graph := GraphBase(in)
	if graph == "" {
		return nil, connector.Problemf(connector.CodeProviderError, "the Microsoft Graph address is not usable")
	}
	tenant := strings.ToLower(in.Settings["tenant_id"])
	p := &pass{
		in:     in,
		log:    idkit.Logger(in.Log),
		graph:  graph,
		tenant: tenant,
		bundle: bundle,
		sink:   &idkit.Sink{Provider: Provider, ClientNamespace: "entra", Role: connector.RoleFound, Grants: true, People: true},
		out:    &connector.Output{},
		sps:    map[string]*servicePrincipal{},
		users:  map[string]string{},
	}
	if p.token, err = GraphToken(ctx, in); err != nil {
		return nil, err
	}
	p.observeGrants(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.observeSignIns(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.out.Observations = p.sink.Observations()
	return p.out, nil
}

// GraphToken is the bearer token a pass reads Microsoft Graph with. A pass given
// an access token uses it as it is. Otherwise it asks the tenant's token
// endpoint for an app-only token, with the client secret. It is shared with the
// Microsoft 365 connector.
func GraphToken(ctx context.Context, in connector.Input) (string, error) {
	if tok := in.Credential["access_token"]; tok != "" {
		return tok, nil
	}
	if in.Settings["client_id"] == "" || in.Credential["client_secret"] == "" {
		return "", connector.Problemf(connector.CodeNotConnected, "a client ID and a client secret, or an access token, are needed")
	}
	login, err := in.Client.BaseURL(in.Endpoint("entra-login", defaultLoginURL))
	if err != nil {
		return "", connector.Problemf(connector.CodeProviderError, "the Microsoft sign-in address is not usable")
	}
	tokenURL := login.String() + "/" + url.PathEscape(strings.ToLower(in.Settings["tenant_id"])) + "/oauth2/v2.0/token"
	resp, err := in.Client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			Method: http.MethodPost, URL: tokenURL, Template: "/{tenant}/oauth2/v2.0/token", API: apiLogin, SignIn: true,
			Form: url.Values{
				"client_id":     {in.Settings["client_id"]},
				"client_secret": {in.Credential["client_secret"]},
				"scope":         {"https://graph.microsoft.com/.default"},
				"grant_type":    {"client_credentials"},
			},
		}, nil
	})
	if err != nil {
		if connector.IsStatus(err, http.StatusBadRequest, http.StatusUnauthorized) {
			code := connector.CodeOf(err)
			if code == "" {
				code = "no error code"
			}
			return "", connector.Problemf(connector.CodeCredentialRefused, "Entra refused the app's credentials (%s)", code)
		}
		return "", err
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(resp.Body, &body) != nil || body.AccessToken == "" {
		return "", connector.Problemf(connector.CodeProviderError, "Entra's token answer was not the JSON its API documents")
	}
	return body.AccessToken, nil
}

// GraphBase is the base URL of Microsoft Graph v1.0 for in, or the stand-in's in
// a test. It is "" when the configured address is not one the client may use.
func GraphBase(in connector.Input) string {
	if in.Client == nil {
		return ""
	}
	u, err := in.Client.BaseURL(in.Endpoint("entra-graph", defaultGraphURL))
	if err != nil {
		return ""
	}
	return u.String()
}

// Denied reports a refusal of a Graph read that a credential's rights explain:
// a 401 (the token is not taken), a 403, or Graph's Authorization_RequestDenied.
func Denied(err error) bool {
	return connector.IsStatus(err, http.StatusUnauthorized, http.StatusForbidden) ||
		connector.CodeOf(err) == "Authorization_RequestDenied"
}

// denialCode is the gap code of a refusal that Denied reports: credential_refused
// for a 401, missing_permission for the rest.
func denialCode(err error) string {
	if connector.IsStatus(err, http.StatusUnauthorized) {
		return connector.CodeCredentialRefused
	}
	return connector.CodeMissingPermission
}

// gapCode is the code of a gap a failed read leaves.
func gapCode(err error) string {
	if Denied(err) {
		return denialCode(err)
	}
	return idkit.ReadCode(err)
}

func (p *pass) header() http.Header {
	return http.Header{"Authorization": {"Bearer " + p.token}}
}

// get reads one Graph URL. A next link is followed only on Graph's own host.
func (p *pass) get(ctx context.Context, rawURL, template string, out any) error {
	if !connector.SameOrigin(p.graph, rawURL) {
		return connector.Problemf(connector.CodeProviderError, "Graph's next page pointed at another host, which was not followed")
	}
	_, err := p.in.Client.GetJSON(ctx, connector.Request{URL: rawURL, Template: template, API: apiGraph, Header: p.header()}, out)
	return err
}

func (p *pass) gap(name, code, sentence string) {
	idkit.Gap(p.out, p.log, name, code, sentence)
}

// observeGrants reads every delegated grant and keeps those of known agents.
func (p *pass) observeGrants(ctx context.Context) {
	var grants []grant
	next := p.graph + "/oauth2PermissionGrants"
	for i := 0; next != ""; i++ {
		if i == maxGrantPages {
			p.gap(GapGrantsBacklog, connector.CodeLimitReached, "The tenant holds more delegated grants than one pass reads, so some agents people granted access are not seen.")
			break
		}
		var pg page[grant]
		if err := p.get(ctx, next, "/oauth2PermissionGrants", &pg); err != nil {
			p.gap(GapGrants, gapCode(err), "The credential could not read delegated permission grants (Directory.Read.All) past the pages already read, so some agents people granted access are not seen.")
			if ctx.Err() != nil || i == 0 {
				return
			}
			break
		}
		p.out.Read += len(pg.Value)
		grants = append(grants, pg.Value...)
		next = pg.NextLink
	}
	type key struct{ appID, person string }
	type acc struct {
		match       signatures.GrantMatch
		principalID string
		scopes      map[string]bool
	}
	gathered := map[key]*acc{}
	for _, g := range grants {
		sp := p.servicePrincipal(ctx, g.ClientID)
		if sp == nil {
			continue
		}
		m, ok := p.bundle.MatchGrant(signatures.Grant{Provider: Provider, ClientID: sp.AppID, Name: sp.DisplayName})
		if !ok {
			continue
		}
		person := ""
		if g.ConsentType == "Principal" {
			if person = p.person(ctx, g.PrincipalID); person == "" {
				p.out.LeaveOut()
				continue
			}
		}
		k := key{strings.ToLower(sp.AppID), person}
		a := gathered[k]
		if a == nil {
			a = &acc{match: m, scopes: map[string]bool{}}
			if person != "" {
				a.principalID = strings.ToLower(g.PrincipalID)
			}
			gathered[k] = a
		}
		resource := p.servicePrincipal(ctx, g.ResourceID)
		if resource == nil && p.spStop != "" {
			// Which API the scopes are for is not known, so none is written.
			continue
		}
		for _, s := range strings.Fields(g.Scope) {
			a.scopes[qualify(resource, s)] = true
		}
	}
	if p.spStop != "" {
		p.gap(GapApps, p.spStop, "The credential could not read all service principals (Application.Read.All), so a grant cannot always be tied to an agent.")
	}
	p.out.Read++
	keys := make([]key, 0, len(gathered))
	for k := range gathered {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].appID+"\x00"+keys[i].person < keys[j].appID+"\x00"+keys[j].person
	})
	now := idkit.UTCSecond(p.in.Now)
	for _, k := range keys {
		a := gathered[k]
		all := make([]string, 0, len(a.scopes))
		for s := range a.scopes {
			all = append(all, s)
		}
		sort.Strings(all)
		scopes, left := schema.ValidScopes(all)
		if left > 0 {
			p.out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
		}
		evidence := schema.Evidence{"kind": "oauth_grant", "provider": Provider, "client_id": k.appID}
		if len(scopes) > 0 {
			evidence["scopes"] = scopes
		}
		o := schema.Observation{
			Kind:       schema.KindAgent,
			Source:     "idp:entra-" + p.tenant,
			ObservedAt: now,
			Layer:      4,
			AgentType:  "personal_agent",
			Name:       a.match.Agent.Name,
			Confidence: a.match.Confidence,
			Evidence:   evidence,
		}
		x := idkit.Extra{App: a.match.Agent.Name}
		if k.person == "" {
			// An admin's consent for everyone: the agent as the tenant holds it.
			// It names nobody, and the pass does not read who owns the app.
			o.Fingerprint = "platform:entra:" + k.appID
			p.out.OwnerNotRead = append(p.out.OwnerNotRead, o.Fingerprint)
			o.Name = a.match.Agent.Name + " (admin consent for everyone)"
			x.AdminConsent = true
		} else {
			o.Fingerprint = "oauth:" + k.appID + ":" + k.person
			o.Person = k.person
			x.PersonEvidence = schema.Evidence{"kind": "api_record", "provider": Provider, "endpoint": "/oauth2PermissionGrants"}
			if a.principalID != "" {
				x.PersonKeys = []string{"entra-object:" + a.principalID}
			}
		}
		p.sink.Add(o, x)
	}
}

// qualify writes a scope so it says which API it is for: a Microsoft Graph scope
// as it is, any other with the API's app id in front, so two APIs' User.Read are
// not one.
func qualify(resource *servicePrincipal, scope string) string {
	if resource == nil || resource.AppID == graphAppID {
		return scope
	}
	return resource.AppID + "/" + scope
}

// servicePrincipal reads one service principal by object id, once a pass. nil
// means it could not be read, and the pass notes why.
func (p *pass) servicePrincipal(ctx context.Context, id string) *servicePrincipal {
	if sp, seen := p.sps[id]; seen {
		return sp
	}
	p.sps[id] = nil
	if !guidShape.MatchString(id) || p.spStop != "" {
		return nil
	}
	var sp servicePrincipal
	if err := p.get(ctx, p.graph+"/servicePrincipals/"+id+"?$select=id,appId,displayName", "/servicePrincipals/{id}", &sp); err != nil {
		if !connector.IsStatus(err, http.StatusNotFound) {
			p.spStop = gapCode(err)
		}
		return nil
	}
	p.out.Read++
	p.sps[id] = &sp
	return &sp
}

// person reads the address of the user with object id, once a pass, or "" if it
// cannot: the user is gone, the credential may not read users, or the name is
// not an address the schema takes.
func (p *pass) person(ctx context.Context, id string) string {
	if address, seen := p.users[id]; seen {
		return address
	}
	p.users[id] = ""
	if !guidShape.MatchString(id) || p.usersStop {
		return ""
	}
	var u user
	if err := p.get(ctx, p.graph+"/users/"+id+"?$select=userPrincipalName,mail", "/users/{id}", &u); err != nil {
		if !connector.IsStatus(err, http.StatusNotFound) {
			p.usersStop = true
			p.gap(GapUsers, gapCode(err), "The credential could not read users (User.Read.All), so a grant a person gave cannot be tied to them.")
		}
		return ""
	}
	p.out.Read++
	address := strings.ToLower(u.UserPrincipalName)
	if !schema.ValidAddress(address) {
		address = strings.ToLower(u.Mail)
	}
	if !schema.ValidAddress(address) {
		return ""
	}
	p.users[id] = address
	return address
}

// observeSignIns reads the interactive sign-ins and keeps the successful ones
// to known agents: one observation per person and app, at their latest
// sign-in. Given a cursor, it reads on from it, oldest first. Without one, it
// reads the last 7 days in Graph's own order, newest first, so a pass that
// stops at its budget leaves out the oldest sign-ins, never the newest.
func (p *pass) observeSignIns(ctx context.Context) {
	var cur cursor
	_ = json.Unmarshal([]byte(p.in.Cursor), &cur)
	since := p.in.Now.Add(-signInLookback)
	resumed := false
	if t, err := time.Parse(time.RFC3339, cur.SignInsSince); err == nil && t.After(since) {
		since, resumed = t, true
	}
	q := url.Values{
		"$filter": {"createdDateTime ge " + since.UTC().Format(time.RFC3339)},
		"$top":    {"1000"},
	}
	if resumed {
		q.Set("$orderby", "createdDateTime asc")
	}
	next := p.graph + "/auditLogs/signIns?" + q.Encode()
	type key struct{ appID, person string }
	type acc struct {
		match signatures.GrantMatch
		last  time.Time
	}
	gathered := map[key]*acc{}
	newest := since
	more := false
	failed := false
	pages := 0
	for i := 0; next != ""; i++ {
		if i == signInPagesPerPass {
			more = true
			break
		}
		var pg page[signIn]
		if err := p.get(ctx, next, "/auditLogs/signIns", &pg); err != nil {
			if connector.CodeOf(err) == licenceErrorCode {
				p.out.Cursor = p.in.Cursor
				p.gap(GapSignInsLicence, connector.CodeNotLicensed, "Entra sign-in logs need Microsoft Entra ID P1 or P2, which this tenant does not have, so agents seen only in sign-ins are not found.")
				return
			}
			p.gap(GapSignIns, gapCode(err), "The credential could not read sign-in logs (AuditLog.Read.All), so agents seen only in sign-ins are not found.")
			if pages == 0 || ctx.Err() != nil {
				p.out.Cursor = p.in.Cursor
				return
			}
			failed = true
			break
		}
		pages++
		p.out.Read += len(pg.Value)
		for _, s := range pg.Value {
			at, err := time.Parse(time.RFC3339Nano, s.CreatedDateTime)
			if err != nil {
				continue
			}
			at = at.UTC().Truncate(time.Second)
			if at.After(newest) {
				newest = at
			}
			if s.Status.ErrorCode != 0 {
				continue
			}
			m, ok := p.bundle.MatchGrant(signatures.Grant{Provider: Provider, ClientID: s.AppID, Name: s.AppDisplayName})
			if !ok || !guidShape.MatchString(s.AppID) {
				continue
			}
			person := strings.ToLower(s.UserPrincipalName)
			if !schema.ValidAddress(person) {
				p.out.LeaveOut()
				continue
			}
			k := key{strings.ToLower(s.AppID), person}
			if a := gathered[k]; a == nil || at.After(a.last) {
				gathered[k] = &acc{match: m, last: at}
			}
		}
		next = pg.NextLink
	}
	if !failed {
		p.out.Read++
	}
	if more {
		left := "the oldest are not seen"
		if resumed {
			left = "the rest are not seen"
		}
		p.gap(GapSignInsBacklog, connector.CodeLimitReached, "Entra holds more sign-ins than one pass reads, so "+left+".")
	}
	switch {
	case resumed && (more || failed):
		// Read oldest first from the cursor: the next pass goes on from the
		// newest sign-in this one read.
	case failed:
		// Read newest first and stopped before the oldest: the next pass reads
		// the 7 days again.
		p.out.Cursor = p.in.Cursor
		newest = time.Time{}
	default:
		// Read to the end, or newest first up to the budget: the next pass
		// reads back as far as a sign-in can arrive late, even past the newest
		// one this pass saw, since one older than that may not have reached
		// the log yet. What it reads twice it stores once.
		newest = p.in.Now.Add(-signInLatency).UTC().Truncate(time.Second)
	}
	if !newest.IsZero() {
		b, _ := json.Marshal(cursor{SignInsSince: newest.UTC().Format(time.RFC3339)})
		p.out.Cursor = string(b)
	}
	keys := make([]key, 0, len(gathered))
	for k := range gathered {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].appID+"\x00"+keys[i].person < keys[j].appID+"\x00"+keys[j].person
	})
	for _, k := range keys {
		a := gathered[k]
		p.sink.Add(schema.Observation{
			Kind:        schema.KindAgent,
			Source:      "idp:entra-" + p.tenant,
			ObservedAt:  idkit.UTCSecond(a.last),
			Layer:       4,
			AgentType:   "personal_agent",
			Name:        a.match.Agent.Name,
			Fingerprint: "oauth:" + k.appID + ":" + k.person,
			Confidence:  a.match.Confidence,
			Evidence:    schema.Evidence{"kind": "log_event", "provider": Provider, "event": "signIn"},
			Person:      k.person,
		}, idkit.Extra{App: a.match.Agent.Name})
	}
}

// validToken reports whether v looks like an access token: 20 to 16384 visible
// ASCII characters. Go's regexp stops at a thousand repeats, so it is a loop.
func validToken(v string) bool {
	if len(v) < 20 || len(v) > 16384 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}
