package googleauth_test

import (
	"context"
	"crypto"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth"
	"github.com/trustabl/shadow-ai/connectors/internal/googleauth/googleauthtest"
)

const (
	scopeA = "https://www.googleapis.com/auth/a.readonly"
	scopeB = "https://www.googleapis.com/auth/b.readonly"
)

func signIn(t *testing.T, admin, keyFile string, public crypto.PublicKey) *googleauth.SignIn {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", googleauthtest.NewIssuer(public, scopeA).Token)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	in := connectortest.Input(map[string]string{"admin_email": admin}, map[string]string{"service_account_key": keyFile})
	in.Endpoints = map[string]string{googleauth.API: srv.URL}
	s, err := googleauth.New(in)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestToken(t *testing.T) {
	file, public := googleauthtest.ServiceAccountKey(t)
	_, other := googleauthtest.ServiceAccountKey(t)
	for _, tc := range []struct {
		name, admin string
		public      crypto.PublicKey
		scopes      []string
		ok          bool
		code        string
	}{
		{"a delegated scope", googleauthtest.Admin, public, []string{scopeA}, true, ""},
		{"a scope delegation does not cover", googleauthtest.Admin, public, []string{scopeA, scopeB}, false, ""},
		{"an admin it may not act as", "dana@corp.test", public, []string{scopeA}, false, ""},
		{"a key Google does not know", googleauthtest.Admin, other, []string{scopeA}, false, connector.CodeCredentialRefused},
	} {
		token, ok, err := signIn(t, tc.admin, file, tc.public).Token(context.Background(), tc.scopes...)
		if ok != tc.ok || (token != "") != tc.ok {
			t.Errorf("%s: ok %v, a token %v; want %v", tc.name, ok, token != "", tc.ok)
		}
		if tc.code == "" && err != nil || tc.code != "" && (err == nil || connector.ProblemOf(err).Code != tc.code) {
			t.Errorf("%s: err %v, want code %q", tc.name, err, tc.code)
		}
	}
}

func TestNew_BadKey(t *testing.T) {
	_, err := googleauth.New(connectortest.Input(map[string]string{"admin_email": googleauthtest.Admin}, map[string]string{"service_account_key": "{}"}))
	if err == nil || connector.ProblemOf(err).Code != connector.CodeNotConnected {
		t.Errorf("err %v, want %s", err, connector.CodeNotConnected)
	}
}

func TestFields(t *testing.T) {
	file, _ := googleauthtest.ServiceAccountKey(t)
	check := map[string]func(string) string{}
	for _, f := range append(googleauth.Settings(), googleauth.Credentials()[0].Fields...) {
		check[f.Name] = f.Check
	}
	for _, tc := range []struct {
		field, value string
		ok           bool
	}{
		{"admin_email", "admin@corp.test", true},
		{"admin_email", "Admin@corp.test", false},
		{"customer", "my_customer", true},
		{"customer", "C0123abcd", true},
		{"customer", "customers/C0123abcd", false},
		{"service_account_key", file, true},
		{"service_account_key", `{"type":"authorized_user"}`, false},
		{"service_account_key", strings.Replace(file, "corp-test-123456.iam", "corp-test-123456.example", 1), false},
	} {
		if why := check[tc.field](tc.value); (why == "") != tc.ok {
			t.Errorf("%s: %q, want accepted %v", tc.field, why, tc.ok)
		}
	}
	if got := googleauth.Customer(connector.Input{}); got != "my_customer" {
		t.Errorf("customer %q", got)
	}
	if got := googleauth.Customer(connector.Input{Settings: map[string]string{"customer": "C0123abcd"}}); got != "C0123abcd" {
		t.Errorf("customer %q", got)
	}
}

func TestRefusal(t *testing.T) {
	const off = "The Demo API is not enabled in the service account's Google Cloud project, so the list cannot be read."
	for _, tc := range []struct {
		err  *connector.APIError
		want string
	}{
		{&connector.APIError{Status: 403, Code: "accessNotConfigured"}, off},
		{&connector.APIError{Status: 403, Code: "SERVICE_DISABLED"}, off},
		{&connector.APIError{Status: 403, Code: "PERMISSION_DENIED"}, ""},
		{&connector.APIError{Status: 403, Code: "userRateLimitExceeded"}, "-"},
		{&connector.APIError{Status: 403, Code: "quotaExceeded"}, "-"},
		{&connector.APIError{Status: 401}, ""},
		{&connector.APIError{Status: 503}, "-"},
	} {
		if got := googleauth.Refusal(tc.err, "Demo API", "the list"); got != tc.want {
			t.Errorf("%d %s: %q, want %q", tc.err.Status, tc.err.Code, got, tc.want)
		}
	}
}
