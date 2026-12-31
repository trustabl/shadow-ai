# Bitbucket Cloud workspace repos

Source id `bitbucket`. Fills: found, identity, access, risk, control. Mode: snapshot.

**Live-tested on 2026-12-17 against a free Bitbucket Cloud workspace.** The live check scanned a workspace with two projects and six private repos, with an API token that held only `read:repository:bitbucket`. Three repos held agents (built with the OpenAI Agents SDK and the Claude Agent SDK, one of them on a main branch named `team/main`), one held only a Claude Code subagent, one held no agent and one was empty. It found the three agents, with their owner from CODEOWNERS and a risk score, and read the two subagents as parts. It cloned the private repos with the token, skipped the repo with no agent on its manifests and paths and, after a fix, skipped the empty one. It sent 8 requests, all answered 200 except the 404 for the empty repo's tree, which matches the Footprint table below. A short while after the three runs, the audit log of the free workspace held the repo creations and nothing for the connector's reads or clones. A second run used a repository access token with the Repositories Read scope on one repo instead. That token lists only its own repo, so the run read that one repo (3 requests, one clone) and found its agent. Workspace access tokens are marked Premium, so that form was not run, and neither was the project form, a workspace of more than 100 repos, repos over 1 GiB or `max_repos`. The live check found one bug, fixed before this banner: an empty repo was cloned instead of skipped. Its tests also run against a fake server built from the vendor's documented API. If you run it on another plan, please [send feedback](#feedback).

It lists the repos of a Bitbucket Cloud workspace, decides from file paths and manifests which ones may hold an agent, clones those, and runs the code scan on each clone. It finds agents in code and adds an owner, the things each agent touches and its risks. Setup, permissions and gaps for all four repo hosts are in [Scanning an organization's repos](../org-scan.md). This page adds the Bitbucket details. Bitbucket Data Center is not supported.

**Status in this build.** The discovery run (`trustabl-discover --org bitbucket:NAME`, see [run.md](../run.md)) runs this connector and hands each clone to the code scan.

## What it reads

- `GET /2.0/repositories/{workspace}` (100 per page): `full_name`, `mainbranch.name`, `size`. A repo with no main branch is skipped. A repo with no commits still names a main branch and reports a size of 0, so it is caught by the next call.
- `GET /2.0/repositories/{workspace}/{repo}/src/{ref}/` (recursive to depth 10, 100 per page): the `path` of each entry. At most 10 pages for a repo. Bitbucket answers 404 for the main branch of a repo with no commits. When that happens for a repo that reports a size of 0, the repo counts as empty and is not cloned. A 404 for any other repo is not read as empty, and the repo is cloned.
- `GET /2.0/repositories/{workspace}/{repo}/src/{ref}/{path}`: up to 10 manifest files per repo, such as `package.json` or `requirements.txt`, and up to 10 GitHub Actions workflow files, which a repo moved from GitHub may still hold. A manifest is read only to look for package names of known agent frameworks, and a workflow file only to look for known AI actions. Neither is kept.
- `git clone --depth 1` of each candidate repo from `https://bitbucket.org/{workspace}/{repo}.git`, then the code scan reads the clone. See [Code scan](../code-scan.md).

It sends no request to check a credential. A next-page link to another host is not followed. It is treated as an error.

## Set it up

You need a Bitbucket Cloud workspace and a credential that can read its repos.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| orgs | `TRUSTABL_BITBUCKET_ORGS` | yes | Workspace ids to scan. |
| max_repos | `TRUSTABL_BITBUCKET_MAX_REPOS` | no | Most repos to clone in one run, 1 to 100000. Default 1000. |
| email | `TRUSTABL_BITBUCKET_EMAIL` | with form api_token | The email address of the account that owns the API token. |
| api_token | `TRUSTABL_BITBUCKET_API_TOKEN` | with form api_token | An API token, on one line, no spaces. |
| access_token | `TRUSTABL_BITBUCKET_ACCESS_TOKEN` | with form access_token | A workspace, project or repository access token, on one line, no spaces. |

Give either the email with an API token, or an access token. The code uses the API token form first when both are set. The code has no stated preference between the two forms.

Detect borrows no credential. It only notices a remote on `bitbucket.org` in `.git/config` of the working folder. The connector also names `BITBUCKET_WORKSPACE` as a sign to look for, but it is not a credential. You still give a token. Run `trustabl-discover connect bitbucket` to store a credential in the OS keychain.

## Least permissions

- An API token with `read:repository:bitbucket`. The live check used a token with only this scope, and it was enough to list the repos, read trees and manifests and clone.
- Or a repository access token with the Repositories Read scope. It ran live, but it can see only its own repo, so the run lists and scans that one repo.
- Or a workspace or project access token that reads repositories. That form was not run.
- A broader token would add nothing the connector uses. The code does not refuse or warn about one.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /2.0/repositories/{workspace}` | ceil(repo records / 100) per workspace | At most 1000 pages. More than that is a `repos-not-listed` gap. |
| `GET /2.0/repositories/{workspace}/{repo}/src/{ref}/` | 1 to 10 per repo | A larger tree counts as cut short, and the repo is cloned. None when the main branch name has a `/`. |
| `GET /2.0/repositories/{workspace}/{repo}/src/{ref}/{path}` | 0 to 20 per repo | Up to 10 manifests and 10 GitHub Actions workflow files. None when a marker path is seen. More than 10 of either means no reads and a clone. |
| `git clone` (not an API call) | 1 per candidate repo | At most `max_repos` (default 1000), 5 minutes each. |

API requests per run: list pages + T + M, where T is 1 to 10 for each listed repo and M is at most 20 per repo. The request budget for `bitbucket` is 200,000 per pass; a pass that runs out stops and the report names a gap. Repos over 1 GiB (by the size Bitbucket reports) are not cloned. A pass in the discovery run may run for up to 6 hours, so a large workspace can be read in full. A pass that runs out of time keeps what it read and the report carries a `pass-timeout` gap.

## Audit events

It signs in with an API token or an access token on every call, lists repos, reads trees and manifests, and clones over HTTPS with the same credential. It sends no write call. On a free workspace, the audit log held the repo creations and nothing for the reads or clones of three runs, checked a short while after the last one. Whether a paid plan records them is not verified. Check your Bitbucket audit log after a first run.

## What it cannot see

The first five are always listed. The rest appear when a pass meets them.

- `default-branch-only`: only the main branch was read.
- `repos-prefiltered`: some repos were skipped on manifests, workflow files and paths alone.
- `committers-not-read`: clones are shallow, so who committed is not known.
- `setup_parts_not_read`: the code scan reads the parts of a Claude Code setup only, so the parts of any other client's setup, such as a `.mcp.json` that GitHub Copilot also uses, are not read.
- `workflow_scripts_not_read`: of a GitHub Actions workflow file only the actions its steps name are read. An agent that a `run:` script starts, or that is inside another action or a workflow of another repo, is not found.
- `test_files_left_out`: what only test files show is not listed, such as a sample agent in a folder named `tests` or `testdata` ([Test files](../code-scan.md#test-files) has the rule). When the Analyzer finds agents there, the terminal and the HTML report say how many.
- `workflow_files_not_read`: some GitHub Actions workflow files could not be read in full, so an agent that one of them starts may be missing.
- `repos-not-listed`: the repo list was cut short, for example by an error on a later page.
- `repos-not-scanned`: a clone or scan failed, a repo had no usable name, or time ran out. The reason is one of `missing_permission`, `unreachable`, `timeout`, `provider_error`, `credential_refused`, `rate_limited`, `budget_spent` or `limit_reached`, and `partial` for a repo with no usable name.
- `repos-over-limit`: more candidates than `max_repos`.
- `repos-too-large`: repos over 1 GiB were not cloned.

This connector does not list `archived-repos`: the code does not look for archived repos on Bitbucket.

Gaps from the code scan on a repo are added with the reason `partial`. Each gap that is not always listed makes the pass partial, except `workflow_files_not_read`: it leaves what is known of every other agent as it is.

## Feedback

Run `trustabl-discover feedback bitbucket`. It writes `./trustabl-discover-feedback/bitbucket-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
