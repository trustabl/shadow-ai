package tracestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connector/connectortest"
)

const secret = "PLANTEDSECRET"

func input(address string, credential map[string]string) connector.Input {
	return connectortest.Input(map[string]string{"url": address}, credential)
}

func TestSpec_Settings(t *testing.T) {
	spec := Spec("a store", "to read", connector.Field{Name: "tenant"})
	info := connector.Info{ID: "store", Name: "Store", Roles: []connector.Role{connector.RoleFound}, Category: connector.CategoryTelemetry,
		Mode: connector.ModeSnapshot, Spec: spec}
	if err := connector.CheckInfo(info); err != nil {
		t.Fatal(err)
	}
	token, user := map[string]string{"token": "a.b.c"}, map[string]string{"user": "discover", "password": "p w:1"}
	for _, c := range []struct {
		name                 string
		settings, credential map[string]string
		good                 bool
	}{
		{"an address alone", map[string]string{"url": "https://traces.corp.test"}, map[string]string{}, true},
		{"a path before the API", map[string]string{"url": "https://corp.test/jaeger/"}, token, true},
		{"a user and a password", map[string]string{"url": "https://traces.corp.test", "days": "30", "tenant": "x"}, user, true},
		{"no address", map[string]string{}, token, false},
		{"a user in the address", map[string]string{"url": "https://dana:pw@traces.corp.test"}, map[string]string{}, false},
		{"no scheme", map[string]string{"url": "traces.corp.test:16686"}, map[string]string{}, false},
		{"no days", map[string]string{"url": "https://traces.corp.test", "days": "0"}, map[string]string{}, false},
		{"too many days", map[string]string{"url": "https://traces.corp.test", "days": "31"}, map[string]string{}, false},
		{"half a day", map[string]string{"url": "https://traces.corp.test", "days": "0.5"}, map[string]string{}, false},
		{"a token of two words", map[string]string{"url": "https://traces.corp.test"}, map[string]string{"token": "Bearer x"}, false},
		{"a user with no password", map[string]string{"url": "https://traces.corp.test"}, map[string]string{"user": "discover"}, false},
		{"a colon in the user", map[string]string{"url": "https://traces.corp.test"}, map[string]string{"user": "a:b", "password": "x"}, false},
		{"a password of two lines", map[string]string{"url": "https://traces.corp.test"}, map[string]string{"user": "a", "password": "x\r\nX-Other: y"}, false},
	} {
		if field, why := connector.CheckSettings(spec, c.settings, c.credential); (why == "") != c.good {
			t.Errorf("%s: %s %s", c.name, field, why)
		}
	}
	// A credential never goes out over plain http, at setup and in a run.
	plain := map[string]string{"url": "http://traces.corp.test"}
	if field, why := (*connector.Client)(nil).CheckAddresses(spec, plain); field != "settings.url" || why == "" {
		t.Errorf("at setup: %s %s", field, why)
	}
	in := input(plain["url"], token)
	in.Client = connector.NewClient(connector.ClientOptions{})
	if _, err := Open(in, "store", nil); connector.ProblemOf(err) == nil || connector.ProblemOf(err).Code != connector.CodeNotConnected {
		t.Errorf("in a run: %v", err)
	}
}

func TestSince(t *testing.T) {
	for days, want := range map[string]string{"": "2026-01-08", "1": "2026-01-14", " 30 ": "2025-12-16", "31": "2026-01-08"} {
		in := input("https://traces.corp.test", nil)
		in.Settings["days"] = days
		if got := Since(in).Format(time.DateOnly); got != want {
			t.Errorf("days %q: %s, want %s", days, got, want)
		}
	}
}

func TestGet_SignsIn(t *testing.T) {
	var got http.Header
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		_, _ = w.Write([]byte("{}"))
	}))
	defer s.Close()
	for want, credential := range map[string]map[string]string{
		"Bearer a.b.c":               {"token": "a.b.c"},
		"Basic ZGlzY292ZXI6cCB3OjE=": {"user": "discover", "password": "p w:1"},
		"":                           nil,
	} {
		server, err := Open(input(s.URL, credential), "store", http.Header{"X-Scope-Orgid": {"acme"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := server.Get(t.Context(), "/a", "/a", nil, &struct{}{}); err != nil {
			t.Fatal(err)
		}
		if got.Get("Authorization") != want || got.Get("X-Scope-OrgID") != "acme" {
			t.Errorf("headers %v, want %q", got, want)
		}
	}
}

func TestGet_KeepsThePathBeforeTheAPI(t *testing.T) {
	var got *url.URL
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL
		_, _ = w.Write([]byte(`{"n":1,"s":2}`))
	}))
	defer s.Close()
	in := input(s.URL+"/base/", nil)
	server, err := Open(in, "store", nil)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		N int
		S string
	}
	if err := server.Get(t.Context(), "/traces/0a1b", "/traces/{id}", url.Values{"q": {`{ a = "b" }`}}, &v); err != nil || v.N != 1 || v.S != "" || !server.Odd {
		t.Errorf("%+v, %v, odd %v: a field of the wrong type should cost that field only, and be known", v, err, server.Odd)
	}
	if got.Path != "/base/traces/0a1b" || got.Query().Get("q") != `{ a = "b" }` {
		t.Errorf("asked for %s", got)
	}
	log, _ := json.Marshal(in.Client.Interactions().Endpoints())
	if !strings.Contains(string(log), "/traces/{id}") || strings.Contains(string(log), "0a1b") {
		t.Errorf("the log holds %s", log)
	}
}

func TestGet_WhatGoesWrong(t *testing.T) {
	status, body := 200, ""
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if status == http.StatusFound {
			w.Header().Set("Location", "https://login.corp.test/?"+secret)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer s.Close()
	small := connectortest.Options()
	small.MaxBody = 200
	token := map[string]string{"token": "a.b.c"}
	for _, c := range []struct {
		name       string
		status     int
		body       string
		credential map[string]string
		code, says string
		is         error
	}{
		{"a web page", 200, "<!doctype html>" + secret, nil, connector.CodeProviderError, "not the JSON", ErrNotJSON},
		{"a list where the API has an object", 200, `["` + secret + `"]`, nil, connector.CodeProviderError, "not the JSON", ErrNotJSON},
		{"too large", 200, `{"a":"` + strings.Repeat("x", 300) + `"}`, nil, connector.CodeProviderError, "larger", ErrTooMuch},
		{"too large, and a refusal", 500, strings.Repeat("x", 300), nil, connector.CodeProviderError, "larger", ErrTooMuch},
		{"wants a sign-in", 401, secret, nil, connector.CodeNotConnected, "none is set", nil},
		{"refuses the sign-in", 401, secret, token, connector.CodeCredentialRefused, "refused the credential", nil},
		{"may not read", 403, secret, token, connector.CodeMissingPermission, "lacks a permission", nil},
		{"leads to a sign-in page", 302, "", nil, connector.CodeProviderError, "redirect", nil},
		{"one it words itself", 418, "short and stout " + secret, nil, connector.CodeNotConnected, "a teapot", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, body = c.status, c.body
			var log bytes.Buffer
			o := small
			o.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
			in := input(s.URL, c.credential)
			in.Client = connector.NewClient(o)
			server, err := Open(in, "store", nil)
			if err != nil {
				t.Fatal(err)
			}
			server.Explain = func(status int, answer string) *connector.Problem {
				if status == 418 && strings.Contains(answer, "stout") {
					return connector.Problemf(connector.CodeNotConnected, "this is a teapot")
				}
				return nil
			}
			err = server.Get(t.Context(), "/a", "/a", nil, &struct{}{})
			problem := connector.ProblemOf(err)
			if problem == nil || problem.Code != c.code || !strings.Contains(problem.Message, c.says) || c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("err = %v, code %+v", err, problem)
			}
			if strings.Contains(log.String()+err.Error()+problem.Message, secret) {
				t.Errorf("the answer came out: %v, %s", err, log.String())
			}
		})
	}
}

func TestGapsAndEnds(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	spent := errors.Join(errors.New("api"), connector.ErrBudgetSpent)
	for _, c := range []struct {
		name string
		ctx  context.Context
		err  error
		ends bool
		want []connector.Gap
	}{
		{"too much", t.Context(), ErrTooMuch, false, []connector.Gap{{Name: GapUnreadable, Reason: connector.CodeLimitReached}}},
		{"a refusal", t.Context(), &connector.APIError{Status: 403}, false, []connector.Gap{{Name: GapUnreadable, Reason: connector.CodeMissingPermission}}},
		{"no requests left", t.Context(), spent, true, []connector.Gap{{Name: GapUnreadable, Reason: connector.CodeBudgetSpent}}},
		{"no time left", ended, context.Canceled, true, nil},
	} {
		out := &connector.Output{}
		AddGap(c.ctx, out, GapUnreadable, Reason(c.err))
		if len(out.Gaps) != len(c.want) || len(c.want) > 0 && out.Gaps[0] != c.want[0] || Ends(c.ctx, c.err) != c.ends {
			t.Errorf("%s: gaps %v, ends %v", c.name, out.Gaps, Ends(c.ctx, c.err))
		}
	}
}
