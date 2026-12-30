// Package oktatest is a stand-in Okta org for tests: the org authorization
// server's token endpoint, the Apps API, the System Log and the whoami call, as
// Okta documents them. Every org, person and app in it is made up. Its tokens
// and nonces are counters.
package oktatest

import (
	"crypto"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/fakeauth"
)

// Fake is a stand-in Okta org. Set its fields before calling Handler.
type Fake struct {
	// ClientID is the API service app's client id, and PublicKey the key its
	// client assertions must verify with. A nil PublicKey accepts any assertion.
	ClientID  string
	PublicKey crypto.PublicKey
	// APIToken is an SSWS token the API takes, or "".
	APIToken string
	// RequireDPoP makes the token endpoint ask for a DPoP proof and a nonce, as
	// a new service app does, and the API check the proof on every request.
	RequireDPoP bool
	// GrantedScopes are the scopes granted to the service app. As on a live org,
	// a token holds the requested scopes that were granted and leaves out the
	// rest, and a request for none that was granted is refused with
	// consent_required.
	GrantedScopes []string
	Apps          []map[string]any
	Events        []map[string]any
	// PageSize is how many items a page holds, so tests can see paging.
	PageSize int
	// Now is the time the System Log's default window counts back from.
	Now time.Time

	mu       sync.Mutex
	tokens   map[string]token
	issued   int
	requests []string
}

type token struct {
	dpopJKT string
	scopes  []string
}

const nonce = "fake-nonce-1"

func (f *Fake) pageSize(asked string) int {
	n, err := strconv.Atoi(asked)
	if err != nil || n <= 0 {
		n = 200
	}
	if f.PageSize > 0 && f.PageSize < n {
		n = f.PageSize
	}
	return n
}

// Handler serves the org.
func (f *Fake) Handler() http.Handler {
	f.tokens = map[string]token{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/v1/token", f.token)
	mux.HandleFunc("GET /api/v1/users/me", f.me)
	mux.HandleFunc("GET /api/v1/apps", f.apps)
	mux.HandleFunc("GET /api/v1/logs", f.logs)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		mux.ServeHTTP(w, r)
	})
}

// Requests lists what the org was asked, as METHOD /path, in order.
func (f *Fake) Requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// AddEvent adds a System Log event.
func (f *Fake) AddEvent(e map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Events = append(f.Events, e)
}

func oktaError(w http.ResponseWriter, status int, code, summary string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errorCode": code, "errorSummary": summary, "errorCauses": []any{}})
}

func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": code, "error_description": description})
}

func (f *Fake) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, 400, "invalid_request", "The request could not be read.")
		return
	}
	tokenURL := "http://" + r.Host + "/oauth2/v1/token"
	if r.Form.Get("grant_type") != "client_credentials" {
		oauthError(w, 400, "unsupported_grant_type", "The grant type is not supported.")
		return
	}
	if r.Form.Get("client_assertion_type") != "urn:ietf:params:oauth:client-assertion-type:jwt-bearer" {
		oauthError(w, 401, "invalid_client", "Client authentication failed.")
		return
	}
	_, claims, ok := fakeauth.VerifyJWT(r.Form.Get("client_assertion"), f.PublicKey)
	if !ok || claims["iss"] != f.ClientID || claims["sub"] != f.ClientID || claims["aud"] != tokenURL || claims["jti"] == nil {
		oauthError(w, 401, "invalid_client", "The client_assertion signature or claims are invalid.")
		return
	}
	jkt := ""
	if f.RequireDPoP {
		proof := r.Header.Get("DPoP")
		if proof == "" {
			oauthError(w, 400, "invalid_dpop_proof", "The DPoP proof JWT header is missing.")
			return
		}
		pc, thumb, ok := fakeauth.VerifyDPoP(proof, http.MethodPost, tokenURL, "")
		if !ok {
			oauthError(w, 400, "invalid_dpop_proof", "The DPoP proof JWT is invalid.")
			return
		}
		if pc["nonce"] != nonce {
			w.Header().Set("DPoP-Nonce", nonce)
			oauthError(w, 400, "use_dpop_nonce", "Authorization server requires nonce in DPoP proof.")
			return
		}
		jkt = thumb
	}
	var scopes []string
	for _, s := range strings.Fields(r.Form.Get("scope")) {
		if slices.Contains(f.GrantedScopes, s) {
			scopes = append(scopes, s)
		}
	}
	if len(scopes) == 0 {
		oauthError(w, 400, "consent_required", "The client application has not been granted any of the requested scopes.")
		return
	}
	f.mu.Lock()
	f.issued++
	tok := fmt.Sprintf("fake-token-%d", f.issued)
	f.tokens[tok] = token{dpopJKT: jkt, scopes: scopes}
	f.mu.Unlock()
	tokenType := "Bearer"
	if f.RequireDPoP {
		tokenType = "DPoP"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"token_type": tokenType, "expires_in": 3600, "access_token": tok, "scope": strings.Join(scopes, " ")})
}

// me answers the whoami call, for an API token only.
func (f *Fake) me(w http.ResponseWriter, r *http.Request) {
	if f.APIToken == "" || r.Header.Get("Authorization") != "SSWS "+f.APIToken {
		oktaError(w, 401, "E0000011", "Invalid token provided")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "00uadmin"})
}

// authorized checks a request's credential and scope as Okta does: an SSWS
// token reads anything, an access token what its scopes allow.
func (f *Fake) authorized(w http.ResponseWriter, r *http.Request, scope string) bool {
	h := r.Header.Get("Authorization")
	if f.APIToken != "" && h == "SSWS "+f.APIToken {
		return true
	}
	scheme, tok, _ := strings.Cut(h, " ")
	f.mu.Lock()
	t, known := f.tokens[tok]
	f.mu.Unlock()
	if !known {
		oktaError(w, 401, "E0000011", "Invalid token provided")
		return false
	}
	if t.dpopJKT != "" {
		if scheme != "DPoP" {
			oktaError(w, 400, "E0000004", "DPoP proof required")
			return false
		}
		u := "http://" + r.Host + r.URL.Path
		if _, thumb, ok := fakeauth.VerifyDPoP(r.Header.Get("DPoP"), r.Method, u, tok); !ok || thumb != t.dpopJKT {
			oktaError(w, 400, "E0000004", "The DPoP proof is invalid")
			return false
		}
	} else if scheme != "Bearer" {
		oktaError(w, 401, "E0000011", "Invalid token provided")
		return false
	}
	if !slices.Contains(t.scopes, scope) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope="%s"`, scope))
		oktaError(w, 403, "E0000006", "You do not have permission to perform the requested action")
		return false
	}
	return true
}

func (f *Fake) apps(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r, "okta.apps.read") {
		return
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("after"))
	n := f.pageSize(r.URL.Query().Get("limit"))
	end := min(start+n, len(f.Apps))
	page := f.Apps[min(start, len(f.Apps)):end]
	if end < len(f.Apps) {
		q := r.URL.Query()
		q.Set("after", strconv.Itoa(end))
		w.Header().Add("Link", fmt.Sprintf(`<http://%s/api/v1/apps?%s>; rel="next"`, r.Host, q.Encode()))
	}
	w.Header().Set("Content-Type", "application/json")
	if page == nil {
		page = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(page)
}

// logs serves the System Log as Okta does. A polling request (no until, oldest
// first) has a next link on every page, even an empty one. A bounded request
// (an until, or sortOrder DESCENDING) reads up to until in the order asked, and
// the page past the last event is empty and has no next link. A next link keeps
// the query, since included, and adds after.
func (f *Fake) logs(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r, "okta.logs.read") {
		return
	}
	q := r.URL.Query()
	desc := q.Get("sortOrder") == "DESCENDING"
	bounded := q.Get("until") != "" || desc
	filter := q.Get("filter")
	since, _ := time.Parse(time.RFC3339Nano, q.Get("since"))
	if since.IsZero() && q.Get("after") == "" {
		since = f.Now.Add(-7 * 24 * time.Hour) // Okta's default: 7 days back
	}
	until, _ := time.Parse(time.RFC3339Nano, q.Get("until"))
	f.mu.Lock()
	events := slices.Clone(f.Events)
	f.mu.Unlock()
	sort.SliceStable(events, func(i, j int) bool {
		a, b := fmt.Sprint(events[i]["published"]), fmt.Sprint(events[j]["published"])
		if desc {
			return a > b
		}
		return a < b
	})
	var matched []map[string]any
	for _, e := range events {
		published, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(e["published"]))
		if (filter == "" || strings.Contains(filter, `"`+fmt.Sprint(e["eventType"])+`"`)) && !published.Before(since) &&
			(until.IsZero() || published.Before(until)) {
			matched = append(matched, e)
		}
	}
	start := 0
	if a := q.Get("after"); a != "" {
		start, _ = strconv.Atoi(a)
	}
	n := f.pageSize(q.Get("limit"))
	end := min(start+n, len(matched))
	page := matched[min(start, len(matched)):end]
	next := r.URL.Query()
	next.Set("after", strconv.Itoa(end))
	w.Header().Add("Link", fmt.Sprintf(`<http://%s/api/v1/logs?%s>; rel="self"`, r.Host, r.URL.RawQuery))
	if !bounded || len(page) > 0 {
		w.Header().Add("Link", fmt.Sprintf(`<http://%s/api/v1/logs?%s>; rel="next"`, r.Host, next.Encode()))
	}
	w.Header().Set("Content-Type", "application/json")
	if page == nil {
		page = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(page)
}
