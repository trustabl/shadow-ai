package repos

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
)

// fakeAzureDevOps is a stand-in for the Azure DevOps API. Orgs maps an
// organization to its repos (fakeRepo.Project is the project name). PATs and
// Bearers list the credentials it accepts; any other request gets a 401.
type fakeAzureDevOps struct {
	Orgs    map[string][]fakeRepo
	PATs    map[string]bool
	Bearers map[string]bool

	t     *testing.T
	clock *fakeClock
	mu    sync.Mutex
	calls []string
}

func newFakeAzureDevOps(t *testing.T, clock *fakeClock) *fakeAzureDevOps {
	return &fakeAzureDevOps{
		Orgs:    map[string][]fakeRepo{},
		PATs:    map[string]bool{},
		Bearers: map[string]bool{},
		t:       t,
		clock:   clock,
	}
}

// Calls lists the requests so far, each as "METHOD template".
func (f *fakeAzureDevOps) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// adoGUID gives a stable GUID-shaped id for a name.
func adoGUID(kind, name string) string {
	sum := sha256.Sum256([]byte(kind + ":" + name))
	h := hex.EncodeToString(sum[:16])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func adoBranch(r fakeRepo) string {
	if r.Branch == "" {
		return "main"
	}
	return r.Branch
}

func (f *fakeAzureDevOps) record(r *http.Request, template string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+template)
}

func (f *fakeAzureDevOps) authorized(r *http.Request) bool {
	h := r.Header.Get("Authorization")
	if tok, ok := strings.CutPrefix(h, "Bearer "); ok {
		return f.Bearers[tok]
	}
	if enc, ok := strings.CutPrefix(h, "Basic "); ok {
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return false
		}
		pat, ok := strings.CutPrefix(string(raw), ":")
		return ok && f.PATs[pat]
	}
	return false
}

// Handler serves the three routes the provider uses.
func (f *fakeAzureDevOps) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		switch {
		case len(parts) == 4 && parts[1] == "_apis" && parts[2] == "git" && parts[3] == "repositories":
			f.record(r, "/{org}/_apis/git/repositories")
			if !f.authorized(r) {
				adoRefuse(w, r)
				return
			}
			f.serveRepos(w, parts[0])
		case len(parts) == 7 && parts[2] == "_apis" && parts[3] == "git" && parts[4] == "repositories" && parts[6] == "items":
			f.record(r, "/{org}/{project}/_apis/git/repositories/{id}/items")
			if !f.authorized(r) {
				adoRefuse(w, r)
				return
			}
			f.serveItems(w, r, parts[0], parts[1], parts[5])
		default:
			f.record(r, "/other")
			http.NotFound(w, r)
		}
	})
}

// adoRefuse answers a credential that is not taken as the service does: with its
// sign-in page, unless the client asked for a plain refusal.
func adoRefuse(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-TFS-FedAuthRedirect") != "Suppress" {
		http.Redirect(w, r, "https://login.example.test/_signin", http.StatusFound)
		return
	}
	http.Error(w, "no", http.StatusUnauthorized)
}

func (f *fakeAzureDevOps) serveRepos(w http.ResponseWriter, org string) {
	repos, ok := f.Orgs[org]
	if !ok {
		http.NotFound(w, nil)
		return
	}
	type proj struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type rec struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		Project       proj   `json:"project"`
		DefaultBranch string `json:"defaultBranch,omitempty"`
		Size          int64  `json:"size"`
		IsDisabled    bool   `json:"isDisabled"`
	}
	out := []rec{}
	for _, r := range repos {
		size := r.Size
		if size == 0 && !r.Empty && !r.SizeZero {
			size = 1000
		}
		if r.Empty || r.SizeZero {
			size = 0
		}
		rr := rec{
			ID:         adoGUID("repo", r.Project+"/"+r.Name),
			Name:       r.Name,
			Project:    proj{ID: adoGUID("project", r.Project), Name: r.Project},
			Size:       size,
			IsDisabled: r.Disabled || r.Archived,
		}
		if !r.Empty {
			rr.DefaultBranch = "refs/heads/" + adoBranch(r)
		}
		out = append(out, rr)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"count": len(out), "value": out})
}

func (f *fakeAzureDevOps) find(org, projectID, repoID string) (fakeRepo, bool) {
	for _, r := range f.Orgs[org] {
		if adoGUID("project", r.Project) == projectID && adoGUID("repo", r.Project+"/"+r.Name) == repoID {
			return r, true
		}
	}
	return fakeRepo{}, false
}

func (f *fakeAzureDevOps) serveItems(w http.ResponseWriter, r *http.Request, org, projectID, repoID string) {
	repo, ok := f.find(org, projectID, repoID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if q.Get("api-version") != "7.1" || q.Get("versionDescriptor.versionType") != "branch" ||
		q.Get("versionDescriptor.version") != adoBranch(repo) {
		http.Error(w, "bad query", http.StatusBadRequest)
		return
	}
	if p := q.Get("path"); p != "" {
		if q.Get("$format") != "octetStream" || !strings.Contains(r.Header.Get("Accept"), "application/octet-stream") {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		body, ok := repo.Files[strings.TrimPrefix(p, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write([]byte(body))
		return
	}
	if q.Get("scopePath") != "/" || q.Get("recursionLevel") != "Full" {
		http.Error(w, "bad query", http.StatusBadRequest)
		return
	}
	type item struct {
		Path     string `json:"path"`
		IsFolder bool   `json:"isFolder,omitempty"`
	}
	seen := map[string]bool{"/": true}
	items := []item{{Path: "/", IsFolder: true}}
	files := make([]string, 0, len(repo.Files))
	for p := range repo.Files {
		files = append(files, p)
	}
	sort.Strings(files)
	for _, p := range files {
		for d := path.Dir(p); d != "." && !seen["/"+d]; d = path.Dir(d) {
			seen["/"+d] = true
			items = append(items, item{Path: "/" + d, IsFolder: true})
		}
		items = append(items, item{Path: "/" + p})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"count": len(items), "value": items})
}
