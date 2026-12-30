package repos

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

const bitbucketEmail = "dana@corp.test"

func bitbucketToken() string { return "AT" + "ATT" + strings.Repeat("x9Y8", 8) }

func bitbucketAPICred() map[string]string {
	return map[string]string{"email": bitbucketEmail, "api_token": bitbucketToken()}
}

// bitbucketFake is a fake with one account and one access token.
func bitbucketFake(t *testing.T) *fakeBitbucket {
	t.Helper()
	f := newFakeBitbucket(t, newFakeClock(connectortest.Now))
	f.APITokens[bitbucketEmail] = bitbucketToken()
	f.AccessTokens["wsat-"+strings.Repeat("k7", 10)] = true
	return f
}

func bitbucketTestOpen(t *testing.T, c *connector.Client, cred map[string]string) host {
	t.Helper()
	in := passInput(t, map[string]string{"orgs": "acme"}, cred, nil, c)
	h, err := bitbucketProvider().open(in, newSession(in, "bitbucket-api", nil, nil))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return h
}

func bitbucketHost(t *testing.T, f *fakeBitbucket) host {
	t.Helper()
	return bitbucketTestOpen(t, routedClient(t, f.Handler()), bitbucketAPICred())
}

func bitbucketRepos(n int) []fakeRepo {
	var out []fakeRepo
	for i := 0; i < n; i++ {
		out = append(out, fakeRepo{Name: "repo" + strconv.Itoa(i)})
	}
	return out
}

func TestBitbucket_ListingIsSortedByName(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "zeta"}, {Name: "alpha"}, {Name: "Mid"}}
	l, err := bitbucketHost(t, f).repos(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range l.Repos {
		got = append(got, r.Name)
	}
	want := []string{"bitbucket.org/acme/alpha", "bitbucket.org/acme/mid", "bitbucket.org/acme/zeta"}
	if !slices.Equal(got, want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
}

func TestBitbucket_ListsAndPages(t *testing.T) {
	f := bitbucketFake(t)
	f.PageSize = 2
	f.Workspaces["acme"] = append(bitbucketRepos(4), fakeRepo{Name: "Tools", Branch: "develop", Size: 5000})
	h := bitbucketHost(t, f)
	got, err := h.repos(context.Background(), "Acme")
	if err != nil {
		t.Fatalf("repos: %v", err)
	}
	if got.Records != 5 || len(got.Repos) != 5 || got.Unnamed != 0 {
		t.Fatalf("records=%d repos=%d unnamed=%d", got.Records, len(got.Repos), got.Unnamed)
	}
	var tools orgRepo
	for _, r := range got.Repos {
		if strings.HasSuffix(r.Name, "/tools") {
			tools = r
		}
	}
	want := orgRepo{Name: "bitbucket.org/acme/tools", Org: "Acme", Branch: "develop",
		Clone: "https://bitbucket.org/acme/Tools.git", Bytes: 5000, ref: "acme/Tools"}
	if tools != want {
		t.Fatalf("repo = %+v, want %+v", tools, want)
	}
	if calls := f.Calls(); len(calls) != 3 || calls[0] != "GET /repositories/{workspace}" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestBitbucket_NextLinkOffHostIsNotFollowed(t *testing.T) {
	f := bitbucketFake(t)
	f.PageSize = 2
	f.NextOffHost = true
	f.Workspaces["acme"] = bitbucketRepos(5)
	var mu sync.Mutex
	var hosts []string
	inner := routedTransport(t, f.Handler())
	o := connectortest.Options()
	o.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		hosts = append(hosts, r.URL.Host)
		mu.Unlock()
		return inner.RoundTrip(r)
	})
	h := bitbucketTestOpen(t, connector.NewClient(o), bitbucketAPICred())
	got, err := h.repos(context.Background(), "acme")
	if err == nil {
		t.Fatal("want an error for the off-host link")
	}
	if len(got.Repos) != 2 || got.Records != 2 {
		t.Fatalf("repos=%d records=%d, want the first page kept", len(got.Repos), got.Records)
	}
	for _, host := range hosts {
		if host != "api.bitbucket.org" {
			t.Fatalf("a request went to %q", host)
		}
	}
	if len(hosts) != 1 {
		t.Fatalf("requests = %d, want 1", len(hosts))
	}
	if strings.Contains(err.Error(), "evil.corp.test") {
		t.Fatalf("error names the other host: %v", err)
	}
}

func TestBitbucket_SkipsRepoWithNoMainBranch(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "full"}, {Name: "hollow", NoMain: true}}
	got, err := bitbucketHost(t, f).repos(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	if got.Records != 2 || len(got.Repos) != 1 || got.Repos[0].Name != "bitbucket.org/acme/full" {
		t.Fatalf("got %+v", got)
	}
}

// An empty repo is listed with a main branch and a size of 0, and its tree is
// a 404. It counts as a repo with no paths, read in full.
func TestBitbucket_EmptyRepoTreeIsComplete(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "blank", Empty: true}}
	h := bitbucketHost(t, f)
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 || l.Repos[0].Bytes != 0 || l.Repos[0].Branch != "main" {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	paths, complete, err := h.paths(context.Background(), l.Repos[0])
	if err != nil || !complete || len(paths) != 0 {
		t.Fatalf("paths = %v, %v, %v", paths, complete, err)
	}
	if calls := f.Calls(); len(calls) != 2 || calls[1] != "GET /repositories/{workspace}/{repo}/src/{ref}/" {
		t.Fatalf("calls = %v", calls)
	}
}

// A 404 for a repo that reports a size is not an empty repo. It stays an
// error, so the repo is cloned and a real problem shows up there.
func TestBitbucket_TreeNotFoundOnAFilledRepoIsAnError(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "small", Files: map[string]string{"agent.py": "x"}}}
	h := bitbucketHost(t, f)
	paths, complete, err := h.paths(context.Background(), orgRepo{Branch: "gone", Bytes: 1024, ref: "acme/small"})
	if err == nil || complete || len(paths) != 0 {
		t.Fatalf("paths = %v, %v, %v", paths, complete, err)
	}
}

func TestBitbucket_UnnamedFullName(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "ok"}, {Name: "x", FullName: "acme/x/../../y"}, {Name: "z", FullName: "acme"}}
	got, err := bitbucketHost(t, f).repos(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	if got.Records != 3 || len(got.Repos) != 1 || got.Unnamed != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestBitbucket_TreeCutAfterTenPages(t *testing.T) {
	f := bitbucketFake(t)
	f.TreePageSize = 1
	files := map[string]string{}
	for i := 0; i < 15; i++ {
		files["f"+strconv.Itoa(i)+".txt"] = "x"
	}
	f.Workspaces["acme"] = []fakeRepo{{Name: "big", Files: files}}
	h := bitbucketHost(t, f)
	repo := orgRepo{Name: "bitbucket.org/acme/big", Branch: "main", ref: "acme/big"}
	paths, complete, err := h.paths(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if complete || len(paths) != maxTreePages {
		t.Fatalf("complete=%v paths=%d", complete, len(paths))
	}
	if n := len(f.Calls()); n != maxTreePages {
		t.Fatalf("calls = %d, want %d", n, maxTreePages)
	}
}

func TestBitbucket_TreeWhole(t *testing.T) {
	f := bitbucketFake(t)
	f.TreePageSize = 2
	f.Workspaces["acme"] = []fakeRepo{{Name: "small", Files: map[string]string{".claude/settings.json": "{}", "agent.py": "x"}}}
	h := bitbucketHost(t, f)
	paths, complete, err := h.paths(context.Background(), orgRepo{Branch: "main", ref: "acme/small"})
	if err != nil || !complete {
		t.Fatalf("complete=%v err=%v", complete, err)
	}
	if !slices.Contains(paths, ".claude/settings.json") || !slices.Contains(paths, "agent.py") {
		t.Fatalf("paths = %v", paths)
	}
	if calls := f.Calls(); len(calls) != 2 || calls[0] != "GET /repositories/{workspace}/{repo}/src/{ref}/" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestBitbucket_BranchWithSlashIsCandidate(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "rel", Branch: "release/2026"}}
	h := bitbucketHost(t, f)
	paths, complete, err := h.paths(context.Background(), orgRepo{Branch: "release/2026", ref: "acme/rel"})
	if paths != nil || complete || err != nil {
		t.Fatalf("got %v %v %v", paths, complete, err)
	}
	if calls := f.Calls(); len(calls) != 0 {
		t.Fatalf("calls = %v, want none", calls)
	}
}

func TestBitbucket_FileByPath(t *testing.T) {
	f := bitbucketFake(t)
	f.Workspaces["acme"] = []fakeRepo{{Name: "app", Files: map[string]string{"sub dir/requirements.txt": "openai\n"}}}
	h := bitbucketHost(t, f)
	repo := orgRepo{Branch: "main", ref: "acme/app"}
	data, err := h.file(context.Background(), repo, "sub dir/requirements.txt")
	if err != nil || string(data) != "openai\n" {
		t.Fatalf("data=%q err=%v", data, err)
	}
	if calls := f.Calls(); len(calls) != 1 || calls[0] != "GET /repositories/{workspace}/{repo}/src/{ref}/{path}" {
		t.Fatalf("calls = %v", calls)
	}
	if _, err := h.file(context.Background(), repo, "missing.txt"); err == nil {
		t.Fatal("want an error for a missing file")
	}
}

func TestBitbucket_APIAuthForms(t *testing.T) {
	access := ""
	f := bitbucketFake(t)
	for k := range f.AccessTokens {
		access = k
	}
	f.Workspaces["acme"] = bitbucketRepos(1)
	var seen []string
	var mu sync.Mutex
	wrap := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		f.Handler().ServeHTTP(w, r)
	})
	tests := []struct {
		name string
		cred map[string]string
		want string
	}{
		{"api token", bitbucketAPICred(), basicAuth(bitbucketEmail, bitbucketToken())},
		{"access token", map[string]string{"access_token": access}, bearer(access)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			seen = nil
			h := bitbucketTestOpen(t, routedClient(t, wrap), tc.cred)
			got, err := h.repos(context.Background(), "acme")
			if err != nil || len(got.Repos) != 1 {
				t.Fatalf("repos=%d err=%v", len(got.Repos), err)
			}
			if len(seen) != 1 || seen[0] != tc.want {
				t.Fatalf("Authorization = %q, want %q", seen, tc.want)
			}
		})
	}
	t.Run("basic value is email and token", func(t *testing.T) {
		if !strings.HasPrefix(basicAuth(bitbucketEmail, "t"), "Basic ") {
			t.Fatal("not Basic")
		}
	})
	t.Run("wrong token is refused", func(t *testing.T) {
		h := bitbucketTestOpen(t, routedClient(t, f.Handler()), map[string]string{"email": bitbucketEmail, "api_token": "nope"})
		_, err := h.repos(context.Background(), "acme")
		if err == nil {
			t.Fatal("want a refusal")
		}
		if strings.Contains(err.Error(), "nope") {
			t.Fatalf("error holds the token: %v", err)
		}
	})
}

func TestBitbucket_GitAuth(t *testing.T) {
	tests := []struct {
		name string
		cred map[string]string
		want string
	}{
		{"api token", bitbucketAPICred(), basicAuth("x-bitbucket-api-token-auth", bitbucketToken())},
		{"access token", map[string]string{"access_token": "wsat-abc"}, basicAuth("x-token-auth", "wsat-abc")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := bitbucketTestOpen(t, connectortest.Client(), tc.cred)
			got, err := h.gitAuth(context.Background(), orgRepo{})
			if err != nil || got != tc.want {
				t.Fatalf("gitAuth = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestBitbucket_OpenNeedsACredential(t *testing.T) {
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{}, nil, nil)
	if _, err := bitbucketProvider().open(in, newSession(in, "bitbucket-api", nil, nil)); err == nil {
		t.Fatal("want an error with no credential")
	}
}

func TestBitbucket_EndpointOverrides(t *testing.T) {
	f := bitbucketFake(t)
	f.Origin = "https://api.bitbucket.corp.test"
	f.Workspaces["acme"] = bitbucketRepos(1)
	in := passInput(t, map[string]string{"orgs": "acme"}, bitbucketAPICred(),
		map[string]string{"bitbucket-api": "https://api.bitbucket.corp.test/", "bitbucket-git": "https://git.corp.test"},
		routedClient(t, f.Handler()))
	h, err := bitbucketProvider().open(in, newSession(in, "bitbucket-api", nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.repos(context.Background(), "acme")
	if err != nil || len(got.Repos) != 1 {
		t.Fatalf("repos=%d err=%v", len(got.Repos), err)
	}
	if got.Repos[0].Clone != "https://git.corp.test/acme/repo0.git" || got.Repos[0].Name != "bitbucket.org/acme/repo0" {
		t.Fatalf("repo = %+v", got.Repos[0])
	}
}

func TestBitbucket_Detect(t *testing.T) {
	cfg := func(url string) connectortest.FakeEnv {
		return connectortest.FakeEnv{Files: map[string][]byte{
			".git/config": []byte("[core]\n\tbare = false\n[remote \"origin\"]\n\turl = " + url + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"),
		}}
	}
	tests := []struct {
		name string
		env  connectortest.FakeEnv
		want bool
	}{
		{"ssh remote", cfg("git@bitbucket.org:acme/x.git"), true},
		{"https remote", cfg("https://bitbucket.org/acme/x.git"), true},
		{"https with user", cfg("https://dana@bitbucket.org/acme/x.git"), true},
		{"github remote", cfg("git@github.com:acme/x.git"), false},
		{"lookalike host", cfg("https://notbitbucket.org/acme/x.git"), false},
		{"host in path", cfg("https://git.corp.test/bitbucket.org/x.git"), false},
		{"no file", connectortest.FakeEnv{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := bitbucketProvider().detect(context.Background(), tc.env.Env())
			if err != nil {
				t.Fatal(err)
			}
			if got.Detected != tc.want {
				t.Fatalf("Detected = %v, want %v", got.Detected, tc.want)
			}
			if got.Credential != nil || got.From != "" || got.Validated {
				t.Fatalf("detect borrowed a credential: %+v", got)
			}
		})
	}
}

func TestBitbucket_DetectSendsNoRequest(t *testing.T) {
	env := connectortest.FakeEnv{Files: map[string][]byte{".git/config": []byte("[remote \"o\"]\n\turl = git@bitbucket.org:a/b.git\n")}}.Env()
	env.Client = routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("detect sent %s %s", r.Method, r.URL.Path)
	}))
	got, err := bitbucketProvider().detect(context.Background(), env)
	if err != nil || !got.Detected {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestBitbucket_SpecPassesCheckInfo(t *testing.T) {
	p := bitbucketProvider()
	info := connector.Info{
		ID: p.id, Name: p.name,
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode, Free: true, Mode: connector.ModeSnapshot,
		Spec: p.spec, Probes: p.probes, Gaps: p.gaps,
	}
	if err := connector.CheckInfo(info); err != nil {
		t.Fatalf("CheckInfo: %v", err)
	}
	if p.id != BitbucketID || p.name != "Bitbucket Cloud workspace repos" {
		t.Fatalf("id=%q name=%q", p.id, p.name)
	}
	ok := func(orgs, email string) (string, string) {
		return connector.CheckSettings(p.spec, map[string]string{"orgs": orgs},
			map[string]string{"email": email, "api_token": bitbucketToken()})
	}
	if f, r := ok("acme, Dev_Team-2", bitbucketEmail); r != "" {
		t.Fatalf("valid input refused: %s %s", f, r)
	}
	if f, r := ok("bad name!", bitbucketEmail); f != "settings.orgs" || r != "must be a Bitbucket workspace id" {
		t.Fatalf("orgs: %q %q", f, r)
	}
	if f, _ := ok("acme", "dana"); f != "credential.email" {
		t.Fatalf("email field = %q", f)
	}
	if f, r := connector.CheckSettings(p.spec, map[string]string{"orgs": "acme"}, map[string]string{"access_token": "wsat-abc"}); r != "" {
		t.Fatalf("access token refused: %s %s", f, r)
	}
	if f, _ := connector.CheckSettings(p.spec, map[string]string{"orgs": "acme", "max_repos": "0"}, nil); f != "settings.max_repos" {
		t.Fatalf("max_repos field = %q", f)
	}
	if !slices.Equal(p.gaps, []string{GapDefaultBranchOnly, GapReposPrefiltered, GapCommittersNotRead}) {
		t.Fatalf("gaps = %v", p.gaps)
	}
}
