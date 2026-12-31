// Package copilotstudiotest is a fake of the Microsoft APIs the Copilot Studio
// connector reads, for tests and for a demo with no tenant: Entra ID's v2 token
// endpoint, the Power Platform inventory API, and Dataverse for any number of
// environments, all on one server. Its shapes are Microsoft's documented
// samples; no real tenant has been read.
//
// It behaves as Microsoft documents where that matters to the connector: the
// inventory refuses an app's own token with 403, a refresh token is replaced with
// each use, results come in pages, and Dataverse's next-page link is absolute.
package copilotstudiotest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// Fixture is what the fake tenant holds.
type Fixture struct {
	Tenant       string
	ClientID     string
	ClientSecret string
	// RefreshToken is the delegated grant's first refresh token.
	RefreshToken string
	// Agents are inventory rows as Microsoft's schema writes them.
	Agents []map[string]any
	// Environments are Dataverse's tables, by environment id.
	Environments map[string]Environment
	// PageSize is the rows per page of every list; 0 means 2, so tests page.
	PageSize int
	// StrictRefresh takes only the newest refresh token. Entra does not revoke a
	// refresh token when it hands out the next, so this is stricter than Microsoft,
	// for a test that the newest one is the one used.
	StrictRefresh bool
	// TokenSeconds is the life of every access token; 0 means 3600. A life
	// under two minutes makes the connector ask for a new token at each request.
	TokenSeconds int
}

// Environment is one environment's Dataverse tables.
type Environment struct {
	Bots                 []map[string]any
	Components           []map[string]any
	ConnectionReferences []map[string]any
	// Collections are the component collections each agent uses, by bot id:
	// Dataverse's bot_botcomponentcollection.
	Collections map[string][]string
	// RefuseCollections refuses the read of them, as Dataverse does for an
	// application user with no right to read botcomponentcollection.
	RefuseCollections bool
}

// Server is the fake.
type Server struct {
	*httptest.Server
	fixture Fixture

	mu sync.Mutex
	// refresh is the newest refresh token; valid holds every one handed out.
	refresh string
	valid   map[string]bool
	issued  int
	// Requests counts requests by path, for tests.
	Requests map[string]int
	// LastInventoryBody is the last inventory query, for tests.
	LastInventoryBody map[string]any
}

// NewServer starts the fake.
func NewServer(f Fixture) *Server {
	s := newServer(f)
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Handler is the fake's handler, for a command that serves it on a port of its own.
func Handler(f Fixture) http.Handler {
	return http.HandlerFunc(newServer(f).serve)
}

func newServer(f Fixture) *Server {
	s := &Server{fixture: f, refresh: f.RefreshToken, valid: map[string]bool{f.RefreshToken: true}, Requests: map[string]int{}}
	if s.fixture.PageSize == 0 {
		s.fixture.PageSize = 2
	}
	return s
}

func (s *Server) tokenLife() int {
	if s.fixture.TokenSeconds > 0 {
		return s.fixture.TokenSeconds
	}
	return 3600
}

// Settings are the connector settings that point at the sample tenant on this
// fake: the tenant, the client id, and the Dataverse of the default
// environment.
func (s *Server) Settings() map[string]string {
	return map[string]string{
		"tenant_id": s.fixture.Tenant, "client_id": s.fixture.ClientID,
		"dataverse": SampleDefaultEnvironment + "=" + s.DataverseURL(SampleDefaultEnvironment),
	}
}

// Credential is the client secret and the refresh token of the sample tenant.
func (s *Server) Credential() map[string]string {
	return map[string]string{"client_secret": s.fixture.ClientSecret, "refresh_token": s.fixture.RefreshToken}
}

// Endpoints are the login and inventory hosts of the connector, which a Runner
// or an Input takes in place of Microsoft's.
func (s *Server) Endpoints() map[string]string {
	return map[string]string{"login": s.URL, "inventory": s.URL}
}

// DataverseURL is the Dataverse URL of an environment on this fake.
func (s *Server) DataverseURL(env string) string { return s.URL + "/dv/" + env }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.Requests[r.URL.Path]++
	s.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
		s.token(w, r)
	case r.URL.Path == "/resourcequery/resources/query":
		s.inventory(w, r)
	case strings.HasPrefix(r.URL.Path, "/dv/"):
		s.dataverse(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	scope := r.PostForm.Get("scope")
	if !strings.HasPrefix(r.URL.Path, "/"+s.fixture.Tenant+"/") || r.PostForm.Get("client_id") != s.fixture.ClientID {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.issued++
	switch r.PostForm.Get("grant_type") {
	case "refresh_token":
		got := r.PostForm.Get("refresh_token")
		if got == "" || !s.valid[got] || (s.fixture.StrictRefresh && got != s.refresh) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "AADSTS70000: the grant is not valid"})
			return
		}
		s.refresh = fmt.Sprintf("refresh-%d", s.issued)
		s.valid[s.refresh] = true
		writeJSON(w, http.StatusOK, map[string]any{
			"token_type": "Bearer", "expires_in": s.tokenLife(), "scope": scope,
			"access_token": "delegated-" + strconv.Itoa(s.issued), "refresh_token": s.refresh,
		})
	case "client_credentials":
		if r.PostForm.Get("client_secret") != s.fixture.ClientSecret || s.fixture.ClientSecret == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token_type": "Bearer", "expires_in": s.tokenLife(), "access_token": "app-" + strconv.Itoa(s.issued)})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

// inventory answers one query. It reads only the type clause and the skip token, which
// is all the connector sends.
func (s *Server) inventory(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	switch {
	case r.Method != http.MethodPost || r.URL.Query().Get("api-version") != "2024-10-01":
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "BadRequest"}})
		return
	case strings.HasPrefix(auth, "Bearer app-"):
		// Microsoft: "Requests that use these identities return HTTP 403 Forbidden."
		writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]string{"code": "Forbidden"}})
		return
	case !strings.HasPrefix(auth, "Bearer delegated-"):
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]string{"code": "Unauthorized"}})
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "BadRequest"}})
		return
	}
	s.mu.Lock()
	s.LastInventoryBody = body
	s.mu.Unlock()
	start := 0
	if opts, ok := body["Options"].(map[string]any); ok {
		if tok, ok := opts["SkipToken"].(string); ok && tok != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(tok, "page-"))
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "InvalidSkipToken"}})
				return
			}
			start = n
		}
	}
	page, next := pageOf(s.fixture.Agents, start, s.fixture.PageSize)
	res := map[string]any{"totalRecords": len(s.fixture.Agents), "count": len(page), "resultTruncated": 1, "data": page}
	if next > 0 {
		res["skipToken"] = "page-" + strconv.Itoa(next)
		res["resultTruncated"] = 0
	}
	writeJSON(w, http.StatusOK, res)
}

func pageOf(rows []map[string]any, start, size int) ([]map[string]any, int) {
	if start >= len(rows) {
		return []map[string]any{}, 0
	}
	end := min(start+size, len(rows))
	if end == len(rows) {
		return rows[start:end], 0
	}
	return rows[start:end], end
}

// dataverse serves /dv/<environment>/api/data/v9.2/<table>.
func (s *Server) dataverse(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/dv/")
	env, table, ok := strings.Cut(rest, "/api/data/v9.2/")
	e, known := s.fixture.Environments[env]
	if !ok || !known {
		http.NotFound(w, r)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer app-") {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]string{"code": "0x80072560"}})
		return
	}
	var rows []map[string]any
	switch {
	case table == "bots":
		rows = e.Bots
		switch expand := r.URL.Query().Get("$expand"); {
		case expand == "":
		case expand != "bot_botcomponentcollection($select=botcomponentcollectionid)":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "0x80060888"}})
			return
		case e.RefuseCollections:
			writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]string{"code": "0x80040220", "message": "missing prvReadbotcomponentcollection privilege"}})
			return
		default:
			rows = e.expandCollections(r)
		}
	case table == "botcomponents":
		rows = e.Components
		// A lookup comes only when it is selected.
		const lookup = "_parentbotcomponentcollectionid_value"
		if !strings.Contains(r.URL.Query().Get("$select"), lookup) {
			rows = without(rows, lookup)
		}
		// The one filter the connector sends that narrows: a single agent's parts.
		if f := r.URL.Query().Get("$filter"); strings.Contains(f, "_parentbotid_value eq ") {
			id := strings.Fields(strings.SplitN(f, "_parentbotid_value eq ", 2)[1])[0]
			var mine []map[string]any
			for _, c := range rows {
				if strings.EqualFold(fmt.Sprint(c["_parentbotid_value"]), id) {
					mine = append(mine, c)
				}
			}
			rows = mine
		}
	case table == "connectionreferences":
		rows = e.ConnectionReferences
	default:
		http.NotFound(w, r)
		return
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("$skiptoken"))
	page, next := pageOf(rows, start, s.fixture.PageSize)
	res := map[string]any{"value": page}
	if next > 0 {
		u := url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path}
		q := r.URL.Query()
		q.Set("$skiptoken", strconv.Itoa(next))
		u.RawQuery = q.Encode()
		res["@odata.nextLink"] = u.String()
	}
	writeJSON(w, http.StatusOK, res)
}

// expandCollections is the bots, each with the collections it uses. Dataverse
// gives an expanded collection whole, with a link that names it.
func (e Environment) expandCollections(r *http.Request) []map[string]any {
	var out []map[string]any
	for _, bot := range e.Bots {
		row := maps.Clone(bot)
		id := fmt.Sprint(bot["botid"])
		used := []map[string]any{}
		for _, c := range e.Collections[id] {
			used = append(used, map[string]any{"botcomponentcollectionid": c})
		}
		row["bot_botcomponentcollection"] = used
		row["bot_botcomponentcollection@odata.nextLink"] = "http://" + r.Host + r.URL.Path + "(" + id + ")/bot_botcomponentcollection?$select=botcomponentcollectionid"
		out = append(out, row)
	}
	return out
}

// without is the rows with one column left out.
func without(rows []map[string]any, column string) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		out[i] = maps.Clone(row)
		delete(out[i], column)
	}
	return out
}
