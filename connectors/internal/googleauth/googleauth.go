// Package googleauth signs a service account in to Google for the sources that
// read a company's Google account: the settings and the key file they take, the
// access tokens they read with, and what a refusal means.
package googleauth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/schema"
)

// API names Google's token endpoint in a pass's endpoints and budgets.
const API = "google-oauth"

const (
	tokenAudience = "https://oauth2.googleapis.com/token"
	defaultURL    = "https://oauth2.googleapis.com"
	// clockSkew is how far back an assertion's iat goes, so a Google clock a
	// little behind ours does not refuse it as from the future.
	clockSkew = 60
	keyField  = "service_account_key"
)

var (
	customerShape = regexp.MustCompile(`^(my_customer|C[0-9a-z]{5,20})$`)
	saEmail       = regexp.MustCompile(`^[a-z0-9-]{6,30}@[a-z0-9-]{4,30}\.iam\.gserviceaccount\.com$`)
	keyIDShape    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Settings are the settings every source takes that signs in this way: the
// admin the service account acts as, and the customer to read.
func Settings() []connector.Field {
	return []connector.Field{
		{Name: "admin_email", Required: true, Check: func(v string) string {
			if !schema.ValidAddress(v) {
				return "must be the address of the admin the service account acts as, in lowercase"
			}
			return ""
		}},
		{Name: "customer", Check: func(v string) string {
			if !customerShape.MatchString(v) {
				return "must be my_customer or the account's customer ID"
			}
			return ""
		}},
	}
}

// Credentials is the one form of credential those sources take: the service
// account's JSON key file.
func Credentials() []connector.CredentialForm {
	return []connector.CredentialForm{{
		Name: keyField,
		Fields: []connector.Field{{Name: keyField, Required: true, Check: func(v string) string {
			_, why := parseKey(v)
			return why
		}}},
	}}
}

// Customer is the customer a pass reads: the one its settings name, or the
// service account's own.
func Customer(in connector.Input) string {
	if c := in.Settings["customer"]; c != "" {
		return c
	}
	return "my_customer"
}

// account is a service account, with the key that signs for it. It never holds
// a key file's token_uri: the token endpoint is Google's, whatever a file says.
type account struct {
	email, keyID string
	signer       *connector.SigningKey
}

// parseKey reads a key file. The last result is why it was refused, or "".
func parseKey(raw string) (*account, string) {
	var k struct {
		Type         string `json:"type"`
		ClientEmail  string `json:"client_email"`
		PrivateKey   string `json:"private_key"`
		PrivateKeyID string `json:"private_key_id"`
	}
	if json.Unmarshal([]byte(raw), &k) != nil || k.Type != "service_account" {
		return nil, "must be the service account's JSON key file"
	}
	if !saEmail.MatchString(k.ClientEmail) || !keyIDShape.MatchString(k.PrivateKeyID) {
		return nil, "must be the service account's JSON key file, as Google downloads it"
	}
	signer, err := connector.ParsePrivateKey(k.PrivateKey)
	if err != nil || signer.Alg != "RS256" {
		return nil, "must hold the service account's RSA private key"
	}
	return &account{email: k.ClientEmail, keyID: k.PrivateKeyID, signer: signer}, ""
}

// assertion signs the JWT bearer assertion for scopes. A non-empty sub asks to
// act as that user, which is what domain-wide delegation allows; empty asks for
// a token for the service account itself.
func (a *account) assertion(sub string, scopes []string) (string, error) {
	iat := time.Now().Unix() - clockSkew
	claims := map[string]any{
		"iss": a.email, "scope": strings.Join(scopes, " "),
		"aud": tokenAudience, "iat": iat, "exp": iat + 3600,
	}
	if sub != "" {
		claims["sub"] = sub
	}
	return a.signer.SignJWT(map[string]any{"kid": a.keyID}, claims)
}

// token gets an access token for scopes with the JWT bearer grant. A refusal
// that says delegation does not cover the scopes is ok=false with no error:
// what it was for is a gap.
func (a *account) token(ctx context.Context, client *connector.Client, base, sub string, scopes []string) (string, bool, error) {
	resp, err := client.Do(ctx, func() (*connector.Request, error) {
		signed, err := a.assertion(sub, scopes)
		if err != nil {
			return nil, err
		}
		return &connector.Request{
			Method: http.MethodPost, URL: base + "/token", Template: "/token", API: API, SignIn: true,
			Form: url.Values{
				"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
				"assertion":  {signed},
			},
		}, nil
	})
	if err != nil {
		switch code := connector.CodeOf(err); {
		case code == "unauthorized_client" || code == "access_denied":
			return "", false, nil
		case connector.IsStatus(err, http.StatusBadRequest, http.StatusUnauthorized):
			if code == "" {
				code = "no error code"
			}
			return "", false, connector.Problemf(connector.CodeCredentialRefused, "Google refused the service account (%s)", code)
		}
		return "", false, err
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if resp.JSON(&body) != nil || body.AccessToken == "" {
		return "", false, connector.Problemf(connector.CodeProviderError, "Google's token answer was not the JSON its API documents")
	}
	return body.AccessToken, true, nil
}

// SignIn is a pass's service account, acting as the admin its settings name.
type SignIn struct {
	client      *connector.Client
	base, admin string
	account     *account
}

// New reads the key and the admin a pass was given.
func New(in connector.Input) (*SignIn, error) {
	a, why := parseKey(in.Credential[keyField])
	if why != "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "the service account key could not be read")
	}
	base, err := in.Client.BaseURL(in.Endpoint(API, defaultURL))
	if err != nil {
		return nil, err
	}
	return &SignIn{client: in.Client, base: base.String(), admin: in.Settings["admin_email"], account: a}, nil
}

// Token gets an access token for scopes, as the admin. It is ok=false, with no
// error, when domain-wide delegation does not cover them.
func (s *SignIn) Token(ctx context.Context, scopes ...string) (token string, ok bool, err error) {
	return s.account.token(ctx, s.client, s.base, s.admin, scopes)
}

// Refusal says why Google refused a read of one of its APIs: a sentence when a
// setting explains it, "" when it was a plain permission refusal, and "-" when
// it was something else. Google answers a spent rate limit with 403 too, which
// says nothing about permissions.
func Refusal(err error, api, what string) string {
	if err != nil && connector.ProblemOf(err).Code == connector.CodeRateLimited {
		return "-"
	}
	switch connector.CodeOf(err) {
	case "accessNotConfigured", "SERVICE_DISABLED":
		return "The " + api + " is not enabled in the service account's Google Cloud project, so " + what + " cannot be read."
	}
	if connector.IsStatus(err, http.StatusUnauthorized, http.StatusForbidden) {
		return ""
	}
	return "-"
}

// Failed turns the failure of one of a pass's reads into its gap, so the pass
// goes on to the next, unless the credential itself was refused, which fails
// the pass.
func Failed(out *connector.Output, log *slog.Logger, gap string, err error) error {
	if err == nil {
		return nil
	}
	prob := connector.ProblemOf(err)
	var asProblem *connector.Problem
	if errors.As(err, &asProblem) && prob.Code == connector.CodeCredentialRefused {
		return err
	}
	idkit.Gap(out, log, gap, idkit.ReadCode(err), "This source could not be read this pass: "+prob.Message+". The next pass tries again.")
	return nil
}
