package repos

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
)

const callApps = "GET /orgs/{org}/installations"

// Ids of real AI apps, as the detection data lists them.
const claudeApp, chatGPTApp = 1236702, 1144995

// installRecord is one installed app as GitHub documents it.
func installRecord(appID int, slug, repos, permissions, suspended string) string {
	return fmt.Sprintf(`{"id": 7%d, "account": {"login": "acme", "id": 1, "type": "Organization"},
		"repository_selection": %q, "access_tokens_url": "https://api.github.com/app/installations/7/access_tokens",
		"html_url": "https://github.com/organizations/acme/settings/installations/7", "app_id": %d, "app_slug": %q,
		"client_id": "Iv1.0000000000000000", "target_id": 1, "target_type": "Organization", "permissions": %s,
		"events": ["issue_comment"], "created_at": "2026-01-04T03:02:01.000-07:00", "updated_at": "2026-01-05T03:02:01.000Z",
		"single_file_name": null, "suspended_by": null, "suspended_at": %s}`, appID, repos, appID, slug, permissions, suspended)
}

// orgSync runs one pass over acme with no repo that holds an agent.
func orgSync(t *testing.T, change func(*fakeGitHub), settings, credential map[string]string) (*fakeGitHub, *connector.Output, string) {
	t.Helper()
	r := syncNewRig(t, GitHubID)
	f := r.k.github
	f.Orgs["acme"] = []fakeRepo{{Name: "plain", Files: map[string]string{"README.md": "x"}}}
	change(f)
	if credential != nil {
		r.k.cred = credential
	}
	in := r.input(settings)
	var logs syncBuffer
	in.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := r.connector((&syncRecorder{}).scan())
	out, err := c.Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, c.Info(), out)
	return f, out, logs.String()
}

func TestGitHubOrg_InstalledApps(t *testing.T) {
	_, out, logs := orgSync(t, func(f *fakeGitHub) {
		f.Orgs["Acme"], f.Orgs["acme"] = f.Orgs["acme"], nil
		f.Installed = map[string][]string{"Acme": {
			installRecord(claudeApp, "claude", "selected", `{"metadata": "read", "contents": "write", "pull_requests": "write"}`, "null"),
			installRecord(chatGPTApp, "chatgpt-codex-connector", "all", `{"metadata": "read"}`, `"2026-07-01T00:00:00Z"`),
			// An app is known by its id. This one only has a known app's name.
			installRecord(424242, "claude", "all", `{"contents": "write"}`, "null"),
			installRecord(434343, "payroll-export", "all", `{"contents": "read"}`, "null"),
		}}
	}, map[string]string{"orgs": "Acme"}, nil)

	want := []schema.Observation{
		{Kind: "agent", Role: "found", Source: "saas:github", Layer: 4, AgentType: "personal_agent",
			Name: "Claude (installed on acme)", Fingerprint: "platform:github:acme/1236702", Confidence: 95,
			Evidence: schema.Evidence{"kind": "oauth_grant", "provider": "github", "client_id": "1236702", "granted_at": "2026-01-04T10:02:01Z",
				"scopes": []string{"contents:write", "metadata:read", "pull_requests:write"}},
			Keys: []string{"oauth-client:github:1236702", "platform:github:acme/1236702"}},
		{Kind: "grant", Role: "access", Source: "saas:github", Confidence: 95,
			Evidence: schema.Evidence{"kind": "oauth_grant", "provider": "github", "client_id": "1236702", "granted_at": "2026-01-04T10:02:01Z",
				"scopes": []string{"contents:write", "metadata:read", "pull_requests:write"}},
			Attributes: schema.Attributes{"provider": "github", "client_id": "1236702", "admin_consent": true, "app": "Claude",
				"granted_at": "2026-01-04T10:02:01Z", "scopes": []string{"contents:write", "metadata:read", "pull_requests:write"}},
			Keys: []string{"oauth-client:github:1236702", "platform:github:acme/1236702"}},
		{Kind: "agent", Role: "found", Source: "saas:github", Layer: 4, AgentType: "personal_agent",
			Name: "Claude (installed on acme)", Fingerprint: "platform:github:acme/1236702", Confidence: 95,
			Evidence: schema.Evidence{"kind": "platform_record", "platform": "github", "agent_id": "1236702", "environment": "acme",
				"status": "active", "connectors": []string{"repos:selected"}},
			Keys: []string{"oauth-client:github:1236702", "platform:github:acme/1236702"}},
	}
	if len(out.Observations) != 6 {
		t.Fatalf("%d observations, want 3 for each of 2 apps", len(out.Observations))
	}
	now := connectortest.Now.UTC().Format("2006-01-02T15:04:05Z")
	for i, w := range want {
		w.ObservedAt = now
		got, _ := json.Marshal(out.Observations[i])
		exp, _ := json.Marshal(w)
		if string(got) != string(exp) {
			t.Errorf("observation %d\n got %s\nwant %s", i, got, exp)
		}
	}
	if ev := out.Observations[5].Evidence; ev["status"] != "suspended" || !slices.Equal(ev["connectors"].([]string), []string{"repos:all"}) {
		t.Errorf("the suspended app: %v", ev)
	}
	if !slices.Equal(out.OwnerNotRead, []string{"platform:github:acme/1236702", "platform:github:acme/1144995"}) {
		t.Errorf("owner not read: %v", out.OwnerNotRead)
	}
	if reason, ok := syncGap(out, GapInstalledApps); ok {
		t.Errorf("a full list is a gap: %s", reason)
	}
	// 1 repo and its list, 4 apps and theirs: the ones not known count too.
	if out.Read != 7 {
		t.Errorf("read %d, want 7", out.Read)
	}
	raw, _ := json.Marshal(out)
	for _, hidden := range []string{"payroll", "424242", "434343", "Iv1.", "issue_comment"} {
		if strings.Contains(string(raw)+logs, hidden) {
			t.Errorf("the output or the log holds %q", hidden)
		}
	}
}

// Whatever stops the list, the apps read before it stay and the gap says why.
// The repos are read as before.
func TestGitHubOrg_InstalledAppsNotRead(t *testing.T) {
	old := maxListPages
	maxListPages = 3
	t.Cleanup(func() { maxListPages = old })
	app := installRecord(claudeApp, "claude", "all", `{"contents": "write"}`, "null")
	for name, tc := range map[string]struct {
		change   func(*fakeGitHub)
		settings map[string]string
		reason   string
		apps     int
		calls    int
	}{
		"no permission": {func(f *fakeGitHub) {}, nil, connector.CodeMissingPermission, 0, 1},
		"hidden from it": {func(f *fakeGitHub) { f.Refuse = map[string]int{callApps: http.StatusNotFound} }, nil,
			connector.CodeMissingPermission, 0, 1},
		"a refusal": {func(f *fakeGitHub) { f.Refuse = map[string]int{callApps: http.StatusUnprocessableEntity} }, nil,
			connector.CodeProviderError, 0, 1},
		"more pages than one pass reads": {func(f *fakeGitHub) {
			f.PageSize, f.Installed = 1, map[string][]string{"acme": {app, app, app, app}}
		}, nil, connector.CodeProviderError, 3, 3},
		"an Enterprise Server": {func(f *fakeGitHub) { f.Installed = map[string][]string{"acme": {app}} },
			map[string]string{"url": "https://git.corp.test"}, connector.CodeNotVisible, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f, out, _ := orgSync(t, tc.change, tc.settings, nil)
			if reason, _ := syncGap(out, GapInstalledApps); reason != tc.reason {
				t.Errorf("reason %q, want %q", reason, tc.reason)
			}
			if len(out.Gaps) != 1 || len(out.Observations) != 3*tc.apps {
				t.Errorf("gaps %v, %d observations", out.Gaps, len(out.Observations))
			}
			if n := githubCount(f, callApps); n != tc.calls {
				t.Errorf("%d calls, want %d", n, tc.calls)
			}
			if githubCount(f, "GET /repos/{owner}/{repo}/git/trees/{ref}") != 1 {
				t.Error("the repo was not read")
			}
		})
	}
}

// An App that does not hold the permission sends no request, and the gap says
// the apps were not checked.
func TestGitHubOrg_InstalledAppsThroughAnApp(t *testing.T) {
	key, pemText := sesRSAKey(t)
	for name, tc := range map[string]struct {
		holds map[string]string
		calls int
		gap   bool
	}{
		"not held": {nil, 0, true},
		"held":     {map[string]string{permApps: "read"}, 1, false},
	} {
		f, out, _ := orgSync(t, func(f *fakeGitHub) {
			f.AppID, f.AppKey, f.Holds = "123", key, tc.holds
			f.Installed = map[string][]string{"acme": {installRecord(claudeApp, "claude", "all", `{}`, "null")}}
		}, map[string]string{"app_id": "123"}, map[string]string{"private_key": pemText})
		if n := githubCount(f, callApps); n != tc.calls {
			t.Errorf("%s: %d calls, want %d", name, n, tc.calls)
		}
		if reason, ok := syncGap(out, GapInstalledApps); ok != tc.gap || ok && reason != connector.CodeMissingPermission {
			t.Errorf("%s: gap %v, reason %q", name, ok, reason)
		}
	}
}

// An organization the pass never got to is not one without AI apps.
func TestGitHubOrg_PassEndsBeforeAnOrganization(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.k.github.Installed = map[string][]string{"acme": {}, "globex": {}}
	r.add("acme", fakeRepo{Name: "one-bot", Files: syncAgentFiles})
	r.add("acme", fakeRepo{Name: "two-bot", Files: syncAgentFiles})
	r.add("globex", fakeRepo{Name: "plain"})
	for limit, want := range map[string]bool{"1": true, "5": false} {
		out, err := r.sync((&syncRecorder{}).scan(), map[string]string{"orgs": "acme,globex", MaxReposSetting: limit})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := syncGap(out, GapInstalledApps); ok != want {
			t.Errorf("limit %s: gaps %v", limit, out.Gaps)
		}
	}
}
