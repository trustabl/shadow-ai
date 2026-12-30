package entra_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/entra"
	"github.com/trustabl/shadow-ai/connectors/entra/entratest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/schema"
)

// secret is a plain test word of the right length, not a real client secret.
const secret = "test-client-secret-value"

const danaObject = "b2000000-0000-4000-8000-000000000001"

type setup struct {
	fake *entratest.Fake
	srv  *httptest.Server
	in   connector.Input
}

func endpoints(base string) map[string]string {
	return map[string]string{"entra-login": base, "entra-graph": base + "/v1.0"}
}

func newSetup(t *testing.T, mutate func(*entratest.Fake)) *setup {
	t.Helper()
	fake := entratest.Demo(secret, connectortest.Now)
	fake.PageSize = 2
	if mutate != nil {
		mutate(fake)
	}
	srv := httptest.NewServer(fake.Handler())
	t.Cleanup(srv.Close)
	in := connectortest.Input(
		map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID},
		map[string]string{"client_secret": secret},
	)
	in.Endpoints = endpoints(srv.URL)
	return &setup{fake: fake, srv: srv, in: in}
}

func (s *setup) sync(t *testing.T) *connector.Output {
	t.Helper()
	out, err := entra.New().Sync(context.Background(), s.in)
	if err != nil {
		t.Fatal(connector.ProblemOf(err).Message)
	}
	connectortest.Check(t, entra.New().Info(), out)
	return out
}

func ofKind(obs []schema.Observation, kind string) []schema.Observation {
	var out []schema.Observation
	for _, o := range obs {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}

// agents indexes the agent observations by fingerprint and evidence kind.
func agents(obs []schema.Observation) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range ofKind(obs, schema.KindAgent) {
		out[o.Fingerprint+" "+o.Evidence["kind"].(string)] = o
	}
	return out
}

func counts(obs []schema.Observation) (agent, grant, principal int) {
	return len(ofKind(obs, schema.KindAgent)), len(ofKind(obs, schema.KindGrant)), len(ofKind(obs, schema.KindPrincipal))
}

func gapCodes(out *connector.Output) map[string]string {
	m := map[string]string{}
	for _, g := range out.Gaps {
		m[g.Name] = g.Reason
	}
	return m
}

func runner(base string) *connector.Runner {
	return &connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: endpoints(base),
		Now:       func() time.Time { return connectortest.Now },
	}
}

func TestInfo(t *testing.T) {
	info := entra.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "entra" || info.Category != connector.CategoryIdentity || info.Mode != connector.ModeIncremental || !info.Free {
		t.Errorf("info %+v", info)
	}
	want := []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}
	if !slices.Equal(info.Roles, want) {
		t.Errorf("roles %v", info.Roles)
	}
	if info.Tested.Live() || !slices.Equal(info.Gaps, []string{"entra-non-interactive-sign-ins"}) {
		t.Errorf("tested %+v, gaps %v", info.Tested, info.Gaps)
	}
	if !slices.Equal(info.Spec.Permissions, []string{"Directory.Read.All", "Application.Read.All", "User.Read.All", "AuditLog.Read.All"}) {
		t.Errorf("permissions %v", info.Spec.Permissions)
	}
}

// Grants of known agents become observations: one a person gave is theirs, with
// the scopes of every API it reaches; one an admin gave for everyone is the
// tenant's. Sign-ins add the people who use an agent. Graph Explorer, no agent,
// is left out, and so is a failed sign-in. A throttled read is waited for.
func TestSync_GrantsAndSignIns(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.ThrottleFirst = true })
	out := s.sync(t)
	if out.Read == 0 || len(out.Gaps) != 0 {
		t.Fatalf("read %d, gaps %v", out.Read, out.Gaps)
	}
	if a, g, p := counts(out.Observations); a != 3 || g != 2 || p != 2 {
		t.Fatalf("agents %d, grants %d, principals %d", a, g, p)
	}
	got := agents(out.Observations)
	claude, ok := got["oauth:"+entratest.DemoClaudeAppID+":dana@corp.test oauth_grant"]
	if !ok || claude.Name != "Claude" || claude.Confidence != 95 || claude.Person != "dana@corp.test" || claude.Role != "found" {
		t.Fatalf("claude %+v", claude)
	}
	wantScopes := []string{"00000003-0000-0ff1-ce00-000000000000/AllSites.Read", "Files.Read.All", "Sites.Read.All", "User.Read"}
	if !slices.Equal(claude.Evidence["scopes"].([]string), wantScopes) {
		t.Errorf("claude scopes %v", claude.Evidence["scopes"])
	}
	tenant, ok := got["platform:entra:"+entratest.DemoChatGPTAppID+" oauth_grant"]
	if !ok || tenant.Person != "" || !strings.Contains(tenant.Name, "admin consent") || tenant.Confidence != 85 {
		t.Fatalf("admin consent %+v", tenant)
	}
	// Only that app has an owner nobody looked for.
	if want := []string{tenant.Fingerprint}; !slices.Equal(out.OwnerNotRead, want) {
		t.Errorf("owner not read %v, want %v", out.OwnerNotRead, want)
	}
	signIn, ok := got["oauth:"+entratest.DemoChatGPTAppID+":lee@corp.test log_event"]
	if !ok || signIn.ObservedAt != "2026-01-15T06:30:00Z" || signIn.Person != "lee@corp.test" {
		t.Fatalf("sign-in %+v", signIn)
	}
	if len(got) != 3 {
		t.Errorf("agents %v", got)
	}
}

// A per-person grant carries its own and its client's keys and never the app's
// record key or the person's object id: those belong to the app's own record and
// to the person's principal.
func TestSync_Keys(t *testing.T) {
	out := newSetup(t, nil).sync(t)
	has := func(keys []string, prefix string) bool {
		return slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, prefix) })
	}
	claudeKey := "oauth:" + entratest.DemoClaudeAppID + ":dana@corp.test"
	clientKey := "oauth-client:entra:" + entratest.DemoClaudeAppID
	for _, o := range out.Observations {
		switch {
		case o.Kind == schema.KindAgent || o.Kind == schema.KindGrant:
			if o.Person != "" || o.Attributes["person"] != nil {
				if has(o.Keys, "entra-app:") || has(o.Keys, "entra-object:") {
					t.Errorf("a per-person %s carries %v", o.Kind, o.Keys)
				}
			}
			if o.Fingerprint == claudeKey && !slices.Contains(o.Keys, clientKey) {
				t.Errorf("claude's agent keys %v", o.Keys)
			}
			if strings.HasPrefix(o.Fingerprint, "platform:entra:") && !has(o.Keys, "entra-app:") {
				t.Errorf("the app's own record lacks entra-app: %v", o.Keys)
			}
		case o.Kind == schema.KindPrincipal:
			if o.Role != "identity" || o.Attributes["principal_type"] != "person" || o.Attributes["provider"] != "entra" {
				t.Errorf("principal %+v", o)
			}
			if o.Attributes["address"] == "dana@corp.test" {
				if !slices.Contains(o.Keys, "email:dana@corp.test") || !slices.Contains(o.Keys, "entra-object:"+danaObject) {
					t.Errorf("dana's keys %v", o.Keys)
				}
			}
		}
	}
	if len(ofKind(out.Observations, schema.KindPrincipal)) != 2 {
		t.Error("a person must be one principal, however many grants and sign-ins")
	}
	for _, g := range ofKind(out.Observations, schema.KindGrant) {
		if g.Role != "access" || g.Attributes["provider"] != "entra" {
			t.Errorf("grant %+v", g)
		}
		if g.Attributes["person"] == nil && g.Attributes["admin_consent"] != true {
			t.Errorf("an admin consent says so: %v", g.Attributes)
		}
	}
}

// The next pass reads sign-ins from where this one stopped, and a sign-in that
// reaches the log late, behind a newer one, is still found.
func TestSync_Cursor(t *testing.T) {
	s := newSetup(t, nil)
	s.fake.AddSignIn(map[string]any{"id": "s-new", "createdDateTime": connectortest.Now.Add(-10 * time.Minute).Format(time.RFC3339), "userPrincipalName": "lee@corp.test",
		"appId": entratest.DemoChatGPTAppID, "appDisplayName": "ChatGPT", "status": map[string]any{"errorCode": 0}})
	out := s.sync(t)
	if out.Cursor != `{"sign_ins_since":"2026-01-15T07:30:00Z"}` {
		t.Fatalf("cursor %q", out.Cursor)
	}
	// One made thirty minutes ago arrives only now, behind the newest one read.
	s.fake.AddSignIn(map[string]any{"id": "s-late", "createdDateTime": connectortest.Now.Add(-30 * time.Minute).Format(time.RFC3339), "userPrincipalName": "kim@corp.test",
		"appId": entratest.DemoChatGPTAppID, "appDisplayName": "ChatGPT", "status": map[string]any{"errorCode": 0}})
	s.in.Cursor = out.Cursor
	again := s.sync(t)
	if _, ok := agents(again.Observations)["oauth:"+entratest.DemoChatGPTAppID+":kim@corp.test log_event"]; !ok {
		t.Fatalf("the late sign-in was missed: %v", again.Observations)
	}
	// A cursor that does not parse starts over.
	s.in.Cursor = "not json"
	if over := s.sync(t); len(agents(over.Observations)) != 3+1 {
		t.Errorf("starting over found %d agents", len(agents(over.Observations)))
	}
}

// A pass with no cursor reads the newest sign-ins first. When it stops at its
// page budget, what it leaves out is the oldest, so the newest sign-in is read.
func TestSync_ReadsTheNewestSignInsFirst(t *testing.T) {
	signIn := func(id, person string, ago time.Duration) map[string]any {
		return map[string]any{"id": id, "createdDateTime": connectortest.Now.Add(-ago).Format(time.RFC3339), "userPrincipalName": person,
			"appId": entratest.DemoChatGPTAppID, "appDisplayName": "ChatGPT", "status": map[string]any{"errorCode": 0}}
	}
	s := newSetup(t, func(f *entratest.Fake) {
		f.PageSize = 1
		f.SignIns = nil
		for i := range 50 {
			f.SignIns = append(f.SignIns, signIn(fmt.Sprintf("s-old-%d", i), "lee@corp.test", 2*24*time.Hour+time.Duration(i)*time.Hour))
		}
		f.SignIns = append(f.SignIns, signIn("s-newest", "kim@corp.test", time.Hour))
	})
	out := s.sync(t)
	if _, ok := agents(out.Observations)["oauth:"+entratest.DemoChatGPTAppID+":kim@corp.test log_event"]; !ok {
		t.Errorf("the newest sign-in was not read: %v", agents(out.Observations))
	}
	if g := gapCodes(out); g[entra.GapSignInsBacklog] != connector.CodeLimitReached {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// A tenant without Entra ID P1 or P2 has no sign-in logs to read: grants are
// still read, and the gap says the licence is why, rather than reading as no
// sign-ins.
func TestSync_WithoutPremium(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.NoPremium = true })
	out := s.sync(t)
	if got := gapCodes(out); len(got) != 1 || got[entra.GapSignInsLicence] != connector.CodeNotLicensed {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if a, g, p := counts(out.Observations); a != 2 || g != 2 || p != 1 {
		t.Fatalf("agents %d, grants %d, principals %d", a, g, p)
	}
	if out.Cursor != s.in.Cursor {
		t.Error("the sign-in cursor moved though nothing was read")
	}
}

// Each refusal is its own gap, with the code of its cause, and what the others
// allow is still read.
func TestSync_Refusals(t *testing.T) {
	for name, c := range map[string]struct {
		deny, refuse string
		gap, code    string
		agents       int
	}{
		"grants denied":   {"grants", "", entra.GapGrants, connector.CodeMissingPermission, 1},
		"apps denied":     {"apps", "", entra.GapApps, connector.CodeMissingPermission, 1},
		"users denied":    {"users", "", entra.GapUsers, connector.CodeMissingPermission, 2},
		"sign-ins denied": {"signins", "", entra.GapSignIns, connector.CodeMissingPermission, 2},
		"grants 401":      {"", "grants", entra.GapGrants, connector.CodeCredentialRefused, 1},
		"apps 401":        {"", "apps", entra.GapApps, connector.CodeCredentialRefused, 1},
		"users 401":       {"", "users", entra.GapUsers, connector.CodeCredentialRefused, 2},
		"sign-ins 401":    {"", "signins", entra.GapSignIns, connector.CodeCredentialRefused, 2},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t, func(f *entratest.Fake) {
				if c.deny != "" {
					f.Deny = map[string]bool{c.deny: true}
				}
				if c.refuse != "" {
					f.RefuseToken(c.refuse)
				}
			})
			out := s.sync(t)
			got := gapCodes(out)
			if c.gap == entra.GapUsers { // a grant whose person could not be read is left out
				if got[connector.GapRecordsLeftOut] != connector.CodePartial || out.Unattributed == 0 {
					t.Errorf("gaps %v, unattributed %d", out.Gaps, out.Unattributed)
				}
				delete(got, connector.GapRecordsLeftOut)
			}
			if len(got) != 1 || got[c.gap] != c.code {
				t.Fatalf("gaps %v", out.Gaps)
			}
			if n := len(ofKind(out.Observations, schema.KindAgent)); n != c.agents {
				t.Fatalf("agents %d: %v", n, out.Observations)
			}
		})
	}
}

// A sign-in to an agent whose person has no usable address is not kept, and the pass
// says so.
func TestSync_SignInOfNobody(t *testing.T) {
	out := newSetup(t, func(f *entratest.Fake) {
		f.SignIns = append(f.SignIns, map[string]any{"id": "s9", "createdDateTime": connectortest.Now.Add(-time.Hour).Format(time.RFC3339), "userPrincipalName": "scanner",
			"appId": entratest.DemoChatGPTAppID, "appDisplayName": "ChatGPT", "isInteractive": true, "status": map[string]any{"errorCode": 0}})
	}).sync(t)
	if got := gapCodes(out); len(got) != 1 || got[connector.GapRecordsLeftOut] != connector.CodePartial || out.Unattributed != 1 {
		t.Errorf("gaps %v, unattributed %d", out.Gaps, out.Unattributed)
	}
	connectortest.Check(t, entra.New().Info(), out)
}

// A wrong secret is refused, and the refusal holds neither the secret nor
// Entra's description, only its code.
func TestSync_WrongSecret(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Credential["client_secret"] = "wrong-client-secret-value"
	_, err := entra.New().Sync(context.Background(), s.in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeCredentialRefused || !strings.Contains(p.Message, "invalid_client") || strings.Contains(p.Message, "wrong-client") || strings.Contains(p.Message, "AADSTS") {
		t.Fatalf("problem %+v", p)
	}
}

// The access token form reads with the token it is given and asks for none.
func TestSync_AccessToken(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Credential = map[string]string{"access_token": s.fake.IssueToken()}
	s.in.Settings = map[string]string{"tenant_id": entratest.DemoTenant}
	out := s.sync(t)
	if len(out.Gaps) != 0 || len(out.Observations) != 7 {
		t.Fatalf("gaps %v, observations %d", out.Gaps, len(out.Observations))
	}
	for _, r := range s.fake.Requests() {
		if strings.HasPrefix(r, "POST") {
			t.Errorf("a token was requested: %s", r)
		}
	}
}

// A token Graph refuses on the sign-in log alone is that read's gap, coded
// credential_refused, while grants are still read, and the runner says partial.
func TestRunner_TokenRefusedOnSignIns(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.RefuseToken(entratest.ReadSignIns) })
	tok := s.fake.IssueToken()
	res, err := runner(s.srv.URL).Run(context.Background(), []connector.Job{{
		Connector: entra.New(), Settings: map[string]string{"tenant_id": entratest.DemoTenant}, Credential: map[string]string{"access_token": tok},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusPartial || r.Problem != nil {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	if got := gapCodes(r.Output); got[entra.GapSignIns] != connector.CodeCredentialRefused || len(ofKind(r.Output.Observations, schema.KindAgent)) != 2 {
		t.Fatalf("gaps %v, observations %d", r.Output.Gaps, len(r.Output.Observations))
	}
}

// A token refused on every read leaves nothing read: gaps, and a failed pass
// with the code of the refusal.
func TestRunner_TokenRefusedEverywhere(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.RefuseToken() })
	tok := s.fake.IssueToken()
	res, err := runner(s.srv.URL).Run(context.Background(), []connector.Job{{
		Connector: entra.New(), Settings: map[string]string{"tenant_id": entratest.DemoTenant}, Credential: map[string]string{"access_token": tok},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusFailed || r.Problem == nil || r.Problem.Code != connector.CodeCredentialRefused {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	if got := gapCodes(r.Output); got[entra.GapGrants] != connector.CodeCredentialRefused || got[entra.GapSignIns] != connector.CodeCredentialRefused {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
}

// A next link on another host is not followed, so the token never goes there.
func TestSync_NextLinkOnAnotherHost(t *testing.T) {
	fake := entratest.Demo(secret, connectortest.Now)
	inner := fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth2PermissionGrants") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":[],"@odata.nextLink":"http://other.invalid/v1.0/oauth2PermissionGrants?page=2"}`))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID}, map[string]string{"client_secret": secret})
	in.Endpoints = endpoints(srv.URL)
	out, err := entra.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got := gapCodes(out); got[entra.GapGrants] != connector.CodeProviderError {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A scope the schema would refuse is left out, and the output says so.
func TestSync_ScopeLeftOut(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) {
		f.Grants[0]["scope"] = "Files.Read.All Bad<Scope>"
	})
	out := s.sync(t)
	if got := gapCodes(out); got[connector.GapValuesLeftOut] != connector.CodeValuesLeftOut {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A healthy tenant with nothing in it is read, and says so: the pass is used,
// with no observations.
func TestEmptySource(t *testing.T) {
	fake := &entratest.Fake{TenantID: entratest.DemoTenant, ClientID: entratest.DemoClientID, ClientSecret: secret}
	srv := httptest.NewServer(fake.Handler())
	t.Cleanup(srv.Close)
	res, err := runner(srv.URL).Run(context.Background(), []connector.Job{{
		Connector:  entra.New(),
		Settings:   map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID},
		Credential: map[string]string{"client_secret": secret},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusUsed || len(r.Output.Observations) != 0 || len(r.Output.Gaps) != 0 {
		t.Fatalf("status %s, problem %v, output %+v", r.Status, r.Problem, r.Output)
	}
}

func TestRunner(t *testing.T) {
	s := newSetup(t, nil)
	res, err := runner(s.srv.URL).Run(context.Background(), []connector.Job{{
		Connector: entra.New(), Settings: s.in.Settings, Credential: s.in.Credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusUsed {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	if len(r.Output.Observations) != 7 {
		t.Fatalf("observations %d", len(r.Output.Observations))
	}
	for _, o := range r.Output.Observations {
		if o.Connector != "entra" || o.SchemaVersion != "2" {
			t.Errorf("observation %+v", o)
		}
	}
}

func TestSpec(t *testing.T) {
	spec := entra.New().Info().Spec
	creds := map[string]string{"client_secret": secret}
	good := map[string]string{"tenant_id": "contoso.onmicrosoft.com", "client_id": entratest.DemoClientID}
	if f, why := connector.CheckSettings(spec, good, creds); why != "" {
		t.Fatal(f, why)
	}
	// An access token needs no client id.
	token := map[string]string{"access_token": "test-graph-access-token-0001"}
	if f, why := connector.CheckSettings(spec, map[string]string{"tenant_id": entratest.DemoTenant}, token); why != "" {
		t.Fatal(f, why)
	}
	if _, why := connector.CheckSettings(spec, map[string]string{"tenant_id": entratest.DemoTenant}, creds); why == "" {
		t.Error("a client secret passed without its client id")
	}
	if _, why := connector.CheckSettings(spec, map[string]string{"tenant_id": entratest.DemoTenant}, map[string]string{"access_token": "short"}); why == "" {
		t.Error("a short token passed")
	}
	for _, tenant := range []string{"Contoso.onmicrosoft.com", "../evil", "localhost", "a b"} {
		bad := map[string]string{"tenant_id": tenant, "client_id": entratest.DemoClientID}
		if _, why := connector.CheckSettings(spec, bad, nil); why == "" {
			t.Errorf("%q passed", tenant)
		}
	}
	if !strings.Contains(strings.Join(spec.Requirements, " "), "P1 or P2") {
		t.Error("the requirements do not say sign-in logs need P1 or P2")
	}
	if !strings.Contains(strings.Join(spec.Requirements, " "), "az account get-access-token") {
		t.Error("the requirements do not name the access token route")
	}
}

func TestGolden(t *testing.T) {
	cred := map[string]string{"client_secret": "golden-test-client-secret"}
	if goldentest.Updating() {
		fake := entratest.Demo(cred["client_secret"], connectortest.Now)
		fake.PageSize = 2
		set := goldentest.Set{
			Settings:       map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID},
			CredentialForm: "client_secret",
			Endpoints:      []string{"entra-login", "entra-graph"},
		}
		goldentest.Record(t, "entratest/testdata/golden/demo.json", entra.New(), fake.Handler(), set, cred)
		return
	}
	goldentest.Run(t, entra.New(), goldentest.Load(t, entratest.Golden, "testdata/golden/demo.json"), cred)
}

// partial runs the pass through the runner and returns its result, which must
// say partial.
func (s *setup) partial(t *testing.T) connector.Result {
	t.Helper()
	res, err := runner(s.srv.URL).Run(context.Background(), []connector.Job{{
		Connector: entra.New(), Settings: s.in.Settings, Credential: s.in.Credential, Cursor: s.in.Cursor,
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusPartial || r.Problem != nil {
		t.Fatalf("status %s, problem %v, gaps %v", r.Status, r.Problem, r.Output.Gaps)
	}
	return r
}

// A later page of grants that fails keeps the grants of the pages before it.
func TestSync_GrantsLaterPageFails(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.FailPage = map[string]int{entratest.ReadGrants: 2} })
	r := s.partial(t)
	if got := gapCodes(r.Output); got[entra.GapGrants] != connector.CodeProviderError || len(got) != 1 {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
	got := agents(r.Output.Observations)
	if _, ok := got["oauth:"+entratest.DemoClaudeAppID+":dana@corp.test oauth_grant"]; !ok {
		t.Fatalf("the grants of the first page were dropped: %v", got)
	}
	if _, ok := got["oauth:"+entratest.DemoChatGPTAppID+":lee@corp.test log_event"]; !ok {
		t.Errorf("the sign-ins were not read after the grants stopped: %v", got)
	}
}

// A service principal read that fails part-way keeps the grants already tied to
// an agent, and says why the rest were not.
func TestSync_ServicePrincipalFailsPartWay(t *testing.T) {
	// The second client in the grant list, ChatGPT's, fails: Claude's are done.
	s := newSetup(t, func(f *entratest.Fake) {
		f.FailPrincipals = map[string]bool{"a1000000-0000-4000-8000-000000000002": true}
	})
	r := s.partial(t)
	if got := gapCodes(r.Output); got[entra.GapApps] != connector.CodeProviderError || len(got) != 1 {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
	claude, ok := agents(r.Output.Observations)["oauth:"+entratest.DemoClaudeAppID+":dana@corp.test oauth_grant"]
	if !ok {
		t.Fatalf("the resolved grants were dropped: %v", r.Output.Observations)
	}
	want := []string{"00000003-0000-0ff1-ce00-000000000000/AllSites.Read", "Files.Read.All", "Sites.Read.All", "User.Read"}
	if !slices.Equal(claude.Evidence["scopes"].([]string), want) {
		t.Errorf("scopes %v", claude.Evidence["scopes"])
	}
	if _, ok := agents(r.Output.Observations)["platform:entra:"+entratest.DemoChatGPTAppID+" oauth_grant"]; ok {
		t.Error("a grant whose app was not read was reported")
	}
}

// A resource app that cannot be read keeps the grant's app, without scopes of an
// API that is not known.
func TestSync_ResourceLookupFails(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) {
		f.FailPrincipals = map[string]bool{"a1000000-0000-4000-8000-000000000004": true}
	})
	r := s.partial(t)
	if got := gapCodes(r.Output); got[entra.GapApps] != connector.CodeProviderError || len(got) != 1 {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
	claude, ok := agents(r.Output.Observations)["oauth:"+entratest.DemoClaudeAppID+":dana@corp.test oauth_grant"]
	if !ok {
		t.Fatalf("the resolved grants were dropped: %v", r.Output.Observations)
	}
	want := []string{"Files.Read.All", "Sites.Read.All", "User.Read"}
	if !slices.Equal(claude.Evidence["scopes"].([]string), want) {
		t.Errorf("scopes %v", claude.Evidence["scopes"])
	}
}

// A later page of sign-ins that fails keeps the sign-ins of the pages before it,
// and the cursor resumes after them.
func TestSync_SignInsLaterPageFails(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.FailPage = map[string]int{entratest.ReadSignIns: 2} })
	r := s.partial(t)
	if got := gapCodes(r.Output); got[entra.GapSignIns] != connector.CodeProviderError || len(got) != 1 {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
	if _, ok := agents(r.Output.Observations)["oauth:"+entratest.DemoChatGPTAppID+":lee@corp.test log_event"]; !ok {
		t.Fatalf("the sign-ins of the first page were dropped: %v", r.Output.Observations)
	}
	// Read newest first without a cursor, it leaves none: the next pass reads
	// the 7 days again.
	if r.Output.Cursor != "" {
		t.Errorf("cursor %q, want none", r.Output.Cursor)
	}
}

// Given a cursor, a pass reads on from it, oldest first. A later page that
// fails leaves the cursor at the newest sign-in read.
func TestSync_SignInsLaterPageFailsAfterACursor(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.FailPage = map[string]int{entratest.ReadSignIns: 2} })
	s.in.Cursor = `{"sign_ins_since":"` + connectortest.Now.Add(-48*time.Hour).UTC().Format(time.RFC3339) + `"}`
	r := s.partial(t)
	if got := gapCodes(r.Output); got[entra.GapSignIns] != connector.CodeProviderError || len(got) != 1 {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
	if want := `{"sign_ins_since":"` + connectortest.Now.Add(-5*time.Hour).UTC().Format(time.RFC3339) + `"}`; r.Output.Cursor != want {
		t.Errorf("cursor %q, want %q", r.Output.Cursor, want)
	}
}
