package repos

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

func gitlabToken() string { return "gl" + "pat-" + strings.Repeat("A1b2", 5) }

// gitlabOpen opens the GitLab host against fake for one pass.
func gitlabOpen(t *testing.T, fake *fakeGitLab, settings map[string]string) host {
	t.Helper()
	clock := fake.clock
	in := passInput(t, settings, map[string]string{"token": gitlabToken()}, nil, routedClient(t, fake.Handler()))
	h, err := gitlabProvider().open(in, newSession(in, "gitlab-api", clock.Now, clock.Sleep))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return h
}

func gitlabNewFake(t *testing.T) *fakeGitLab {
	t.Helper()
	return newFakeGitLab(t, newFakeClock(connectortest.Now))
}

func TestGitLab_ListsSubgroupsAndPages(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.PageSize = 2
	fake.Groups["acme"] = []fakeRepo{
		{Name: "Tools", Size: 4096},
		{Name: "bot", Project: "platform"},
		{Name: "web", Project: "platform/ui", Branch: "dev"},
	}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	l, err := h.repos(context.Background(), "acme")
	if err != nil {
		t.Fatalf("repos: %v", err)
	}
	if l.Records != 3 || len(l.Repos) != 3 || l.Unnamed != 0 {
		t.Fatalf("listing = %+v", l)
	}
	got := l.Repos[0]
	if got.Name != "gitlab.com/acme/tools" || got.Org != "acme" || got.Branch != "main" ||
		got.Clone != "https://gitlab.com/acme/Tools.git" || got.ref != "1001" || got.Bytes != 4096 {
		t.Fatalf("first repo = %+v", got)
	}
	if n := l.Repos[2].Name; n != "gitlab.com/acme/platform/ui/web" || l.Repos[2].Branch != "dev" {
		t.Fatalf("third repo = %+v", l.Repos[2])
	}
	calls := fake.Calls()
	if len(calls) != 2 || !strings.HasSuffix(calls[1], "&page=2") || !strings.Contains(calls[0], "per_page=100") ||
		!strings.Contains(calls[0], "include_subgroups=true") || !strings.Contains(calls[0], "archived=false") {
		t.Fatalf("calls = %v", calls)
	}
}

func TestGitLab_SubgroupPathIsOneSegment(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme/platform"] = []fakeRepo{{Name: "bot"}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme/platform"})
	l, err := h.repos(context.Background(), "acme/platform")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("repos = %+v, %v", l, err)
	}
	calls := fake.Calls()
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "/api/v4/groups/acme%2Fplatform/projects?") {
		t.Fatalf("calls = %v", calls)
	}
}

func TestGitLab_SkipsArchivedAndEmpty(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme"] = []fakeRepo{
		{Name: "live"},
		{Name: "old", Archived: true},
		{Name: "blank", Empty: true},
		{Name: "odd", FullName: "acme/bad name"},
	}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	l, err := h.repos(context.Background(), "acme")
	if err != nil {
		t.Fatalf("repos: %v", err)
	}
	if l.Records != 4 || l.Unnamed != 1 || len(l.Repos) != 1 || l.Repos[0].Name != "gitlab.com/acme/live" {
		t.Fatalf("listing = %+v", l)
	}
}

func TestGitLab_TreeCutAfterTenPages(t *testing.T) {
	fake := gitlabNewFake(t)
	files := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"} {
		files[n+".txt"] = "x"
	}
	fake.TreePageSize = 1
	fake.Groups["acme"] = []fakeRepo{{Name: "big", Files: files}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	l, _ := h.repos(context.Background(), "acme")
	paths, complete, err := h.paths(context.Background(), l.Repos[0])
	if err != nil {
		t.Fatalf("paths: %v", err)
	}
	if complete || len(paths) != 10 {
		t.Fatalf("complete = %v, paths = %d", complete, len(paths))
	}
	tree := 0
	for _, c := range fake.Calls() {
		if strings.Contains(c, "/repository/tree") {
			tree++
		}
	}
	if tree != 10 {
		t.Fatalf("tree calls = %d, want 10", tree)
	}
}

func TestGitLab_PathsWholeAndBlobsOnly(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme"] = []fakeRepo{{Name: "svc", Files: map[string]string{"svc/requirements.txt": "x", "README.md": "y"}}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	l, _ := h.repos(context.Background(), "acme")
	paths, complete, err := h.paths(context.Background(), l.Repos[0])
	if err != nil || !complete {
		t.Fatalf("paths: complete = %v, err = %v", complete, err)
	}
	if want := []string{"README.md", "svc/requirements.txt"}; !slices.Equal(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestGitLab_BranchWithSlashIsAQueryValue(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme"] = []fakeRepo{{Name: "svc", Branch: "release/2026", Files: map[string]string{"requirements.txt": "openai\n"}}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	l, _ := h.repos(context.Background(), "acme")
	paths, complete, err := h.paths(context.Background(), l.Repos[0])
	if err != nil || !complete || len(paths) != 1 {
		t.Fatalf("paths = %v, %v, %v", paths, complete, err)
	}
	data, err := h.file(context.Background(), l.Repos[0], "requirements.txt")
	if err != nil || string(data) != "openai\n" {
		t.Fatalf("file = %q, %v", data, err)
	}
	calls := fake.Calls()
	tree, file := calls[1], calls[2]
	if !strings.HasPrefix(tree, "/api/v4/projects/1001/repository/tree?ref=release%2F2026&") {
		t.Fatalf("tree call = %s", tree)
	}
	if file != "/api/v4/projects/1001/repository/files/requirements.txt/raw?ref=release%2F2026" {
		t.Fatalf("file call = %s", file)
	}
}

func TestGitLab_FileEscapesPath(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme"] = []fakeRepo{{Name: "svc", Files: map[string]string{"svc/requirements.txt": "openai\n"}}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	l, _ := h.repos(context.Background(), "acme")
	data, err := h.file(context.Background(), l.Repos[0], "svc/requirements.txt")
	if err != nil || string(data) != "openai\n" {
		t.Fatalf("file = %q, %v", data, err)
	}
	calls := fake.Calls()
	if got := calls[len(calls)-1]; !strings.HasPrefix(got, "/api/v4/projects/1001/repository/files/svc%2Frequirements.txt/raw?") {
		t.Fatalf("file call = %s", got)
	}
	if _, err := h.file(context.Background(), l.Repos[0], "missing.txt"); err == nil {
		t.Fatal("a missing file should be an error")
	}
}

func TestGitLab_SelfManagedURL(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme"] = []fakeRepo{{Name: "bot"}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme", "url": "https://gitlab.corp.test"})
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("repos = %+v, %v", l, err)
	}
	if r := l.Repos[0]; r.Name != "gitlab.corp.test/acme/bot" || r.Clone != "https://gitlab.corp.test/acme/bot.git" {
		t.Fatalf("repo = %+v", r)
	}
}

func TestGitLab_EndpointOverrides(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Groups["acme"] = []fakeRepo{{Name: "bot"}}
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": gitlabToken()},
		map[string]string{"gitlab-api": "https://api.corp.test/", "gitlab-git": "https://git.corp.test"}, routedClient(t, fake.Handler()))
	h, err := gitlabProvider().open(in, newSession(in, "gitlab-api", nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("repos = %+v, %v", l, err)
	}
	if r := l.Repos[0]; r.Name != "gitlab.com/acme/bot" || r.Clone != "https://git.corp.test/acme/bot.git" {
		t.Fatalf("repo = %+v", r)
	}
	if c := fake.Calls(); len(c) != 1 || !strings.HasPrefix(c[0], "/api/v4/groups/acme/projects") {
		t.Fatalf("calls = %v", c)
	}
}

func TestGitLab_GitAuth(t *testing.T) {
	fake := gitlabNewFake(t)
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	got, err := h.gitAuth(context.Background(), orgRepo{})
	if err != nil {
		t.Fatal(err)
	}
	if want := basicAuth("oauth2", gitlabToken()); got != want {
		t.Fatalf("gitAuth = %q, want %q", got, want)
	}
	h.forget()
	if got, _ := h.gitAuth(context.Background(), orgRepo{}); got != basicAuth(gitlabUser, "") {
		t.Fatalf("token survived forget")
	}
}

func TestGitLab_SendsBearerToken(t *testing.T) {
	fake := gitlabNewFake(t)
	fake.Tokens = []string{gitlabToken()}
	fake.Groups["acme"] = []fakeRepo{{Name: "bot"}}
	h := gitlabOpen(t, fake, map[string]string{"orgs": "acme"})
	if _, err := h.repos(context.Background(), "acme"); err != nil {
		t.Fatalf("repos with the right token: %v", err)
	}
	fake.Tokens = []string{"other"}
	_, err := h.repos(context.Background(), "acme")
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("err = %v, want credential_refused", err)
	}
}

func TestGitLab_BadNextPageHeader(t *testing.T) {
	// A page that points back at itself must not loop.
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": gitlabToken()}, nil,
		routedClient(t, gitlabLoopHandler()))
	h2, err := gitlabProvider().open(in, newSession(in, "gitlab-api", nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	_, err = h2.repos(context.Background(), "acme")
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeProviderError {
		t.Fatalf("err = %v, want provider_error", err)
	}
}

func TestGitLab_Detect(t *testing.T) {
	tok := gitlabToken()
	cliLine := "glab config get token --host gitlab.com"
	tests := []struct {
		name     string
		env      connectortest.FakeEnv
		fake     *fakeGitLab
		status   int
		wantCred string
		wantFrom string
		wantSet  map[string]string
		wantCode string
		wantVal  bool
		wantNote bool
	}{
		{name: "variable wins over the CLI",
			env: connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok}, Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{"glab config get host": nil, cliLine: []byte("other-token\n")}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		{name: "CLI output when no variable",
			env: connectortest.FakeEnv{Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{cliLine: []byte(tok + "\n")}},
			wantCred: tok, wantFrom: "glab config get token", wantVal: true},
		{name: "custom host from a bare name",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "gitlab.corp.test"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://gitlab.corp.test"}, wantVal: true},
		{name: "custom host from a URL",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "https://gitlab.corp.test/"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://gitlab.corp.test"}, wantVal: true},
		{name: "CLI asked for the custom host",
			env: connectortest.FakeEnv{Vars: map[string]string{"GITLAB_HOST": "gitlab.corp.test"}, Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{"glab config get token --host gitlab.corp.test": []byte(tok)}},
			wantCred: tok, wantFrom: "glab config get token", wantSet: map[string]string{"url": "https://gitlab.corp.test"}, wantVal: true},
		{name: "CLI asked for a host with a port",
			env: connectortest.FakeEnv{Vars: map[string]string{"GITLAB_HOST": "gitlab.corp.test:8443"}, Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{"glab config get token --host gitlab.corp.test:8443": []byte(tok), "glab config get token --host gitlab.corp.test": []byte("other-token")}},
			wantCred: tok, wantFrom: "glab config get token", wantSet: map[string]string{"url": "https://gitlab.corp.test:8443"}, wantVal: true},
		{name: "gitlab.com in GITLAB_HOST sets no url",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "gitlab.com"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		{name: "any address of gitlab.com sets no url",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "http://GitLab.com/acme"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		{name: "GITLAB_URI when GITLAB_HOST is empty",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": " ", "GITLAB_URI": "https://gitlab.corp.test", "GL_HOST": "other.corp.test"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://gitlab.corp.test"}, wantVal: true},
		{name: "GL_HOST last",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GL_HOST": "gitlab.corp.test"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://gitlab.corp.test"}, wantVal: true},
		{name: "a user and a query in the address are left out",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "https://dana:pw@gitlab.corp.test/?a=b"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://gitlab.corp.test"}, wantVal: true},
		// Nothing is sent to an address that a run refuses. It is given as it is, so that is said.
		{name: "a plain http host is not asked",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "http://gitlab.corp.test"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "http://gitlab.corp.test"}},
		{name: "a host with a path is not asked",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "corp.test/gitlab/"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://corp.test/gitlab"}},
		{name: "the CLI's token for a plain http host",
			env: connectortest.FakeEnv{Vars: map[string]string{"GITLAB_HOST": "http://gitlab.corp.test"}, Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{"glab config get token --host gitlab.corp.test": []byte(tok), cliLine: []byte("other-token")}},
			wantCred: tok, wantFrom: "glab config get token", wantSet: map[string]string{"url": "http://gitlab.corp.test"}},
		{name: "a host that is none",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "https://[::1"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantSet: map[string]string{"url": "https://"}},
		{name: "a host that is none, and the CLI",
			env: connectortest.FakeEnv{Vars: map[string]string{"GITLAB_HOST": "https://"}, Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{cliLine: []byte(tok), "glab config get token --host ": []byte(tok)}},
			wantSet: map[string]string{"url": "https://"}},
		// The server is given without a login too: a token somebody gives this tool may be for it.
		{name: "a host and no login",
			env:     connectortest.FakeEnv{Vars: map[string]string{"GITLAB_HOST": "gitlab.corp.test"}},
			wantSet: map[string]string{"url": "https://gitlab.corp.test"}},
		// In a job that another server runs, a token may be for that one.
		{name: "a job on another server",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_CI": "true", "CI_SERVER_URL": "https://gitlab.corp.test"}},
			wantNote: true},
		// The login that glab keeps for gitlab.com is for that server, whoever runs the job.
		{name: "a job on another server, and the CLI",
			env: connectortest.FakeEnv{Vars: map[string]string{"GITLAB_CI": "true", "CI_SERVER_URL": "https://gitlab.corp.test"}, Path: map[string]string{"glab": "/bin/glab"},
				Output: map[string][]byte{cliLine: []byte(tok)}},
			wantCred: tok, wantFrom: "glab config get token", wantVal: true},
		{name: "a job on another server, and a host that says gitlab.com",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_CI": "true", "CI_SERVER_URL": "https://gitlab.corp.test", "GITLAB_HOST": "gitlab.com"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		// The CLI may be set up for another server. When it is here and cannot be asked, as in
		// an elevated run, a token in a variable may be for that one.
		{name: "a CLI that does not answer, and a variable",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok}, Path: map[string]string{"glab": "/bin/glab"}},
			wantNote: true},
		{name: "a CLI that does not answer, and a host that says gitlab.com",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_HOST": "gitlab.com"}, Path: map[string]string{"glab": "/bin/glab"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		{name: "a CLI that does not answer, in a job of gitlab.com",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok, "GITLAB_CI": "true", "CI_SERVER_URL": "https://gitlab.com"}, Path: map[string]string{"glab": "/bin/glab"}},
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		{name: "401 is refused",
			env:  connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok}},
			fake: &fakeGitLab{Tokens: []string{"another"}}, wantFrom: "GITLAB_TOKEN", wantCode: connector.CodeCredentialRefused},
		{name: "403 still counts as validated",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": tok}},
			status:   403,
			wantCred: tok, wantFrom: "GITLAB_TOKEN", wantVal: true},
		{name: "a token with a space is ignored",
			env:      connectortest.FakeEnv{Vars: map[string]string{"GITLAB_TOKEN": "bad token"}},
			wantFrom: ""},
		{name: "a failing CLI is no token",
			env:      connectortest.FakeEnv{Path: map[string]string{"glab": "/bin/glab"}},
			wantFrom: ""},
		{name: "nothing here",
			env: connectortest.FakeEnv{}, wantFrom: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env.Env()
			switch {
			case tc.status != 0:
				env.Client = routedClient(t, gitlabStatusHandler(tc.status))
			case tc.fake != nil:
				tc.fake.clock = newFakeClock(connectortest.Now)
				env.Client = routedClient(t, tc.fake.Handler())
			case tc.wantCred != "":
				ok := gitlabNewFake(t)
				ok.Tokens = []string{tok}
				env.Client = routedClient(t, ok.Handler())
			}
			av, err := gitlabProvider().detect(context.Background(), env)
			if tc.wantCode != "" {
				p := connector.ProblemOf(err)
				if p == nil || p.Code != tc.wantCode {
					t.Fatalf("err = %v, want %s", err, tc.wantCode)
				}
			} else if err != nil {
				t.Fatalf("detect: %v", err)
			}
			if av.From != tc.wantFrom {
				t.Fatalf("From = %q, want %q", av.From, tc.wantFrom)
			}
			if strings.Contains(av.From, tok) {
				t.Fatal("From holds the token")
			}
			if got := av.Credential["token"]; got != tc.wantCred {
				t.Fatalf("credential differs from what was wanted (len %d, want %d)", len(got), len(tc.wantCred))
			}
			if av.Validated != tc.wantVal {
				t.Fatalf("Validated = %v, want %v", av.Validated, tc.wantVal)
			}
			if want := tc.wantCred != "" || tc.wantCode != ""; av.Detected != want || len(av.Signals) != 0 {
				t.Fatalf("Detected = %v, want %v; Signals = %v", av.Detected, want, av.Signals)
			}
			if !mapsEqual(av.Settings, tc.wantSet) {
				t.Fatalf("Settings = %v, want %v", av.Settings, tc.wantSet)
			}
			if (av.Note != "") != tc.wantNote || strings.Contains(av.Note, "corp") {
				t.Fatalf("Note = %q, want one: %v", av.Note, tc.wantNote)
			}
			if tc.wantFrom == "" && tc.wantCred == "" && len(av.Credential) != 0 {
				t.Fatal("a credential was returned for nothing")
			}
		})
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestGitLab_DetectCommandError(t *testing.T) {
	env := connectortest.FakeEnv{Path: map[string]string{"glab": "/bin/glab"}}.Env()
	env.Commands = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("elevated") }
	av, err := gitlabProvider().detect(context.Background(), env)
	if err != nil || av.Credential != nil || av.From != "" {
		t.Fatalf("detect = %+v, %v", av, err)
	}
	if av.Detected || len(av.Signals) != 0 {
		t.Fatalf("detect = %+v: glab on PATH with no token is a probe, which the caller checks", av)
	}
}

func TestGitLab_SpecPassesCheckInfo(t *testing.T) {
	p := gitlabProvider()
	info := connector.Info{
		ID: p.id, Name: p.name,
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode, Free: true, Mode: connector.ModeSnapshot,
		Spec: p.spec, Probes: p.probes, Gaps: p.gaps,
	}
	if err := connector.CheckInfo(info); err != nil {
		t.Fatalf("CheckInfo: %v", err)
	}
	if p.id != GitLabID || p.name != "GitLab group repos" {
		t.Fatalf("id = %q, name = %q", p.id, p.name)
	}
	good := map[string]string{"orgs": "acme, acme/platform", "url": "https://gitlab.corp.test", "max_repos": "50"}
	cred := map[string]string{"token": gitlabToken()}
	if f, r := connector.CheckSettings(p.spec, good, cred); r != "" {
		t.Fatalf("good settings refused: %s %s", f, r)
	}
	for _, bad := range []map[string]string{
		{"orgs": "acme/"}, {"orgs": "acme//x"}, {"orgs": "-acme"}, {"orgs": "ac me"}, {"orgs": strings.Repeat("a", 256)},
		{"orgs": "acme", "url": "http://gitlab.corp.test"}, {"orgs": "acme", "url": "https://gitlab.corp.test/x"},
		{"orgs": "acme", "max_repos": "0"}, {},
	} {
		if _, r := connector.CheckSettings(p.spec, bad, cred); r == "" {
			t.Fatalf("settings %v were accepted", bad)
		}
	}
	if _, r := connector.CheckSettings(p.spec, good, map[string]string{"token": "a b"}); r == "" {
		t.Fatal("a token with a space was accepted")
	}
	if !slices.Equal(p.spec.AddressSettings, []string{"url"}) {
		t.Fatalf("AddressSettings = %v", p.spec.AddressSettings)
	}
}
