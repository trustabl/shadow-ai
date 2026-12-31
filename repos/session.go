package repos

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// orgRepo is one repository a provider listed.
type orgRepo struct {
	// Name is host/path, such as github.com/acme/tools.
	Name string
	// Org is the organization as it was given in the orgs setting.
	Org string
	// Branch is the default branch.
	Branch string
	// Clone is the clone address. The provider builds it, never takes it from
	// an answer, and it holds no credential.
	Clone string
	// Bytes is the size the provider reports, or 0 when it does not say.
	Bytes int64
	// LooksForSecrets is true when the provider says it scans the repo for
	// secrets.
	LooksForSecrets bool
	// ref is the host's own handle for API calls, in a form the provider
	// picks, such as <project id>/<repo id>.
	ref string
}

// listing is what listing an organization gave.
type listing struct {
	Repos []orgRepo
	// Records counts every repository record read, kept or not.
	Records int
	// Unnamed counts records that had no usable name.
	Unnamed int
}

// host is one code host opened for one pass.
type host interface {
	// repos lists the organization's repositories. On an error it returns what
	// it read before the error.
	repos(ctx context.Context, org string) (listing, error)
	// paths lists the file paths of a repository. The bool is true when the
	// list is whole.
	paths(ctx context.Context, r orgRepo) ([]string, bool, error)
	// file reads one file.
	file(ctx context.Context, r orgRepo, p string) ([]byte, error)
	// gitAuth gives the value of the Authorization header git sends.
	gitAuth(ctx context.Context, r orgRepo) (string, error)
	// forget drops every credential the host holds.
	forget()
}

// orgReader is a host that can say more about an organization than what its
// repos hold.
type orgReader interface {
	// readOrg reads it and adds it to out. l is the organization's repos. What it
	// may not read is a named gap: nothing it does fails the pass.
	readOrg(ctx context.Context, org string, l listing, in connector.Input, out *connector.Output)
	// orgGaps names what readOrg reads, for an organization the pass did not
	// get to.
	orgGaps() []string
}

// provider is what one code host adds to the shared connector.
type provider struct {
	id, name string
	spec     connector.Spec
	probes   []connector.Probe
	gaps     []string
	sideGaps []string         // gaps that leave every agent the pass lists as it is
	tested   connector.Tested // its live check; the zero value is untested
	// loginPerOrg says a login can belong to one organization, so that another
	// refuses it. A refused login then ends the work on that organization, not
	// the pass.
	loginPerOrg bool
	open        func(in connector.Input, s *session) (host, error)
	detect      func(ctx context.Context, env connector.Env) (connector.Availability, error)
}

// session sends a pass's requests and keeps to the provider's rate limit.
type session struct {
	client *connector.Client
	api    string
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error
	log    *slog.Logger
	pace   pacer
}

const (
	// paceReserve is how many requests are left when waiting for the reset
	// begins.
	paceReserve = 25
	// maxLongWaits is how many times one call waits out a refusal.
	maxLongWaits = 3
	// sesMaxBackoff is the longest wait when a refusal names none.
	sesMaxBackoff = 15 * time.Minute
	// sesMaxRetryAfter keeps a huge Retry-After from overflowing.
	sesMaxRetryAfter = 24 * time.Hour
)

// newSession makes a session that sends through in.Client and counts against
// the budget named api. A nil now is time.Now. A nil sleep waits on a timer
// and returns early when ctx ends.
func newSession(in connector.Input, api string, now func() time.Time, sleep func(context.Context, time.Duration) error) *session {
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = sesSleep
	}
	log := in.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &session{client: in.Client, api: api, now: now, sleep: sleep, log: log}
}

func sesSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// do sends the request build makes. It waits when the rate-limit headers say
// the limit is nearly spent, and waits out a refusal that names a wait, at most
// maxLongWaits times. It never waits past the deadline of ctx. A request with
// no API gets the session's. It is for one caller at a time.
func (s *session) do(ctx context.Context, build func() (*connector.Request, error)) (*connector.Response, error) {
	waits := 0
	for {
		if err := s.hold(ctx, s.pace.wait(s.now())); err != nil {
			return nil, err
		}
		s.pace = pacer{}
		resp, err := s.client.Do(ctx, func() (*connector.Request, error) {
			r, err := build()
			if err != nil || r == nil {
				return r, err
			}
			if r.API == "" {
				cp := *r
				cp.API = s.api
				r = &cp
			}
			return r, nil
		})
		if resp != nil {
			s.pace.observe(resp.Header)
		}
		var ae *connector.APIError
		if err == nil || resp == nil || !errors.As(err, &ae) || !sesNamesWait(ae, resp.Header) || waits >= maxLongWaits {
			return resp, err
		}
		wait := s.refusalWait(resp.Header, waits)
		waits++
		if err := s.hold(ctx, wait); err != nil {
			return resp, err
		}
		s.pace = pacer{}
	}
}

// hold waits d, unless that would outlast the deadline of ctx.
func (s *session) hold(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if dl, ok := ctx.Deadline(); ok && d > time.Until(dl) {
		return connector.Problemf(connector.CodeRateLimited, "the provider's rate limit would outlast the pass")
	}
	s.log.Debug("waiting for the rate limit", "seconds", int(d.Seconds()))
	return s.sleep(ctx, d)
}

// sesNamesWait reports whether a refusal is a rate limit that is worth
// waiting out.
func sesNamesWait(ae *connector.APIError, h http.Header) bool {
	switch ae.Status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return h.Get("Retry-After") != "" || strings.TrimSpace(h.Get("X-RateLimit-Remaining")) == "0"
	}
	return false
}

// refusalWait is how long to wait after the n-th refusal (counting from 0):
// Retry-After, else the reset time plus a second, else a minute, doubling.
func (s *session) refusalWait(h http.Header, n int) time.Duration {
	if ra := strings.TrimSpace(h.Get("Retry-After")); ra != "" {
		if secs, err := strconv.ParseInt(ra, 10, 64); err == nil {
			return min(time.Duration(max(secs, 1))*time.Second, sesMaxRetryAfter)
		}
		if t, err := http.ParseTime(ra); err == nil {
			return min(max(t.Sub(s.now()), time.Second), sesMaxRetryAfter)
		}
	}
	var p pacer
	p.observe(h)
	if p.reset.After(s.now()) {
		return min(p.reset.Sub(s.now())+time.Second, sesMaxRetryAfter)
	}
	return min(time.Minute<<uint(n), sesMaxBackoff)
}

// getJSON sends r and decodes the JSON answer into out.
func (s *session) getJSON(ctx context.Context, r connector.Request, out any) (*connector.Response, error) {
	resp, err := s.do(ctx, func() (*connector.Request, error) { return &r, nil })
	if err != nil {
		return resp, err
	}
	return resp, resp.JSON(out)
}

// pacer remembers the rate-limit headers of the last answer.
type pacer struct {
	remaining int
	reset     time.Time
	known     bool
}

// observe reads the rate-limit headers: X-RateLimit-* first, else
// RateLimit-*. The reset is in Unix seconds. Headers that do not parse leave
// the pacer as it was.
func (p *pacer) observe(h http.Header) {
	for _, names := range [][2]string{
		{"X-RateLimit-Remaining", "X-RateLimit-Reset"},
		{"RateLimit-Remaining", "RateLimit-Reset"},
	} {
		rem, err1 := strconv.Atoi(strings.TrimSpace(h.Get(names[0])))
		secs, err2 := strconv.ParseInt(strings.TrimSpace(h.Get(names[1])), 10, 64)
		if err1 != nil || err2 != nil || secs < 0 || secs > 1<<40 {
			continue
		}
		p.remaining, p.reset, p.known = rem, time.Unix(secs, 0), true
		return
	}
}

// wait is how long to wait before the next request: until the reset plus a
// second when paceReserve or fewer requests are left, else 0.
func (p *pacer) wait(now time.Time) time.Duration {
	if !p.known || p.remaining > paceReserve || !p.reset.After(now) {
		return 0
	}
	return p.reset.Sub(now) + time.Second
}

// escapePath escapes each /-separated segment of p.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// hostOf is the lowercase host name of an address, without a port, or "".
func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

const sesBadURL = "must be an https address with no path"

// checkBaseURL is a Field.Check for an address setting: https with a host and
// no path (but /), query, fragment or user information.
func checkBaseURL(v string) string {
	if strings.ContainsAny(v, "?#") {
		return sesBadURL
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return sesBadURL
	}
	return ""
}

// checkMaxRepos is a Field.Check for max_repos.
func checkMaxRepos(v string) string {
	const bad = "must be a whole number from 1 to 100000"
	if v == "" || len(v) > 6 {
		return bad
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return bad
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 100000 {
		return bad
	}
	return ""
}

// orgsField is the orgs setting.
func orgsField(check func(string) string) connector.Field {
	return connector.Field{Name: "orgs", Required: true, List: true, Check: check}
}

// maxReposField is the max_repos setting.
func maxReposField() connector.Field {
	return connector.Field{Name: "max_repos", Check: checkMaxRepos}
}

// urlField is the url setting, for a self-hosted provider. Left out, it means public.
// here gives the server that this machine is set up for.
func urlField(public string, here func(context.Context, connector.Env) (address, elsewhere string)) connector.Field {
	return connector.Field{Name: "url", Check: checkBaseURL, Default: public, Here: here}
}

// addressOf is the address that v names: a URL, or a host with or without a port and a
// path. User information is left out. It is "https://" for what is none.
func addressOf(v string) string {
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	u, err := url.Parse(v)
	if err != nil {
		return "https://"
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/")
}

// elsewhere returns the first of these variables that names another server than the
// hosts in here, or "". Each holds the server of a CI job, or the one that another tool
// sends the same token to: a host, a URL of the server or of its API, or the address of
// a repo there.
func elsewhere(env connector.Env, here []string, names ...string) string {
	for _, name := range names {
		v, _ := env.Getenv(name)
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(here, remoteHost(v)) {
			return name
		}
	}
	return ""
}

// notBorrowed is Detect's note on the token in a variable that may be for another server.
func notBorrowed(variable, since string) string {
	return "the token in " + variable + " is not used, since " + since
}

// bearer is an Authorization value for a token.
func bearer(token string) string { return "Bearer " + token }

// basicAuth is an Authorization value for a user and a secret.
func basicAuth(user, secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+secret))
}

// checkToken is a Field.Check for a token: 1 to 4096 bytes, no space, tab or
// control character. It never repeats the value.
func checkToken(v string) string {
	const bad = "must be one line with no spaces"
	if len(v) == 0 || len(v) > 4096 {
		return bad
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= 0x20 || v[i] == 0x7f {
			return bad
		}
	}
	return ""
}

// firstVar is the first of the named variables that is set to a value that
// passes checkToken, and its name.
func firstVar(env connector.Env, names ...string) (value, name string) {
	for _, n := range names {
		v, ok := env.Getenv(n)
		if !ok {
			continue
		}
		if v = strings.TrimSpace(v); checkToken(v) == "" {
			return v, n
		}
	}
	return "", ""
}

// commandLine runs a program and returns what it prints, trimmed. It is "" and no error
// when the program is not on PATH.
func commandLine(ctx context.Context, env connector.Env, name string, args ...string) (string, error) {
	if _, ok := env.LookPath(name); !ok || env.Commands == nil {
		return "", nil
	}
	out, err := env.Commands(ctx, name, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// commandToken is commandLine for a program that prints a token. The value must pass
// checkToken.
func commandToken(ctx context.Context, env connector.Env, name string, args ...string) (string, bool) {
	v, err := commandLine(ctx, env, name, args...)
	if err != nil || checkToken(v) != "" {
		return "", false
	}
	return v, true
}

// sortRepos orders repos by Name and drops a repeated name, keeping the first.
// It returns how many it dropped.
func sortRepos(repos []orgRepo) ([]orgRepo, int) {
	out := slices.Clone(repos)
	slices.SortStableFunc(out, func(a, b orgRepo) int { return strings.Compare(a.Name, b.Name) })
	out = slices.CompactFunc(out, func(a, b orgRepo) bool { return a.Name == b.Name })
	return out, len(repos) - len(out)
}
