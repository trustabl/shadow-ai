package agent365

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// maxPage bounds one Graph answer.
const maxPage = 8 << 20

// maxPages bounds the pages one list reads, whatever Graph's next links say.
const maxPages = 200

// The request budgets of the two hosts.
const (
	apiLogin = "entra-login"
	apiGraph = "graph"
)

// tokenSource gives a bearer token for Microsoft Graph.
type tokenSource interface {
	Token(ctx context.Context) (string, error)
}

// tokenFailure is a token that could not be had. It is told apart from a
// refusal by Graph itself, which only costs a gap.
type tokenFailure struct{ problem *connector.Problem }

func (e *tokenFailure) Error() string { return e.problem.Error() }
func (e *tokenFailure) Unwrap() error { return e.problem }

// clientCredentials is an app-only token from Microsoft Entra ID, kept until
// two minutes before it expires.
type clientCredentials struct {
	client   *connector.Client
	tokenURL string
	template string
	clientID string
	secret   string
	scope    string
	now      func() time.Time

	mu      sync.Mutex
	access  string
	expires time.Time
}

func (t *clientCredentials) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.access != "" && t.now().Before(t.expires.Add(-2*time.Minute)) {
		return t.access, nil
	}
	form := url.Values{"client_id": {t.clientID}, "client_secret": {t.secret}, "scope": {t.scope}, "grant_type": {"client_credentials"}}
	resp, err := t.client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{Method: http.MethodPost, URL: t.tokenURL, Template: t.template, API: apiLogin, Form: form, SignIn: true}, nil
	})
	if err != nil {
		if connector.IsStatus(err, http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden) {
			return "", &tokenFailure{connector.Problemf(connector.CodeCredentialRefused, "Microsoft Entra ID refused the token request")}
		}
		return "", &tokenFailure{connector.ProblemOf(err)}
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if resp.JSON(&tr) != nil || tr.AccessToken == "" {
		return "", &tokenFailure{connector.Problemf(connector.CodeCredentialRefused, "Microsoft Entra ID's answer holds no token")}
	}
	life := time.Duration(tr.ExpiresIn) * time.Second
	if life <= 0 {
		life = 5 * time.Minute
	}
	t.access, t.expires = tr.AccessToken, t.now().Add(life)
	return t.access, nil
}

// staticToken is a token given whole: the access token of an az session.
type staticToken string

func (s staticToken) Token(context.Context) (string, error) { return string(s), nil }

// graph reads Microsoft Graph.
type graph struct {
	client *connector.Client
	base   *url.URL
	token  tokenSource
	// read counts what was read: one for each list read in full, one for each
	// item a list gave.
	read atomic.Int64
}

// url is a Graph address. Graph takes its query options with a literal $.
func (g *graph) url(path string, query url.Values) string {
	u := *g.base
	u.Path = strings.TrimRight(g.base.Path, "/") + path
	u.RawPath = ""
	u.RawQuery = strings.ReplaceAll(query.Encode(), "%24", "$")
	return u.String()
}

func (g *graph) get(ctx context.Context, target, template string, into any) error {
	tok, err := g.token.Token(ctx)
	if err != nil {
		return err
	}
	header := http.Header{"Authorization": {"Bearer " + tok}}
	if strings.HasPrefix(template, packagesPath) {
		// Without it Graph gives the catalog status blocked and notActivated as
		// unknownFutureValue.
		header.Set("Prefer", "include-unknown-enum-members")
	}
	_, err = g.client.GetJSON(ctx, connector.Request{
		URL: target, Template: template, API: apiGraph, MaxBody: maxPage, Header: header,
	}, into)
	return err
}

// errLinks is Graph's next links not ending, or leading off its own origin.
var errLinks = connector.Problemf(connector.CodeProviderError, "Graph's next links did not end or left its own origin")

// list reads a collection page by page, following each next link as Graph
// gives it, only on Graph's own origin and never one it already followed, and
// hands fn each item. fn says whether it kept the item; list stops at most
// kept and reports whether there were more.
func (g *graph) list(ctx context.Context, path, template string, query url.Values, most int, fn func(json.RawMessage) bool) (bool, error) {
	next := g.url(path, query)
	n := 0
	seen := map[string]bool{}
	for pages := 0; next != ""; pages++ {
		if pages == maxPages || seen[next] {
			return false, errLinks
		}
		seen[next] = true
		var page struct {
			Value    []json.RawMessage `json:"value"`
			NextLink string            `json:"@odata.nextLink"`
		}
		if err := g.get(ctx, next, template, &page); err != nil {
			return false, err
		}
		for _, item := range page.Value {
			if n == most {
				return true, nil
			}
			g.read.Add(1)
			if fn(item) {
				n++
			}
		}
		next = ""
		if page.NextLink != "" {
			if n == most {
				return true, nil
			}
			if !connector.SameOrigin(g.base.String(), page.NextLink) {
				return false, errLinks
			}
			next = page.NextLink
		}
	}
	g.read.Add(1)
	return false, nil
}
