package copilotstudio

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// apiLogin is the budget name of the token requests.
const apiLogin = "entra-login"

// tokenSource gives a bearer token for one resource.
type tokenSource interface {
	Token(ctx context.Context) (string, error)
}

// entraToken gets tokens from Microsoft Entra ID's v2 token endpoint for one
// scope, and keeps each until two minutes before it expires.
//
// Two grants are used. The Power Platform inventory API takes only a person's
// delegated token, which the connector holds as a refresh token (refresh is
// set). Dataverse takes the app's own token, by client credentials.
type entraToken struct {
	client   *connector.Client
	tokenURL *url.URL
	clientID string
	secret   string
	scope    string
	// what names the resource in an error, so no host is repeated.
	what string
	// refresh is the delegated grant's refresh token. Entra hands back a new
	// one with each use and does not revoke the old, so the newest is kept, in
	// memory and for this pass only: it is never written to the cursor, the
	// output or the credential the pass was given.
	refresh *refreshToken
	now     func() time.Time

	access  string
	expires time.Time
}

// refreshToken is a delegated grant's current refresh token.
type refreshToken struct{ value string }

// tokenEndpoint is the v2 token endpoint of a tenant under a login base URL.
func tokenEndpoint(login *url.URL, tenant string) *url.URL {
	u := *login
	u.Path = login.Path + "/" + url.PathEscape(tenant) + "/oauth2/v2.0/token"
	return &u
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

// Token returns a token for the scope, asking Entra for a new one when the one
// held is within two minutes of expiring.
func (t *entraToken) Token(ctx context.Context) (string, error) {
	if t.access != "" && t.now().Before(t.expires.Add(-2*time.Minute)) {
		return t.access, nil
	}
	target := t.tokenURL.String()
	resp, err := t.client.Do(ctx, func() (*connector.Request, error) {
		form := url.Values{"client_id": {t.clientID}, "scope": {t.scope}}
		if t.secret != "" {
			form.Set("client_secret", t.secret)
		}
		if t.refresh != nil {
			form.Set("grant_type", "refresh_token")
			form.Set("refresh_token", t.refresh.value)
			// offline_access asks for the next refresh token, so the grant goes on.
			form.Set("scope", t.scope+" offline_access")
		} else {
			form.Set("grant_type", "client_credentials")
		}
		return &connector.Request{
			Method: http.MethodPost, URL: target, Template: "/{id}/oauth2/v2.0/token", API: apiLogin, Form: form, SignIn: true,
		}, nil
	})
	if err != nil {
		if connector.IsStatus(err, http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden) {
			// The code (invalid_grant, invalid_client) says what to fix; the
			// description is left out, since it can quote what was sent.
			if code := connector.CodeOf(err); code != "" {
				return "", connector.Problemf(connector.CodeCredentialRefused, "Microsoft Entra ID refused the token request for the %s (%s)", t.what, code)
			}
			return "", connector.Problemf(connector.CodeCredentialRefused, "Microsoft Entra ID refused the token request for the %s", t.what)
		}
		return "", err
	}
	var tr tokenResponse
	if err := resp.JSON(&tr); err != nil {
		return "", err
	}
	if tr.AccessToken == "" {
		return "", connector.Problemf(connector.CodeCredentialRefused, "Microsoft Entra ID's answer for the %s holds no token", t.what)
	}
	if t.refresh != nil && tr.RefreshToken != "" {
		t.refresh.value = tr.RefreshToken
	}
	life := time.Duration(tr.ExpiresIn) * time.Second
	if life <= 0 {
		life = 5 * time.Minute
	}
	t.access, t.expires = tr.AccessToken, t.now().Add(life)
	return t.access, nil
}
