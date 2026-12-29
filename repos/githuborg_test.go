package repos

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

const (
	callApps   = "GET /orgs/{org}/installations"
	callAlerts = "GET /orgs/{org}/secret-scanning/alerts"
)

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

// orgSync runs one pass over acme, whose one repo holds no agent. It has no app
// and no alert until change says so.
func orgSync(t *testing.T, change func(*fakeGitHub), settings, credential map[string]string) (*fakeGitHub, *connector.Output, string) {
	t.Helper()
	r := syncNewRig(t, GitHubID)
	f := r.k.github
	f.Orgs["acme"] = []fakeRepo{{Name: "plain", Files: map[string]string{"README.md": "x"}, SecretScanning: "enabled"}}
	f.Installed, f.Alerts = map[string][]string{"acme": {}}, map[string][]fakeAlert{"acme": {}}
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
		f.Orgs = map[string][]fakeRepo{"Acme": f.Orgs["acme"]}
		f.Installed = map[string][]string{"Acme": {
			installRecord(claudeApp, "claude", "selected", `{"metadata": "read", "contents": "write", "pull_requests": "write"}`, "null"),
			installRecord(chatGPTApp, "chatgpt-codex-connector", "all", `{"metadata": "read"}`, `"2026-07-01T00:00:00Z"`),
			// An app is known by its id. This one only has a known app's name.
			installRecord(424242, "claude", "all", `{"contents": "write"}`, "null"),
			installRecord(434343, "payroll-export", "all", `{"contents": "read"}`, "null"),
		}}
		f.Alerts["Acme"] = []fakeAlert{}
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
	if len(out.Gaps) != 0 {
		t.Errorf("gaps %v", out.Gaps)
	}
	// 1 repo and its list, 4 apps and theirs, and the empty list of alerts. The
	// apps that are not known count too.
	if out.Read != 8 {
		t.Errorf("read %d, want 8", out.Read)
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
		"no permission": {func(f *fakeGitHub) { f.Installed = nil }, nil, connector.CodeMissingPermission, 0, 1},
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
			if len(out.Observations) != 3*tc.apps {
				t.Errorf("%d observations", len(out.Observations))
			}
			if _, ok := syncGap(out, GapLeakedKeys); ok != (tc.settings != nil) {
				t.Errorf("gaps %v", out.Gaps)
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

// An App sends only the requests its installation may send, and each one it may
// not send is a gap.
func TestGitHubOrg_ThroughAnApp(t *testing.T) {
	key, pemText := sesRSAKey(t)
	for _, holds := range []map[string]string{nil, {permApps: "read"}, {permAlerts: "write"}} {
		f, out, _ := orgSync(t, func(f *fakeGitHub) { f.AppID, f.AppKey, f.Holds = "123", key, holds },
			map[string]string{"app_id": "123"}, map[string]string{"private_key": pemText})
		for perm, read := range map[string]struct{ call, gap string }{
			permApps: {callApps, GapInstalledApps}, permAlerts: {callAlerts, GapLeakedKeys},
		} {
			calls, reason := 0, connector.CodeMissingPermission
			if holds[perm] != "" {
				calls, reason = 1, ""
			}
			if n := githubCount(f, read.call); n != calls {
				t.Errorf("holding %v: %d calls of %s, want %d", holds, n, read.call, calls)
			}
			if got, _ := syncGap(out, read.gap); got != reason {
				t.Errorf("holding %v: %s has reason %q, want %q", holds, read.gap, got, reason)
			}
		}
	}
}

// An organization the pass never got to is not one without AI apps.
func TestGitHubOrg_PassEndsBeforeAnOrganization(t *testing.T) {
	r := syncNewRig(t, GitHubID)
	r.k.github.Installed = map[string][]string{"acme": {}, "globex": {}}
	r.k.github.Alerts = map[string][]fakeAlert{"acme": {}, "globex": {}}
	r.add("acme", fakeRepo{Name: "one-bot", Files: syncAgentFiles, SecretScanning: "enabled"})
	r.add("acme", fakeRepo{Name: "two-bot", Files: syncAgentFiles, SecretScanning: "enabled"})
	r.add("globex", fakeRepo{Name: "plain", SecretScanning: "enabled"})
	for limit, want := range map[string]bool{"1": true, "5": false} {
		out, err := r.sync((&syncRecorder{}).scan(), map[string]string{"orgs": "acme,globex", MaxReposSetting: limit})
		if err != nil {
			t.Fatal(err)
		}
		_, apps := syncGap(out, GapInstalledApps)
		_, keys := syncGap(out, GapLeakedKeys)
		if apps != want || keys != want {
			t.Errorf("limit %s: gaps %v", limit, out.Gaps)
		}
	}
}

// alertOrg is an organization with a repo for each thing GitHub can say of one.
func alertOrg(f *fakeGitHub) {
	f.PageSize = 2
	f.Orgs["acme"] = nil
	for name, status := range map[string]string{
		"Works": "enabled", "dead": "enabled", "clean": "enabled", "off": "disabled", "hidden": "", "untold": "",
	} {
		f.Orgs["acme"] = append(f.Orgs["acme"], fakeRepo{Name: name, SecretScanning: status})
	}
	f.Alerts["acme"] = []fakeAlert{
		{"Works", "open", "anthropic_api_key", "unknown"},
		{"Works", "open", "openai_api_key", "active"},
		{"Works", "open", "groq_api_key", "inactive"},
		{"dead", "open", "openai_api_key", "inactive"},
		{"clean", "resolved", "openai_api_key", "active"},
		{"clean", "open", "slack_api_token", "active"},
		{"untold", "open", "mistral_ai_api_key", ""},
	}
}

func TestGitHubOrg_LeakedKeys(t *testing.T) {
	f, out, logs := orgSync(t, alertOrg, nil, nil)
	want := map[string]string{
		"github.com/acme/works":  "critical", // the worst of three
		"github.com/acme/dead":   "low",
		"github.com/acme/clean":  "",     // one is dealt with, and one is not an AI provider's
		"github.com/acme/untold": "high", // a leak is a leak, scanned or not
	}
	if !maps.Equal(out.LeakedKeys, want) {
		t.Errorf("leaked keys %v, want %v", out.LeakedKeys, want)
	}
	// Two repos are not known to be scanned, so not every repo was checked.
	if reason, _ := syncGap(out, GapLeakedKeys); reason != connector.CodeNotVisible || len(out.Gaps) != 1 {
		t.Errorf("gaps %v", out.Gaps)
	}

	b, err := signatures.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, k := range b.SecretTypes {
		types = append(types, k.Type)
	}
	calls := 0
	for _, s := range f.Seen() {
		if s.Call != callAlerts {
			continue
		}
		calls++
		if s.Query.Get("hide_secret") != "true" {
			t.Errorf("request %d does not ask GitHub to leave the secret out: %v", calls, s.Query)
		}
		if s.Query.Get("state") != "open" || s.Query.Get("per_page") != "100" || s.Query.Get("secret_type") != strings.Join(types, ",") {
			t.Errorf("request %d: %v", calls, s.Query)
		}
	}
	if calls != 4 {
		t.Errorf("%d requests, want 4 pages", calls)
	}
	raw, _ := json.Marshal(out)
	for _, hidden := range []string{fakeLeakedSecret, "security/secret-scanning", "payroll"} {
		if strings.Contains(string(raw)+logs, hidden) {
			t.Errorf("the output or the log holds %q", hidden)
		}
	}
}

// Should GitHub send a secret all the same, there is nowhere to put it.
func TestGitHubOrg_AlertHasNoFieldForTheSecret(t *testing.T) {
	var names []string
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for i := range typ.NumField() {
			f := typ.Field(i)
			names = append(names, f.Tag.Get("json"))
			switch f.Type.Kind() {
			case reflect.String:
			case reflect.Struct:
				walk(f.Type)
			default:
				t.Errorf("%s is a %s, which could hold anything", f.Name, f.Type)
			}
		}
	}
	walk(reflect.TypeFor[githubAlert]())
	if want := []string{"state", "secret_type", "validity", "repository", "full_name"}; !slices.Equal(names, want) {
		t.Errorf("an alert keeps %v, want only %v", names, want)
	}
}

// A list that was not read in full shows no repo clean. A leak read before it
// broke off is still one.
func TestGitHubOrg_LeakedKeysNotRead(t *testing.T) {
	old := maxListPages
	maxListPages = 3
	t.Cleanup(func() { maxListPages = old })
	refuse := func(status int) func(*fakeGitHub) {
		return func(f *fakeGitHub) { f.Refuse = map[string]int{callAlerts: status} }
	}
	for name, tc := range map[string]struct {
		change func(*fakeGitHub)
		reason string
		want   map[string]string
	}{
		"no permission":  {refuse(http.StatusForbidden), connector.CodeMissingPermission, map[string]string{}},
		"hidden from it": {refuse(http.StatusNotFound), connector.CodeMissingPermission, map[string]string{}},
		"a refusal":      {refuse(http.StatusUnprocessableEntity), connector.CodeProviderError, map[string]string{}},
		"more pages than one pass reads": {func(f *fakeGitHub) {
			alertOrg(f)
			f.PageSize = 1
			f.Orgs["acme"] = f.Orgs["acme"][:2]
		}, connector.CodeProviderError, map[string]string{"github.com/acme/works": "critical"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, out, _ := orgSync(t, tc.change, nil, nil)
			if reason, _ := syncGap(out, GapLeakedKeys); reason != tc.reason || len(out.Gaps) != 1 {
				t.Errorf("gaps %v, want %s", out.Gaps, tc.reason)
			}
			if !maps.Equal(out.LeakedKeys, tc.want) {
				t.Errorf("leaked keys %v, want %v", out.LeakedKeys, tc.want)
			}
		})
	}
}

// With no list of key types GitHub would send every alert, so nothing is asked.
func TestGitHubOrg_NoKeyTypes(t *testing.T) {
	f, _, h := githubSetup(t)
	in := passInput(t, nil, nil, nil, nil)
	bundle := *in.Signatures
	bundle.SecretTypes = nil
	in.Signatures = &bundle
	var out connector.Output
	h.(orgReader).readOrg(context.Background(), "acme", listing{}, in, &out)
	if _, ok := syncGap(&out, GapLeakedKeys); !ok || githubCount(f, callAlerts) != 0 {
		t.Errorf("gaps %v, calls %v", out.Gaps, f.Calls())
	}
}
