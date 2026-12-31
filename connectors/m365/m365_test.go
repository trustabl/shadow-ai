package m365_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/entra/entratest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/connectors/m365"
	"github.com/trustabl/shadow-ai/schema"
)

// secret is a plain test word of the right length, not a real client secret.
const secret = "test-client-secret-value"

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
	out, err := m365.New().Sync(context.Background(), s.in)
	if err != nil {
		t.Fatal(connector.ProblemOf(err).Message)
	}
	connectortest.Check(t, m365.New().Info(), out)
	return out
}

func runner(base string) *connector.Runner {
	return &connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: endpoints(base),
		Now:       func() time.Time { return connectortest.Now },
	}
}

func ofKind(obs []schema.Observation, kind string) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range obs {
		if o.Kind == kind {
			out[o.Fingerprint+" "+o.Evidence["kind"].(string)] = o
		}
	}
	return out
}

func gapCodes(out *connector.Output) map[string]string {
	m := map[string]string{}
	for _, g := range out.Gaps {
		m[g.Name] = g.Reason
	}
	return m
}

func TestInfo(t *testing.T) {
	info := m365.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "m365" || info.Category != connector.CategorySaaS || info.Mode != connector.ModeSnapshot || !info.Free || info.Tested.Live() {
		t.Errorf("info %+v", info)
	}
	want := []connector.Role{connector.RoleFound, connector.RoleAccess}
	if !slices.Equal(info.Roles, want) {
		t.Errorf("roles %v", info.Roles)
	}
	if !slices.Equal(info.Spec.Permissions, []string{"Application.Read.All", "Team.ReadBasic.All", "TeamsAppInstallation.ReadForTeam.All"}) {
		t.Errorf("permissions %v", info.Spec.Permissions)
	}
	if !slices.Equal(info.Gaps, []string{m365.GapChatAndUserConsents}) {
		t.Errorf("gaps %v", info.Gaps)
	}
	if len(info.Spec.Credentials) != 2 {
		t.Errorf("credential forms %d", len(info.Spec.Credentials))
	}
}

// An agent app's application permissions and the consents Teams owners gave it
// are the tenant's, on the record the Entra connector gives an admin's consent
// for everyone; an app that is no agent is left out.
func TestSync_AppPermissionsAndTeamConsents(t *testing.T) {
	s := newSetup(t, nil)
	out := s.sync(t)
	if out.Read == 0 || len(out.Gaps) != 0 || out.Cursor != "" {
		t.Fatalf("read %d, gaps %v, cursor %q", out.Read, out.Gaps, out.Cursor)
	}
	if len(out.Observations) != 4 {
		t.Fatalf("observations %v", out.Observations)
	}
	agents := ofKind(out.Observations, schema.KindAgent)
	chatgpt := agents["platform:entra:"+entratest.DemoChatGPTAppID+" oauth_grant"]
	if !slices.Equal(chatgpt.Evidence["scopes"].([]string), []string{"application:Mail.Read"}) || chatgpt.Person != "" || chatgpt.Role != "found" {
		t.Fatalf("chatgpt %+v", chatgpt)
	}
	claude := agents["platform:entra:"+entratest.DemoClaudeAppID+" oauth_grant"]
	if !slices.Equal(claude.Evidence["scopes"].([]string), []string{"rsc:ChannelMessage.Read.Group"}) || claude.Confidence != 95 || claude.Name != "Claude (app permissions)" {
		t.Fatalf("claude %+v", claude)
	}
	if len(agents) != 2 {
		t.Errorf("agents %v", agents)
	}
}

// The app's own record keeps entra-app and its client's key; the grant made
// from it says an admin gave it only when a permission is an application one;
// no principal is made, since nothing here is a person's.
func TestSync_KeysAndGrants(t *testing.T) {
	out := newSetup(t, nil).sync(t)
	for _, o := range out.Observations {
		if o.Kind == schema.KindPrincipal {
			t.Fatalf("a principal: %+v", o)
		}
		if strings.Contains(strings.Join(o.Keys, " "), "entra-object:") {
			t.Errorf("keys %v", o.Keys)
		}
	}
	chatgptApp := entratest.DemoChatGPTAppID
	agent := ofKind(out.Observations, schema.KindAgent)["platform:entra:"+chatgptApp+" oauth_grant"]
	for _, k := range []string{"platform:entra:" + chatgptApp, "oauth-client:entra:" + chatgptApp, "entra-app:" + chatgptApp} {
		if !slices.Contains(agent.Keys, k) {
			t.Errorf("agent keys %v lack %s", agent.Keys, k)
		}
	}
	grants := map[string]schema.Observation{}
	for _, o := range out.Observations {
		if o.Kind == schema.KindGrant {
			grants[o.Attributes["client_id"].(string)] = o
		}
	}
	chatgpt := grants[chatgptApp]
	if chatgpt.Role != "access" || chatgpt.Attributes["provider"] != "m365" || chatgpt.Attributes["admin_consent"] != true || chatgpt.Attributes["app"] != "ChatGPT" {
		t.Errorf("chatgpt grant %+v", chatgpt)
	}
	claude := grants[entratest.DemoClaudeAppID]
	if claude.Attributes["admin_consent"] != nil || claude.Attributes["person"] != nil {
		t.Errorf("claude grant %+v", claude)
	}
}

// Each source the credential may not read is a gap with its code, and the other
// is still read.
func TestSync_MissingPermissions(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.Deny = map[string]bool{entratest.ReadTeams: true} })
	out := s.sync(t)
	if got := gapCodes(out); len(got) != 1 || got[m365.GapTeamsConsents] != connector.CodeMissingPermission || len(out.Observations) != 2 {
		t.Fatalf("gaps %v, observations %d", out.Gaps, len(out.Observations))
	}

	s = newSetup(t, func(f *entratest.Fake) { f.Deny = map[string]bool{entratest.ReadApps: true} })
	out = s.sync(t)
	// Claude's consent on a team is still found: its client id is a published one.
	if got := gapCodes(out); len(got) != 1 || got[m365.GapAppPermissions] != connector.CodeMissingPermission || len(out.Observations) != 2 {
		t.Fatalf("gaps %v, observations %d", out.Gaps, len(out.Observations))
	}
}

// A token Graph refuses on the teams reads is that read's gap, coded
// credential_refused, while the app permissions are still read.
func TestSync_TokenRefusedOnTeams(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.RefuseToken(entratest.ReadTeams) })
	tok := s.fake.IssueToken()
	res, err := runner(s.srv.URL).Run(context.Background(), []connector.Job{{
		Connector: m365.New(), Settings: map[string]string{"tenant_id": entratest.DemoTenant}, Credential: map[string]string{"access_token": tok},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusPartial || r.Problem != nil {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	if got := gapCodes(r.Output); len(got) != 1 || got[m365.GapTeamsConsents] != connector.CodeCredentialRefused {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
	if got := ofKind(r.Output.Observations, schema.KindAgent); len(got) != 1 {
		t.Fatalf("agents %v", got)
	}
	for _, q := range s.fake.Requests() {
		if strings.HasPrefix(q, "POST") {
			t.Errorf("a token was requested: %s", q)
		}
	}
}

// A token refused on every read leaves nothing read: gaps, and a failed pass
// with the code of the refusal.
func TestRunner_TokenRefusedEverywhere(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.RefuseToken() })
	tok := s.fake.IssueToken()
	res, err := runner(s.srv.URL).Run(context.Background(), []connector.Job{{
		Connector: m365.New(), Settings: map[string]string{"tenant_id": entratest.DemoTenant}, Credential: map[string]string{"access_token": tok},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusFailed || r.Problem == nil || r.Problem.Code != connector.CodeCredentialRefused {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	if got := gapCodes(r.Output); got[m365.GapAppPermissions] != connector.CodeCredentialRefused || got[m365.GapTeamsConsents] != connector.CodeCredentialRefused {
		t.Fatalf("gaps %v", r.Output.Gaps)
	}
}

// A team whose consents cannot be read costs that team, not the others.
func TestSync_AFailingTeamCostsOnlyItself(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) { f.FailTeams = map[string]bool{entratest.DemoTeamEmpty: true} })
	out := s.sync(t)
	if got := gapCodes(out); len(got) != 1 || got[m365.GapTeamsPartial] != connector.CodePartial || len(out.Observations) != 4 {
		t.Fatalf("gaps %v, observations %d", out.Gaps, len(out.Observations))
	}
}

// A wrong secret fails the pass, with Entra's code and no secret.
func TestSync_WrongSecret(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Credential["client_secret"] = "wrong-client-secret-value"
	_, err := m365.New().Sync(context.Background(), s.in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeCredentialRefused || strings.Contains(p.Message, "wrong-client") {
		t.Fatalf("problem %+v", p)
	}
}

// A next link on another host is not followed, so the token never goes there.
func TestSync_NextLinkOnAnotherHost(t *testing.T) {
	fake := entratest.Demo(secret, connectortest.Now)
	inner := fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/servicePrincipals") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":[],"@odata.nextLink":"http://other.invalid/v1.0/servicePrincipals?page=2"}`))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID}, map[string]string{"client_secret": secret})
	in.Endpoints = endpoints(srv.URL)
	out, err := m365.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got := gapCodes(out); got[m365.GapAppPermissions] != connector.CodeProviderError {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A permission the schema would refuse is left out, and the output says so.
func TestSync_ScopeLeftOut(t *testing.T) {
	s := newSetup(t, func(f *entratest.Fake) {
		f.TeamGrants[entratest.DemoTeamClaude][0]["permission"] = "Bad<Permission>"
	})
	out := s.sync(t)
	if got := gapCodes(out); got[connector.GapValuesLeftOut] != connector.CodeValuesLeftOut || len(ofKind(out.Observations, schema.KindAgent)) != 1 {
		t.Fatalf("gaps %v, observations %d", out.Gaps, len(out.Observations))
	}
}

// A healthy tenant with nothing in it is read, and says so: the pass is used,
// with no observations.
func TestEmptySource(t *testing.T) {
	fake := &entratest.Fake{TenantID: entratest.DemoTenant, ClientID: entratest.DemoClientID, ClientSecret: secret}
	srv := httptest.NewServer(fake.Handler())
	t.Cleanup(srv.Close)
	res, err := runner(srv.URL).Run(context.Background(), []connector.Job{{
		Connector:  m365.New(),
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
		Connector: m365.New(), Settings: s.in.Settings, Credential: s.in.Credential,
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusUsed {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	// The consents not read are said on every run, and do not make it partial.
	if !slices.Equal(r.Gaps, []connector.Gap{{Name: m365.GapChatAndUserConsents, Reason: connector.CodeNotVisible}}) {
		t.Errorf("gaps %v", r.Gaps)
	}
	if len(r.Output.Observations) != 4 {
		t.Fatalf("observations %d", len(r.Output.Observations))
	}
	for _, o := range r.Output.Observations {
		if o.Connector != "m365" || o.SchemaVersion != "2" {
			t.Errorf("observation %+v", o)
		}
	}
}

func TestSpec(t *testing.T) {
	spec := m365.New().Info().Spec
	creds := map[string]string{"client_secret": secret}
	good := map[string]string{"tenant_id": "contoso.onmicrosoft.com", "client_id": entratest.DemoClientID}
	if f, why := connector.CheckSettings(spec, good, creds); why != "" {
		t.Fatal(f, why)
	}
	token := map[string]string{"access_token": "test-graph-access-token-0001"}
	if f, why := connector.CheckSettings(spec, map[string]string{"tenant_id": entratest.DemoTenant}, token); why != "" {
		t.Fatal(f, why)
	}
	if _, why := connector.CheckSettings(spec, map[string]string{"tenant_id": entratest.DemoTenant}, creds); why == "" {
		t.Error("a client secret passed without its client id")
	}
	reqs := strings.Join(spec.Requirements, " ")
	if !strings.Contains(reqs, "Team.ReadBasic.All") || !strings.Contains(reqs, "az account get-access-token") {
		t.Errorf("requirements %q", reqs)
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
		goldentest.Record(t, "../entra/entratest/testdata/golden/m365.json", m365.New(), fake.Handler(), set, cred)
		return
	}
	goldentest.Run(t, m365.New(), goldentest.Load(t, entratest.Golden, "testdata/golden/m365.json"), cred)
}

// An API whose roles Graph refuses to read leaves the roles named by id and the
// app permissions gap, coded as the refusal: credential_refused on 401,
// missing_permission on 403. The rest of the pass goes on.
func TestSync_RefusedResourceReadIsAGap(t *testing.T) {
	for status, want := range map[int]string{http.StatusUnauthorized: connector.CodeCredentialRefused, http.StatusForbidden: connector.CodeMissingPermission} {
		fake := entratest.Demo(secret, connectortest.Now)
		inner := fake.Handler()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rest := r.URL.Path[strings.LastIndex(r.URL.Path, "/servicePrincipals/")+len("/servicePrincipals/"):]
			if strings.Contains(r.URL.Path, "/servicePrincipals/") && !strings.Contains(rest, "/") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"code":"Authorization_RequestDenied","message":"refused"}}`))
				return
			}
			inner.ServeHTTP(w, r)
		}))
		in := connectortest.Input(map[string]string{"tenant_id": entratest.DemoTenant, "client_id": entratest.DemoClientID}, map[string]string{"client_secret": secret})
		in.Endpoints = endpoints(srv.URL)
		out, err := m365.New().Sync(context.Background(), in)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := gapCodes(out); got[m365.GapAppPermissions] != want {
			t.Fatalf("status %d: gaps %v", status, out.Gaps)
		}
		if len(out.Observations) == 0 {
			t.Fatalf("status %d: the pass stopped", status)
		}
	}
}
