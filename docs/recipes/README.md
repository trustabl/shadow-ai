# Recipes

Files to copy for running Trustabl Discover in CI and through an MDM. Each one installs a pinned version of Trustabl Discover, checks the download before it runs anything, and keeps the whole report folder, even when the scan fails.

| Recipe | File | What it does | Run for real |
|---|---|---|---|
| [GitHub pull request check](github.md#pull-request-check) | [trustabl-discover.yml](github/trustabl-discover.yml) | Scans the repo on each pull request and each push to main. Fails a pull request that adds or changes an agent that scores High. | Run 2026-12-17, free org |
| [GitHub nightly org scan](github.md#nightly-org-scan) | [trustabl-discover-nightly.yml](github/trustabl-discover-nightly.yml) | Scans every repo of an organization each night and sends the report to your Console. | Not yet run |
| [GitLab CI/CD](gitlab.md) | [.gitlab-ci.yml](gitlab/.gitlab-ci.yml) | The pull request check, on merge requests. | Not yet run |
| [Azure Pipelines](azure-pipelines.md) | [azure-pipelines.yml](azure-pipelines/azure-pipelines.yml) | The pull request check. | Not yet run |
| [Bitbucket Pipelines](bitbucket.md) | [bitbucket-pipelines.yml](bitbucket/bitbucket-pipelines.yml) | The pull request check. | Not yet run |
| [Jenkins](jenkins.md) | [Jenkinsfile](jenkins/Jenkinsfile) | The pull request check, in a Multibranch Pipeline. | Not yet run |
| [Fleet](fleet.md) | [trustabl-discover.sh](fleet/trustabl-discover.sh) | Scans each Mac once a day as root and sends the report to your Console. | Not yet run |
| [Jamf Pro](jamf.md) | [trustabl-discover.sh](jamf/trustabl-discover.sh) | The same, with Jamf Pro. | Not yet run |
| [Intune](intune.md) | [macOS](intune/trustabl-discover-macos.sh), [Linux](intune/trustabl-discover-linux.sh), [Windows](intune/trustabl-discover-windows.ps1) | The same, with Intune, on macOS, Linux and Windows. | Not yet run |

Not yet run means the recipe has not run on that CI system or MDM. Each one is marked run once it has, and its page says what the run covered.

## Before the first release

Trustabl Discover has no release yet. Until it has, the SHA-256 line beside its version (`S=` in the CI files, `SHA` in the MDM scripts) holds zeros, so the check fails and nothing is installed. The GitHub recipes check the build attestation instead, and their download fails until the release exists. With each release, the maintainers pin these files to it, so copy them from here.

## What each recipe does

- It downloads Trustabl Discover and the Analyzer and checks each archive before installing it. The GitHub recipes check Trustabl Discover's build attestation; the others check the SHA-256 written beside its version. Every recipe checks the Analyzer against the SHA-256 beside its version, because its releases carry no attestation. A failed check stops the job.
- It pulls the Analyzer's production rules before the scan. Trustabl Discover never pulls rules itself. The rules are the latest at each run, so a result can change without a change to the recipe.
- On a pull request, it fetches the base commit, or the target branch into a local branch named `base`, and scans with `--fail-on high --base`, so only agents the pull request adds or changes can fail it.
- On the default branch, it scans without a gate, so no agent that is already there fails the build.
- The job fails when the gate is met (exit code 4), and when the scan could not read the code in full (exit code 5). [run.md](../run.md) lists the exit codes.
- It keeps the whole report folder as an artifact, even when the scan fails. The folder is inside the checkout, so the run warns that it must stay out of commits.

## Changing versions

`V` and `S` are Trustabl Discover's version and the SHA-256 of its archive. `AV` and `AS` are the Analyzer's; the GitHub recipes call them `V` and `S` in the Analyzer's step. Change each pair together, and check an archive before you copy its SHA-256 from the release's `checksums.txt`, as [verifying-releases.md](../verifying-releases.md) shows. The recipes pin the Analyzer at 0.1.19; Trustabl Discover takes 0.1.13 or later. When a scan says the Analyzer is older than its rule pack, it skipped rules that pack holds: move `AV` and `AS` to the Analyzer's latest release.

The GitHub recipes pin each action to a commit SHA, with its version in a comment, and Dependabot can keep them current.

## Nightly scans on other CI systems

Each CI system can run the nightly org scan too: GitLab pipeline schedules, `schedules:` in Azure Pipelines, a schedule on a Bitbucket custom pipeline, or a cron trigger in Jenkins. Use `--org` and `--push` as the [GitHub nightly org scan](github.md#nightly-org-scan) does. [org-scan.md](../org-scan.md) has the credentials for each provider.

## Sources shown as not connected

A source whose tool or variable the build machine has shows as not connected, because none has a credential there: `az`, `gh` and `kubectl` on the Azure Pipelines image, and the `BITBUCKET_WORKSPACE` variable that Bitbucket sets. That is expected.

## How they are tested

CI checks every recipe on each change. The YAML parses, the shell passes shellcheck, the versions and SHA-256 values agree across the recipes, and each CI recipe's shell runs against stand-ins for the network and the CI tools ([scripts/test-recipes.sh](../../scripts/test-recipes.sh)). The macOS and Linux MDM scripts run as root on Linux and macOS against a local archive and a fake Console ([scripts/test-mdm.sh](../../scripts/test-mdm.sh)). On Windows, the Intune script installs its task, which runs as SYSTEM against the same kind of stand-ins ([scripts/test-mdm-windows.ps1](../../scripts/test-mdm-windows.ps1)), and PSScriptAnalyzer checks the PowerShell. None of this is a run on the CI system or the MDM itself, so each recipe stays marked not yet run until it has had one.
