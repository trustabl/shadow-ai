// Package agentforcetest is a fake of the Salesforce APIs the Agentforce connector
// reads, for tests and for a demo with no org: the client credentials token
// endpoint on My Domain, and SOQL through the REST API and the Tooling API, on one
// server. Its shapes are Salesforce's documented ones, except where a Developer
// Edition org showed otherwise (see the planner below).
//
// It behaves as Salesforce documents where that matters to the connector: each object
// is served by the API that documents it and refused by the other with INVALID_TYPE,
// a field an object does not have, or has only from a later API version, is
// INVALID_FIELD, results come in pages whose next link is a path on the instance, and
// a lapsed token is 401 INVALID_SESSION_ID. GenAiPluginDefinition, which Salesforce
// does not document, is served through the Tooling API with the fields an action's
// PluginId suggests: a guess, for the connector's sake, that no org has confirmed.
//
// GenAiPlannerDefinition is served by both APIs, as the Developer Edition org served
// it, and only the REST API has its LinkedBotVersionId: the Tooling API answers that
// column with INVALID_FIELD. An action's Metadata is answered for one row of a query
// only, and an action made in the Agentforce Builder has a record id for its
// InvocationTarget, as the org had, with the name in its Metadata.
package agentforcetest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Fixture is what the fake org holds.
type Fixture struct {
	// OrgID and UserID are the org's id and the run-as user's, which the token
	// response's identity URL names.
	OrgID, UserID string
	// ClientID and ClientSecret are the External Client App's.
	ClientID, ClientSecret string
	// Objects are each object's rows, by object name, as the API writes them.
	Objects map[string][]map[string]any
	// Refuse answers a query of an object with an error code instead, as an org that
	// lacks the object (INVALID_TYPE) or whose run-as user may not read it
	// (INSUFFICIENT_ACCESS) does, through both APIs.
	Refuse map[string]string
	// RefuseMetadata answers a query that selects an object's Metadata with this error
	// code, as a run-as user who may not read it gets (INSUFFICIENT_ACCESS).
	RefuseMetadata string
	// OnREST serves an object through the REST API instead of the Tooling API, for
	// an object Salesforce documents in neither (GenAiPluginDefinition).
	OnREST map[string]bool
	// PageSize is the rows per page; 0 means 2, so tests page.
	PageSize int
	// NextOrigin, when set, makes every next-page link an absolute URL on that origin,
	// for a test that the connector follows none.
	NextOrigin string
	// SessionToken, when set, is a token the fake always accepts, as a session
	// the Salesforce CLI holds: no login is made for it.
	SessionToken string
	// ExpireAfter ends every session once, after that many queries and pages, for a
	// test of a token that lapses in the middle of a read.
	ExpireAfter int
}

// object is what the fake knows of one object: the API that serves it, and its fields
// with the API version each arrived in.
type object struct {
	tooling bool
	// both serves the object through the REST API and the Tooling API alike; restOnly
	// are the fields only the REST API has, which the Tooling API refuses.
	both     bool
	restOnly map[string]bool
	// relations are the lookups a query may follow with a dotted field, such as
	// NamedCredentialReference.DeveloperName, by the relationship's name.
	relations map[string]relation
	fields    map[string]int
}

// relation is a lookup: the field holding the related record's id, and the related
// object.
type relation struct{ via, object string }

// objects are the documented fields of the objects the connector reads (Salesforce's
// Object Reference and Tooling API reference), and the version each arrived in where
// the page gives one after the object's own.
var objects = map[string]object{
	"Organization": {fields: map[string]int{"Id": 0, "Name": 0}},
	"BotDefinition": {fields: map[string]int{
		"Id": 0, "DeveloperName": 0, "MasterLabel": 0, "Description": 63, "Type": 60, "AgentType": 62,
		"AgentTemplate": 63, "BotSource": 64, "BotUserId": 0,
	}},
	"BotVersion": {fields: map[string]int{
		"Id": 0, "BotDefinitionId": 0, "DeveloperName": 0, "VersionNumber": 0, "Status": 0,
		"CopilotPrimaryLanguage": 60, "ToneType": 60,
	}},
	"GenAiPlannerDefinition": {both: true, restOnly: map[string]bool{"LinkedBotVersionId": true}, fields: map[string]int{
		"Id": 0, "DeveloperName": 0, "MasterLabel": 0, "Description": 0, "PlannerType": 0, "LinkedBotVersionId": 0,
	}},
	"GenAiFunctionDefinition": {tooling: true, fields: map[string]int{
		"Id": 0, "DeveloperName": 0, "MasterLabel": 0, "Description": 0, "InvocationTarget": 0,
		"InvocationTargetType": 0, "IsConfirmationRequired": 0, "ParentId": 62, "PlannerId": 65, "PluginId": 65,
		"Metadata": 0,
	}},
	"GenAiPluginDefinition": {tooling: true, fields: map[string]int{
		"Id": 0, "DeveloperName": 0, "MasterLabel": 0, "Description": 0, "PlannerId": 0,
	}},
	"ExternalServiceRegistration": {tooling: true, fields: map[string]int{
		"Id": 0, "DeveloperName": 0, "MasterLabel": 0, "Description": 0, "ServiceName": 63, "Status": 0,
		"RegistrationProviderType": 0, "NamedCredential": 0, "NamedCredentialReferenceId": 0,
	}, relations: map[string]relation{
		"NamedCredentialReference": {via: "NamedCredentialReferenceId", object: "NamedCredential"},
	}},
	"NamedCredential": {tooling: true, fields: map[string]int{
		"Id": 0, "DeveloperName": 0, "MasterLabel": 0, "NamedCredentialType": 0, "CalloutStatus": 58, "PrincipalType": 0,
	}},
}

// Server is the fake.
type Server struct {
	*httptest.Server
	fixture Fixture

	mu      sync.Mutex
	tokens  map[string]bool
	issued  int
	reads   int
	cursors map[string]cursor
	// Requests counts requests by path, for tests.
	Requests map[string]int
	// Queries holds every SOQL statement asked, with "tooling " before those asked
	// through the Tooling API, for tests.
	Queries []string
}

type cursor struct {
	rows    []map[string]any
	tooling bool
}

// NewServer starts the fake.
func NewServer(f Fixture) *Server {
	s := newServer(f)
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Handler is the fake's handler, for a caller that serves it on a port of its own.
func Handler(f Fixture) http.Handler {
	return http.HandlerFunc(newServer(f).serve)
}

func newServer(f Fixture) *Server {
	s := &Server{fixture: f, tokens: map[string]bool{}, cursors: map[string]cursor{}, Requests: map[string]int{}}
	if s.fixture.PageSize == 0 {
		s.fixture.PageSize = 2
	}
	return s
}

// ExpireTokens ends every session, as an org's session timeout does.
func (s *Server) ExpireTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = map[string]bool{}
}

// Issued is how many tokens the fake has handed out.
func (s *Server) Issued() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issued
}

var dataPath = regexp.MustCompile(`^/services/data/v([0-9]{2,3})\.0/(tooling/)?query/?(.*)$`)

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.Requests[r.URL.Path]++
	s.mu.Unlock()
	if r.URL.Path == "/services/oauth2/token" {
		s.token(w, r)
		return
	}
	m := dataPath.FindStringSubmatch(r.URL.Path)
	if m == nil || r.Method != http.MethodGet {
		sfError(w, http.StatusNotFound, "NOT_FOUND", "The requested resource does not exist")
		return
	}
	s.mu.Lock()
	s.reads++
	if s.reads == s.fixture.ExpireAfter {
		s.tokens = map[string]bool{}
	}
	s.mu.Unlock()
	if !s.authorized(r) {
		sfError(w, http.StatusUnauthorized, "INVALID_SESSION_ID", "Session expired or invalid")
		return
	}
	version, _ := strconv.Atoi(m[1])
	tooling := m[2] != ""
	if m[3] != "" {
		s.nextPage(w, r, m[3], tooling, version)
		return
	}
	s.query(w, r.URL.Query().Get("q"), tooling, version)
}

func (s *Server) authorized(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	defer s.mu.Unlock()
	return ok && (s.tokens[token] || (s.fixture.SessionToken != "" && token == s.fixture.SessionToken))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json;charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// sfError is the REST API's error body: a list of errors.
func sfError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, []map[string]string{{"message": message, "errorCode": code}})
}

// token is the client credentials flow: the app's id and secret in the form or in a
// Basic header, and a token, the instance and the identity URL back.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("grant_type") != "client_credentials" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type", "error_description": "grant type not supported"})
		return
	}
	id, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	if basic, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Basic "); ok {
		if raw, err := base64.StdEncoding.DecodeString(basic); err == nil {
			id, secret, _ = strings.Cut(string(raw), ":")
		}
	}
	switch {
	case id != s.fixture.ClientID:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_id", "error_description": "client identifier invalid"})
		return
	case secret != s.fixture.ClientSecret:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client", "error_description": "invalid client credentials"})
		return
	}
	s.mu.Lock()
	s.issued++
	token := fmt.Sprintf("%s!fake-session-%d", s.fixture.OrgID, s.issued)
	s.tokens[token] = true
	s.mu.Unlock()
	origin := origin(r)
	writeJSON(w, http.StatusOK, map[string]string{
		"access_token": token,
		"instance_url": origin,
		"id":           origin + "/id/" + s.fixture.OrgID + "/" + s.fixture.UserID,
		"token_type":   "Bearer",
		"scope":        "api",
		"issued_at":    "1794067200000",
		"signature":    "ZmFrZS1zaWduYXR1cmU=",
	})
}

func origin(r *http.Request) string {
	if r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

var (
	soqlShape = regexp.MustCompile(`(?is)^\s*SELECT\s+(.+?)\s+FROM\s+(\w+)(?:\s+WHERE\s+(.+?))?(?:\s+ORDER\s+BY\s+\w+(?:\s+(?:ASC|DESC))?)?\s*$`)
	condShape = regexp.MustCompile(`^(\w+)\s*(!=|=)\s*(?:'([^']*)'|(null))$`)
	andSplit  = regexp.MustCompile(`(?i)\s+AND\s+`)
)

// query runs a statement of the shapes the connector sends: SELECT fields FROM one
// object, a WHERE of = and != conditions joined by AND, and an ORDER BY one field.
func (s *Server) query(w http.ResponseWriter, soql string, tooling bool, version int) {
	s.mu.Lock()
	if tooling {
		s.Queries = append(s.Queries, "tooling "+soql)
	} else {
		s.Queries = append(s.Queries, soql)
	}
	s.mu.Unlock()
	m := soqlShape.FindStringSubmatch(soql)
	if m == nil {
		sfError(w, http.StatusBadRequest, "MALFORMED_QUERY", "unexpected token")
		return
	}
	name := m[2]
	obj, known := objects[name]
	if code := s.fixture.Refuse[name]; code != "" {
		sfError(w, http.StatusBadRequest, code, "sObject type '"+name+"' is not supported.")
		return
	}
	if !known || (!obj.both && (obj.tooling && !s.fixture.OnREST[name]) != tooling) {
		sfError(w, http.StatusBadRequest, "INVALID_TYPE", "sObject type '"+name+"' is not supported.")
		return
	}
	var fields, dotted []string
	for _, f := range strings.Split(m[1], ",") {
		f = strings.TrimSpace(f)
		if name, field, isDotted := strings.Cut(f, "."); isDotted {
			rel, known := obj.relations[name]
			since, has := objects[rel.object].fields[field]
			if !known || !has || since > version {
				sfError(w, http.StatusBadRequest, "INVALID_FIELD", "No such column '"+f+"' on entity '"+name+"'.")
				return
			}
			dotted = append(dotted, f)
			continue
		}
		since, ok := obj.fields[f]
		if ok && f == "Metadata" && s.fixture.RefuseMetadata != "" {
			sfError(w, http.StatusBadRequest, s.fixture.RefuseMetadata, "insufficient access rights on object id")
			return
		}
		if !ok || since > version || (tooling && obj.restOnly[f]) {
			sfError(w, http.StatusBadRequest, "INVALID_FIELD", "No such column '"+f+"' on entity '"+name+"'.")
			return
		}
		fields = append(fields, f)
	}
	var conds [][]string
	if m[3] != "" {
		for _, c := range andSplit.Split(strings.TrimSpace(m[3]), -1) {
			cm := condShape.FindStringSubmatch(strings.TrimSpace(c))
			if cm == nil {
				sfError(w, http.StatusBadRequest, "MALFORMED_QUERY", "unexpected token")
				return
			}
			if _, ok := obj.fields[cm[1]]; !ok {
				sfError(w, http.StatusBadRequest, "INVALID_FIELD", "No such column '"+cm[1]+"' on entity '"+name+"'.")
				return
			}
			conds = append(conds, cm[1:])
		}
	}
	var rows []map[string]any
	for _, row := range s.fixture.Objects[name] {
		if !matches(row, conds) {
			continue
		}
		out := map[string]any{"attributes": map[string]string{
			"type": name, "url": fmt.Sprintf("/services/data/v%d.0/%ssobjects/%s/%v", version, toolingPath(tooling), name, row["Id"]),
		}}
		for _, f := range fields {
			out[f] = row[f]
		}
		for _, f := range dotted {
			name, field, _ := strings.Cut(f, ".")
			rel := obj.relations[name]
			target := s.relatedRow(rel, row)
			if target == nil {
				out[name] = nil
				continue
			}
			related, ok := out[name].(map[string]any)
			if !ok {
				related = map[string]any{"attributes": map[string]string{
					"type": rel.object,
					"url":  fmt.Sprintf("/services/data/v%d.0/%ssobjects/%s/%v", version, toolingPath(tooling), rel.object, target["Id"]),
				}}
				out[name] = related
			}
			related[field] = target[field]
		}
		rows = append(rows, out)
	}
	// The Tooling API answers Metadata for one row of a query only.
	if slices.Contains(fields, "Metadata") && len(rows) > 1 {
		sfError(w, http.StatusBadRequest, "MALFORMED_QUERY", fmt.Sprintf(
			"When retrieving results with Metadata or FullName fields, the query qualifications must specify no more than one row for retrieval. Result size: %d", len(rows)))
		return
	}
	s.page(w, rows, tooling, version)
}

// relatedRow is the record a lookup of row points to, or nil when it points to none.
func (s *Server) relatedRow(rel relation, row map[string]any) map[string]any {
	id, _ := row[rel.via].(string)
	if id == "" {
		return nil
	}
	for _, r := range s.fixture.Objects[rel.object] {
		if r["Id"] == id {
			return r
		}
	}
	return nil
}

// matches applies conditions of field, operator, quoted value, null.
func matches(row map[string]any, conds [][]string) bool {
	for _, c := range conds {
		field, op, value, isNull := c[0], c[1], c[2], c[3] == "null"
		v, has := row[field]
		equal := (isNull && (!has || v == nil)) || (!isNull && has && fmt.Sprint(v) == value)
		if (op == "=") != equal {
			return false
		}
	}
	return true
}

func toolingPath(tooling bool) string {
	if tooling {
		return "tooling/"
	}
	return ""
}

// page answers with the first page of rows and keeps the rest behind a locator.
func (s *Server) page(w http.ResponseWriter, rows []map[string]any, tooling bool, version int) {
	size := s.fixture.PageSize
	body := map[string]any{"totalSize": len(rows), "done": true, "records": rows}
	if len(rows) > size {
		s.mu.Lock()
		locator := fmt.Sprintf("01gFAKE%08d", len(s.cursors)+1)
		s.cursors[locator] = cursor{rows: rows, tooling: tooling}
		s.mu.Unlock()
		body["records"] = rows[:size]
		body["done"] = false
		body["nextRecordsUrl"] = s.nextURL(version, tooling, locator, size)
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) nextURL(version int, tooling bool, locator string, offset int) string {
	next := fmt.Sprintf("/services/data/v%d.0/%squery/%s-%d", version, toolingPath(tooling), locator, offset)
	if s.fixture.NextOrigin != "" {
		return s.fixture.NextOrigin + next
	}
	return next
}

// nextPage answers a next-page link: <locator>-<offset>.
func (s *Server) nextPage(w http.ResponseWriter, _ *http.Request, ref string, tooling bool, version int) {
	locator, offsetText, _ := strings.Cut(ref, "-")
	offset, err := strconv.Atoi(offsetText)
	s.mu.Lock()
	c, ok := s.cursors[locator]
	s.mu.Unlock()
	if err != nil || !ok || c.tooling != tooling || offset < 0 || offset > len(c.rows) {
		sfError(w, http.StatusBadRequest, "INVALID_QUERY_LOCATOR", "invalid query locator")
		return
	}
	end := min(offset+s.fixture.PageSize, len(c.rows))
	body := map[string]any{"totalSize": len(c.rows), "done": end == len(c.rows), "records": c.rows[offset:end]}
	if end < len(c.rows) {
		body["nextRecordsUrl"] = s.nextURL(version, tooling, locator, end)
	}
	writeJSON(w, http.StatusOK, body)
}
