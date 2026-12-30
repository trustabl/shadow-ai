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
	"github.com/trustabl/shadow-ai/schema"
)

const (
	bitbucketAPIName  = "bitbucket-api"
	bitbucketGitName  = "bitbucket-git"
	bitbucketHostName = "bitbucket.org"
)

var (
	bitbucketWorkspace = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,61}$`)
	bitbucketFullName  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// bitbucketProvider is Bitbucket Cloud. Data Center is not covered.
func bitbucketProvider() provider {
	return provider{
		id:   BitbucketID,
		name: "Bitbucket Cloud workspace repos",
		spec: connector.Spec{
			Settings: []connector.Field{
				orgsField(bitbucketCheckWorkspace),
				maxReposField(),
			},
			Credentials: []connector.CredentialForm{
				{Name: "api_token", Fields: []connector.Field{
					{Name: "email", Required: true, Check: bitbucketCheckEmail},
					{Name: "api_token", Required: true, Check: checkToken},
				}},
				{Name: "access_token", Fields: []connector.Field{
					{Name: "access_token", Required: true, Check: checkToken},
				}},
			},
			Permissions: []string{"An API token with read:repository:bitbucket, or a workspace, project or repository access token that reads repositories."},
		},
		probes: []connector.Probe{{Kind: connector.ProbeEnv, Name: "BITBUCKET_WORKSPACE"}},
		gaps:   []string{GapDefaultBranchOnly, GapReposPrefiltered, GapCommittersNotRead},
		tested: connector.Tested{Date: "2026-12-17", Tenant: connector.TenantFree},
		open:   bitbucketOpen,
		detect: bitbucketDetect,
	}
}

func bitbucketCheckWorkspace(v string) string {
	if !bitbucketWorkspace.MatchString(strings.ToLower(v)) {
		return "must be a Bitbucket workspace id"
	}
	return ""
}

func bitbucketCheckEmail(v string) string {
	if len(v) > 254 || !strings.Contains(v, "@") || checkToken(v) != "" {
		return "must be an email address"
	}
	return ""
}

// bitbucketHostImpl is Bitbucket Cloud opened for one pass.
type bitbucketHostImpl struct {
	s       *session
	api     string
	git     string
	apiAuth string
	gitHdr  string
}

// bitbucketOpen reads the credential and the endpoints. It sends nothing.
func bitbucketOpen(in connector.Input, s *session) (host, error) {
	h := &bitbucketHostImpl{
		s:   s,
		api: in.Endpoint(bitbucketAPIName, "https://api.bitbucket.org") + "/2.0",
		git: in.Endpoint(bitbucketGitName, "https://"+bitbucketHostName),
	}
	cred := in.Credential
	switch {
	case cred["api_token"] != "" && cred["email"] != "":
		h.apiAuth = basicAuth(cred["email"], cred["api_token"])
		h.gitHdr = basicAuth("x-bitbucket-api-token-auth", cred["api_token"])
	case cred["access_token"] != "":
		h.apiAuth = bearer(cred["access_token"])
		h.gitHdr = basicAuth("x-token-auth", cred["access_token"])
	default:
		return nil, connector.Problemf(connector.CodeCredentialRefused, "Bitbucket needs an API token with an email, or an access token")
	}
	return h, nil
}

func (h *bitbucketHostImpl) forget() { h.apiAuth, h.gitHdr = "", "" }

func (h *bitbucketHostImpl) request(u, template string, maxBody int64) connector.Request {
	return connector.Request{
		URL:      u,
		Template: template,
		Header:   map[string][]string{"Authorization": {h.apiAuth}, "Accept": {"application/json"}},
		MaxBody:  maxBody,
	}
}

type bitbucketPage struct {
	Values []struct {
		FullName   string `json:"full_name"`
		Path       string `json:"path"`
		Size       int64  `json:"size"`
		Mainbranch *struct {
			Name string `json:"name"`
		} `json:"mainbranch"`
	} `json:"values"`
	Next string `json:"next"`
}

// pages reads pages from first, following next links on the API's own origin,
// and hands each page to use. It reports whether the pages ran out within max.
// A next link to another origin is an error.
func (h *bitbucketHostImpl) pages(ctx context.Context, first, template string, max int, use func(bitbucketPage)) (bool, error) {
	next := first
	for n := 0; next != ""; n++ {
		if n == max {
			return false, nil
		}
		var pg bitbucketPage
		if _, err := h.s.getJSON(ctx, h.request(next, template, 0), &pg); err != nil {
			return false, err
		}
		use(pg)
		next = pg.Next
		if next != "" && !connector.SameOrigin(h.api, next) {
			return false, connector.Problemf(connector.CodeProviderError, "Bitbucket linked to another host, which was not followed")
		}
	}
	return true, nil
}

func (h *bitbucketHostImpl) repos(ctx context.Context, org string) (listing, error) {
	var out listing
	ws := strings.ToLower(org)
	first := h.api + "/repositories/" + url.PathEscape(ws) + "?pagelen=" + strconv.Itoa(pageSize)
	whole, err := h.pages(ctx, first, "/repositories/{workspace}", maxListPages, func(pg bitbucketPage) {
		for _, v := range pg.Values {
			out.Records++
			if v.Mainbranch == nil || v.Mainbranch.Name == "" {
				continue
			}
			name, ok := "", bitbucketFullName.MatchString(v.FullName)
			if ok {
				name, ok = schema.RepoName(bitbucketHostName + "/" + v.FullName)
			}
			if !ok {
				out.Unnamed++
				continue
			}
			out.Repos = append(out.Repos, orgRepo{
				Name:   name,
				Org:    org,
				Branch: v.Mainbranch.Name,
				Clone:  h.git + "/" + v.FullName + ".git",
				Bytes:  v.Size,
				ref:    v.FullName,
			})
		}
	})
	if err == nil && !whole {
		err = connector.Problemf(connector.CodeProviderError, "the workspace has more repos than one pass lists")
	}
	var dropped int
	out.Repos, dropped = sortRepos(out.Repos)
	out.Unnamed += dropped
	return out, err
}

func (h *bitbucketHostImpl) paths(ctx context.Context, r orgRepo) ([]string, bool, error) {
	if strings.Contains(r.Branch, "/") {
		return nil, false, nil
	}
	first := h.api + "/repositories/" + escapePath(r.ref) + "/src/" + url.PathEscape(r.Branch) + "/?max_depth=10&pagelen=" + strconv.Itoa(pageSize)
	var paths []string
	whole, err := h.pages(ctx, first, "/repositories/{workspace}/{repo}/src/{ref}/", maxTreePages, func(pg bitbucketPage) {
		for _, v := range pg.Values {
			if v.Path != "" {
				paths = append(paths, v.Path)
			}
		}
	})
	if err != nil {
		var ae *connector.APIError
		if len(paths) == 0 && r.Bytes == 0 && errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			// Bitbucket names a main branch for a repo with no commits and reports
			// its size as 0. It answers 404 for the tree of that branch.
			return nil, true, nil
		}
		return nil, false, err
	}
	return paths, whole, nil
}

func (h *bitbucketHostImpl) file(ctx context.Context, r orgRepo, p string) ([]byte, error) {
	u := h.api + "/repositories/" + escapePath(r.ref) + "/src/" + url.PathEscape(r.Branch) + "/" + escapePath(p)
	resp, err := h.s.do(ctx, func() (*connector.Request, error) {
		req := h.request(u, "/repositories/{workspace}/{repo}/src/{ref}/{path}", maxManifestBytes)
		req.Header.Set("Accept", "*/*")
		return &req, nil
	})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (h *bitbucketHostImpl) gitAuth(_ context.Context, _ orgRepo) (string, error) {
	return h.gitHdr, nil
}

// bitbucketDetect looks for a remote on bitbucket.org in the working folder's
// git config. It borrows no credential and sends no request.
func bitbucketDetect(_ context.Context, env connector.Env) (connector.Availability, error) {
	data, err := env.ReadFile(".git/config")
	if err != nil {
		return connector.Availability{}, nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != "url" {
			continue
		}
		if bitbucketRemoteHost(strings.TrimSpace(val)) == bitbucketHostName {
			return connector.Availability{Detected: true}, nil
		}
	}
	return connector.Availability{}, nil
}

// bitbucketRemoteHost is the lowercase host of a git remote address, in the
// URL form or the user@host:path form, or "".
func bitbucketRemoteHost(v string) string {
	rest := v
	if _, after, ok := strings.Cut(v, "://"); ok {
		rest = after
		if end := strings.IndexAny(rest, "/?#"); end >= 0 {
			rest = rest[:end]
		}
	} else if end := strings.IndexAny(rest, ":/"); end >= 0 {
		rest = rest[:end]
	}
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest = rest[i+1:]
	}
	if i := strings.Index(rest, ":"); i >= 0 {
		rest = rest[:i]
	}
	return strings.ToLower(rest)
}
