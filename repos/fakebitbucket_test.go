package repos

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeBitbucket stands in for the Bitbucket Cloud API. It serves the repo
// listing, the source listing and the file read of the 2.0 API, and checks
// the Authorization header of each request.
type fakeBitbucket struct {
	// Workspaces maps a workspace id to its repos.
	Workspaces map[string][]fakeRepo
	// APITokens maps an account email to its API token (Basic auth).
	APITokens map[string]string
	// AccessTokens holds the access tokens that are accepted (Bearer auth).
	AccessTokens map[string]bool
	// PageSize is how many repos a listing page holds. 0 means 100.
	PageSize int
	// TreePageSize is how many entries a source listing page holds. 0 means
	// 100.
	TreePageSize int
	// NextOffHost makes the first repo listing page link to another host.
	NextOffHost bool
	// Origin is the address next links start with. Empty means
	// https://api.bitbucket.org.
	Origin string

	clock *fakeClock
	mu    sync.Mutex
	calls []string
}

// newFakeBitbucket makes a fake with no workspaces and no tokens. The clock
// is kept for symmetry with the other fakes.
func newFakeBitbucket(t *testing.T, clock *fakeClock) *fakeBitbucket {
	t.Helper()
	return &fakeBitbucket{
		Workspaces:   map[string][]fakeRepo{},
		APITokens:    map[string]string{},
		AccessTokens: map[string]bool{},
		clock:        clock,
	}
}

// Calls lists the requests that were served, as "METHOD template".
func (f *fakeBitbucket) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeBitbucket) record(method, template string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+template)
}

func (f *fakeBitbucket) origin() string {
	if f.Origin != "" {
		return f.Origin
	}
	return "https://api.bitbucket.org"
}

func (f *fakeBitbucket) authorized(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	if tok, ok := strings.CutPrefix(h, "Bearer "); ok {
		return f.AccessTokens[tok]
	}
	enc, ok := strings.CutPrefix(h, "Basic ")
	if !ok {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return false
	}
	email, tok, ok := strings.Cut(string(raw), ":")
	if !ok {
		return false
	}
	want, found := f.APITokens[email]
	return found && subtle.ConstantTimeCompare([]byte(want), []byte(tok)) == 1
}

// Handler serves the fake API.
func (f *fakeBitbucket) Handler() http.Handler {
	return http.HandlerFunc(f.serve)
}

func (f *fakeBitbucket) serve(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/2.0/repositories/")
	if !ok || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	var template string
	switch {
	case len(parts) == 1:
		template = "/repositories/{workspace}"
	case len(parts) == 5 && parts[2] == "src" && parts[4] == "":
		template = "/repositories/{workspace}/{repo}/src/{ref}/"
	case len(parts) >= 5 && parts[2] == "src":
		template = "/repositories/{workspace}/{repo}/src/{ref}/{path}"
	default:
		http.NotFound(w, r)
		return
	}
	f.record(r.Method, template)
	if !f.authorized(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"type":"error","error":{"message":"bad credentials"}}`))
		return
	}
	switch template {
	case "/repositories/{workspace}":
		f.serveRepos(w, r, parts[0])
	case "/repositories/{workspace}/{repo}/src/{ref}/":
		f.serveTree(w, r, parts[0], parts[1], parts[3])
	default:
		f.serveFile(w, parts[0]+"/"+parts[1], parts[3], strings.Join(parts[4:], "/"))
	}
}

func (f *fakeBitbucket) find(full string) (fakeRepo, bool) {
	ws, name, _ := strings.Cut(full, "/")
	for _, repo := range f.Workspaces[ws] {
		if repo.Name == name {
			return repo, true
		}
	}
	return fakeRepo{}, false
}

func fakeBitbucketBranch(r fakeRepo) string {
	if r.Branch == "" {
		return "main"
	}
	return r.Branch
}

func fakeBitbucketPage(q url.Values, size, total int) (from, to int, page int) {
	page = 1
	if n, err := strconv.Atoi(q.Get("page")); err == nil && n > 0 {
		page = n
	}
	from = min((page-1)*size, total)
	to = min(from+size, total)
	return from, to, page
}

func (f *fakeBitbucket) next(r *http.Request, to, total, page int) string {
	if to >= total {
		return ""
	}
	q := r.URL.Query()
	q.Set("page", strconv.Itoa(page+1))
	return f.origin() + r.URL.Path + "?" + q.Encode()
}

func (f *fakeBitbucket) serveRepos(w http.ResponseWriter, r *http.Request, ws string) {
	repos, ok := f.Workspaces[ws]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	size := f.PageSize
	if size <= 0 {
		size = 100
	}
	from, to, page := fakeBitbucketPage(r.URL.Query(), size, len(repos))
	values := []map[string]any{}
	for _, repo := range repos[from:to] {
		full := repo.FullName
		if full == "" {
			full = ws + "/" + repo.Name
		}
		size := max(repo.Size, 1024)
		if repo.Empty || repo.SizeZero {
			// An empty repo still names a main branch, with a size of 0.
			size = 0
		}
		rec := map[string]any{"full_name": full, "size": size}
		if !repo.NoMain {
			rec["mainbranch"] = map[string]any{"name": fakeBitbucketBranch(repo)}
		}
		values = append(values, rec)
	}
	body := map[string]any{"values": values, "pagelen": size, "page": page}
	if next := f.next(r, to, len(repos), page); next != "" {
		body["next"] = next
	}
	if f.NextOffHost && page == 1 && to < len(repos) {
		body["next"] = "https://evil.corp.test/2.0/repositories/" + ws + "?page=2"
	}
	fakeBitbucketJSON(w, body)
}

func (f *fakeBitbucket) serveTree(w http.ResponseWriter, r *http.Request, ws, name, branch string) {
	repo, ok := f.find(ws + "/" + name)
	if !ok || branch != fakeBitbucketBranch(repo) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if repo.Empty {
		// The main branch has no commit yet.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"type":"error","error":{"message":"Commit not found"}}`))
		return
	}
	seen := map[string]bool{}
	var paths []string
	for p := range repo.Files {
		segs := strings.Split(p, "/")
		for i := range segs {
			d := strings.Join(segs[:i+1], "/")
			if !seen[d] {
				seen[d] = true
				paths = append(paths, d)
			}
		}
	}
	sort.Strings(paths)
	size := f.TreePageSize
	if size <= 0 {
		size = 100
	}
	from, to, page := fakeBitbucketPage(r.URL.Query(), size, len(paths))
	values := []map[string]any{}
	for _, p := range paths[from:to] {
		kind := "commit_directory"
		if _, isFile := repo.Files[p]; isFile {
			kind = "commit_file"
		}
		values = append(values, map[string]any{"path": p, "type": kind})
	}
	body := map[string]any{"values": values, "page": page}
	if next := f.next(r, to, len(paths), page); next != "" {
		body["next"] = next
	}
	fakeBitbucketJSON(w, body)
}

func (f *fakeBitbucket) serveFile(w http.ResponseWriter, full, branch, p string) {
	repo, ok := f.find(full)
	if !ok || branch != fakeBitbucketBranch(repo) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	content, ok := repo.Files[p]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(content))
}

func fakeBitbucketJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
