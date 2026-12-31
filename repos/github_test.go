package repos

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func githubToken() string { return "gh" + "p_" + strings.Repeat("A1b2", 9) }

// githubTestOpen opens the GitHub host against the fake.
func githubTestOpen(t *testing.T, f *fakeGitHub, clock *fakeClock, settings, cred map[string]string) host {
	t.Helper()
	in := passInput(t, settings, cred, nil, routedClient(t, f.Handler()))
	s := newSession(in, "github", clock.Now, clock.Sleep)
	h, err := githubProvider().open(in, s)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return h
}

func githubSetup(t *testing.T) (*fakeGitHub, *fakeClock, host) {
	t.Helper()
	clock := newFakeClock(sesStart())
	f := newFakeGitHub(t, clock)
	tok := githubToken()
	f.Tokens[tok] = true
	h := githubTestOpen(t, f, clock, map[string]string{"orgs": "acme"}, map[string]string{"token": tok})
	return f, clock, h
}

func githubCount(f *fakeGitHub, call string) int {
	n := 0
	for _, c := range f.Calls() {
		if c == call {
			n++
		}
	}
	return n
}

func TestGitHub_ListsAndPages(t *testing.T) {
	f, _, h := githubSetup(t)
	f.PageSize = 2
	f.Orgs["acme"] = []fakeRepo{
		{Name: "Beta", Size: 4096},
		{Name: "alpha", Size: 8192},
		{Name: "old", Archived: true},
		{Name: "off", Disabled: true},
		{Name: "blank", Empty: true},
	}
	l, err := h.repos(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	if got := githubCount(f, "GET /orgs/{org}/repos"); got != 3 {
		t.Fatalf("listing calls = %d, want 3", got)
	}
	if l.Records != 5 || l.Unnamed != 0 || len(l.Repos) != 3 {
		t.Fatalf("listing = %+v", l)
	}
	if l.Repos[0].Name != "github.com/acme/alpha" || l.Repos[1].Name != "github.com/acme/beta" || l.Repos[2].Name != "github.com/acme/blank" {
		t.Fatalf("names = %q, %q, %q", l.Repos[0].Name, l.Repos[1].Name, l.Repos[2].Name)
	}
	if l.Repos[0].Bytes != 8192 || l.Repos[0].Branch != "main" || l.Repos[0].Org != "acme" {
		t.Fatalf("repo = %+v", l.Repos[0])
	}
	if l.Repos[1].Clone != "https://github.com/acme/Beta.git" {
		t.Fatalf("clone = %q", l.Repos[1].Clone)
	}
}

func TestGitHub_SizeZeroRepoIsListed(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "fresh", SizeZero: true, Files: map[string]string{"a.py": "x"}}}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 || l.Repos[0].Bytes != 0 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
}

func TestGitHub_EmptyRepoTreeIsComplete(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "blank", Empty: true}}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	paths, complete, err := h.paths(context.Background(), l.Repos[0])
	if err != nil || !complete || len(paths) != 0 {
		t.Fatalf("paths = %v, %v, %v", paths, complete, err)
	}
	if n := githubCount(f, "GET /repos/{owner}/{repo}/git/trees/{ref}"); n != 1 {
		t.Fatalf("%d tree requests, want 1", n)
	}
}

func TestGitHub_ListingCapIsAnError(t *testing.T) {
	old := maxListPages
	maxListPages = 2
	t.Cleanup(func() { maxListPages = old })
	f, _, h := githubSetup(t)
	f.PageSize = 1
	f.Orgs["acme"] = []fakeRepo{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	l, err := h.repos(context.Background(), "acme")
	if err == nil {
		t.Fatal("want an error")
	}
	if pr := connector.ProblemOf(err); pr == nil || pr.Code != connector.CodeProviderError {
		t.Fatalf("err = %v", err)
	}
	if len(l.Repos) != 2 || l.Records != 2 {
		t.Fatalf("listing = %+v", l)
	}
}

func TestGitHub_MixedCaseNameIsLowercased(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "Agent-Tools"}}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	if l.Repos[0].Name != "github.com/acme/agent-tools" {
		t.Fatalf("name = %q", l.Repos[0].Name)
	}
	if l.Repos[0].Clone != "https://github.com/acme/Agent-Tools.git" {
		t.Fatalf("clone = %q", l.Repos[0].Clone)
	}
}

func TestGitHub_BadFullNameIsUnnamed(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{
		{Name: "a", FullName: "acme/x/y"},
		{Name: "b", FullName: "../x"},
		{Name: "good"},
	}
	l, err := h.repos(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	if l.Records != 3 || l.Unnamed != 2 || len(l.Repos) != 1 || l.Repos[0].Name != "github.com/acme/good" {
		t.Fatalf("listing = %+v", l)
	}
}

func TestGitHub_DuplicateNamesCountAsUnnamed(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "Tools"}, {Name: "tools"}}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 || l.Unnamed != 1 || l.Records != 2 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
}

func TestGitHub_PartialListingOnError(t *testing.T) {
	f, _, h := githubSetup(t)
	f.PageSize = 1
	f.FailPage["acme"] = 2
	f.Orgs["acme"] = []fakeRepo{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	l, err := h.repos(context.Background(), "acme")
	if err == nil {
		t.Fatal("want an error")
	}
	if l.Records != 1 || len(l.Repos) != 1 {
		t.Fatalf("listing = %+v", l)
	}
	if strings.Contains(err.Error(), githubToken()) {
		t.Fatal("the error holds the token")
	}
}

func TestGitHub_NextLinkOffHostIsNotFollowed(t *testing.T) {
	clock := newFakeClock(sesStart())
	tok := githubToken()
	calls := 0
	client := routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Link", `<https://evil.test/orgs/acme/repos?page=2>; rel="next"`)
		w.Write([]byte(`[{"full_name": "acme/a", "default_branch": "main", "size": 1}]`))
	}))
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": tok}, nil, client)
	h, err := githubProvider().open(in, newSession(in, "github", clock.Now, clock.Sleep))
	if err != nil {
		t.Fatal(err)
	}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || calls != 1 || len(l.Repos) != 1 {
		t.Fatalf("calls %d, listing %+v, err %v", calls, l, err)
	}
}

func TestGitHub_EnterpriseURL(t *testing.T) {
	clock := newFakeClock(sesStart())
	f := newFakeGitHub(t, clock)
	tok := githubToken()
	f.Tokens[tok] = true
	f.Orgs["acme"] = []fakeRepo{{Name: "tools", Files: map[string]string{"a.py": "x"}}}
	h := githubTestOpen(t, f, clock,
		map[string]string{"orgs": "acme", "url": "https://ghe.corp.test"}, map[string]string{"token": tok})
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	if !f.PrefixStripped() {
		t.Fatal("the API call did not go under /api/v3")
	}
	if l.Repos[0].Name != "ghe.corp.test/acme/tools" || l.Repos[0].Clone != "https://ghe.corp.test/acme/tools.git" {
		t.Fatalf("repo = %+v", l.Repos[0])
	}
}

// An enterprise with data residency has its API at an address of its own. Its repos keep
// the address that people know.
func TestGitHub_DataResidencyURL(t *testing.T) {
	for _, u := range []string{"https://corp.ghe.com", "https://API.Corp.GHE.com/"} {
		clock := newFakeClock(sesStart())
		f := newFakeGitHub(t, clock)
		tok := githubToken()
		f.Tokens[tok] = true
		f.Orgs["acme"] = []fakeRepo{{Name: "tools", Files: map[string]string{"a.py": "x"}}}
		h := githubTestOpen(t, f, clock, map[string]string{"orgs": "acme", "url": u}, map[string]string{"token": tok})
		if api := h.(*githubHost).api; strings.TrimRight(api, "/") != "https://api.corp.ghe.com" {
			t.Fatalf("%s: the API is at %q", u, api)
		}
		l, err := h.repos(context.Background(), "acme")
		if err != nil || len(l.Repos) != 1 {
			t.Fatalf("%s: listing = %+v, %v", u, l, err)
		}
		if f.PrefixStripped() {
			t.Fatalf("%s: the API call went under /api/v3", u)
		}
		if l.Repos[0].Name != "corp.ghe.com/acme/tools" || l.Repos[0].Clone != "https://corp.ghe.com/acme/tools.git" {
			t.Fatalf("%s: repo = %+v", u, l.Repos[0])
		}
	}
}

func TestGitHub_EndpointOverrides(t *testing.T) {
	clock := newFakeClock(sesStart())
	f := newFakeGitHub(t, clock)
	tok := githubToken()
	f.Tokens[tok] = true
	f.Orgs["acme"] = []fakeRepo{{Name: "tools"}}
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": tok},
		map[string]string{"github-api": "https://api.stand-in.test/", "github-git": "https://git.stand-in.test"},
		routedClient(t, f.Handler()))
	h, err := githubProvider().open(in, newSession(in, "github", clock.Now, clock.Sleep))
	if err != nil {
		t.Fatal(err)
	}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	if l.Repos[0].Clone != "https://git.stand-in.test/acme/tools.git" || l.Repos[0].Name != "github.com/acme/tools" {
		t.Fatalf("repo = %+v", l.Repos[0])
	}
}

func TestGitHub_PathsAndTruncated(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Truncated["cut"] = true
	files := map[string]string{"src/agent.py": "x", ".mcp.json": "{}"}
	f.Orgs["acme"] = []fakeRepo{{Name: "whole", Files: files}, {Name: "cut", Files: files}}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 2 {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	for _, r := range l.Repos {
		paths, complete, err := h.paths(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"src", "src/agent.py", ".mcp.json"} {
			if !slices.Contains(paths, want) {
				t.Fatalf("%s: paths %v miss %q", r.Name, paths, want)
			}
		}
		if wantComplete := r.Name == "github.com/acme/whole"; complete != wantComplete {
			t.Fatalf("%s: complete = %v", r.Name, complete)
		}
	}
}

func TestGitHub_BranchWithSlashIsCandidate(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "rel", Branch: "release/2026", Files: map[string]string{"a.py": "x"}}}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 || l.Repos[0].Branch != "release/2026" {
		t.Fatalf("listing = %+v, %v", l, err)
	}
	paths, complete, err := h.paths(context.Background(), l.Repos[0])
	if paths != nil || complete || err != nil {
		t.Fatalf("paths = %v, %v, %v", paths, complete, err)
	}
	if n := githubCount(f, "GET /repos/{owner}/{repo}/git/trees/{ref}"); n != 0 {
		t.Fatalf("%d tree requests, want none", n)
	}
}

func TestGitHub_FileIsRaw(t *testing.T) {
	f, _, h := githubSetup(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "tools", Files: map[string]string{"docs/my file.txt": "hello", "package.json": `{"a": 1}`}}}
	l, _ := h.repos(context.Background(), "acme")
	b, err := h.file(context.Background(), l.Repos[0], "docs/my file.txt")
	if err != nil || string(b) != "hello" {
		t.Fatalf("file = %q, %v", b, err)
	}
	var accept string
	for _, s := range f.Seen() {
		if strings.HasSuffix(s.Call, "/contents/{path}") {
			accept = s.Header.Get("Accept")
			if s.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
				t.Fatalf("api version = %q", s.Header.Get("X-GitHub-Api-Version"))
			}
		}
	}
	if accept != "application/vnd.github.raw+json" {
		t.Fatalf("accept = %q", accept)
	}
	if _, err := h.file(context.Background(), l.Repos[0], "missing.txt"); err == nil {
		t.Fatal("want an error for a missing file")
	}
}

func TestGitHub_GitAuth(t *testing.T) {
	_, _, h := githubSetup(t)
	got, err := h.gitAuth(context.Background(), orgRepo{Org: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, "Basic "))
	if err != nil || string(raw) != "x-access-token:"+githubToken() {
		t.Fatalf("auth = %q, %v", raw, err)
	}
}

func TestGitHub_AppTokenForEachOrg(t *testing.T) {
	key, pemText := sesRSAKey(t)
	clock := newFakeClock(sesStart())
	f := newFakeGitHub(t, clock)
	f.AppID, f.AppKey = "123", key
	f.Orgs["acme"] = []fakeRepo{{Name: "a"}}
	f.Orgs["beta"] = []fakeRepo{{Name: "b"}}
	h := githubTestOpen(t, f, clock,
		map[string]string{"orgs": "acme,beta", "app_id": "123"}, map[string]string{"private_key": pemText})
	ctx := context.Background()
	var auths []string
	for _, org := range []string{"acme", "beta"} {
		l, err := h.repos(ctx, org)
		if err != nil || len(l.Repos) != 1 {
			t.Fatalf("%s: %+v, %v", org, l, err)
		}
		a, err := h.gitAuth(ctx, l.Repos[0])
		if err != nil {
			t.Fatal(err)
		}
		auths = append(auths, a)
	}
	if auths[0] == auths[1] {
		t.Fatal("two orgs share one token")
	}
	if f.MintCount() != 2 || githubCount(f, "GET /orgs/{org}/installation") != 2 {
		t.Fatalf("mints %d, calls %v", f.MintCount(), f.Calls())
	}
	h.forget()
	if _, err := h.gitAuth(ctx, orgRepo{Org: "acme"}); err != nil || f.MintCount() != 3 {
		t.Fatalf("forget did not drop the token: mints %d, %v", f.MintCount(), err)
	}
}

func TestGitHub_OpenNeedsACredential(t *testing.T) {
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{}, nil, nil)
	_, err := githubProvider().open(in, newSession(in, "github", nil, nil))
	var p *connector.Problem
	if !errors.As(err, &p) || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("err = %v", err)
	}
}

func TestGitHub_Detect(t *testing.T) {
	ghp := githubToken()
	other := "gh" + "p_" + strings.Repeat("Z9y8", 9)
	ent := "gh" + "e_" + strings.Repeat("Q7w6", 9)
	whoami := "gh auth token --hostname github.com"
	tests := []struct {
		name         string
		env          connectortest.FakeEnv
		accepted     []string
		wantDetected bool
		wantFrom     string
		wantToken    string
		wantSettings map[string]string
		wantValid    bool
		wantCode     string
		wantPrefix   bool
		refused      bool
		wantNote     bool
	}{
		{
			name:         "GH_TOKEN wins over GITHUB_TOKEN",
			env:          connectortest.FakeEnv{Vars: map[string]string{"GH_TOKEN": ghp, "GITHUB_TOKEN": other}},
			accepted:     []string{ghp},
			wantDetected: true, wantFrom: "GH_TOKEN", wantToken: ghp, wantValid: true,
		},
		{
			name:         "GITHUB_TOKEN alone",
			env:          connectortest.FakeEnv{Vars: map[string]string{"GITHUB_TOKEN": other}},
			accepted:     []string{other},
			wantDetected: true, wantFrom: "GITHUB_TOKEN", wantToken: other, wantValid: true,
		},
		{
			name: "gh auth token when no variable",
			env: connectortest.FakeEnv{
				Path:   map[string]string{"gh": "/usr/bin/gh"},
				Output: map[string][]byte{whoami: []byte(ghp + "\n")},
			},
			accepted:     []string{ghp},
			wantDetected: true, wantFrom: "gh auth token", wantToken: ghp, wantValid: true,
		},
		{
			name: "gh fails",
			env:  connectortest.FakeEnv{Path: map[string]string{"gh": "/usr/bin/gh"}},
		},
		{
			name: "gh not on path",
			env:  connectortest.FakeEnv{Output: map[string][]byte{whoami: []byte(ghp)}},
		},
		{
			name: "enterprise host",
			env: connectortest.FakeEnv{Vars: map[string]string{
				"GH_HOST": "ghe.corp.test", "GH_ENTERPRISE_TOKEN": ent, "GH_TOKEN": ghp}},
			accepted:     []string{ent},
			wantDetected: true, wantFrom: "GH_ENTERPRISE_TOKEN", wantToken: ent, wantValid: true,
			wantSettings: map[string]string{"url": "https://ghe.corp.test"}, wantPrefix: true,
		},
		{
			name: "enterprise host from gh",
			env: connectortest.FakeEnv{
				Vars:   map[string]string{"GH_HOST": "ghe.corp.test"},
				Path:   map[string]string{"gh": "gh"},
				Output: map[string][]byte{"gh auth token --hostname ghe.corp.test": []byte(ent)},
			},
			accepted:     []string{ent},
			wantDetected: true, wantFrom: "gh auth token", wantToken: ent, wantValid: true,
			wantSettings: map[string]string{"url": "https://ghe.corp.test"}, wantPrefix: true,
		},
		{
			name: "data residency: gh takes the login of github.com's variables",
			env: connectortest.FakeEnv{Vars: map[string]string{
				"GH_HOST": "corp.ghe.com", "GH_ENTERPRISE_TOKEN": ent, "GITHUB_TOKEN": ghp}},
			accepted:     []string{ent, ghp},
			wantDetected: true, wantFrom: "GITHUB_TOKEN", wantToken: ghp, wantValid: true,
			wantSettings: map[string]string{"url": "https://corp.ghe.com"},
		},
		{
			name:         "refused token",
			env:          connectortest.FakeEnv{Vars: map[string]string{"GH_TOKEN": ghp}},
			wantDetected: true, wantFrom: "GH_TOKEN", wantToken: ghp, wantCode: connector.CodeCredentialRefused,
			refused: true,
		},
		{
			name: "token with a space is ignored",
			env:  connectortest.FakeEnv{Vars: map[string]string{"GH_TOKEN": "bad token", "GITHUB_TOKEN": ""}},
		},
		// Nothing is sent to an address that a run refuses. It is given as it is, so that is said.
		{
			name:         "a host with a path is not asked",
			env:          connectortest.FakeEnv{Vars: map[string]string{"GH_HOST": "ghe.corp.test/x", "GH_ENTERPRISE_TOKEN": ent, "GH_TOKEN": ghp}},
			accepted:     []string{ent, ghp},
			wantDetected: true, wantFrom: "GH_ENTERPRISE_TOKEN", wantToken: ent,
			wantSettings: map[string]string{"url": "https://ghe.corp.test/x"},
		},
		{
			name: "a host with a path, and tokens of github.com",
			env: connectortest.FakeEnv{
				Vars:   map[string]string{"GH_HOST": "ghe.corp.test/x", "GH_TOKEN": ghp},
				Path:   map[string]string{"gh": "/usr/bin/gh"},
				Output: map[string][]byte{whoami: []byte(ghp + "\n"), "gh auth token --hostname ghe.corp.test/x": []byte(ghp)},
			},
			accepted:     []string{ghp},
			wantSettings: map[string]string{"url": "https://ghe.corp.test/x"},
		},
		// In a job that another server runs, a token may be for that one.
		{
			name:     "a job on another server",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITHUB_TOKEN": ghp, "GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://ghe.corp.test"}},
			accepted: []string{ghp},
			wantNote: true,
		},
		// The login that gh keeps for github.com is for that server, whoever runs the job.
		{
			name: "a job on another server, and gh",
			env: connectortest.FakeEnv{
				Vars:   map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://ghe.corp.test"},
				Path:   map[string]string{"gh": "/usr/bin/gh"},
				Output: map[string][]byte{whoami: []byte(ghp + "\n")},
			},
			accepted:     []string{ghp},
			wantDetected: true, wantFrom: "gh auth token", wantToken: ghp, wantValid: true,
		},
		// The server is given without a login too: a token somebody gives this tool may be for it.
		{
			name:         "a GH_HOST and no login",
			env:          connectortest.FakeEnv{Vars: map[string]string{"GH_HOST": "ghe.corp.test"}},
			wantSettings: map[string]string{"url": "https://ghe.corp.test"},
		},
		{
			name: "a job on another server, and a GH_HOST that says github.com",
			env: connectortest.FakeEnv{Vars: map[string]string{
				"GH_TOKEN": ghp, "GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://ghe.corp.test", "GH_HOST": "github.com"}},
			accepted:     []string{ghp},
			wantDetected: true, wantFrom: "GH_TOKEN", wantToken: ghp, wantValid: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeGitHub(t, newFakeClock(sesStart()))
			for _, a := range tt.accepted {
				f.Tokens[a] = true
			}
			env := tt.env.Env()
			env.Client = routedClient(t, f.Handler())
			av, err := githubProvider().detect(context.Background(), env)
			if tt.wantCode != "" {
				var p *connector.Problem
				if !errors.As(err, &p) || p.Code != tt.wantCode {
					t.Fatalf("err = %v, want code %s", err, tt.wantCode)
				}
				if strings.Contains(err.Error(), tt.wantToken) {
					t.Fatal("the error holds the token")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if av.Detected != tt.wantDetected || len(av.Signals) != 0 {
				t.Fatalf("Detected = %v, Signals = %v", av.Detected, av.Signals)
			}
			if len(av.Settings) != len(tt.wantSettings) || av.Settings["url"] != tt.wantSettings["url"] {
				t.Fatalf("settings = %v", av.Settings)
			}
			if (av.Note != "") != tt.wantNote || strings.Contains(av.Note, "corp") {
				t.Fatalf("Note = %q, want one: %v", av.Note, tt.wantNote)
			}
			if !tt.wantDetected {
				if av.Credential != nil || av.From != "" {
					t.Fatalf("availability = %+v", av)
				}
				return
			}
			if av.From != tt.wantFrom || strings.Contains(av.From, tt.wantToken) {
				t.Fatalf("From = %q", av.From)
			}
			if tt.refused {
				if av.Credential != nil || strings.Contains(fmt.Sprintf("%+v", av), tt.wantToken) {
					t.Fatal("a refused token stays in the result")
				}
			} else if av.Credential["token"] != tt.wantToken || len(av.Credential) != 1 {
				t.Fatalf("credential = %v", av.Credential)
			}
			if av.Validated != tt.wantValid {
				t.Fatalf("Validated = %v", av.Validated)
			}
			if f.PrefixStripped() != tt.wantPrefix {
				t.Fatalf("api v3 prefix seen = %v", f.PrefixStripped())
			}
		})
	}
}

// The address of github.com is no Enterprise Server's: its API is on a host of its own.
func TestGitHub_PublicAddress(t *testing.T) {
	for _, u := range []string{"", "https://github.com", " https://GitHub.com/ "} {
		in := connector.Input{Settings: map[string]string{"url": u}, Client: connector.NewClient(connector.ClientOptions{})}
		api, git, name, err := githubBases(in)
		if err != nil || api != githubDefaultAPI || git != githubDefaultGit || name != githubDefaultHost {
			t.Errorf("%q: %s, %s, %s, %v", u, api, git, name, err)
		}
	}
}

func TestGitHub_DetectOtherAnswerIsNotValidated(t *testing.T) {
	tok := githubToken()
	env := connectortest.FakeEnv{Vars: map[string]string{"GH_TOKEN": tok}}.Env()
	env.Client = routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	av, err := githubProvider().detect(context.Background(), env)
	if err != nil || !av.Detected || av.Validated || av.Credential["token"] != tok {
		t.Fatalf("availability = %+v, err %v", av, err)
	}
}

func TestGitHub_SpecPassesCheckInfo(t *testing.T) {
	p := githubProvider()
	info := connector.Info{
		ID: p.id, Name: p.name,
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode, Free: true, Mode: connector.ModeSnapshot,
		Spec: p.spec, Probes: p.probes, Gaps: p.gaps,
	}
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if p.id != GitHubID || p.name != "GitHub organization repos" {
		t.Fatalf("id %q, name %q", p.id, p.name)
	}
	tok := map[string]string{"token": githubToken()}
	good := map[string]string{"orgs": "acme, Acme-2", "max_repos": "50", "url": "https://ghe.corp.test", "app_id": "Iv1.abc123"}
	if f, why := connector.CheckSettings(p.spec, good, tok); why != "" {
		t.Fatalf("good settings refused: %s %s", f, why)
	}
	for name, s := range map[string]map[string]string{
		"org with slash":  {"orgs": "acme/x"},
		"org with dash":   {"orgs": "-acme"},
		"url with path":   {"orgs": "acme", "url": "https://ghe.corp.test/x"},
		"url http":        {"orgs": "acme", "url": "http://ghe.corp.test"},
		"app id zero":     {"orgs": "acme", "app_id": "0123"},
		"max repos zero":  {"orgs": "acme", "max_repos": "0"},
		"max repos large": {"orgs": "acme", "max_repos": "100001"},
	} {
		if _, why := connector.CheckSettings(p.spec, s, tok); why == "" {
			t.Errorf("%s: settings were accepted", name)
		}
	}
	app := map[string]string{"private_key": "pem"}
	if _, why := connector.CheckSettings(p.spec, map[string]string{"orgs": "acme"}, app); why == "" {
		t.Error("an app key without app_id was accepted")
	}
	if f, why := connector.CheckSettings(p.spec, map[string]string{"orgs": "acme", "app_id": "12345"}, app); why != "" {
		t.Errorf("app key refused: %s %s", f, why)
	}
}
