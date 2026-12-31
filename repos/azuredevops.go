package repos

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/trustabl/shadow-ai/connector"
	"github.com/trustabl/shadow-ai/internal/azurecloud"
	"github.com/trustabl/shadow-ai/schema"
)

const (
	adoHost     = "dev.azure.com"
	adoResource = "499b84ac-1321-427f-aa17-267ca6975798"
	adoVersion  = "api-version=7.1"
)

var (
	adoOrgName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,48}[A-Za-z0-9])?$`)
	adoSegment = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9_])?$`)
	adoID      = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
)

// azureDevOpsProvider is the provider for Azure DevOps organizations on
// dev.azure.com.
func azureDevOpsProvider() provider {
	return provider{
		id:   AzureDevOpsID,
		name: "Azure DevOps organization repos",
		spec: connector.Spec{
			Settings: []connector.Field{
				orgsField(func(v string) string {
					if !adoOrgName.MatchString(v) {
						return "must be an Azure DevOps organization name"
					}
					return ""
				}),
				maxReposField(),
			},
			Credentials: []connector.CredentialForm{
				{Name: "token", Fields: []connector.Field{{Name: "token", Required: true, Check: checkToken}}},
				{Name: "access_token", Fields: []connector.Field{{Name: "access_token", Required: true, Check: checkToken}}},
			},
			Permissions: []string{"A personal access token with Code (Read), or an Entra token for Azure DevOps from az."},
		},
		probes: []connector.Probe{
			{Kind: connector.ProbeCommand, Name: "az"},
			{Kind: connector.ProbeEnv, Name: "AZURE_DEVOPS_EXT_PAT"},
			{Kind: connector.ProbeFile, Name: "~/.azure/azuredevops/config"},
		},
		gaps:   []string{GapDefaultBranchOnly, GapReposPrefiltered, GapCommittersNotRead, GapArchivedRepos},
		open:   adoOpen,
		detect: adoDetect,
		// A personal access token can be for one organization only.
		loginPerOrg: true,
	}
}

// adoHostState is one open Azure DevOps host.
type adoHostState struct {
	s    *session
	api  string
	git  string
	auth string
}

func adoOpen(in connector.Input, s *session) (host, error) {
	var auth string
	switch {
	case in.Credential["token"] != "":
		auth = basicAuth("", in.Credential["token"])
	case in.Credential["access_token"] != "":
		auth = bearer(in.Credential["access_token"])
	default:
		return nil, connector.Problemf(connector.CodeCredentialRefused, "no Azure DevOps credential was given")
	}
	return &adoHostState{
		s:    s,
		api:  in.Endpoint("azure-devops-api", "https://dev.azure.com"),
		git:  in.Endpoint("azure-devops-git", "https://dev.azure.com"),
		auth: auth,
	}, nil
}

func (h *adoHostState) header(accept string) http.Header {
	hd := http.Header{}
	hd.Set("Authorization", h.auth)
	hd.Set("Accept", accept)
	// Without this, a credential that Azure DevOps refuses gets a redirect to its
	// sign-in page and not a 401. Microsoft's own clients send it too.
	hd.Set("X-TFS-FedAuthRedirect", "Suppress")
	return hd
}

func (h *adoHostState) repos(ctx context.Context, org string) (listing, error) {
	var out struct {
		Value []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Project struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"project"`
			DefaultBranch string `json:"defaultBranch"`
			Size          int64  `json:"size"`
			IsDisabled    bool   `json:"isDisabled"`
		} `json:"value"`
	}
	_, err := h.s.getJSON(ctx, connector.Request{
		URL:      h.api + "/" + url.PathEscape(org) + "/_apis/git/repositories?" + adoVersion,
		Template: "/{org}/_apis/git/repositories",
		Header:   h.header("application/json"),
		MaxBody:  maxPathListBytes,
	}, &out)
	if err != nil {
		return listing{}, err
	}
	var l listing
	for _, rec := range out.Value {
		l.Records++
		branch := strings.TrimPrefix(rec.DefaultBranch, "refs/heads/")
		if rec.IsDisabled || branch == "" {
			continue
		}
		r, ok := adoRepo(org, rec.Project.ID, rec.Project.Name, rec.ID, rec.Name, branch, h.git)
		if !ok {
			l.Unnamed++
			continue
		}
		r.Bytes = rec.Size
		l.Repos = append(l.Repos, r)
	}
	var dropped int
	l.Repos, dropped = sortRepos(l.Repos)
	l.Unnamed += dropped
	return l, nil
}

// adoRepo builds the record for a repo, or reports false when a name or an id
// is not usable.
func adoRepo(org, projectID, project, repoID, repo, branch, gitBase string) (orgRepo, bool) {
	if strings.Contains(project, "/") || strings.Contains(repo, "/") ||
		!adoID.MatchString(projectID) || !adoID.MatchString(repoID) {
		return orgRepo{}, false
	}
	seg := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), " ", "-") }
	p, r := seg(project), seg(repo)
	if !adoSegment.MatchString(p) || !adoSegment.MatchString(r) {
		return orgRepo{}, false
	}
	name, ok := schema.RepoName(adoHost + "/" + strings.ToLower(org) + "/" + p + "/" + r)
	if !ok {
		return orgRepo{}, false
	}
	return orgRepo{
		Name:   name,
		Org:    org,
		Branch: branch,
		Clone:  gitBase + "/" + url.PathEscape(org) + "/" + url.PathEscape(project) + "/_git/" + url.PathEscape(repo),
		ref:    projectID + "/" + repoID,
	}, true
}

// itemsURL is the items address of a repo with the given query.
func (h *adoHostState) itemsURL(r orgRepo, query string) string {
	return h.api + "/" + url.PathEscape(r.Org) + "/" + r.ref[:strings.Index(r.ref, "/")] +
		"/_apis/git/repositories/" + r.ref[strings.Index(r.ref, "/")+1:] + "/items?" + query +
		"&versionDescriptor.version=" + url.QueryEscape(r.Branch) + "&versionDescriptor.versionType=branch&" + adoVersion
}

const adoItemsTemplate = "/{org}/{project}/_apis/git/repositories/{id}/items"

func (h *adoHostState) paths(ctx context.Context, r orgRepo) ([]string, bool, error) {
	if !strings.Contains(r.ref, "/") {
		return nil, false, connector.Problemf(connector.CodeProviderError, "the repository has no usable id")
	}
	var out struct {
		Value []struct {
			Path string `json:"path"`
		} `json:"value"`
	}
	_, err := h.s.getJSON(ctx, connector.Request{
		URL:      h.itemsURL(r, "scopePath=%2F&recursionLevel=Full"),
		Template: adoItemsTemplate,
		Header:   h.header("application/json"),
		MaxBody:  maxPathListBytes,
	}, &out)
	if err != nil {
		return nil, false, err
	}
	paths := make([]string, 0, len(out.Value))
	for _, it := range out.Value {
		p := strings.TrimPrefix(it.Path, "/")
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, true, nil
}

func (h *adoHostState) file(ctx context.Context, r orgRepo, p string) ([]byte, error) {
	if !strings.Contains(r.ref, "/") {
		return nil, connector.Problemf(connector.CodeProviderError, "the repository has no usable id")
	}
	resp, err := h.s.do(ctx, func() (*connector.Request, error) {
		return &connector.Request{
			URL:      h.itemsURL(r, "path="+url.QueryEscape(p)+"&%24format=octetStream"),
			Template: adoItemsTemplate,
			Header:   h.header("application/octet-stream"),
			MaxBody:  maxManifestBytes,
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (h *adoHostState) gitAuth(context.Context, orgRepo) (string, error) { return h.auth, nil }

func (h *adoHostState) forget() { h.auth = "" }

// adoDetect borrows a credential from the personal access token variable or
// from the az session, unless az is set up for another cloud than Microsoft's
// public one. It sends no request.
func adoDetect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	// The probes (az, the variable, the config file) are checked by the
	// caller, so only a credential marks the source found here.
	if v, name := firstVar(env, "AZURE_DEVOPS_EXT_PAT"); v != "" {
		return connector.Availability{Detected: true, Credential: map[string]string{"token": v}, From: name}, nil
	}
	if v, ok := commandToken(ctx, env, "az", "account", "get-access-token", "--resource", adoResource,
		"--query", "accessToken", "--output", "tsv"); ok {
		if note := azurecloud.CLI(ctx, env); note != "" {
			return connector.Availability{Note: note}, nil
		}
		return connector.Availability{Detected: true, Credential: map[string]string{"access_token": v}, From: "az account get-access-token"}, nil
	}
	return connector.Availability{}, nil
}
