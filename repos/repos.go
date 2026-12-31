package repos

import (
	"context"
	"time"

	"github.com/trustabl/shadow-ai/schema"
	"github.com/trustabl/shadow-ai/signatures"
)

// Connector ids, as a person names them on the command line.
const (
	GitHubID      = "github"
	GitLabID      = "gitlab"
	AzureDevOpsID = "azure-devops"
	BitbucketID   = "bitbucket"
)

// Setting names every repo connector takes.
const (
	// OrgsSetting lists the organizations (or groups, or workspaces) to scan.
	OrgsSetting = "orgs"
	// MaxReposSetting caps how many candidate repos one pass clones.
	MaxReposSetting = "max_repos"
)

// PassTimeout is how long a pass over a large org may run. A runner's default
// is too short for it, so the wiring should give these passes this.
const PassTimeout = 6 * time.Hour

// Target is one cloned repo handed to the code scan.
type Target struct {
	// Dir is the folder holding the clone.
	Dir string
	// Repo is the repo as host/path, spelled the way schema.RepoName spells it.
	Repo string
	// Signatures is the bundle the scan matches against.
	Signatures *signatures.Bundle
	// Now is the time the pass started.
	Now time.Time
}

// Found is what the code scan saw in one repo.
type Found struct {
	// Observations are the scan's observations for the repo.
	Observations []schema.Observation
	// Gaps are the names of what the scan could not see.
	Gaps []string
	// InTests is how many agents in test files the scan left out.
	InTests int
}

// CountInTests are the words for how many agents in test files a scan left out.
const CountInTests = "agents in test files (left out)"

// ScanFunc scans one cloned repo. The caller supplies it, so this package
// does not depend on the code scan.
type ScanFunc func(ctx context.Context, t Target) (*Found, error)

// Gap names a pass can report.
const (
	// GapDefaultBranchOnly says only the default branch was read.
	GapDefaultBranchOnly = "default-branch-only"
	// GapReposPrefiltered says repos were skipped on manifest, workflow and path
	// evidence alone, without reading imports.
	GapReposPrefiltered = "repos-prefiltered"
	// GapCommittersNotRead says clones are shallow, so committers are unknown.
	GapCommittersNotRead = "committers-not-read"
	// GapArchivedRepos says archived or disabled repos were skipped.
	GapArchivedRepos = "archived-repos"
	// GapReposNotListed says the listing of repos was cut short.
	GapReposNotListed = "repos-not-listed"
	// GapReposNotScanned says some candidates were not scanned.
	GapReposNotScanned = "repos-not-scanned"
	// GapReposOverLimit says there were more candidates than the cap.
	GapReposOverLimit = "repos-over-limit"
	// GapReposTooLarge says repos over the size limit were skipped.
	GapReposTooLarge = "repos-too-large"
	// GapSetupPartsNotRead is the code scan's own gap of the same name: it
	// reads the parts of a Claude Code setup only. It is a standing limit of
	// every pass, so each connector lists it, and a pass that names it is not
	// partial for that.
	GapSetupPartsNotRead = "setup_parts_not_read"
	// GapWorkflowScriptsNotRead is the code scan's own gap of the same name: of a
	// workflow file it reads only the actions its steps name. It is a standing
	// limit of every pass too.
	GapWorkflowScriptsNotRead = "workflow_scripts_not_read"
	// GapTestsLeftOut is the code scan's own gap of the same name: what only test
	// files show is not listed. It is a standing limit of every pass too.
	GapTestsLeftOut = "test_files_left_out"
	// GapWorkflowFilesNotRead is the code scan's own gap of the same name: a
	// workflow file, or a part of one, was not read. It leaves every agent the
	// pass lists as it is, so it does not make the pass partial.
	GapWorkflowFilesNotRead = "workflow_files_not_read"
	// GapInstalledApps says the AI apps installed on an organization were not
	// read, or not all of them. Only GitHub has them. No agent in code depends on
	// them, so it does not make the pass partial either.
	GapInstalledApps = "installed-apps-not-checked"
	// GapLeakedKeys says leaked keys of AI providers were not checked, or not in
	// every repo. Only GitHub is asked for them. The agents of a repo that was not
	// checked say so themselves, so it does not make the pass partial.
	GapLeakedKeys = "leaked-keys-not-checked"
)

// maxListPages is how many listing pages one organization may take. It is a
// variable so a test can lower it.
var maxListPages = 1000

// Limits.
const (
	maxTreePages     = 10
	pageSize         = 100
	maxManifests     = 10
	maxWorkflows     = 10
	maxManifestBytes = 1 << 20
	maxPathListBytes = 16 << 20
	defaultMaxRepos  = 1000
	maxRepoBytes     = 1 << 30
)
