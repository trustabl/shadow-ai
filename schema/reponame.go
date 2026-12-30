package schema

import (
	"net/url"
	"slices"
	"strings"
)

// RepoName reads a repo's address the way a build labels an image with it
// (https://github.com/acme/agent, https://github.com/acme/agent.git,
// git@github.com:acme/agent.git, github.com/acme/agent) and gives it as host/path,
// lowercase, the spelling a repo fingerprint uses, or false when it is not one. A
// user, a port, a query, a fragment or a path of fewer than two parts is not a repo.
// A repo has one name, whichever of its host's addresses it is given by.
func RepoName(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if host, path, ok := strings.Cut(strings.TrimPrefix(s, "git@"), ":"); strings.HasPrefix(s, "git@") && ok {
		if plain, err := url.PathUnescape(path); err == nil {
			path = plain
		}
		s = host + "/" + path
	} else if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" ||
			(u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "git" && u.Scheme != "ssh") {
			return "", false
		}
		s = u.Host + u.Path
	}
	s = oneAddress(strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")))
	if len(s) > maxRepoLen || !repoShape.MatchString(s) {
		return "", false
	}
	return s, true
}

// codeHosts are the names of the public code hosts, each with the one that stands for it in
// a repo's name. The ssh hosts are for networks that let only the https port through, but
// for the one of Azure DevOps, which has a path of its own.
var codeHosts = map[string]string{
	"github.com": "github.com", "www.github.com": "github.com", "ssh.github.com": "github.com",
	"gitlab.com": "gitlab.com", "altssh.gitlab.com": "gitlab.com",
	"bitbucket.org": "bitbucket.org", "altssh.bitbucket.org": "bitbucket.org",
	azureHost: azureHost, "ssh." + azureHost: "ssh." + azureHost,
}

const azureHost = "dev.azure.com"

// oneAddress gives the one address that a repo is named by, for host/path in lowercase. A
// repo of Azure DevOps is dev.azure.com/org/project/repo. It has a host for https and one
// for ssh, an older host for each, no project in its https address when the repo has the
// project's name, and maybe spaces, which become hyphens. An address of Azure DevOps in any
// other form stays as it is.
func oneAddress(s string) string {
	host, path, _ := strings.Cut(s, "/")
	// An alias in ssh's settings can start with the host, such as github.com-work for a
	// second account.
	if name, alias, _ := strings.Cut(host, "-"); codeHosts[name] != "" && !strings.Contains(alias, ".") {
		host = codeHosts[name]
	}
	parts := strings.Split(path, "/")
	org, older := strings.CutSuffix(host, ".visualstudio.com")
	switch {
	case host == "ssh."+azureHost || host == "vs-ssh.visualstudio.com":
		if parts[0] != "v3" {
			return s
		}
		parts = parts[1:]
	case older:
		if parts[0] == "defaultcollection" {
			parts = parts[1:]
		}
		parts = slices.Insert(parts, 0, org)
	case host != azureHost:
		return host + "/" + path
	}
	switch {
	case len(parts) == 4 && parts[2] == "_git":
		parts = slices.Delete(parts, 2, 3)
	case len(parts) == 3 && parts[1] == "_git":
		parts[1] = parts[2]
	case len(parts) != 3 || strings.HasPrefix(parts[1], "_"):
		return s
	}
	return azureHost + "/" + strings.ReplaceAll(strings.Join(parts, "/"), " ", "-")
}
