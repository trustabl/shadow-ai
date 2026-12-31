package slack_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/connectors/slack"
	"github.com/trustabl/shadow-ai/connectors/slack/slacktest"
	"github.com/trustabl/shadow-ai/schema"
)

// token is made when the tests run, so no token-shaped string sits in a file.
var token = "xox" + "p-1234567890-demo-owner-token-abcdef"

func wrongToken() string { return "xox" + "p-0000000000-wrong-token-000000" }

type setup struct {
	fake *slacktest.Fake
	in   connector.Input
}

func newSetup(t *testing.T, mutate func(*slacktest.Fake)) *setup {
	t.Helper()
	fake := slacktest.Demo(token, connectortest.Now)
	fake.PageSize = 1
	if mutate != nil {
		mutate(fake)
	}
	return serve(t, fake, fake.Handler())
}

func serve(t *testing.T, fake *slacktest.Fake, h http.Handler) *setup {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{}, map[string]string{"token": token})
	in.Client = connector.NewClient(connectortest.Options())
	in.Endpoints = map[string]string{"slack-api": srv.URL, "slack-audit": srv.URL}
	return &setup{fake: fake, in: in}
}

func sync(t *testing.T, s *setup) *connector.Output {
	t.Helper()
	out, err := slack.New().Sync(context.Background(), s.in)
	if err != nil {
		t.Fatal(err)
	}
	connectortest.Check(t, slack.New().Info(), out)
	return out
}

func gapCodes(out *connector.Output) map[string]string {
	m := map[string]string{}
	for _, g := range out.Gaps {
		m[g.Name] = g.Reason
	}
	return m
}

func byFingerprint(obs []schema.Observation, kind string) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range obs {
		if o.Kind == kind {
			out[o.Fingerprint] = o
		}
	}
	return out
}

func TestInfo(t *testing.T) {
	info := slack.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "slack" || info.Category != connector.CategorySaaS || info.Mode != connector.ModeIncremental || info.Free {
		t.Errorf("info %+v", info)
	}
	if !slices.Equal(info.Roles, []connector.Role{connector.RoleAccess}) {
		t.Errorf("roles %v", info.Roles)
	}
	if !slices.Equal(info.Spec.Permissions, []string{"auditlogs:read", "admin.apps:read"}) {
		t.Errorf("permissions %v", info.Spec.Permissions)
	}
	if info.Tested.Live() {
		t.Error("the connector claims a live run")
	}
	if _, why := connector.CheckSettings(info.Spec, map[string]string{}, map[string]string{"token": token}); why != "" {
		t.Fatal(why)
	}
	if _, why := connector.CheckSettings(info.Spec, map[string]string{}, map[string]string{"token": "xox" + "b-bot-token-0000000"}); why == "" {
		t.Error("a bot token passed")
	}
	if !strings.Contains(strings.Join(info.Spec.Requirements, " "), "Enterprise Grid") {
		t.Error("the requirements do not say Slack audit logs need Enterprise Grid")
	}
}

// Slack has no vendor variable or command line session of its own, and
// TRUSTABL_SLACK_TOKEN belongs to the detect package.
func TestDetect(t *testing.T) {
	for name, env := range map[string]connectortest.FakeEnv{
		"empty":       {},
		"given token": {Vars: map[string]string{"TRUSTABL_SLACK_TOKEN": token}},
	} {
		av, err := slack.New().Detect(context.Background(), env.Env())
		if err != nil || av.Detected || av.Credential != nil || av.From != "" {
			t.Errorf("%s: %+v, %v", name, av, err)
		}
	}
}

// The organization's approved agent apps are the organization's; an install is
// the person's who made it, with every scope it was given, from its first
// install on. Slack fills access only: no principal is made.
func TestSync_ApprovedAppsAndInstalls(t *testing.T) {
	s := newSetup(t, nil)
	out := sync(t, s)
	if len(out.Gaps) != 0 {
		t.Fatalf("gaps %v", out.Gaps)
	}
	// The approved apps and the audit log, plus two approved apps and three entries read.
	if out.Read != 7 {
		t.Fatalf("read %d", out.Read)
	}
	// An approved app, two installs and each install's grant.
	if len(out.Observations) != 5 {
		t.Fatalf("observations %v", out.Observations)
	}
	for _, o := range out.Observations {
		if o.Kind == schema.KindAgent && o.Role != "access" {
			t.Errorf("%s has role %q", o.Fingerprint, o.Role)
		}
		if o.Kind == "principal" {
			t.Errorf("Slack made a principal: %+v", o)
		}
	}
	agents := byFingerprint(out.Observations, schema.KindAgent)
	approved, ok := agents["platform:slack:"+slacktest.DemoClaudeApp]
	if !ok || approved.Person != "" || approved.Confidence != 95 ||
		approved.Evidence["kind"] != "platform_record" || approved.Evidence["environment"] != "approved" {
		t.Fatalf("approved %+v", approved)
	}
	if !slices.Equal(approved.Keys, []string{"oauth-client:slack:" + slacktest.DemoClaudeApp, "platform:slack:" + slacktest.DemoClaudeApp}) {
		t.Errorf("approved keys %v", approved.Keys)
	}
	var installs []schema.Observation
	for _, o := range out.Observations {
		if o.Kind == schema.KindAgent && o.Fingerprint == "oauth:"+slacktest.DemoChatGPTApp+":lee@corp.test" {
			installs = append(installs, o)
		}
	}
	if len(installs) != 2 {
		t.Fatalf("installs %v", installs)
	}
	first, expanded := installs[0], installs[1]
	if first.Evidence["granted_at"] != "2026-01-14T13:30:00Z" ||
		!slices.Equal(first.Evidence["scopes"].([]string), []string{"channels:history", "chat:write", "users:read"}) {
		t.Fatalf("install %+v", first)
	}
	if expanded.ObservedAt != "2026-01-14T23:30:00Z" ||
		!slices.Equal(expanded.Evidence["scopes"].([]string), []string{"files:read"}) {
		t.Fatalf("scopes expanded %+v", expanded)
	}
	grants := byFingerprint(out.Observations, "grant")
	if len(grants) == 0 {
		t.Error("an install made no grant observation")
	}
	for _, g := range out.Observations {
		if g.Kind == "grant" && (g.Role != "access" || g.Attributes["provider"] != "slack" || g.Attributes["person"] != "lee@corp.test") {
			t.Errorf("grant %+v", g)
		}
	}
	// Every listing was read page by page.
	if n := strings.Count(strings.Join(s.fake.Requests(), "\n"), "/logs"); n != 3 {
		t.Errorf("%d audit requests, want 3 pages", n)
	}
}

// Below the Enterprise plan neither API answers: nothing is read, and both gaps
// say the plan is why.
func TestSync_BelowEnterprise(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) { f.Enterprise = false })
	out := sync(t, s)
	if out.Read != 0 || len(out.Observations) != 0 {
		t.Fatalf("read %d, observations %d", out.Read, len(out.Observations))
	}
	want := map[string]string{slack.GapApprovedApps: connector.CodeNotLicensed, slack.GapAuditLogs: connector.CodeNotLicensed}
	if got := gapCodes(out); !mapsEqual(got, want) {
		t.Fatalf("gaps %v", got)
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

func TestSync_WithoutTheAuditScope(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) { f.NoAuditScope = true })
	out := sync(t, s)
	if got := gapCodes(out); !mapsEqual(got, map[string]string{slack.GapAuditLogs: connector.CodeMissingPermission}) {
		t.Fatalf("gaps %v", got)
	}
	if out.Read == 0 || len(out.Observations) != 1 {
		t.Fatalf("read %d, observations %v", out.Read, out.Observations)
	}
}

func TestSync_WrongToken(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Credential["token"] = wrongToken()
	_, err := slack.New().Sync(context.Background(), s.in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeCredentialRefused || strings.Contains(p.Message, "wrong-token") {
		t.Fatalf("problem %+v", p)
	}
}

// An install the app's uninstall followed is not in place, and is left out.
func TestSync_AnUninstallUndoesItsInstalls(t *testing.T) {
	s := newSetup(t, nil)
	s.fake.AddEntry(map[string]any{"id": "e9", "date_create": int(s.in.Now.Add(-time.Hour).Unix()), "action": "app_uninstalled",
		"actor":  map[string]any{"type": "user", "user": map[string]any{"email": "admin@corp.test"}},
		"entity": map[string]any{"type": "app", "app": map[string]any{"id": slacktest.DemoChatGPTApp, "name": "ChatGPT"}}})
	out := sync(t, s)
	for _, o := range out.Observations {
		if strings.Contains(o.Fingerprint, slacktest.DemoChatGPTApp) {
			t.Fatalf("an uninstalled app's install is still there: %+v", o)
		}
	}
}

// A refusal Slack gives one source for its own reasons is that source's gap, and
// the other source is still read.
func TestSync_AnUnknownRefusalIsTheSourcesGap(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) { f.ApprovedError = "internal_error" })
	out := sync(t, s)
	if got := gapCodes(out); !mapsEqual(got, map[string]string{slack.GapApprovedApps: connector.CodeProviderError}) {
		t.Fatalf("gaps %v", got)
	}
	// The audit log's two installs and their grants.
	if len(out.Observations) != 4 {
		t.Fatalf("the audit log's installs are missing: %v", out.Observations)
	}
}

// A refusal that is the plan's or a permission's is told apart by its code.
func TestSync_PlanAndPermissionCodes(t *testing.T) {
	for code, want := range map[string]string{
		"enterprise_is_restricted": connector.CodeNotLicensed,
		"invalid_workspace":        connector.CodeNotLicensed,
		"not_an_admin":             connector.CodeMissingPermission,
		"restricted_action":        connector.CodeMissingPermission,
		"something_new":            connector.CodeProviderError,
	} {
		s := newSetup(t, func(f *slacktest.Fake) { f.ApprovedError = code })
		out := sync(t, s)
		if got := gapCodes(out)[slack.GapApprovedApps]; got != want {
			t.Errorf("%s: gap %q, want %q", code, got, want)
		}
	}
}

// A server error on one source is that source's gap, not the pass's failure.
func TestSync_ServerErrorIsTheSourcesGap(t *testing.T) {
	fake := slacktest.Demo(token, connectortest.Now)
	inner := fake.Handler()
	s := serve(t, fake, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/logs" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	out := sync(t, s)
	if got := gapCodes(out); !mapsEqual(got, map[string]string{slack.GapAuditLogs: connector.CodeProviderError}) {
		t.Fatalf("gaps %v", got)
	}
	if len(out.Observations) != 1 {
		t.Fatalf("observations %v", out.Observations)
	}
}

// A refused token on an HTTP status fails the pass, and nothing of it is kept.
func TestSync_UnauthorizedStatusFailsThePass(t *testing.T) {
	s := serve(t, slacktest.Demo(token, connectortest.Now), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	_, err := slack.New().Sync(context.Background(), s.in)
	if p := connector.ProblemOf(err); p.Code != connector.CodeCredentialRefused {
		t.Fatalf("problem %+v", p)
	}
}

// More pages than a pass reads leaves a backlog gap, and the cursor does not move.
func TestSync_BacklogGap(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) {
		for i := range 60 {
			f.AddEntry(map[string]any{"id": "x" + strconv.Itoa(i), "date_create": int(connectortest.Now.Add(-time.Duration(i+1) * time.Minute).Unix()), "action": "app_installed",
				"actor":  map[string]any{"user": map[string]any{"email": "lee@corp.test"}},
				"entity": map[string]any{"app": map[string]any{"id": "A0DEMOPOLLY", "name": "Polly"}}})
		}
	})
	out := sync(t, s)
	if got := gapCodes(out)[slack.GapBacklog]; got != connector.CodeLimitReached {
		t.Fatalf("gaps %v", gapCodes(out))
	}
	if out.Cursor != "{}" {
		t.Errorf("the cursor moved to %s", out.Cursor)
	}
}

// A pass that finished moves the cursor, and the next pass reads only what is
// after it.
func TestSync_Cursor(t *testing.T) {
	s := newSetup(t, nil)
	first := sync(t, s)
	var c struct {
		AuditOldest int64 `json:"audit_oldest"`
	}
	if err := json.Unmarshal([]byte(first.Cursor), &c); err != nil || c.AuditOldest != connectortest.Now.Add(-time.Hour).Unix() {
		t.Fatalf("cursor %q, %v", first.Cursor, err)
	}
	s.in.Cursor = first.Cursor
	second := sync(t, s)
	if len(second.Observations) != 1 {
		t.Fatalf("a second pass re-read old installs: %v", second.Observations)
	}
	s.in.Cursor = "not json"
	if third := sync(t, s); len(third.Observations) != 5 {
		t.Fatalf("a cursor that does not parse should start over: %d", len(third.Observations))
	}
}

// A scope the schema cannot hold is left out, and the report says so.
func TestSync_ScopesLeftOut(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) {
		f.AddEntry(map[string]any{"id": "e8", "date_create": int(connectortest.Now.Add(-2 * time.Hour).Unix()), "action": "app_scopes_expanded",
			"actor":  map[string]any{"user": map[string]any{"email": "lee@corp.test"}},
			"entity": map[string]any{"app": map[string]any{"id": slacktest.DemoChatGPTApp, "name": "ChatGPT", "scopes": []any{"bad scope\nwith a break"}}}})
	})
	out := sync(t, s)
	if got := gapCodes(out)[connector.GapValuesLeftOut]; got != connector.CodeValuesLeftOut {
		t.Fatalf("gaps %v", gapCodes(out))
	}
}

// An install by a person the schema cannot take is not kept, and the pass says so.
func TestSync_UnattributedInstall(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) {
		f.AddEntry(map[string]any{"id": "e7", "date_create": int(connectortest.Now.Add(-3 * time.Hour).Unix()), "action": "app_installed",
			"actor":  map[string]any{"user": map[string]any{"email": ""}},
			"entity": map[string]any{"app": map[string]any{"id": slacktest.DemoClaudeApp, "name": "Claude"}}})
	})
	if out := sync(t, s); out.Unattributed != 1 || gapCodes(out)[connector.GapRecordsLeftOut] != connector.CodePartial {
		t.Fatalf("unattributed %d, gaps %v", out.Unattributed, out.Gaps)
	}
}

// A healthy organization with nothing in it is read in full: used, no
// observations.
func TestEmptySource(t *testing.T) {
	fake := slacktest.Demo(token, connectortest.Now)
	fake.Empty()
	srv := httptest.NewServer(fake.Handler())
	defer srv.Close()
	r := connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: map[string]string{"slack-api": srv.URL, "slack-audit": srv.URL},
		Now:       func() time.Time { return connectortest.Now },
	}
	res, err := r.Run(context.Background(), []connector.Job{{Connector: slack.New(), Credential: map[string]string{"token": token}}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != connector.StatusUsed || len(res[0].Output.Observations) != 0 || len(res[0].Gaps) != len(slack.New().Info().Gaps) {
		t.Fatalf("%s, %+v", res[0].Status, res[0].Output)
	}
}

func TestRunner(t *testing.T) {
	srv := httptest.NewServer(slacktest.Demo(token, connectortest.Now).Handler())
	defer srv.Close()
	r := connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: map[string]string{"slack-api": srv.URL, "slack-audit": srv.URL},
		Now:       func() time.Time { return connectortest.Now },
	}
	res, err := r.Run(context.Background(), []connector.Job{{Connector: slack.New(), Credential: map[string]string{"token": token}}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != connector.StatusUsed || res[0].Problem != nil {
		t.Fatalf("%s, %v", res[0].Status, res[0].Problem)
	}
	if len(res[0].Output.Observations) == 0 {
		t.Fatal("no observations")
	}
	for _, o := range res[0].Output.Observations {
		if o.Connector != "slack" || o.SchemaVersion != "2" {
			t.Errorf("observation %+v", o)
		}
	}
}

func TestGolden(t *testing.T) {
	cred := map[string]string{"token": token}
	path := filepath.Join("slacktest", "testdata", "golden", "demo.json")
	if goldentest.Updating() {
		set := goldentest.Set{Settings: map[string]string{}, CredentialForm: "user_token", Endpoints: []string{"slack-api", "slack-audit"}}
		goldentest.Record(t, path, slack.New(), slacktest.Demo(token, connectortest.Now).Handler(), set, cred)
		return
	}
	goldentest.Run(t, slack.New(), goldentest.Load(t, slacktest.Golden, "testdata/golden/demo.json"), cred)
}

// Two installs by one person and app in one second differ only in their scopes;
// their order is the same whichever way Slack lists them.
func TestSync_SameSecondInstallsHaveAFixedOrder(t *testing.T) {
	add := func(f *slacktest.Fake, first, second string) {
		when := int(connectortest.Now.Add(-4 * time.Hour).Unix())
		for i, scope := range []string{first, second} {
			f.AddEntry(map[string]any{"id": "tie" + strconv.Itoa(i), "date_create": when, "action": "app_installed",
				"actor":  map[string]any{"user": map[string]any{"email": "pat@corp.test"}},
				"entity": map[string]any{"app": map[string]any{"id": slacktest.DemoClaudeApp, "name": "Claude", "scopes": []any{scope}}}})
		}
	}
	scopesOf := func(first, second string) []string {
		s := newSetup(t, func(f *slacktest.Fake) { add(f, first, second) })
		var got []string
		for _, o := range sync(t, s).Observations {
			if o.Person == "pat@corp.test" {
				got = append(got, strings.Join(o.Evidence["scopes"].([]string), " "))
			}
		}
		return got
	}
	a, b := scopesOf("channels:read", "users:read"), scopesOf("users:read", "channels:read")
	if len(a) != 2 || !slices.Equal(a, b) || a[0] != "channels:read" {
		t.Fatalf("order %v and %v", a, b)
	}
}

// A pass whose context has ended returns the context's error, not gaps.
func TestSync_CancelledContext(t *testing.T) {
	s := newSetup(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := slack.New().Sync(ctx, s.in)
	if err == nil || !errors.Is(err, context.Canceled) || out != nil {
		t.Fatalf("out %v, err %v", out, err)
	}
}

// approvedQueries are the queries of the approved apps' requests.
func approvedQueries(f *slacktest.Fake) []url.Values {
	var out []url.Values
	all := f.Queries()
	for i, r := range f.Requests() {
		if strings.HasSuffix(r, "/admin.apps.approved.list") {
			out = append(out, all[i])
		}
	}
	return out
}

func certifiedClaude(f *slacktest.Fake) {
	f.CertifiedApps = []map[string]any{{"app": map[string]any{"id": slacktest.DemoClaudeApp, "name": "Claude"}}}
}

// Slack lists certified apps only when asked, so the list is read both ways,
// each for the organization and with its own cursor.
func TestSync_CertifiedApps(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) {
		certifiedClaude(f)
		f.ApprovedApps = []map[string]any{{"app": map[string]any{"id": "A0DEMOJIRA", "name": "Jira Cloud"}}, {"app": map[string]any{"id": "A0DEMOPOLLY", "name": "Polly"}}}
	})
	out := sync(t, s)
	if _, ok := byFingerprint(out.Observations, schema.KindAgent)["platform:slack:"+slacktest.DemoClaudeApp]; !ok {
		t.Fatalf("the certified app is missing: %v", out.Observations)
	}
	var got []string
	for _, q := range approvedQueries(s.fake) {
		if q.Get("enterprise_id") != slacktest.DemoEnterprise {
			t.Errorf("enterprise_id %q", q.Get("enterprise_id"))
		}
		got = append(got, q.Get("certified")+"/"+q.Get("cursor"))
	}
	if want := []string{"/", "/1", "true/"}; !slices.Equal(got, want) {
		t.Errorf("requests %v, want %v", got, want)
	}
}

func TestSync_AnAppInBothListingsIsReportedOnce(t *testing.T) {
	s := newSetup(t, certifiedClaude)
	n := 0
	for _, o := range sync(t, s).Observations {
		if o.Fingerprint == "platform:slack:"+slacktest.DemoClaudeApp {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("reported %d times", n)
	}
}

// The page cap counts for both listings together.
func TestSync_ApprovedPageCap(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) {
		certifiedClaude(f)
		f.ApprovedApps = nil
		for i := range 50 {
			f.ApprovedApps = append(f.ApprovedApps, map[string]any{"app": map[string]any{"id": "A0X" + strconv.Itoa(i), "name": "x"}})
		}
	})
	out := sync(t, s)
	if got := gapCodes(out)[slack.GapApprovedApps]; got != connector.CodeLimitReached {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if n := len(approvedQueries(s.fake)); n != 50 {
		t.Fatalf("%d requests", n)
	}
}

// When Slack names no organization, or auth.test fails for another reason than
// the token, the list is read without the id.
func TestSync_WithoutAnEnterpriseID(t *testing.T) {
	for name, mutate := range map[string]func(*slacktest.Fake){
		"none named": func(f *slacktest.Fake) { f.EnterpriseID = "" },
		"refused":    func(f *slacktest.Fake) { f.AuthTestError = "internal_error" },
	} {
		s := newSetup(t, mutate)
		out := sync(t, s)
		if len(out.Gaps) != 0 || len(out.Observations) != 5 {
			t.Fatalf("%s: gaps %v, observations %d", name, out.Gaps, len(out.Observations))
		}
		for _, q := range approvedQueries(s.fake) {
			if q.Has("enterprise_id") {
				t.Errorf("%s: sent %v", name, q)
			}
		}
	}
}

func TestSync_AuthTestRefusesTheToken(t *testing.T) {
	s := newSetup(t, func(f *slacktest.Fake) { f.AuthTestError = "token_revoked" })
	_, err := slack.New().Sync(context.Background(), s.in)
	if p := connector.ProblemOf(err); p.Code != connector.CodeCredentialRefused {
		t.Fatalf("problem %+v", p)
	}
	if n := len(s.fake.Requests()); n != 1 {
		t.Errorf("%d requests after a refused token", n)
	}
}

// An uninstall takes away the installs of its own workspace, and those of every
// workspace when it is the organization's or does not say where it was.
func TestSync_UninstallsByWorkspace(t *testing.T) {
	where := func(kind, id string) map[string]any {
		if kind == "" {
			return nil
		}
		return map[string]any{"location": map[string]any{"type": kind, "id": id}}
	}
	for name, c := range map[string]struct {
		installKind, installID, uninstallKind, uninstallID string
		kept                                               bool
	}{
		"same workspace":              {"workspace", "T1", "workspace", "T1", false},
		"another workspace":           {"workspace", "T1", "workspace", "T2", true},
		"the organization":            {"workspace", "T1", "enterprise", "E1", false},
		"no place on the uninstall":   {"workspace", "T1", "", "", false},
		"no place on the install":     {"", "", "workspace", "T2", false},
		"organization's, one removed": {"enterprise", "E1", "workspace", "T1", true},
		"organization's, all removed": {"enterprise", "E1", "enterprise", "E1", false},
	} {
		s := newSetup(t, func(f *slacktest.Fake) {
			for i, e := range [][3]string{{"app_installed", c.installKind, c.installID}, {"app_uninstalled", c.uninstallKind, c.uninstallID}} {
				f.AddEntry(map[string]any{"id": "u" + strconv.Itoa(i), "date_create": int(connectortest.Now.Add(time.Duration(i-3) * time.Hour).Unix()), "action": e[0],
					"context": where(e[1], e[2]),
					"actor":   map[string]any{"user": map[string]any{"email": "pat@corp.test"}},
					"entity":  map[string]any{"app": map[string]any{"id": slacktest.DemoClaudeApp, "name": "Claude"}}})
			}
		})
		kept := slices.ContainsFunc(sync(t, s).Observations, func(o schema.Observation) bool { return o.Person == "pat@corp.test" })
		if kept != c.kept {
			t.Errorf("%s: kept %v", name, kept)
		}
	}
}

// What is never read stands in every run, and does not make the read partial.
func TestStandingGaps(t *testing.T) {
	info := slack.New().Info()
	if want := []string{slack.GapAIActivity, slack.GapWorkspaceApprovals}; !slices.Equal(info.Gaps, want) {
		t.Fatalf("gaps %v", info.Gaps)
	}
}
