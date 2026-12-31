package repos

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
)

func adoPAT() string { return strings.Repeat("a1b2c3", 8) }

// adoTestHost opens the provider's host against a fake that accepts the PAT.
func adoTestHost(t *testing.T, f *fakeAzureDevOps, cred map[string]string) host {
	t.Helper()
	clock := newFakeClock(time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC))
	in := passInput(t, map[string]string{"orgs": "acme"}, cred, nil, routedClient(t, f.Handler()))
	h, err := azureDevOpsProvider().open(in, newSession(in, "azure-devops-api", clock.Now, clock.Sleep))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func adoFake(t *testing.T) *fakeAzureDevOps {
	f := newFakeAzureDevOps(t, newFakeClock(connectortest.Now))
	f.PATs[adoPAT()] = true
	return f
}

func adoList(t *testing.T, f *fakeAzureDevOps) listing {
	t.Helper()
	l, err := adoTestHost(t, f, map[string]string{"token": adoPAT()}).repos(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAzureDevOps_ListsAcrossProjects(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{
		{Name: "tools", Project: "Platform", Branch: "main", Size: 4096},
		{Name: "bots", Project: "Research"},
	}
	l := adoList(t, f)
	if l.Records != 2 || len(l.Repos) != 2 || l.Unnamed != 0 {
		t.Fatalf("listing = %+v", l)
	}
	names := map[string]bool{}
	for _, r := range l.Repos {
		names[r.Name] = true
		if r.Org != "acme" || r.Branch == "" || strings.Contains(r.Branch, "refs/") {
			t.Fatalf("repo = %+v", r)
		}
	}
	if !names["dev.azure.com/acme/platform/tools"] || !names["dev.azure.com/acme/research/bots"] {
		t.Fatalf("names = %v", names)
	}
	if l.Repos[0].Bytes == 0 {
		t.Fatalf("size not read: %+v", l.Repos[0])
	}
	if calls := f.Calls(); len(calls) != 1 || calls[0] != "GET /{org}/_apis/git/repositories" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestAzureDevOps_ProjectWithSpace(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "Tools", Project: "Agent Platform", Files: map[string]string{"a.py": "x"}}}
	l := adoList(t, f)
	if len(l.Repos) != 1 {
		t.Fatalf("listing = %+v", l)
	}
	r := l.Repos[0]
	if r.Name != "dev.azure.com/acme/agent-platform/tools" {
		t.Fatalf("name = %q", r.Name)
	}
	if want := "https://dev.azure.com/acme/Agent%20Platform/_git/Tools"; r.Clone != want {
		t.Fatalf("clone = %q, want %q", r.Clone, want)
	}
	// The scan of a clone on somebody's machine gives the same name.
	if local, _ := schema.RepoName(r.Clone); local != r.Name {
		t.Fatalf("the clone is named %q, the repo %q", local, r.Name)
	}
	var seen string
	routed := routedTransport(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seen = req.URL.EscapedPath()
		f.Handler().ServeHTTP(w, req)
	}))
	o := connectortest.Options()
	o.Transport = routed
	in := passInput(t, nil, map[string]string{"token": adoPAT()}, nil, connector.NewClient(o))
	h, err := azureDevOpsProvider().open(in, newSession(in, "azure-devops-api", nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.paths(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seen, "Agent") || strings.Contains(seen, "%20") || !strings.Contains(seen, adoGUID("project", "Agent Platform")) {
		t.Fatalf("items path = %q", seen)
	}
}

func TestAzureDevOps_SkipsDisabledAndEmpty(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{
		{Name: "live", Project: "P"},
		{Name: "off", Project: "P", Disabled: true},
		{Name: "blank", Project: "P", Empty: true},
	}
	l := adoList(t, f)
	if l.Records != 3 || len(l.Repos) != 1 || l.Repos[0].Name != "dev.azure.com/acme/p/live" {
		t.Fatalf("listing = %+v", l)
	}
}

func TestAzureDevOps_SizeZeroRepoIsListed(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "fresh", Project: "P", SizeZero: true, Files: map[string]string{"a.py": "x"}}}
	l := adoList(t, f)
	if len(l.Repos) != 1 || l.Repos[0].Bytes != 0 {
		t.Fatalf("listing = %+v", l)
	}
}

func TestAzureDevOps_SameNameInTwoProjectsIsOneRepo(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{
		{Name: "bot", Project: "Agent Platform"},
		{Name: "bot", Project: "agent-platform"},
	}
	l := adoList(t, f)
	if l.Records != 2 || len(l.Repos) != 1 || l.Unnamed != 1 {
		t.Fatalf("listing = %+v", l)
	}
}

func TestAzureDevOps_SlashInNameIsUnnamed(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{
		{Name: "a/b", Project: "P"},
		{Name: "ok", Project: "Q/R"},
		{Name: "fine", Project: "P"},
	}
	l := adoList(t, f)
	if l.Records != 3 || l.Unnamed != 2 || len(l.Repos) != 1 {
		t.Fatalf("listing = %+v", l)
	}
}

func TestAzureDevOps_PathsDropLeadingSlash(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "tools", Project: "P", Branch: "release/2026",
		Files: map[string]string{"agent.py": "x", ".claude/settings.json": "{}"}}}
	h := adoTestHost(t, f, map[string]string{"token": adoPAT()})
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("repos: %v %+v", err, l)
	}
	if l.Repos[0].Branch != "release/2026" {
		t.Fatalf("branch = %q", l.Repos[0].Branch)
	}
	paths, whole, err := h.paths(context.Background(), l.Repos[0])
	if err != nil || !whole {
		t.Fatalf("paths: %v %v", err, whole)
	}
	got := map[string]bool{}
	for _, p := range paths {
		if p == "" || strings.HasPrefix(p, "/") {
			t.Fatalf("bad path %q", p)
		}
		got[p] = true
	}
	if !got["agent.py"] || !got[".claude/settings.json"] || len(paths) != 3 {
		t.Fatalf("paths = %v", paths)
	}
	if calls := f.Calls(); calls[len(calls)-1] != "GET /{org}/{project}/_apis/git/repositories/{id}/items" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestAzureDevOps_FileOctetStream(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "tools", Project: "P", Files: map[string]string{"sub/requirements.txt": "openai\n"}}}
	h := adoTestHost(t, f, map[string]string{"token": adoPAT()})
	l, err := h.repos(context.Background(), "acme")
	if err != nil || len(l.Repos) != 1 {
		t.Fatalf("repos: %v %+v", err, l)
	}
	b, err := h.file(context.Background(), l.Repos[0], "sub/requirements.txt")
	if err != nil || string(b) != "openai\n" {
		t.Fatalf("file = %q, %v", b, err)
	}
	if _, err := h.file(context.Background(), l.Repos[0], "missing.txt"); err == nil {
		t.Fatal("a missing file read without an error")
	}
}

func TestAzureDevOps_GitAuth(t *testing.T) {
	f := adoFake(t)
	f.Bearers["entra-token"] = true
	r := orgRepo{}

	got, err := adoTestHost(t, f, map[string]string{"token": adoPAT()}).gitAuth(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	enc, ok := strings.CutPrefix(got, "Basic ")
	if !ok {
		t.Fatalf("auth = %q", got)
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || string(raw) != ":"+adoPAT() {
		t.Fatalf("decoded = %q, %v", raw, err)
	}

	h := adoTestHost(t, f, map[string]string{"access_token": "entra-token"})
	if got, err := h.gitAuth(context.Background(), r); err != nil || got != "Bearer entra-token" {
		t.Fatalf("auth = %q, %v", got, err)
	}
	f.Orgs["acme"] = []fakeRepo{{Name: "tools", Project: "P"}}
	if l, err := h.repos(context.Background(), "acme"); err != nil || len(l.Repos) != 1 {
		t.Fatalf("bearer listing: %v %+v", err, l)
	}
	h.forget()
	if got, _ := h.gitAuth(context.Background(), r); strings.Contains(got, "entra-token") {
		t.Fatal("forget kept the token")
	}
}

func TestAzureDevOps_RefusedCredential(t *testing.T) {
	f := adoFake(t)
	f.Orgs["acme"] = []fakeRepo{{Name: "tools", Project: "P"}}
	h := adoTestHost(t, f, map[string]string{"token": "wrong" + adoPAT()})
	_, err := h.repos(context.Background(), "acme")
	if p := connector.ProblemOf(err); err == nil || p == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("err = %v, want %s", err, connector.CodeCredentialRefused)
	}
	if strings.Contains(err.Error(), adoPAT()) {
		t.Fatalf("error holds the token: %v", err)
	}
}

func TestAzureDevOps_Detect(t *testing.T) {
	p := azureDevOpsProvider()
	const (
		az      = "az account get-access-token --resource 499b84ac-1321-427f-aa17-267ca6975798 --query accessToken --output tsv"
		azCloud = "az cloud show --query name --output tsv"
	)
	ctx := context.Background()

	t.Run("variable wins", func(t *testing.T) {
		env := connectortest.FakeEnv{
			Vars:   map[string]string{"AZURE_DEVOPS_EXT_PAT": adoPAT()},
			Path:   map[string]string{"az": "/usr/bin/az"},
			Output: map[string][]byte{az: []byte("entra-token\n")},
		}.Env()
		a, err := p.detect(ctx, env)
		if err != nil {
			t.Fatal(err)
		}
		if !a.Detected || a.Credential["token"] != adoPAT() || len(a.Credential) != 1 || a.From != "AZURE_DEVOPS_EXT_PAT" || a.Validated || len(a.Signals) != 0 {
			t.Fatalf("availability = %+v", a)
		}
	})
	t.Run("az output", func(t *testing.T) {
		tok := "eyJ" + strings.Repeat("x", 40)
		env := connectortest.FakeEnv{
			Path:   map[string]string{"az": "/usr/bin/az"},
			Output: map[string][]byte{az: []byte(tok + "\n"), azCloud: []byte("AzureCloud\n")},
		}.Env()
		a, err := p.detect(ctx, env)
		if err != nil {
			t.Fatal(err)
		}
		if a.Credential["access_token"] != tok || len(a.Credential) != 1 || a.From != "az account get-access-token" || strings.Contains(a.From, tok) {
			t.Fatalf("availability = %+v", a)
		}
	})
	t.Run("az of another cloud", func(t *testing.T) {
		env := connectortest.FakeEnv{
			Path:   map[string]string{"az": "/usr/bin/az"},
			Output: map[string][]byte{az: []byte("eyJ-a-token\n"), azCloud: []byte("AzureUSGovernment\n")},
		}.Env()
		a, err := p.detect(ctx, env)
		if err != nil || a.Detected || a.Credential != nil || a.Note == "" {
			t.Fatalf("availability = %+v, %v", a, err)
		}
	})
	t.Run("az fails", func(t *testing.T) {
		env := connectortest.FakeEnv{Path: map[string]string{"az": "/usr/bin/az"}}.Env()
		a, err := p.detect(ctx, env)
		if err != nil || a.Credential != nil || a.From != "" {
			t.Fatalf("availability = %+v, %v", a, err)
		}
		if a.Detected || len(a.Signals) != 0 {
			t.Fatalf("availability = %+v: az on PATH with no token is a probe, which the caller checks", a)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		a, err := p.detect(ctx, connectortest.FakeEnv{}.Env())
		if err != nil || a.Detected || a.Credential != nil {
			t.Fatalf("availability = %+v, %v", a, err)
		}
	})
	t.Run("sends no request", func(t *testing.T) {
		env := connectortest.FakeEnv{Vars: map[string]string{"AZURE_DEVOPS_EXT_PAT": adoPAT()}}.Env()
		env.Client = routedClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("Detect sent %s %s", r.Method, r.URL.Path)
		}))
		if _, err := p.detect(ctx, env); err != nil {
			t.Fatal(err)
		}
	})
}

func TestAzureDevOps_SpecPassesCheckInfo(t *testing.T) {
	p := azureDevOpsProvider()
	info := connector.Info{
		ID: p.id, Name: p.name, Category: connector.CategoryCode, Mode: connector.ModeSnapshot, Free: true,
		Roles:  []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Spec:   p.spec,
		Probes: p.probes,
		Gaps:   p.gaps,
	}
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if p.id != AzureDevOpsID || p.name != "Azure DevOps organization repos" {
		t.Fatalf("id %q name %q", p.id, p.name)
	}
	var orgs connector.Field
	for _, f := range p.spec.Settings {
		if f.Name == "orgs" {
			orgs = f
		}
	}
	if !orgs.Required || !orgs.List {
		t.Fatalf("orgs = %+v", orgs)
	}
	for _, ok := range []string{"acme", "a", "acme-dev", "A1"} {
		if why := orgs.Check(ok); why != "" {
			t.Errorf("%q refused: %s", ok, why)
		}
	}
	for _, bad := range []string{"", "-acme", "acme-", "a b", "acme/x", "a.b", strings.Repeat("a", 51)} {
		if orgs.Check(bad) != "must be an Azure DevOps organization name" {
			t.Errorf("%q accepted", bad)
		}
	}
}
