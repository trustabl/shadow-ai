package repos

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// renewBefore is how long before a token ends it is replaced.
const renewBefore = 10 * time.Minute

// sesAppKeyMessage is the one thing said about a key that cannot be used.
const sesAppKeyMessage = "the GitHub App key must be an RSA private key in PEM"

// optionalPermissions are asked for only when the app's installation already
// holds them: GitHub refuses the whole token when it does not.
var optionalPermissions = []string{permApps, permAlerts}

// appAuth turns a GitHub App's key into installation tokens, one for each
// organization.
type appAuth struct {
	s     *session
	api   string
	appID string
	key   *connector.SigningKey

	mu       sync.Mutex
	installs map[string]sesInstall
	tokens   map[string]sesAppToken
}

// sesInstall is the app's installation on one organization. asks is what its
// tokens are asked for, all of it read, so a token that leaks cannot write even
// when the app itself may.
type sesInstall struct {
	id   int64
	asks map[string]string
}

type sesAppToken struct {
	value   string
	expires time.Time
}

// newAppAuth reads the app's private key. Anything but an RSA key is refused.
func newAppAuth(s *session, api, appID, privateKey string) (*appAuth, error) {
	key, err := connector.ParsePrivateKey(privateKey)
	if err != nil || key.Alg != "RS256" {
		return nil, errors.New(sesAppKeyMessage)
	}
	return &appAuth{
		s: s, api: api, appID: appID, key: key,
		installs: map[string]sesInstall{},
		tokens:   map[string]sesAppToken{},
	}, nil
}

// token is an installation token for org. It reuses the last one until
// renewBefore of its life is left.
func (a *appAuth) token(ctx context.Context, org string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.tokens[org]; ok && a.s.now().Before(t.expires.Add(-renewBefore)) {
		return t.value, nil
	}
	in, ok := a.installs[org]
	if !ok {
		var inst struct {
			ID          int64             `json:"id"`
			Permissions map[string]string `json:"permissions"`
		}
		path := "/orgs/" + url.PathEscape(org) + "/installation"
		if _, err := a.call(ctx, http.MethodGet, path, "/orgs/{org}/installation", nil, &inst); err != nil {
			return "", err
		}
		if inst.ID <= 0 {
			return "", connector.Problemf(connector.CodeProviderError, "GitHub did not name the app's installation")
		}
		in = sesInstall{id: inst.ID, asks: map[string]string{"contents": "read", "metadata": "read"}}
		for _, p := range optionalPermissions {
			if held := inst.Permissions[p]; held == "read" || held == "write" {
				in.asks[p] = "read"
			}
		}
		a.installs[org] = in
	}
	body, err := json.Marshal(map[string]any{"permissions": in.asks})
	if err != nil {
		return "", connector.Problemf(connector.CodeProviderError, "the token request could not be written")
	}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	path := "/app/installations/" + strconv.FormatInt(in.id, 10) + "/access_tokens"
	if _, err := a.call(ctx, http.MethodPost, path, "/app/installations/{id}/access_tokens", body, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", connector.Problemf(connector.CodeProviderError, "GitHub gave no installation token")
	}
	expires, err := time.Parse(time.RFC3339, out.ExpiresAt)
	if err != nil {
		expires = a.s.now().Add(30 * time.Minute)
	}
	a.tokens[org] = sesAppToken{value: out.Token, expires: expires}
	return out.Token, nil
}

// holds reports whether org's tokens carry permission.
func (a *appAuth) holds(ctx context.Context, org, permission string) (bool, error) {
	if _, err := a.token(ctx, org); err != nil {
		return false, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.installs[org].asks[permission] != "", nil
}

// call sends one request signed with a fresh app token. A refusal becomes a
// Problem, so nothing of the request reaches the error.
func (a *appAuth) call(ctx context.Context, method, path, template string, body []byte, out any) (*connector.Response, error) {
	resp, err := a.s.do(ctx, func() (*connector.Request, error) {
		now := a.s.now()
		jwt, err := a.key.SignJWT(nil, map[string]any{
			"iat": now.Add(-60 * time.Second).Unix(),
			"exp": now.Add(9 * time.Minute).Unix(),
			"iss": a.appID,
		})
		if err != nil {
			return nil, connector.Problemf(connector.CodeProviderError, "the GitHub App token could not be signed")
		}
		return &connector.Request{
			Method:   method,
			URL:      a.api + path,
			Template: template,
			JSON:     body,
			SignIn:   true,
			Header: http.Header{
				"Authorization":        {bearer(jwt)},
				"Accept":               {"application/vnd.github+json"},
				"X-Github-Api-Version": {"2022-11-28"},
			},
		}, nil
	})
	if err != nil {
		var ae *connector.APIError
		if errors.As(err, &ae) {
			if ae.Status == http.StatusNotFound {
				return nil, connector.Problemf(connector.CodeMissingPermission, "the GitHub App is not installed on the organization")
			}
			return nil, ae.Problem()
		}
		return nil, err
	}
	return resp, resp.JSON(out)
}

// forget drops every token.
func (a *appAuth) forget() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.tokens)
	clear(a.installs)
}
