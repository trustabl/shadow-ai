package connector

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limits on what a provider may send back.
const (
	// DefaultRequestTimeout bounds one request.
	DefaultRequestTimeout = 60 * time.Second
	// DefaultMaxBody bounds one response body. A page of a thousand log events
	// is a few MiB.
	DefaultMaxBody = 32 << 20
	// MaxRetries is how many times a busy answer is tried again.
	MaxRetries = 3
	// MaxWait is the longest wait before a retry.
	MaxWait = 60 * time.Second
	// DefaultBudget is the requests per pass an API gets when its connector
	// declares no budget for it.
	DefaultBudget = 10000
	// minWait is the shortest wait before a retry.
	minWait = time.Second
)

// ErrBudgetSpent is returned, wrapped with the API's name, when a pass has used
// all the requests its budget allows an API.
var ErrBudgetSpent = errors.New("the pass's request budget is spent")

// ClientOptions sets up a Client.
type ClientOptions struct {
	// Timeout bounds one request. Zero means DefaultRequestTimeout.
	Timeout time.Duration
	// MaxBody bounds one response body. Zero means DefaultMaxBody.
	MaxBody int64
	// AllowPlainHTTP lets a request use http. A real provider is always https,
	// and plain HTTP would send a credential in the clear. It is for tests and
	// stand-in servers.
	AllowPlainHTTP bool
	// Transport sends the requests. Nil means one shared transport that needs
	// TLS 1.2 at least and uses the proxy the environment names.
	Transport http.RoundTripper
	// Heard, when set, is given the body of every answer. It may not keep it: an
	// answer can hold a token. A run also gives it whom the code of a repo names.
	Heard func(body []byte)
	// Budgets cap the requests per API for the life of the client.
	Budgets []Budget
	// MaxRequests caps the requests to each server, and MaxServers times that caps the
	// requests to each API, also below its budget. A request that signs in is not
	// counted. Zero means that only the budgets count.
	MaxRequests int
	// Log gets one line per event. Nil discards them.
	Log *slog.Logger
	// Sleep waits, and returns early when ctx ends. Nil waits for real. Tests
	// replace it.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now tells the time. Nil is time.Now. Tests replace it.
	Now func() time.Time
}

// Client sends a connector's requests. It follows no redirect, reads at most
// MaxBody of a response, and turns a refusal into an APIError that holds the
// status and the provider's error code and nothing else: no body, no URL and no
// header but the scope a refusal names.
type Client struct {
	http           *http.Client
	timeout        time.Duration
	maxBody        int64
	heard          func(body []byte)
	allowPlainHTTP bool
	only           *string
	shared         *sharedState
	log            *slog.Logger
	sleep          func(ctx context.Context, d time.Duration) error
	now            func() time.Time
}

var (
	defaultTransportOnce sync.Once
	defaultTransport     *http.Transport
)

// sharedState is what a client and its copies share: the request budgets and the
// interaction log. It sits behind a pointer so a copy draws on the same budgets
// and writes to the same log.
type sharedState struct {
	mu     sync.Mutex
	limits map[string]int
	most   int
	used   map[string]int
	reads  map[string]int // used, without the requests that sign in, by API and by server
	log    *InteractionLog
}

// take counts one request against api's budget, and reports whether there was
// one left.
func (s *sharedState) take(r *Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit, ok := s.limits[r.API]
	if !ok {
		limit = DefaultBudget
	}
	if s.used[r.API] >= limit {
		return false
	}
	if s.most > 0 && !r.SignIn {
		server := r.API + " "
		if u, err := url.Parse(r.URL); err == nil {
			server += u.Host
		}
		if s.reads[server] >= s.most || s.reads[r.API] >= MaxServers*s.most {
			return false
		}
		s.reads[server]++
		s.reads[r.API]++
	}
	s.used[r.API]++
	return true
}

// Interactions is the log of what this client, and its copies, sent.
func (c *Client) Interactions() *InteractionLog { return c.shared.log }

// sharedTransport is the transport every client without one of its own uses, so
// connections are reused across passes.
func sharedTransport() *http.Transport {
	defaultTransportOnce.Do(func() { defaultTransport = baseTransport(http.DefaultTransport) })
	return defaultTransport
}

// baseTransport is a copy of rt that asks for TLS 1.2 at least. A program may
// have replaced the default transport with one of its own kind; then the copy
// starts from the standard library's settings instead.
func baseTransport(rt http.RoundTripper) *http.Transport {
	var t *http.Transport
	if std, ok := rt.(*http.Transport); ok {
		t = std.Clone()
	} else {
		t = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
		}
	}
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return t
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// NewClient returns a client set up by o.
func NewClient(o ClientOptions) *Client {
	c := &Client{
		timeout:        o.Timeout,
		maxBody:        o.MaxBody,
		heard:          o.Heard,
		allowPlainHTTP: o.AllowPlainHTTP,
		shared:         &sharedState{limits: map[string]int{}, most: o.MaxRequests, used: map[string]int{}, reads: map[string]int{}, log: &InteractionLog{}},
		log:            o.Log,
		sleep:          o.Sleep,
		now:            o.Now,
	}
	for _, b := range o.Budgets {
		c.shared.limits[b.API] = b.Requests
	}
	if c.timeout <= 0 {
		c.timeout = DefaultRequestTimeout
	}
	if c.maxBody <= 0 {
		c.maxBody = DefaultMaxBody
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	if c.sleep == nil {
		c.sleep = sleepCtx
	}
	if c.now == nil {
		c.now = time.Now
	}
	var rt http.RoundTripper = o.Transport
	if rt == nil {
		rt = sharedTransport()
	}
	c.http = c.newHTTP(rt)
	return c
}

func (c *Client) newHTTP(rt http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: rt,
		Timeout:   c.timeout,
		// A redirect is never followed. The caller reads the answer and
		// decides.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// WithRoots returns a copy that trusts the given roots alone, such as a private
// authority's. It replaces any Transport given in the options.
func (c *Client) WithRoots(roots *x509.CertPool) *Client { return c.WithTLS(roots, nil) }

// WithTLS returns a copy that trusts roots (nil means the system's) and
// presents certs to a server that asks for a client certificate, such as a
// cluster's API server. It replaces any Transport given in the options.
func (c *Client) WithTLS(roots *x509.CertPool, certs []tls.Certificate) *Client {
	t := sharedTransport().Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: roots, Certificates: certs, MinVersion: tls.VersionTLS12}
	cp := *c
	cp.http = c.newHTTP(t)
	return &cp
}

// WithDialer returns a copy whose connections are all made by dial, such as a
// dialer that refuses some addresses. It uses no proxy, so the address dialled
// is the host's own. It replaces any Transport given in the options.
func (c *Client) WithDialer(dial func(ctx context.Context, network, addr string) (net.Conn, error)) *Client {
	t := sharedTransport().Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	t.Proxy = nil
	t.DialContext = dial
	cp := *c
	cp.http = c.newHTTP(t)
	return &cp
}

// OnlyTo returns a copy that sends requests to the scheme and host of address alone,
// and refuses every other one before anything is sent.
func (c *Client) OnlyTo(address string) *Client {
	address = strings.TrimSpace(address)
	cp := *c
	cp.only = &address
	return &cp
}

// Request is one request.
type Request struct {
	// Method is the HTTP method. Empty means GET.
	Method string
	URL    string
	// Template is the path with its ids written {id}, such as
	// /api/v1/apps/{id}/grants. Errors and the interaction log name it. When it
	// is empty or not a plain path, every segment of the real path is written {}.
	Template string
	// API names the budget this request counts against.
	API    string
	Header http.Header
	// Form, when set, is sent form-encoded, with Content-Type
	// application/x-www-form-urlencoded unless Header names another type.
	Form url.Values
	// JSON, when set, is sent with Content-Type application/json, unless
	// Header names another type.
	JSON []byte
	// MaxBody overrides the client's limit for this request.
	MaxBody int64
	// SignIn marks a request that gets a token for the credential, or asks whose it is.
	// Its answer does not say what the credential may read, so a trial neither counts it
	// nor goes by it.
	SignIn bool
}

// Response is a response whose body was read in full.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// JSON decodes the body into out.
func (r *Response) JSON(out any) error {
	if err := json.Unmarshal(r.Body, out); err != nil {
		return Problemf(CodeProviderError, "the provider's answer was not the JSON its API documents")
	}
	return nil
}

// Do builds a request and sends it, and tries again, up to MaxRetries times,
// when the provider says it is busy. build runs before each try, so a signed
// request is signed afresh. A 2xx answer is the Response. Any other status is an
// *APIError, returned together with the Response.
func (c *Client) Do(ctx context.Context, build func() (*Request, error)) (*Response, error) {
	for try := 1; ; try++ {
		r, err := build()
		if err != nil {
			return nil, err
		}
		if r == nil {
			return nil, Problemf(CodeProviderError, "the connector built no request")
		}
		method := r.Method
		if method == "" {
			method = http.MethodGet
		}
		template := templateOf(r.Template, r.URL)
		if err := c.checkURL(r.URL); err != nil {
			return nil, err
		}
		if !c.shared.take(r) {
			c.shared.log.recordCode(method, template, "budget_spent")
			return nil, fmt.Errorf("api %q: %w", r.API, ErrBudgetSpent)
		}
		started := time.Now()
		resp, code, err := c.send(ctx, r, method, template)
		took := time.Since(started)
		status := 0
		if resp != nil {
			status = resp.Status
		}
		c.shared.log.record(method, template, r.SignIn, status, code, took, try > 1)
		c.log.LogAttrs(ctx, slog.LevelDebug, "request",
			slog.String("method", method), slog.String("path", template),
			slog.Int("status", status), slog.Int("try", try),
			slog.Int64("duration_ms", took.Milliseconds()), slog.String("code", code))
		var ae *APIError
		if err == nil || !errors.As(err, &ae) || !busy(ae) || try > MaxRetries {
			return resp, err
		}
		wait := c.waitFor(resp.Header, try)
		if dl, ok := ctx.Deadline(); ok && time.Now().Add(wait).After(dl) {
			return resp, err
		}
		if serr := c.sleep(ctx, wait); serr != nil {
			return resp, serr
		}
	}
}

// busy reports whether a refusal means slow down and try again.
func busy(e *APIError) bool {
	switch e.Status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return busyCodes[e.Code]
}

// waitFor is how long to wait before try number try+1: Retry-After (seconds or
// a date), else Okta's reset time plus a second, else 2s, 4s, 8s. It is kept
// within one second and MaxWait.
func (c *Client) waitFor(h http.Header, try int) time.Duration {
	var wait time.Duration
	if ra := strings.TrimSpace(h.Get("Retry-After")); ra != "" {
		if secs, err := strconv.ParseInt(ra, 10, 64); err == nil {
			wait = clampSeconds(secs)
		} else if t, err := http.ParseTime(ra); err == nil {
			wait = t.Sub(c.now())
		}
	} else if reset := strings.TrimSpace(h.Get("X-Rate-Limit-Reset")); reset != "" {
		if secs, err := strconv.ParseInt(reset, 10, 64); err == nil {
			// An instant far past the cap is just the cap. The test comes
			// first so the arithmetic below cannot overflow.
			now := c.now().Unix()
			switch {
			case secs > now+int64(MaxWait/time.Second):
				wait = MaxWait
			case secs < now:
				wait = minWait
			default:
				wait = time.Unix(secs, 0).Sub(c.now()) + time.Second
			}
		}
	}
	if wait == 0 && h.Get("Retry-After") == "" && h.Get("X-Rate-Limit-Reset") == "" {
		wait = time.Second << uint(try)
	}
	return min(max(wait, minWait), MaxWait)
}

// clampSeconds turns a count of seconds into a wait without overflowing: more
// than MaxWait is MaxWait, and less than zero is the minimum wait.
func clampSeconds(secs int64) time.Duration {
	switch {
	case secs > int64(MaxWait/time.Second):
		return MaxWait
	case secs < 0:
		return minWait
	}
	return time.Duration(secs) * time.Second
}

// GetJSON sends r and decodes the JSON answer into out.
func (c *Client) GetJSON(ctx context.Context, r Request, out any) (*Response, error) {
	resp, err := c.Do(ctx, func() (*Request, error) { return &r, nil })
	if err != nil {
		return resp, err
	}
	return resp, resp.JSON(out)
}

// send sends r once. The string is the client's own code for what went wrong,
// or the provider's, or "".
func (c *Client) send(ctx context.Context, r *Request, method, template string) (*Response, string, error) {
	var body io.Reader
	switch {
	case r.Form != nil:
		body = strings.NewReader(r.Form.Encode())
	case r.JSON != nil:
		body = bytes.NewReader(r.JSON)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.URL, body)
	if err != nil {
		return nil, CodeUnreachable, Problemf(CodeUnreachable, "the request could not be made")
	}
	for k, vs := range r.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if r.Form != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if r.JSON != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		// The error names the URL, which can hold a cursor or a token. Only
		// its kind goes further.
		return nil, CodeUnreachable, transportProblem(err)
	}
	defer resp.Body.Close()
	limit := c.maxBody
	if r.MaxBody > 0 {
		limit = r.MaxBody
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, CodeUnreachable, transportProblem(err)
	}
	if int64(len(data)) > limit {
		return nil, "too_large", Problemf(CodeProviderError, "the provider's answer was larger than the limit")
	}
	if c.heard != nil {
		c.heard(data)
	}
	out := &Response{Status: resp.StatusCode, Header: resp.Header, Body: data}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return out, "", nil
	}
	ae := &APIError{Method: method, Template: template, Status: resp.StatusCode}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		ae.Code = "redirect_refused"
		return out, ae.Code, ae
	}
	ae.Code = errorCode(data)
	ae.Scope = missingScope(resp.Header.Get("WWW-Authenticate"))
	return out, ae.Code, ae
}

// checkURL refuses a URL before anything is sent. The reason is named, the URL
// never is.
func (c *Client) checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return Problemf(CodeUnreachable, "the request was not sent: the URL does not parse")
	}
	if !u.IsAbs() || u.Host == "" {
		return Problemf(CodeUnreachable, "the request was not sent: the URL is not absolute")
	}
	if u.User != nil {
		return Problemf(CodeUnreachable, "the request was not sent: the URL holds user information")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && c.allowPlainHTTP:
	case u.Scheme == "http":
		return Problemf(CodeUnreachable, "the request was not sent: plain http is not allowed")
	default:
		return Problemf(CodeUnreachable, "the request was not sent: the URL scheme is not allowed")
	}
	if c.only != nil && !SameOrigin(*c.only, raw) {
		return Problemf(CodeUnreachable, "the request was not sent: it is for another address than the one that is set")
	}
	return nil
}

// transportProblem says what kind of transport error err is, and no more.
func transportProblem(err error) *Problem {
	var (
		unknown  x509.UnknownAuthorityError
		invalid  x509.CertificateInvalidError
		hostname x509.HostnameError
		verify   *tls.CertificateVerificationError
		record   tls.RecordHeaderError
		dns      *net.DNSError
		netErr   net.Error
	)
	switch {
	case errors.As(err, &unknown), errors.As(err, &invalid), errors.As(err, &hostname),
		errors.As(err, &verify), errors.As(err, &record):
		return Problemf(CodeUnreachable, "the provider's certificate is not trusted")
	case errors.As(err, &dns):
		return Problemf(CodeUnreachable, "the provider's host name could not be resolved")
	case errors.As(err, &netErr) && netErr.Timeout():
		return Problemf(CodeUnreachable, "the provider did not answer in time")
	}
	return Problemf(CodeUnreachable, "the provider could not be reached")
}

// templatePart is what a template may hold: letters, digits and the marks of a
// path, a placeholder or an id's own punctuation.
var templatePart = regexp.MustCompile(`^/[A-Za-z0-9._~{}:@/-]*$`)

// templateOf is the template to name in errors: the request's, if it is a plain
// path, else the real path with every segment written {}.
func templateOf(template, rawURL string) string {
	if template != "" && templatePart.MatchString(template) {
		return template
	}
	path := ""
	if u, err := url.Parse(rawURL); err == nil {
		path = u.Path
	}
	var segs []string
	for _, s := range strings.Split(path, "/") {
		if s != "" {
			segs = append(segs, "{}")
		}
	}
	return "/" + strings.Join(segs, "/")
}

// APIError is a provider's refusal: the status and the provider's own error
// code when the body names one in a form that cannot be a secret. Scope is the
// scope a refusal says the credential lacks, when the provider says so.
type APIError struct {
	Method   string
	Template string
	Status   int
	Code     string
	Scope    string
}

// Error words the refusal with the method, the template and the status.
func (e *APIError) Error() string {
	s := e.Method + " " + e.Template + ": the provider answered " + strconv.Itoa(e.Status)
	var parts []string
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Scope != "" {
		parts = append(parts, "needs "+e.Scope)
	}
	if len(parts) > 0 {
		s += " (" + strings.Join(parts, ", ") + ")"
	}
	return s
}

// busyCodes are refusals that mean slow down, whatever their status. Some
// providers answer a rate limit with a 403.
var busyCodes = map[string]bool{"userRateLimitExceeded": true, "rateLimitExceeded": true, "quotaExceeded": true}

// Problem words the refusal for a person.
func (e *APIError) Problem() *Problem {
	detail := e.detail()
	switch {
	case e.Status == http.StatusTooManyRequests || busyCodes[e.Code]:
		return Problemf(CodeRateLimited, "the provider asked to slow down (%s)", detail)
	case e.Status == http.StatusUnauthorized:
		return Problemf(CodeCredentialRefused, "the provider refused the credential (%s)", detail)
	case e.Status == http.StatusForbidden:
		return Problemf(CodeMissingPermission, "the credential lacks a permission (%s)", detail)
	case e.Status >= 300 && e.Status < 400:
		return Problemf(CodeProviderError, "the provider answered with a redirect, which is not followed")
	case e.Status >= 500:
		return Problemf(CodeProviderError, "the provider had an error (%s)", detail)
	}
	return Problemf(CodeProviderError, "the provider refused a request (%s)", detail)
}

func (e *APIError) detail() string {
	parts := []string{strconv.Itoa(e.Status)}
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Scope != "" {
		parts = append(parts, "needs "+e.Scope)
	}
	return strings.Join(parts, ", ")
}

// IsStatus reports whether err is a refusal with one of statuses.
func IsStatus(err error, statuses ...int) bool {
	var e *APIError
	if !errors.As(err, &e) {
		return false
	}
	for _, s := range statuses {
		if e.Status == s {
			return true
		}
	}
	return false
}

// CodeOf is the provider's error code of err, or "".
func CodeOf(err error) string {
	var e *APIError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// errorCodeShape is what a provider's error code looks like. Anything else in
// the field is not repeated, because a body can echo what was sent.
var errorCodeShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,79}$`)

// scopeShape is a scope name in a WWW-Authenticate header.
var scopeShape = regexp.MustCompile(`^[A-Za-z0-9_.:/ -]{1,200}$`)

var scopeInHeader = regexp.MustCompile(`scope="([^"]*)"`)

// SafeCode is code if it looks like a provider's error code, and "" otherwise.
func SafeCode(code string) string {
	if errorCodeShape.MatchString(code) && !looksLikeCredential(code) {
		return code
	}
	return ""
}

// errorCode finds the provider's error code in a body: an errorCode field, an
// OAuth error, a nested error.code, error.errors[0].reason, the reason in
// error.details or error.status, a top-level code, or the first errorCode of a
// list. It is kept only if it looks like a code.
func errorCode(body []byte) string {
	body = bytes.TrimSpace(body)
	var top struct {
		ErrorCode string          `json:"errorCode"`
		Error     json.RawMessage `json:"error"`
		Code      json.RawMessage `json:"code"`
	}
	if err := json.Unmarshal(body, &top); err != nil {
		var list []struct {
			ErrorCode string `json:"errorCode"`
		}
		if json.Unmarshal(body, &list) == nil && len(list) > 0 {
			return SafeCode(list[0].ErrorCode)
		}
		return ""
	}
	candidates := []string{top.ErrorCode}
	var s string
	if json.Unmarshal(top.Error, &s) == nil {
		candidates = append(candidates, s)
	}
	var nested struct {
		Code   json.RawMessage `json:"code"`
		Status string          `json:"status"`
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
		// Google's newer APIs say more than the status only here, in a
		// google.rpc.ErrorInfo.
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(top.Error, &nested) == nil {
		var code string
		if json.Unmarshal(nested.Code, &code) == nil {
			candidates = append(candidates, code)
		}
		if len(nested.Errors) > 0 {
			candidates = append(candidates, nested.Errors[0].Reason)
		}
		var details []struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(nested.Details, &details) == nil {
			for _, d := range details {
				candidates = append(candidates, d.Reason)
			}
		}
		candidates = append(candidates, nested.Status)
	}
	var code string
	if json.Unmarshal(top.Code, &code) == nil {
		candidates = append(candidates, code)
	}
	for _, c := range candidates {
		if SafeCode(c) != "" {
			return c
		}
	}
	return ""
}

// missingScope reads the scope a WWW-Authenticate header says the token lacks.
func missingScope(h string) string {
	if !strings.Contains(h, "insufficient_scope") {
		return ""
	}
	m := scopeInHeader.FindStringSubmatch(h)
	if m == nil || !scopeShape.MatchString(m[1]) || looksLikeCredential(m[1]) {
		return "a scope"
	}
	return m[1]
}

// BaseURL checks a configured base URL: https, or http when the client allows
// it, with no user information, query or fragment, and no trailing slash. The
// error never repeats the value.
func (c *Client) BaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, errors.New("the URL is not absolute")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && c.allowPlainHTTP:
	default:
		return nil, errors.New("the URL must use https")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the URL may not hold user information, a query or a fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// CheckAddresses says which setting holds a plain http address and why c would
// refuse it, or "" for both. Setup asks this before it keeps or uses a setting,
// so it never takes an address the run refuses. A nil c stands for a real one.
func (c *Client) CheckAddresses(spec Spec, settings map[string]string) (field, reason string) {
	if c != nil && c.allowPlainHTTP {
		return "", ""
	}
	for _, name := range spec.AddressSettings {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(settings[name])), "http://") {
			if spec.Ambient != "" {
				// There may be no credential to keep safe.
				return "settings." + name, "must start with https://, because a run reads over https only"
			}
			return "settings." + name, "must start with https://, because a credential is never sent over plain http"
		}
	}
	// An item of a list may be a server too: a host, a registry, or what follows
	// the id in <id>=<URL>. No list takes an http address for anything else.
	for _, f := range spec.Settings {
		if f.List && strings.Contains(strings.ToLower(settings[f.Name]), "http://") {
			return "settings." + f.Name, "must hold no http:// address, because a run reads over https only"
		}
	}
	return "", ""
}

// SameOrigin reports whether next is on base's scheme and host, with no user
// information. A paging link is followed only there, so the credential never
// goes anywhere else.
func SameOrigin(base, next string) bool {
	b, err := url.Parse(base)
	if err != nil {
		return false
	}
	n, err := url.Parse(next)
	if err != nil {
		return false
	}
	return n.Scheme == b.Scheme && strings.EqualFold(n.Host, b.Host) && n.User == nil
}

// NextLink reads the rel="next" URL of a Link header, or "".
func NextLink(h http.Header) string {
	for _, v := range h.Values("Link") {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if !strings.Contains(part, `rel="next"`) {
				continue
			}
			start, end := strings.Index(part, "<"), strings.Index(part, ">")
			if start >= 0 && end > start {
				return part[start+1 : end]
			}
		}
	}
	return ""
}

// PrivateAddress reports whether host is an IP address on loopback, a private
// network, link-local (the cloud metadata address) or unspecified. A name is
// not resolved: this catches an address written out.
func PrivateAddress(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified())
}
