// Package copilotstudio is the connector for Microsoft Copilot Studio: it
// lists a tenant's agents with the tools, connectors and knowledge sources each
// is built with.
//
// It reads two Microsoft APIs, either or both. The Power Platform inventory API
// lists every V2 agent in the tenant, with the connectors and connector
// operations each uses, but only with a person's delegated token, without the
// changes not published yet, and up to 20 minutes late. Dataverse, read per environment with
// the app's own token, holds each agent's every part, drafts and classic
// chatbots too: its tools of every kind (connector, flow, MCP, REST, connected
// agent) and its knowledge sources. With both, the inventory says which agents
// exist and Dataverse fills in what they use where it can. What neither covers
// is named as a gap.
//
// An agent's fingerprint is platform:copilot-studio:<environment>/<agent>, both
// lowercase: the agent's Dataverse id is kept when a solution moves it to
// another environment, and an agent in test and the same agent in production
// are two deployments, each governed on its own.
package copilotstudio

import (
	"context"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID is the connector's id.
const ID = "copilot-studio"

// Platform is the platform's name in a fingerprint and in evidence.
const Platform = "copilot-studio"

// builtWithAgentBuilder is the built_with of an agent made in Agent Builder, as
// the agent-365 connector spells it.
const builtWithAgentBuilder = "microsoft-365-copilot-agent-builder"

// The gaps this connector names.
const (
	// GapClassicAgents: the inventory API leaves out classic chatbots (Power
	// Virtual Agents, V1), which only Dataverse holds.
	GapClassicAgents = "classic-agents"
	// GapUnpublishedChanges: the inventory API shows drafts and published
	// agents, but not a published agent's changes that are not published yet.
	GapUnpublishedChanges = "unpublished-changes"
	// GapEnvironmentsWithoutDataverse: an environment the inventory lists
	// agents in that this pass cannot read through Dataverse. Its agents' tools
	// are only their connector operations, by operation id, and their knowledge
	// sources are not known.
	GapEnvironmentsWithoutDataverse = "environments-without-dataverse"
	// GapUnlistedEnvironments: with no inventory read, only the environments
	// named in the settings are read.
	GapUnlistedEnvironments = "unlisted-environments"
	// GapDataverseUnreadable: an environment named in the settings could not be
	// read on this pass, for instance because its application user is missing.
	// Its agents keep their records, and what the inventory says of them
	// stands.
	GapDataverseUnreadable = "dataverse-unreadable"
	// GapComponentsUnreadable: an agent's component could not be read (its YAML
	// is outside the subset the connector reads, or a tool has no usable name),
	// so a tool or knowledge source of that agent may be missing. An agent with
	// such a component keeps the tools the inventory named.
	GapComponentsUnreadable = "components-unreadable"
	// GapInventoryUnread: the inventory could not be read on this pass, and
	// Dataverse was read in its place, so agents Dataverse does not hold are
	// missing.
	GapInventoryUnread = "inventory-unread"
	// GapComponentCollectionsUnread: an environment has tools or knowledge
	// sources in component collections, and which agents use them could not be
	// read. Its agents may be missing some, and keep the tools the inventory
	// named.
	GapComponentCollectionsUnread = "component-collections-unread"
	// GapConnectorsCut: the inventory lists at most 200 of each kind for an
	// agent, and an agent reached that. Dataverse does not make up for it: what
	// only a topic uses is in no part this reads.
	GapConnectorsCut = "connectors-cut"
)

// Fixed parts of every observation.
const (
	layer      = 3
	agentType  = "builder_agent"
	confidence = 100
	source     = "platform:" + Platform
)

// Default Microsoft endpoints, and the names a test replaces them by.
const (
	DefaultLoginURL     = "https://login.microsoftonline.com"
	DefaultInventoryURL = "https://api.powerplatform.com"
	endpointLogin       = "login"
	endpointInventory   = "inventory"
)

// InventoryLag is how late the inventory can be. Microsoft says 15 minutes on
// one page and 20 on another; the later figure is the safe one.
const InventoryLag = 20 * time.Minute

// inventoryCap is the most of one kind the inventory lists for an agent. Past
// it, Microsoft lists a random 200.
const inventoryCap = 200

var (
	tenantShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$`)
	envShape    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// Connector is the Copilot Studio connector.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Microsoft Copilot Studio",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryBuilder,
		Mode:     connector.ModeSnapshot,
		// Data policies say which connectors and channels an agent may use.
		GovernsAgents: true,
		Spec: connector.Spec{
			Settings: []connector.Field{
				{Name: "tenant_id", Required: true, Check: checkTenant},
				{Name: "client_id", Required: true},
				{Name: "dataverse", List: true, Check: checkDataverseItem},
			},
			Credentials: []connector.CredentialForm{
				{Name: "client_secret", Fields: []connector.Field{
					{Name: "client_secret", Required: true},
					{Name: "refresh_token"},
				}},
				{Name: "refresh_token", Fields: []connector.Field{{Name: "refresh_token", Required: true}}},
			},
			FormSettings: map[string][]string{
				"client_secret": {"tenant_id", "client_id"},
				"refresh_token": {"tenant_id", "client_id"},
			},
			AddressSettings: []string{"tenant_id"},
			Requirements:    []string{"Microsoft Entra tenant with Copilot Studio"},
			Permissions: []string{
				"an Entra app registration; for the inventory, a refresh token of a person who holds AI reader (or Global reader); for Dataverse, a client secret and the app added as an application user with read access to bot, botcomponent, botcomponentcollection and connectionreference in each environment; the inventory also needs the delegated permission ResourceQuery.Resources.Read of the Power Platform API, with admin consent",
			},
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "az"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_ENTRA_TENANT_ID"},
		},
		Gaps: []string{GapClassicAgents, GapUnpublishedChanges},
	}
}

// checkTenant says what is wrong with a tenant id or domain, or "".
func checkTenant(v string) string {
	if !tenantShape.MatchString(strings.TrimSpace(v)) {
		return "must be the tenant's id or domain"
	}
	return ""
}

// splitDataverse splits one item of the dataverse setting, written
// <environment id>=<URL>, into its two parts.
func splitDataverse(item string) (env, raw string, ok bool) {
	env, raw, ok = strings.Cut(item, "=")
	env, raw = strings.TrimSpace(env), strings.TrimSpace(raw)
	return env, raw, ok && envShape.MatchString(env) && raw != ""
}

// checkDataverseItem says what is wrong with one item of the dataverse
// setting, or "". Whether the URL is https is for the client to say, at setup
// (connector.Client.CheckAddresses) and when a pass reads it, since only the
// client knows whether a plain one is allowed.
func checkDataverseItem(item string) string {
	_, raw, ok := splitDataverse(item)
	if !ok {
		return "each item must be written <environment id>=<https URL>"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "each item must be written <environment id>=<https URL>"
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "the URL may not hold user information, a query or a fragment"
	}
	return ""
}

// tally counts what a pass read: one for each listing read in full, plus one
// for each record, kept or not. It also counts the components it could not read.
type tally struct{ listings, records, unreadable int }

func (t *tally) read() int { return t.listings + t.records }

// agent is one agent as the two sources put it together.
type agent struct {
	environment, botID string
	name, schemaName   string
	tools              []string
	// topicTools are those of tools that the inventory says a topic uses.
	topicTools []string
	connectors []string
	knowledge  []string
	builtWith  string
	// cut says the inventory's lists may be short.
	cut bool
}

// Sync reads the tenant once.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	log := in.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	tenant := strings.TrimSpace(in.Settings["tenant_id"])
	clientID := strings.TrimSpace(in.Settings["client_id"])
	secret := in.Credential["client_secret"]
	refresh := in.Credential["refresh_token"]
	if tenant == "" || clientID == "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "tenant_id and client_id are required")
	}
	dataverse := map[string]string{}
	for _, item := range in.List("dataverse") {
		env, raw, ok := splitDataverse(item)
		if !ok {
			return nil, connector.Problemf(connector.CodeNotConnected, "an item of the dataverse setting is not written <environment id>=<https URL>")
		}
		dataverse[strings.ToLower(env)] = raw
	}
	if refresh == "" && (secret == "" || len(dataverse) == 0) {
		return nil, connector.Problemf(connector.CodeNotConnected, "give a refresh token, or a client secret with at least one dataverse environment")
	}
	login, err := in.Client.BaseURL(in.Endpoint(endpointLogin, DefaultLoginURL))
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the Microsoft login URL is not one to read: it must use https")
	}
	tokenURL := tokenEndpoint(login, tenant)
	now := func() time.Time { return in.Now }
	counts := &tally{}

	var inv *inventoryClient
	if refresh != "" {
		api, err := in.Client.BaseURL(in.Endpoint(endpointInventory, DefaultInventoryURL))
		if err != nil {
			return nil, connector.Problemf(connector.CodeNotConnected, "the Power Platform URL is not one to read: it must use https")
		}
		inv = &inventoryClient{http: in.Client, base: api, tally: counts, token: &entraToken{
			client: in.Client, tokenURL: tokenURL, clientID: clientID, secret: secret,
			scope: inventoryScope, what: "Power Platform inventory", refresh: &refreshToken{value: refresh}, now: now,
		}}
	}
	readers := map[string]*dataverseClient{}
	if secret != "" {
		for env, raw := range dataverse {
			base, err := in.Client.BaseURL(raw)
			if err != nil {
				return nil, connector.Problemf(connector.CodeNotConnected, "a URL of the dataverse setting is not one to read: it must use https, with no user information, query or fragment")
			}
			readers[env] = &dataverseClient{http: in.Client, base: base, tally: counts, token: &entraToken{
				client: in.Client, tokenURL: tokenURL, clientID: clientID, secret: secret,
				scope: dataverseScope(base), what: "Dataverse environment", now: now,
			}}
		}
	}

	out := &connector.Output{}
	if secret == "" && len(dataverse) > 0 {
		out.AddGap(GapEnvironmentsWithoutDataverse, connector.CodeNotVisible)
	}
	agents := map[string]*agent{}
	key := func(env, bot string) string { return strings.ToLower(env) + "/" + strings.ToLower(bot) }

	inventoryEnvironments := map[string]bool{}
	var inventoryErr error
	var rows []inventoryRow
	if inv != nil {
		rows, inventoryErr = inv.agents(ctx)
		if inventoryErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// With Dataverse to read, a refused or failed inventory is a gap and
			// the pass goes on; with nothing else to read it has failed.
			if len(readers) == 0 {
				return nil, inventoryErr
			}
			log.Warn("copilot studio: the inventory could not be read", "code", connector.ProblemOf(inventoryErr).Code)
			out.AddGap(GapInventoryUnread, platform.GapReason(inventoryErr))
		}
	}
	inventoryRead := inv != nil && inventoryErr == nil
	if inventoryRead {
		out.Lag = InventoryLag
		for _, row := range rows {
			env, bot := strings.ToLower(row.Properties.EnvironmentID), strings.ToLower(row.botID())
			if env == "" || bot == "" {
				continue
			}
			inventoryEnvironments[env] = true
			a := &agent{environment: env, botID: bot, name: row.Properties.DisplayName, schemaName: row.Properties.SchemaName, cut: row.cut()}
			if strings.Contains(strings.ToLower(row.Properties.CreatedIn), "agent builder") {
				a.builtWith = builtWithAgentBuilder
			}
			for _, conn := range row.Properties.PowerPlatformConnectors {
				if conn.ConnectorID == "" {
					continue
				}
				a.connectors = append(a.connectors, conn.ConnectorID)
				for _, op := range conn.Operations {
					if op.OperationID == "" || (op.IsEnabled != nil && !*op.IsEnabled) {
						continue
					}
					switch op.UsedAs {
					case "Tool", "Topic Tool":
						// The inventory names a connector tool by its operation; the
						// name the planner sees is in Dataverse.
						tool := operationTool(conn.ConnectorID, op.OperationID)
						a.tools = append(a.tools, tool)
						if op.UsedAs == "Topic Tool" {
							a.topicTools = append(a.topicTools, tool)
						}
					case "Knowledge":
						a.knowledge = append(a.knowledge, "connector-"+knowledgeSlug(conn.ConnectorID))
					}
				}
			}
			if ws := row.Properties.IsWebSearchEnabledForKnowledge; ws != nil && *ws {
				a.knowledge = append(a.knowledge, "web-search")
			}
			agents[key(env, bot)] = a
		}
	} else if inv == nil {
		out.AddGap(GapUnlistedEnvironments, connector.CodeNotVisible)
	}

	environments := make([]string, 0, len(readers))
	for env := range readers {
		environments = append(environments, env)
	}
	sort.Strings(environments)
	// One environment that cannot be read is a gap, not a failed pass: the rest
	// of the tenant has still been read. Its agents are left out of this pass
	// altogether, and keep their records as they were: reporting what the
	// inventory alone says of them would swap the names of their tools for
	// operation ids until Dataverse answers again, and each swap would read as
	// a change. A pass that read nothing has failed.
	unreadable := 0
	var firstErr, lastErr error
	for _, env := range environments {
		collectionsErr, err := readDataverse(ctx, readers[env], env, agents, key)
		if collectionsErr != nil {
			log.Warn("copilot studio: component collections could not be read", "code", connector.ProblemOf(collectionsErr).Code)
			out.AddGap(GapComponentCollectionsUnread, platform.GapReason(collectionsErr))
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			log.Warn("copilot studio: a Dataverse environment could not be read", "code", connector.ProblemOf(err).Code)
			unreadable++
			if firstErr == nil {
				firstErr = err
			}
			lastErr = err
			for k, a := range agents {
				if a.environment == env {
					delete(agents, k)
				}
			}
		}
	}
	if unreadable > 0 {
		if !inventoryRead && unreadable == len(environments) {
			if inventoryErr != nil {
				return nil, inventoryErr
			}
			return nil, lastErr
		}
		out.AddGap(GapDataverseUnreadable, platform.GapReason(firstErr))
	}
	for env := range inventoryEnvironments {
		if readers[env] == nil {
			out.AddGap(GapEnvironmentsWithoutDataverse, connector.CodeNotVisible)
			break
		}
	}

	keys := make([]string, 0, len(agents))
	for k := range agents {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	leftOut := 0
	for _, k := range keys {
		if agents[k].cut {
			out.AddGap(GapConnectorsCut, connector.CodePartial)
		}
		o, dropped := agents[k].observation(in.Now)
		out.Observations = append(out.Observations, o)
		leftOut += dropped
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	if counts.unreadable > 0 {
		out.AddGap(GapComponentsUnreadable, connector.CodePartial)
	}
	out.Read = counts.read()
	if out.Read == 0 && inventoryErr != nil {
		return nil, inventoryErr
	}
	log.Info("copilot studio read", "agents", len(out.Observations), "read", out.Read, "gaps", len(out.Gaps))
	return out, nil
}

// operationTool names a connector's tool by its operation, as the inventory
// does.
func operationTool(connector, operation string) string { return connector + "/" + operation }

// readDataverse adds what one environment's Dataverse holds: every agent, the
// ones the inventory has not got too, and for each its tools, connectors and
// knowledge, which replace the inventory's operation ids for its tools. It
// reads all it needs before it changes anything, so a read that fails part way
// leaves the agents as the inventory had them.
//
// A tool or knowledge source can live in a component collection that several
// agents use, and then names no agent. Which agents use a collection is read on
// its own, only when there is such a part, so that an application user with no
// right to read collections still reads the rest. When that read fails, it is
// returned as collectionsErr and the rest goes on.
func readDataverse(ctx context.Context, dv *dataverseClient, env string, agents map[string]*agent, key func(string, string) string) (collectionsErr, err error) {
	bots, err := dv.bots(ctx)
	if err != nil {
		return nil, err
	}
	parts, err := dv.parts(ctx)
	if err != nil {
		return nil, err
	}
	refs, err := dv.connectors(ctx)
	if err != nil {
		return nil, err
	}
	byBot, byCollection := map[string][]part{}, map[string][]part{}
	for _, p := range parts {
		switch {
		case p.botID != "":
			byBot[p.botID] = append(byBot[p.botID], p)
		case p.collection != "":
			byCollection[p.collection] = append(byCollection[p.collection], p)
		}
	}
	var uses map[string][]string // the collections of each agent
	if len(byCollection) > 0 {
		uses, collectionsErr = dv.collections(ctx)
		if collectionsErr != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	used := map[string]bool{}
	for _, b := range bots {
		bot := strings.ToLower(b.BotID)
		if bot == "" {
			continue
		}
		a := agents[key(env, bot)]
		if a == nil {
			a = &agent{environment: env, botID: bot}
			agents[key(env, bot)] = a
		}
		if a.name == "" {
			a.name = b.Name
		}
		if a.schemaName == "" {
			a.schemaName = b.SchemaName
		}
		own := byBot[bot]
		for _, id := range uses[bot] {
			used[id] = true
			own = append(own, byCollection[id]...)
		}
		// Dataverse's tool names replace the inventory's operation ids. Of the ids
		// no part of this agent stands for, those a topic uses stay, since topics
		// are not read, and all stay when a part of it, or which collections it
		// uses, could not be read.
		unread := collectionsErr != nil
		named := map[string]bool{}
		for _, p := range own {
			unread = unread || p.unreadable
			if p.tool != "" && p.operation != "" {
				named[strings.ToLower(operationTool(refs[p.connRef], p.operation))] = true
			}
		}
		listed := a.topicTools
		if unread {
			listed = a.tools
		}
		a.tools = nil
		for _, tool := range listed {
			if !named[strings.ToLower(tool)] {
				a.tools = append(a.tools, tool)
			}
		}
		for _, p := range own {
			if p.tool != "" {
				a.tools = append(a.tools, p.tool)
			}
			if conn := refs[p.connRef]; conn != "" {
				a.connectors = append(a.connectors, conn)
			}
			if p.knowledge != "" {
				a.knowledge = append(a.knowledge, p.knowledge)
			}
		}
	}
	// A part of a collection that no agent uses belongs to no agent, so it is
	// not missing from one.
	for _, p := range parts {
		unused := p.botID == "" && p.collection != "" && collectionsErr == nil && !used[p.collection]
		if p.unreadable && !unused {
			dv.tally.unreadable++
		}
	}
	return collectionsErr, nil
}

// knowledgeOf names a knowledge source by its kind, and the host of its site
// when it has one, never the site's path: sharepoint:acme.sharepoint.com.
func knowledgeOf(kind, site string) string {
	slug := knowledgeSlug(strings.TrimSuffix(strings.TrimSuffix(kind, "SearchSource"), "Source"))
	switch kind {
	case "SharePointSearchSource":
		slug = "sharepoint"
	case "PublicSiteSearchSource":
		slug = "public-site"
	}
	if slug == "" {
		slug = "unknown"
	}
	if u, err := url.Parse(site); err == nil && u.Hostname() != "" {
		return slug + ":" + strings.ToLower(u.Hostname())
	}
	return slug
}

// knowledgeSlug turns AzureAISearch or shared_sql into azure-ai-search or
// shared-sql.
func knowledgeSlug(s string) string {
	var b strings.Builder
	prevLower := false
	for i, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			next := i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z'
			if b.Len() > 0 && (prevLower || next) && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
			b.WriteRune(r + ('a' - 'A'))
			prevLower = false
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			prevLower = true
		default:
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
			prevLower = false
		}
	}
	return strings.Trim(b.String(), "-")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// observation is the agent as the schema's object, with how many values it left
// out. A name, tool or source the schema would refuse is left out rather than
// cost the agent its record: the evidence is what makes a reviewer believe the
// listing, and losing one tool's name is cheaper than losing the agent. The
// pass names the gap when anything was.
func (a *agent) observation(now time.Time) (schema.Observation, int) {
	id := a.environment + "/" + a.botID
	evidence := schema.Evidence{
		"kind":        "platform_record",
		"platform":    Platform,
		"agent_id":    a.botID,
		"environment": a.environment,
	}
	if a.builtWith != "" {
		evidence["built_with"] = a.builtWith
	}
	dropped := 0
	for field, values := range map[string][]string{"tools": a.tools, "connectors": a.connectors, "knowledge": a.knowledge} {
		kept, leftOut := schema.KeepEvidenceValues("platform_record", field, values)
		dropped += leftOut
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	fingerprint := "platform:" + Platform + ":" + id
	var keys []string
	if _, ok := schema.ParseKey(fingerprint); ok {
		keys = []string{fingerprint}
	} else {
		dropped++
	}
	return schema.Observation{
		Kind:        schema.KindAgent,
		Source:      source,
		ObservedAt:  now.UTC().Format("2006-01-02T15:04:05Z"),
		Layer:       layer,
		AgentType:   agentType,
		Name:        schema.NameOr(a.botID, a.name, a.schemaName),
		Fingerprint: fingerprint,
		Confidence:  confidence,
		Evidence:    evidence,
		Role:        schema.RoleFound,
		Keys:        keys,
	}, dropped
}
