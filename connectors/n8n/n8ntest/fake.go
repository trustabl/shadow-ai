// Package n8ntest is a fake of the n8n public API the n8n connector reads,
// for tests and for a demo with no instance. Its sample is a recording: the workflow
// listing a real n8n 2.46.6 returned, in Docker, for three workflows made through its
// public API (testdata/workflows.json; the publisher's name replaced). It pages that
// listing by cursor and checks the API key, as n8n does. It also serves n8n 3's
// Agents API: the sample's is empty, and AgentSample is a recording of a 3.6.5
// instance with standalone agents (testdata/agents.json).
package n8ntest

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
)

//go:embed testdata/workflows.json
var recorded []byte

//go:embed testdata/agents.json
var recordedAgents []byte

// SampleAPIKey is the fake's key. It is not an n8n key.
const SampleAPIKey = "n8n-fake-api-key-for-tests-only"

// The sample's workflows and agent nodes, as the recording names them.
const (
	SampleExpenseWorkflow = "5za0ObaPnrWxIK3r"
	SampleSupportWorkflow = "TYRPlIieB4jyWnOS"
	SampleRefundWorkflow  = "miDv2LSkLQ8Q9zVj"
	SampleSupportAgent    = "9f1ee5dc-5f16-4e27-9eb8-d4860d9b4d5d"
	SampleSupervisor      = "0685113c-eea4-4222-ba09-7f8c5632dab1"
	SamplePolicyChecker   = "a8862c14-7156-424a-9257-fef39c57c65a"
)

// The agent sample's standalone agents, workflows and nodes, as the recording names
// them.
const (
	SampleOrdersAgent        = "qumsrKcC5JKbuk5Z"
	SampleMCPAgent           = "UrZeidAVJpsz4WXx"
	SampleHelpdeskAgent      = "u6FmYFwIneMowkai"
	SampleUnconfiguredAgent  = "lSDuDd30LLzUqSSv"
	SampleDeskWorkflow       = "KG1XoUS1GR0ByfsG"
	SampleDeskRouter         = "a190f3e0-5a2c-439a-87b9-a4e909c775ec"
	SampleInlineHelper       = "cc9ca10a-6a84-4157-b2ed-7c40bdcd0d7f"
	SampleDatabricksWorkflow = "YCp7lYDQhEU3SOf5"
	SampleDatabricksAnalyst  = "b698a16b-6a70-4134-a57a-4684482e274c"
)

// Agent is a standalone agent: its listing entry, and its versions by id as
// GET /api/v1/agents/{agentId}/versions/{versionId} returns them.
type Agent struct {
	Listed   map[string]any            `json:"listed"`
	Versions map[string]map[string]any `json:"versions"`
}

// Fixture is what the fake instance holds.
type Fixture struct {
	APIKey string
	// Workflows are the workflow objects of GET /api/v1/workflows, as n8n writes them.
	Workflows []map[string]any
	// PageSize is the workflows per page; 0 means 2, so tests page.
	PageSize int
	// Agents are the standalone agents of the Agents API.
	Agents []Agent
	// AgentPageSize is the agents per page; 0 means 2, so tests page.
	AgentPageSize int
	// NoAgentScopes answers every Agents API path with 403, as a key without the
	// agent scopes gets.
	NoAgentScopes bool
	// NoAgentsAPI answers every Agents API path with 404, as an n8n without it does.
	NoAgentsAPI bool
}

// Sample is the recording.
func Sample() Fixture {
	var page struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recorded, &page); err != nil {
		panic("n8ntest: the recording is not JSON: " + err.Error())
	}
	return Fixture{APIKey: SampleAPIKey, Workflows: page.Data}
}

// AgentSample is the recording of a real n8n 3.6.5: four standalone agents (one
// published with a later draft, one available in MCP, one draft, one with no model)
// and two workflows that call agents.
func AgentSample() Fixture {
	var rec struct {
		Agents    []Agent          `json:"agents"`
		Workflows []map[string]any `json:"workflows"`
	}
	if err := json.Unmarshal(recordedAgents, &rec); err != nil {
		panic("n8ntest: the agent recording is not JSON: " + err.Error())
	}
	return Fixture{APIKey: SampleAPIKey, Workflows: rec.Workflows, Agents: rec.Agents}
}

// Server is the fake.
type Server struct {
	*httptest.Server
	fixture Fixture

	mu sync.Mutex
	// Requests counts the listing's requests, for tests.
	Requests int
	// LastQuery is the last listing's query string, for tests.
	LastQuery string
	// AgentRequests counts every Agents API request, for tests.
	AgentRequests int
	// LastAgentQuery is the last agent listing's query string, for tests.
	LastAgentQuery string
}

// NewServer starts the fake.
func NewServer(f Fixture) *Server {
	s := newServer(f)
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Handler is the fake's handler, for a command that serves it on a port of its own.
func Handler(f Fixture) http.Handler { return http.HandlerFunc(newServer(f).serve) }

func newServer(f Fixture) *Server {
	if f.PageSize == 0 {
		f.PageSize = 2
	}
	if f.AgentPageSize == 0 {
		f.AgentPageSize = 2
	}
	return &Server{fixture: f}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/agents" || strings.HasPrefix(r.URL.Path, "/api/v1/agents/") {
		s.serveAgents(w, r)
		return
	}
	if r.URL.Path != "/api/v1/workflows" || r.Method != http.MethodGet {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
		return
	}
	if r.Header.Get("X-N8N-API-KEY") != s.fixture.APIKey {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
		return
	}
	s.mu.Lock()
	s.Requests++
	s.LastQuery = r.URL.RawQuery
	s.mu.Unlock()
	offset := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		raw, err := base64.RawURLEncoding.DecodeString(c)
		n, convErr := strconv.Atoi(string(raw))
		if err != nil || convErr != nil || n < 0 || n > len(s.fixture.Workflows) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "An invalid cursor was provided"})
			return
		}
		offset = n
	}
	end := min(offset+s.fixture.PageSize, len(s.fixture.Workflows))
	body := map[string]any{"data": s.fixture.Workflows[offset:end], "nextCursor": nil}
	if end < len(s.fixture.Workflows) {
		body["nextCursor"] = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	writeJSON(w, http.StatusOK, body)
}

// serveAgents answers the Agents API: the listing, and one version of one agent.
func (s *Server) serveAgents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || s.fixture.NoAgentsAPI {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
		return
	}
	if r.Header.Get("X-N8N-API-KEY") != s.fixture.APIKey {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Unauthorized"})
		return
	}
	s.mu.Lock()
	s.AgentRequests++
	if r.URL.Path == "/api/v1/agents" {
		s.LastAgentQuery = r.URL.RawQuery
	}
	s.mu.Unlock()
	if s.fixture.NoAgentScopes {
		writeJSON(w, http.StatusForbidden, map[string]string{"message": "Forbidden"})
		return
	}
	if r.URL.Path == "/api/v1/agents" {
		s.listAgents(w, r)
		return
	}
	// /api/v1/agents/{agentId}/versions/{versionId}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/agents/"), "/")
	if len(parts) == 3 && parts[1] == "versions" {
		for _, a := range s.fixture.Agents {
			if a.Listed["id"] != parts[0] {
				continue
			}
			if v, ok := a.Versions[parts[2]]; ok {
				writeJSON(w, http.StatusOK, v)
				return
			}
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	offset := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		raw, err := base64.RawURLEncoding.DecodeString(c)
		n, convErr := strconv.Atoi(string(raw))
		if err != nil || convErr != nil || n < 0 || n > len(s.fixture.Agents) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "An invalid cursor was provided"})
			return
		}
		offset = n
	}
	end := min(offset+s.fixture.AgentPageSize, len(s.fixture.Agents))
	data := []map[string]any{}
	for _, a := range s.fixture.Agents[offset:end] {
		data = append(data, a.Listed)
	}
	body := map[string]any{"data": data, "nextCursor": nil}
	if end < len(s.fixture.Agents) {
		body["nextCursor"] = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	writeJSON(w, http.StatusOK, body)
}
