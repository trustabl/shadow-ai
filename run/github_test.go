package run

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/repos"
	"github.com/trustabl/shadow-ai/risk"
	"github.com/trustabl/shadow-ai/schema"
)

// githubAnswers is what a stand-in GitHub says about the organization acme, by
// path. Its one repo shows no agent through the API, so nothing is cloned.
func githubAnswers(more map[string]string) map[string]string {
	a := map[string]string{
		"/orgs/acme/repos":               `[{"full_name": "acme/app", "default_branch": "main", "size": 4}]`,
		"/repos/acme/app/git/trees/main": `{"tree": [{"path": "README.md"}], "truncated": false}`,
	}
	maps.Copy(a, more)
	return a
}

// withGitHub adds a pass over acme on a GitHub that gives answers, and 404 for
// any other path.
func withGitHub(t *testing.T, answers map[string]string) func(*Options) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message": "Not Found"}`
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return func(o *Options) {
		c := repos.GitHub(nil)
		o.Catalog = append(o.Catalog, c.Info())
		o.Endpoints = map[string]string{"github-api": srv.URL, "github-git": srv.URL}
		o.Jobs = append(o.Jobs, connector.Job{Connector: c,
			Settings: map[string]string{repos.OrgsSetting: "acme"}, Credential: map[string]string{"token": "t0ken"}})
	}
}

// An AI app installed on the organization is an agent of its own, and what it
// may write is privileged access. Nobody was named as its owner, which is not
// the same as no owner.
func TestDiscover_InstalledApp(t *testing.T) {
	res := discoverRepo(t, workflowRepo(t, map[string]string{"claude.yml": writesWorkflow}), withGitHub(t, githubAnswers(map[string]string{
		"/orgs/acme/installations": `{"total_count": 1, "installations": [{"app_id": 1236702, "app_slug": "claude",
			"repository_selection": "all", "permissions": {"contents": "write", "metadata": "read"}, "created_at": "2026-01-04T03:02:01Z"}]}`,
	})))
	if len(res.Report.Agents) != 2 {
		t.Fatalf("%d agents, want the app and the one in the workflow", len(res.Report.Agents))
	}
	a := agentOf(t, res.Report, "Claude (installed on acme)")
	want := []schema.Touch{{Kind: "oauth_scope", Value: "contents:write"}, {Kind: "oauth_scope", Value: "metadata:read"}}
	if a.AgentType != "personal_agent" || !slices.Equal(a.Touches, want) || points(a, risk.FactorPrivileged) != 20 {
		t.Errorf("agent %+v", a)
	}
	if a.Unowned || !slices.Contains(a.NotChecked, "owner") {
		t.Errorf("unowned %v, not checked %v", a.Unowned, a.NotChecked)
	}
}

// Without the permission the source still counts as read in full, and it says
// what it did not check.
func TestDiscover_InstalledAppsNotChecked(t *testing.T) {
	res := discoverRepo(t, workflowRepo(t, map[string]string{"claude.yml": writesWorkflow}), withGitHub(t, githubAnswers(nil)))
	if s := entry(t, res.Report, repos.GitHubID); s.Status != "used" || !slices.Contains(s.Gaps, repos.GapInstalledApps) {
		t.Errorf("source %+v", s)
	}
}
