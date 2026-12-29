// Package googletest is a stand-in Google Workspace domain for tests: the OAuth
// token endpoint's JWT bearer grant for a service account with domain-wide
// delegation, the Directory API's users and tokens, and the Reports API's token
// activity, as Google documents them. It only serves reads, and every value it
// makes up (tokens, ids, addresses) is plainly synthetic.
package googletest

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connectors/internal/googleauth/googleauthtest"
)

// Fake is a stand-in Google Workspace domain. Set its fields before Handler is
// served; they are not locked.
type Fake struct {
	// Issuer gives the service account its access tokens.
	*googleauthtest.Issuer
	Users []map[string]any
	// Tokens are each user's grants, by user id.
	Tokens map[string][]map[string]any
	// Activities are token activities, in any order; the API serves them
	// newest first.
	Activities []map[string]any
	// PageSize caps a page, when it is smaller than the request's.
	PageSize int
	// DenyTokensOf refuses one person's tokens, as Google does an admin who may
	// not read a super admin's. AdminSDKDisabled refuses every Admin SDK call
	// as a project without the API enabled does.
	DenyTokensOf     map[string]bool
	AdminSDKDisabled bool

	mu       sync.Mutex
	requests []string
}

// Requests lists what the server was asked, as METHOD /path.
func (g *Fake) Requests() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.requests...)
}

// AddActivity adds a token activity.
func (g *Fake) AddActivity(a map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Activities = append(g.Activities, a)
}

// Handler serves the domain: the token endpoint at /token, the Admin SDK under
// /admin.
func (g *Fake) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", g.Issuer.Token)
	mux.HandleFunc("GET /admin/directory/v1/users", g.authorized(Scopes[0], g.users))
	mux.HandleFunc("GET /admin/directory/v1/users/{id}/tokens", g.authorized(Scopes[1], g.userTokens))
	mux.HandleFunc("GET /admin/reports/v1/activity/users/all/applications/token", g.authorized(Scopes[2], g.activities))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.requests = append(g.requests, r.Method+" "+r.URL.Path)
		g.mu.Unlock()
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func googleError(w http.ResponseWriter, status int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
		"code": status, "message": message, "errors": []any{map[string]any{"message": message, "domain": "global", "reason": reason}},
	}})
}

func (g *Fake) authorized(scope string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scopes, ok := g.Issuer.Scopes(r)
		if !ok {
			googleError(w, 401, "authError", "Invalid Credentials")
			return
		}
		if g.AdminSDKDisabled {
			googleError(w, 403, "accessNotConfigured", "The Admin SDK API has not been used in this project before, or it is disabled.")
			return
		}
		if !slices.Contains(scopes, scope) {
			googleError(w, 403, "forbidden", "Not Authorized to access this resource/api")
			return
		}
		h(w, r)
	}
}

func (g *Fake) page(r *http.Request, n int) (int, int) {
	size := 100
	if v, err := strconv.Atoi(r.URL.Query().Get("maxResults")); err == nil && v > 0 {
		size = v
	}
	if g.PageSize > 0 && g.PageSize < size {
		size = g.PageSize
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	return min(start, n), min(start+size, n)
}

// badPageToken answers a page token this server never gave, as Google does an
// expired one.
func badPageToken(w http.ResponseWriter, r *http.Request) bool {
	if t := r.URL.Query().Get("pageToken"); t != "" {
		if _, err := strconv.Atoi(t); err != nil {
			googleError(w, 400, "invalid", "Invalid Value")
			return true
		}
	}
	return false
}

func (g *Fake) users(w http.ResponseWriter, r *http.Request) {
	if badPageToken(w, r) {
		return
	}
	users := g.Users
	if users == nil {
		users = []map[string]any{}
	}
	start, end := g.page(r, len(users))
	out := map[string]any{"kind": "admin#directory#users", "users": users[start:end]}
	if end < len(users) {
		out["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, out)
}

func (g *Fake) userTokens(w http.ResponseWriter, r *http.Request) {
	if g.DenyTokensOf[r.PathValue("id")] {
		googleError(w, 403, "forbidden", "Not Authorized to access this resource/api")
		return
	}
	items := g.Tokens[r.PathValue("id")]
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, map[string]any{"kind": "admin#directory#tokenList", "items": items})
}

func (g *Fake) activities(w http.ResponseWriter, r *http.Request) {
	if badPageToken(w, r) {
		return
	}
	since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("startTime"))
	until, err := time.Parse(time.RFC3339, r.URL.Query().Get("endTime"))
	if err != nil {
		until = time.Now().Add(time.Hour)
	}
	event := r.URL.Query().Get("eventName")
	g.mu.Lock()
	all := append([]map[string]any(nil), g.Activities...)
	g.mu.Unlock()
	items := []map[string]any{}
	for _, a := range all {
		id, _ := a["id"].(map[string]any)
		t, err := time.Parse(time.RFC3339Nano, id["time"].(string))
		if err != nil || t.Before(since) || !t.Before(until) {
			continue
		}
		if event != "" {
			found := false
			for _, e := range a["events"].([]any) {
				if e.(map[string]any)["name"] == event {
					found = true
				}
			}
			if !found {
				continue
			}
		}
		items = append(items, a)
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i]["id"].(map[string]any)["time"].(string) > items[j]["id"].(map[string]any)["time"].(string)
	})
	start, end := g.page(r, len(items))
	out := map[string]any{"kind": "reports#activities", "items": items[start:end]}
	if end < len(items) {
		out["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, out)
}
