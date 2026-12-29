// Package litellmtest is a fake of the LiteLLM management API the litellm connector
// reads, for tests and for a demo with no gateway. Its rows are written by hand from
// LiteLLM's source, version 1.115.1, and are not a recording: they have the fields
// that version returns, and every field the connector must never keep holds a value
// with Planted in it. It pages its listings and checks the key, as LiteLLM does.
package litellmtest

import (
	"crypto/sha256"
	"encoding/hex"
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
	// SampleAPIKey is the viewer's key of the sample. It opens nothing.
	SampleAPIKey = "sk-fake-litellm-viewer-key-for-tests"
	// Planted is in every value of a row that must never leave the gateway.
	Planted = "PLANTEDSECRET"
)

// The sample's agents, people, teams and MCP servers.
const (
	SampleTriageAgent   = "agt-ticket-triage"
	SampleResearchAgent = "agt-research"
	SampleInvoiceAgent  = "agt-invoices"
	SampleViewer        = "discover-viewer"
	SampleDana          = "u-dana"
	SampleOmar          = "u-omar"
	SampleService       = "svc-nightly-report"
	SampleSupportTeam   = "team-support"
	SampleDataTeam      = "team-data"
	SampleGitHub        = "srv-github"
	SampleTickets       = "srv-tickets"
	SampleStatus        = "srv-status"
)

// Row is one record as LiteLLM writes it.
type Row = map[string]any

// Fixture is what the fake gateway holds.
type Fixture struct {
	// APIKey is the only key the fake takes.
	APIKey string
	// Self is the record of that key. Nil is a master key, which LiteLLM does not list.
	Self  Row
	Users []Row
	Keys  []Row
	// Teams hold their object_permission, which only GET /team/info gives.
	Teams []Row
	// Agents are every agent registered; Granted are the ids the key's listing shows.
	Agents  []Row
	Granted []string
	Servers []Row
	// PageSize is the rows per page; 0 means 2, so that tests page.
	PageSize int
	// Status answers a path with a status and an error instead of its rows.
	Status map[string]int
	// Edit, when set, may change a page of a listing before it is sent.
	Edit func(path string, page int, body map[string]any)
}

// Hash is how LiteLLM names a key in its records.
func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func row(base Row, fields Row) Row {
	maps.Copy(base, fields)
	return base
}

// Key is the record of a virtual key. The name only tells it from the others.
func Key(name string, fields Row) Row {
	return row(Row{
		"key_id": nil, "token": Hash("sk-" + Planted + name), "key_name": "sk-..." + Planted, "key_alias": Planted + " alias " + name,
		"spend": 1.25, "max_budget": nil, "expires": nil, "models": []string{}, "aliases": Row{Planted: Planted},
		"config": Row{"api_key": Planted}, "user_id": nil, "team_id": nil, "agent_id": nil, "project_id": nil,
		"max_parallel_requests": nil, "metadata": Row{"note": Planted, "headers": Row{"x-api-key": Planted}},
		"tpm_limit": nil, "rpm_limit": nil, "tpd_limit": nil, "budget_duration": nil, "allowed_routes": []string{},
		"permissions": Row{"get_spend_routes": Planted}, "model_max_budget": Row{}, "blocked": nil, "litellm_budget_table": nil,
		"budget_id": nil, "org_id": nil, "created_by": Planted, "last_active": nil, "object_permission": nil,
		"object_permission_id": nil, "access_group_ids": []string{}, "budget_limits": nil,
	}, fields)
}

// User is the record of a person or a service that can hold keys.
func User(id string, fields Row) Row {
	return row(Row{
		"user_id": id, "user_alias": Planted, "user_email": nil, "user_role": "internal_user", "teams": []string{},
		"models": []string{}, "max_budget": nil, "spend": 3.5, "tpm_limit": nil, "rpm_limit": nil, "max_parallel_requests": nil,
		"budget_limits": nil, "metadata": Row{"note": Planted}, "sso_user_id": Planted, "object_permission_id": nil, "object_permission": nil,
	}, fields)
}

// Team is the record of a team.
func Team(id, alias string, fields Row) Row {
	return row(Row{
		"team_id": id, "team_alias": alias, "organization_id": nil, "models": []string{}, "max_budget": nil, "soft_budget": nil,
		"tpm_limit": nil, "rpm_limit": nil, "tpd_limit": nil, "max_parallel_requests": nil, "budget_limits": nil, "blocked": false,
		"access_group_ids": []string{}, "object_permission_id": nil, "object_permission": nil,
		"metadata":           Row{"logging": Row{"secret_key": Planted}},
		"members_with_roles": []Row{{"user_id": Planted, "user_email": strings.ToLower(Planted) + "@corp.test", "role": "admin"}},
	}, fields)
}

// Agent is the record of an agent registered in the gateway.
func Agent(id, name string, fields Row) Row {
	return row(Row{
		"agent_id": id, "agent_name": name, "enabled": true, "identity_managed": false,
		"litellm_params":    Row{"api_key": Planted, "api_base": "https://agents.corp.test/" + Planted + "/run", "model": Planted},
		"agent_card_params": Row{"description": Planted + " prompt", "url": "https://agents.corp.test/" + Planted, "skills": []Row{{"examples": []string{Planted}}}},
		"static_headers":    Row{"Authorization": "Bearer " + Planted}, "extra_headers": []string{Planted},
		"object_permission": nil, "access_group_ids": []string{}, "keys": nil, "kill_switch": Row{"reason": Planted},
		"tpm_limit": nil, "rpm_limit": nil, "session_tpm_limit": nil, "session_rpm_limit": nil,
	}, fields)
}

// Server is the record of an MCP server behind the gateway.
func Server(id, name, alias string, fields Row) Row {
	return row(Row{
		"server_id": id, "server_name": name, "alias": alias, "transport": "http", "auth_type": "bearer_token",
		"description": Planted + " description", "instructions": Planted + " You are a helpful server",
		"url": "https://mcp.corp.test/" + Planted + "/mcp?key=" + Planted, "spec_path": Planted,
		"credentials": Row{"auth_value": Planted}, "static_headers": Row{"x-api-key": Planted}, "extra_headers": []string{Planted},
		"env": Row{"TOKEN": Planted}, "command": Planted, "args": []string{Planted}, "mcp_info": Row{"description": Planted},
		"authorization_url": "https://login.corp.test/" + Planted, "token_url": "https://login.corp.test/" + Planted + "/token",
		"health_check_error": Planted, "teams": []Row{}, "mcp_access_groups": []string{}, "allowed_tools": []string{},
		"allow_all_keys": false, "approval_status": "active", "submitted_by": nil,
	}, fields)
}

// Permission is what a key, a team or an agent is granted of MCP. LiteLLM's database
// keeps an empty list for what was never set.
func Permission(fields Row) Row {
	return row(Row{
		"object_permission_id": Planted, "mcp_servers": []string{}, "mcp_access_groups": []string{}, "mcp_tool_permissions": nil,
		"mcp_toolsets": []string{}, "blocked_tools": []string{Planted}, "vector_stores": []string{Planted}, "agents": []string{},
		"agent_access_groups": []string{}, "models": []string{}, "search_tools": []string{}, "skills": []string{Planted},
	}, fields)
}

// Sample is a gateway the connector reads in full: three agents, one of them held to
// a limit by its key and one by its own record; two people, a service and a team
// that hold keys; three MCP servers; and a blocked, an expired and a dashboard key,
// which are nobody's access.
func Sample() Fixture {
	return Fixture{
		APIKey: SampleAPIKey,
		Self:   Key("viewer", Row{"token": Hash(SampleAPIKey), "user_id": SampleViewer}),
		Users: []Row{
			User("default_user_id", Row{"user_role": "proxy_admin", "max_budget": 100}),
			User(SampleViewer, Row{"user_role": "proxy_admin_viewer"}),
			User(SampleDana, Row{"user_email": "Dana@corp.test"}),
			User(SampleOmar, Row{"user_email": "omar@corp.test", "max_budget": 50, "models": []string{"gpt-5-mini"}}),
			User(SampleService, nil),
		},
		Keys: []Row{
			Key("viewer", Row{"token": Hash(SampleAPIKey), "user_id": SampleViewer}),
			Key("triage", Row{"agent_id": SampleTriageAgent, "user_id": SampleDana, "team_id": SampleSupportTeam, "max_budget": 20,
				"object_permission": Permission(Row{"mcp_servers": []string{SampleGitHub}})}),
			Key("research", Row{"agent_id": SampleResearchAgent, "user_id": SampleOmar, "team_id": SampleDataTeam}),
			Key("dana", Row{"user_id": SampleDana, "models": []string{"claude-sonnet-5", "openai/*"}, "team_id": SampleDataTeam}),
			Key("dana-free", Row{"user_id": SampleDana, "team_id": SampleDataTeam}),
			Key("omar", Row{"user_id": SampleOmar}),
			Key("nightly", Row{"user_id": SampleService, "litellm_budget_table": Row{"rpm_limit": 10, "max_budget": nil}}),
			Key("support-app", Row{"team_id": SampleSupportTeam}),
			Key("former", Row{"user_id": "u-former", "blocked": true}),
			Key("trial", Row{"user_id": "u-trial", "expires": "2026-01-01T00:00:00Z"}),
			Key("dashboard", Row{"user_id": "u-console", "team_id": "litellm-dashboard"}),
		},
		Teams: []Row{
			Team(SampleSupportTeam, "support", Row{"models": []string{"gpt-5"}, "object_permission_id": "op-support",
				"object_permission": Permission(Row{"mcp_servers": []string{"github", "tickets"}})}),
			Team(SampleDataTeam, "data", nil),
			Team("team-idle", "idle", nil),
		},
		Agents: []Row{
			Agent(SampleTriageAgent, "Ticket triage", nil),
			Agent(SampleResearchAgent, "Research helper", Row{"session_rpm_limit": 5}),
			Agent(SampleInvoiceAgent, "Invoice matcher", Row{"identity_managed": true, "rpm_limit": 30,
				"object_permission": Permission(Row{"models": []string{"gpt-5"}, "mcp_tool_permissions": Row{SampleTickets: []string{"find_ticket"}}})}),
		},
		Granted: []string{SampleInvoiceAgent},
		Servers: []Row{
			Server(SampleGitHub, "github_mcp", "github", Row{"allowed_tools": []string{"create_issue", "list_issues"}}),
			Server(SampleTickets, "tickets", "", nil),
			Server(SampleStatus, "status_page", "status", Row{"allow_all_keys": true}),
		},
	}
}

// Fake is the fake gateway.
type Fake struct {
	*httptest.Server
	fixture Fixture

	mu       sync.Mutex
	requests []string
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
	return &Fake{fixture: f}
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

// refuse answers as LiteLLM does: in words that repeat what was sent.
func refuse(w http.ResponseWriter, status int) {
	answer(w, status, Row{"error": Row{"message": "Authentication Error, key=" + Planted, "type": "auth_error", "param": Planted, "code": strconv.Itoa(status)}})
}

func (s *Fake) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
	s.mu.Unlock()
	path := r.URL.Path
	switch status := s.fixture.Status[path]; {
	case r.Method != http.MethodGet:
		refuse(w, http.StatusMethodNotAllowed)
	case r.Header.Get("Authorization") != "Bearer "+s.fixture.APIKey:
		refuse(w, http.StatusUnauthorized)
	case status != 0:
		refuse(w, status)
	case path == "/key/info" && s.fixture.Self != nil:
		answer(w, http.StatusOK, Row{"key": s.fixture.APIKey, "info": s.fixture.Self})
	case path == "/user/list":
		id := strings.ToLower(r.URL.Query().Get("user_ids"))
		s.page(w, r, "users", "total", "page_size", slices.DeleteFunc(slices.Clone(s.fixture.Users), func(u Row) bool {
			return !strings.Contains(strings.ToLower(u["user_id"].(string)), id)
		}))
	case path == "/key/list":
		s.page(w, r, "keys", "total_count", "size", s.fixture.Keys)
	case path == "/v2/team/list":
		var listed []Row
		for _, t := range s.fixture.Teams {
			t = maps.Clone(t)
			delete(t, "object_permission")
			listed = append(listed, t)
		}
		s.page(w, r, "teams", "total", "page_size", listed)
	case path == "/team/info":
		id := r.URL.Query().Get("team_id")
		if t := find(s.fixture.Teams, "team_id", id); t != nil {
			answer(w, http.StatusOK, Row{"team_id": id, "team_info": t, "keys": []Row{{"token": Planted}}, "team_memberships": []Row{}})
			return
		}
		refuse(w, http.StatusNotFound)
	case path == "/v1/agents":
		listed := []Row{}
		for _, id := range s.fixture.Granted {
			listed = append(listed, find(s.fixture.Agents, "agent_id", id))
		}
		answer(w, http.StatusOK, listed)
	case strings.HasPrefix(path, "/v1/agents/"):
		if a := find(s.fixture.Agents, "agent_id", strings.TrimPrefix(path, "/v1/agents/")); a != nil {
			answer(w, http.StatusOK, a)
			return
		}
		refuse(w, http.StatusNotFound)
	case path == "/v1/mcp/server":
		answer(w, http.StatusOK, append([]Row{}, s.fixture.Servers...))
	default:
		refuse(w, http.StatusNotFound)
	}
}

func find(rows []Row, field, id string) Row {
	for _, r := range rows {
		if r[field] == id {
			return r
		}
	}
	return nil
}

// page answers one page of a listing. It gives at most PageSize rows, however many
// are asked for.
func (s *Fake) page(w http.ResponseWriter, r *http.Request, rows, total, size string, all []Row) {
	query := r.URL.Query()
	page, _ := strconv.Atoi(query.Get("page"))
	per, _ := strconv.Atoi(query.Get(size))
	if page < 1 || per < 1 || per > 100 {
		refuse(w, http.StatusUnprocessableEntity)
		return
	}
	per = min(per, s.fixture.PageSize)
	from := min((page-1)*per, len(all))
	body := Row{rows: append([]Row{}, all[from:min(from+per, len(all))]...), total: len(all), "total_pages": (len(all) + per - 1) / per}
	if s.fixture.Edit != nil {
		s.fixture.Edit(r.URL.Path, page, body)
	}
	answer(w, http.StatusOK, body)
}
