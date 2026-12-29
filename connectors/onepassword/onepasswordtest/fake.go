// Package onepasswordtest is a stand-in 1Password Device Trust account for the
// tests of the 1Password connector.
package onepasswordtest

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Version is the version of the API the stand-in speaks.
const Version = "2026-04-07"

// Fake is a stand-in 1Password Device Trust account: the lists the connector
// reads, as 1Password documents them, with their pages and refusals. Set its
// fields before the first request.
type Fake struct {
	// Key is the API key the account takes. It answers 401 to any other.
	Key string

	Apps        []map[string]any
	Usages      map[string][]map[string]any // who used an app, by its slug
	Servers     []map[string]any
	Connections map[string][]map[string]any // where an MCP server is set up, by its name
	People      []map[string]any
	Devices     []map[string]any

	// PageSize, when set, caps a page, so a test can make a listing page.
	PageSize int
	// Refuse holds the status a path is refused with, such as /people: 403.
	// Refusing /insights refuses every path below it.
	Refuse map[string]int
	// RefuseList is Refuse for one path, with those below it still answered.
	RefuseList map[string]int

	mu       sync.Mutex
	requests []string
}

// Handler serves the account.
func (f *Fake) Handler() http.Handler { return http.HandlerFunc(f.serve) }

// Requests lists the requests served, as METHOD /path, with each part of the
// path as it was sent.
func (f *Fake) Requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+path)
	f.mu.Unlock()

	switch {
	case r.Method != http.MethodGet:
		refuse(w, http.StatusMethodNotAllowed)
		return
	case r.Header.Get("Authorization") != "Bearer "+f.Key:
		refuse(w, http.StatusUnauthorized)
		return
	case r.Header.Get("X-Kolide-Api-Version") != Version:
		refuse(w, http.StatusNotAcceptable)
		return
	}
	if status := f.RefuseList[path]; status != 0 {
		refuse(w, status)
		return
	}
	for prefix, status := range f.Refuse {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			refuse(w, status)
			return
		}
	}

	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		plain, err := url.PathUnescape(part)
		if err != nil {
			refuse(w, http.StatusBadRequest)
			return
		}
		parts[i] = plain
	}
	switch {
	case path == "/whoami":
		answer(w, http.StatusOK, map[string]any{"organization": "acme"})
	case path == "/people":
		f.page(w, r, f.People, true)
	case path == "/devices":
		f.page(w, r, f.Devices, true)
	case path == "/insights/ai/apps":
		f.page(w, r, f.Apps, true)
	case path == "/insights/ai/integrations":
		f.page(w, r, f.Servers, true)
	case len(parts) == 5 && parts[2] == "apps" && parts[4] == "person_usages":
		rows, known := f.Usages[parts[3]]
		f.page(w, r, rows, known)
	case len(parts) == 5 && parts[2] == "integrations" && parts[4] == "connections":
		rows, known := f.Connections[parts[3]]
		f.page(w, r, rows, known)
	default:
		refuse(w, http.StatusNotFound)
	}
}

// page answers one page of rows, or 404 when there is no such list.
func (f *Fake) page(w http.ResponseWriter, r *http.Request, rows []map[string]any, known bool) {
	if !known {
		refuse(w, http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 || size > 100 {
		refuse(w, http.StatusBadRequest)
		return
	}
	if f.PageSize > 0 {
		size = min(size, f.PageSize)
	}
	start := 0
	if c := q.Get("cursor"); c != "" {
		if start, err = strconv.Atoi(strings.TrimPrefix(c, "after-")); err != nil || start > len(rows) {
			refuse(w, http.StatusBadRequest)
			return
		}
	}
	end := min(start+size, len(rows))
	next, link := "", ""
	if end < len(rows) {
		next = "after-" + strconv.Itoa(end)
		// A real answer links to the next page. The connector pages by the
		// cursor, so the link leads nowhere.
		link = "https://api.example.com/never-followed"
	}
	data := rows[start:end]
	if data == nil {
		data = []map[string]any{}
	}
	answer(w, http.StatusOK, map[string]any{
		"data":       data,
		"pagination": map[string]any{"next": link, "current_cursor": q.Get("cursor"), "next_cursor": next, "count": len(data)},
	})
}

// refuse answers with the bodies 1Password documents.
func refuse(w http.ResponseWriter, status int) {
	body := map[string]any{"error": http.StatusText(status)}
	switch status {
	case http.StatusUnauthorized:
		body = map[string]any{"error": "This feature has been disabled by your organization"}
	case http.StatusForbidden:
		body["message"] = "The API key used is not authorized to perform this action"
	}
	answer(w, status, body)
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
