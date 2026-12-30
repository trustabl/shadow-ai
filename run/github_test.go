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
	// Anthropic runs it, so there is nothing to put in a sandbox, whatever it scores.
	if a.Band != risk.BandHigh || a.Action != risk.ActionMoveToConstrain {
		t.Errorf("band %q, next step %q", a.Band, a.Action)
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

// A key leaked in a repo is a risk of the agent in it, also when the repo was
// read from this machine. A repo GitHub does not say it scans is not clean.
func TestDiscover_LeakedKey(t *testing.T) {
	scanned := `[{"full_name": "acme/app", "default_branch": "main", "size": 4, "security_and_analysis": {"secret_scanning": {"status": "enabled"}}}]`
	alert := `[{"number": 7, "state": "open", "secret_type": "anthropic_api_key", "validity": "active", "repository": {"full_name": "Acme/App"}}]`
	for name, tc := range map[string]struct {
		more    map[string]string
		want    []schema.Risk
		checked bool
	}{
		"a leak":            {map[string]string{"/orgs/acme/repos": scanned, "/orgs/acme/secret-scanning/alerts": alert}, []schema.Risk{{Signal: risk.SignalCredentialLeaked, Severity: risk.SeverityCritical, Sources: 1}}, true},
		"none":              {map[string]string{"/orgs/acme/repos": scanned, "/orgs/acme/secret-scanning/alerts": `[]`}, nil, true},
		"none, not scanned": {map[string]string{"/orgs/acme/secret-scanning/alerts": `[]`}, nil, false},
		"no permission":     {map[string]string{"/orgs/acme/repos": scanned}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			res := discoverRepo(t, workflowRepo(t, map[string]string{"claude.yml": writesWorkflow}), withGitHub(t, githubAnswers(tc.more)))
			a := agentOf(t, res.Report, "Claude Code Action (claude)")
			if !slices.Equal(a.Risks, tc.want) || slices.Contains(a.NotChecked, "risks") == tc.checked {
				t.Errorf("risks %+v, not checked %v", a.Risks, a.NotChecked)
			}
			s := entry(t, res.Report, repos.GitHubID)
			if s.Status != "used" || slices.Contains(s.Gaps, repos.GapLeakedKeys) == tc.checked {
				t.Errorf("source %+v", s)
			}
			// No other kind of risk is checked, so the score stays a floor until a
			// leak gives it every point a risk can.
			if got := slices.Contains(a.NotChecked, risk.FactorActiveRisk); got != (len(tc.want) == 0) {
				t.Errorf("not checked %v, factors %v", a.NotChecked, a.Factors)
			}
		})
	}
}
