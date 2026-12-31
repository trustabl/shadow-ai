package slack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/connectors/internal/idkit"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Provider is this connector's provider name.
const Provider = "slack"

// Gap names this connector puts in a report.
const (
	GapApprovedApps = "slack-approved-apps"
	GapAuditLogs    = "slack-audit-logs"
	GapBacklog      = "slack-audit-logs-backlog"
	// GapWorkspaceApprovals is every run's: only the approvals for the whole
	// organization are read.
	GapWorkspaceApprovals = "slack-workspace-approvals"
	// GapAIActivity is every run's: nothing here says what AI apps and agents
	// do inside Slack.
	GapAIActivity = "slack-ai-activity"
)

const (
	defaultAPIURL   = "https://slack.com/api"
	defaultAuditURL = "https://api.slack.com/audit/v1"
	whoTemplate     = "/auth.test" // says whose the token is
	auditLookback   = 180 * 24 * time.Hour
	auditLatency    = time.Hour
	maxPages        = 50
	auditActions    = "app_installed,app_scopes_expanded,app_resources_added,app_uninstalled"
)

// Connector reads a Slack Enterprise organization.
type Connector struct{}

// New returns the connector.
func New() *Connector { return &Connector{} }

// tokenShape takes a user token, and the rotating form Slack issues when token
// rotation is on.
var tokenShape = regexp.MustCompile(`^(xoxe\.)?xox[pe]-[A-Za-z0-9-]{10,250}$`)

// Info describes the connector.
func (*Connector) Info() connector.Info {
	return connector.Info{
		ID:       Provider,
		Name:     "Slack",
		Roles:    []connector.Role{connector.RoleAccess},
		Category: connector.CategorySaaS,
		Free:     false,
		Mode:     connector.ModeIncremental,
		Spec: connector.Spec{
			Credentials: []connector.CredentialForm{
				{Name: "user_token", Fields: []connector.Field{{Name: "token", Required: true, Check: func(v string) string {
					if !tokenShape.MatchString(v) {
						return "must be a Slack user token of the org's Owner"
					}
					return ""
				}}}},
			},
			Requirements: []string{
				"Slack audit logs and the approved apps need Slack's Enterprise plan (Enterprise Grid). A workspace on another plan has no API that lists apps with their names, and this connector says so in the report rather than reading as no agents.",
				"A user token of the Enterprise organization's Owner, from an app installed on the whole organization, with auditlogs:read and admin.apps:read.",
			},
			Permissions: []string{"auditlogs:read", "admin.apps:read"},
		},
		Probes: []connector.Probe{
			{Kind: connector.ProbeApp, Name: "Slack"},
			{Kind: connector.ProbeEnv, Name: "TRUSTABL_SLACK_TOKEN"},
		},
		Gaps:     []string{GapAIActivity, GapWorkspaceApprovals},
		SideGaps: []string{connector.GapRecordsLeftOut},
		Budgets:  []connector.Budget{{API: "slack-api", Requests: 100}, {API: "slack-audit", Requests: 100}},
	}
}

// Detect finds nothing of its own: no vendor variable or command line tool
// holds an Enterprise token, and TRUSTABL_SLACK_TOKEN is read by the detect
// package.
func (*Connector) Detect(context.Context, connector.Env) (connector.Availability, error) {
	return connector.Availability{}, nil
}

type state struct {
	AuditOldest int64 `json:"audit_oldest,omitempty"`
}

// Slack's Web API answers 200 with ok false and an error code; a refusal of the
// Audit Logs API carries the same fields. An answer of the Audit Logs API that is
// not a refusal has no ok at all.
type envelope struct {
	OK               *bool  `json:"ok"`
	Error            string `json:"error"`
	ResponseMetadata struct {
		NextCursor string `json:"next_cursor"`
	} `json:"response_metadata"`
}

// notLicensedCodes are the refusals of an organization that is not on the plan
// the API needs.
var notLicensedCodes = map[string]bool{
	"feature_not_enabled": true, "invalid_workspace": true, "enterprise_is_restricted": true,
}

// missingPermissionCodes are the refusals of a token that may not use the API:
// not an org admin's or Owner's, or short of a scope.
var missingPermissionCodes = map[string]bool{
	"missing_scope": true, "not_an_admin": true, "no_permission": true, "access_denied": true,
	"user_not_authorized": true, "team_not_authorized": true, "not_allowed_token_type": true,
	"team_access_not_granted": true, "app_management_app_not_installed_on_org": true, "restricted_action": true,
}

// authCodes are refusals of the token itself: they fail the pass.
var authCodes = map[string]bool{
	"invalid_auth": true, "not_authed": true, "token_revoked": true, "token_expired": true,
	"account_inactive": true, "invalid_authentication": true, "missing_authentication": true,
}

type pass struct {
	in     connector.Input
	bundle *signatures.Bundle
	api    string
	audit  string
	out    *connector.Output
}

// Sync does one pass. A source Slack refuses is a gap and the other is still
// read; only a refused token fails the pass.
func (c *Connector) Sync(ctx context.Context, in connector.Input) (*connector.Output, error) {
	bundle, err := idkit.Bundle(in)
	if err != nil {
		return nil, err
	}
	api, err := in.Client.BaseURL(in.Endpoint("slack-api", defaultAPIURL))
	if err != nil {
		return nil, err
	}
	audit, err := in.Client.BaseURL(in.Endpoint("slack-audit", defaultAuditURL))
	if err != nil {
		return nil, err
	}
	p := &pass{in: in, bundle: bundle, api: api.String(), audit: audit.String(), out: &connector.Output{}}
	var st state
	_ = json.Unmarshal([]byte(in.Cursor), &st)
	sink := &idkit.Sink{Provider: Provider, ClientNamespace: Provider, Role: connector.RoleAccess, Grants: true}
	if err := p.observeApproved(ctx, sink); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	next, err := p.observeAudit(ctx, st, sink)
	if err != nil {
		return nil, err
	}
	p.out.Observations = sink.Observations()
	b, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	p.out.Cursor = string(b)
	return p.out, nil
}

// get reads one Slack URL into out, whose envelope says whether Slack answered
// ok. A refusal comes back as its code, an unreadable code as unknown_error.
func (p *pass) get(ctx context.Context, rawURL, template, api string, out any, env *envelope) (string, error) {
	resp, err := p.in.Client.GetJSON(ctx, connector.Request{
		URL:      rawURL,
		Template: template,
		API:      api,
		SignIn:   template == whoTemplate,
		Header:   http.Header{"Authorization": {"Bearer " + p.in.Credential["token"]}},
	}, out)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if code := connector.CodeOf(err); code != "" {
			return code, nil
		}
		return "", err
	}
	if err := json.Unmarshal(resp.Body, env); err != nil {
		return "", connector.Problemf(connector.CodeProviderError, "Slack's answer was not the JSON its API documents")
	}
	if env.OK != nil && !*env.OK {
		if code := connector.SafeCode(env.Error); code != "" {
			return code, nil
		}
		return "unknown_error", nil
	}
	return "", nil
}

// refusal turns a Slack error code into the pass's failure when the token
// itself was refused, and into the source's gap otherwise.
func (p *pass) refusal(code, gap, planSentence string) error {
	switch {
	case authCodes[code]:
		return connector.Problemf(connector.CodeCredentialRefused, "Slack refused the token (%s)", code)
	case notLicensedCodes[code]:
		idkit.Gap(p.out, p.in.Log, gap, connector.CodeNotLicensed, planSentence)
	case missingPermissionCodes[code]:
		idkit.Gap(p.out, p.in.Log, gap, connector.CodeMissingPermission, planSentence)
	default:
		idkit.Gap(p.out, p.in.Log, gap, connector.CodeProviderError, "Slack refused this source this pass ("+code+"). The next pass tries again.")
	}
	return nil
}

// failed handles a read that failed without a Slack code: a refused token fails
// the pass, anything else is the source's gap.
func (p *pass) failed(err error, gap string) error {
	if connector.ProblemOf(err).Code == connector.CodeCredentialRefused || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	idkit.Gap(p.out, p.in.Log, gap, idkit.ReadCode(err), "This source could not be read this pass. The next pass tries again.")
	return nil
}

type app struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// enterpriseID is the id of the token's Enterprise organization, or "" when
// Slack does not say: the approved apps are then listed without it. Only a
// refused token, or the end of the pass, is an error.
func (p *pass) enterpriseID(ctx context.Context) (string, error) {
	var who struct {
		EnterpriseID string `json:"enterprise_id"`
	}
	var env envelope
	code, err := p.get(ctx, p.api+whoTemplate, whoTemplate, "slack-api", &who, &env)
	switch {
	case err != nil:
		if connector.ProblemOf(err).Code == connector.CodeCredentialRefused || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", err
		}
		return "", nil
	case authCodes[code]:
		return "", p.refusal(code, GapApprovedApps, "")
	case code != "":
		return "", nil
	}
	return who.EnterpriseID, nil
}

// observeApproved reads the apps approved for the organization: each known
// agent among them is the organization's, approved for people to install.
// Slack leaves certified apps out of a listing unless it asks for them, and
// then lists only those, so the list is read both ways.
func (p *pass) observeApproved(ctx context.Context, sink *idkit.Sink) error {
	const reason = "Slack's approved apps need the Enterprise plan (Enterprise Grid) and an org admin's token with admin.apps:read, installed on the whole organization."
	enterprise, err := p.enterpriseID(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	pages := 0
listings:
	for _, certified := range []bool{false, true} {
		cursor := ""
		for {
			if pages == maxPages {
				idkit.Gap(p.out, p.in.Log, GapApprovedApps, connector.CodeLimitReached, "The organization approved more apps than one pass reads; those past them are not seen.")
				break listings
			}
			pages++
			q := url.Values{"limit": {"1000"}}
			if enterprise != "" {
				q.Set("enterprise_id", enterprise)
			}
			if certified {
				q.Set("certified", "true")
			}
			if cursor != "" {
				q.Set("cursor", cursor)
			}
			var page struct {
				ApprovedApps []struct {
					App app `json:"app"`
				} `json:"approved_apps"`
			}
			var env envelope
			code, err := p.get(ctx, p.api+"/admin.apps.approved.list?"+q.Encode(), "/admin.apps.approved.list", "slack-api", &page, &env)
			if err != nil {
				return p.failed(err, GapApprovedApps)
			}
			if code != "" {
				return p.refusal(code, GapApprovedApps, reason)
			}
			p.out.Read += len(page.ApprovedApps)
			for _, a := range page.ApprovedApps {
				m, ok := p.bundle.MatchGrant(signatures.Grant{Provider: Provider, ClientID: a.App.ID, Name: a.App.Name})
				if !ok || a.App.ID == "" || seen[a.App.ID] {
					continue
				}
				seen[a.App.ID] = true
				sink.Add(schema.Observation{
					Kind: schema.KindAgent, Source: "saas:slack", ObservedAt: idkit.UTCSecond(p.in.Now), Layer: 4, AgentType: "personal_agent",
					Name: m.Agent.Name + " (approved for the organization)", Fingerprint: "platform:slack:" + a.App.ID,
					Confidence: m.Confidence,
					Evidence:   schema.Evidence{"kind": "platform_record", "platform": "slack", "agent_id": a.App.ID, "environment": "approved"},
				}, idkit.Extra{App: m.Agent.Name})
			}
			cursor = env.ResponseMetadata.NextCursor
			if cursor == "" {
				break
			}
		}
	}
	p.out.Read++
	return nil
}

// location is where an audit entry's action happened: a workspace, or the
// whole Enterprise organization.
type location struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// workspace is the workspace's id, or "" when the location is not one.
func (l location) workspace() string {
	if l.Type == "workspace" {
		return l.ID
	}
	return ""
}

// uninstalls holds the time of the latest uninstall of each app: anywhere, of
// the whole organization, and of each workspace.
type uninstalls struct {
	anywhere, everywhere map[string]int64
	workspace            map[[2]string]int64
}

func (u uninstalls) add(e entry) {
	app, ws := e.Entity.App.ID, e.Context.Location.workspace()
	u.anywhere[app] = max(u.anywhere[app], e.DateCreate)
	if ws == "" { // the organization's, or one that does not say where
		u.everywhere[app] = max(u.everywhere[app], e.DateCreate)
		return
	}
	k := [2]string{app, ws}
	u.workspace[k] = max(u.workspace[k], e.DateCreate)
}

// follow reports whether an uninstall came after the install and took it away.
// An uninstall in one workspace leaves another workspace's install in place. An
// install that does not say where it was made is taken away by any of them.
func (u uninstalls) follow(e entry) bool {
	app, at := e.Entity.App.ID, e.Context.Location
	switch ws := at.workspace(); {
	case ws != "":
		return max(u.everywhere[app], u.workspace[[2]string{app, ws}]) > e.DateCreate
	case at.Type == "enterprise":
		return u.everywhere[app] > e.DateCreate
	}
	return u.anywhere[app] > e.DateCreate
}

// entry is the part of an audit log entry the connector reads.
type entry struct {
	DateCreate int64  `json:"date_create"`
	Action     string `json:"action"`
	Actor      struct {
		User struct {
			Email string `json:"email"`
		} `json:"user"`
	} `json:"actor"`
	Entity struct {
		App struct {
			ID        string   `json:"id"`
			Name      string   `json:"name"`
			Scopes    []string `json:"scopes"`
			BotScopes []string `json:"bot_scopes"`
		} `json:"app"`
	} `json:"entity"`
	Context struct {
		Location location `json:"location"`
	} `json:"context"`
}

// observeAudit reads the app installs since the last pass: one observation per
// install of a known agent, its installer's, at its own time, so reading it
// again adds nothing new. An install the app's uninstall followed in what this
// pass read is left out: it is not in place. See uninstalls for which uninstall
// follows which install.
func (p *pass) observeAudit(ctx context.Context, st state, sink *idkit.Sink) (state, error) {
	const reason = "Slack audit logs need the Enterprise plan (Enterprise Grid) and an org Owner's token with auditlogs:read, installed on the whole organization."
	oldest := p.in.Now.Add(-auditLookback).Unix()
	if st.AuditOldest > oldest {
		oldest = st.AuditOldest
	}
	var installs []entry
	uninstalled := uninstalls{anywhere: map[string]int64{}, everywhere: map[string]int64{}, workspace: map[[2]string]int64{}}
	cursor := ""
	complete := false
	for i := 0; i < maxPages; i++ {
		q := url.Values{"action": {auditActions}, "oldest": {strconv.FormatInt(oldest, 10)}, "limit": {"1000"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Entries []entry `json:"entries"`
		}
		var env envelope
		code, err := p.get(ctx, p.audit+"/logs?"+q.Encode(), "/logs", "slack-audit", &page, &env)
		if err != nil {
			return st, p.failed(err, GapAuditLogs)
		}
		if code != "" {
			return st, p.refusal(code, GapAuditLogs, reason)
		}
		p.out.Read += len(page.Entries)
		for _, e := range page.Entries {
			if e.Action == "app_uninstalled" {
				uninstalled.add(e)
				continue
			}
			installs = append(installs, e)
		}
		cursor = env.ResponseMetadata.NextCursor
		if cursor == "" {
			complete = true
			break
		}
	}
	p.out.Read++
	next := st
	if complete {
		next.AuditOldest = p.in.Now.Add(-auditLatency).Unix()
	} else {
		idkit.Gap(p.out, p.in.Log, GapBacklog, connector.CodeLimitReached, "Slack's audit log holds more app installs than one pass reads, so the rest are not seen.")
	}
	seen := map[string]bool{}
	var out []schema.Observation
	leftOut := false
	for _, e := range installs {
		a := e.Entity.App
		m, ok := p.bundle.MatchGrant(signatures.Grant{Provider: Provider, ClientID: a.ID, Name: a.Name})
		if !ok || a.ID == "" || uninstalled.follow(e) {
			continue
		}
		person := strings.ToLower(e.Actor.User.Email)
		if !schema.ValidAddress(person) {
			p.out.LeaveOut()
			continue
		}
		when := idkit.UTCSecond(time.Unix(e.DateCreate, 0))
		evidence := schema.Evidence{"kind": "oauth_grant", "provider": Provider, "client_id": a.ID, "granted_at": when}
		// A bot, the usual form of an agent here, has scopes of its own.
		scopes, dropped := schema.ValidScopes(slices.Concat(a.Scopes, a.BotScopes))
		if dropped > 0 {
			leftOut = true
		}
		if len(scopes) > 0 {
			evidence["scopes"] = scopes
		}
		key := a.ID + " " + person + " " + when + " " + strings.Join(scopes, " ")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, schema.Observation{
			Kind: schema.KindAgent, Source: "saas:slack", ObservedAt: when, Layer: 4, AgentType: "personal_agent",
			Name: m.Agent.Name, Fingerprint: "oauth:" + a.ID + ":" + person, Confidence: m.Confidence,
			Evidence: evidence, Person: person,
		})
	}
	if leftOut {
		idkit.Gap(p.out, p.in.Log, connector.GapValuesLeftOut, connector.CodeValuesLeftOut, "Some scopes were left out because the report cannot hold them.")
	}
	// Two installs by one person and app in one second differ only in their
	// scopes, so the scopes are the last part of the key.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Fingerprint != b.Fingerprint {
			return a.Fingerprint < b.Fingerprint
		}
		if a.ObservedAt != b.ObservedAt {
			return a.ObservedAt < b.ObservedAt
		}
		return scopeKey(a) < scopeKey(b)
	})
	for _, o := range out {
		sink.Add(o, idkit.Extra{App: o.Name})
	}
	return next, nil
}

// scopeKey is an observation's scopes as one string, for ordering.
func scopeKey(o schema.Observation) string {
	if v, ok := o.Evidence["scopes"].([]string); ok {
		return strings.Join(v, " ")
	}
	return ""
}
