package okta_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/goldentest"
	"github.com/trustabl/shadow-ai/connectors/okta"
	"github.com/trustabl/shadow-ai/connectors/okta/oktatest"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	apiToken    = "test-api-token-000000000001"
	goldenToken = "golden-test-api-token-0000"
)

// newKey makes a P-256 key for the pass, and its PEM.
func newKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

type setup struct {
	fake *oktatest.Fake
	in   connector.Input
}

// newSetup serves the demo org and returns an input that reads it with a key.
func newSetup(t *testing.T, mutate func(*oktatest.Fake)) *setup {
	t.Helper()
	key, pemText := newKey(t)
	fake := oktatest.Demo(&key.PublicKey, connectortest.Now)
	if mutate != nil {
		mutate(fake)
	}
	srv := httptest.NewServer(fake.Handler())
	t.Cleanup(srv.Close)
	in := connectortest.Input(
		map[string]string{"domain": "acme.okta.com", "client_id": oktatest.DemoClientID},
		map[string]string{"private_key": pemText},
	)
	in.Endpoints = map[string]string{"okta": srv.URL}
	return &setup{fake: fake, in: in}
}

func sync(t *testing.T, in connector.Input) *connector.Output {
	t.Helper()
	out, err := okta.New().Sync(context.Background(), in)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	connectortest.Check(t, okta.New().Info(), out)
	return out
}

func byKind(obs []schema.Observation, kind string) []schema.Observation {
	var out []schema.Observation
	for _, o := range obs {
		if o.Kind == kind {
			out = append(out, o)
		}
	}
	return out
}

func agents(obs []schema.Observation) map[string]schema.Observation {
	out := map[string]schema.Observation{}
	for _, o := range byKind(obs, schema.KindAgent) {
		out[o.Fingerprint] = o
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

// onlyLeftOut is true when a pass over the demo names the one gap it has: the sign-in of
// a service account, which is no person.
func onlyLeftOut(out *connector.Output) bool {
	return out.Unattributed == 1 && len(out.Gaps) == 1 && gapCodes(out)[connector.GapRecordsLeftOut] == connector.CodePartial
}

func logEvent(id string, at time.Time, login, app string) map[string]any {
	return map[string]any{"uuid": id, "published": at.UTC().Format("2006-01-02T15:04:05.000Z"), "eventType": "user.authentication.sso",
		"outcome": map[string]any{"result": "SUCCESS"}, "actor": map[string]any{"type": "User", "alternateId": login},
		"target": []any{map[string]any{"id": app, "type": "AppInstance", "displayName": "ChatGPT Enterprise"}}}
}

func TestInfo(t *testing.T) {
	info := okta.New().Info()
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "okta" || info.Category != connector.CategoryIdentity || info.Mode != connector.ModeIncremental || !info.Free || info.Tested != (connector.Tested{Date: "2026-12-18", Tenant: connector.TenantFree}) {
		t.Errorf("info %+v", info)
	}
	want := []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess}
	if !slices.Equal(info.Roles, want) {
		t.Errorf("roles %v", info.Roles)
	}
	if !slices.Equal(info.Spec.Permissions, []string{"okta.logs.read", "okta.apps.read"}) {
		t.Errorf("permissions %v", info.Spec.Permissions)
	}
	if len(info.Budgets) != 1 || info.Budgets[0] != (connector.Budget{API: "okta", Requests: 500}) {
		t.Errorf("budgets %v", info.Budgets)
	}
}

func TestSpec(t *testing.T) {
	spec := okta.New().Info().Spec
	for domain, ok := range map[string]bool{"acme.okta.com": true, "acme.oktapreview.com": true, "acme.okta-emea.com": true,
		"ACME.okta.com": false, "evil.test": false, "acme.okta.com.evil.test": false, "169.254.169.254": false, "https://acme.okta.com": false} {
		_, why := connector.CheckSettings(spec, map[string]string{"domain": domain}, nil)
		if (why == "") != ok {
			t.Errorf("%s: %q", domain, why)
		}
	}
}

// A new service app requires DPoP: the pass answers the token endpoint's demand
// for a proof and a nonce, signs every request, and reads consents and sign-ins
// of known agents, tied to people, and nothing else.
func TestSync_ConsentsAndSignInsOfAgents(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.RequireDPoP = true; f.PageSize = 2 })
	out := sync(t, s.in)
	if out.Read != 13 || !onlyLeftOut(out) {
		t.Fatalf("read %d, gaps %v", out.Read, out.Gaps)
	}
	got := agents(out.Observations)
	if len(got) != 2 || len(out.Observations) != 5 {
		t.Fatalf("observations %v", out.Observations)
	}
	consent, ok := got["oauth:"+oktatest.DemoClaudeApp+":dana@corp.test"]
	if !ok || consent.Name != "Claude" || consent.Person != "dana@corp.test" || consent.Layer != 4 || consent.AgentType != "personal_agent" || consent.Role != "found" {
		t.Fatalf("consent %+v", consent)
	}
	if consent.Evidence["kind"] != "oauth_grant" || !slices.Equal(consent.Evidence["scopes"].([]string), []string{"mcp.read", "tickets.read"}) ||
		consent.Evidence["granted_at"] != connectortest.Now.Add(-72*time.Hour).Format(time.RFC3339) {
		t.Fatalf("consent evidence %v", consent.Evidence)
	}
	signIn, ok := got["oauth:"+oktatest.DemoChatGPTApp+":sam@corp.test"]
	if !ok || signIn.Name != "ChatGPT" || signIn.Evidence["kind"] != "log_event" || signIn.ObservedAt != connectortest.Now.Add(-2*time.Hour).Format(time.RFC3339) {
		t.Fatalf("sign-in %+v", signIn)
	}
	if grants := byKind(out.Observations, schema.KindGrant); len(grants) != 1 || grants[0].Role != "access" || grants[0].Attributes["person"] != "dana@corp.test" {
		t.Errorf("grants %+v", grants)
	}
	if people := byKind(out.Observations, schema.KindPrincipal); len(people) != 2 || people[0].Role != "identity" {
		t.Errorf("principals %+v", people)
	}

	// The next pass goes on from where this one stopped, and finds nothing new.
	s.in.Cursor = out.Cursor
	again := sync(t, s.in)
	if len(again.Observations) != 0 || again.Read != 6 {
		t.Fatalf("again: %d observations, read %d", len(again.Observations), again.Read)
	}
	// A new sign-in is found by the pass after it.
	s.fake.AddEvent(logEvent("e-100", connectortest.Now.Add(-time.Minute), "kim@corp.test", oktatest.DemoChatGPTApp))
	s.in.Cursor = again.Cursor
	third := sync(t, s.in)
	if a := agents(third.Observations); len(a) != 1 || a["oauth:"+oktatest.DemoChatGPTApp+":kim@corp.test"].Person != "kim@corp.test" {
		t.Fatalf("third: %+v", third.Observations)
	}
}

func TestSync_WithAnAPIToken(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.APIToken = apiToken })
	s.in.Credential = map[string]string{"api_token": apiToken}
	delete(s.in.Settings, "client_id")
	out := sync(t, s.in)
	if len(agents(out.Observations)) != 2 {
		t.Fatalf("%+v", out.Observations)
	}
}

// An app not granted okta.apps.read gets a token without it, as on a live org,
// and is refused the apps read (403). It still reads sign-ins, which name their
// app, and says that consents cannot be tied to an agent.
func TestSync_WithoutAppsScope(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.GrantedScopes = []string{"okta.logs.read"} })
	out := sync(t, s.in)
	if g := gapCodes(out); len(g) != 2 || g[okta.GapApps] != connector.CodeMissingPermission || g[connector.GapRecordsLeftOut] == "" {
		t.Fatalf("gaps %v", out.Gaps)
	}
	got := agents(out.Observations)
	if _, ok := got["oauth:"+oktatest.DemoChatGPTApp+":sam@corp.test"]; !ok || len(got) != 1 {
		t.Fatalf("observations %v", got)
	}
}

// An app granted only okta.apps.read gets a token without the log scope, as on a
// live org. It reads the apps, is refused the System Log (403) and says so.
func TestSync_WithoutLogsScope(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.GrantedScopes = []string{"okta.apps.read"} })
	out := sync(t, s.in)
	if g := gapCodes(out); len(g) != 1 || g[okta.GapSystemLog] != connector.CodeMissingPermission {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if len(out.Observations) != 0 {
		t.Fatalf("observations %v", out.Observations)
	}
}

// An app granted neither scope is refused the token with consent_required, once
// the DPoP steps are done. The run says the scopes are missing, not that the
// credentials were refused.
func TestSync_WithNoScopeGranted(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.GrantedScopes = []string{}; f.RequireDPoP = true })
	_, err := okta.New().Sync(context.Background(), s.in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeMissingPermission || !strings.Contains(p.Message, "okta.logs.read") || !strings.Contains(p.Message, "okta.apps.read") {
		t.Fatalf("problem %+v", p)
	}
}

// An authorization server that answers invalid_scope to the two scopes asked
// together is asked again for the log scope alone, and the pass says the apps
// cannot be read.
func TestSync_InvalidScopeAsksForTheLogScopeAlone(t *testing.T) {
	s := newSetup(t, nil)
	h := s.fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth2/v1/token" {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if strings.Contains(string(body), "okta.apps.read") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_scope","error_description":"A requested scope is not allowed."}`))
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	out := sync(t, s.in)
	if g := gapCodes(out); len(g) != 2 || g[okta.GapApps] != connector.CodeMissingPermission || g[connector.GapRecordsLeftOut] == "" {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if _, ok := agents(out.Observations)["oauth:"+oktatest.DemoChatGPTApp+":sam@corp.test"]; !ok {
		t.Fatalf("observations %v", out.Observations)
	}
}

// A token refused the System Log is a gap, and nothing is lost of what could be
// read.
func TestSync_LogRefusedIsAGap(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.APIToken = apiToken })
	s.in.Credential = map[string]string{"api_token": apiToken}
	srv := httptest.NewServer(denyLogs(s.fake))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	out := sync(t, s.in)
	if out.Read != 5 || len(out.Gaps) != 1 || out.Gaps[0] != (connector.Gap{Name: okta.GapSystemLog, Reason: connector.CodeMissingPermission}) {
		t.Fatalf("read %d, gaps %v", out.Read, out.Gaps)
	}
}

// A System Log read that fails for another reason is a gap with that reason.
func TestSync_LogFailureIsAGapWithItsCode(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.APIToken = apiToken })
	s.in.Credential = map[string]string{"api_token": apiToken}
	h := s.fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/logs" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	out := sync(t, s.in)
	if g := gapCodes(out); g[okta.GapSystemLog] != connector.CodeProviderError {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A wrong key is refused, and the refusal holds no part of the key.
func TestSync_WrongKey(t *testing.T) {
	s := newSetup(t, nil)
	_, other := newKey(t)
	s.in.Credential["private_key"] = other
	_, err := okta.New().Sync(context.Background(), s.in)
	p := connector.ProblemOf(err)
	if p.Code != connector.CodeCredentialRefused || !strings.Contains(p.Message, "invalid_client") {
		t.Fatalf("problem %+v", p)
	}
	for _, line := range strings.Split(other, "\n")[1:3] {
		if strings.Contains(p.Message, line) {
			t.Fatal("the refusal repeats the key")
		}
	}
}

func TestSync_NeedsAClientIDForAKey(t *testing.T) {
	s := newSetup(t, nil)
	delete(s.in.Settings, "client_id")
	_, err := okta.New().Sync(context.Background(), s.in)
	if p := connector.ProblemOf(err); p.Code != connector.CodeNotConnected {
		t.Fatalf("problem %+v", p)
	}
}

// denyLogs serves the org but refuses the System Log, as Okta refuses a token or
// an administrator without the right to read it.
func denyLogs(f *oktatest.Fake) http.Handler {
	h := f.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/logs" {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="okta.logs.read"`)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errorCode":"E0000006","errorSummary":"You do not have permission to perform the requested action"}`))
			return
		}
		h.ServeHTTP(w, r)
	})
}

// A page of events with no next link would stall a cursor on that page for ever:
// the next pass goes on from the newest event read instead, and finds what came
// after.
func TestSync_GoesOnWithoutANextLink(t *testing.T) {
	s := newSetup(t, nil)
	h := s.fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/logs" {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			for k, v := range rec.Header() {
				if k != "Link" {
					w.Header()[k] = v
				}
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	out := sync(t, s.in)
	if len(agents(out.Observations)) != 2 {
		t.Fatalf("%+v", out.Observations)
	}
	if !strings.Contains(out.Cursor, "since") {
		t.Fatal("the cursor did not move on")
	}
	s.fake.AddEvent(logEvent("e-200", connectortest.Now.Add(-time.Minute), "kim@corp.test", oktatest.DemoChatGPTApp))
	s.in.Cursor = out.Cursor
	again := sync(t, s.in)
	if _, ok := agents(again.Observations)["oauth:"+oktatest.DemoChatGPTApp+":kim@corp.test"]; !ok {
		t.Fatalf("the new sign-in was missed: %v", again.Observations)
	}
}

// A stored cursor Okta no longer takes is dropped, and reading starts over,
// rather than every pass failing on it.
func TestSync_StartsOverWhenTheCursorIsRefused(t *testing.T) {
	s := newSetup(t, nil)
	refusedCursor(t, s)
	out := sync(t, s.in)
	if len(agents(out.Observations)) != 2 {
		t.Fatalf("%+v", out.Observations)
	}
}

// Starting over from a refused cursor reads the newest first, as a pass with
// no cursor does, and a backlog says the oldest are not seen.
func TestSync_StartsOverNewestFirstWhenTheCursorIsRefused(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		f.PageSize = 1
		f.Events = nil
		for i := range 100 {
			at := connectortest.Now.Add(-10*24*time.Hour - time.Duration(i)*time.Hour)
			f.Events = append(f.Events, logEvent(fmt.Sprintf("e-%d", 800+i), at, "sam@corp.test", oktatest.DemoChatGPTApp))
		}
		f.Events = append(f.Events, oktatest.Consent("e-999", stamp(time.Hour), "pat@corp.test", oktatest.DemoClaudeApp, "tickets.write"))
	})
	refusedCursor(t, s)
	var log bytes.Buffer
	s.in.Log = slog.New(slog.NewTextHandler(&log, nil))
	out := sync(t, s.in)
	if _, ok := agents(out.Observations)["oauth:"+oktatest.DemoClaudeApp+":pat@corp.test"]; !ok {
		t.Errorf("the newest consent was not read: agents %v", agents(out.Observations))
	}
	if g := gapCodes(out); g[okta.GapBacklog] != connector.CodeLimitReached {
		t.Errorf("gaps %v", out.Gaps)
	}
	if !strings.Contains(log.String(), "the oldest are not seen") {
		t.Errorf("the backlog does not say the oldest are not seen: %s", log.String())
	}
}

// refusedCursor gives the pass a cursor that the stand-in server refuses with
// a 400, as Okta does for one it no longer takes.
func refusedCursor(t *testing.T, s *setup) {
	t.Helper()
	h := s.fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/logs" && r.URL.Query().Get("after") == "stale" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorCode":"E0000001","errorSummary":"Api validation failed: after"}`))
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	s.in.Cursor = `{"log_next":"` + srv.URL + `/api/v1/logs?after=stale"}`
}

// A cursor that points at another host is not followed.
func TestSync_IgnoresACursorOnAnotherHost(t *testing.T) {
	s := newSetup(t, nil)
	s.in.Cursor = `{"log_next":"http://other.test/api/v1/logs?after=1"}`
	out := sync(t, s.in)
	if len(agents(out.Observations)) != 2 {
		t.Fatalf("%+v", out.Observations)
	}
}

// A pass stops at its page budget and names the backlog.
func TestSync_NamesABacklog(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		f.APIToken = apiToken
		f.PageSize = 1
		for i := 0; i < 101; i++ {
			f.Events = append(f.Events, logEvent(fmt.Sprintf("e-%d", 300+i), connectortest.Now.Add(-time.Duration(i+10)*time.Minute), "sam@corp.test", oktatest.DemoChatGPTApp))
		}
	})
	s.in.Credential = map[string]string{"api_token": apiToken}
	out := sync(t, s.in)
	if g := gapCodes(out); g[okta.GapBacklog] != connector.CodeLimitReached {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A pass with no cursor reads the newest events first. When it stops at its
// page budget, what it leaves out is the oldest, so the newest consent is read.
func TestSync_ReadsTheNewestEventsFirst(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		f.PageSize = 1
		f.Events = nil
		for i := range 100 {
			at := connectortest.Now.Add(-10*24*time.Hour - time.Duration(i)*time.Hour)
			f.Events = append(f.Events, logEvent(fmt.Sprintf("e-%d", 800+i), at, "sam@corp.test", oktatest.DemoChatGPTApp))
		}
		f.Events = append(f.Events, oktatest.Consent("e-999", stamp(time.Hour), "pat@corp.test", oktatest.DemoClaudeApp, "tickets.write"))
	})
	out := sync(t, s.in)
	if _, ok := agents(out.Observations)["oauth:"+oktatest.DemoClaudeApp+":pat@corp.test"]; !ok {
		t.Errorf("the newest consent was not read: agents %v", agents(out.Observations))
	}
	if g := gapCodes(out); g[okta.GapBacklog] != connector.CodeLimitReached {
		t.Errorf("gaps %v", out.Gaps)
	}
}

// stamp is the time a System Log event carries, d before the pass.
func stamp(d time.Duration) string {
	return connectortest.Now.Add(-d).UTC().Format("2006-01-02T15:04:05.000Z")
}

// Okta logs a consent as one ConsentGrant target, named for its scope, that
// holds the app in its detail entry, and leaves client.id null (the client is
// the person's browser). The pass ties the consent to the app by that entry,
// whatever the case of its key, and takes the scope from the grant.
func TestSync_ConsentNamesItsAppInTheGrant(t *testing.T) {
	for _, key := range []string{"publicclientapp", "publicClientApp", "PublicClientApp"} {
		t.Run(key, func(t *testing.T) {
			s := newSetup(t, func(f *oktatest.Fake) {
				e := oktatest.Consent("e-500", stamp(time.Hour), "pat@corp.test", oktatest.DemoClaudeApp, "tickets.write")
				detail := e["target"].([]any)[0].(map[string]any)["detailEntry"].(map[string]any)
				delete(detail, "publicclientapp")
				detail[key] = oktatest.DemoClaudeApp
				f.Events = append(f.Events, e)
			})
			out := sync(t, s.in)
			a, ok := agents(out.Observations)["oauth:"+oktatest.DemoClaudeApp+":pat@corp.test"]
			if !ok || a.Name != "Claude" || a.Person != "pat@corp.test" || a.Layer != 4 || a.Evidence["kind"] != "oauth_grant" ||
				a.Evidence["client_id"] != oktatest.DemoClaudeApp || !slices.Equal(a.Evidence["scopes"].([]string), []string{"tickets.write"}) {
				t.Fatalf("agent %+v (found %v)", a, agents(out.Observations))
			}
			if !onlyLeftOut(out) {
				t.Errorf("gaps %v, unattributed %d", out.Gaps, out.Unattributed)
			}
		})
	}
}

// A consent that does not name its app is left out. A detail entry that is not
// an object, or an app that is not text, is no reason to fail the page.
func TestSync_ConsentWithoutAnAppIsLeftOut(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		for i, detail := range []any{nil, "unexpected", []any{"unexpected"}, map[string]any{"user": "00upat"}, map[string]any{"publicclientapp": 7}} {
			e := oktatest.Consent(fmt.Sprintf("e-60%d", i), stamp(time.Hour), fmt.Sprintf("p%d@corp.test", i), oktatest.DemoClaudeApp, "mcp.read")
			e["target"].([]any)[0].(map[string]any)["detailEntry"] = detail
			f.Events = append(f.Events, e)
		}
	})
	out := sync(t, s.in)
	if got := agents(out.Observations); len(got) != 2 || !onlyLeftOut(out) {
		t.Fatalf("agents %v, gaps %v", got, out.Gaps)
	}
}

// A consent that names its client in client.id, and its scope in a target of
// its own, still reads.
func TestSync_ConsentWithItsClientInClientID(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		f.Events = append(f.Events, map[string]any{"uuid": "e-700", "published": stamp(time.Hour),
			"eventType": "app.oauth2.as.consent.grant", "outcome": map[string]any{"result": "SUCCESS"},
			"actor": map[string]any{"type": "User", "alternateId": "lee@corp.test"}, "client": map[string]any{"id": oktatest.DemoClaudeApp},
			"target": []any{map[string]any{"type": "OAuth2Scope", "alternateId": "mcp.read"}}})
	})
	out := sync(t, s.in)
	a, ok := agents(out.Observations)["oauth:"+oktatest.DemoClaudeApp+":lee@corp.test"]
	if !ok || a.Name != "Claude" || !slices.Equal(a.Evidence["scopes"].([]string), []string{"mcp.read"}) {
		t.Fatalf("agent %+v", a)
	}
}

// A scope the schema would refuse is left out, and the pass says so.
func TestSync_NamesValuesLeftOut(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		f.Events = append(f.Events, map[string]any{"uuid": "e-400", "published": connectortest.Now.Add(-70 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z"),
			"eventType": "app.oauth2.as.consent.grant", "outcome": map[string]any{"result": "SUCCESS"},
			"actor": map[string]any{"type": "User", "alternateId": "dana@corp.test"}, "client": map[string]any{"id": oktatest.DemoClaudeApp},
			"target": []any{map[string]any{"type": "OAuth2Scope", "alternateId": "bad scope with spaces"}}})
	})
	out := sync(t, s.in)
	if g := gapCodes(out); g[connector.GapValuesLeftOut] != connector.CodeValuesLeftOut {
		t.Fatalf("gaps %v", out.Gaps)
	}
}

// A tenant whose every listing is empty reads, and finds nothing.
func TestEmptySource(t *testing.T) {
	fake := &oktatest.Fake{APIToken: apiToken, Now: connectortest.Now}
	srv := httptest.NewServer(fake.Handler())
	t.Cleanup(srv.Close)
	runner := connector.Runner{Client: connectortest.Options(), Endpoints: map[string]string{"okta": srv.URL}, Now: func() time.Time { return connectortest.Now }}
	res, err := runner.Run(context.Background(), []connector.Job{{
		Connector:  okta.New(),
		Settings:   map[string]string{"domain": "acme.okta.com"},
		Credential: map[string]string{"api_token": apiToken},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != connector.StatusUsed || len(res[0].Output.Observations) != 0 {
		t.Fatalf("status %s, problem %v", res[0].Status, res[0].Problem)
	}
}

func TestRunner(t *testing.T) {
	s := newSetup(t, nil)
	runner := connector.Runner{Client: connectortest.Options(), Endpoints: s.in.Endpoints, Now: func() time.Time { return connectortest.Now }}
	res, err := runner.Run(context.Background(), []connector.Job{{Connector: okta.New(), Settings: s.in.Settings, Credential: s.in.Credential}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != connector.StatusUsed {
		t.Fatalf("status %s, problem %v", res[0].Status, res[0].Problem)
	}
	if len(res[0].Output.Observations) != 5 {
		t.Fatalf("observations %d", len(res[0].Output.Observations))
	}
	for _, o := range res[0].Output.Observations {
		if o.Connector != "okta" || o.SchemaVersion != "2" {
			t.Fatalf("observation %+v", o)
		}
	}
}

func TestGolden(t *testing.T) {
	cred := map[string]string{"api_token": goldenToken}
	if goldentest.Updating() {
		fake := oktatest.Demo(nil, connectortest.Now)
		fake.APIToken = goldenToken
		set := goldentest.Set{Settings: map[string]string{"domain": "acme.okta.com"}, CredentialForm: "api_token", Endpoints: []string{"okta"}}
		goldentest.Record(t, "oktatest/testdata/golden/demo.json", okta.New(), fake.Handler(), set, cred)
		return
	}
	goldentest.Run(t, okta.New(), goldentest.Load(t, oktatest.Golden, "testdata/golden/demo.json"), cred)
}

func TestDetect(t *testing.T) {
	home := t.TempDir()
	yaml := "okta:\n  client:\n    orgUrl: \"https://Acme.okta.com\"\n    token: '" + apiToken + "'\n"
	file := filepath.Join(home, ".okta", "okta.yaml")
	stand := func(t *testing.T, token string) *connector.Client {
		return goldentest.RoutedClient(t, (&oktatest.Fake{APIToken: token}).Handler())
	}
	env := func(vars map[string]string, files map[string][]byte) connector.Env {
		return connectortest.FakeEnv{GOOS: "linux", Home: home, Vars: vars, Files: files}.Env()
	}
	vars := map[string]string{"OKTA_CLIENT_ORGURL": "https://acme.okta.com", "OKTA_CLIENT_TOKEN": apiToken}

	t.Run("variables", func(t *testing.T) {
		e := env(vars, nil)
		e.Client = stand(t, apiToken)
		av, err := okta.New().Detect(context.Background(), e)
		if err != nil || !av.Detected || !av.Validated || av.From != "OKTA_CLIENT_TOKEN" ||
			av.Settings["domain"] != "acme.okta.com" || av.Credential["api_token"] != apiToken || len(av.Settings) != 1 {
			t.Fatalf("%+v, %v", av, err)
		}
	})
	t.Run("cli configuration", func(t *testing.T) {
		e := env(nil, map[string][]byte{file: []byte(yaml)})
		e.Client = stand(t, apiToken)
		av, err := okta.New().Detect(context.Background(), e)
		if err != nil || !av.Validated || av.From != "~/.okta/okta.yaml" || av.Settings["domain"] != "acme.okta.com" || av.Credential["api_token"] != apiToken {
			t.Fatalf("%+v, %v", av, err)
		}
	})
	t.Run("no client", func(t *testing.T) {
		av, err := okta.New().Detect(context.Background(), func() connector.Env { e := env(vars, nil); e.Client = nil; return e }())
		if err != nil || !av.Detected || av.Validated {
			t.Fatalf("%+v, %v", av, err)
		}
	})
	t.Run("refused", func(t *testing.T) {
		e := env(vars, nil)
		e.Client = stand(t, "other-api-token-0000000002")
		av, err := okta.New().Detect(context.Background(), e)
		var p *connector.Problem
		if !av.Detected || av.Validated || av.Credential["api_token"] != apiToken || err == nil || !errors.As(err, &p) || p.Code != connector.CodeCredentialRefused {
			t.Fatalf("%+v, %v", av, err)
		}
	})
	t.Run("a value that fails its check is not returned", func(t *testing.T) {
		for name, v := range map[string]map[string]string{
			"foreign domain": {"OKTA_CLIENT_ORGURL": "https://evil.test", "OKTA_CLIENT_TOKEN": apiToken},
			"http address":   {"OKTA_CLIENT_ORGURL": "http://acme.okta.com", "OKTA_CLIENT_TOKEN": apiToken},
			"short token":    {"OKTA_CLIENT_ORGURL": "https://acme.okta.com", "OKTA_CLIENT_TOKEN": "short"},
			"no address":     {"OKTA_CLIENT_TOKEN": apiToken},
			"no token":       {"OKTA_CLIENT_ORGURL": "https://acme.okta.com"},
		} {
			e := env(v, nil)
			e.Client = nil
			if av, err := okta.New().Detect(context.Background(), e); err != nil || av.Detected || av.Credential != nil {
				t.Errorf("%s: %+v, %v", name, av, err)
			}
		}
		half := "okta:\n  client:\n    token: " + apiToken + "\n"
		e := env(nil, map[string][]byte{file: []byte(half)})
		e.Client = nil
		if av, err := okta.New().Detect(context.Background(), e); err != nil || av.Detected {
			t.Errorf("a token without its address: %+v, %v", av, err)
		}
	})
	t.Run("nothing found", func(t *testing.T) {
		for name, v := range map[string]map[string]string{
			"empty":   nil,
			"own set": {"TRUSTABL_OKTA_DOMAIN": "acme.okta.com", "TRUSTABL_OKTA_API_TOKEN": apiToken},
		} {
			e := env(v, nil)
			e.Client = nil
			if av, err := okta.New().Detect(context.Background(), e); err != nil || av.Detected || av.Credential != nil {
				t.Errorf("%s: %+v, %v", name, av, err)
			}
		}
	})
}

// failLogPage serves the org, but fails the System Log request that carries the
// given after value (a page past the first) with a 502.
func failLogPage(f *oktatest.Fake, after string) http.Handler {
	h := f.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/logs" && r.URL.Query().Get("after") == after {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func runPartial(t *testing.T, s *setup) connector.Result {
	t.Helper()
	runner := connector.Runner{Client: connectortest.Options(), Endpoints: s.in.Endpoints, Now: func() time.Time { return connectortest.Now }}
	res, err := runner.Run(context.Background(), []connector.Job{{Connector: okta.New(), Settings: s.in.Settings, Credential: s.in.Credential}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != connector.StatusPartial {
		t.Fatalf("status %s, problem %v", res[0].Status, res[0].Problem)
	}
	return res[0]
}

// A System Log page that fails after others were read keeps the events of those
// pages and names the gap. A pass with no cursor leaves none, so the next pass
// reads the 90 days again.
func TestSync_LogFailureOnALaterPageKeepsWhatWasRead(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.PageSize = 2 })
	srv := httptest.NewServer(failLogPage(s.fake, "2"))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	out := sync(t, s.in)
	if g := gapCodes(out); g[okta.GapSystemLog] != connector.CodeProviderError || g[connector.GapRecordsLeftOut] == "" || len(g) != 2 {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if len(out.Observations) == 0 {
		t.Fatal("the events of the first page were dropped")
	}
	if out.Cursor != "" {
		t.Fatalf("cursor %q, want none", out.Cursor)
	}
	runPartial(t, s)
}

// A pass given a cursor polls on from it. A page that fails after others were
// read keeps their events, names the gap, and leaves the cursor at the failed
// page.
func TestSync_PollFailureOnALaterPageResumesThere(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) { f.PageSize = 2 })
	srv := httptest.NewServer(failLogPage(s.fake, "2"))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	q := url.Values{"since": {stamp(90 * 24 * time.Hour)}, "sortOrder": {"ASCENDING"}, "limit": {"1000"}}
	s.in.Cursor = `{"log_next":"` + srv.URL + `/api/v1/logs?` + q.Encode() + `"}`
	out := sync(t, s.in)
	if g := gapCodes(out); g[okta.GapSystemLog] != connector.CodeProviderError || len(out.Gaps) != 1 {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if len(out.Observations) == 0 {
		t.Fatal("the events of the first page were dropped")
	}
	// Two events to a page: the failed page is the second, so the cursor holds after=2.
	if !strings.Contains(out.Cursor, "after=2") {
		t.Fatalf("the cursor is not the failed page: %q", out.Cursor)
	}
}

// An apps read that fails for a reason other than a missing permission is a gap
// with its code, and the System Log is still read.
func TestSync_AppsFailureIsAGapAndTheLogIsRead(t *testing.T) {
	s := newSetup(t, nil)
	h := s.fake.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/apps" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.in.Endpoints["okta"] = srv.URL
	out := sync(t, s.in)
	if g := gapCodes(out); g[okta.GapApps] != connector.CodeProviderError || g[connector.GapRecordsLeftOut] == "" || len(g) != 2 {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if len(out.Observations) == 0 || out.Cursor == "" {
		t.Fatalf("the System Log was not read: %d observations, cursor %q", len(out.Observations), out.Cursor)
	}
	runPartial(t, s)
}

// The app listing stops at its page cap and names it, keeping what it read.
func TestSync_AppsCapIsAGap(t *testing.T) {
	s := newSetup(t, func(f *oktatest.Fake) {
		f.PageSize = 1
		for i := 0; i < 100; i++ {
			f.Apps = append(f.Apps, map[string]any{"id": fmt.Sprintf("0oafiller%d", i), "name": "filler", "label": fmt.Sprintf("Filler %d", i), "status": "ACTIVE", "signOnMode": "SAML_2_0"})
		}
	})
	out := sync(t, s.in)
	if g := gapCodes(out); g[okta.GapApps] != connector.CodeLimitReached {
		t.Fatalf("gaps %v", out.Gaps)
	}
	if len(out.Observations) == 0 {
		t.Fatal("what was read was dropped")
	}
	runPartial(t, s)
}
