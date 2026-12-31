package repos

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

var syncProviderIDs = []string{GitHubID, GitLabID, AzureDevOpsID, BitbucketID}

// syncKit is one provider's fake API and the names it gives repos.
type syncKit struct {
	id       string
	handler  http.Handler
	cred     map[string]string
	prefix   string
	put      func(org string, r fakeRepo)
	path     func(org string, r fakeRepo) string
	name     func(org string, r fakeRepo) string
	conn     func(ScanFunc) *Connector
	github   *fakeGitHub
	reports  bool
	skipsOld bool
}

func syncNewKit(t *testing.T, id string, clock *fakeClock) *syncKit {
	t.Helper()
	k := &syncKit{id: id, reports: true, skipsOld: true}
	switch id {
	case GitHubID:
		f := newFakeGitHub(t, clock)
		tok := githubToken()
		f.Tokens[tok] = true
		k.github = f
		k.handler, k.cred, k.prefix, k.conn = f.Handler(), map[string]string{"token": tok}, "/gh", GitHub
		k.put = func(org string, r fakeRepo) { f.Orgs[org] = append(f.Orgs[org], r) }
		k.path = func(org string, r fakeRepo) string { return "/gh/" + org + "/" + r.Name + ".git" }
		k.name = func(org string, r fakeRepo) string { return "github.com/" + org + "/" + strings.ToLower(r.Name) }
	case GitLabID:
		f := newFakeGitLab(t, clock)
		tok := "gl" + "pat-" + strings.Repeat("Z9y8", 5)
		f.Tokens = []string{tok}
		k.handler, k.cred, k.prefix, k.conn = f.Handler(), map[string]string{"token": tok}, "/gl", GitLab
		k.put = func(org string, r fakeRepo) { f.Groups[org] = append(f.Groups[org], r) }
		k.path = func(org string, r fakeRepo) string { return "/gl/" + org + "/" + r.Name + ".git" }
		k.name = func(org string, r fakeRepo) string { return "gitlab.com/" + org + "/" + strings.ToLower(r.Name) }
	case AzureDevOpsID:
		f := newFakeAzureDevOps(t, clock)
		f.PATs[adoPAT()] = true
		k.handler, k.cred, k.prefix, k.conn = f.Handler(), map[string]string{"token": adoPAT()}, "/ado", AzureDevOps
		k.put = func(org string, r fakeRepo) {
			r.Project = "platform"
			f.Orgs[org] = append(f.Orgs[org], r)
		}
		k.path = func(org string, r fakeRepo) string { return "/ado/" + org + "/platform/_git/" + r.Name }
		k.name = func(org string, r fakeRepo) string {
			return "dev.azure.com/" + org + "/platform/" + strings.ToLower(r.Name)
		}
	case BitbucketID:
		f := newFakeBitbucket(t, clock)
		f.APITokens[bitbucketEmail] = bitbucketToken()
		k.skipsOld = false
		k.handler, k.cred, k.prefix, k.conn = f.Handler(), bitbucketAPICred(), "/bb", Bitbucket
		k.put = func(org string, r fakeRepo) { f.Workspaces[org] = append(f.Workspaces[org], r) }
		k.path = func(org string, r fakeRepo) string { return "/bb/" + org + "/" + r.Name + ".git" }
		k.name = func(org string, r fakeRepo) string { return "bitbucket.org/" + org + "/" + strings.ToLower(r.Name) }
	default:
		t.Fatalf("no kit for %s", id)
	}
	return k
}

// syncRig is one pass's fixtures: a fake API, a git host, a work folder and a
// clock.
type syncRig struct {
	t     *testing.T
	k     *syncKit
	clock *fakeClock
	git   *gitHost
	work  string
}

func syncNewRig(t *testing.T, id string) *syncRig {
	t.Helper()
	requireGit(t)
	clock := newFakeClock(sesStart())
	return &syncRig{t: t, k: syncNewKit(t, id, clock), clock: clock, git: newGitHost(t), work: t.TempDir()}
}

// add lists a repo in the fake API and serves a bare copy on the git host.
func (r *syncRig) add(org string, repo fakeRepo) {
	r.t.Helper()
	r.k.put(org, repo)
	if !repo.Empty {
		r.git.addRepo(r.k.path(org, repo), repo.Files)
	}
}

func (r *syncRig) connector(scan ScanFunc) *Connector {
	c := r.k.conn(scan)
	c.git = gitCloner{allow: map[string]bool{"http": true}}
	c.workDir = r.work
	c.now = r.clock.Now
	c.sleep = r.clock.Sleep
	return c
}

func (r *syncRig) endpoints() map[string]string {
	return map[string]string{r.k.id + "-git": r.git.URL() + r.k.prefix}
}

func (r *syncRig) input(extra map[string]string) connector.Input {
	r.t.Helper()
	settings := map[string]string{"orgs": "acme"}
	for k, v := range extra {
		settings[k] = v
	}
	return passInput(r.t, settings, r.k.cred, r.endpoints(), routedClient(r.t, r.k.handler))
}

func (r *syncRig) sync(scan ScanFunc, extra map[string]string) (*connector.Output, error) {
	r.t.Helper()
	return r.connector(scan).Sync(context.Background(), r.input(extra))
}

func (r *syncRig) workEntries() []string {
	r.t.Helper()
	entries, err := os.ReadDir(r.work)
	if err != nil {
		r.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (r *syncRig) requireWorkEmpty() {
	r.t.Helper()
	if left := r.workEntries(); len(left) != 0 {
		r.t.Errorf("the work folder still holds %v", left)
	}
}

// syncRecorder notes each repo the scan saw.
type syncRecorder struct {
	mu    sync.Mutex
	repos []string
	dirs  []string
	found []bool
}

func (s *syncRecorder) add(t Target) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := os.Stat(t.Dir)
	s.repos = append(s.repos, t.Repo)
	s.dirs = append(s.dirs, t.Dir)
	s.found = append(s.found, err == nil)
}

func (s *syncRecorder) names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.repos)
}

func syncObs(t Target) schema.Observation {
	return schema.Observation{
		Kind: schema.KindAgent, Role: schema.RoleFound, Source: "repo:" + t.Repo,
		ObservedAt: t.Now.UTC().Format("2006-01-02T15:04:05Z"), Layer: 1, AgentType: "code_agent",
		Confidence: 80, Name: "bot", Fingerprint: "repo:" + t.Repo + ":agent.py#bot",
		Keys:     []string{"repo:" + t.Repo, "repo:" + t.Repo + ":agent.py#bot"},
		Evidence: schema.Evidence{"kind": "repo_file", "path": "agent.py"},
	}
}

// scan is a scan that records each repo and finds one agent in it.
func (s *syncRecorder) scan() ScanFunc {
	return func(_ context.Context, t Target) (*Found, error) {
		s.add(t)
		return &Found{Observations: []schema.Observation{syncObs(t)}}, nil
	}
}

func syncGap(out *connector.Output, name string) (string, bool) {
	for _, g := range out.Gaps {
		if g.Name == name {
			return g.Reason, true
		}
	}
	return "", false
}

var (
	syncAgentFiles  = map[string]string{"requirements.txt": "openai-agents==1.0\n", "agent.py": "print(1)\n"}
	syncClaudeFiles = map[string]string{".claude/settings.json": "{}\n"}
	syncPlainFiles  = map[string]string{"requirements.txt": "requests\n"}
)

func TestSync_OnlyCandidatesAreCloned(t *testing.T) {
	for _, id := range syncProviderIDs {
		t.Run(id, func(t *testing.T) {
			r := syncNewRig(t, id)
			repos := []fakeRepo{
				{Name: "agents", Files: syncAgentFiles},
				{Name: "claude-bot", Files: syncClaudeFiles},
				{Name: "plain", Files: syncPlainFiles},
				{Name: "blank", Empty: true},
			}
			if r.k.skipsOld {
				repos = append(repos, fakeRepo{Name: "old", Files: syncAgentFiles, Archived: true, Disabled: true})
			}
			for _, repo := range repos {
				r.add("acme", repo)
			}
			rec := &syncRecorder{}
			out, err := r.sync(rec.scan(), nil)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{r.k.name("acme", repos[0]), r.k.name("acme", repos[1])}
			if got := rec.names(); !slices.Equal(got, want) {
				t.Fatalf("scanned %v, want %v", got, want)
			}
			if len(out.Observations) != 2 || out.Read != 1+len(repos) {
				t.Errorf("observations %d, read %d", len(out.Observations), out.Read)
			}
			// The git host saw clones of the two candidates and nothing else.
			cloned := map[string]bool{}
			for _, req := range r.git.requests() {
				known := false
				for _, repo := range repos {
					if strings.HasPrefix(req.Path, r.k.path("acme", repo)+"/") {
						cloned[repo.Name] = true
						known = true
					}
				}
				if !known {
					t.Errorf("a request reached %s", req.Path)
				}
			}
			if len(cloned) != 2 || !cloned["agents"] || !cloned["claude-bot"] {
				t.Errorf("cloned %v", cloned)
			}
			if problems := connectortest.CheckOutput(r.connector(nil).Info(), out); len(problems) > 0 {
				t.Errorf("output: %v", problems)
			}
			r.requireWorkEmpty()
		})
	}
}

func TestSync_ReadCountsListingsAndRecords(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	for _, n := range []string{"a", "b", "c"} {
		r.k.put("acme", fakeRepo{Name: n})
	}
	for _, n := range []string{"d", "e", "f", "g"} {
		r.k.put("beta", fakeRepo{Name: n})
	}
	r.k.github.PageSize = 2
	r.k.github.FailPage["beta"] = 2
	out, err := r.sync(syncOK(&syncRecorder{}), map[string]string{"orgs": "acme,beta"})
	if err != nil {
		t.Fatal(err)
	}
	// acme: 1 for the listing and 3 records. beta: the 2 records of page 1.
	if out.Read != 1+3+2 {
		t.Errorf("read = %d", out.Read)
	}
	if reason, ok := syncGap(out, GapReposNotListed); !ok || !connector.ValidCode(reason) {
		t.Errorf("gaps = %+v", out.Gaps)
	}
}

func syncOK(rec *syncRecorder) ScanFunc { return rec.scan() }

func TestSync_EmptyOrgReadsAsUsed(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.k.github.Orgs["acme"] = []fakeRepo{}
	r.k.github.Installed, r.k.github.Alerts = map[string][]string{"acme": {}}, map[string][]fakeAlert{"acme": {}}
	rec := &syncRecorder{}
	c := r.connector(rec.scan())
	out, err := c.Sync(context.Background(), r.input(nil))
	if err != nil {
		t.Fatal(err)
	}
	// The lists of repos, of installed apps and of alerts, all empty.
	if out.Read != 3 || len(out.Gaps) != 0 || len(out.Observations) != 0 {
		t.Fatalf("output = %+v", out)
	}
	if problems := connectortest.CheckOutput(c.Info(), out); len(problems) > 0 {
		t.Errorf("output: %v", problems)
	}
	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	opts := connectortest.Options()
	opts.Transport = routedTransport(t, r.k.handler)
	rn := &connector.Runner{Client: opts, Signatures: b, Endpoints: r.endpoints(), Timeout: time.Minute}
	res, err := rn.Run(context.Background(), []connector.Job{{
		Connector:  c,
		Settings:   map[string]string{"orgs": "acme"},
		Credential: map[string]string{"token": githubToken()},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != connector.StatusUsed {
		t.Errorf("status = %s, problem = %v, gaps = %+v", res[0].Status, res[0].Problem, res[0].Gaps)
	}
	if len(rec.names()) != 0 || len(r.git.requests()) != 0 {
		t.Error("something was cloned")
	}
}

func TestSync_TokenRenewedAcrossTheHour(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	key, pemText := sesRSAKey(t)
	f := r.k.github
	f.Tokens = map[string]bool{}
	f.AppID, f.AppKey = "123", key
	r.k.cred = map[string]string{"private_key": pemText}
	r.git.allowAuth = func(auth string) bool {
		raw, ok := strings.CutPrefix(auth, "Basic ")
		if !ok {
			return false
		}
		dec, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return false
		}
		tok, ok := strings.CutPrefix(string(dec), "x-access-token:")
		return ok && f.ValidToken(tok)
	}
	names := []string{"bot-1", "bot-2", "bot-3", "bot-4"}
	for _, n := range names {
		r.add("acme", fakeRepo{Name: n, Files: syncAgentFiles})
	}
	rec := &syncRecorder{}
	scan := func(ctx context.Context, tg Target) (*Found, error) {
		rec.add(tg)
		r.clock.Advance(25 * time.Minute)
		return &Found{Observations: []schema.Observation{syncObs(tg)}}, nil
	}
	out, err := r.sync(scan, map[string]string{"app_id": "123"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.names()) != 4 || len(out.Observations) != 4 {
		t.Fatalf("scanned %v", rec.names())
	}
	if f.MintCount() < 2 {
		t.Fatalf("mints = %d", f.MintCount())
	}
	cloneToken := func(name string) string {
		var tok string
		for _, req := range r.git.requests() {
			if !strings.HasPrefix(req.Path, "/gh/acme/"+name+".git/") {
				continue
			}
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(req.Authorization, "Basic "))
			got := strings.TrimPrefix(string(raw), "x-access-token:")
			if tok != "" && got != tok {
				t.Errorf("%s: clone used two tokens", name)
			}
			tok = got
		}
		return tok
	}
	apiToken := func(name string) string {
		var tok string
		for _, s := range f.Seen() {
			if !strings.Contains(s.Path, "/repos/acme/"+name+"/") {
				continue
			}
			got := strings.TrimPrefix(s.Header.Get("Authorization"), "Bearer ")
			if tok != "" && got != tok {
				t.Errorf("%s: API calls used two tokens", name)
			}
			tok = got
		}
		return tok
	}
	first, second := apiToken("bot-1"), apiToken("bot-3")
	if first == "" || second == "" || first == second {
		t.Fatalf("tokens: first %q, second %q", first, second)
	}
	for i, n := range names {
		want := first
		if i >= 2 {
			want = second
		}
		if got := cloneToken(n); got != want {
			t.Errorf("%s: clone token is not the expected one", n)
		}
		if got := apiToken(n); got != want {
			t.Errorf("%s: API token is not the expected one", n)
		}
	}
}

func TestSync_CloneFolderDeleted(t *testing.T) {
	t.Run("good scan", func(t *testing.T) {
		r := syncNewRig(t, GitHubID)
		r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
		rec := &syncRecorder{}
		if _, err := r.sync(rec.scan(), nil); err != nil {
			t.Fatal(err)
		}
		if len(rec.dirs) != 1 || !rec.found[0] {
			t.Fatalf("the clone was not there during the scan: %+v", rec)
		}
		abs, _ := filepath.Abs(r.work)
		rel, err := filepath.Rel(abs, rec.dirs[0])
		if err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("the clone %q is not under the work folder", rec.dirs[0])
		}
		r.requireWorkEmpty()
	})
	t.Run("scan error", func(t *testing.T) {
		r := syncNewRig(t, GitHubID)
		r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
		rec := &syncRecorder{}
		out, err := r.sync(func(_ context.Context, tg Target) (*Found, error) {
			rec.add(tg)
			return nil, errors.New("the scan failed")
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if reason, ok := syncGap(out, GapReposNotScanned); !ok || reason != connector.CodeProviderError {
			t.Errorf("gaps = %+v", out.Gaps)
		}
		r.requireWorkEmpty()
	})
	t.Run("cancelled context", func(t *testing.T) {
		r := syncNewRig(t, GitHubID)
		r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rec := &syncRecorder{}
		_, err := r.connector(rec.scan()).Sync(ctx, r.input(nil))
		if err == nil {
			t.Error("a cancelled pass read nothing and should say so")
		}
		r.requireWorkEmpty()
	})
}

func TestSync_DeadlineMidScanRemovesClone(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	for _, n := range []string{"bot-a", "bot-b", "bot-c"} {
		r.add("acme", fakeRepo{Name: n, Files: syncAgentFiles})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &syncRecorder{}
	scan := func(ctx context.Context, tg Target) (*Found, error) {
		rec.add(tg)
		if strings.HasSuffix(tg.Repo, "bot-b") {
			cancel()
			return nil, ctx.Err()
		}
		return &Found{Observations: []schema.Observation{syncObs(tg)}}, nil
	}
	out, err := r.connector(scan).Sync(ctx, r.input(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.names(); len(got) != 2 {
		t.Errorf("scanned %v", got)
	}
	if len(out.Observations) != 1 || !strings.HasSuffix(out.Observations[0].Source, "bot-a") {
		t.Errorf("observations = %d", len(out.Observations))
	}
	if reason, ok := syncGap(out, GapReposNotScanned); !ok || reason != connector.CodeTimeout {
		t.Errorf("gaps = %+v", out.Gaps)
	}
	r.requireWorkEmpty()
}

func TestSync_ScanPanicIsContained(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	for _, n := range []string{"bot-a", "bot-b"} {
		r.add("acme", fakeRepo{Name: n, Files: syncAgentFiles})
	}
	rec := &syncRecorder{}
	scan := func(_ context.Context, tg Target) (*Found, error) {
		rec.add(tg)
		if strings.HasSuffix(tg.Repo, "bot-a") {
			panic("the scan broke")
		}
		return &Found{Observations: []schema.Observation{syncObs(tg)}}, nil
	}
	out, err := r.sync(scan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.names()) != 2 || len(out.Observations) != 1 {
		t.Errorf("scanned %v, observations %d", rec.names(), len(out.Observations))
	}
	if reason, ok := syncGap(out, GapReposNotScanned); !ok || reason != connector.CodeProviderError {
		t.Errorf("gaps = %+v", out.Gaps)
	}
	r.requireWorkEmpty()
}

func TestSync_OverLimit(t *testing.T) {
	for _, id := range syncProviderIDs {
		t.Run(id, func(t *testing.T) {
			r := syncNewRig(t, id)
			r.add("acme", fakeRepo{Name: "bot-a", Files: syncAgentFiles})
			r.add("acme", fakeRepo{Name: "bot-b", Files: syncAgentFiles})
			rec := &syncRecorder{}
			out, err := r.sync(rec.scan(), map[string]string{"max_repos": "1"})
			if err != nil {
				t.Fatal(err)
			}
			if len(rec.names()) != 1 {
				t.Errorf("scanned %v", rec.names())
			}
			if reason, ok := syncGap(out, GapReposOverLimit); !ok || reason != connector.CodeLimitReached {
				t.Errorf("gaps = %+v", out.Gaps)
			}
		})
	}
}

func TestSync_TooLarge(t *testing.T) {
	for _, id := range syncProviderIDs {
		t.Run(id, func(t *testing.T) {
			r := syncNewRig(t, id)
			r.add("acme", fakeRepo{Name: "huge", Files: syncAgentFiles, Size: maxRepoBytes + 4096})
			r.add("acme", fakeRepo{Name: "small", Files: syncAgentFiles})
			rec := &syncRecorder{}
			out, err := r.sync(rec.scan(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := rec.names(); len(got) != 1 || !strings.HasSuffix(got[0], "/small") {
				t.Errorf("scanned %v", got)
			}
			if reason, ok := syncGap(out, GapReposTooLarge); !ok || reason != connector.CodeLimitReached {
				t.Errorf("gaps = %+v", out.Gaps)
			}
			for _, req := range r.git.requests() {
				if strings.Contains(req.Path, "/huge") {
					t.Errorf("the large repo was cloned: %s", req.Path)
				}
			}
		})
	}
}

func TestSync_GitMissing(t *testing.T) {
	var hits atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	})
	c := GitHub(func(context.Context, Target) (*Found, error) { return &Found{}, nil })
	c.git = gitCloner{git: "no-such-git-program-for-tests"}
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": githubToken()}, nil, routedClient(t, h))
	_, err := c.Sync(context.Background(), in)
	p := connector.ProblemOf(err)
	if err == nil || p == nil || p.Code != connector.CodeProviderError || !strings.Contains(p.Message, "git is not installed") {
		t.Fatalf("error = %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("%d requests were sent", hits.Load())
	}
}

func TestSync_OldGitFailsEarly(t *testing.T) {
	var hits atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	})
	c := GitHub(func(context.Context, Target) (*Found, error) { return &Found{}, nil })
	c.git = *versionCloner("git version 2.25.1\n", nil, nil)
	in := passInput(t, map[string]string{"orgs": "acme"}, map[string]string{"token": githubToken()}, nil, routedClient(t, h))
	_, err := c.Sync(context.Background(), in)
	p := connector.ProblemOf(err)
	if err == nil || p == nil || p.Code != connector.CodeProviderError || !strings.Contains(p.Message, "2.32") {
		t.Fatalf("error = %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("%d requests were sent", hits.Load())
	}
}

func TestSync_GitHubSizeZeroRepoIsScanned(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.add("acme", fakeRepo{Name: "fresh", SizeZero: true, Files: syncAgentFiles})
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.names(); !slices.Equal(got, []string{"github.com/acme/fresh"}) {
		t.Fatalf("scanned %v", got)
	}
	if reason, ok := syncGap(out, GapReposNotScanned); ok {
		t.Errorf("gap %s: %s", GapReposNotScanned, reason)
	}
	r.requireWorkEmpty()
}

func TestSync_GitHubEmptyRepoIsNotCloned(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.add("acme", fakeRepo{Name: "blank", Empty: true})
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.names()) != 0 || len(r.git.requests()) != 0 {
		t.Fatalf("scanned %v, git requests %d", rec.names(), len(r.git.requests()))
	}
	for _, name := range []string{GapReposNotScanned, GapReposNotListed} {
		if reason, ok := syncGap(out, name); ok {
			t.Errorf("gap %s: %s", name, reason)
		}
	}
	r.requireWorkEmpty()
}

func TestSync_BitbucketEmptyRepoIsNotCloned(t *testing.T) {
	r := syncNewRig(t, BitbucketID)
	r.add("acme", fakeRepo{Name: "blank", Empty: true})
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.names()) != 0 || len(r.git.requests()) != 0 {
		t.Fatalf("scanned %v, git requests %d", rec.names(), len(r.git.requests()))
	}
	for _, name := range []string{GapReposNotScanned, GapReposNotListed} {
		if reason, ok := syncGap(out, name); ok {
			t.Errorf("gap %s: %s", name, reason)
		}
	}
	r.requireWorkEmpty()
}

// A size of 0 alone does not drop a repo: its tree is not a 404, so it is read
// and scanned.
func TestSync_BitbucketSizeZeroRepoIsScanned(t *testing.T) {
	r := syncNewRig(t, BitbucketID)
	r.add("acme", fakeRepo{Name: "fresh", SizeZero: true, Files: syncAgentFiles})
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.names(); !slices.Equal(got, []string{"bitbucket.org/acme/fresh"}) {
		t.Fatalf("scanned %v", got)
	}
	if reason, ok := syncGap(out, GapReposNotScanned); ok {
		t.Errorf("gap %s: %s", GapReposNotScanned, reason)
	}
	r.requireWorkEmpty()
}

func TestSync_RefusedCredentialFailsThePass(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.k.cred = map[string]string{"token": "gh" + "p_" + strings.Repeat("Q7w8", 9)}
	r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), nil)
	if err == nil || out != nil {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
	if p := connector.ProblemOf(err); p == nil || p.Code != connector.CodeCredentialRefused {
		t.Errorf("problem = %v", p)
	}
	if len(rec.names()) != 0 || len(r.git.requests()) != 0 {
		t.Error("something was scanned")
	}
}

// syncRefuse answers 401 to the requests that refused picks, by their path, and
// keeps the paths that were asked.
func syncRefuse(r *syncRig, refused func(string) bool) *[]string {
	var asked []string
	h := r.k.handler
	r.k.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		asked = append(asked, req.URL.Path)
		if refused(req.URL.Path) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, req)
	})
	return &asked
}

// A token for one Azure DevOps organization is refused by the others: those are
// a gap, and the rest are read.
func TestSync_ARefusedOrganizationDoesNotEndThePass(t *testing.T) {
	r := syncNewRig(t, AzureDevOpsID)
	r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
	syncRefuse(r, func(p string) bool { return strings.HasPrefix(p, "/shut/") || strings.HasPrefix(p, "/closed/") })
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), map[string]string{"orgs": "shut,acme,closed"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{r.k.name("acme", fakeRepo{Name: "bot"})}; !slices.Equal(rec.names(), want) {
		t.Errorf("scanned = %v, want %v", rec.names(), want)
	}
	if reason, ok := syncGap(out, GapReposNotListed); !ok || reason != connector.CodeCredentialRefused {
		t.Errorf("gaps = %+v", out.Gaps)
	}
}

// A refusal while a repo is read ends the work on its organization only.
func TestSync_ARefusedRepoEndsItsOrganizationOnly(t *testing.T) {
	r := syncNewRig(t, AzureDevOpsID)
	for _, org := range []string{"shut", "acme"} {
		r.add(org, fakeRepo{Name: "bot", Files: syncAgentFiles})
		r.add(org, fakeRepo{Name: "tool", Files: syncAgentFiles})
	}
	asked := syncRefuse(r, func(p string) bool { return strings.HasPrefix(p, "/shut/") && strings.HasSuffix(p, "/items") })
	rec := &syncRecorder{}
	out, err := r.sync(rec.scan(), map[string]string{"orgs": "shut,acme"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.names()) != 2 || !strings.Contains(rec.names()[0], "/acme/") {
		t.Errorf("scanned = %v, want the two repos of acme", rec.names())
	}
	refused := 0
	for _, p := range *asked {
		if strings.HasPrefix(p, "/shut/") && strings.HasSuffix(p, "/items") {
			refused++
		}
	}
	if refused != 1 {
		t.Errorf("repo reads of the refused organization = %d, want 1", refused)
	}
	if reason, ok := syncGap(out, GapReposNotScanned); !ok || reason != connector.CodeCredentialRefused {
		t.Errorf("gaps = %+v", out.Gaps)
	}
}

func TestSync_EveryOrganizationRefusedFailsThePass(t *testing.T) {
	r := syncNewRig(t, AzureDevOpsID)
	asked := syncRefuse(r, func(string) bool { return true })
	out, err := r.sync((&syncRecorder{}).scan(), map[string]string{"orgs": "shut,closed"})
	if p := connector.ProblemOf(err); out != nil || err == nil || p == nil || p.Code != connector.CodeCredentialRefused {
		t.Fatalf("out = %+v, err = %v", out, err)
	}
	if len(*asked) != 2 {
		t.Errorf("requests = %v, want each organization asked once", *asked)
	}
}

// Elsewhere one login is good for every organization or for none, so a refusal
// ends the pass.
func TestSync_ARefusedOrganizationEndsThePassElsewhere(t *testing.T) {
	for _, id := range []string{GitHubID, GitLabID, BitbucketID} {
		t.Run(id, func(t *testing.T) {
			r := syncNewRig(t, id)
			asked := syncRefuse(r, func(string) bool { return true })
			_, err := r.sync((&syncRecorder{}).scan(), map[string]string{"orgs": "shut,closed"})
			if p := connector.ProblemOf(err); err == nil || p == nil || p.Code != connector.CodeCredentialRefused {
				t.Fatalf("err = %v", err)
			}
			for _, p := range *asked {
				if strings.Contains(p, "closed") {
					t.Errorf("asked %s after the refusal", p)
				}
			}
		})
	}
}

func TestSync_NoScanWired(t *testing.T) {
	_, err := GitHub(nil).Sync(context.Background(), connectortest.Input(nil, nil))
	if p := connector.ProblemOf(err); err == nil || p == nil || p.Code != connector.CodeProviderError {
		t.Fatalf("error = %v", err)
	}
}

func TestSync_CountsAgentsInTests(t *testing.T) {
	for _, tt := range []struct {
		inTests int // in each of two repos
		want    []connector.Count
	}{{3, []connector.Count{{What: CountInTests, N: 6}}}, {0, nil}} {
		r := syncNewRig(t, GitHubID)
		r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
		r.add("acme", fakeRepo{Name: "desk", Files: syncAgentFiles})
		out, err := r.sync(func(_ context.Context, tg Target) (*Found, error) {
			return &Found{Observations: []schema.Observation{syncObs(tg)}, InTests: tt.inTests}, nil
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(out.Counts, tt.want) {
			t.Errorf("counts %+v, want %+v", out.Counts, tt.want)
		}
		for _, c := range out.Counts {
			if !connector.ValidCount(c) {
				t.Errorf("a count that cannot be shown: %+v", c)
			}
		}
	}
}

func TestSync_ScanGapsPassThrough(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
	out, err := r.sync(func(_ context.Context, tg Target) (*Found, error) {
		return &Found{Observations: []schema.Observation{syncObs(tg)}, Gaps: []string{"analyzer_not_installed", "Not A Name!"}}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reason, ok := syncGap(out, "analyzer_not_installed"); !ok || reason != connector.CodePartial {
		t.Errorf("gaps = %+v", out.Gaps)
	}
	for _, g := range out.Gaps {
		if !connector.ValidGapName(g.Name) {
			t.Errorf("a bad gap name got through: %q", g.Name)
		}
	}
}

// A pass lists setup_parts_not_read on every run, since the code scan always
// reads only Claude Code's setup parts, and a scan that names it does not make
// the pass partial. A gap that says a read failed still does.
func TestSync_SetupPartsGapIsAStandingLimit(t *testing.T) {
	for _, tt := range []struct {
		name   string
		gaps   []string
		status string
	}{
		{"no scan gap", nil, connector.StatusUsed},
		{"the limit alone", []string{GapSetupPartsNotRead}, connector.StatusUsed},
		{"a workflow file not read", []string{GapWorkflowFilesNotRead}, connector.StatusUsed},
		{"a failed read alone", []string{"analyzer_not_installed"}, connector.StatusPartial},
		{"a failed read beside it", []string{GapSetupPartsNotRead, "analyzer_not_installed"}, connector.StatusPartial},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := syncNewRig(t, GitHubID)
			r.add("acme", fakeRepo{Name: "bot", Files: syncAgentFiles})
			b, err := signatures.Embedded()
			if err != nil {
				t.Fatal(err)
			}
			opts := connectortest.Options()
			opts.Transport = routedTransport(t, r.k.handler)
			rn := &connector.Runner{Client: opts, Signatures: b, Endpoints: r.endpoints(), Timeout: time.Minute}
			res, err := rn.Run(context.Background(), []connector.Job{{
				Connector: r.connector(func(_ context.Context, tg Target) (*Found, error) {
					return &Found{Observations: []schema.Observation{syncObs(tg)}, Gaps: tt.gaps}, nil
				}),
				Settings:   map[string]string{"orgs": "acme"},
				Credential: map[string]string{"token": githubToken()},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if res[0].Status != tt.status || res[0].Problem != nil {
				t.Errorf("status = %s, problem = %v, gaps = %+v, want %s", res[0].Status, res[0].Problem, res[0].Gaps, tt.status)
			}
			listed := false
			for _, g := range res[0].Gaps {
				listed = listed || g.Name == GapSetupPartsNotRead
			}
			if !listed {
				t.Errorf("%s is not listed: %+v", GapSetupPartsNotRead, res[0].Gaps)
			}
		})
	}
}

// syncBuffer is a log sink that is safe to write from many goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestPrivacy_NothingLeaks(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	token := githubToken()
	wrong := "gh" + "p_" + strings.Repeat("Q7w8", 9)
	secretText := "top" + "secret-" + strings.Repeat("k3", 6)
	key, pemText := sesRSAKey(t)
	var keyLines []string
	for _, line := range strings.Split(pemText, "\n") {
		if len(line) >= 16 && !strings.HasPrefix(line, "-----") {
			keyLines = append(keyLines, line)
		}
	}
	f := r.k.github
	f.AppID, f.AppKey = "123", key
	r.add("acme", fakeRepo{Name: "good-bot", Files: syncAgentFiles})
	r.add("acme", fakeRepo{Name: "bad-bot", Files: syncAgentFiles})
	r.add("acme", fakeRepo{Name: "boom-bot", Files: syncAgentFiles})
	r.k.put("acme", fakeRepo{Name: "gone-bot", Files: syncAgentFiles}) // listed, but git has no copy
	f.Holds = map[string]string{permApps: "read", permAlerts: "read"}
	f.Installed = map[string][]string{"acme": {installRecord(claudeApp, "claude", "all", `{"contents": "write"}`, "null"),
		installRecord(434343, "payroll-export", "all", `{}`, "null")}}
	f.Alerts = map[string][]fakeAlert{"acme": {{"good-bot", "open", "openai_api_key", "active"}}}

	scan := func(_ context.Context, tg Target) (*Found, error) {
		switch {
		case strings.HasSuffix(tg.Repo, "bad-bot"):
			return nil, errors.New("scan failed with " + secretText)
		case strings.HasSuffix(tg.Repo, "boom-bot"):
			panic(errors.New("scan broke with " + secretText))
		}
		return &Found{Observations: []schema.Observation{syncObs(tg)}, Gaps: []string{"analyzer_not_installed"}}, nil
	}

	var logs syncBuffer
	var texts []string
	run := func(cred map[string]string, extra map[string]string) {
		r.k.cred = cred
		in := r.input(extra)
		in.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		out, err := r.connector(scan).Sync(context.Background(), in)
		if err != nil {
			texts = append(texts, err.Error(), fmt.Sprint(connector.ProblemOf(err)))
			return
		}
		raw, _ := json.Marshal(out)
		texts = append(texts, string(raw))
	}
	run(map[string]string{"token": token}, nil)
	run(map[string]string{"private_key": pemText}, map[string]string{"app_id": "123"})
	run(map[string]string{"token": wrong}, nil)
	texts = append(texts, logs.String())

	if !strings.Contains(logs.String(), "level=DEBUG") {
		t.Fatal("the test captured no debug lines")
	}
	forbidden := []string{
		token, wrong, secretText, "x-access-token", "Authorization", "Bearer ", "Basic ", "ghs_",
		base64.StdEncoding.EncodeToString([]byte(token)),
		base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token)),
		base64.RawURLEncoding.EncodeToString([]byte(token)),
		"PRIVATE KEY", fakeLeakedSecret, "payroll",
	}
	forbidden = append(forbidden, keyLines...)
	jwt := regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.`)
	for i, text := range texts {
		for _, bad := range forbidden {
			if strings.Contains(text, bad) {
				t.Errorf("text %d holds a secret (%d bytes long)", i, len(bad))
			}
		}
		if jwt.MatchString(text) {
			t.Errorf("text %d holds a JWT", i)
		}
	}
}
