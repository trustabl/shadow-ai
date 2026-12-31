package repos

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	githubDefaultAPI  = "https://api.github.com"
	githubDefaultGit  = "https://github.com"
	githubDefaultHost = "github.com"
	githubAPIName     = "github"
)

var (
	githubOrgName  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	githubAppID    = regexp.MustCompile(`^(?:[1-9][0-9]{0,11}|Iv[0-9A-Za-z.]{1,40})$`)
	githubFullPath = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

func githubCheckOrg(v string) string {
	if !githubOrgName.MatchString(v) {
		return "must be a GitHub organization name"
	}
	return ""
}

func githubCheckAppID(v string) string {
	if !githubAppID.MatchString(v) {
		return "must be the GitHub App's ID or client ID"
	}
	return ""
}

// githubProvider is the GitHub provider.
func githubProvider() provider {
	return provider{
		id:   GitHubID,
		name: "GitHub organization repos",
		spec: connector.Spec{
			Settings: []connector.Field{
				orgsField(githubCheckOrg),
				urlField(githubDefaultGit, func(_ context.Context, env connector.Env) (address, elsewhere string) { return githubServer(env) }),
				{Name: "app_id", Check: githubCheckAppID},
				maxReposField(),
			},
			Credentials: []connector.CredentialForm{
				{Name: "token", Fields: []connector.Field{{Name: "token", Required: true, Check: checkToken}}},
				{Name: "app", Fields: []connector.Field{{Name: "private_key", Required: true}}},
			},
			FormSettings:    map[string][]string{"app": {"app_id"}},
			AddressSettings: []string{"url"},
			Permissions: []string{
				"Read access to Contents and Metadata on the organization's repositories, through a fine-grained token or a GitHub App. A classic token needs repo, which can also write.",
				"Optional, to list the AI apps installed on the organization: read access to the organization's Administration, for an organization owner or a GitHub App. A classic token needs read:org.",
				"Optional, to check for leaked keys of AI providers: read access to Secret scanning alerts, for an organization owner, a security manager or a GitHub App. A classic token needs repo or security_events.",
			},
		},
		probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "gh"},
			{Kind: connector.ProbeEnv, Name: "GH_TOKEN"},
			{Kind: connector.ProbeEnv, Name: "GITHUB_TOKEN"},
		},
		gaps:     []string{GapDefaultBranchOnly, GapReposPrefiltered, GapCommittersNotRead, GapArchivedRepos},
		sideGaps: []string{GapInstalledApps, GapLeakedKeys},
		tested:   connector.Tested{Date: "2026-12-17", Tenant: connector.TenantFree},
		open:     githubOpen,
		detect:   githubDetect,
	}
}

// githubTenancy ends the address of an enterprise that has data residency:
// SUBDOMAIN.ghe.com. GitHub runs it as it runs github.com, so its API has an address of
// its own, and gh takes its login from the same variables.
const githubTenancy = ".ghe.com"

func isTenancy(server string) bool { return strings.HasSuffix(hostOf(server), githubTenancy) }

// githubAPI is the address of the REST API of the company server at address server.
func githubAPI(server string) string {
	if isTenancy(server) {
		return strings.Replace(server, "://", "://api.", 1)
	}
	return server + "/api/v3"
}

// tenancyOf gives the address of an enterprise's repos for the one of its API. Any
// other address stays as it is.
func tenancyOf(server string) string {
	if s := strings.Replace(strings.ToLower(server), "://api.", "://", 1); isTenancy(s) {
		return s
	}
	return server
}

// githubBases gives the API base, the git base and the host name used in
// repo names, for an optional address of a company's own server.
func githubBases(in connector.Input) (api, git, nameHost string, err error) {
	api, git, nameHost = githubDefaultAPI, githubDefaultGit, githubDefaultHost
	if u := strings.TrimSpace(in.Settings["url"]); u != "" {
		if checkBaseURL(u) != "" {
			return "", "", "", connector.Problemf(connector.CodeProviderError, "the GitHub address is not valid")
		}
		if hostOf(u) != githubDefaultHost {
			u = tenancyOf(strings.TrimRight(u, "/"))
			api, git, nameHost = githubAPI(u), u, hostOf(u)
		}
	}
	api = in.Endpoint("github-api", api)
	git = in.Endpoint("github-git", git)
	for _, b := range []*string{&api, &git} {
		parsed, e := in.Client.BaseURL(*b)
		if e != nil {
			return "", "", "", connector.Problemf(connector.CodeProviderError, "the GitHub address is not valid")
		}
		*b = parsed.String()
	}
	return api, git, nameHost, nil
}

func githubOpen(in connector.Input, s *session) (host, error) {
	api, git, nameHost, err := githubBases(in)
	if err != nil {
		return nil, err
	}
	h := &githubHost{s: s, api: api, git: git, nameHost: nameHost}
	switch {
	case in.Credential["token"] != "":
		h.token = in.Credential["token"]
	case in.Credential["private_key"] != "":
		appID := strings.TrimSpace(in.Settings["app_id"])
		if appID == "" {
			return nil, connector.Problemf(connector.CodeCredentialRefused, "the GitHub App needs its app_id setting")
		}
		a, err := newAppAuth(s, api, appID, in.Credential["private_key"])
		if err != nil {
			return nil, connector.Problemf(connector.CodeCredentialRefused, "%s", err.Error())
		}
		h.app = a
	default:
		return nil, connector.Problemf(connector.CodeCredentialRefused, "a GitHub token or App key is needed")
	}
	return h, nil
}

// githubHost is GitHub opened for one pass.
type githubHost struct {
	s        *session
	api, git string
	nameHost string
	token    string
	app      *appAuth
}

// bearerFor is the token to send for org.
func (h *githubHost) bearerFor(ctx context.Context, org string) (string, error) {
	if h.app != nil {
		return h.app.token(ctx, org)
	}
	if h.token == "" {
		return "", connector.Problemf(connector.CodeCredentialRefused, "the GitHub credential is no longer held")
	}
	return h.token, nil
}

// githubError turns a refusal into a Problem, so nothing of the request
// reaches the error.
func githubError(err error) error {
	var ae *connector.APIError
	if errors.As(err, &ae) {
		return ae.Problem()
	}
	return err
}

// get sends one GET as org. A refusal becomes a Problem.
func (h *githubHost) get(ctx context.Context, org, rawURL, template, accept string, maxBody int64) (*connector.Response, error) {
	resp, err := h.getRaw(ctx, org, rawURL, template, accept, maxBody)
	if err != nil {
		return resp, githubError(err)
	}
	return resp, nil
}

// getRaw sends one GET as org and leaves a refusal as an *connector.APIError,
// so a caller can look at its status.
func (h *githubHost) getRaw(ctx context.Context, org, rawURL, template, accept string, maxBody int64) (*connector.Response, error) {
	tok, err := h.bearerFor(ctx, org)
	if err != nil {
		return nil, err
	}
	resp, err := h.s.do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			URL:      rawURL,
			Template: template,
			MaxBody:  maxBody,
			Header: http.Header{
				"Authorization":        {bearer(tok)},
				"Accept":               {accept},
				"X-Github-Api-Version": {"2022-11-28"},
			},
		}, nil
	})
	return resp, err
}

const githubJSON = "application/vnd.github+json"

func (h *githubHost) repos(ctx context.Context, org string) (listing, error) {
	var l listing
	var kept []orgRepo
	next := h.api + "/orgs/" + url.PathEscape(org) + "/repos?type=all&per_page=100"
	for page := 0; next != "" && page < maxListPages; page++ {
		resp, err := h.getRaw(ctx, org, next, "/orgs/{org}/repos", githubJSON, 0)
		if err != nil {
			l.Repos, _ = sortRepos(kept)
			return l, err
		}
		var recs []struct {
			FullName      string `json:"full_name"`
			DefaultBranch string `json:"default_branch"`
			Archived      bool   `json:"archived"`
			Disabled      bool   `json:"disabled"`
			Size          int64  `json:"size"`
			// Only an admin of the repo is shown this.
			Security struct {
				SecretScanning struct {
					Status string `json:"status"`
				} `json:"secret_scanning"`
			} `json:"security_and_analysis"`
		}
		if err := resp.JSON(&recs); err != nil {
			l.Repos, _ = sortRepos(kept)
			return l, err
		}
		for _, rec := range recs {
			l.Records++
			if rec.Archived || rec.Disabled {
				continue
			}
			name, ok := h.nameOf(rec.FullName)
			if !ok {
				l.Unnamed++
				continue
			}
			kept = append(kept, orgRepo{
				Name:            name,
				Org:             org,
				Branch:          rec.DefaultBranch,
				Clone:           h.git + "/" + rec.FullName + ".git",
				Bytes:           max(rec.Size, 0) * 1024,
				LooksForSecrets: rec.Security.SecretScanning.Status == "enabled",
				ref:             rec.FullName,
			})
		}
		next = connector.NextLink(resp.Header)
		if next != "" && !connector.SameOrigin(h.api, next) {
			next = ""
		}
	}
	var dropped int
	l.Repos, dropped = sortRepos(kept)
	l.Unnamed += dropped
	if next != "" {
		return l, connector.Problemf(connector.CodeProviderError, "the organization has more repos than one pass lists")
	}
	return l, nil
}

// nameOf checks a full_name and gives the repo's name, host/owner/repo in
// lowercase.
func (h *githubHost) nameOf(full string) (string, bool) {
	if !githubFullPath.MatchString(full) {
		return "", false
	}
	for _, seg := range strings.Split(full, "/") {
		if seg == "." || seg == ".." {
			return "", false
		}
	}
	return schema.RepoName(h.nameHost + "/" + full)
}

func (h *githubHost) paths(ctx context.Context, r orgRepo) ([]string, bool, error) {
	if r.Branch == "" || strings.Contains(r.Branch, "/") {
		return nil, false, nil
	}
	u := h.api + "/repos/" + escapePath(r.ref) + "/git/trees/" + url.PathEscape(r.Branch) + "?recursive=1"
	resp, err := h.getRaw(ctx, r.Org, u, "/repos/{owner}/{repo}/git/trees/{ref}", githubJSON, maxPathListBytes)
	if err != nil {
		var ae *connector.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusConflict {
			// GitHub answers 409 for a repository with no commits.
			return nil, true, nil
		}
		return nil, false, githubError(err)
	}
	var out struct {
		Tree []struct {
			Path string `json:"path"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if err := resp.JSON(&out); err != nil {
		return nil, false, err
	}
	paths := make([]string, 0, len(out.Tree))
	for _, n := range out.Tree {
		paths = append(paths, n.Path)
	}
	return paths, !out.Truncated, nil
}

func (h *githubHost) file(ctx context.Context, r orgRepo, p string) ([]byte, error) {
	u := h.api + "/repos/" + escapePath(r.ref) + "/contents/" + escapePath(p) + "?ref=" + url.QueryEscape(r.Branch)
	resp, err := h.get(ctx, r.Org, u, "/repos/{owner}/{repo}/contents/{path}", "application/vnd.github.raw+json", maxManifestBytes)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (h *githubHost) gitAuth(ctx context.Context, r orgRepo) (string, error) {
	tok, err := h.bearerFor(ctx, r.Org)
	if err != nil {
		return "", err
	}
	return basicAuth("x-access-token", tok), nil
}

func (h *githubHost) forget() {
	h.token = ""
	if h.app != nil {
		h.app.forget()
	}
}

// githubServer is the address of the server that a login found on this machine is for:
// the one in GH_HOST, else github.com. An address that a run refuses, such as one with
// plain http, is given as it is, so nothing is sent there and the reason is told. Without
// GH_HOST, other is the variable that names another server, or "".
func githubServer(env connector.Env) (server, other string) {
	gh, _ := env.Getenv("GH_HOST")
	if gh = strings.TrimSpace(gh); gh != "" {
		if server = tenancyOf(addressOf(gh)); hostOf(server) == githubDefaultHost {
			server = githubDefaultGit
		}
		return server, ""
	}
	// A CI job, Terraform, semantic-release and hub take the server of the same tokens
	// from these.
	names := []string{"GITHUB_SERVER_URL", "GITHUB_API_URL", "GITHUB_BASE_URL", "GITHUB_URL", "GH_URL", "GITHUB_HOST"}
	// For gh, it is OWNER/REPO, HOST/OWNER/REPO, or the address of a repo.
	if repo, _ := env.Getenv("GH_REPO"); strings.Contains(repo, ":") || strings.Count(repo, "/") > 1 {
		names = append(names, "GH_REPO")
	}
	return githubDefaultGit, elsewhere(env, []string{githubDefaultHost, "www." + githubDefaultHost, hostOf(githubDefaultAPI)}, names...)
}

// githubDetect borrows a token from GitHub's own variables or the gh
// program, and checks it with the rate limit call. The server is the one in GH_HOST,
// else github.com. It is given also when there is no token.
func githubDetect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	server, other := githubServer(env)
	av := connector.Availability{Elsewhere: other}
	api, vars := githubDefaultAPI, []string{"GH_TOKEN", "GITHUB_TOKEN"}
	if server != githubDefaultGit {
		api = githubAPI(server)
		av.Settings = map[string]string{"url": server}
		if !isTenancy(server) {
			vars = []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
		}
	}
	usable := checkBaseURL(server) == ""
	token, from := firstVar(env, vars...)
	if token != "" && other != "" {
		av.Note = notBorrowed(from, "it may be for the server in "+other)
		return av, nil
	}
	if token == "" && usable {
		if v, ok := commandToken(ctx, env, "gh", "auth", "token", "--hostname", strings.TrimPrefix(server, "https://")); ok {
			token, from = v, "gh auth token"
		}
	}
	if token == "" {
		return av, nil
	}
	av.Detected, av.Credential, av.From = true, map[string]string{"token": token}, from
	if env.Client == nil || !usable {
		return av, nil
	}
	_, err := env.Client.Do(ctx, func() (*connector.Request, error) {
		base, err := env.Client.BaseURL(api)
		if err != nil {
			return nil, err
		}
		return &connector.Request{
			URL:      base.String() + "/rate_limit",
			Template: "/rate_limit",
			API:      githubAPIName,
			Header: http.Header{
				"Authorization":        {bearer(token)},
				"Accept":               {githubJSON},
				"X-Github-Api-Version": {"2022-11-28"},
			},
		}, nil
	})
	var ae *connector.APIError
	switch {
	case err == nil:
		av.Validated = true
	case errors.As(err, &ae) && ae.Status == http.StatusUnauthorized:
		// A refused token never leaves Detect.
		av.Credential = nil
		return av, connector.Problemf(connector.CodeCredentialRefused, "GitHub refused the token")
	}
	return av, nil
}
