package repos

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// githubSeen is one request the fake got.
type githubSeen struct {
	Call   string
	Path   string
	Query  url.Values
	Header http.Header
	Body   string
}

// fakeGitHub is a stand-in for the GitHub API. It answers on any host and
// links pages with https addresses, so a test uses https bases.
type fakeGitHub struct {
	// Orgs maps an organization to its repos.
	Orgs map[string][]fakeRepo
	// Tokens are the tokens the fake accepts.
	Tokens map[string]bool
	// AppID and AppKey turn on app auth: the fake checks the app's JWT and
	// mints installation tokens.
	AppID  string
	AppKey *rsa.PrivateKey
	// TokenLife is how long a minted token lives. Default one hour.
	TokenLife time.Duration
	// PageSize is how many repos a listing page holds. Default 100.
	PageSize int
	// Truncated names repos whose tree answer is cut.
	Truncated map[string]bool
	// FailPage maps an org to a listing page that answers 500.
	FailPage map[string]int
	// Installed maps an organization to the apps installed on it, each as GitHub
	// writes the record. An organization that is not here answers 403, as it does
	// for a credential without the permission.
	Installed map[string][]string
	// Alerts maps an organization to its secret scanning alerts, whatever their
	// state and kind, so a test sees what the source itself leaves out. Without
	// hide_secret each one comes with fakeLeakedSecret, as on GitHub. An
	// organization that is not here answers 404.
	Alerts map[string][]fakeAlert
	// Refuse maps a call to the status it answers instead.
	Refuse map[string]int
	// Holds are the permissions of the app's own installations, besides the two
	// every App has. A token asked for any other is refused, as GitHub does.
	Holds map[string]string

	clock *fakeClock

	mu             sync.Mutex
	seen           []githubSeen
	minted         map[string]time.Time
	mints          int
	prefixStripped bool
}

// fakeAlert is one secret scanning alert.
type fakeAlert struct{ Repo, State, Type, Validity string }

// fakeLeakedSecret is the secret of every alert.
var fakeLeakedSecret = "leaked" + "-key-" + strings.Repeat("9z", 10)

func newFakeGitHub(t *testing.T, clock *fakeClock) *fakeGitHub {
	t.Helper()
	return &fakeGitHub{
		Orgs:      map[string][]fakeRepo{},
		Tokens:    map[string]bool{},
		Truncated: map[string]bool{},
		FailPage:  map[string]int{},
		clock:     clock,
		minted:    map[string]time.Time{},
	}
}

// Calls lists each request as the method and the route template.
func (f *fakeGitHub) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.seen))
	for i, s := range f.seen {
		out[i] = s.Call
	}
	return out
}

// Seen lists each request with its path and headers.
func (f *fakeGitHub) Seen() []githubSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]githubSeen(nil), f.seen...)
}

// MintCount is how many installation tokens the fake has minted.
func (f *fakeGitHub) MintCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mints
}

// PrefixStripped reports whether a request came with the /api/v3 prefix.
func (f *fakeGitHub) PrefixStripped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prefixStripped
}

// ValidToken reports whether the fake accepts token now.
func (f *fakeGitHub) ValidToken(token string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.validLocked(token)
}

func (f *fakeGitHub) validLocked(token string) bool {
	if f.Tokens[token] {
		return true
	}
	exp, ok := f.minted[token]
	return ok && f.clock.Now().Before(exp)
}

// record notes a request and gives its body.
func (f *fakeGitHub) record(call string, r *http.Request, path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body string
	if r.Body != nil {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		body = string(b)
	}
	f.seen = append(f.seen, githubSeen{Call: call, Path: path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body})
	return body
}

func (f *fakeGitHub) fail(w http.ResponseWriter, status int) {
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"message": "status %d"}`, status)
}

// Handler serves the API.
func (f *fakeGitHub) Handler() http.Handler {
	return http.HandlerFunc(f.serve)
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if rest, ok := strings.CutPrefix(p, "/api/v3"); ok {
		p = rest
		f.mu.Lock()
		f.prefixStripped = true
		f.mu.Unlock()
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case r.Method == http.MethodGet && p == "/rate_limit":
		f.record("GET /rate_limit", r, p)
		f.userRoute(w, token, func() { w.Write([]byte(`{"resources": {}}`)) })
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "orgs" && parts[2] == "installation":
		f.record("GET /orgs/{org}/installation", r, p)
		f.installation(w, token, parts[1])
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "app" && parts[1] == "installations" && parts[3] == "access_tokens":
		body := f.record("POST /app/installations/{id}/access_tokens", r, p)
		f.mint(w, token, parts[2], body)
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "orgs" && parts[2] == "installations":
		f.record("GET /orgs/{org}/installations", r, p)
		f.userRoute(w, token, func() { f.installed(w, r, parts[1], token) })
	case r.Method == http.MethodGet && len(parts) == 4 && parts[0] == "orgs" && parts[2] == "secret-scanning" && parts[3] == "alerts":
		f.record("GET /orgs/{org}/secret-scanning/alerts", r, p)
		f.userRoute(w, token, func() { f.alerts(w, r, parts[1], token) })
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "orgs" && parts[2] == "repos":
		f.record("GET /orgs/{org}/repos", r, p)
		f.userRoute(w, token, func() { f.listRepos(w, r, parts[1]) })
	case r.Method == http.MethodGet && len(parts) >= 5 && parts[0] == "repos" && parts[3] == "git" && parts[4] == "trees":
		f.record("GET /repos/{owner}/{repo}/git/trees/{ref}", r, p)
		f.userRoute(w, token, func() { f.tree(w, r, parts[1]+"/"+parts[2], strings.Join(parts[5:], "/")) })
	case r.Method == http.MethodGet && len(parts) >= 4 && parts[0] == "repos" && parts[3] == "contents":
		f.record("GET /repos/{owner}/{repo}/contents/{path}", r, p)
		f.userRoute(w, token, func() { f.contents(w, r, parts[1]+"/"+parts[2], strings.Join(parts[4:], "/")) })
	default:
		f.record(r.Method+" "+p, r, p)
		f.fail(w, http.StatusNotFound)
	}
}

// userRoute runs h only for a token the fake accepts.
func (f *fakeGitHub) userRoute(w http.ResponseWriter, token string, h func()) {
	if !f.ValidToken(token) {
		f.fail(w, http.StatusUnauthorized)
		return
	}
	h()
}

func (f *fakeGitHub) orgNames() []string {
	names := make([]string, 0, len(f.Orgs))
	for n := range f.Orgs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (f *fakeGitHub) installID(org string) int {
	for i, n := range f.orgNames() {
		if strings.EqualFold(n, org) {
			return 100 + i
		}
	}
	return 0
}

// jwtOK checks an app JWT: signature, issuer and expiry.
func (f *fakeGitHub) jwtOK(tok string) bool {
	if f.AppKey == nil {
		return false
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&f.AppKey.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	cb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var c struct {
		Iss string
		Exp int64
	}
	if json.Unmarshal(cb, &c) != nil {
		return false
	}
	return c.Iss == f.AppID && c.Exp > f.clock.Now().Unix()
}

func (f *fakeGitHub) installation(w http.ResponseWriter, token, org string) {
	if !f.jwtOK(token) {
		f.fail(w, http.StatusUnauthorized)
		return
	}
	id := f.installID(org)
	if id == 0 {
		f.fail(w, http.StatusNotFound)
		return
	}
	holds := map[string]string{"contents": "read", "metadata": "read"}
	maps.Copy(holds, f.Holds)
	json.NewEncoder(w).Encode(map[string]any{"id": id, "permissions": holds})
}

// installed lists the apps installed on org, PageSize at a time.
func (f *fakeGitHub) installed(w http.ResponseWriter, r *http.Request, org, token string) {
	list, ok := f.Installed[org]
	if status := f.Refuse["GET /orgs/{org}/installations"]; status != 0 {
		f.fail(w, status)
		return
	}
	if !ok || strings.HasPrefix(token, "ghs_") && f.Holds["organization_administration"] == "" {
		f.fail(w, http.StatusForbidden)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	size := f.PageSize
	if size <= 0 {
		size = 100
	}
	lo := min((page-1)*size, len(list))
	hi := min(lo+size, len(list))
	if hi < len(list) {
		w.Header().Set("Link", fmt.Sprintf(`<https://%s%s?per_page=100&page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
	}
	fmt.Fprintf(w, `{"total_count": %d, "installations": [%s]}`, len(list), strings.Join(list[lo:hi], ","))
}

// alerts lists the alerts of org by cursor, PageSize at a time. The link to the
// next page names no filter.
func (f *fakeGitHub) alerts(w http.ResponseWriter, r *http.Request, org, token string) {
	list, ok := f.Alerts[org]
	if status := f.Refuse["GET /orgs/{org}/secret-scanning/alerts"]; status != 0 {
		f.fail(w, status)
		return
	}
	if !ok || strings.HasPrefix(token, "ghs_") && f.Holds["secret_scanning_alerts"] == "" {
		f.fail(w, http.StatusNotFound)
		return
	}
	size := f.PageSize
	if size <= 0 {
		size = 100
	}
	lo, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Query().Get("after"), "cursor-"))
	hi := min(lo+size, len(list))
	if hi < len(list) {
		w.Header().Set("Link", fmt.Sprintf(`<https://%s%s?after=cursor-%d>; rel="next"`, r.Host, r.URL.Path, hi))
	}
	out := []map[string]any{}
	for i, a := range list[lo:hi] {
		rec := map[string]any{
			"number": lo + i + 1, "state": a.State, "secret_type": a.Type, "validity": a.Validity,
			"html_url":           "https://github.com/" + org + "/" + a.Repo + "/security/secret-scanning/1",
			"resolution_comment": "see payroll", "repository": map[string]any{"id": 1, "full_name": org + "/" + a.Repo, "private": true},
		}
		if r.URL.Query().Get("hide_secret") != "true" {
			rec["secret"] = fakeLeakedSecret
		}
		out = append(out, rec)
	}
	json.NewEncoder(w).Encode(out)
}

func (f *fakeGitHub) mint(w http.ResponseWriter, token, id, body string) {
	if !f.jwtOK(token) {
		f.fail(w, http.StatusUnauthorized)
		return
	}
	n, _ := strconv.Atoi(id)
	if n < 100 || n >= 100+len(f.Orgs) {
		f.fail(w, http.StatusNotFound)
		return
	}
	var ask struct{ Permissions map[string]string }
	if json.Unmarshal([]byte(body), &ask) != nil || len(ask.Permissions) == 0 {
		f.fail(w, http.StatusUnprocessableEntity)
		return
	}
	for p := range ask.Permissions {
		if p != "contents" && p != "metadata" && f.Holds[p] == "" {
			f.fail(w, http.StatusUnprocessableEntity)
			return
		}
	}
	life := f.TokenLife
	if life == 0 {
		life = time.Hour
	}
	f.mu.Lock()
	f.mints++
	tok := "ghs_" + id + "_" + strconv.Itoa(f.mints)
	exp := f.clock.Now().Add(life)
	f.minted[tok] = exp
	f.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	fmt.Fprintf(w, `{"token": %q, "expires_at": %q}`, tok, exp.UTC().Format(time.RFC3339))
}

func githubFullName(org string, r fakeRepo) string {
	if r.FullName != "" {
		return r.FullName
	}
	return org + "/" + r.Name
}

func githubBranch(r fakeRepo) string {
	if r.Branch == "" {
		return "main"
	}
	return r.Branch
}

func (f *fakeGitHub) listRepos(w http.ResponseWriter, r *http.Request, org string) {
	var repos []fakeRepo
	var key string
	for n, v := range f.Orgs {
		if strings.EqualFold(n, org) {
			repos, key = v, n
		}
	}
	if key == "" {
		f.fail(w, http.StatusNotFound)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	if f.FailPage[key] == page {
		f.fail(w, http.StatusInternalServerError)
		return
	}
	size := f.PageSize
	if size <= 0 {
		size = 100
	}
	lo := min((page-1)*size, len(repos))
	hi := min(lo+size, len(repos))
	if hi < len(repos) {
		w.Header().Set("Link", fmt.Sprintf(`<https://%s%s?type=all&per_page=100&page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
	}
	type rec struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Archived      bool   `json:"archived"`
		Disabled      bool   `json:"disabled"`
		Size          int64  `json:"size"`
		Security      any    `json:"security_and_analysis"`
	}
	out := []rec{}
	for _, rp := range repos[lo:hi] {
		kib := max(rp.Size/1024, 1)
		if rp.Empty || rp.SizeZero {
			kib = 0
		}
		var security any
		if rp.SecretScanning != "" {
			security = map[string]any{"secret_scanning": map[string]string{"status": rp.SecretScanning},
				"secret_scanning_push_protection": map[string]string{"status": "enabled"}}
		}
		out = append(out, rec{githubFullName(key, rp), githubBranch(rp), rp.Archived, rp.Disabled, kib, security})
	}
	json.NewEncoder(w).Encode(out)
}

// find returns the repo with the given owner/name, and its org.
func (f *fakeGitHub) find(full string) (fakeRepo, bool) {
	for org, repos := range f.Orgs {
		for _, rp := range repos {
			if strings.EqualFold(githubFullName(org, rp), full) {
				return rp, true
			}
		}
	}
	return fakeRepo{}, false
}

func (f *fakeGitHub) tree(w http.ResponseWriter, r *http.Request, full, ref string) {
	rp, ok := f.find(full)
	if !ok || ref != githubBranch(rp) {
		f.fail(w, http.StatusNotFound)
		return
	}
	if rp.Empty {
		f.fail(w, http.StatusConflict)
		return
	}
	seen := map[string]bool{}
	var paths []string
	for p := range rp.Files {
		segs := strings.Split(p, "/")
		for i := 1; i < len(segs); i++ {
			d := strings.Join(segs[:i], "/")
			if !seen[d] {
				seen[d] = true
				paths = append(paths, d)
			}
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)
	type node struct {
		Path string `json:"path"`
	}
	tree := []node{}
	for _, p := range paths {
		tree = append(tree, node{p})
	}
	json.NewEncoder(w).Encode(map[string]any{"tree": tree, "truncated": f.Truncated[rp.Name]})
}

func (f *fakeGitHub) contents(w http.ResponseWriter, r *http.Request, full, p string) {
	rp, ok := f.find(full)
	if !ok || r.URL.Query().Get("ref") != githubBranch(rp) {
		f.fail(w, http.StatusNotFound)
		return
	}
	body, ok := rp.Files[p]
	if !ok {
		f.fail(w, http.StatusNotFound)
		return
	}
	if r.Header.Get("Accept") != "application/vnd.github.raw+json" {
		f.fail(w, http.StatusNotAcceptable)
		return
	}
	w.Write([]byte(body))
}
