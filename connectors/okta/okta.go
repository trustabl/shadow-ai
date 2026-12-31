package okta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// ID is the connector's id, and the provider name its evidence carries.
const ID = "okta"

// Provider is the provider name an observation's evidence carries.
const Provider = ID

// Gap names this connector puts on its output.
const (
	GapApps      = "okta-apps"
	GapSystemLog = "okta-system-log"
	GapBacklog   = "okta-system-log-backlog"
)

const (
	// api is the name of the request budget every Okta request counts against.
	api = "okta"
	// lookback is how far back a pass reads: all the System Log keeps.
	lookback = 90 * 24 * time.Hour
	// pagesPerPass bounds the System Log pages one pass reads, a thousand events
	// each. A pass that stops at the budget says so with a gap.
	pagesPerPass = 100
	// maxAppPages bounds the apps read, 200 to a page.
	maxAppPages = 100
	// logFilter is the events read: consents and app sign-ins.
	logFilter = `eventType eq "app.oauth2.as.consent.grant" or eventType eq "app.oauth2.consent.grant" or eventType eq "user.authentication.sso"`
	// logTime is how the System Log's since and until are written.
	logTime = "2006-01-02T15:04:05.000Z"
	// logLatency is how far before the end of a read the next pass polls
	// from, for an event that reaches the log late or a clock a little ahead
	// of Okta's. What is read twice is stored once.
	logLatency = 15 * time.Minute
)

// Connector reads an Okta org.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

var (
	domainShape   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}\.(okta|oktapreview|okta-emea|okta-gov)\.com$`)
	clientIDShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	keyIDShape    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	tokenShape    = regexp.MustCompile(`^[A-Za-z0-9_-]{20,200}$`)
)

func shape(re *regexp.Regexp, why string) func(string) string {
	return func(v string) string {
		if !re.MatchString(v) {
			return why
		}
		return ""
	}
}

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       ID,
		Name:     "Okta",
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess},
		Category: connector.CategoryIdentity,
		Free:     true,
		Mode:     connector.ModeIncremental,
		Tested:   connector.Tested{Date: "2026-12-18", Tenant: connector.TenantFree},
		Spec: connector.Spec{
			Settings: []connector.Field{
				{Name: "domain", Required: true, Check: func(v string) string {
					if !domainShape.MatchString(v) {
						return "must be your org's Okta domain, such as acme.okta.com (okta.com, oktapreview.com, okta-emea.com or okta-gov.com), in lowercase"
					}
					return ""
				}},
				{Name: "client_id", Check: shape(clientIDShape, "must be the API service app's client ID")},
				{Name: "key_id", Check: shape(keyIDShape, "must be the key's kid as Okta shows it")},
			},
			Credentials: []connector.CredentialForm{
				{Name: "private_key", Fields: []connector.Field{{Name: "private_key", Required: true, Check: func(v string) string {
					if _, err := connector.ParsePrivateKey(v); err != nil {
						return "must be the app's private key, RSA (2048 bits or more) or P-256, in PEM"
					}
					return ""
				}}}},
				{Name: "api_token", Fields: []connector.Field{{Name: "api_token", Required: true, Check: shape(tokenShape, "must be an Okta API token")}}},
			},
			FormSettings:    map[string][]string{"private_key": {"client_id"}},
			AddressSettings: []string{"domain"},
			Requirements: []string{
				"An API service app in Okta, whose private key is given to this connector (recommended), with the okta.logs.read and okta.apps.read scopes granted and the Read-only Administrator role. Or an API token of a read-only administrator, which reads with all of that administrator's access.",
				"Consent events exist only for custom authorization servers, which need Okta API Access Management.",
				"The System Log keeps 90 days, so a pass sees the consents and sign-ins of the last 90 days only.",
			},
			Permissions: []string{"okta.logs.read", "okta.apps.read"},
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeApp, Name: "Okta Verify", OS: "darwin"},
			{Kind: connector.ProbeApp, Name: "Okta Verify", OS: "windows"},
			{Kind: connector.ProbeCommand, Name: "okta"},
			{Kind: connector.ProbeFile, Name: "~/.okta/okta.yaml"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_OKTA_DOMAIN"},
		},
		SideGaps: []string{connector.GapRecordsLeftOut},
		Budgets:  []connector.Budget{{API: api, Requests: 500}},
	}
}

// cursor is where the last pass stopped: the System Log's next link.
type cursor struct {
	LogNext string `json:"log_next,omitempty"`
}

// app is what /api/v1/apps says about one app.
type app struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Label       string `json:"label"`
	Status      string `json:"status"`
	SignOnMode  string `json:"signOnMode"`
	Credentials struct {
		OAuthClient struct {
			ClientID string `json:"client_id"`
		} `json:"oauthClient"`
	} `json:"credentials"`
}

// logEvent is the part of a System Log event the connector reads.
type logEvent struct {
	UUID      string `json:"uuid"`
	Published string `json:"published"`
	EventType string `json:"eventType"`
	Outcome   struct {
		Result string `json:"result"`
	} `json:"outcome"`
	Actor  logEntity `json:"actor"`
	Client struct {
		ID string `json:"id"`
	} `json:"client"`
	Target []logEntity `json:"target"`
}

type logEntity struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	AlternateID string `json:"alternateId"`
	DisplayName string `json:"displayName"`
	// DetailEntry is kept as it came: Okta puts a different object here for each
	// kind of target, and one that is not an object must not fail a page.
	DetailEntry json.RawMessage `json:"detailEntry"`
}

// grantTarget is the type of the target of a consent event: the grant itself,
// named for its scope. Its detail entry names the app, as publicclientapp.
const grantTarget = "ConsentGrant"

// detail is the text under key in the entity's detail entry, whatever the case
// of the key, or "" when there is none.
func (t logEntity) detail(key string) string {
	var entry map[string]any
	if json.Unmarshal(t.DetailEntry, &entry) != nil {
		return ""
	}
	for k, v := range entry {
		if s, ok := v.(string); ok && strings.EqualFold(k, key) {
			return s
		}
	}
	return ""
}

// isScope reports whether a target of a consent names a scope: a scope itself,
// or the grant, which Okta names for its scope.
func isScope(t logEntity) bool {
	return strings.Contains(strings.ToLower(t.Type), "scope") || strings.EqualFold(t.Type, grantTarget)
}

// Sync does one pass.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	domain := in.Settings["domain"]
	bundle, err := idkit.Bundle(in)
	if err != nil {
		return nil, err
	}
	u, err := in.Client.BaseURL(in.Endpoint(ID, "https://"+domain))
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the Okta address is not one this connector can use")
	}
	base := u.String()
	out := &connector.Output{}
	auth, err := authorize(ctx, in, base, out)
	if err != nil {
		return nil, err
	}

	apps, capped, err := listApps(ctx, in.Client, base, auth)
	if len(apps) > 0 || err == nil {
		out.Read += 1 + len(apps)
	}
	switch {
	case err == nil:
		if capped {
			idkit.Gap(out, in.Log, GapApps, connector.CodeLimitReached,
				"The Okta org has more apps than one pass reads, so a consent to a client may not be tied to an agent.")
		}
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case refused(err):
		return nil, err
	case connector.IsStatus(err, http.StatusForbidden):
		idkit.Gap(out, in.Log, GapApps, connector.CodeMissingPermission,
			"The Okta credential cannot read apps (okta.apps.read), so a consent to a client cannot be tied to an agent. App sign-ins are still read.")
	default:
		idkit.Gap(out, in.Log, GapApps, idkit.ReadCode(err),
			"The Okta apps could not be read in full, so a consent to a client may not be tied to an agent. App sign-ins are still read.")
	}

	var cur cursor
	_ = json.Unmarshal([]byte(in.Cursor), &cur)
	events, next, more, polled, err := readLog(ctx, in, base, cur, auth)
	if len(events) > 0 || err == nil {
		out.Read += 1 + len(events)
	}
	switch {
	case err == nil:
		out.Cursor = mustJSON(cursor{LogNext: next})
		if more {
			left := "the oldest are not seen"
			if polled {
				left = "the rest are not seen"
			}
			idkit.Gap(out, in.Log, GapBacklog, connector.CodeLimitReached,
				"The Okta System Log holds more events than one pass reads, so "+left+".")
		}
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case refused(err):
		return nil, err
	default:
		code := idkit.ReadCode(err)
		if connector.IsStatus(err, http.StatusForbidden) {
			code = connector.CodeMissingPermission
		}
		idkit.Gap(out, in.Log, GapSystemLog, code,
			"The Okta System Log could not be read, so consents and sign-ins are not seen. If the credential lacks okta.logs.read, grant it.")
		// What was read is kept. The next pass resumes at the page that failed.
		out.Cursor = in.Cursor
		if len(events) > 0 && next != "" {
			out.Cursor = mustJSON(cursor{LogNext: next})
		}
	}
	out.Observations = observe(bundle, domain, apps, events, out)
	return out, nil
}

// refused reports whether err is a refused credential, which fails the pass.
func refused(err error) bool {
	return connector.ProblemOf(err).Code == connector.CodeCredentialRefused
}

// signer signs one API request: its method, its URL, and the DPoP nonce the
// server asked for, if it asked.
type signer func(method, rawURL, nonce string) (http.Header, error)

// authorize returns what each API request is signed with.
func authorize(ctx context.Context, in connector.Input, base string, out *connector.Output) (signer, error) {
	if token := in.Credential["api_token"]; token != "" {
		return func(string, string, string) (http.Header, error) {
			return http.Header{"Authorization": {"SSWS " + token}}, nil
		}, nil
	}
	clientID := in.Settings["client_id"]
	if clientID == "" {
		return nil, connector.Problemf(connector.CodeNotConnected, "a private key needs the API service app's client ID")
	}
	key, err := connector.ParsePrivateKey(in.Credential["private_key"])
	if err != nil {
		return nil, connector.Problemf(connector.CodeNotConnected, "the private key could not be read")
	}
	tok, err := fetchToken(ctx, in, base, clientID, key, "okta.logs.read okta.apps.read")
	if connector.CodeOf(err) == "consent_required" {
		// Okta leaves out a scope the app was not granted, and refuses the request
		// only when it was granted neither.
		return nil, connector.Problemf(connector.CodeMissingPermission,
			"the Okta app is not granted okta.logs.read or okta.apps.read, so nothing can be read. Grant both on the app's Okta API Scopes tab")
	}
	if connector.CodeOf(err) == "invalid_scope" {
		// The app was not granted okta.apps.read. Read the log, and say what is missing.
		tok, err = fetchToken(ctx, in, base, clientID, key, "okta.logs.read")
		if connector.CodeOf(err) == "invalid_scope" {
			return nil, connector.Problemf(connector.CodeMissingPermission, "the Okta app is not granted okta.logs.read, so the System Log cannot be read")
		}
		if err == nil {
			idkit.Gap(out, in.Log, GapApps, connector.CodeMissingPermission,
				"The Okta app is not granted okta.apps.read, so a consent to a client cannot be tied to an agent. App sign-ins are still read.")
		}
	}
	if err != nil {
		return nil, err
	}
	return func(method, rawURL, nonce string) (http.Header, error) {
		if tok.dpop == nil {
			return http.Header{"Authorization": {"Bearer " + tok.access}}, nil
		}
		// A proof carries the time it is made, not the pass's: a pass can run for
		// minutes, and a proof is checked for being fresh.
		proof, err := tok.dpop.Proof(method, rawURL, nonce, tok.access, time.Now())
		if err != nil {
			return nil, err
		}
		return http.Header{"Authorization": {"DPoP " + tok.access}, "DPoP": {proof}}, nil
	}, nil
}

// get reads one API URL into out. A resource server may ask for a DPoP nonce as
// the token endpoint does (RFC 9449, section 9): the request is then sent once
// more with it.
func get(ctx context.Context, client *connector.Client, rawURL, template string, sign signer, out any) (*connector.Response, error) {
	nonce := ""
	for attempt := 0; ; attempt++ {
		resp, err := client.Do(ctx, func() (*connector.Request, error) {
			header, err := sign(http.MethodGet, rawURL, nonce)
			if err != nil {
				return nil, err
			}
			return &connector.Request{URL: rawURL, Template: template, API: api, Header: header}, nil
		})
		if err != nil {
			if attempt == 0 && connector.IsStatus(err, http.StatusUnauthorized) && resp != nil && resp.Header.Get("DPoP-Nonce") != "" {
				nonce = resp.Header.Get("DPoP-Nonce")
				continue
			}
			return resp, err
		}
		if err := resp.JSON(out); err != nil {
			return resp, connector.Problemf(connector.CodeProviderError, "Okta's answer was not the JSON its API documents")
		}
		return resp, nil
	}
}

type token struct {
	access string
	dpop   *connector.DPoPKey
}

// fetchToken asks Okta's org authorization server for a token with the client
// credentials grant, authenticated by a client assertion signed with the app's
// key (private_key_jwt, the only method Okta allows a service app). A new
// service app requires DPoP by default, so a refusal that asks for a proof, or
// for a nonce, is answered with one, signed by a key made for this pass.
func fetchToken(ctx context.Context, in connector.Input, base, clientID string, key *connector.SigningKey, scope string) (*token, error) {
	tokenURL := base + "/oauth2/v1/token"
	var dpop *connector.DPoPKey
	nonce := ""
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := in.Client.Do(ctx, func() (*connector.Request, error) {
			header := map[string]any{}
			if kid := in.Settings["key_id"]; kid != "" {
				header["kid"] = kid
			}
			now := in.Now.Unix()
			assertion, err := key.SignJWT(header, map[string]any{
				"iss": clientID, "sub": clientID, "aud": tokenURL,
				"iat": now, "exp": now + 300, "jti": connector.NewJTI(),
			})
			if err != nil {
				return nil, err
			}
			req := &connector.Request{Method: http.MethodPost, URL: tokenURL, Template: "/oauth2/v1/token", API: api, SignIn: true, Header: http.Header{}, Form: url.Values{
				"grant_type":            {"client_credentials"},
				"scope":                 {scope},
				"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
				"client_assertion":      {assertion},
			}}
			if dpop != nil {
				proof, err := dpop.Proof(http.MethodPost, tokenURL, nonce, "", in.Now)
				if err != nil {
					return nil, err
				}
				req.Header.Set("DPoP", proof)
			}
			return req, nil
		})
		if err == nil {
			var body struct {
				AccessToken string `json:"access_token"`
				TokenType   string `json:"token_type"`
			}
			if json.Unmarshal(resp.Body, &body) != nil || body.AccessToken == "" {
				return nil, connector.Problemf(connector.CodeProviderError, "Okta's token answer was not the JSON its API documents")
			}
			t := &token{access: body.AccessToken}
			if strings.EqualFold(body.TokenType, "DPoP") {
				if dpop == nil {
					return nil, connector.Problemf(connector.CodeProviderError, "Okta gave a DPoP token to a request without a proof")
				}
				t.dpop = dpop
			}
			return t, nil
		}
		code := connector.CodeOf(err)
		switch {
		case code == "use_dpop_nonce" && resp != nil && resp.Header.Get("DPoP-Nonce") != "" && dpop != nil:
			nonce = resp.Header.Get("DPoP-Nonce")
		case (code == "invalid_dpop_proof" || code == "use_dpop_nonce") && dpop == nil:
			if dpop, err = connector.NewDPoPKey(); err != nil {
				return nil, err
			}
			if resp != nil {
				nonce = resp.Header.Get("DPoP-Nonce")
			}
		default:
			if connector.IsStatus(err, http.StatusBadRequest, http.StatusUnauthorized) && code != "invalid_scope" && code != "consent_required" {
				return nil, connector.Problemf(connector.CodeCredentialRefused, "Okta refused the app's credentials (%s)", orUnknown(code))
			}
			return nil, err
		}
	}
	return nil, connector.Problemf(connector.CodeCredentialRefused, "Okta kept refusing the DPoP proof")
}

func orUnknown(code string) string {
	if code == "" {
		return "no error code"
	}
	return code
}

// listApps reads every app, following Okta's next links on the same host.
// It returns what it read even when it fails, and whether the page cap stopped
// it with more left.
func listApps(ctx context.Context, client *connector.Client, base string, sign signer) ([]app, bool, error) {
	var all []app
	next := base + "/api/v1/apps?limit=200"
	for page := 0; next != "" && page < maxAppPages; page++ {
		var apps []app
		resp, err := get(ctx, client, next, "/api/v1/apps", sign, &apps)
		if err != nil {
			return all, false, err
		}
		all = append(all, apps...)
		next = connector.NextLink(resp.Header)
		if next != "" && !connector.SameOrigin(base, next) {
			return all, false, connector.Problemf(connector.CodeProviderError, "Okta's next page pointed at another host, which was not followed")
		}
	}
	return all, next != "", nil
}

// resumes reports whether the cursor is a link this pass polls on from.
func resumes(base string, cur cursor) bool {
	return cur.LogNext != "" && connector.SameOrigin(base, cur.LogNext)
}

// readLog reads the System Log. Given a cursor, it polls on from it, oldest
// first, as the pass that left the cursor read up to it. Without one, or when
// Okta refuses it, it reads the last 90 days newest first (see latest). It
// returns the events, the link the next pass polls from, whether there is more
// to read, and whether it polled on from the cursor.
func readLog(ctx context.Context, in connector.Input, base string, cur cursor, sign signer) ([]logEvent, string, bool, bool, error) {
	if resumes(base, cur) {
		events, next, more, err := poll(ctx, in, base, cur.LogNext, sign)
		if err == nil || len(events) > 0 || !connector.IsStatus(err, http.StatusBadRequest) {
			return events, next, more, true, err
		}
		// Okta no longer takes the cursor, one past its 90 days, say. Read the
		// 90 days afresh: what is read twice is stored once.
	}
	events, next, more, err := latest(ctx, in, base, sign)
	return events, next, more, false, err
}

// latest reads the last 90 days of the System Log newest first, as a bounded
// request, until a page has no next link or the budget is spent. A pass that
// stops at the budget leaves out the oldest events, never the newest. The link
// it returns polls on from a little before the end of the time it read.
func latest(ctx context.Context, in connector.Input, base string, sign signer) ([]logEvent, string, bool, error) {
	from := sinceURL(base, in.Now.Add(-logLatency).UTC().Format(logTime))
	q := url.Values{
		"since":     {in.Now.Add(-lookback).UTC().Format(logTime)},
		"until":     {in.Now.UTC().Format(logTime)},
		"sortOrder": {"DESCENDING"},
		"limit":     {"1000"},
		"filter":    {logFilter},
	}
	u := base + "/api/v1/logs?" + q.Encode()
	var all []logEvent
	for page := 0; page < pagesPerPass; page++ {
		var events []logEvent
		resp, err := get(ctx, in.Client, u, "/api/v1/logs", sign, &events)
		if err != nil {
			// Keep the pages read. The next pass reads the 90 days again.
			return all, "", false, err
		}
		next := connector.NextLink(resp.Header)
		all = append(all, events...)
		if next != "" && !connector.SameOrigin(base, next) {
			return all, "", false, connector.Problemf(connector.CodeProviderError, "Okta's next page pointed at another host, which was not followed")
		}
		if len(events) == 0 || next == "" {
			// A bounded read ends at a page with no next link, which may be
			// an empty one.
			return all, from, false, nil
		}
		u = next
	}
	return all, from, true, nil
}

// poll polls the System Log from u, oldest first, until a page comes back
// empty or the budget is spent. It returns the events, the link to resume
// from, and whether there is more to read.
func poll(ctx context.Context, in connector.Input, base, u string, sign signer) ([]logEvent, string, bool, error) {
	var all []logEvent
	for page := 0; page < pagesPerPass; page++ {
		var events []logEvent
		at := u
		resp, err := get(ctx, in.Client, at, "/api/v1/logs", sign, &events)
		if err != nil {
			// Keep the pages read, and leave the cursor at the page that failed.
			return all, at, false, err
		}
		next := connector.NextLink(resp.Header)
		all = append(all, events...)
		if next != "" && !connector.SameOrigin(base, next) {
			return all, at, false, connector.Problemf(connector.CodeProviderError, "Okta's next page pointed at another host, which was not followed")
		}
		if len(events) == 0 {
			// Polling: an empty page is the end for now, and its link is where new
			// events will appear. Keep it, or the page itself if it gave none.
			if next == "" {
				next = at
			}
			return all, next, false, nil
		}
		if next == "" {
			// A polling read always has a next link. Without one, go on from the
			// newest event read rather than this page, which would be read again
			// for ever: that event is read once more and kept once.
			return all, sinceURL(base, events[len(events)-1].Published), false, nil
		}
		u = next
	}
	return all, u, true, nil
}

// sinceURL is a polling read of the events this connector reads, from since on.
func sinceURL(base, since string) string {
	q := url.Values{
		"since":     {since},
		"sortOrder": {"ASCENDING"},
		"limit":     {"1000"},
		"filter":    {logFilter},
	}
	return base + "/api/v1/logs?" + q.Encode()
}

// sighting is one person's grants or sign-ins of one client, gathered over a pass.
type sighting struct {
	client, person string
	agent          signatures.GrantMatch
	consent        bool
	// event is the type of the latest event, the record that named the person.
	event       string
	scopes      []string
	first, last time.Time
}

// observe turns events into observations: one per person and client for
// consents, and one per person and app for sign-ins.
func observe(bundle *signatures.Bundle, domain string, apps []app, events []logEvent, out *connector.Output) []schema.Observation {
	byID := map[string]app{}
	byClient := map[string]app{}
	for _, a := range apps {
		byID[a.ID] = a
		if cid := a.Credentials.OAuthClient.ClientID; cid != "" {
			byClient[cid] = a
		}
	}
	sightings := map[string]*sighting{}
	for _, e := range events {
		if e.Outcome.Result != "" && e.Outcome.Result != "SUCCESS" && e.Outcome.Result != "ALLOW" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.Published)
		if err != nil {
			continue
		}
		consent := e.EventType != "user.authentication.sso"
		client, name := clientOf(e, consent, byID, byClient)
		if client == "" {
			continue
		}
		m, ok := bundle.MatchGrant(signatures.Grant{Provider: Provider, ClientID: client, Name: name})
		if !ok {
			continue
		}
		person := strings.ToLower(e.Actor.AlternateID)
		if !strings.EqualFold(e.Actor.Type, "User") || !schema.ValidAddress(person) {
			out.LeaveOut()
			continue
		}
		key := client + "\x00" + person + "\x00" + map[bool]string{true: "consent", false: "sign-in"}[consent]
		s := sightings[key]
		if s == nil {
			s = &sighting{client: client, person: person, agent: m, consent: consent, event: e.EventType, first: at, last: at}
			sightings[key] = s
		}
		if at.Before(s.first) {
			s.first = at
		}
		if at.After(s.last) {
			s.last, s.event = at, e.EventType
		}
		if consent {
			for _, t := range e.Target {
				if isScope(t) {
					scope := t.AlternateID
					if scope == "" {
						scope = t.DisplayName
					}
					if scope != "" && !slices.Contains(s.scopes, scope) {
						s.scopes = append(s.scopes, scope)
					}
				}
			}
		}
	}
	keys := make([]string, 0, len(sightings))
	for k := range sightings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sink := &idkit.Sink{Provider: Provider, ClientNamespace: "okta", Role: connector.RoleFound, Grants: true, People: true}
	for _, k := range keys {
		s := sightings[k]
		evidence := schema.Evidence{"kind": "log_event", "provider": Provider, "event": "user.authentication.sso"}
		if s.consent {
			evidence = schema.Evidence{"kind": "oauth_grant", "provider": Provider, "client_id": s.client, "granted_at": idkit.UTCSecond(s.first)}
			sort.Strings(s.scopes)
			scopes, left := schema.ValidScopes(s.scopes)
			if left > 0 {
				out.AddGap(connector.GapValuesLeftOut, connector.CodeValuesLeftOut)
			}
			if len(scopes) > 0 {
				evidence["scopes"] = scopes
			}
		}
		sink.Add(schema.Observation{
			Kind:        schema.KindAgent,
			Source:      "idp:" + domain,
			ObservedAt:  idkit.UTCSecond(s.last),
			Layer:       4,
			AgentType:   "personal_agent",
			Name:        s.agent.Agent.Name,
			Fingerprint: "oauth:" + s.client + ":" + s.person,
			Confidence:  s.agent.Confidence,
			Evidence:    evidence,
			Person:      s.person,
		}, idkit.Extra{App: s.agent.Agent.Name, PersonEvidence: schema.Evidence{"kind": "log_event", "provider": Provider, "event": s.event}})
	}
	return sink.Observations()
}

// clientOf finds the client or app an event is about, and the name an admin
// sees for it. A sign-in names its app as the AppInstance target. A consent
// names its app in the detail entry of its grant target, which is how Okta logs
// one (client.id is then null, the client being the person's browser), or in
// client.id, or in an AppInstance target where Okta adds one. The fingerprint
// uses the OAuth client id where the app has one, so a consent and a sign-in of
// the same app are one agent, and the app's id where it has none (SAML).
func clientOf(e logEvent, consent bool, byID, byClient map[string]app) (string, string) {
	for _, t := range e.Target {
		if t.Type != "AppInstance" || t.ID == "" {
			continue
		}
		a, known := byID[t.ID]
		name := t.DisplayName
		if known && a.Label != "" {
			name = a.Label
		}
		if known && a.Credentials.OAuthClient.ClientID != "" {
			return a.Credentials.OAuthClient.ClientID, name
		}
		return t.ID, name
	}
	if !consent {
		return "", ""
	}
	client := grantedClient(e)
	if client == "" {
		client = e.Client.ID
	}
	if client == "" {
		return "", ""
	}
	a := byClient[client]
	if a.ID == "" {
		a = byID[client]
	}
	if cid := a.Credentials.OAuthClient.ClientID; cid != "" {
		client = cid
	}
	return client, a.Label
}

// grantedClient is the app the grant target of a consent names, or "".
func grantedClient(e logEvent) string {
	for _, t := range e.Target {
		if strings.EqualFold(t.Type, grantTarget) {
			if id := t.detail("publicclientapp"); id != "" {
				return id
			}
		}
	}
	return ""
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
