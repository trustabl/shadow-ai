package repos

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// What GitHub says about an organization itself, beside the code in its repos.
// Each read needs a permission the code scan does not, so a credential without
// it is common. Then the read is a named gap, and the pass goes on.

// What a GitHub App needs for each read.
const (
	permApps   = "organization_administration"
	permAlerts = "secret_scanning_alerts"
)

// orgGaps names what readOrg reads, for an organization it never got to.
func (h *githubHost) orgGaps() []string { return []string{GapInstalledApps, GapLeakedKeys} }

// readOrg reads what GitHub says about org itself, on github.com only. An
// Enterprise Server gives apps ids of its own, and one that is too old to know
// hide_secret would answer with the secrets. On ghe.com neither was checked yet.
func (h *githubHost) readOrg(ctx context.Context, org string, l listing, in connector.Input, out *connector.Output) {
	if h.nameHost != githubDefaultHost {
		for _, g := range h.orgGaps() {
			out.AddGap(g, connector.CodeNotVisible)
		}
		return
	}
	if err := h.installedApps(ctx, org, in, out); err != nil {
		out.AddGap(GapInstalledApps, orgCode(err))
	}
	if err := h.leakedKeys(ctx, org, l, in, out); err != nil {
		out.AddGap(GapLeakedKeys, orgCode(err))
	}
}

// orgCode is the reason a read of an organization failed. GitHub answers 404
// where the credential may not look.
func orgCode(err error) string {
	if connector.IsStatus(err, http.StatusNotFound) {
		return connector.CodeMissingPermission
	}
	return syncCode(githubError(err))
}

// orgPage reads one page of a list about org. need is the permission a GitHub
// App must hold for it. An App without it sends nothing.
func (h *githubHost) orgPage(ctx context.Context, org, need, rawURL, template string, to any) (http.Header, error) {
	if h.app != nil {
		held, err := h.app.holds(ctx, org, need)
		if err != nil {
			return nil, err
		}
		if !held {
			return nil, connector.Problemf(connector.CodeMissingPermission, "the GitHub App does not hold %s", need)
		}
	}
	resp, err := h.getRaw(ctx, org, rawURL, template, githubJSON, 0)
	if err != nil {
		return nil, err
	}
	return resp.Header, resp.JSON(to)
}

// errOrgCut says that a list about an organization did not end where it should.
func errOrgCut() error {
	return connector.Problemf(connector.CodeProviderError, "GitHub's list was cut short")
}

// githubInstall is one app installed on an organization. Its name is not here:
// an app is known by its id, and one that is not known is only counted.
type githubInstall struct {
	AppID       int64             `json:"app_id"`
	Repos       string            `json:"repository_selection"`
	Permissions map[string]string `json:"permissions"`
	CreatedAt   string            `json:"created_at"`
	SuspendedAt string            `json:"suspended_at"`
}

// installedApps adds the AI apps installed on org.
func (h *githubHost) installedApps(ctx context.Context, org string, in connector.Input, out *connector.Output) error {
	next := h.api + "/orgs/" + url.PathEscape(org) + "/installations?per_page=100"
	for page := 0; next != ""; page++ {
		if page == maxListPages || !connector.SameOrigin(h.api, next) {
			return errOrgCut()
		}
		var list struct {
			Installations []githubInstall `json:"installations"`
		}
		header, err := h.orgPage(ctx, org, permApps, next, "/orgs/{org}/installations", &list)
		if err != nil {
			return err
		}
		if list.Installations == nil {
			return errOrgCut()
		}
		out.Read += len(list.Installations)
		for _, rec := range list.Installations {
			id := strconv.FormatInt(rec.AppID, 10)
			if m, ok := in.Signatures.MatchGrant(signatures.Grant{Provider: GitHubID, ClientID: id}); ok {
				addApp(strings.ToLower(org), id, m, rec, in.Now, out)
			}
		}
		next = connector.NextLink(header)
	}
	out.Read++
	return nil
}

// addApp adds one AI app installed on org: the agent, the permissions it was
// given, and what the installation says. Whoever installed it is not in the
// list, so its owner was not looked for.
func addApp(org, id string, m signatures.GrantMatch, rec githubInstall, now time.Time, out *connector.Output) {
	var all []string
	for name, access := range rec.Permissions {
		all = append(all, name+":"+access)
	}
	slices.Sort(all)
	scopes, left := schema.ValidScopes(all)
	if left > 0 {
		out.AddGap(GapInstalledApps, connector.CodeValuesLeftOut)
	}

	grant := schema.Evidence{"kind": "oauth_grant", "provider": GitHubID, "client_id": id}
	attrs := schema.Attributes{"provider": GitHubID, "client_id": id, "admin_consent": true, "app": m.Agent.Name}
	if len(scopes) > 0 {
		grant["scopes"], attrs["scopes"] = scopes, slices.Clone(scopes)
	}
	// A date after this machine's clock would cost the app its record.
	if t, err := time.Parse(time.RFC3339, rec.CreatedAt); err == nil && !t.After(now) {
		at := t.UTC().Format(time.RFC3339)
		grant["granted_at"], attrs["granted_at"] = at, at
	}
	record := schema.Evidence{"kind": "platform_record", "platform": GitHubID, "agent_id": id, "environment": org, "status": "active"}
	if rec.SuspendedAt != "" {
		record["status"] = "suspended"
	}
	if rec.Repos == "all" || rec.Repos == "selected" {
		record["connectors"] = []string{"repos:" + rec.Repos}
	}

	fingerprint := "platform:" + GitHubID + ":" + org + "/" + id
	base := schema.Observation{
		Source:     "saas:" + GitHubID,
		ObservedAt: now.UTC().Format(time.RFC3339),
		Confidence: m.Confidence,
		Keys:       []string{"oauth-client:" + GitHubID + ":" + id, fingerprint},
	}
	given := base
	given.Kind, given.Role, given.Evidence, given.Attributes = schema.KindGrant, schema.RoleAccess, grant, attrs
	agent := base
	agent.Kind, agent.Role, agent.Layer, agent.AgentType = schema.KindAgent, schema.RoleFound, 4, "personal_agent"
	agent.Name, agent.Fingerprint = m.Agent.Name+" (installed on "+org+")", fingerprint
	installed := agent
	agent.Evidence, installed.Evidence = maps.Clone(grant), record
	out.Observations = append(out.Observations, agent, given, installed)
	out.OwnerNotRead = append(out.OwnerNotRead, fingerprint)
}

// githubAlert is one secret scanning alert. It has no field for the secret, and
// leakedKeys asks GitHub to leave it out of the answer.
type githubAlert struct {
	State      string `json:"state"`
	Type       string `json:"secret_type"`
	Validity   string `json:"validity"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// leakRank orders how bad a leaked key is.
var leakRank = map[string]int{"": 0, "low": 1, "high": 2, "critical": 3}

// leakSeverity is how bad an open alert is, by whether GitHub says the key still
// works. For many kinds of key it cannot tell.
func leakSeverity(validity string) string {
	switch validity {
	case "active":
		return "critical"
	case "inactive":
		return "low"
	}
	return "high"
}

// leakedKeys notes the worst open alert on a key of an AI provider in each repo
// of org. A repo with none is clean only when the whole list was read and GitHub
// says it scans that repo, so any other repo is a gap.
func (h *githubHost) leakedKeys(ctx context.Context, org string, l listing, in connector.Input, out *connector.Output) error {
	var types []string
	for _, t := range in.Signatures.SecretTypes {
		types = append(types, t.Type)
	}
	if len(types) == 0 {
		return connector.Problemf(connector.CodeProviderError, "the detection data lists no kind of key")
	}
	if out.LeakedKeys == nil {
		out.LeakedKeys = map[string]string{}
	}
	for page, after := 0, ""; ; page++ {
		if page == maxListPages {
			return errOrgCut()
		}
		// Every page is asked for in full, not by the link of the page before, so
		// hide_secret is always there.
		query := url.Values{
			"state": {"open"}, "hide_secret": {"true"}, "secret_type": {strings.Join(types, ",")},
			"per_page": {"100"}, "after": {after},
		}
		var alerts []githubAlert
		header, err := h.orgPage(ctx, org, permAlerts,
			h.api+"/orgs/"+url.PathEscape(org)+"/secret-scanning/alerts?"+query.Encode(), "/orgs/{org}/secret-scanning/alerts", &alerts)
		if err != nil {
			return err
		}
		if alerts == nil {
			return errOrgCut()
		}
		out.Read += len(alerts)
		for _, a := range alerts {
			repo, ok := h.nameOf(a.Repository.FullName)
			if !ok || a.State != "open" || !slices.Contains(types, a.Type) {
				continue
			}
			if s := leakSeverity(a.Validity); leakRank[s] > leakRank[out.LeakedKeys[repo]] {
				out.LeakedKeys[repo] = s
			}
		}
		next := connector.NextLink(header)
		if next == "" {
			break
		}
		u, err := url.Parse(next)
		if err != nil || u.Query().Get("after") == "" || u.Query().Get("after") == after {
			return errOrgCut()
		}
		after = u.Query().Get("after")
	}
	out.Read++
	for _, r := range l.Repos {
		if out.LeakedKeys[r.Name] != "" {
			continue
		}
		if r.LooksForSecrets {
			out.LeakedKeys[r.Name] = ""
		} else {
			out.AddGap(GapLeakedKeys, connector.CodeNotVisible)
		}
	}
	return nil
}
