package agentforce

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/platform"
)

// Salesforce's REST API, read-only. An External Client App signs in with the
// client credentials flow on the org's My Domain, or the pass uses the access
// token of a Salesforce CLI session. The flow issues no refresh token and
// states no lifetime, so a token is kept until a call answers 401 and is then
// asked for again, once. A token lives for the pass only.

// DefaultAPIVersion is the API version the connector asks for: 65.0 is the
// first in which an action names the agent and the topic it belongs to.
const DefaultAPIVersion = "v65.0"

// apiName is the request budget every Salesforce request counts against.
const apiName = "salesforce"

// maxQueryPages bounds one query's pages.
const maxQueryPages = 500

// salesforceDomains are where an org's instance may be when it is not on My
// Domain's own host: Salesforce's commercial, government and China domains.
var salesforceDomains = []string{".salesforce.com", ".force.com", ".salesforce.mil", ".sfcrmproducts.cn"}

// salesforceHost reports whether host (a name, with no port) is on a
// Salesforce domain.
func salesforceHost(host string) bool {
	host = strings.ToLower(host)
	for _, d := range salesforceDomains {
		if strings.HasSuffix(host, d) {
			return true
		}
	}
	return false
}

// session reads one org for one pass.
type session struct {
	client   *connector.Client
	plain    bool
	myDomain *url.URL
	version  string

	// clientID and secret sign in; sessionToken stands in for them when a
	// Salesforce CLI session gave the token.
	clientID, secret string
	sessionToken     string

	token    string
	instance *url.URL
	orgID    string
	// read counts the listings read and their records.
	read int
	// incomplete is the reason a listing was cut short ("" when none was): the
	// first one met stays.
	incomplete string
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	InstanceURL string `json:"instance_url"`
	ID          string `json:"id"`
}

// login asks the org for a token, and learns its instance and its id.
func (s *session) login(ctx context.Context) error {
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {s.clientID}, "client_secret": {s.secret}}
	u := *s.myDomain
	u.Path += "/services/oauth2/token"
	target := u.String()
	resp, err := s.client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			Method: http.MethodPost, URL: target, Template: "/services/oauth2/token", API: apiName, Form: form, SignIn: true,
		}, nil
	})
	if err != nil {
		if connector.IsStatus(err, http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden) {
			if code := connector.CodeOf(err); code != "" {
				return connector.Problemf(connector.CodeCredentialRefused, "Salesforce refused the token request (%s)", code)
			}
			return connector.Problemf(connector.CodeCredentialRefused, "Salesforce refused the token request")
		}
		return err
	}
	var tr tokenResponse
	if err := resp.JSON(&tr); err != nil {
		return err
	}
	if tr.AccessToken == "" || tr.InstanceURL == "" {
		return connector.Problemf(connector.CodeCredentialRefused, "Salesforce's token answer holds no token or instance")
	}
	instance, err := s.client.BaseURL(tr.InstanceURL)
	if err != nil {
		return connector.Problemf(connector.CodeCredentialRefused, "Salesforce's token answer names an instance that is not one to read")
	}
	// The token goes to the instance, so the instance must be the org's own: on
	// a Salesforce domain. A plain client (tests) may also use My Domain's host.
	if !salesforceHost(instance.Hostname()) && !(s.plain && strings.EqualFold(instance.Host, s.myDomain.Host)) {
		return connector.Problemf(connector.CodeCredentialRefused, "Salesforce's token answer names an instance that is not on a Salesforce domain, so nothing was sent there")
	}
	// The identity URL ends in /id/<org id>/<user id>.
	org := ""
	if idURL, err := url.Parse(tr.ID); err == nil {
		parts := strings.Split(strings.Trim(idURL.Path, "/"), "/")
		if len(parts) >= 3 && parts[len(parts)-3] == "id" {
			org = parts[len(parts)-2]
		}
	}
	if !salesforceID.MatchString(org) {
		return connector.Problemf(connector.CodeCredentialRefused, "Salesforce's token answer does not name the org")
	}
	s.token, s.instance, s.orgID = tr.AccessToken, instance, org
	return nil
}

// start makes the session ready to query: it signs in, or takes the CLI
// session's token and reads the org's id.
func (s *session) start(ctx context.Context) error {
	if s.sessionToken == "" {
		return s.login(ctx)
	}
	s.token, s.instance = s.sessionToken, s.myDomain
	orgs, err := query[organization](ctx, s, false, "SELECT Id FROM Organization")
	if err != nil {
		return err
	}
	if len(orgs) == 0 || !salesforceID.MatchString(orgs[0].ID) {
		return connector.Problemf(connector.CodeProviderError, "the org did not name itself")
	}
	s.orgID = orgs[0].ID
	return nil
}

type organization struct {
	ID string `json:"Id"`
}

type queryPage struct {
	Done           bool              `json:"done"`
	NextRecordsURL string            `json:"nextRecordsUrl"`
	Records        []json.RawMessage `json:"records"`
}

// nextPagePath reports whether p is a query's next page in the API version
// asked: /services/data/<version>/query/<locator> or
// /services/data/<version>/tooling/query/<locator>.
func nextPagePath(p, version string) bool {
	rest, ok := strings.CutPrefix(p, "/services/data/"+version+"/")
	if !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, "tooling/")
	locator, ok := strings.CutPrefix(rest, "query/")
	return ok && locator != "" && !strings.Contains(locator, "/")
}

// notQueryable reports whether err says the org does not let an object be
// queried: a type the API version or the org's features do not have, or one the
// run-as user may not read.
func notQueryable(err error) bool {
	switch connector.CodeOf(err) {
	case "INVALID_TYPE", "INVALID_FIELD", "INSUFFICIENT_ACCESS":
		return true
	}
	return false
}

// query runs SOQL, through the Tooling API when tooling, and decodes every row
// of every page into the element type. A 401 on a signed-in session is met
// with one new login, and then the same page is asked for again. A listing that
// cannot be read to its end (no next link, or more pages than the cap) returns
// the rows read so far and sets s.incomplete.
func query[T any](ctx context.Context, s *session, tooling bool, soql string) ([]T, error) {
	var out []T
	next := ""
	retried := false
	for page := 0; page < maxQueryPages; page++ {
		u := *s.instance
		template := "/services/data/{version}/query"
		if tooling {
			template = "/services/data/{version}/tooling/query"
		}
		if next == "" {
			u.Path = s.instance.Path + "/services/data/" + s.version + "/query"
			if tooling {
				u.Path = s.instance.Path + "/services/data/" + s.version + "/tooling/query"
			}
			u.RawQuery = url.Values{"q": {soql}}.Encode()
		} else {
			// The next page is a path on the instance, and only that.
			nu, err := url.Parse(next)
			if err != nil || nu.Scheme != "" || nu.Host != "" || !nextPagePath(nu.Path, s.version) || path.Clean(nu.Path) != nu.Path {
				return nil, connector.Problemf(connector.CodeProviderError, "the next page is not a path on the instance")
			}
			u.Path, u.RawQuery = s.instance.Path+nu.Path, nu.RawQuery
			template += "/{locator}"
		}
		target, token := u.String(), s.token
		var res queryPage
		_, err := s.client.GetJSON(ctx, connector.Request{
			URL: target, Template: template, API: apiName,
			Header: http.Header{"Authorization": {"Bearer " + token}},
		}, &res)
		if err != nil {
			if connector.IsStatus(err, http.StatusUnauthorized) && !retried && s.sessionToken == "" {
				// The token lapsed: the same page once more with a new one.
				s.token = ""
				if lerr := s.login(ctx); lerr != nil {
					return nil, lerr
				}
				retried = true
				page--
				continue
			}
			return nil, err
		}
		retried = false
		for _, raw := range res.Records {
			var row T
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, connector.Problemf(connector.CodeProviderError, "a row is not the JSON expected")
			}
			out = append(out, row)
		}
		if res.Done {
			s.read += 1 + len(out)
			return out, nil
		}
		if res.NextRecordsURL == "" {
			s.markIncomplete(connector.CodePartial)
			s.read += 1 + len(out)
			return out, nil
		}
		next = res.NextRecordsURL
	}
	s.markIncomplete(connector.CodeLimitReached)
	s.read += 1 + len(out)
	return out, nil
}

// markIncomplete keeps the first reason a listing was cut short.
func (s *session) markIncomplete(reason string) {
	if s.incomplete == "" {
		s.incomplete = reason
	}
}

// gapReasonFor is the reason a listing the pass can do without is a gap: the
// org not letting it be queried is something the source cannot show, and a
// refused permission says so, and any other error is its own reason.
func gapReasonFor(err error) string {
	switch {
	case connector.CodeOf(err) == "INSUFFICIENT_ACCESS":
		return connector.CodeMissingPermission
	case notQueryable(err):
		return connector.CodeNotVisible
	}
	return platform.GapReason(err)
}
