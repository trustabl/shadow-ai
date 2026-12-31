package repos

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/trustabl/shadow-ai/connector"
)

// syncBudget is the most requests one pass may send to one code host.
const syncBudget = 200000

// Connector scans the repos of an organization on one code host. It lists the
// repos, reads their manifests and paths through the host's API, clones only
// the ones that may hold an agent, hands each clone to the code scan, and
// deletes it. Make one with GitHub, GitLab, AzureDevOps or Bitbucket.
type Connector struct {
	p    provider
	scan ScanFunc
	// git, workDir, now and sleep are hooks for tests. Their zero values are
	// the real ones: git on PATH, the system temp folder, the clock and a
	// timer.
	git     gitCloner
	workDir string
	now     func() time.Time
	sleep   func(context.Context, time.Duration) error
}

// GitHub makes the GitHub connector. scan runs on each cloned repo.
func GitHub(scan ScanFunc) *Connector { return &Connector{p: githubProvider(), scan: scan} }

// GitLab makes the GitLab connector. scan runs on each cloned repo.
func GitLab(scan ScanFunc) *Connector { return &Connector{p: gitlabProvider(), scan: scan} }

// AzureDevOps makes the Azure DevOps connector. scan runs on each cloned repo.
func AzureDevOps(scan ScanFunc) *Connector {
	return &Connector{p: azureDevOpsProvider(), scan: scan}
}

// Bitbucket makes the Bitbucket Cloud connector. scan runs on each cloned
// repo.
func Bitbucket(scan ScanFunc) *Connector { return &Connector{p: bitbucketProvider(), scan: scan} }

// All makes the four connectors in id order: azure-devops, bitbucket, github,
// gitlab.
func All(scan ScanFunc) []connector.Connector {
	return []connector.Connector{AzureDevOps(scan), Bitbucket(scan), GitHub(scan), GitLab(scan)}
}

// Info describes the connector.
func (c *Connector) Info() connector.Info {
	return connector.Info{
		ID:   c.p.id,
		Name: c.p.name,
		// The roles are the code scan's, since each pass runs that scan.
		Roles:    []connector.Role{connector.RoleFound, connector.RoleIdentity, connector.RoleAccess, connector.RoleRisk, connector.RoleControl},
		Category: connector.CategoryCode,
		Free:     true,
		Mode:     connector.ModeSnapshot,
		Tested:   c.p.tested,
		Spec:     c.p.spec,
		Probes:   c.p.probes,
		// Every pass runs the code scan on its clones, so every pass has its
		// standing limits too.
		Gaps:     append(slices.Clone(c.p.gaps), GapSetupPartsNotRead, GapWorkflowScriptsNotRead, GapTestsLeftOut),
		SideGaps: append(slices.Clone(c.p.sideGaps), GapWorkflowFilesNotRead),
		Budgets:  []connector.Budget{{API: c.p.id, Requests: syncBudget}},
	}
}

// Detect looks for a credential and for signs of the host on this machine.
func (c *Connector) Detect(ctx context.Context, env connector.Env) (connector.Availability, error) {
	return c.p.detect(ctx, env)
}

// ParseOrg reads a value of the form PROVIDER:NAME, as the --org flag takes
// it, and returns the connector id and the organization name. The name may
// be a group path for GitLab. The error never repeats the value.
func ParseOrg(value string) (id, name string, err error) {
	word, rest, ok := strings.Cut(value, ":")
	if !ok {
		return "", "", errors.New("an org must look like PROVIDER:NAME, such as github:acme")
	}
	var p provider
	switch word {
	case GitHubID:
		p = githubProvider()
	case GitLabID:
		p = gitlabProvider()
	case AzureDevOpsID:
		p = azureDevOpsProvider()
	case BitbucketID:
		p = bitbucketProvider()
	case "bitbucket-dc":
		return "", "", errors.New("Bitbucket Data Center is not supported yet")
	default:
		return "", "", errors.New("the provider must be github, gitlab, azure-devops or bitbucket")
	}
	name = strings.TrimSpace(rest)
	switch {
	case name == "":
		return "", "", errors.New(word + ": the org name is empty")
	case strings.Contains(name, ","):
		return "", "", errors.New(word + ": give one org for each --org")
	}
	if check := syncOrgCheck(p); check != nil {
		if why := check(name); why != "" {
			return "", "", errors.New(word + ": the org name " + why)
		}
	}
	return p.id, name, nil
}

// syncOrgCheck is the check of a provider's orgs setting.
func syncOrgCheck(p provider) func(string) string {
	for _, f := range p.spec.Settings {
		if f.Name == OrgsSetting {
			return f.Check
		}
	}
	return nil
}
