package google_test

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/google"
	"github.com/trustabl/shadow-ai/connectors/google/googletest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/schema"
)

type setup struct {
	fake *googletest.Fake
	in   connector.Input
	url  string
}

// newSetup serves the demo domain (changed by mutate) and returns an input that
// reads it with a fresh key.
func newSetup(t *testing.T, mutate func(*googletest.Fake)) *setup {
	t.Helper()
	file, pub := googletest.ServiceAccountKey(t)
	fake := googletest.Demo(pub, connectortest.Now)
	fake.PageSize = 2
	if mutate != nil {
		mutate(fake)
	}
	return serve(t, fake, file)
}

func serve(t *testing.T, fake *googletest.Fake, keyFile string) *setup {
	t.Helper()
	srv := httptest.NewServer(fake.Handler())
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{"admin_email": googletest.Admin}, map[string]string{"service_account_key": keyFile})
	in.Endpoints = map[string]string{"google-oauth": srv.URL, "google-admin": srv.URL}
	return &setup{fake: fake, in: in, url: srv.URL}
}

func sync(t *testing.T, in connector.Input) *connector.Output {
	t.Helper()
	out, err := google.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	connectortest.Check(t, google.New().Info(), out)
	return out
}

func gapCodes(out *connector.Output) map[string]string {
	m := map[string]string{}
	for _, g := range out.Gaps {
		m[g.Name] = g.Reason
	}
	return m
}

func kinds(obs []schema.Observation) map[string]int {
	m := map[string]int{}
	for _, o := range obs {
		m[o.Kind+"/"+o.Role]++
	}
	return m
}

// agents are the agent observations by fingerprint, told apart by whether the
// observation came from the audit log (it has a granted_at).
func agents(obs []schema.Observation) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range obs {
		if o.Kind != schema.KindAgent {
			continue
		}
		out[o.Fingerprint+" "+map[bool]string{true: "granted", false: "current"}[o.Evidence["granted_at"] != nil]] = o
	}
	return out
}

func TestInfo(t *testing.T) {
	info := google.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "google-workspace" || info.Category != connector.CategorySaaS || info.Mode != connector.ModeIncremental || !info.Free || info.Tested.Live() {
		t.Errorf("info %+v", info)
	}
	if !slices.Equal(info.Roles, []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}) {
		t.Errorf("roles %v", info.Roles)
	}
	if !slices.Equal(info.Spec.Permissions, googletest.Scopes) {
		t.Errorf("permissions %v", info.Spec.Permissions)
	}
	if !slices.Equal(info.Gaps, []string{google.GapStudio}) {
		t.Errorf("gaps %v", info.Gaps)
	}
}

// People's current grants and the audit log's grants of known agents, each tied
// to its person; a suspended person and an ordinary app are left out. The token
// endpoint is Google's whatever the key file says.
func TestSync_TokensAndGrants(t *testing.T) {
	s := newSetup(t, nil)
	out := sync(t, s.in)
	if len(out.Gaps) != 0 || out.Read == 0 {
		t.Fatalf("read %d, gaps %v", out.Read, out.Gaps)
	}
	if got := kinds(out.Observations); got["agent/found"] != 2 || got["grant/access"] != 2 || got["principal/identity"] != 2 || len(got) != 3 {
		t.Fatalf("observations by kind %v", got)
	}
	got := agents(out.Observations)
	current, ok := got["oauth:"+googletest.ChatGPTClient+":dana@corp.test current"]
	if !ok || current.Name != "ChatGPT" || current.Person != "dana@corp.test" ||
		!slices.Contains(current.Evidence["scopes"].([]string), "https://www.googleapis.com/auth/drive.readonly") {
		t.Fatalf("current grant %+v", current)
	}
	for _, k := range []string{"oauth:" + googletest.ChatGPTClient + ":dana@corp.test", "oauth-client:google-workspace:" + googletest.ChatGPTClient} {
		if !slices.Contains(current.Keys, k) {
			t.Errorf("key %s missing from %v", k, current.Keys)
		}
	}
	granted, ok := got["oauth:"+googletest.GrokClient+":sam@corp.test granted"]
	if !ok || granted.Name != "Grok" || granted.Evidence["granted_at"] != connectortest.Now.Add(-26*time.Hour).Format(time.RFC3339) {
		t.Fatalf("audit grant %+v", granted)
	}
	for _, o := range out.Observations {
		if o.Kind == schema.KindPrincipal && !slices.Contains(o.Keys, "email:"+o.Attributes["address"].(string)) {
			t.Errorf("principal keys %v", o.Keys)
		}
	}
	var st map[string]string
	_ = json.Unmarshal([]byte(out.Cursor), &st)
	if st["users_page"] != "" || st["reports_since"] != connectortest.Now.Add(-6*time.Hour).Format(time.RFC3339) {
		t.Errorf("cursor %v", st)
	}
	// The key file's token_uri points at a host that does not exist: had it been
	// followed, the pass would have failed to reach it.
	for _, r := range s.fake.Requests() {
		if strings.HasPrefix(r, "POST ") && r != "POST /token" {
			t.Errorf("request %s", r)
		}
	}
}

// A second pass goes on from the cursor the first left: the audit log is read
// from where it stopped, not from 180 days back.
func TestSync_CursorMovesTheReportsWindow(t *testing.T) {
	s := newSetup(t, nil)
	first := sync(t, s.in)
	reads := len(s.fake.Requests())
	s.in.Cursor = first.Cursor
	sync(t, s.in)
	if second := len(s.fake.Requests()) - reads; second >= reads/2 {
		t.Errorf("a pass from the cursor sent %d requests, the first %d", second, reads)
	}
	s.in.Cursor = "not json"
	again := sync(t, s.in)
	if len(again.Observations) != len(first.Observations) {
		t.Errorf("a cursor that does not parse should start over: %d observations, not %d", len(again.Observations), len(first.Observations))
	}
}

// Delegation that does not cover a source's scopes is a gap naming it, and the
// other source is still read.
func TestSync_PartialDelegation(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) { g.Delegated = googletest.Scopes[:2] })
	out := sync(t, s.in)
	if gaps := gapCodes(out); len(gaps) != 1 || gaps[google.GapReports] != connector.CodeMissingPermission {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if got := kinds(out.Observations); got["agent/found"] != 1 {
		t.Fatalf("observations by kind %v", got)
	}

	s = newSetup(t, func(g *googletest.Fake) { g.Delegated = googletest.Scopes[2:] })
	out = sync(t, s.in)
	if gaps := gapCodes(out); len(gaps) != 1 || gaps[google.GapTokens] != connector.CodeMissingPermission {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if got := kinds(out.Observations); got["agent/found"] != 1 {
		t.Fatalf("observations by kind %v", got)
	}
}

// Acting as someone delegation does not cover reads nothing, and says so per
// source.
func TestSync_AnAdminDelegationDoesNotCover(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Settings["admin_email"] = "someone@corp.test"
	out := sync(t, s.in)
	gaps := gapCodes(out)
	if out.Read != 0 || len(out.Observations) != 0 || gaps[google.GapTokens] != connector.CodeMissingPermission || gaps[google.GapReports] != connector.CodeMissingPermission {
		t.Fatalf("read %d, gaps %v", out.Read, out.Gaps)
	}
}

// Another key is refused, and the refusal holds none of it.
func TestSync_WrongKey(t *testing.T) {
	s := newSetup(t, nil)
	other, _ := googletest.ServiceAccountKey(t)
	s.in.Credential["service_account_key"] = other
	_, err := google.New().Sync(context.Background(), s.in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeCredentialRefused || !strings.Contains(p.Message, "invalid_grant") {
		t.Fatalf("problem %+v", p)
	}
	for _, secret := range []string{other, "PRIVATE KEY", googletest.ServiceAccount} {
		if strings.Contains(p.Message, secret) || strings.Contains(err.Error(), secret) {
			t.Errorf("the refusal holds %q", secret[:10])
		}
	}
}

func TestSync_AKeyThatCannotBeRead(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Credential["service_account_key"] = "{"
	_, err := google.New().Sync(context.Background(), s.in)
	if p := connector.ProblemOf(err); p.Code != connector.CodeNotConnected {
		t.Fatalf("problem %+v", p)
	}
}

func TestSpec(t *testing.T) {
	spec := google.New().Info().Spec
	file, _ := googletest.ServiceAccountKey(t)
	if field, why := connector.CheckSettings(spec, map[string]string{"admin_email": "admin@corp.test"}, map[string]string{"service_account_key": file}); why != "" {
		t.Fatal(field, why)
	}
	for name, cred := range map[string]string{
		"not JSON":              "{",
		"not a service account": `{"type":"authorized_user","client_email":"a@b.iam.gserviceaccount.com"}`,
	} {
		if _, why := connector.CheckSettings(spec, map[string]string{"admin_email": "admin@corp.test"}, map[string]string{"service_account_key": cred}); why == "" {
			t.Errorf("%s passed", name)
		}
	}
	if _, why := connector.CheckSettings(spec, map[string]string{"admin_email": "Admin@Corp.test"}, nil); why == "" {
		t.Error("an address in capitals passed")
	}
}

// A page token kept over a pause is refused, and the sweep starts over.
func TestSync_AStalePageTokenStartsTheSweepOver(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Cursor = `{"users_page":"expired-token"}`
	out := sync(t, s.in)
	if len(out.Gaps) != 0 || kinds(out.Observations)["agent/found"] != 2 {
		t.Fatalf("gaps %v, observations %v", out.Gaps, kinds(out.Observations))
	}
}

// One person whose tokens the admin may not read costs that person, not the
// rest.
func TestSync_APersonsTokensRefused(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) { g.DenyTokensOf = map[string]bool{"100002": true} })
	out := sync(t, s.in)
	if gaps := gapCodes(out); len(gaps) != 1 || gaps[google.GapTokensPartial] != connector.CodePartial {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if _, ok := agents(out.Observations)["oauth:"+googletest.ChatGPTClient+":dana@corp.test current"]; !ok {
		t.Fatalf("Dana's grant is missing: %v", kinds(out.Observations))
	}
}

// Every person's tokens refused is the tokens gap, not a partial one.
func TestSync_EveryPersonsTokensRefused(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) {
		g.Users = g.Users[:2]
		g.DenyTokensOf = map[string]bool{"100001": true, "100002": true}
	})
	out := sync(t, s.in)
	if gaps := gapCodes(out); len(gaps) != 1 || gaps[google.GapTokens] != connector.CodeMissingPermission {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A project without the Admin SDK API enabled is a permission gap on both
// sources.
func TestSync_TheAdminSDKIsNotEnabled(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) { g.AdminSDKDisabled = true })
	out := sync(t, s.in)
	gaps := gapCodes(out)
	if out.Read != 0 || len(gaps) != 2 || gaps[google.GapTokens] != connector.CodeMissingPermission || gaps[google.GapReports] != connector.CodeMissingPermission {
		t.Fatalf("read %d, gaps %v", out.Read, out.Gaps)
	}
}

// More people than one pass reads is named, and the cursor says where to go on.
func TestSync_ThePeopleSweepIsCapped(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) {
		g.PageSize = 500
		for i := range 1100 {
			g.Users = append(g.Users, map[string]any{"id": "2" + strings.Repeat("0", 5) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)), "primaryEmail": "user@corp.test", "suspended": true})
		}
	})
	out := sync(t, s.in)
	if gaps := gapCodes(out); gaps[google.GapTokenSweep] != connector.CodeLimitReached {
		t.Fatalf("gaps %v", out.Gaps)
	}
	var st map[string]string
	_ = json.Unmarshal([]byte(out.Cursor), &st)
	if st["users_page"] == "" {
		t.Errorf("cursor %v", st)
	}
}

// A domain that cannot be reached is a gap on each source with the code
// unreachable, and the gap holds no address.
func TestSync_UnreachableDoesNotLeak(t *testing.T) {
	s := newSetup(t, nil)
	in := s.in
	in.Endpoints = map[string]string{"google-oauth": "http://127.0.0.1:1", "google-admin": "http://127.0.0.1:1"}
	out := sync(t, in)
	gaps := gapCodes(out)
	if len(out.Observations) != 0 || gaps[google.GapTokens] != connector.CodeUnreachable || gaps[google.GapReports] != connector.CodeUnreachable {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// TestEmptySource: a domain with no people and an empty audit log reads used,
// with nothing found.
func TestEmptySource(t *testing.T) {
	file, pub := googletest.ServiceAccountKey(t)
	s := serve(t, googletest.Empty(pub), file)
	res, err := (&connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: s.in.Endpoints,
		Now:       func() time.Time { return connectortest.Now },
	}).Run(context.Background(), []connector.Job{{Connector: google.New(), Settings: s.in.Settings, Credential: s.in.Credential}})
	if err != nil {
		t.Fatal(err)
	}
	if r := res[0]; r.Status != connector.StatusUsed || len(r.Output.Observations) != 0 {
		t.Fatalf("status %s, problem %v, observations %d", r.Status, r.Problem, len(r.Output.Observations))
	}
}

func TestGolden(t *testing.T) {
	file, _ := googletest.ServiceAccountKey(t)
	cred := map[string]string{"service_account_key": file}
	if goldentest.Updating() {
		set := goldentest.Set{
			Settings:       map[string]string{"admin_email": "admin@corp.test"},
			CredentialForm: "service_account_key",
			Endpoints:      []string{"google-oauth", "google-admin"},
		}
		goldentest.Record(t, "googletest/testdata/golden/demo.json", google.New(), googletest.Demo(nil, connectortest.Now).Handler(), set, cred)
		return
	}
	goldentest.Run(t, google.New(), goldentest.Load(t, googletest.Golden, "testdata/golden/demo.json"), cred)
}

func TestRunner(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) { g.PageSize = 0 })
	res, err := (&connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: s.in.Endpoints,
		Now:       func() time.Time { return connectortest.Now },
	}).Run(context.Background(), []connector.Job{{Connector: google.New(), Settings: s.in.Settings, Credential: s.in.Credential}})
	if err != nil {
		t.Fatal(err)
	}
	r := res[0]
	if r.Status != connector.StatusUsed || len(r.Output.Observations) == 0 {
		t.Fatalf("status %s, problem %v", r.Status, r.Problem)
	}
	for _, o := range r.Output.Observations {
		if o.Connector != "google-workspace" || o.SchemaVersion != "2" {
			t.Errorf("observation %s: connector %q, schema %q", o.Kind, o.Connector, o.SchemaVersion)
		}
	}
}

func detectEnv(t *testing.T, files map[string][]byte, vars map[string]string, goos, home string, pub crypto.PublicKey) connector.Env {
	t.Helper()
	env := connectortest.FakeEnv{GOOS: goos, Home: home, Vars: vars, Files: files}.Env()
	if pub == nil {
		env.Client = nil
		return env
	}
	env.Client = goldentest.RoutedClient(t, googletest.Demo(pub, connectortest.Now).Handler())
	return env
}

func TestDetect(t *testing.T) {
	file, pub := googletest.ServiceAccountKey(t)
	home := filepath.Join(t.TempDir(), "home")
	keyPath := filepath.Join(home, "keys", "sa.json")
	adcLinux := filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
	userFile := []byte(`{"type":"authorized_user","client_id":"1.apps.googleusercontent.com","refresh_token":"x"}`)

	check := func(t *testing.T, av connector.Availability, err error, from string) {
		t.Helper()
		if err != nil || !av.Detected || !av.Validated || av.From != from || av.Credential["service_account_key"] != file || len(av.Settings) != 0 {
			t.Fatalf("availability %+v (credential held: %v), err %v", av.From, av.Credential["service_account_key"] == file, err)
		}
	}

	t.Run("the key file GOOGLE_APPLICATION_CREDENTIALS names", func(t *testing.T) {
		env := detectEnv(t, map[string][]byte{keyPath: []byte(file)}, map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": keyPath}, "linux", home, pub)
		av, err := google.New().Detect(context.Background(), env)
		check(t, av, err, "GOOGLE_APPLICATION_CREDENTIALS")
	})
	t.Run("gcloud's application default credentials on linux", func(t *testing.T) {
		env := detectEnv(t, map[string][]byte{adcLinux: []byte(file)}, nil, "linux", home, pub)
		av, err := google.New().Detect(context.Background(), env)
		check(t, av, err, "gcloud application-default")
	})
	t.Run("gcloud's file under APPDATA on windows", func(t *testing.T) {
		appdata := filepath.Join(home, "Roaming")
		env := detectEnv(t, map[string][]byte{filepath.Join(appdata, "gcloud", "application_default_credentials.json"): []byte(file)}, map[string]string{"APPDATA": appdata}, "windows", home, pub)
		av, err := google.New().Detect(context.Background(), env)
		check(t, av, err, "gcloud application-default")
	})
	t.Run("gcloud's file without APPDATA on windows", func(t *testing.T) {
		p := filepath.Join(home, "AppData", "Roaming", "gcloud", "application_default_credentials.json")
		env := detectEnv(t, map[string][]byte{p: []byte(file)}, nil, "windows", home, pub)
		av, err := google.New().Detect(context.Background(), env)
		check(t, av, err, "gcloud application-default")
	})
	t.Run("CLOUDSDK_CONFIG", func(t *testing.T) {
		dir := filepath.Join(home, "cfg")
		env := detectEnv(t, map[string][]byte{filepath.Join(dir, "application_default_credentials.json"): []byte(file)}, map[string]string{"CLOUDSDK_CONFIG": dir}, "darwin", home, pub)
		av, err := google.New().Detect(context.Background(), env)
		check(t, av, err, "gcloud application-default")
	})
	t.Run("a person's own credentials file is passed over for the next source", func(t *testing.T) {
		env := detectEnv(t, map[string][]byte{keyPath: userFile, adcLinux: []byte(file)}, map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": keyPath}, "linux", home, pub)
		av, err := google.New().Detect(context.Background(), env)
		check(t, av, err, "gcloud application-default")
	})
	t.Run("a nil client leaves it unvalidated", func(t *testing.T) {
		env := detectEnv(t, map[string][]byte{keyPath: []byte(file)}, map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": keyPath}, "linux", home, nil)
		av, err := google.New().Detect(context.Background(), env)
		if err != nil || !av.Detected || av.Validated || av.Credential["service_account_key"] != file {
			t.Fatalf("availability %+v, err %v", av.From, err)
		}
	})
	t.Run("a key Google refuses is found and refused", func(t *testing.T) {
		_, otherPub := googletest.ServiceAccountKey(t)
		env := detectEnv(t, map[string][]byte{keyPath: []byte(file)}, map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": keyPath}, "linux", home, otherPub)
		av, err := google.New().Detect(context.Background(), env)
		var p *connector.Problem
		if !av.Detected || av.Validated || av.From != "GOOGLE_APPLICATION_CREDENTIALS" || err == nil {
			t.Fatalf("availability %+v, err %v", av.From, err)
		}
		if p = connector.ProblemOf(err); p.Code != connector.CodeCredentialRefused {
			t.Fatalf("problem %+v", p)
		}
	})
	for name, env := range map[string]connector.Env{
		"an empty machine":              detectEnv(t, nil, nil, "linux", home, pub),
		"only the connector's own vars": detectEnv(t, nil, map[string]string{"TRUSTABL_GOOGLE_WORKSPACE_ADMIN_EMAIL": "admin@corp.test", "TRUSTABL_GOOGLE_WORKSPACE_SERVICE_ACCOUNT_KEY": file}, "linux", home, pub),
		"a person's credentials only":   detectEnv(t, map[string][]byte{keyPath: userFile}, map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": keyPath}, "linux", home, pub),
		"a file that is not a key":      detectEnv(t, map[string][]byte{adcLinux: []byte("{")}, nil, "linux", home, pub),
		"a variable naming no file":     detectEnv(t, nil, map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": filepath.Join(home, "missing.json")}, "linux", home, pub),
	} {
		t.Run("finds nothing on "+name, func(t *testing.T) {
			av, err := google.New().Detect(context.Background(), env)
			if err != nil || av.Detected || av.Credential != nil || av.From != "" {
				t.Fatalf("availability %+v, err %v", av, err)
			}
		})
	}
}

// withFailure serves the same domain behind a proxy that answers a request
// with status when fail says so.
func withFailure(t *testing.T, s *setup, status int, fail func(*http.Request) bool) {
	t.Helper()
	inner := s.fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail(r) {
			w.WriteHeader(status)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.in.Endpoints = map[string]string{"google-oauth": srv.URL, "google-admin": srv.URL}
}

func runnerStatus(t *testing.T, s *setup) string {
	t.Helper()
	res, err := (&connector.Runner{
		Client:    connectortest.Options(),
		Endpoints: s.in.Endpoints,
		Now:       func() time.Time { return connectortest.Now },
	}).Run(context.Background(), []connector.Job{{Connector: google.New(), Settings: s.in.Settings, Credential: s.in.Credential}})
	if err != nil {
		t.Fatal(err)
	}
	return res[0].Status
}

// A server failure for one person costs that person: everyone else's tokens
// and the audit log are kept, and the gap carries the failure's code.
func TestSync_OnePersonsTokensFail(t *testing.T) {
	s := newSetup(t, nil)
	withFailure(t, s, http.StatusInternalServerError, func(r *http.Request) bool { return r.URL.Path == "/admin/directory/v1/users/100002/tokens" })
	out := sync(t, s.in)
	gaps := gapCodes(out)
	if len(gaps) != 1 || gaps[google.GapTokensPartial] != connector.CodeProviderError {
		t.Fatalf("gaps %v", out.Gaps)
	}
	got := agents(out.Observations)
	if _, ok := got["oauth:"+googletest.ChatGPTClient+":dana@corp.test current"]; !ok {
		t.Fatalf("Dana's grant is missing: %v", kinds(out.Observations))
	}
	if _, ok := got["oauth:"+googletest.GrokClient+":sam@corp.test granted"]; !ok {
		t.Fatalf("the audit log's grant is missing: %v", kinds(out.Observations))
	}
	if st := runnerStatus(t, s); st != connector.StatusPartial {
		t.Errorf("runner status %s", st)
	}
}

// Google answers a spent rate limit with 403, as it does a missing right. The
// gap says the first, for one person's tokens and for the whole audit log.
func TestSync_ARateLimitIsNotAMissingRight(t *testing.T) {
	for path, gap := range map[string]string{
		"/admin/directory/v1/users/100002/tokens":                 google.GapTokensPartial,
		"/admin/reports/v1/activity/users/all/applications/token": google.GapReports,
	} {
		t.Run(gap, func(t *testing.T) {
			s := newSetup(t, nil)
			inner := s.fake.Handler()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == path {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"error":{"code":403,"errors":[{"domain":"usageLimits","reason":"userRateLimitExceeded"}]}}`)
					return
				}
				inner.ServeHTTP(w, r)
			}))
			defer srv.Close()
			s.in.Endpoints = map[string]string{"google-oauth": srv.URL, "google-admin": srv.URL}
			out := sync(t, s.in)
			if gaps := gapCodes(out); len(gaps) != 1 || gaps[gap] != connector.CodeRateLimited {
				t.Fatalf("gaps %v", out.Gaps)
			}
		})
	}
}

// A spent budget stops the sweep, keeps what was read, and says budget_spent.
func TestSync_TheBudgetRunsOutInTheSweep(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Client = connector.NewClient(func() connector.ClientOptions {
		o := connectortest.Options()
		o.Budgets = []connector.Budget{{API: "google-admin", Requests: 2}}
		return o
	}())
	out := sync(t, s.in)
	if gaps := gapCodes(out); gaps[google.GapTokensPartial] != connector.CodeBudgetSpent {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if _, ok := agents(out.Observations)["oauth:"+googletest.ChatGPTClient+":dana@corp.test current"]; !ok {
		t.Fatalf("Dana's grant is missing: %v", kinds(out.Observations))
	}
	var st map[string]string
	_ = json.Unmarshal([]byte(out.Cursor), &st)
	if st["users_page"] != "" {
		t.Errorf("the next pass must start at this page: cursor %v", st)
	}
}

// grantActivity is a token audit activity: who authorized which client, ago
// before the pass.
func grantActivity(id, who, client, app string, ago time.Duration) map[string]any {
	return map[string]any{"kind": "admin#reports#activity",
		"id":    map[string]any{"time": connectortest.Now.Add(-ago).UTC().Format("2006-01-02T15:04:05.000Z"), "uniqueQualifier": id, "applicationName": "token"},
		"actor": map[string]any{"email": who},
		"events": []any{map[string]any{"type": "auth", "name": "authorize", "parameters": []any{
			map[string]any{"name": "client_id", "value": client},
			map[string]any{"name": "app_name", "value": app},
		}}}}
}

// A pass with no cursor reads the newest week of the audit log first. When it
// stops at its page budget, what it leaves out is the oldest weeks, so the
// newest grant is read.
func TestSync_ReadsTheNewestWeekFirst(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) {
		g.PageSize = 1
		g.Activities = nil
		for i := range 200 {
			g.Activities = append(g.Activities, grantActivity(fmt.Sprintf("old-%d", i), "dana@corp.test", googletest.GrokClient, "Grok", 100*24*time.Hour+time.Duration(i)*time.Hour))
		}
		g.Activities = append(g.Activities, grantActivity("newest", "sam@corp.test", googletest.GrokClient, "Grok", time.Hour))
	})
	out := sync(t, s.in)
	if _, ok := agents(out.Observations)["oauth:"+googletest.GrokClient+":sam@corp.test granted"]; !ok {
		t.Errorf("the newest grant was not read: %v", kinds(out.Observations))
	}
	if g := gapCodes(out); g[google.GapBacklog] != connector.CodeLimitReached {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// A week of the audit log that fails keeps the weeks read before it. A pass
// with no cursor reads the newest week first, and leaves no cursor: the next
// pass reads the 180 days again.
func TestSync_ALaterWeekOfTheAuditLogFails(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) {
		g.AddActivity(grantActivity("9", "dana@corp.test", googletest.GrokClient, "Grok", 20*24*time.Hour))
	})
	cut := connectortest.Now.Add(-8 * 24 * time.Hour)
	withFailure(t, s, http.StatusInternalServerError, func(r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/admin/reports/") {
			return false
		}
		start, err := time.Parse(time.RFC3339, r.URL.Query().Get("startTime"))
		return err == nil && start.Before(cut)
	})
	out := sync(t, s.in)
	if gaps := gapCodes(out); len(gaps) != 1 || gaps[google.GapReports] != connector.CodeProviderError {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if _, ok := agents(out.Observations)["oauth:"+googletest.GrokClient+":sam@corp.test granted"]; !ok {
		t.Fatalf("the newest week's grant is missing: %v", kinds(out.Observations))
	}
	var st map[string]string
	_ = json.Unmarshal([]byte(out.Cursor), &st)
	if st["reports_since"] != "" {
		t.Errorf("cursor %v, want no reports_since", st)
	}
	if st := runnerStatus(t, s); st != connector.StatusPartial {
		t.Errorf("runner status %s", st)
	}
}

// Given a cursor, a pass reads on from it, oldest week first. A week that
// fails keeps the weeks read before it, and the next pass goes on from it.
func TestSync_ALaterWeekOfTheAuditLogFailsAfterACursor(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) {
		g.AddActivity(grantActivity("9", "dana@corp.test", googletest.GrokClient, "Grok", 20*24*time.Hour))
	})
	s.in.Cursor = `{"reports_since":"` + connectortest.Now.Add(-30*24*time.Hour).UTC().Format(time.RFC3339) + `"}`
	cut := connectortest.Now.Add(-6 * 24 * time.Hour)
	withFailure(t, s, http.StatusInternalServerError, func(r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/admin/reports/") {
			return false
		}
		start, err := time.Parse(time.RFC3339, r.URL.Query().Get("startTime"))
		return err == nil && start.After(cut)
	})
	out := sync(t, s.in)
	if gaps := gapCodes(out); len(gaps) != 1 || gaps[google.GapReports] != connector.CodeProviderError {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if _, ok := agents(out.Observations)["oauth:"+googletest.GrokClient+":dana@corp.test granted"]; !ok {
		t.Fatalf("the earlier week's grant is missing: %v", kinds(out.Observations))
	}
	var st map[string]string
	_ = json.Unmarshal([]byte(out.Cursor), &st)
	if want := connectortest.Now.Add(-2 * 24 * time.Hour).UTC().Format(time.RFC3339); st["reports_since"] != want {
		t.Errorf("cursor %v, want reports_since %s", st, want)
	}
}

// A pass whose context ended returns the context's error, not gaps.
func TestSync_ACancelledPassFails(t *testing.T) {
	s := newSetup(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := google.New().Sync(ctx, s.in)
	if !errors.Is(err, context.Canceled) || out != nil {
		t.Fatalf("out %v, err %v", out, err)
	}
}

// A grant to an agent whose person has no usable address is not kept, and the pass says
// so.
func TestSync_GrantOfNobody(t *testing.T) {
	out := sync(t, newSetup(t, func(g *googletest.Fake) {
		g.AddActivity(map[string]any{"kind": "admin#reports#activity",
			"id":    map[string]any{"time": connectortest.Now.Add(-26 * time.Hour).Format(time.RFC3339), "uniqueQualifier": "9", "applicationName": "token"},
			"actor": map[string]any{"profileId": "100009"},
			"events": []any{map[string]any{"type": "auth", "name": "authorize", "parameters": []any{
				map[string]any{"name": "client_id", "value": googletest.GrokClient}, map[string]any{"name": "app_name", "value": "Grok"},
			}}}})
	}).in)
	if got := gapCodes(out); len(got) != 1 || got[connector.GapRecordsLeftOut] != connector.CodePartial || out.Unattributed != 1 {
		t.Errorf("gaps %v, unattributed %d", out.Gaps, out.Unattributed)
	}
	connectortest.Check(t, google.New().Info(), out)
}

// A token with no client id is not matched by its name alone.
func TestSync_ATokenWithoutAClientIDIsSkipped(t *testing.T) {
	s := newSetup(t, func(g *googletest.Fake) {
		g.Tokens["100002"] = []map[string]any{{"clientId": "", "displayText": "ChatGPT", "scopes": []any{"openid"}}}
	})
	out := sync(t, s.in)
	for _, o := range out.Observations {
		if strings.Contains(o.Fingerprint, "oauth::") {
			t.Errorf("fingerprint %s", o.Fingerprint)
		}
	}
	if _, ok := agents(out.Observations)["oauth:"+googletest.ChatGPTClient+":dana@corp.test current"]; !ok {
		t.Fatalf("Dana's grant is missing: %v", kinds(out.Observations))
	}
}
