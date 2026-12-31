package connector

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// planted builds a token-shaped value at run time.
func planted() string { return "gh" + "p_" + strings.Repeat("a", 36) }

// plainClient is a client that may talk to an httptest server.
func plainClient(o ClientOptions) *Client {
	o.AllowPlainHTTP = true
	return NewClient(o)
}

func get(c *Client, rawURL string) (*Response, error) {
	return c.Do(context.Background(), func() (*Request, error) {
		return &Request{URL: rawURL, Template: "/x"}, nil
	})
}

func wantProblem(t *testing.T, err error, code string) *Problem {
	t.Helper()
	var p *Problem
	if !errors.As(err, &p) {
		t.Fatalf("want a problem with code %s, got %T", code, err)
	}
	if p.Code != code {
		t.Fatalf("problem code %q, want %q", p.Code, code)
	}
	return p
}

func TestClient_RefusesRedirects(t *testing.T) {
	var landed atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		landed.Add(1)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/landing", http.StatusFound)
		case "/away":
			http.Redirect(w, r, other.URL+"/landing", http.StatusFound)
		default:
			landed.Add(1)
		}
	}))
	defer srv.Close()
	c := plainClient(ClientOptions{})
	for _, path := range []string{"/same", "/away"} {
		resp, err := get(c, srv.URL+path)
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != 302 || ae.Code != "redirect_refused" {
			t.Fatalf("%s: got %v", path, err)
		}
		if resp == nil || resp.Status != 302 || resp.Header.Get("Location") == "" {
			t.Fatalf("%s: the response should come back with the error", path)
		}
		if p := ae.Problem(); p.Code != CodeProviderError {
			t.Fatalf("%s: problem %+v", path, p)
		}
	}
	if landed.Load() != 0 {
		t.Fatal("a redirect target was asked")
	}
}

func TestClient_ErrorsCarryNoBody(t *testing.T) {
	tok := planted()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"errorCode":"E0000006","errorSummary":"bodytext `+tok+`"}`)
	}))
	defer srv.Close()
	_, err := get(plainClient(ClientOptions{}), srv.URL+"/x")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 403 || ae.Code != "E0000006" {
		t.Fatalf("got %v", err)
	}
	for _, s := range []string{err.Error(), ae.Problem().Message, ProblemOf(err).Message} {
		if strings.Contains(s, tok) || strings.Contains(s, "bodytext") || strings.Contains(s, "errorSummary") {
			t.Fatalf("leak in %q", s)
		}
	}
}

func TestClient_RefusesABodyOverTheLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
	}))
	defer srv.Close()
	c := plainClient(ClientOptions{MaxBody: 1024})
	_, err := get(c, srv.URL+"/x")
	wantProblem(t, err, CodeProviderError)
	// A request may raise its own limit.
	resp, err := c.Do(context.Background(), func() (*Request, error) {
		return &Request{URL: srv.URL + "/x", Template: "/x", MaxBody: 4096}, nil
	})
	if err != nil || len(resp.Body) != 2048 {
		t.Fatalf("got %v", err)
	}
}

func TestClient_RefusesPlainHTTP(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	_, err := get(NewClient(ClientOptions{}), srv.URL+"/x")
	p := wantProblem(t, err, CodeUnreachable)
	if strings.Contains(p.Message, srv.Listener.Addr().String()) {
		t.Fatal("the host is in the message")
	}
	// Any other scheme is refused even when plain HTTP is allowed.
	_, err = get(plainClient(ClientOptions{}), "ftp://files.corp.test/x")
	wantProblem(t, err, CodeUnreachable)
	if hits.Load() != 0 {
		t.Fatal("the server was asked")
	}
}

func TestClient_RefusesBadURLs(t *testing.T) {
	c := plainClient(ClientOptions{})
	for _, raw := range []string{"", "/relative", "http://[::1", "https:///nohost"} {
		_, err := get(c, raw)
		wantProblem(t, err, CodeUnreachable)
	}
}

func TestClient_RefusesUserInfo(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	pw := planted()
	u, _ := url.Parse(srv.URL)
	u.User = url.UserPassword("dana", pw)
	_, err := get(plainClient(ClientOptions{}), u.String()+"/x")
	p := wantProblem(t, err, CodeUnreachable)
	if strings.Contains(err.Error(), pw) || strings.Contains(p.Message, "dana") {
		t.Fatalf("leak in %q", p.Message)
	}
	if hits.Load() != 0 {
		t.Fatal("the server was asked")
	}
}

func TestClient_TransportErrorNamesNoURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := srv.Listener.Addr().String()
	target := srv.URL + "/x?token=" + planted()
	srv.Close()
	_, err := get(plainClient(ClientOptions{}), target)
	p := wantProblem(t, err, CodeUnreachable)
	if strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), addr) {
		t.Fatalf("leak in %q", err.Error())
	}
	if p.Message == "" {
		t.Fatal("empty message")
	}
}

func TestClient_EndedContextReturnsItsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := plainClient(ClientOptions{}).Do(ctx, func() (*Request, error) {
		return &Request{URL: srv.URL + "/x"}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestClient_TimeoutNamesTheKind(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	_, err := get(plainClient(ClientOptions{Timeout: 50 * time.Millisecond}), srv.URL+"/x")
	p := wantProblem(t, err, CodeUnreachable)
	if p.Message != "the provider did not answer in time" {
		t.Fatalf("message %q", p.Message)
	}
}

func TestClient_WithRoots(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	plain := NewClient(ClientOptions{})
	_, err := get(plain, srv.URL+"/x")
	p := wantProblem(t, err, CodeUnreachable)
	if !strings.Contains(p.Message, "certificate is not trusted") {
		t.Fatalf("message %q", p.Message)
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	if _, err := get(plain.WithRoots(roots), srv.URL+"/x"); err != nil {
		t.Fatalf("with roots: %v", err)
	}
}

// clientCertificate makes a self-signed certificate for client authentication.
func clientCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "discover-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func TestClient_WithTLS(t *testing.T) {
	cert := clientCertificate(t)
	clientCAs := x509.NewCertPool()
	clientCAs.AddCert(cert.Leaf)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientCAs, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	c := NewClient(ClientOptions{})
	if _, err := get(c.WithTLS(roots, []tls.Certificate{cert}), srv.URL+"/x"); err != nil {
		t.Fatalf("with the client certificate: %v", err)
	}
	_, err := get(c.WithTLS(roots, nil), srv.URL+"/x")
	wantProblem(t, err, CodeUnreachable)
	_, err = get(c.WithRoots(roots), srv.URL+"/x")
	wantProblem(t, err, CodeUnreachable)
}

func TestClient_WithDialer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	var dialed atomic.Int32
	real := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed.Add(1)
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	if _, err := get(plainClient(ClientOptions{}).WithDialer(real), srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	if dialed.Load() == 0 {
		t.Fatal("the dialer was not used")
	}
	refuse := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("refused for " + srv.URL)
	}
	_, err := get(plainClient(ClientOptions{}).WithDialer(refuse), srv.URL+"/x")
	p := wantProblem(t, err, CodeUnreachable)
	if strings.Contains(p.Message, "127.0.0.1") {
		t.Fatal("the address is in the message")
	}
}

// Heard gets the body of every answer: also of a refusal, and also from a copy
// that has a transport of its own.
func TestClient_Heard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refused" {
			w.WriteHeader(http.StatusForbidden)
		}
		io.WriteString(w, "answer to "+r.URL.Path)
	}))
	defer srv.Close()
	var heard []string
	c := plainClient(ClientOptions{MaxBody: 40, Heard: func(body []byte) { heard = append(heard, string(body)) }})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := get(c, srv.URL+"/refused"); err == nil {
		t.Fatal("the refusal was no error")
	}
	if _, err := get(c.WithRoots(x509.NewCertPool()), srv.URL+"/copy"); err != nil {
		t.Fatal(err)
	}
	if want := "answer to /x, answer to /refused, answer to /copy"; strings.Join(heard, ", ") != want {
		t.Errorf("heard %q, want %q", heard, want)
	}
}

func TestClient_SendsFormAndJSON(t *testing.T) {
	type seen struct{ method, ctype, accept, body string }
	got := make(chan seen, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- seen{r.Method, r.Header.Get("Content-Type"), r.Header.Get("Accept"), string(b)}
	}))
	defer srv.Close()
	c := plainClient(ClientOptions{})
	send := func(r Request) seen {
		r.URL = srv.URL + "/x"
		if _, err := c.Do(context.Background(), func() (*Request, error) { return &r, nil }); err != nil {
			t.Fatal(err)
		}
		return <-got
	}
	s := send(Request{Method: http.MethodPost, Form: url.Values{"a": {"b c"}}})
	if s.ctype != "application/x-www-form-urlencoded" || s.body != "a=b+c" || s.accept != "application/json" || s.method != "POST" {
		t.Fatalf("form: %+v", s)
	}
	s = send(Request{Method: http.MethodPut, JSON: []byte(`{"a":1}`), Header: http.Header{"Accept": {"text/plain"}}})
	if s.ctype != "application/json" || s.body != `{"a":1}` || s.accept != "text/plain" || s.method != "PUT" {
		t.Fatalf("json: %+v", s)
	}
	s = send(Request{})
	if s.method != "GET" || s.ctype != "" || s.accept != "application/json" {
		t.Fatalf("get: %+v", s)
	}
}

func TestClient_HeaderContentTypeWins(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Content-Type")
	}))
	defer srv.Close()
	c := plainClient(ClientOptions{})
	send := func(r Request) string {
		r.URL, r.Method = srv.URL+"/x", http.MethodPost
		if _, err := c.Do(context.Background(), func() (*Request, error) { return &r, nil }); err != nil {
			t.Fatal(err)
		}
		return <-got
	}
	const amz = "application/x-amz-json-1.1"
	cases := []struct {
		name string
		r    Request
		want string
	}{
		{"json with a type", Request{JSON: []byte(`{}`), Header: http.Header{"Content-Type": {amz}}}, amz},
		{"json with a lower-case key", Request{JSON: []byte(`{}`), Header: http.Header{"content-type": {amz}}}, amz},
		{"json alone", Request{JSON: []byte(`{}`)}, "application/json"},
		{"form with a type", Request{Form: url.Values{"a": {"b"}}, Header: http.Header{"Content-Type": {"text/plain"}}}, "text/plain"},
		{"form alone", Request{Form: url.Values{"a": {"b"}}}, "application/x-www-form-urlencoded"},
	}
	for _, tc := range cases {
		if ctype := send(tc.r); ctype != tc.want {
			t.Errorf("%s: Content-Type %q, want %q", tc.name, ctype, tc.want)
		}
	}
}

func TestClient_GetJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			_, _ = io.WriteString(w, `<html>`)
			return
		}
		_, _ = io.WriteString(w, `{"name":"acme"}`)
	}))
	defer srv.Close()
	c := plainClient(ClientOptions{})
	var out struct{ Name string }
	if _, err := c.GetJSON(context.Background(), Request{URL: srv.URL + "/ok", Template: "/ok"}, &out); err != nil || out.Name != "acme" {
		t.Fatalf("got %v %+v", err, out)
	}
	_, err := c.GetJSON(context.Background(), Request{URL: srv.URL + "/bad", Template: "/bad"}, &out)
	wantProblem(t, err, CodeProviderError)
}

func TestClient_BuildErrorIsReturned(t *testing.T) {
	want := errors.New("no signer")
	_, err := NewClient(ClientOptions{}).Do(context.Background(), func() (*Request, error) { return nil, want })
	if !errors.Is(err, want) {
		t.Fatalf("got %v", err)
	}
}

func TestResponse_JSON(t *testing.T) {
	var out struct{ A int }
	if err := (&Response{Body: []byte(`{"A":2}`)}).JSON(&out); err != nil || out.A != 2 {
		t.Fatalf("got %v %+v", err, out)
	}
	err := (&Response{Body: []byte(`{"A": nope`)}).JSON(&out)
	p := wantProblem(t, err, CodeProviderError)
	if p.Message != "the provider's answer was not the JSON its API documents" || strings.Contains(p.Message, "nope") {
		t.Fatalf("message %q", p.Message)
	}
}

func TestErrorCode(t *testing.T) {
	cases := map[string]string{
		`{"errorCode":"E0000011","errorSummary":"Invalid token"}`:              "E0000011",
		`{"error":"invalid_grant","error_description":"x"}`:                    "invalid_grant",
		`{"error":{"code":"InvalidAuthenticationToken","message":"x"}}`:        "InvalidAuthenticationToken",
		`{"error":{"errors":[{"reason":"accessNotConfigured"}],"status":"X"}}`: "accessNotConfigured",
		`{"error":{"status":"PERMISSION_DENIED","message":"x"}}`:               "PERMISSION_DENIED",
		`{"code":"resource_not_found","message":"x"}`:                          "resource_not_found",
		`[{"errorCode":"INVALID_SESSION_ID","message":"x"}]`:                   "INVALID_SESSION_ID",
		`{"error":"the token is bad for dana@corp.test"}`:                      "",
		`{"errorCode":"has space"}`:                                            "",
		`{"error":{"code":401}}`:                                               "",
		`<html>nope</html>`:                                                    "",
		``:                                                                     "",
		`{"error":"` + planted() + `"}`:                                        "",
		`{"error":{"code":"` + planted() + `"}}`:                               "",
		`{"errorCode":"` + strings.Repeat("aB3d", 7) + `"}`:                    "",
		`{"errorCode":"E0000047"}`:                                             "E0000047",
		`{"error":"invalid_token"}`:                                            "invalid_token",
		`{"error":{"errors":[{"reason":"rateLimitExceeded"}]}}`:                "rateLimitExceeded",
		`{"error":{"code":"AADSTS700016"}}`:                                    "AADSTS700016",

		`{"error":{"code":403,"status":"PERMISSION_DENIED","details":[{"links":[]},{"reason":"SERVICE_DISABLED"}]}}`:           "SERVICE_DISABLED",
		`{"error":{"errors":[{"reason":"forbidden"}],"status":"PERMISSION_DENIED","details":[{"reason":"SERVICE_DISABLED"}]}}`: "forbidden",
		`{"error":{"status":"PERMISSION_DENIED","details":"no list"}}`:                                                         "PERMISSION_DENIED",
	}
	for body, want := range cases {
		if got := errorCode([]byte(body)); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}

func TestMissingScope(t *testing.T) {
	if s := missingScope(`Bearer realm="x", scope="okta.logs.read", error="insufficient_scope"`); s != "okta.logs.read" {
		t.Errorf("scope %q", s)
	}
	if s := missingScope(`Bearer error="insufficient_scope", scope="bad<>"`); s != "a scope" {
		t.Errorf("scope %q", s)
	}
	if s := missingScope(`Bearer error="invalid_token"`); s != "" {
		t.Errorf("scope %q", s)
	}
}

func TestAPIError_Problem(t *testing.T) {
	cases := []struct {
		e    APIError
		code string
	}{
		{APIError{Status: 401}, CodeCredentialRefused},
		{APIError{Status: 403}, CodeMissingPermission},
		{APIError{Status: 403, Code: "userRateLimitExceeded"}, CodeRateLimited},
		{APIError{Status: 403, Code: "quotaExceeded"}, CodeRateLimited},
		{APIError{Status: 429}, CodeRateLimited},
		{APIError{Status: 301, Code: "redirect_refused"}, CodeProviderError},
		{APIError{Status: 404}, CodeProviderError},
		{APIError{Status: 409, Code: "conflict"}, CodeProviderError},
		{APIError{Status: 500}, CodeProviderError},
		{APIError{Status: 502}, CodeProviderError},
		{APIError{Status: 503}, CodeProviderError},
		{APIError{Status: 504}, CodeProviderError},
	}
	for _, tc := range cases {
		p := tc.e.Problem()
		if p.Code != tc.code || !IsProblemCode(p.Code) {
			t.Errorf("status %d code %q: got %+v, want %s", tc.e.Status, tc.e.Code, p, tc.code)
		}
	}
	if m := (&APIError{Status: 301}).Problem().Message; m != "the provider answered with a redirect, which is not followed" {
		t.Errorf("redirect message %q", m)
	}
}

func TestAPIError_Error(t *testing.T) {
	cases := []struct {
		e    APIError
		want string
	}{
		{APIError{Method: "GET", Template: "/a/{id}", Status: 500}, "GET /a/{id}: the provider answered 500"},
		{APIError{Method: "GET", Template: "/a", Status: 403, Code: "E1"}, "GET /a: the provider answered 403 (E1)"},
		{APIError{Method: "GET", Template: "/a", Status: 403, Scope: "s.read"}, "GET /a: the provider answered 403 (needs s.read)"},
		{APIError{Method: "POST", Template: "/a", Status: 403, Code: "E1", Scope: "s.read"}, "POST /a: the provider answered 403 (E1, needs s.read)"},
	}
	for _, tc := range cases {
		if got := tc.e.Error(); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestStatusHelpers(t *testing.T) {
	err := error(&APIError{Status: 404, Code: "E1"})
	if !IsStatus(err, 403, 404) || IsStatus(err, 500) || IsStatus(errors.New("x"), 404) {
		t.Error("IsStatus")
	}
	if CodeOf(err) != "E1" || CodeOf(errors.New("x")) != "" {
		t.Error("CodeOf")
	}
	if SafeCode(planted()) != "" {
		t.Error("SafeCode kept a token")
	}
	if SafeCode("E0000011") != "E0000011" || SafeCode("has a space") != "" || SafeCode("") != "" {
		t.Error("SafeCode")
	}
	for host, want := range map[string]bool{"127.0.0.1": true, "10.1.2.3": true, "169.254.169.254": true, "[::1]": true, "0.0.0.0": true, "8.8.8.8": false, "corp.test": false} {
		if PrivateAddress(host) != want {
			t.Errorf("PrivateAddress(%s) want %v", host, want)
		}
	}
}

func TestBaseURL(t *testing.T) {
	strict := NewClient(ClientOptions{})
	if _, err := strict.BaseURL("http://api.corp.test"); err == nil {
		t.Error("plain http should be refused")
	}
	u, err := strict.BaseURL(" https://api.corp.test/base/ ")
	if err != nil || u.String() != "https://api.corp.test/base" {
		t.Fatalf("got %v %v", u, err)
	}
	pw := planted()
	for _, bad := range []string{"https://dana:" + pw + "@api.corp.test", "https://api.corp.test/?token=x", "https://api.corp.test/#x", "/relative", "ftp://api.corp.test"} {
		_, err := strict.BaseURL(bad)
		if err == nil {
			t.Errorf("%s should be refused", bad)
			continue
		}
		if strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), "corp.test") {
			t.Errorf("leak in %q", err.Error())
		}
	}
	if _, err := plainClient(ClientOptions{}).BaseURL("http://fake.corp.test:8080"); err != nil {
		t.Error(err)
	}
}

func TestCheckAddresses(t *testing.T) {
	spec := Spec{AddressSettings: []string{"url"}}
	var none *Client
	for value, refused := range map[string]bool{
		"":                          false,
		"https://server.corp.test":  false,
		"http://server.corp.test":   true,
		" HTTP://127.0.0.1:5678":    true,
		"http://localhost:5678/n8n": true,
	} {
		settings := map[string]string{"url": value, "docs": "http://docs.corp.test"}
		for name, c := range map[string]*Client{"none": none, "strict": NewClient(ClientOptions{})} {
			field, why := c.CheckAddresses(spec, settings)
			if refused != (field == "settings.url") || refused != strings.HasPrefix(why, "must start with https://") {
				t.Errorf("%s, %q: got %q, %q", name, value, field, why)
			}
		}
		if field, why := plainClient(ClientOptions{}).CheckAddresses(spec, settings); field != "" || why != "" {
			t.Errorf("a client that sends plain http, %q: got %q, %q", value, field, why)
		}
	}
	// The reason holds for a source that was given no credential too.
	settings := map[string]string{"url": "http://server.corp.test"}
	for ambient, want := range map[string]string{
		"":            "must start with https://, because a credential is never sent over plain http",
		"open access": "must start with https://, because a run reads over https only",
	} {
		spec.Ambient = ambient
		if _, why := none.CheckAddresses(spec, settings); why != want {
			t.Errorf("read by %q: got %q, want %q", ambient, why, want)
		}
	}
}

// Each item of a list names a server, alone or as id=address. A setting that is
// not a list may hold an http URL that no run calls, such as an external id.
func TestCheckAddresses_List(t *testing.T) {
	spec := Spec{Settings: []Field{{Name: "hosts", List: true}, {Name: "external_id"}}}
	for value, refused := range map[string]bool{
		"": false,
		"agents.corp.test,https://cards.corp.test:8443":    false,
		"http://agents.corp.test":                          true,
		"agents.corp.test, HTTP://cards.corp.test":         true,
		"env1=https://a.corp.test,env2=http://b.corp.test": true,
	} {
		settings := map[string]string{"hosts": value, "external_id": "http://corp.test/id"}
		field, why := (*Client)(nil).CheckAddresses(spec, settings)
		if refused != (field == "settings.hosts") || refused != strings.HasPrefix(why, "must hold no http:// address") {
			t.Errorf("%q: got %q, %q", value, field, why)
		}
		if field, why := plainClient(ClientOptions{}).CheckAddresses(spec, settings); field != "" || why != "" {
			t.Errorf("a client that sends plain http, %q: got %q, %q", value, field, why)
		}
	}
}

// A client held to one address refuses every other before it sends anything, and
// the client it came from does not.
func TestClient_OnlyTo(t *testing.T) {
	var asked []string
	all := NewClient(ClientOptions{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
	})})
	held := all.OnlyTo(" https://git.corp.test/ ")
	const own, other = "https://git.corp.test/api/v3/rate_limit", "https://api.git.test/rate_limit"
	for _, raw := range []string{other, "https://git.corp.test:8443/x", "https://git.corp.test.evil.test/x"} {
		_, err := get(held, raw)
		if p := wantProblem(t, err, CodeUnreachable); strings.Contains(p.Message, "test") {
			t.Errorf("the reason names a host: %q", p.Message)
		}
	}
	for c, raw := range map[*Client]string{held: own, all: other} {
		if _, err := get(c, raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if len(asked) != 2 || !strings.Contains(strings.Join(asked, " "), own) || !strings.Contains(strings.Join(asked, " "), other) {
		t.Errorf("asked %v, want %s and %s", asked, own, other)
	}
	if _, err := get(all.OnlyTo(""), own); err == nil {
		t.Error("a client held to no address sent a request")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSameOrigin(t *testing.T) {
	for next, want := range map[string]bool{
		"https://a.corp.test/api/v1/logs?after=2":     true,
		"https://A.CORP.TEST/api/v1/apps":             true,
		"https://evil.test/api/v1/logs":               false,
		"http://a.corp.test/api/v1/logs":              false,
		"https://dana:pw@a.corp.test/api/v1/logs":     false,
		"https://a.corp.test.evil.test/api/v1/logs":   false,
		"https://a.corp.test:8443/api/v1/logs?a=b":    false,
		"https://a.corp.test/api/v1/logs?b=https://x": true,
		"%zz": false,
	} {
		if SameOrigin("https://a.corp.test", next) != want {
			t.Errorf("%s: want %v", next, want)
		}
	}
	if SameOrigin("%zz", "https://a.corp.test") {
		t.Error("a bad base is never the same origin")
	}
}

func TestNextLink(t *testing.T) {
	h := http.Header{}
	h.Add("Link", `<https://a.corp.test/api/v1/logs?after=1>; rel="self"`)
	h.Add("Link", `<https://a.corp.test/api/v1/logs?after=2>; rel="next"`)
	if got := NextLink(h); got != "https://a.corp.test/api/v1/logs?after=2" {
		t.Errorf("next %q", got)
	}
	both := http.Header{"Link": {`<https://a.corp.test/p1>; rel="self", <https://a.corp.test/p2>; rel="next"`}}
	if got := NextLink(both); got != "https://a.corp.test/p2" {
		t.Errorf("next %q", got)
	}
	if NextLink(http.Header{}) != "" {
		t.Error("no link should give an empty string")
	}
}

func TestTemplateOf(t *testing.T) {
	cases := []struct{ template, raw, want string }{
		{"/api/v1/apps/{id}", "https://h.corp.test/api/v1/apps/0oa1", "/api/v1/apps/{id}"},
		{"/v1.0/users/{id}:x/@y", "https://h.corp.test/z", "/v1.0/users/{id}:x/@y"},
		{"", "https://h.corp.test/api/v1/apps/0oa1?after=SECRET", "/{}/{}/{}/{}"},
		{"", "/x?y=1", "/{}"},
		{"", "https://h.corp.test", "/"},
		{"no-slash", "https://h.corp.test/a/b", "/{}/{}"},
		{"/has space/{id}", "https://h.corp.test/a", "/{}"},
		{"/api?token=SECRET", "https://h.corp.test/a/b", "/{}/{}"},
		{"", "%zz", "/"},
	}
	for _, tc := range cases {
		got := templateOf(tc.template, tc.raw)
		if got != tc.want {
			t.Errorf("templateOf(%q, %q) = %q, want %q", tc.template, tc.raw, got, tc.want)
		}
		if strings.Contains(got, "SECRET") {
			t.Errorf("leak in %q", got)
		}
	}
}

// fixedNow is the clock the retry tests use.
var fixedNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// sleeper records the waits and returns at once.
type sleeper struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (s *sleeper) sleep(_ context.Context, d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waits = append(s.waits, d)
	return nil
}

func (s *sleeper) got() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.waits...)
}

func retryClient(o ClientOptions) (*Client, *sleeper) {
	s := &sleeper{}
	o.Sleep = s.sleep
	o.Now = func() time.Time { return fixedNow }
	return plainClient(o), s
}

// script answers each request with the next step: a status and headers. The
// last step repeats.
type step struct {
	status int
	header map[string]string
	body   string
}

func scripted(steps ...step) (*httptest.Server, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		if i >= len(steps) {
			i = len(steps) - 1
		}
		st := steps[i]
		for k, v := range st.header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(st.status)
		_, _ = io.WriteString(w, st.body)
	}))
	return srv, &n
}

func wantWaits(t *testing.T, s *sleeper, want ...time.Duration) {
	t.Helper()
	got := s.got()
	if len(got) != len(want) {
		t.Fatalf("waits %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("waits %v, want %v", got, want)
		}
	}
}

func TestClient_RetriesWhenBusy(t *testing.T) {
	srv, n := scripted(step{429, map[string]string{"Retry-After": "7"}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	resp, err := get(c, srv.URL+"/x")
	if err != nil || resp.Status != 200 {
		t.Fatalf("got %v", err)
	}
	wantWaits(t, s, 7*time.Second)
	eps := c.Interactions().Endpoints()
	if len(eps) != 1 || eps[0].Requests != 2 || eps[0].Retries != 1 || n.Load() != 2 {
		t.Fatalf("log %+v", eps)
	}
	if eps[0].Statuses[429] != 1 || eps[0].Statuses[200] != 1 {
		t.Fatalf("statuses %+v", eps[0].Statuses)
	}
}

func TestClient_RetryAfterDate(t *testing.T) {
	date := fixedNow.Add(30 * time.Second).UTC().Format(http.TimeFormat)
	srv, _ := scripted(step{429, map[string]string{"Retry-After": date}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, 30*time.Second)
}

func TestClient_OktaReset(t *testing.T) {
	reset := strconv.FormatInt(fixedNow.Add(10*time.Second).Unix(), 10)
	srv, _ := scripted(step{429, map[string]string{"X-Rate-Limit-Reset": reset}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, 11*time.Second)
}

func TestClient_BackoffWithoutHeader(t *testing.T) {
	srv, _ := scripted(step{503, nil, ""}, step{503, nil, ""}, step{503, nil, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, 2*time.Second, 4*time.Second, 8*time.Second)
}

func TestClient_WaitIsCapped(t *testing.T) {
	srv, _ := scripted(step{429, map[string]string{"Retry-After": "3600"}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, MaxWait)
}

func TestClient_WaitHasAFloor(t *testing.T) {
	srv, _ := scripted(step{429, map[string]string{"Retry-After": "0"}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, time.Second)
}

func TestClient_GivesUpAfterRetries(t *testing.T) {
	srv, n := scripted(step{429, nil, ""})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	resp, err := get(c, srv.URL+"/x")
	if n.Load() != int32(MaxRetries+1) {
		t.Fatalf("server saw %d requests", n.Load())
	}
	if len(s.got()) != MaxRetries {
		t.Fatalf("waits %v", s.got())
	}
	if resp == nil || resp.Status != 429 {
		t.Fatal("the last response should come back")
	}
	var ae *APIError
	if !errors.As(err, &ae) || ProblemOf(err).Code != CodeRateLimited {
		t.Fatalf("got %v", err)
	}
}

func TestClient_NoWaitPastTheDeadline(t *testing.T) {
	srv, n := scripted(step{429, map[string]string{"Retry-After": "30"}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := c.Do(ctx, func() (*Request, error) { return &Request{URL: srv.URL + "/x", Template: "/x"}, nil })
	if !IsStatus(err, 429) {
		t.Fatalf("got %v", err)
	}
	if len(s.got()) != 0 || n.Load() != 1 {
		t.Fatalf("waited %v, server saw %d", s.got(), n.Load())
	}
}

func TestClient_SleepEndingEarlyReturnsItsError(t *testing.T) {
	srv, n := scripted(step{429, nil, ""}, step{200, nil, "{}"})
	defer srv.Close()
	stop := errors.New("stopped")
	c := plainClient(ClientOptions{
		Now:   func() time.Time { return fixedNow },
		Sleep: func(context.Context, time.Duration) error { return stop },
	})
	if _, err := get(c, srv.URL+"/x"); !errors.Is(err, stop) || n.Load() != 1 {
		t.Fatalf("got %v after %d requests", err, n.Load())
	}
}

func TestClient_BusyCodeRetries(t *testing.T) {
	srv, n := scripted(step{403, nil, `{"error":{"errors":[{"reason":"rateLimitExceeded"}]}}`}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 || len(s.got()) != 1 {
		t.Fatalf("requests %d waits %v", n.Load(), s.got())
	}
}

func TestClient_OtherRefusalsAreNotRetried(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 500, 302} {
		srv, n := scripted(step{status, nil, ""}, step{200, nil, "{}"})
		c, s := retryClient(ClientOptions{})
		_, _ = get(c, srv.URL+"/x")
		srv.Close()
		if n.Load() != 1 || len(s.got()) != 0 {
			t.Errorf("status %d: %d requests, waits %v", status, n.Load(), s.got())
		}
	}
}

func apiGet(c *Client, rawURL, api string) error {
	_, err := c.Do(context.Background(), func() (*Request, error) {
		return &Request{URL: rawURL, Template: "/x", API: api}, nil
	})
	return err
}

func TestClient_BudgetStopsRequests(t *testing.T) {
	srv, n := scripted(step{200, nil, "{}"})
	defer srv.Close()
	c, _ := retryClient(ClientOptions{Budgets: []Budget{{API: "graph", Requests: 2}}})
	for i := 0; i < 2; i++ {
		if err := apiGet(c, srv.URL+"/x", "graph"); err != nil {
			t.Fatal(err)
		}
	}
	err := apiGet(c, srv.URL+"/x", "graph")
	if !errors.Is(err, ErrBudgetSpent) {
		t.Fatalf("got %v", err)
	}
	if ProblemOf(err).Code != CodeRateLimited {
		t.Fatalf("problem %+v", ProblemOf(err))
	}
	if n.Load() != 2 {
		t.Fatalf("server saw %d requests", n.Load())
	}
	if err := apiGet(c, srv.URL+"/x", ""); err != nil {
		t.Fatalf("another API should still go: %v", err)
	}
	eps := c.Interactions().Endpoints()
	if len(eps) != 1 || eps[0].Requests != 3 || eps[0].Codes["budget_spent"] != 1 {
		t.Fatalf("log %+v", eps)
	}
}

func TestClient_DefaultBudget(t *testing.T) {
	c, _ := retryClient(ClientOptions{})
	sent := 0
	for c.shared.take(&Request{API: "anything"}) {
		sent++
	}
	if sent != DefaultBudget || DefaultBudget != 10000 {
		t.Fatalf("sent %d", sent)
	}
}

func TestClient_RetriesCountAgainstTheBudget(t *testing.T) {
	srv, n := scripted(step{429, nil, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, _ := retryClient(ClientOptions{Budgets: []Budget{{API: "graph", Requests: 1}}})
	err := apiGet(c, srv.URL+"/x", "graph")
	if !errors.Is(err, ErrBudgetSpent) {
		t.Fatalf("got %v", err)
	}
	if n.Load() != 1 {
		t.Fatalf("server saw %d requests", n.Load())
	}
}

func TestClient_CopiesShareBudgetAndLog(t *testing.T) {
	srv, n := scripted(step{200, nil, "{}"})
	defer srv.Close()
	c, _ := retryClient(ClientOptions{Budgets: []Budget{{API: "graph", Requests: 2}}})
	d := c.WithDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	})
	r := c.WithRoots(x509.NewCertPool())
	for _, cl := range []*Client{c, d} {
		if err := apiGet(cl, srv.URL+"/x", "graph"); err != nil {
			t.Fatal(err)
		}
	}
	if err := apiGet(r, srv.URL+"/x", "graph"); !errors.Is(err, ErrBudgetSpent) {
		t.Fatalf("a copy should share the budget: %v", err)
	}
	if n.Load() != 2 || r.Interactions() != c.Interactions() || d.Interactions() != c.Interactions() {
		t.Fatal("copies should share the log")
	}
	if eps := c.Interactions().Endpoints(); len(eps) != 1 || eps[0].Requests != 2 {
		t.Fatalf("log %+v", eps)
	}
}

func TestClient_NilRequestIsAnError(t *testing.T) {
	c := plainClient(ClientOptions{})
	_, err := c.Do(context.Background(), func() (*Request, error) { return nil, nil })
	if err == nil {
		t.Fatal("want an error")
	}
}

func TestClient_BuildsAgainForEachTry(t *testing.T) {
	srv, _ := scripted(step{429, nil, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, _ := retryClient(ClientOptions{})
	builds := 0
	_, err := c.Do(context.Background(), func() (*Request, error) {
		builds++
		return &Request{URL: srv.URL + "/x", Template: "/x"}, nil
	})
	if err != nil || builds != 2 {
		t.Fatalf("builds %d, err %v", builds, err)
	}
}

func TestClient_RecordsOwnCodes(t *testing.T) {
	srv, _ := scripted(step{302, map[string]string{"Location": "/y"}, ""})
	defer srv.Close()
	c, _ := retryClient(ClientOptions{MaxBody: 4})
	_, _ = get(c, srv.URL+"/x")
	big, _ := scripted(step{200, nil, strings.Repeat("a", 50)})
	defer big.Close()
	_, _ = get(c, big.URL+"/x")
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	_, _ = get(c, dead.URL+"/x")
	e := c.Interactions().Endpoints()[0]
	if e.Codes["redirect_refused"] != 1 || e.Codes["too_large"] != 1 || e.Codes["unreachable"] != 1 {
		t.Fatalf("codes %+v", e.Codes)
	}
	if e.Statuses[302] != 1 || e.Statuses[0] != 2 {
		t.Fatalf("statuses %+v", e.Statuses)
	}
}

func TestClient_HugeRetryAfterIsCapped(t *testing.T) {
	for _, ra := range []string{"10000000000", "9223372036854775807"} {
		srv, _ := scripted(step{429, map[string]string{"Retry-After": ra}, ""}, step{200, nil, "{}"})
		c, s := retryClient(ClientOptions{})
		if _, err := get(c, srv.URL+"/x"); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		wantWaits(t, s, MaxWait)
	}
	srv, _ := scripted(step{429, map[string]string{"X-Rate-Limit-Reset": "9223372036854775807"}, ""}, step{200, nil, "{}"})
	defer srv.Close()
	c, s := retryClient(ClientOptions{})
	if _, err := get(c, srv.URL+"/x"); err != nil {
		t.Fatal(err)
	}
	wantWaits(t, s, MaxWait)
}

func TestMissingScope_CredentialLooking(t *testing.T) {
	if s := missingScope(`Bearer error="insufficient_scope", scope="` + planted() + `"`); s != "a scope" {
		t.Errorf("scope %q", s)
	}
}

func TestBaseTransport_TakesAnyDefault(t *testing.T) {
	for name, rt := range map[string]http.RoundTripper{
		"standard": http.DefaultTransport,
		"replaced": http.NewFileTransport(http.Dir(t.TempDir())),
	} {
		got := baseTransport(rt)
		if got == nil || got == http.DefaultTransport {
			t.Fatalf("%s: want a new transport", name)
		}
		if got.TLSClientConfig == nil || got.TLSClientConfig.MinVersion != tls.VersionTLS12 {
			t.Errorf("%s: TLS floor not set", name)
		}
		if got.Proxy == nil || got.DialContext == nil {
			t.Errorf("%s: missing standard settings", name)
		}
	}
}
