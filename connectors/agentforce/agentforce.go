// Package agentforce is the connector for Salesforce Agentforce: it lists an
// org's agents with the actions each can take and the outside systems those
// actions reach.
//
// Salesforce has no endpoint that lists agents, so the connector reads the
// objects that describe them: BotDefinition (an agent, Type ExternalCopilot or
// InternalCopilot), BotVersion and GenAiPlannerDefinition (a version's planner,
// whose LinkedBotVersionId only the REST API has) through SOQL;
// GenAiFunctionDefinition (an action, which names its planner or its topic and
// what it invokes) through the Tooling API; and ExternalServiceRegistration for
// the named credential an external service action calls through. An action
// made in the Agentforce Builder gives its external service target as a record
// id, so its Metadata, which the Tooling API answers for one row at a time,
// names the registration and the operation. A topic's
// planner is on GenAiPluginDefinition, which Salesforce does not document;
// where the org does not let it be queried, a topic's actions cannot be tied to
// their agent, and the pass says so.
//
// An agent's fingerprint is platform:agentforce:<org id>/<BotDefinition id>: a
// sandbox copied from production keeps the same record ids, and is another org.
package agentforce

import (
	"context"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
	"github.com/trustabl/shadow-ai/schema"
)

// ID is the connector's id, and the platform in an agent's fingerprint.
const ID = "agentforce"

// The gaps this connector names.
const (
	// GapTopicActions: an action that sits in a topic could not be tied to an
	// agent: the org does not let GenAiPluginDefinition be queried, or a topic
	// names no planner (a library topic, which agents link through an
	// undocumented object).
	GapTopicActions = "topic-actions"
	// GapIndirectCallouts: what a flow or an Apex action calls is in the flow
	// or the code, which the agent objects do not show.
	GapIndirectCallouts = "flow-and-apex-callouts"
	// GapConnectedSystems: the org does not let its external service
	// registrations be read, so an external service action's named credential
	// is not known; or an action's own target could not be named (its Metadata
	// was refused or holds no name, or more than maxTargetLookups were asked).
	GapConnectedSystems = "connected-systems"
	// GapQueriesIncomplete: a listing ended without its last page (the org gave
	// no next link, or there were more pages than a read takes), so what the
	// pass shows may miss agents or actions.
	GapQueriesIncomplete = "queries-incomplete"
)

const (
	layer      = 3
	agentType  = "builder_agent"
	confidence = 100
	source     = "platform:" + ID
	// dataLibrary is a retriever's knowledge source: the library's name names
	// a team or a document, so it is not kept.
	dataLibrary = "data-library"
	// minAPIVersion is the first API version in which an action names its
	// agent and its topic (GenAiFunctionDefinition.PlannerId and PluginId).
	minAPIVersion = 65
	// maxTargetLookups bounds how many external service actions have their target
	// named through their Metadata, one request each.
	maxTargetLookups = 50
)

var (
	salesforceID = regexp.MustCompile(`^[a-zA-Z0-9]{15}([a-zA-Z0-9]{3})?$`)
	versionShape = regexp.MustCompile(`^v([0-9]{2,3})\.0$`)
)

// checkVersion says what is wrong with an API version, or "".
func checkVersion(v string) string {
	m := versionShape.FindStringSubmatch(v)
	if m == nil {
		return "must be written like v65.0"
	}
	if n, _ := strconv.Atoi(m[1]); n < minAPIVersion {
		return "must be v65.0 or later, the first in which an action names its agent"
	}
	return ""
}

// Connector is the Agentforce connector.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Salesforce Agentforce",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleAccess},
		Category: connector.CategoryBuilder,
		Mode:     connector.ModeSnapshot,
		Tested:   connector.Tested{Date: "2026-12-17", Tenant: connector.TenantDeveloper},
		// The permissions of the user an agent runs as say what it may do.
		GovernsAgents: true,
		Spec: connector.Spec{
			Settings: []connector.Field{
				{Name: "my_domain_url", Required: true},
				{Name: "client_id"},
				{Name: "api_version", Check: checkVersion},
			},
			Credentials: []connector.CredentialForm{
				{Name: "client_secret", Fields: []connector.Field{{Name: "client_secret", Required: true}}},
				{Name: "access_token", Fields: []connector.Field{{Name: "access_token", Required: true}}},
			},
			FormSettings: map[string][]string{
				"client_secret": {"my_domain_url", "client_id"},
				"access_token":  {"my_domain_url"},
			},
			AddressSettings: []string{"my_domain_url"},
			Requirements:    []string{"Salesforce org with Agentforce"},
			Permissions: []string{
				"an External Client App with the client credentials flow on and a read-only run-as user, or the access token of a Salesforce CLI session",
			},
		},
		Probes: []connector.Probe{{Kind: connector.ProbeCommand, Name: "sf"}},
		Gaps:   []string{GapIndirectCallouts},
	}
}

type botDefinition struct {
	ID            string `json:"Id"`
	DeveloperName string `json:"DeveloperName"`
	MasterLabel   string `json:"MasterLabel"`
}

type botVersion struct {
	ID              string `json:"Id"`
	BotDefinitionID string `json:"BotDefinitionId"`
	VersionNumber   int    `json:"VersionNumber"`
	Status          string `json:"Status"`
}

type planner struct {
	ID                 string `json:"Id"`
	LinkedBotVersionID string `json:"LinkedBotVersionId"`
}

type plugin struct {
	ID        string `json:"Id"`
	PlannerID string `json:"PlannerId"`
}

type function struct {
	ID                   string `json:"Id"`
	DeveloperName        string `json:"DeveloperName"`
	MasterLabel          string `json:"MasterLabel"`
	InvocationTarget     string `json:"InvocationTarget"`
	InvocationTargetType string `json:"InvocationTargetType"`
	PlannerID            string `json:"PlannerId"`
	PluginID             string `json:"PluginId"`
}

type registration struct {
	DeveloperName string `json:"DeveloperName"`
	// NamedCredential is the old text column. An org with new-style named
	// credentials leaves it empty and ties the registration to its named
	// credential by lookup: NamedCredentialReference, null when there is none.
	NamedCredential          string `json:"NamedCredential"`
	NamedCredentialReference *struct {
		DeveloperName string `json:"DeveloperName"`
	} `json:"NamedCredentialReference"`
}

// namedCredential is the developer name of the named credential the registration
// calls through, or "".
func (r registration) namedCredential() string {
	if r.NamedCredential != "" {
		return r.NamedCredential
	}
	if r.NamedCredentialReference != nil {
		return r.NamedCredentialReference.DeveloperName
	}
	return ""
}

// functionMetadata is an action's Metadata, which the Tooling API answers for one
// row at a time.
type functionMetadata struct {
	Metadata struct {
		InvocationTarget string `json:"invocationTarget"`
	} `json:"Metadata"`
}

// agent is one agent as the objects put it together.
type agent struct {
	id, name                     string
	tools, connectors, knowledge []string
}

// newSession checks the settings and the credential and makes the pass's
// session. The error names the setting at fault, never its value.
func newSession(in connector.Input) (*session, error) {
	base, err := in.Client.BaseURL(in.Settings["my_domain_url"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "settings.my_domain_url is not a URL to read: %v", err)
	}
	version := strings.TrimSpace(in.Settings["api_version"])
	if version == "" {
		version = DefaultAPIVersion
	}
	if why := checkVersion(version); why != "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "settings.api_version %s", why)
	}
	s := &session{client: in.Client, plain: platform.PlainAllowed(in.Client), myDomain: base, version: version}
	// Both credentials go to My Domain, so it must be a Salesforce host. Plain
	// http to a fake host is for tests alone.
	if !s.plain && !salesforceHost(base.Hostname()) {
		return nil, connector.Problemf(connector.CodeNotConnected, "settings.my_domain_url is not on a Salesforce domain, so the credential is not sent there")
	}
	if token := strings.TrimSpace(in.Credential["access_token"]); token != "" {
		s.sessionToken = token
		return s, nil
	}
	s.clientID = strings.TrimSpace(in.Settings["client_id"])
	s.secret = in.Credential["client_secret"]
	switch {
	case s.secret == "":
		return nil, connector.Problemf(connector.CodeNotConnected, "credential.client_secret or credential.access_token is required")
	case s.clientID == "":
		return nil, connector.Problemf(connector.CodeNotConnected, "settings.client_id is required with this credential")
	}
	return s, nil
}

// Sync reads the org once.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	log := in.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s, err := newSession(in)
	if err != nil {
		return nil, err
	}
	if err := s.start(ctx); err != nil {
		return nil, err
	}
	org := s.orgID

	bots, err := query[botDefinition](ctx, s, false,
		"SELECT Id, DeveloperName, MasterLabel FROM BotDefinition WHERE Type != 'Bot' ORDER BY DeveloperName")
	if err != nil {
		return nil, err
	}
	versions, err := query[botVersion](ctx, s, false, "SELECT Id, BotDefinitionId, VersionNumber, Status FROM BotVersion")
	if err != nil {
		return nil, err
	}
	// The link from a planner to its version is on the REST object alone: the
	// Tooling API's planner has no LinkedBotVersionId and refuses the column.
	planners, err := query[planner](ctx, s, false, "SELECT Id, LinkedBotVersionId FROM GenAiPlannerDefinition")
	if err != nil {
		return nil, err
	}
	functions, err := query[function](ctx, s, true,
		"SELECT Id, DeveloperName, MasterLabel, InvocationTarget, InvocationTargetType, PlannerId, PluginId FROM GenAiFunctionDefinition")
	if err != nil {
		if connector.CodeOf(err) == "INVALID_FIELD" {
			return nil, connector.Problemf(connector.CodeProviderError,
				"an action names its agent from API v65.0, so an org on an older release cannot be read (api_version is %s)", s.version)
		}
		return nil, err
	}
	out := &connector.Output{}

	// Salesforce documents GenAiPluginDefinition in neither API, though an
	// action's PluginId names it: the Tooling API first, as for the other agent
	// objects.
	plugins, err := query[plugin](ctx, s, true, "SELECT Id, PlannerId FROM GenAiPluginDefinition")
	if notQueryable(err) {
		plugins, err = query[plugin](ctx, s, false, "SELECT Id, PlannerId FROM GenAiPluginDefinition")
	}
	pluginsRead := err == nil
	if err != nil {
		out.AddGap(GapTopicActions, gapReasonFor(err))
	}
	registrations, err := query[registration](ctx, s, true,
		"SELECT DeveloperName, NamedCredential, NamedCredentialReference.DeveloperName FROM ExternalServiceRegistration")
	if err != nil {
		registrations = nil
		out.AddGap(GapConnectedSystems, gapReasonFor(err))
	}

	agents := map[string]*agent{}
	for _, b := range bots {
		if salesforceID.MatchString(b.ID) {
			agents[b.ID] = &agent{id: b.ID, name: schema.NameOr(b.ID, b.MasterLabel, b.DeveloperName)}
		}
	}
	// An action belongs to an agent through its planner, directly or through
	// its topic; a planner to an agent through the version it is linked to.
	// Only the version that runs counts, the active one or, when none is, the
	// newest: an older version's planner holds actions the agent no longer has.
	current := currentVersions(versions)
	botOfPlanner := map[string]string{}
	for _, p := range planners {
		if bot, ok := current[p.LinkedBotVersionID]; ok {
			botOfPlanner[p.ID] = bot
		}
	}
	plannerOfPlugin := map[string]string{}
	for _, p := range plugins {
		plannerOfPlugin[p.ID] = p.PlannerID
	}
	untied := false
	lookups, unnamed := 0, ""
	for _, f := range functions {
		plannerID := f.PlannerID
		if plannerID == "" && f.PluginID != "" {
			plannerID = plannerOfPlugin[f.PluginID]
			// A topic that names no planner is a library topic, which an agent
			// links through an object Salesforce does not document: its actions
			// may be an agent's, and cannot be said to be.
			untied = untied || (plannerID == "" && pluginsRead)
		}
		// An action with neither is in the org's library and no agent's yet.
		a := agents[botOfPlanner[plannerID]]
		if plannerID == "" || a == nil {
			continue
		}
		a.tools = append(a.tools, actionName(f))
		// An action made in the Agentforce Builder gives its external service
		// target as a record id, which names no system: the name is in the
		// action's Metadata. An id is never kept, whatever the lookup finds.
		if f.InvocationTargetType == "externalService" && salesforceID.MatchString(f.InvocationTarget) {
			f.InvocationTarget = ""
			if lookups >= maxTargetLookups {
				unnamed = firstNonEmpty(unnamed, connector.CodeLimitReached)
			} else {
				lookups++
				name, err := targetName(ctx, s, f.ID)
				switch {
				case err != nil && ctx.Err() != nil:
					return nil, err
				case err != nil:
					unnamed = firstNonEmpty(unnamed, gapReasonFor(err))
				case name == "":
					unnamed = firstNonEmpty(unnamed, connector.CodeNotVisible)
				default:
					f.InvocationTarget = name
				}
			}
		}
		kind, value := reach(f, registrations)
		switch kind {
		case "connector":
			a.connectors = append(a.connectors, value)
		case "knowledge":
			a.knowledge = append(a.knowledge, value)
		}
	}
	if untied {
		out.AddGap(GapTopicActions, connector.CodeNotVisible)
	}
	if unnamed != "" {
		out.AddGap(GapConnectedSystems, unnamed)
	}

	ids := make([]string, 0, len(agents))
	for id := range agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	leftOut := 0
	for _, id := range ids {
		o, dropped := agents[id].observation(org, in)
		out.Observations = append(out.Observations, o)
		leftOut += dropped
	}
	if leftOut > 0 {
		out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
	}
	if s.incomplete != "" {
		out.AddGap(GapQueriesIncomplete, s.incomplete)
	}
	out.Read = s.read
	log.Info("agentforce read", "agents", len(out.Observations), "read", out.Read, "gaps", len(out.Gaps))
	return out, nil
}

// currentVersions maps the version of each agent that runs, the active one or
// else the newest, to its agent.
func currentVersions(versions []botVersion) map[string]string {
	chosen := map[string]botVersion{}
	for _, v := range versions {
		cur, seen := chosen[v.BotDefinitionID]
		active, curActive := v.Status == "Active", cur.Status == "Active"
		if !seen || (active && !curActive) || (active == curActive && v.VersionNumber > cur.VersionNumber) {
			chosen[v.BotDefinitionID] = v
		}
	}
	out := make(map[string]string, len(chosen))
	for bot, v := range chosen {
		out[v.ID] = bot
	}
	return out
}

// targetName reads the name an external service action gives its target, the
// registration's name and the operation's, from the action's Metadata, or "" when
// the org gives none. The listing gives an action made in the Agentforce Builder
// a record id there instead; the Tooling API answers Metadata for one row of a
// query only, so each action is asked for alone.
func targetName(ctx context.Context, s *session, id string) (string, error) {
	if !salesforceID.MatchString(id) {
		return "", nil
	}
	rows, err := query[functionMetadata](ctx, s, true, "SELECT Id, Metadata FROM GenAiFunctionDefinition WHERE Id = '"+id+"'")
	if err != nil || len(rows) != 1 {
		return "", err
	}
	return strings.TrimSpace(rows[0].Metadata.InvocationTarget), nil
}

// reach says what an action reaches outside the agent: a connector, a
// knowledge source, or nothing it can name. An external service action names
// its registration, whose named credential is the system; an MCP tool names its
// server.
func reach(f function, registrations []registration) (string, string) {
	target := f.InvocationTarget
	switch f.InvocationTargetType {
	case "externalService":
		// The registration is the longest name the target starts with:
		// Pay_Gateway's action is not Pay's.
		var match *registration
		for i, r := range registrations {
			if r.DeveloperName == "" || (match != nil && len(r.DeveloperName) <= len(match.DeveloperName)) {
				continue
			}
			if target == r.DeveloperName || strings.HasPrefix(target, r.DeveloperName+".") || strings.HasPrefix(target, r.DeveloperName+"_") {
				match = &registrations[i]
			}
		}
		if match != nil && match.namedCredential() != "" {
			return "connector", "named-credential:" + match.namedCredential()
		}
		if match != nil {
			return "connector", "external-service:" + match.DeveloperName
		}
		if target != "" {
			return "connector", "external-service:" + target
		}
	case "mcpTool":
		if target != "" {
			return "connector", "mcp:" + target
		}
	case "retriever":
		return "knowledge", dataLibrary
	}
	return "", ""
}

// actionName is the action's label, or its API name when the schema refuses the
// label a person typed. A name neither fits stays, to be left out of the list
// and counted.
func actionName(f function) string {
	if name := schema.NameOr("", f.MasterLabel, f.DeveloperName); name != "" {
		return name
	}
	return firstNonEmpty(f.MasterLabel, f.DeveloperName)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// observation is the agent as the schema's object, and how many values it left
// out.
func (a *agent) observation(org string, in connector.Input) (schema.Observation, int) {
	evidence := schema.Evidence{"kind": "platform_record", "platform": ID, "agent_id": a.id, "environment": org}
	dropped := 0
	for field, values := range map[string][]string{"tools": a.tools, "connectors": a.connectors, "knowledge": a.knowledge} {
		kept, leftOut := schema.KeepEvidenceValues("platform_record", field, values)
		dropped += leftOut
		if len(kept) > 0 {
			evidence[field] = kept
		}
	}
	fingerprint := "platform:" + ID + ":" + org + "/" + a.id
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
		Name:        a.name,
		Fingerprint: fingerprint,
		Confidence:  confidence,
		Evidence:    evidence,
		Role:        schema.RoleFound,
		Keys:        keys,
	}, dropped
}
