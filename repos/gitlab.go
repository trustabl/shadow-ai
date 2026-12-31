package repos

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
)

const (
	gitlabDefaultBase = "https://gitlab.com"
	gitlabAPIName     = "gitlab-api"
	gitlabGitName     = "gitlab-git"
	gitlabUser        = "oauth2"
)

var (
	gitlabGroupPattern = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*(/[A-Za-z0-9_.][A-Za-z0-9_.-]*)*$`)
	gitlabPathPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$`)
)

// gitlabCheckGroup is a Field.Check for a group path.
func gitlabCheckGroup(v string) string {
	if len(v) > 255 || !gitlabGroupPattern.MatchString(v) {
		return "must be a GitLab group path"
	}
	return ""
}

// gitlabProvider is the GitLab code host: gitlab.com or a self-managed one.
func gitlabProvider() provider {
	return provider{
		id:   GitLabID,
		name: "GitLab group repos",
		spec: connector.Spec{
			Settings: []connector.Field{
				orgsField(gitlabCheckGroup),
				urlField(gitlabDefaultBase, func(ctx context.Context, env connector.Env) (address, elsewhere string) {
					address, elsewhere, _ = gitlabServer(ctx, env)
					return address, elsewhere
				}),
				maxReposField(),
			},
			Credentials: []connector.CredentialForm{
				{Name: "token", Fields: []connector.Field{{Name: "token", Required: true, Check: checkToken}}},
			},
			AddressSettings: []string{"url"},
			Permissions: []string{
				"A personal, group or project access token with read_api and read_repository, from an account with at least the Reporter role in the group.",
			},
		},
		probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "glab"},
			{Kind: connector.ProbeEnv, Name: "GITLAB_TOKEN"},
		},
		gaps:   []string{GapDefaultBranchOnly, GapReposPrefiltered, GapCommittersNotRead, GapArchivedRepos},
		tested: connector.Tested{Date: "2026-12-17", Tenant: connector.TenantFree},
		open:   gitlabOpenHost,
		detect: gitlabDetect,
	}
}

// gitlabHost is a GitLab API opened for one pass.
type gitlabHost struct {
	s     *session
	api   string
	git   string
	name  string
	token string
}

func gitlabOpenHost(in connector.Input, s *session) (host, error) {
	base := strings.TrimSpace(in.Settings["url"])
	if base == "" {
		base = gitlabDefaultBase
	}
	apiBase, err := gitlabBase(in, in.Endpoint(gitlabAPIName, base))
	if err != nil {
		return nil, err
	}
	gitBase, err := gitlabBase(in, in.Endpoint(gitlabGitName, base))
	if err != nil {
		return nil, err
	}
	nameBase, err := gitlabBase(in, base)
	if err != nil {
		return nil, err
	}
	token := in.Credential["token"]
	if checkToken(token) != "" {
		return nil, connector.Problemf(connector.CodeCredentialRefused, "the GitLab token is missing or not valid")
	}
	return &gitlabHost{
		s:     s,
		api:   apiBase + "/api/v4",
		git:   gitBase,
		name:  hostOf(nameBase),
		token: token,
	}, nil
}

// gitlabBase checks an address and returns it without a trailing slash.
func gitlabBase(in connector.Input, raw string) (string, error) {
	u, err := in.Client.BaseURL(raw)
	if err != nil {
		return "", connector.Problemf(connector.CodeUnreachable, "the GitLab address is not usable: %v", err)
	}
	return u.String(), nil
}

func (h *gitlabHost) headers() http.Header {
	return http.Header{"Authorization": {bearer(h.token)}}
}

// gitlabNext reads X-Next-Page. It is "" on the last page, and an error when
// it is not a page after the current one.
func gitlabNext(resp *connector.Response, page int) (int, error) {
	v := strings.TrimSpace(resp.Header.Get("X-Next-Page"))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= page || n > maxListPages {
		return 0, connector.Problemf(connector.CodeProviderError, "GitLab gave a page link that is not a next page")
	}
	return n, nil
}

type gitlabProject struct {
	ID                int64  `json:"id"`
	PathWithNamespace string `json:"path_with_namespace"`
	DefaultBranch     string `json:"default_branch"`
	Archived          bool   `json:"archived"`
	EmptyRepo         bool   `json:"empty_repo"`
	Statistics        struct {
		RepositorySize int64 `json:"repository_size"`
	} `json:"statistics"`
}

func (h *gitlabHost) repos(ctx context.Context, org string) (listing, error) {
	var out listing
	group := url.PathEscape(org)
	for page := 1; ; {
		var projects []gitlabProject
		resp, err := h.s.getJSON(ctx, connector.Request{
			URL: h.api + "/groups/" + group + "/projects?include_subgroups=true&archived=false&statistics=true&per_page=" +
				strconv.Itoa(pageSize) + "&order_by=id&sort=asc&page=" + strconv.Itoa(page),
			Template: "/groups/{group}/projects",
			Header:   h.headers(),
		}, &projects)
		if err != nil {
			return out, err
		}
		for _, p := range projects {
			out.Records++
			if p.Archived || p.EmptyRepo || p.DefaultBranch == "" {
				continue
			}
			if !gitlabPathPattern.MatchString(p.PathWithNamespace) {
				out.Unnamed++
				continue
			}
			out.Repos = append(out.Repos, orgRepo{
				Name:   h.name + "/" + strings.ToLower(p.PathWithNamespace),
				Org:    org,
				Branch: p.DefaultBranch,
				Clone:  h.git + "/" + p.PathWithNamespace + ".git",
				Bytes:  p.Statistics.RepositorySize,
				ref:    strconv.FormatInt(p.ID, 10),
			})
		}
		next, err := gitlabNext(resp, page)
		if err != nil {
			return out, err
		}
		if next == 0 {
			return out, nil
		}
		page = next
	}
}

func (h *gitlabHost) paths(ctx context.Context, r orgRepo) ([]string, bool, error) {
	var paths []string
	size := 0
	for page := 1; ; {
		var entries []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		}
		resp, err := h.s.getJSON(ctx, connector.Request{
			URL: h.api + "/projects/" + url.PathEscape(r.ref) + "/repository/tree?ref=" + url.QueryEscape(r.Branch) +
				"&recursive=true&per_page=" + strconv.Itoa(pageSize) + "&page=" + strconv.Itoa(page),
			Template: "/projects/{id}/repository/tree",
			Header:   h.headers(),
		}, &entries)
		if err != nil {
			return nil, false, err
		}
		for _, e := range entries {
			if e.Type != "blob" {
				continue
			}
			size += len(e.Path) + 1
			if size > maxPathListBytes {
				return paths, false, nil
			}
			paths = append(paths, e.Path)
		}
		next, err := gitlabNext(resp, page)
		if err != nil {
			return paths, false, err
		}
		if next == 0 {
			return paths, true, nil
		}
		if page >= maxTreePages {
			return paths, false, nil
		}
		page = next
	}
}

func (h *gitlabHost) file(ctx context.Context, r orgRepo, p string) ([]byte, error) {
	resp, err := h.s.do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			URL: h.api + "/projects/" + url.PathEscape(r.ref) + "/repository/files/" + url.PathEscape(p) +
				"/raw?ref=" + url.QueryEscape(r.Branch),
			Template: "/projects/{id}/repository/files/{path}/raw",
			Header:   h.headers(),
			MaxBody:  maxManifestBytes,
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (h *gitlabHost) gitAuth(context.Context, orgRepo) (string, error) {
	return basicAuth(gitlabUser, h.token), nil
}

func (h *gitlabHost) forget() { h.token = "" }

// gitlabDetect borrows a token from GITLAB_TOKEN or the glab CLI and asks
// GitLab who it is. The server is given also when there is no token.
func gitlabDetect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	base, other, err := gitlabServer(ctx, env)
	av := connector.Availability{Elsewhere: other}
	if base != gitlabDefaultBase {
		av.Settings = map[string]string{"url": base}
	}
	// since says why a token in a variable may be for another server than the one at base.
	since := ""
	if job, _ := env.Getenv("CI_SERVER_URL"); other != "" {
		since = "it may be for the server in " + other
	} else if err != nil && strings.TrimSpace(job) == "" {
		since = "glab did not say which server it is for"
	}
	token, from := firstVar(env, "GITLAB_TOKEN")
	variable := from
	if _, name, _ := strings.Cut(base, "://"); token == "" && name != "" {
		if t, ok := commandToken(ctx, env, "glab", "config", "get", "token", "--host", name); ok {
			token, from = t, "glab config get token"
			// glab prints the token of one of these before the login it keeps for the server.
			if v, name := firstVar(env, "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"); v == t {
				variable = name
			}
		}
	}
	if variable != "" && since != "" {
		av.Note = notBorrowed(variable, since)
		return av, nil
	}
	// The probes (glab, GITLAB_TOKEN) are checked by the caller, so only a
	// token marks the source found here.
	if token == "" {
		return av, nil
	}
	av.Detected, av.From = true, from
	if env.Client == nil || checkBaseURL(base) != "" {
		av.Credential = map[string]string{"token": token}
		return av, nil
	}
	resp, err := env.Client.Do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			URL:      base + "/api/v4/user",
			Template: "/api/v4/user",
			API:      gitlabAPIName,
			Header:   http.Header{"Authorization": {bearer(token)}},
		}, nil
	})
	status := 0
	if resp != nil {
		status = resp.Status
	}
	var ae *connector.APIError
	if errors.As(err, &ae) && status == 0 {
		status = ae.Status
	}
	switch {
	case err == nil || status == http.StatusForbidden:
		av.Validated = true
	case status == http.StatusUnauthorized:
		return av, connector.Problemf(connector.CodeCredentialRefused, "GitLab refused the token")
	}
	av.Credential = map[string]string{"token": token}
	return av, nil
}

// gitlabServer is the address of the server that a login found on this machine is for:
// the one in the first variable that glab takes its server from, else the one in glab's
// own settings, where the first login puts it, else gitlab.com. An address that a run
// refuses, such as one with plain http, is given as it is, so nothing is sent there and
// the reason is told. Where no variable of glab names it, other is the variable that
// names another server, or "", and the error is not nil when glab is here and did not
// answer, so its settings may name another one too.
func gitlabServer(ctx context.Context, env connector.Env) (base, other string, err error) {
	server := func(v string) string {
		if at := addressOf(v); hostOf(at) != hostOf(gitlabDefaultBase) {
			return at
		}
		return gitlabDefaultBase
	}
	for _, name := range []string{"GITLAB_HOST", "GITLAB_URI", "GL_HOST"} {
		if v, _ := env.Getenv(name); strings.TrimSpace(v) != "" {
			return server(strings.TrimSpace(v)), "", nil
		}
	}
	base = gitlabDefaultBase
	v, err := commandLine(ctx, env, "glab", "config", "get", "host")
	if v != "" {
		base = server(v)
	}
	// They are for a CI job, glab, Terraform, and semantic-release, with the same tokens.
	names := []string{"CI_SERVER_URL", "GITLAB_API_HOST", "GITLAB_BASE_URL", "GITLAB_URL", "GL_URL"}
	// For glab, it is OWNER/REPO, HOST/OWNER/REPO, or the address of a repo. An owner may
	// be a group in a group, so only a first part with a dot counts as a host.
	repo, _ := env.Getenv("GITLAB_REPO")
	if first, _, _ := strings.Cut(repo, "/"); strings.Contains(repo, ":") || strings.Contains(first, ".") && strings.Count(repo, "/") > 1 {
		names = append(names, "GITLAB_REPO")
	}
	return base, elsewhere(env, []string{hostOf(base)}, names...), err
}
