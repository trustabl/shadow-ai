// Package contextforgetest is a fake of the ContextForge API the contextforge
// connector reads, for tests and for a demo with no gateway. Its rows are written by
// hand from ContextForge's source, version 1.1.4, and are not a recording: they have
// the fields that version returns, and every field the connector must never keep
// holds a value with Planted in it. It pages its listings by cursor and checks the
// token, as ContextForge does.
package contextforgetest

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	// SampleToken is the viewer's token of the sample. It opens nothing.
	SampleToken = "fake-contextforge-viewer-token-for-tests"
	// Planted is in every value of a row that must never leave the gateway.
	Planted = "PLANTEDSECRET"
)

// The sample's agents, virtual servers, MCP servers and teams.
const (
	SampleTriageAgent  = "a2a-ticket-triage"
	SampleReportsAgent = "a2a-reports"
	SampleOldAgent     = "a2a-old"
	SampleEngineering  = "srv-engineering"
	SampleSupportDesk  = "srv-support-desk"
	SampleSandbox      = "srv-sandbox"
	SampleGitHub       = "gw-github"
	SampleTickets      = "gw-tickets"
	SampleWiki         = "gw-wiki"
	SamplePlatformTeam = "team-platform"
	SampleSupportTeam  = "team-support"
)

// Row is one record as ContextForge writes it.
type Row = map[string]any

// Fixture is what the fake gateway holds.
type Fixture struct {
	// Token is the only token the fake takes.
	Token string
	// Self is the record of that token's user.
	Self Row
	// Servers are the virtual servers, and Upstreams the MCP servers behind the
	// gateway.
	Servers, Tools, Upstreams, Agents []Row
	// Old answers as version 1.0.5 does: an agent does not name its tool, and a virtual
	// server lists the agents that are turned on, also those the token does not show.
	Old bool
	// PageSize is the rows per page; 0 means 2, so that tests page.
	PageSize int
	// Status answers a path with a status and an error instead of its rows.
	Status map[string]int
	// Edit, when set, may change an answer to a listing before it is sent. n counts
	// the requests to that path from 1.
	Edit func(path string, n int, body map[string]any)
}

func row(rows ...Row) Row {
	out := Row{}
	for _, r := range rows {
		maps.Copy(out, r)
	}
	return out
}

// common is what every record of the registry has.
func common(id, name string) Row {
	return Row{
		"id": id, "name": name, "description": Planted + " description", "enabled": true, "reachable": true, "visibility": "team",
		"teamId": nil, "team": nil, "ownerEmail": nil, "version": 1, "metrics": nil, "importBatchId": nil, "federationSource": nil,
		"tags":      []Row{{"id": Planted, "label": Planted}},
		"createdAt": "2026-01-02T09:00:00Z", "updatedAt": "2026-01-02T09:00:00Z",
		"createdBy": Planted, "createdFromIp": "203.0.113.7 " + Planted, "createdVia": "ui", "createdUserAgent": Planted,
		"modifiedBy": Planted, "modifiedFromIp": Planted, "modifiedVia": Planted, "modifiedUserAgent": Planted,
	}
}

// credentials is every field that can hold one, masked or not.
func credentials() Row {
	return Row{
		"authType": "bearer", "authValue": Planted, "authUsername": Planted, "authPassword": Planted, "authToken": Planted,
		"authHeaderKey": "X-" + Planted, "authHeaderValue": Planted, "authHeaders": []Row{{"key": "X-Api-Key", "value": Planted}},
		"authPasswordUnmasked": Planted, "authTokenUnmasked": Planted, "authHeaderValueUnmasked": Planted,
		"authHeadersUnmasked": []Row{{"key": "X-Api-Key", "value": Planted}}, "authQueryParamKey": Planted, "authQueryParamValueMasked": Planted,
		"oauthConfig":        Row{"client_id": Planted, "client_secret": Planted, "token_url": "https://login.corp.test/" + Planted},
		"sigv4Config":        Row{"access_key_id": Planted, "secret_access_key": Planted, "session_token": Planted},
		"passthroughHeaders": []string{"X-" + Planted},
	}
}

// Owned gives a record to a person and a team.
func Owned(email, teamID, team string) Row {
	return Row{"ownerEmail": email, "teamId": teamID, "team": team}
}

// Person is what the gateway says of the user a token belongs to.
func Person(email string, fields Row) Row {
	return row(Row{
		"email": email, "full_name": Planted, "is_admin": false, "is_active": true, "auth_provider": "local", "created_at": "2026-01-02T09:00:00Z",
		"last_login": nil, "email_verified": true, "password_change_required": false, "failed_login_attempts": 0, "locked_until": nil,
		"is_locked": false, "features": Row{"a2a": true, "query_param_auth": false},
	}, fields)
}

// Agent is an A2A agent registered in the gateway.
func Agent(id, name, slug string, fields ...Row) Row {
	return row(append([]Row{common(id, name), credentials(), {
		"slug": slug, "endpointUrl": "https://agents.corp.test/" + Planted + "/run?key=" + Planted, "toolId": nil, "agentType": "jsonrpc",
		"protocolBinding": nil, "protocolVersion": "1.0", "capabilities": Row{Planted: true}, "config": Row{"api_key": Planted, "prompt": Planted},
		"skills":   []Row{{"id": Planted, "description": Planted, "examples": []string{Planted}}},
		"lastSeen": nil, "lastInteraction": nil, "drifted": false, "unverified": false, "cardVersion": nil,
		"uaid": Planted, "uaidRegistry": Planted, "uaidProto": Planted, "uaidNativeId": "https://agents.corp.test/" + Planted,
	}}, fields...)...)
}

// Upstream is an MCP server behind the gateway.
func Upstream(id, name, slug string, fields ...Row) Row {
	return row(append([]Row{common(id, name), credentials(), {
		"slug": slug, "url": "https://mcp.corp.test/" + Planted + "/mcp?key=" + Planted, "transport": "STREAMABLEHTTP",
		"capabilities": Row{"instructions": Planted}, "status": "active", "statusMessage": Planted, "lastError": Planted, "lastSeen": nil,
		"caCertificate": Planted, "caCertificateSig": Planted, "clientCert": Planted, "clientKey": Planted, "gatewayMode": "cache",
		"identityPropagation": Row{"headers_prefix": Planted}, "toolValidationPolicy": Planted, "skippedTools": []string{Planted},
		"toolCount": 2, "promptCount": 1, "resourceCount": 1,
	}}, fields...)...)
}

// Tool is one tool the gateway offers. A nil upstream is a tool of the gateway's own.
func Tool(id, name string, upstream Row, fields ...Row) Row {
	kind := Row{"integrationType": "REST", "gatewayId": nil, "gatewaySlug": ""}
	if upstream != nil {
		kind = Row{"integrationType": "MCP", "gatewayId": upstream["id"], "gatewaySlug": upstream["slug"],
			"ownerEmail": upstream["ownerEmail"], "teamId": upstream["teamId"], "team": upstream["team"]}
	}
	return row(append([]Row{common(id, name), kind, {
		"originalName": Planted, "customName": Planted, "customNameSlug": Planted, "displayName": Planted, "title": Planted,
		"originalDescription": Planted, "url": "https://mcp.corp.test/" + Planted, "requestType": "POST",
		"headers": Row{"Authorization": "Bearer " + Planted}, "auth": Row{"authType": "bearer", "token": Planted},
		"inputSchema": Row{"properties": Row{Planted: Row{"default": Planted}}}, "outputSchema": Row{"title": Planted},
		"annotations": Row{"title": Planted}, "_meta": Row{"note": Planted}, "extensionMetadata": Row{"note": Planted}, "jsonpathFilter": Planted,
		"sigv4Config": Row{"secret_access_key": Planted}, "baseUrl": "https://api.corp.test/" + Planted, "pathTemplate": "/" + Planted,
		"queryMapping": Row{Planted: Planted}, "headerMapping": Row{Planted: Planted}, "allowlist": []string{Planted},
		"pluginChainPre": []string{Planted}, "pluginChainPost": []string{Planted}, "toolValidationPolicy": Planted,
		"validationRefusal": Planted, "deprecated": false, "executionCount": 12,
	}}, fields...)...)
}

// AgentTool is the tool ContextForge makes of an agent, for the same owner and team.
func AgentTool(id, name string, agent Row, fields ...Row) Row {
	agent["toolId"] = id
	return Tool(id, name, nil, append([]Row{{"integrationType": "A2A", "ownerEmail": agent["ownerEmail"], "teamId": agent["teamId"], "team": agent["team"],
		"annotations": Row{"title": Planted, "a2a_agent_id": agent["id"], "a2a_agent_type": Planted}}}, fields...)...)
}

// Server is a virtual server that offers tools and agents.
func Server(id, name string, tools, agents []Row, fields ...Row) Row {
	names, ids, agentIDs := []string{}, []string{}, []string{}
	for _, t := range tools {
		names, ids = append(names, t["name"].(string)), append(ids, t["id"].(string))
	}
	for _, a := range agents {
		agentIDs = append(agentIDs, a["id"].(string))
	}
	return row(append([]Row{common(id, name), {
		"icon": "https://cdn.corp.test/" + Planted, "url": "https://gateway.corp.test/servers/" + Planted,
		"associatedTools": names, "associatedToolIds": ids, "associatedA2aAgents": agentIDs,
		"associatedResources": []string{Planted}, "associatedPrompts": []string{Planted}, "interfaces": []Row{{"url": "https://" + Planted}},
		"oauthEnabled": true, "oauthConfig": Row{"client_secret": Planted}, "oauthConfigApproved": false,
		"instructions": Planted + " You are a helpful server",
	}}, fields...)...)
}

// Sample is a gateway the connector reads in full: three agents, one of them turned
// off and with no owner; three virtual servers, one of them turned off; three MCP
// servers, one of them turned off with its tool; a tool of the gateway's own and one
// that ContextForge made of an agent; two people and two teams.
func Sample() Fixture {
	platform := Owned("Dana@corp.test", SamplePlatformTeam, "Data Platform")
	support := Owned("omar@corp.test", SampleSupportTeam, "support")
	off := Row{"enabled": false}
	github := Upstream(SampleGitHub, "GitHub", "github", platform)
	tickets := Upstream(SampleTickets, "Tickets", "tickets", support)
	wiki := Upstream(SampleWiki, "Old wiki", "old-wiki", platform, off)
	createIssue := Tool("tool-create-issue", "github-create-issue", github)
	listPulls := Tool("tool-list-pulls", "github-list-pulls", github)
	findTicket := Tool("tool-find-ticket", "tickets-find-ticket", tickets)
	searchWiki := Tool("tool-search-wiki", "old-wiki-search", wiki, off)
	sendInvoice := Tool("tool-send-invoice", "send-invoice", nil, support)
	triage := Agent(SampleTriageAgent, "Ticket triage", "ticket-triage", support)
	askTriage := AgentTool("tool-ask-triage", "a2a-ticket-triage", triage)
	reports := Agent(SampleReportsAgent, "Weekly reports", "weekly-reports", platform)
	old := Agent(SampleOldAgent, "Old helper", "old-helper", off)
	return Fixture{
		Token:     SampleToken,
		Self:      Person("discover@corp.test", nil),
		Upstreams: []Row{github, tickets, wiki},
		Tools:     []Row{createIssue, listPulls, findTicket, searchWiki, sendInvoice, askTriage},
		Agents:    []Row{triage, reports, old},
		Servers: []Row{
			Server(SampleEngineering, "Engineering", []Row{createIssue, listPulls, searchWiki}, nil, platform),
			Server(SampleSupportDesk, "Support desk", []Row{findTicket, askTriage}, []Row{triage}, support),
			Server(SampleSandbox, "Sandbox", []Row{sendInvoice}, []Row{reports}, platform, off),
		},
	}
}

// Fake is the fake gateway.
type Fake struct {
	*httptest.Server
	fixture Fixture

	mu       sync.Mutex
	requests []string
	asked    map[string]int
}

// NewServer starts the fake.
func NewServer(f Fixture) *Fake {
	s := newFake(f)
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Handler is the fake's handler, for a command that serves it on a port of its own.
func Handler(f Fixture) http.Handler { return http.HandlerFunc(newFake(f).serve) }

func newFake(f Fixture) *Fake {
	if f.PageSize == 0 {
		f.PageSize = 2
	}
	return &Fake{fixture: f, asked: map[string]int{}}
}

// Requests are the requests so far, each as its method, path and query.
func (s *Fake) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int) {
	answer(w, status, Row{"detail": "Insufficient permissions for " + Planted})
}

func (s *Fake) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
	s.asked[path]++
	n := s.asked[path]
	s.mu.Unlock()
	switch status := s.fixture.Status[path]; {
	case r.Method != http.MethodGet:
		refuse(w, http.StatusMethodNotAllowed)
	case r.Header.Get("Authorization") != "Bearer "+s.fixture.Token:
		refuse(w, http.StatusUnauthorized)
	case status != 0:
		refuse(w, status)
	case path == "/v1/auth/email/me":
		answer(w, http.StatusOK, s.fixture.Self)
	case path == "/v1/servers":
		s.page(w, r, n, "servers", s.servers())
	case path == "/v1/tools":
		s.page(w, r, n, "tools", s.fixture.Tools)
	case path == "/v1/gateways":
		s.page(w, r, n, "gateways", s.fixture.Upstreams)
	case path == "/v1/a2a":
		if features, ok := s.fixture.Self["features"].(Row); ok && features["a2a"] == false {
			answer(w, http.StatusNotFound, Row{"detail": Row{"error": "a2a_disabled"}})
			return
		}
		s.page(w, r, n, "agents", s.agents())
	default:
		refuse(w, http.StatusNotFound)
	}
}

// servers are the virtual servers, each with the agents that this version lists.
func (s *Fake) servers() []Row {
	if s.fixture.Old {
		return s.fixture.Servers
	}
	var rows []Row
	for _, one := range s.fixture.Servers {
		if ids, ok := one["associatedA2aAgents"].([]string); ok {
			one = row(one, Row{"associatedA2aAgents": slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
				return !slices.ContainsFunc(s.fixture.Agents, func(a Row) bool { return a["id"] == id && a["enabled"] != false })
			})})
		}
		rows = append(rows, one)
	}
	return rows
}

func (s *Fake) agents() []Row {
	if !s.fixture.Old {
		return s.fixture.Agents
	}
	var rows []Row
	for _, one := range s.fixture.Agents {
		one = maps.Clone(one)
		delete(one, "toolId")
		rows = append(rows, one)
	}
	return rows
}

// page answers one page of a listing. It gives at most PageSize rows, however many
// are asked for, leaves out what is turned off unless it is asked for, and answers a
// cursor it cannot read with the first page.
func (s *Fake) page(w http.ResponseWriter, r *http.Request, n int, field string, all []Row) {
	query := r.URL.Query()
	limit, err := strconv.Atoi(query.Get("limit"))
	if err != nil || limit < 1 || limit > 500 {
		refuse(w, http.StatusUnprocessableEntity)
		return
	}
	rows := []Row{}
	for _, one := range all {
		if one["enabled"] != false || query.Get("include_inactive") == "true" {
			rows = append(rows, one)
		}
	}
	if query.Get("include_pagination") != "true" {
		answer(w, http.StatusOK, rows)
		return
	}
	from := 0
	if raw, err := base64.URLEncoding.DecodeString(query.Get("cursor")); err == nil {
		if at, err := strconv.Atoi(strings.TrimPrefix(string(raw), "after:")); err == nil {
			from = min(at, len(rows))
		}
	}
	to := min(from+min(limit, s.fixture.PageSize), len(rows))
	body := Row{field: rows[from:to], "nextCursor": nil}
	if to < len(rows) {
		body["nextCursor"] = base64.URLEncoding.EncodeToString([]byte("after:" + strconv.Itoa(to)))
	}
	if s.fixture.Edit != nil {
		s.fixture.Edit(r.URL.Path, n, body)
	}
	answer(w, http.StatusOK, body)
}
