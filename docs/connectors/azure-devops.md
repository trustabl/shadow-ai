# Azure DevOps organization repos

Source id `azure-devops`. Fills: found, identity, access, risk, control. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real Azure DevOps account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It lists the git repos of every project in an Azure DevOps organization on `dev.azure.com`, decides from file paths and manifests which ones may hold an agent, clones those, and runs the code scan on each clone. It finds agents in code and adds an owner, the things each agent touches and its risks. Setup, permissions and gaps for all four repo hosts are in [Scanning an organization's repos](../org-scan.md). This page adds the Azure DevOps details.

**Status in this build.** The discovery run (`trustabl-discover --org azure-devops:NAME`, see [run.md](../run.md)) runs this connector and hands each clone to the code scan.

## What it reads

- `GET /{org}/_apis/git/repositories`: `id`, `name`, `project.id`, `project.name`, `defaultBranch`, `size`, `isDisabled`. One call lists every project's repos. Disabled repos and repos with no default branch are skipped.
- `GET /{org}/{project}/_apis/git/repositories/{id}/items` with a recursive scope: the `path` of each file in the repo.
- The same `items` path with a single file path: up to 10 manifest files per repo, such as `package.json` or `requirements.txt`, and up to 10 GitHub Actions workflow files, which a repo moved from GitHub may still hold. A manifest is read only to look for package names of known agent frameworks, and a workflow file only to look for known AI actions. Neither is kept.
- `git clone --depth 1` of each candidate repo from `dev.azure.com`, then the code scan reads the clone. See [Code scan](../code-scan.md).

It sends no request to check a borrowed credential. It only works on `dev.azure.com`; there is no `url` setting.

## Set it up

You need an Azure DevOps organization and a credential that can read code.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| orgs | `TRUSTABL_AZURE_DEVOPS_ORGS` | yes | Organization names to scan. |
| max_repos | `TRUSTABL_AZURE_DEVOPS_MAX_REPOS` | no | Most repos to clone in one run, 1 to 100000. Default 1000. |
| token | `TRUSTABL_AZURE_DEVOPS_TOKEN` | with form token | A personal access token, on one line, no spaces. |
| access_token | `TRUSTABL_AZURE_DEVOPS_ACCESS_TOKEN` | with form access_token | An Entra token for Azure DevOps, on one line, no spaces. |

**Several organizations.** A personal access token that belongs to one organization reads only that one. Each other organization you name refuses it: that organization is not read, the run goes on with the next, and the report names the gap `repos-not-listed` (or `repos-not-scanned`, when the refusal comes while its repos are read) with the reason `credential_refused`. A gap keeps one reason, the first, so another organization's can stand there, and it does not say which organization it was. When every organization refuses the token, the source fails. Microsoft is ending tokens that work for all organizations: they stop working on January 27, 2027. The way to read several organizations in one run is an Entra token for an account that can read each of them, given in `TRUSTABL_AZURE_DEVOPS_ACCESS_TOKEN`.

Give either one. The code reads the personal access token first. Prefer it for a long run: a token from `az account get-access-token` lasts about an hour (not verified; see [Scanning an organization's repos](../org-scan.md)).

Detect looks for `AZURE_DEVOPS_EXT_PAT`, then asks `az account get-access-token` for an Entra token. That token is not used when the Azure CLI is set up for another cloud than Microsoft's public one (`az cloud show` prints which). It does not check either with Azure DevOps. Under `--yes` or in CI, a credential borrowed from `AZURE_DEVOPS_EXT_PAT` or `az` is used only when you name the source with `--only`, or name an Azure DevOps organization with `--org`. Run `trustabl-discover connect azure-devops` to store a credential in the OS keychain.

## Least permissions

- A personal access token with `Code (Read)`, or an Entra token for Azure DevOps from `az`.
- A broader token would add nothing the connector uses. The code does not refuse or warn about one.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /{org}/_apis/git/repositories` | 1 per org | No paging in the code. |
| `GET /{org}/{project}/_apis/git/repositories/{id}/items` (tree) | 1 per listed repo | The whole tree in one call, up to 16 MiB. |
| `GET /{org}/{project}/_apis/git/repositories/{id}/items` (file) | 0 to 20 per repo | Up to 10 manifests and 10 GitHub Actions workflow files. None when a marker path is seen. More than 10 of either means no reads and a clone. |
| `git clone` (not an API call) | 1 per candidate repo | At most `max_repos` (default 1000), 5 minutes each. |

API requests per run: orgs + R + M (one list call for each org, one tree call for each listed repo, and the manifest and workflow file reads), where R is the repos listed and M is at most 20 x R. The request budget for `azure-devops` is 200,000 per pass; a pass that runs out stops and the report names a gap. Repos over 1 GiB (by the size Azure DevOps reports) are not cloned. A pass in the discovery run may run for up to 6 hours, so a large organization can be read in full. A pass that runs out of time keeps what it read and the report carries a `pass-timeout` gap.

## Audit events

It signs in with a personal access token or an Entra token on every call, lists repos, reads trees and manifests, and clones over HTTPS with the same credential. It sends no write call. Whether Azure DevOps records these reads or clones in its own audit log is not verified. Check your Azure DevOps audit log after a first run.

## What it cannot see

The first six are always listed. The rest appear when a pass meets them.

- `default-branch-only`: only the default branch was read.
- `repos-prefiltered`: some repos were skipped on manifests, workflow files and paths alone.
- `committers-not-read`: clones are shallow, so who committed is not known.
- `archived-repos`: disabled repos were skipped. The code reads only the `isDisabled` flag, so it does not look for archived repos.
- `setup_parts_not_read`: the code scan reads the parts of a Claude Code setup only, so the parts of any other client's setup, such as a `.mcp.json` that GitHub Copilot also uses, are not read.
- `workflow_scripts_not_read`: of a GitHub Actions workflow file only the actions its steps name are read. An agent that a `run:` script starts, or that is inside another action or a workflow of another repo, is not found.
- `test_files_left_out`: what only test files show is not listed, such as a sample agent in a folder named `tests` or `testdata` ([Test files](../code-scan.md#test-files) has the rule). When the Analyzer finds agents there, the terminal and the HTML report say how many.
- `workflow_files_not_read`: some GitHub Actions workflow files could not be read in full, so an agent that one of them starts may be missing.
- `repos-not-listed`: the repo list was cut short by an error, or an organization refused the credential.
- `repos-not-scanned`: a clone or scan failed, a repo had no usable name, or time ran out. The reason is one of `missing_permission`, `unreachable`, `timeout`, `provider_error`, `credential_refused`, `rate_limited`, `budget_spent` or `limit_reached`, and `partial` for a repo with no usable name.
- `repos-over-limit`: more candidates than `max_repos`.
- `repos-too-large`: repos over 1 GiB were not cloned.

Gaps from the code scan on a repo are added with the reason `partial`. Each gap that is not always listed makes the pass partial, except `workflow_files_not_read`: it leaves what is known of every other agent as it is.

## Feedback

Run `trustabl-discover feedback azure-devops`. It writes `./trustabl-discover-feedback/azure-devops-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
