// Package agent365 is the connector for the agents Microsoft lists for a
// tenant: the Agent 365 registry, every agent available in the tenant whatever
// built it, and Microsoft Entra Agent ID, every agent with an agent identity.
// Both are read through Microsoft Graph in one pass, so an agent both list is
// one record, and a Copilot Studio agent the copilot-studio connector found in
// the same run keeps its record.
//
// What is kept: each agent's name, the platform that built it, who published it
// (Microsoft, a partner, the organization, or its creator sharing it), the
// channels it reaches, its versions and status, and its agent identity and
// blueprint. The owners the registry names, and the owners and sponsors of its
// agent identity, are tied to it as people, so an agent can be given an owner.
// Never its description, instructions, conversation starters or element
// definitions: the registry offers them, and they are the customer's.
package agent365

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID is the connector's id.
const ID = "agent-365"

// The platforms of the records this writes.
const (
	// PlatformRegistry is an agent only the registry names.
	PlatformRegistry = "agent-365"
	// PlatformIdentity is an agent known by its Entra agent identity.
	PlatformIdentity = "entra-agent-id"
	// PlatformCopilotStudio is the copilot-studio connector's: a registry agent
	// that is one of its agents takes its record.
	PlatformCopilotStudio = "copilot-studio"
)

// The gaps this connector names.
const (
	// GapUnlicensed: the registry refused, because the tenant has no Microsoft
	// Agent 365 licence (it comes with Microsoft 365 E7), the app lacks
	// CopilotPackages.Read.All, or the cloud does not offer it. Agents are then
	// read from Entra Agent ID alone.
	GapUnlicensed = "agent-365-unlicensed"
	// GapRegistryUnread: the registry failed this pass for another reason.
	GapRegistryUnread = "agent-365-unread"
	// GapDetailsUnread: a package's details failed, so its bot, and with it its
	// Copilot Studio record, and the owners the registry names for it are unknown
	// this pass.
	GapDetailsUnread = "package-details-unread"
	// GapIdentitiesUnread: Entra Agent ID refused (no AgentIdentity.Read.All) or
	// failed this pass.
	GapIdentitiesUnread = "agent-identities-unread"
	// GapWithoutIdentity: an agent with no Entra agent identity, for which the
	// registry names no owner either, has no owner this can name. None of the
	// agents without one is seen at all while the registry is unread.
	GapWithoutIdentity = "agents-without-identity"
	// GapOwnersUnread and GapSponsorsUnread: an identity's owners or sponsors
	// could not be read. Microsoft documents only AgentIdentity.ReadWrite.All
	// for sponsors, which a read-only app should not be given.
	GapOwnersUnread   = "owners-unread"
	GapSponsorsUnread = "sponsors-unread"
	// GapStudioPending: registry agents built with Copilot Studio that the
	// copilot-studio connector did not find. They join its records once it
	// does, rather than make records of their own that would outlive the join.
	GapStudioPending = "copilot-studio-agents-pending"
	// GapStudioAmbiguous: a registry agent names a Copilot Studio bot that the
	// copilot-studio connector found in more than one environment, so the join
	// would be a guess. The registry agent keeps its own record.
	GapStudioAmbiguous = "copilot-studio-agents-ambiguous"
	// GapUnreadable: an entry Graph sent that this could not read at all.
	GapUnreadable = "entries-unreadable"
	// GapOverLimit: more agents, identities or owners than one pass reads.
	GapOverLimit = "agents-over-limit"
	// GapPeopleWithoutAddress: Graph did not give a person's mail or user name,
	// as for an app without User.ReadBasic.All, so an owner or a sponsor is not
	// named.
	GapPeopleWithoutAddress = "people-without-address"
	// GapRegistryUnknown: a registry entry whose element types and governance
	// metadata this does not know, so whether it is an agent is unknown.
	GapRegistryUnknown = "registry-entries-unknown"
	// GapRegistryTools: the registry lists MCP servers and skills only when a
	// filter asks for them, and this does not. Every run has it.
	GapRegistryTools = "registry-tools"
)

const (
	layer      = 3
	agentType  = "builder_agent"
	confidence = 100
	source     = "platform:" + PlatformRegistry
	// lag: Microsoft states no delay for the registry. Its admin center's risk
	// signals run up to an hour behind, and a pass is read as that late.
	lag           = time.Hour
	maxAgents     = 1000 // registry agents a pass reads
	maxIdentities = 1000
	maxUsers      = 1000 // registry owners a pass turns into addresses
	maxPeople     = 10   // people tied to one agent
	maxListed     = 100
	readers       = 8
)

// DefaultLoginURL and DefaultGraphURL are Microsoft's public cloud.
const (
	DefaultLoginURL = "https://login.microsoftonline.com"
	DefaultGraphURL = "https://graph.microsoft.com"
)

var guidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// checkGUID says what is wrong with a tenant id, or "".
func checkGUID(v string) string {
	if !guidShape.MatchString(strings.ToLower(strings.TrimSpace(v))) {
		return "must be a tenant id, a GUID"
	}
	return ""
}

// Connector reads the registry and Entra Agent ID.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// spec is what the connector takes.
func spec() connector.Spec {
	return connector.Spec{
		Settings: []connector.Field{
			{Name: "tenant_id", Check: checkGUID},
			{Name: "client_id"},
		},
		Credentials: []connector.CredentialForm{
			{Name: "client_secret", Fields: []connector.Field{{Name: "client_secret", Required: true}}},
			{Name: "access_token", Fields: []connector.Field{{Name: "access_token", Required: true}}},
		},
		FormSettings:    map[string][]string{"client_secret": {"tenant_id", "client_id"}},
		AddressSettings: []string{"tenant_id"},
		Requirements:    []string{"Microsoft 365 tenant, with Microsoft Agent 365 for its registry"},
		Permissions: []string{
			"an app registration with the application permissions CopilotPackages.Read.All, AgentIdentity.Read.All and User.ReadBasic.All, or the Microsoft Graph access token of an az session",
		},
	}
}

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Microsoft Agent 365",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity},
		Category: connector.CategoryIdentity,
		Mode:     connector.ModeSnapshot,
		// An admin can block an agent there, whatever built it, and an agent identity in Entra.
		GovernsAgents: true,
		Spec:          spec(),
		Gaps:          []string{GapRegistryTools},
		Probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "az"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_ENTRA_TENANT_ID"},
		},
		Needs: []string{connector.NeedPlatform(PlatformCopilotStudio)},
	}
}

// tally is what a pass met besides agents: gaps, and how many values or
// entries it left out.
type tally struct {
	mu         sync.Mutex
	gaps       map[string]string
	leftOut    int
	unreadable int
}

// gap names a gap. The first reason for a name stays.
func (t *tally) gap(name, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.gaps[name]; !ok {
		t.gaps[name] = reason
	}
}

func (t *tally) left(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.leftOut += n
}

func (t *tally) skip() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.unreadable++
}

// pass is one pass's reader.
type pass struct {
	tenant string
	graph  *graph
	// studio maps a Copilot Studio bot id to its <environment>/<bot id> ids, as
	// the run found them: one for each environment the bot is in.
	studio map[string][]string
	// studioAmbiguous says a registry agent named a bot found in more than one
	// environment.
	studioAmbiguous bool
	// studioSynced says the copilot-studio connector read in this run, so a
	// Copilot Studio agent waits for its record rather than making its own.
	studioSynced bool
	// users maps the id of a registry owner to their address.
	users map[string]string
}

func newPass(in connector.Input) (*pass, error) {
	tenant := strings.ToLower(strings.TrimSpace(in.Settings["tenant_id"]))
	if tenant != "" && !guidShape.MatchString(tenant) {
		return nil, connector.Problemf(connector.CodeNotConnected, "settings.tenant_id is not a tenant id")
	}
	graphBase, err := in.Client.BaseURL(in.Endpoint("graph", DefaultGraphURL))
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the Graph address is not one to read: %v", err)
	}
	var tok tokenSource
	switch connector.FormOf(spec(), in.Credential) {
	case "client_secret":
		clientID := strings.TrimSpace(in.Settings["client_id"])
		if tenant == "" || clientID == "" {
			return nil, connector.Problemf(connector.CodeNotConnected, "settings.tenant_id and settings.client_id are required with a client secret")
		}
		login, err := in.Client.BaseURL(in.Endpoint("login", DefaultLoginURL))
		if err != nil {
			return nil, connector.Problemf(connector.CodeNotConnected, "the login address is not one to read: %v", err)
		}
		tok = &clientCredentials{client: in.Client, tokenURL: login.String() + "/" + url.PathEscape(tenant) + "/oauth2/v2.0/token",
			template: "/{id}/oauth2/v2.0/token", clientID: clientID, secret: in.Credential["client_secret"],
			scope: DefaultGraphURL + "/.default", now: time.Now}
	case "access_token":
		tok = staticToken(strings.TrimSpace(in.Credential["access_token"]))
	default:
		return nil, connector.Problemf(connector.CodeNotConnected, "credential is missing or is neither a client secret nor an access token")
	}
	p := &pass{tenant: tenant, graph: &graph{client: in.Client, base: graphBase, token: tok}, studio: map[string][]string{}}
	if in.Run != nil {
		p.studioSynced = in.Run.Synced(PlatformCopilotStudio)
		for _, id := range in.Run.PlatformIDs(PlatformCopilotStudio) {
			if _, bot, ok := strings.Cut(id, "/"); ok && bot != "" {
				b := strings.ToLower(bot)
				if !slices.Contains(p.studio[b], id) {
					p.studio[b] = append(p.studio[b], id)
				}
			}
		}
	}
	return p, nil
}

// refused is a source that answered that this app may not read it.
func refused(err error, codes ...int) bool { return connector.IsStatus(err, codes...) }

func isToken(err error) bool {
	var tf *tokenFailure
	return errors.As(err, &tf)
}

// Sync reads both sources once and reports every agent they name. A source that
// refuses or fails is a gap, and the other is still reported; a pass where
// neither could be read, or the token was refused, fails.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	log := in.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	p, err := newPass(in)
	if err != nil {
		return nil, err
	}
	t := &tally{gaps: map[string]string{}}
	identities, idErr := p.readIdentities(ctx, t)
	if isToken(idErr) {
		return nil, idErr
	}
	switch {
	case idErr == nil:
	case refused(idErr, http.StatusUnauthorized, http.StatusForbidden):
		t.gap(GapIdentitiesUnread, platform.GapReason(idErr))
	default:
		log.Warn("agent365: Entra Agent ID was not read this pass", "code", connector.ProblemOf(idErr).Code)
		t.gap(GapIdentitiesUnread, platform.GapReason(idErr))
	}
	packages, pkgErr := p.readPackages(ctx, t, log)
	if isToken(pkgErr) {
		return nil, pkgErr
	}
	registryRead := pkgErr == nil
	switch {
	case pkgErr == nil:
	case refused(pkgErr, http.StatusForbidden, http.StatusNotFound):
		t.gap(GapUnlicensed, connector.CodeNotLicensed)
	case refused(pkgErr, http.StatusUnauthorized):
		t.gap(GapUnlicensed, platform.GapReason(pkgErr))
	default:
		log.Warn("agent365: the Agent 365 registry was not read this pass", "code", connector.ProblemOf(pkgErr).Code)
		t.gap(GapRegistryUnread, platform.GapReason(pkgErr))
	}
	// A pass that ran out of time after it read something reports that: the
	// Runner adds its own timeout gap to a pass that returns no error.
	if err := ctx.Err(); err != nil && p.graph.read.Load() == 0 {
		return nil, err
	}
	if ctx.Err() == nil && idErr != nil && pkgErr != nil && !refused(idErr, http.StatusUnauthorized, http.StatusForbidden) &&
		!refused(pkgErr, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound) {
		return nil, errors.Join(idErr, pkgErr)
	}
	agents := p.reconcile(packages, identities, t)
	if p.studioAmbiguous {
		t.gap(GapStudioAmbiguous, connector.CodePartial)
	}
	if !registryRead {
		t.gap(GapWithoutIdentity, connector.CodeNotVisible)
	}
	out := &connector.Output{Lag: lag}
	for _, a := range agents {
		obs, dropped := a.observations(in.Now)
		if a.ownedByGroup() && obs[0].Person == "" {
			out.OwnerNotRead = append(out.OwnerNotRead, a.fingerprint)
		}
		out.Observations = append(out.Observations, obs...)
		t.left(dropped)
		if !a.namesRuntime() {
			out.RuntimeNotNamed = append(out.RuntimeNotNamed, a.fingerprint)
		}
	}
	if t.leftOut > 0 {
		t.gap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	if t.unreadable > 0 {
		t.gap(GapUnreadable, connector.CodePartial)
	}
	for name, reason := range t.gaps {
		out.AddGap(name, reason)
	}
	out.Read = int(p.graph.read.Load())
	log.Info("agent365 read", "observations", len(out.Observations), "read", out.Read, "gaps", len(out.Gaps))
	return out, nil
}

// identity is an Entra agent identity, and the people its owners and sponsors
// are.
type identity struct {
	ID                  flexString `json:"id"`
	AppID               flexString `json:"appId"`
	DisplayName         flexString `json:"displayName"`
	BlueprintID         flexString `json:"agentIdentityBlueprintId"`
	AccountEnabled      flexBool   `json:"accountEnabled"`
	DisabledByMicrosoft flexString `json:"disabledByMicrosoftStatus"`
	people              map[string]map[string]bool
	// grouped says a group owns or sponsors it.
	grouped bool
	linked  bool
}

func (i *identity) id() string { return strings.ToLower(string(i.ID)) }

func (i *identity) state() string {
	if d := string(i.DisabledByMicrosoft); d != "" && d != "NotDisabled" {
		return "disabled-by-microsoft"
	}
	if i.AccountEnabled.set && !i.AccountEnabled.value {
		return "disabled"
	}
	return "enabled"
}

// directoryObject is an owner or a sponsor, or a user. Only a user is a person.
type directoryObject struct {
	Type flexString `json:"@odata.type"`
	Mail flexString `json:"mail"`
	UPN  flexString `json:"userPrincipalName"`
}

// address is a user's address, and whether the object was a user at all.
func (d directoryObject) address() (string, bool) {
	if string(d.Type) != "#microsoft.graph.user" {
		return "", false
	}
	return d.mailOrName(), true
}

// mailOrName is a user's address the report takes, or "".
func (d directoryObject) mailOrName() string {
	for _, a := range []flexString{d.Mail, d.UPN} {
		if s := strings.ToLower(strings.TrimSpace(string(a))); schema.ValidPerson(s) {
			return s
		}
	}
	return ""
}

// hidden says Graph gave neither a mail nor a user name, as it does for a person
// the app may not read.
func (d directoryObject) hidden() bool {
	return strings.TrimSpace(string(d.Mail)) == "" && strings.TrimSpace(string(d.UPN)) == ""
}

const identitiesPath = "/v1.0/servicePrincipals/microsoft.graph.agentIdentity"

// readIdentities lists the tenant's agent identities, then each one's owners
// and sponsors, a few at once.
func (p *pass) readIdentities(ctx context.Context, t *tally) ([]*identity, error) {
	var ids []*identity
	q := url.Values{"$select": {"id,appId,displayName,agentIdentityBlueprintId,accountEnabled,disabledByMicrosoftStatus"}, "$top": {"100"}}
	over, err := p.graph.list(ctx, identitiesPath, identitiesPath, q, maxIdentities, func(raw json.RawMessage) bool {
		var i identity
		if json.Unmarshal(raw, &i) != nil || !guidShape.MatchString(i.id()) {
			t.skip()
			return false
		}
		i.people = map[string]map[string]bool{}
		ids = append(ids, &i)
		return true
	})
	if err != nil {
		return nil, err
	}
	if over {
		t.gap(GapOverLimit, connector.CodeLimitReached)
	}
	var ownersRefused, sponsorsRefused atomic.Bool
	var mu sync.Mutex
	var firstErr error
	work := make(chan *identity)
	var wg sync.WaitGroup
	for range min(readers, len(ids)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				for _, role := range []string{"owner", "sponsor"} {
					flag, gapName := &ownersRefused, GapOwnersUnread
					if role == "sponsor" {
						flag, gapName = &sponsorsRefused, GapSponsorsUnread
					}
					if flag.Load() {
						continue
					}
					path := "/v1.0/servicePrincipals/" + url.PathEscape(i.id()) + "/microsoft.graph.agentIdentity/" + role + "s"
					template := "/v1.0/servicePrincipals/{id}/microsoft.graph.agentIdentity/" + role + "s"
					more, err := p.graph.list(ctx, path, template, url.Values{"$select": {"id,mail,userPrincipalName"}}, maxListed, func(raw json.RawMessage) bool {
						var d directoryObject
						if json.Unmarshal(raw, &d) != nil {
							t.left(1)
							return true
						}
						a, user := d.address()
						switch {
						case a != "":
							mu.Lock()
							if i.people[a] == nil {
								i.people[a] = map[string]bool{}
							}
							i.people[a][role] = true
							mu.Unlock()
						case user && d.hidden():
							t.gap(GapPeopleWithoutAddress, connector.CodeMissingPermission)
						case user:
							t.left(1) // a person with no address the schema takes
						case string(d.Type) == "#microsoft.graph.group":
							mu.Lock()
							i.grouped = true
							mu.Unlock()
						}
						return true
					})
					if more {
						t.left(1)
					}
					switch {
					case refused(err, http.StatusUnauthorized, http.StatusForbidden):
						flag.Store(true)
						t.gap(gapName, platform.GapReason(err))
					case refused(err, http.StatusNotFound):
						// deleted since the list was read
					case err != nil:
						// One identity's list failing costs that list, not every identity.
						// Only a token that fails, or time that ends, fails the read.
						if isToken(err) || ctx.Err() != nil {
							mu.Lock()
							if firstErr == nil {
								firstErr = err
							}
							mu.Unlock()
							continue
						}
						t.gap(gapName, platform.GapReason(err))
					}
				}
			}
		}()
	}
	for _, i := range ids {
		work <- i
	}
	close(work)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return ids, nil
}

// pkg is one registry package: a copilotPackage, and the bot ids its details
// name. Every field is read leniently, so one value Graph spells oddly loses
// that value, not the agent.
type pkg struct {
	ID                 flexString  `json:"id"`
	DisplayName        flexString  `json:"displayName"`
	Type               flexString  `json:"type"`
	IsBlocked          flexBool    `json:"isBlocked"`
	SupportedHosts     flexStrings `json:"supportedHosts"`
	ElementTypes       flexStrings `json:"elementTypes"`
	Platform           flexString  `json:"platform"`
	Version            flexString  `json:"version"`
	ManifestID         flexString  `json:"manifestId"`
	AgentIdentityID    flexString  `json:"agentIdentityId"`
	AvailableTo        flexString  `json:"availableTo"`
	RequestStatus      flexString  `json:"requestStatus"`
	GovernanceMetadata flexString  `json:"governanceMetadata"`
	CatalogStatus      flexString  `json:"catalogStatus"`
	Owners             flexOwners  `json:"owners"`
	bots               []string
}

// packageOwner is one of the users and groups a package names as accountable
// for it.
type packageOwner struct {
	ResourceID   flexString `json:"resourceId"`
	ResourceType flexString `json:"resourceType"`
}

func (o packageOwner) is(kind string) bool { return strings.EqualFold(string(o.ResourceType), kind) }

// flexOwners reads a list of owners. An entry that is not one stays as an empty
// owner, which counts as unreadable rather than as no owner.
type flexOwners []packageOwner

func (f *flexOwners) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(b, &items) != nil {
		*f = flexOwners{{}}
		return nil
	}
	out := make(flexOwners, len(items))
	for i, it := range items {
		if json.Unmarshal(it, &out[i]) != nil {
			out[i] = packageOwner{}
		}
	}
	*f = out
	return nil
}

func (p *pkg) id() string { return string(p.ID) }

func (p *pkg) identity() string {
	if id := strings.ToLower(string(p.AgentIdentityID)); guidShape.MatchString(id) {
		return id
	}
	return ""
}

// elementType is an element type as the list and its filter spell it: bot or
// Bots, and declarativeAgent or DeclarativeCopilots.
func elementType(s string) string {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "s")
	if of, ok := strings.CutSuffix(s, "copilot"); ok {
		return of + "agent"
	}
	return s
}

var agentElements = map[string]bool{"bot": true, "declarativeagent": true, "customengineagent": true}
var agentGovernance = map[string]bool{"promptagent": true, "hostedagent": true, "workflowagent": true, "managedagent": true, "unmanaged": true, "aiapp": true}

// isAgent reports whether a package is an agent rather than an add-in or a
// tab.
func (p *pkg) isAgent() bool {
	for _, e := range p.ElementTypes {
		if agentElements[elementType(e)] {
			return true
		}
	}
	return agentGovernance[strings.ToLower(string(p.GovernanceMetadata))]
}

// hasBot reports whether a package's details can name a bot id.
func (p *pkg) hasBot() bool {
	for _, e := range p.ElementTypes {
		if t := elementType(e); t == "bot" || t == "customengineagent" {
			return true
		}
	}
	return false
}

// packageDetail is the part of a copilotPackageDetail this reads: its owners,
// its status, and the bot ids in its element definitions, and nothing else of
// them.
type packageDetail struct {
	CatalogStatus  flexString `json:"catalogStatus"`
	Owners         flexOwners `json:"owners"`
	ElementDetails []struct {
		ElementType flexString `json:"elementType"`
		Elements    []struct {
			Definition flexString `json:"definition"`
		} `json:"elements"`
	} `json:"elementDetails"`
}

func (d packageDetail) bots() []string {
	var out []string
	for _, e := range d.ElementDetails {
		if t := elementType(string(e.ElementType)); t != "bot" && t != "customengineagent" {
			continue
		}
		for _, el := range e.Elements {
			var def struct {
				BotID flexString `json:"botId"`
				Type  flexString `json:"type"`
				ID    flexString `json:"id"`
			}
			if json.Unmarshal([]byte(el.Definition), &def) != nil {
				continue
			}
			id := string(def.BotID)
			if id == "" && strings.EqualFold(string(def.Type), "bot") {
				id = string(def.ID) // a custom engine agent's bot: {"type":"bot","id":...}
			}
			if id = strings.ToLower(id); guidShape.MatchString(id) {
				out = append(out, id)
			}
		}
	}
	return out
}

const packagesPath = "/v1.0/copilot/admin/catalog/packages"

// readPackages lists the registry's packages and keeps the agents, then reads,
// a few at once, the details of each that can name a bot or came with no owner.
// A detail that fails costs that agent its bot and owners, which the gap
// package-details-unread says, not the pass.
func (p *pass) readPackages(ctx context.Context, t *tally, log *slog.Logger) ([]*pkg, error) {
	var pkgs []*pkg
	over, err := p.graph.list(ctx, packagesPath, packagesPath, nil, maxAgents, func(raw json.RawMessage) bool {
		var k pkg
		if json.Unmarshal(raw, &k) != nil || k.id() == "" {
			t.skip()
			return false
		}
		if !k.isAgent() {
			// The list holds only titles with an agent, so this is one this
			// does not know.
			t.gap(GapRegistryUnknown, connector.CodePartial)
			return false
		}
		pkgs = append(pkgs, &k)
		return true
	})
	if err != nil {
		return nil, err
	}
	if over {
		t.gap(GapOverLimit, connector.CodeLimitReached)
	}
	var bots, ownerless []*pkg
	for _, k := range pkgs {
		if k.hasBot() {
			bots = append(bots, k)
		} else if len(k.Owners) == 0 {
			ownerless = append(ownerless, k)
		}
	}
	// The bots come first. Without them an agent built in Copilot Studio would
	// show beside its own record there, so a pass whose time ends here has not
	// read the registry. One whose time ends later only lacks some owners.
	if err := p.readDetails(ctx, bots, t, log); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.readDetails(ctx, ownerless, t, log); err != nil {
		return nil, err
	}
	if err := p.readOwners(ctx, pkgs, t); err != nil {
		return nil, err
	}
	return pkgs, nil
}

// readDetails reads the details of each package, a few at once. Only a token
// that fails fails the read.
func (p *pass) readDetails(ctx context.Context, pkgs []*pkg, t *tally, log *slog.Logger) error {
	var detailsFailed atomic.Bool
	var detailsReason, tokenErr atomic.Value
	work := make(chan *pkg)
	var wg sync.WaitGroup
	for range min(readers, len(pkgs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range work {
				var d packageDetail
				var err error
				if packageIDShape.MatchString(k.id()) {
					// The id is a path segment of its own: the shape holds nothing
					// that needs escaping, and graph.url escapes the path once.
					err = p.graph.get(ctx, p.graph.url(packagesPath+"/"+k.id(), nil), packagesPath+"/{id}", &d)
				} else {
					err = connector.Problemf(connector.CodeProviderError, "a package id is not an opaque id")
				}
				if err != nil {
					if isToken(err) {
						tokenErr.CompareAndSwap(nil, err)
						continue
					}
					if !detailsFailed.Swap(true) {
						detailsReason.Store(platform.GapReason(err))
						log.Warn("agent365: a package's details were not read", "code", connector.ProblemOf(err).Code)
					}
					continue
				}
				p.graph.read.Add(1)
				k.bots = d.bots()
				if len(k.Owners) == 0 {
					k.Owners = d.Owners
				}
				if k.CatalogStatus == "" {
					k.CatalogStatus = d.CatalogStatus
				}
			}
		}()
	}
	for _, k := range pkgs {
		work <- k
	}
	close(work)
	wg.Wait()
	if e, ok := tokenErr.Load().(error); ok {
		return e
	}
	if detailsFailed.Load() {
		reason, _ := detailsReason.Load().(string)
		t.gap(GapDetailsUnread, reason)
	}
	return nil
}

const userPath = "/v1.0/users/"

// readOwners turns the ids of the users the packages name as owners into
// addresses, each once, a few at once. A group is not looked up: registryAgent
// says it owns the agent. Only a token that fails fails the read; a pass that
// runs out of time keeps the agents, and the Runner says it was cut short.
func (p *pass) readOwners(ctx context.Context, pkgs []*pkg, t *tally) error {
	named := map[string]bool{}
	for _, k := range pkgs {
		for _, o := range k.Owners {
			id := strings.ToLower(string(o.ResourceID))
			switch {
			case o.is("group"):
			case o.is("user") && guidShape.MatchString(id):
				named[id] = true
			default:
				t.skip()
			}
		}
	}
	ids := keys(named)
	if len(ids) > maxUsers {
		t.gap(GapOverLimit, connector.CodeLimitReached)
		ids = ids[:maxUsers]
	}
	p.users = map[string]string{}
	var refusedUsers atomic.Bool
	var tokenErr atomic.Value
	var mu sync.Mutex
	work := make(chan string)
	var wg sync.WaitGroup
	for range min(readers, len(ids)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range work {
				if refusedUsers.Load() || ctx.Err() != nil {
					continue
				}
				var d directoryObject
				err := p.graph.get(ctx, p.graph.url(userPath+id, url.Values{"$select": {"id,mail,userPrincipalName"}}), userPath+"{id}", &d)
				switch {
				case err == nil:
				case isToken(err):
					tokenErr.CompareAndSwap(nil, err)
					continue
				case refused(err, http.StatusNotFound):
					continue // the person is gone
				case ctx.Err() != nil:
					continue
				default:
					if refused(err, http.StatusUnauthorized, http.StatusForbidden) {
						refusedUsers.Store(true)
					}
					t.gap(GapPeopleWithoutAddress, platform.GapReason(err))
					continue
				}
				p.graph.read.Add(1)
				switch a := d.mailOrName(); {
				case a != "":
					mu.Lock()
					p.users[id] = a
					mu.Unlock()
				case d.hidden():
					t.gap(GapPeopleWithoutAddress, connector.CodeMissingPermission)
				default:
					t.left(1)
				}
			}
		}()
	}
	for _, id := range ids {
		work <- id
	}
	close(work)
	wg.Wait()
	if e, ok := tokenErr.Load().(error); ok {
		return e
	}
	return nil
}

// agent is one record: a registry agent across its packages, with its
// identity, or an identity no package names.
type agent struct {
	fingerprint string
	platform    string
	agentID     string
	environment string
	name        string
	builtWith   string
	publishers  []string
	channels    []string
	versions    []string
	status      string
	identityID  string
	identity    *identity
	// owners are the addresses of the registry's own owners, and grouped says a
	// group is one of them.
	owners  []string
	grouped bool
}

// ownedByGroup says a group owns or sponsors the agent. The report has no
// place for a group, so such an agent with no person named is not checked.
func (a *agent) ownedByGroup() bool {
	return a.grouped || a.identity != nil && a.identity.grouped
}

// hostingBuilders are the products that run the agents built with them, as slug spells them.
// The registry's platform can also be a place an agent is made for, such as teams or web, or a
// product this does not know: neither says where the agent runs.
var hostingBuilders = []string{PlatformCopilotStudio, "microsoft-365-copilot-agent-builder"}

// namesRuntime tells whether the record says where the agent runs. The registry and Entra
// Agent ID list agents wherever they run, so only what built the agent says it. Microsoft
// runs its own.
func (a *agent) namesRuntime() bool {
	return a.platform == PlatformCopilotStudio || slices.Contains(hostingBuilders, a.builtWith) || slices.Contains(a.publishers, "microsoft")
}

// reconcile makes the records. Packages that name one bot, one agent identity
// or one manifest are one agent, such as a Copilot Studio agent shared by its
// creator and also published by the organization. A registry agent whose bot is
// one the run's copilot-studio connector found takes that record; one built
// with Copilot Studio that it did not find waits, while that connector read in
// the run. Any other takes its agent identity's record, else its bot's,
// manifest's or package's. An identity no package names is a record of its own.
func (p *pass) reconcile(pkgs []*pkg, identities []*identity, t *tally) []*agent {
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].id() < pkgs[j].id() })
	parent := make([]int, len(pkgs))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	first := map[string]int{}
	for i, k := range pkgs {
		var joins []string
		for _, b := range k.bots {
			joins = append(joins, "bot:"+b)
		}
		if id := k.identity(); id != "" {
			joins = append(joins, "identity:"+id)
		}
		if m := strings.ToLower(strings.TrimSpace(string(k.ManifestID))); m != "" {
			joins = append(joins, "manifest:"+m)
		}
		for _, key := range joins {
			if j, ok := first[key]; ok {
				if a, b := find(i), find(j); a != b {
					parent[max(a, b)] = min(a, b)
				}
			} else {
				first[key] = i
			}
		}
	}
	groups := map[int][]*pkg{}
	var roots []int
	for i := range pkgs {
		r := find(i)
		if groups[r] == nil {
			roots = append(roots, r)
		}
		groups[r] = append(groups[r], pkgs[i])
	}
	sort.Ints(roots)
	byID := map[string]*identity{}
	for _, i := range identities {
		byID[i.id()] = i
	}
	var agents []*agent
	withoutIdentity, pending := false, false
	for _, r := range roots {
		a, idents := p.registryAgent(groups[r])
		if a != nil && a.identity == nil {
			// The first identity the agent names that Graph listed is its own; when
			// the first is missing, a later one stands in for it.
			for _, id := range idents {
				if byID[id] != nil {
					a.identityID = id
					break
				}
			}
		}
		for _, id := range idents {
			if i := byID[id]; i != nil {
				switch {
				case a == nil:
					i.linked = true // its record waits with the registry agent
				case a.identity == nil && id == a.identityID:
					i.linked = true
					a.identity = i
				case a.identity != nil:
					i.linked = true
					a.identity.grouped = a.identity.grouped || i.grouped
					for person, roles := range i.people { // a second identity of one agent
						if a.identity.people[person] == nil {
							a.identity.people[person] = map[string]bool{}
						}
						for role := range roles {
							a.identity.people[person][role] = true
						}
					}
				}
			}
		}
		if a == nil {
			pending = true
			continue
		}
		if a.identityID == "" && len(a.owners) == 0 && !a.grouped {
			withoutIdentity = true
		}
		agents = append(agents, a)
	}
	for _, i := range identities {
		if i.linked {
			continue
		}
		agents = append(agents, &agent{fingerprint: "platform:" + PlatformIdentity + ":" + i.id(), platform: PlatformIdentity,
			agentID: i.id(), environment: p.tenant, name: schema.NameOr(i.id(), string(i.DisplayName)), identityID: i.id(), identity: i})
	}
	if withoutIdentity {
		t.gap(GapWithoutIdentity, connector.CodeNotVisible)
	}
	if pending {
		t.gap(GapStudioPending, connector.CodeNotVisible)
	}
	return agents
}

// publisherRank orders a group's packages for its name: the organization's own
// copy, then a creator's shared one, then a partner's, then Microsoft's.
var publisherRank = map[string]int{"custom": 0, "shared": 1, "external": 2, "microsoft": 3}

func rank(k *pkg) int {
	if r, ok := publisherRank[strings.ToLower(string(k.Type))]; ok {
		return r
	}
	return len(publisherRank)
}

// registryAgent is a group of packages as one record, and the agent identities
// its packages name. It is nil while the agent waits for its Copilot Studio
// record.
func (p *pass) registryAgent(group []*pkg) (*agent, []string) {
	sort.SliceStable(group, func(i, j int) bool {
		if ri, rj := rank(group[i]), rank(group[j]); ri != rj {
			return ri < rj
		}
		return group[i].id() < group[j].id()
	})
	var bots, idents, manifests, ids []string
	pubs, chans, vers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	blocked, available, pending, known := false, false, false, false
	draft, notActivated, grouped := false, false, false
	var owners []string
	builtWith, name, studioBuilt := "", "", false
	for _, k := range group {
		bots = append(bots, k.bots...)
		ids = append(ids, k.id())
		if id := k.identity(); id != "" {
			idents = append(idents, id)
		}
		if m := strings.ToLower(strings.TrimSpace(string(k.ManifestID))); m != "" {
			manifests = append(manifests, m)
		}
		if s := slug(string(k.Type)); s != "" {
			pubs[s] = true
		}
		for _, h := range k.SupportedHosts {
			if s := slug(h); s != "" {
				chans[s] = true
			}
		}
		if v := strings.TrimSpace(string(k.Version)); v != "" {
			vers[v] = true
		}
		s := slug(string(k.Platform))
		studioBuilt = studioBuilt || s == PlatformCopilotStudio
		// One package can name the product, and another only a place the agent is made for.
		if builtWith == "" || slices.Contains(hostingBuilders, s) && !slices.Contains(hostingBuilders, builtWith) {
			builtWith = s
		}
		if name == "" {
			name = strings.TrimSpace(string(k.DisplayName))
		}
		for _, o := range k.Owners {
			grouped = grouped || o.is("group")
			if a := p.users[strings.ToLower(string(o.ResourceID))]; o.is("user") && a != "" {
				owners = append(owners, a)
			}
		}
		// The registry's own category decides, when it is one this knows. Else
		// whether it is blocked and who it is available to say.
		switch strings.ToLower(string(k.CatalogStatus)) {
		case "blocked":
			known, blocked = true, true
		case "available":
			known, available = true, true
		case "draft":
			known, draft = true, true
		case "notactivated":
			known, notActivated = true, true
		case "notavailable":
			known = true
		default:
			if k.IsBlocked.set {
				known = true
				blocked = blocked || k.IsBlocked.value
			}
			switch strings.ToLower(string(k.AvailableTo)) {
			case "":
			case "none", "allowedfornone":
				known = true
			default:
				known, available = true, true
			}
		}
		if string(k.RequestStatus) != "" {
			known = true
			pending = pending || strings.EqualFold(string(k.RequestStatus), "pending")
		}
	}
	bots, idents, manifests, ids = sortedSet(bots), sortedSet(idents), sortedSet(manifests), sortedSet(ids)
	a := &agent{environment: p.tenant, builtWith: builtWith, publishers: keys(pubs), channels: keys(chans), versions: keys(vers),
		owners: sortedSet(owners), grouped: grouped}
	switch {
	case !known:
	case blocked:
		a.status = "blocked"
	case available:
		a.status = "available"
	case pending:
		a.status = "pending"
	case notActivated:
		a.status = "not-activated"
	case draft:
		a.status = "draft"
	default:
		a.status = "unavailable"
	}
	if len(idents) > 0 {
		a.identityID = idents[0]
	}
	ambiguous := false
	for _, b := range bots {
		ids := p.studio[b]
		if len(ids) > 1 {
			ambiguous = true
			p.studioAmbiguous = true
			continue
		}
		if len(ids) == 1 {
			id := ids[0]
			env, _, _ := strings.Cut(id, "/")
			a.platform, a.agentID, a.environment = PlatformCopilotStudio, b, env
			a.fingerprint = "platform:" + PlatformCopilotStudio + ":" + id
			break
		}
	}
	if a.fingerprint == "" && studioBuilt && p.studioSynced && !ambiguous {
		return nil, idents
	}
	if a.fingerprint == "" {
		a.platform = PlatformRegistry
		switch {
		case len(idents) > 0:
			a.platform, a.agentID = PlatformIdentity, idents[0]
		case len(bots) > 0:
			a.agentID = "bot/" + bots[0]
		case len(manifests) > 0 && opaqueShape.MatchString("manifest/"+manifests[0]):
			a.agentID = "manifest/" + manifests[0]
		case opaqueShape.MatchString("package/" + ids[0]):
			a.agentID = "package/" + ids[0]
		default:
			sum := sha256.Sum256([]byte(ids[0]))
			a.agentID = "package/sha256-" + hex.EncodeToString(sum[:8])
		}
		a.fingerprint = "platform:" + a.platform + ":" + a.agentID
	}
	a.name = schema.NameOr(a.agentID, name)
	return a, idents
}

// packageIDShape is what a package id may be to be put in a path: letters,
// digits, - _ and ., and not . or .. (the first character is never a dot).
var packageIDShape = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,254}$`)

// opaqueShape is the schema's: what a platform fingerprint's id may be.
var opaqueShape = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._:/@-]{0,254}$`)

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slug is a value the registry spells freely (Copilot Studio, sharePoint) as
// the schema's slug: copilot-studio, sharepoint.
func slug(s string) string {
	out := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-")
	if len(out) > 64 {
		out = strings.TrimRight(out[:64], "-")
	}
	return out
}

func sortedSet(values []string) []string {
	set := map[string]bool{}
	for _, v := range values {
		set[v] = true
	}
	return keys(set)
}

func keys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// observations are an agent's record as the schema's objects: one, or one for
// each person who is an owner the registry names, or an owner or sponsor of its
// identity, saying which they are.
// It counts the values left out.
func (a *agent) observations(now time.Time) ([]schema.Observation, int) {
	evidence := schema.Evidence{"kind": "platform_record", "platform": a.platform, "agent_id": a.agentID}
	dropped := 0
	single := func(field, value string) {
		if value == "" {
			return
		}
		if schema.KeepEvidenceValue("platform_record", field, value) {
			evidence[field] = value
		} else {
			dropped++
		}
	}
	single("environment", a.environment)
	for field, values := range map[string][]string{"publishers": a.publishers, "channels": a.channels, "versions": a.versions} {
		kept, left := schema.KeepEvidenceValues("platform_record", field, values)
		dropped += left
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	single("built_with", a.builtWith)
	single("status", a.status)
	single("agent_identity", a.identityID)
	roles := map[string]map[string]bool{}
	tie := func(person, role string) {
		if roles[person] == nil {
			roles[person] = map[string]bool{}
		}
		roles[person][role] = true
	}
	for _, person := range a.owners {
		tie(person, "owner")
	}
	if i := a.identity; i != nil {
		single("identity_state", i.state())
		if b := strings.ToLower(string(i.BlueprintID)); guidShape.MatchString(b) {
			single("blueprint", b)
		}
		for person, has := range i.people {
			for role := range has {
				tie(person, role)
			}
		}
	}
	var people []string
	for person := range roles {
		people = append(people, person)
	}
	sort.Strings(people)
	if len(people) > maxPeople {
		// Owners first, so a sponsor never takes the place of one.
		sort.SliceStable(people, func(x, y int) bool { return roles[people[x]]["owner"] && !roles[people[y]]["owner"] })
		dropped += len(people) - maxPeople
		people = people[:maxPeople]
		sort.Strings(people)
	}
	// The keys: the record's own platform key, and the agent identity's object
	// and app, so the same agent seen by Entra merges with this record.
	var obsKeys []string
	addKey := func(k string) {
		if _, ok := schema.ParseKey(k); !ok {
			dropped++
			return
		}
		for _, have := range obsKeys {
			if have == k {
				return
			}
		}
		obsKeys = append(obsKeys, k)
	}
	addKey(a.fingerprint)
	if a.identityID != "" {
		addKey(schema.KeyEntraObject + ":" + a.identityID)
	}
	if a.identity != nil {
		if app := strings.ToLower(string(a.identity.AppID)); app != "" {
			addKey(schema.KeyEntraApp + ":" + app)
		}
	}
	base := schema.Observation{
		Kind:        schema.KindAgent,
		Source:      source,
		ObservedAt:  now.UTC().Format("2006-01-02T15:04:05Z"),
		Layer:       layer,
		AgentType:   agentType,
		Name:        a.name,
		Fingerprint: a.fingerprint,
		Confidence:  confidence,
		Evidence:    evidence,
		Role:        schema.RoleFound,
		Keys:        obsKeys,
	}
	if len(people) == 0 {
		return []schema.Observation{base}, dropped
	}
	out := make([]schema.Observation, 0, len(people))
	for _, person := range people {
		o := base
		o.Evidence = schema.Evidence{}
		for k, v := range evidence {
			o.Evidence[k] = v
		}
		o.Evidence["person_roles"] = keys(roles[person])
		o.Person = person
		o.Role = schema.RoleIdentity
		out = append(out, o)
	}
	return out, dropped
}

// flexString reads a JSON string, a number or a bool as text, and anything
// else as empty, so one oddly spelled value costs that value alone.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) == nil {
		*f = flexString(n.String())
		return nil
	}
	var v bool
	if json.Unmarshal(b, &v) == nil {
		*f = flexString(fmt.Sprint(v))
		return nil
	}
	*f = ""
	return nil
}

// flexStrings reads a list of strings, keeping the strings and leaving out the
// rest.
type flexStrings []string

func (f *flexStrings) UnmarshalJSON(b []byte) error {
	var items []json.RawMessage
	if json.Unmarshal(b, &items) != nil {
		*f = nil
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		var s string
		if json.Unmarshal(it, &s) == nil {
			out = append(out, s)
		}
	}
	*f = out
	return nil
}

// flexBool reads a JSON bool, and whether one was there.
type flexBool struct {
	set   bool
	value bool
}

func (f *flexBool) UnmarshalJSON(b []byte) error {
	var v bool
	if string(b) != "null" && json.Unmarshal(b, &v) == nil {
		*f = flexBool{set: true, value: v}
	}
	return nil
}
