# Scanning an organization's repos

This page is for people who run the tool. It explains how to scan every repo of a GitHub, GitLab, Azure DevOps or Bitbucket organization, what the tool reads, and what it cannot see.

## Choose the organizations

Give one `--org` for each organization. The value is `PROVIDER:NAME`.

| You write | It scans |
|---|---|
| `--org github:acme` | The GitHub organization `acme`. |
| `--org gitlab:acme/platform` | The GitLab group `acme/platform` and its subgroups. |
| `--org azure-devops:acme` | Every project in the Azure DevOps organization `acme`. |
| `--org bitbucket:acme` | The Bitbucket Cloud workspace `acme`. |

Bitbucket Data Center is not supported yet.

Two optional settings:

- `max_repos`, for all four, is how many repos one run may clone. The default is 1000. Repos past the cap are not scanned, and the report says so.
- `url`, for GitHub and GitLab only, is your own address: GitHub Enterprise Server (`https://ghe.corp.test`), GitHub Enterprise Cloud with data residency (`https://SUBDOMAIN.ghe.com`) or self-managed GitLab. It must be an https address with no path.

Azure DevOps means `dev.azure.com` only.

## Give the tool a credential

A credential is always needed. The tool never scans without one. You can set it as an environment variable, or let the tool borrow one (see below).

| Connector | Environment variables |
|---|---|
| GitHub, token | `TRUSTABL_GITHUB_TOKEN` |
| GitHub, App | `TRUSTABL_GITHUB_PRIVATE_KEY` and `TRUSTABL_GITHUB_APP_ID` |
| GitLab | `TRUSTABL_GITLAB_TOKEN` |
| Azure DevOps, personal access token | `TRUSTABL_AZURE_DEVOPS_TOKEN` |
| Azure DevOps, Entra token | `TRUSTABL_AZURE_DEVOPS_ACCESS_TOKEN` |
| Bitbucket, API token | `TRUSTABL_BITBUCKET_EMAIL` and `TRUSTABL_BITBUCKET_API_TOKEN` |
| Bitbucket, access token | `TRUSTABL_BITBUCKET_ACCESS_TOKEN` |

A GitHub App is minted a short token for each organization, and the tool renews it before it runs out.

An Azure DevOps personal access token that belongs to one organization reads only that one. With several `azure-devops` organizations, those that refuse it are not read, the others are, and the report names a gap for it. Microsoft ends tokens that work for all organizations on January 27, 2027. To read several at once, use an Entra token. See [Azure DevOps](connectors/azure-devops.md#set-it-up).

### What the tool borrows

When you set nothing, the tool looks for a credential you already have on the machine.

- GitHub: `GH_TOKEN`, then `GITHUB_TOKEN` (or `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN` when `GH_HOST` names an Enterprise Server, but not when it names an address on `ghe.com`), then the answer of `gh auth token`. It checks the token with GitHub before it uses it.
- GitLab: `GITLAB_TOKEN`, then the answer of `glab config get token`. It may ask `glab config get host` which server that is for, and checks the token with GitLab before it uses it.
- Azure DevOps: `AZURE_DEVOPS_EXT_PAT`, then a token from `az account get-access-token`. It does not check the token first, because a token limited to Code (Read) cannot read a profile. A token from `az account get-access-token` lasts about an hour, so for a long run give a personal access token (`TRUSTABL_AZURE_DEVOPS_TOKEN`).
- Bitbucket: nothing. It only notices a remote on bitbucket.org in the `.git/config` of the working folder. You still give a token.

A GitHub or GitLab token is used only at the server it is for: the one in `GH_HOST`, or the one your `glab` is set up for, else github.com or gitlab.com. To read a server of your own with another token, give both its address (`TRUSTABL_GITHUB_URL` or `TRUSTABL_GITLAB_URL`) and the token. Do the same in a CI job of such a server, unless `GH_HOST` or your `glab` names it. The rules are on the [GitHub](connectors/github.md#which-server-a-credential-is-for) and [GitLab](connectors/gitlab.md#which-server-a-token-is-for) pages.

### Give the least permission

The tool only reads. Use a token that cannot write.

- GitHub: Contents (read) and Metadata (read) on the organization's repos, through a fine-grained token or a GitHub App. A classic token needs `repo`, which can also write, so prefer the other two.
- GitLab: `read_api` and `read_repository`, from an account with at least the Reporter role in the group.
- Azure DevOps: Code (Read).
- Bitbucket: `read:repository:bitbucket`, or an access token that reads repositories.

GitHub Actions gives each job its own `GITHUB_TOKEN`. That token sees only the repo that runs the job, so it cannot scan an organization. Use a token or an App with access to the organization, and pass it as `TRUSTABL_GITHUB_TOKEN`. In a job on an Enterprise Server, set `TRUSTABL_GITHUB_URL` too.

## What a run does

1. It lists the organization's repos. It skips archived and disabled repos and empty ones. An empty repo holds no files. GitHub repos are never judged empty by their size, since GitHub fills the size in late. A Bitbucket repo counts as empty only when it reports a size of 0 and its main branch has no commit. Forks are kept.
2. For each repo it lists the file paths and reads up to 10 manifests (such as `requirements.txt`, `package.json` or `pom.xml`) and up to 10 GitHub Actions workflow files through the host's API. It looks for the packages of known agent frameworks, for known AI actions, and for files and folders that agent tools use, such as `.claude`, `.codex`, `.gemini` and `.mcp.json`.
3. It clones only the repos that may hold an agent, one at a time, at depth 1 (only the default branch, no history).
4. It scans the clone, then deletes it.

Missing data never drops a repo. When a file listing is cut short, a manifest or a workflow file cannot be read, or there are more than 10 of either, the repo is cloned.

The tool does not use the host's code search. It does not read imports before it clones, so a repo with an agent and no manifest, AI action or marker may be skipped.

On github.com it also reads two things about the organization itself: the AI apps installed on it, and whether a key of an AI provider was leaked in a repo. Each needs one more permission. Without it the rest of the run is the same, and the report says what was not checked. See [GitHub organization repos](connectors/github.md#installed-ai-apps).

A run over a large organization can take a long time. Allow hours, not minutes. The run waits when the host's rate limit is nearly spent and starts again when it resets.

## How clones are kept safe

A repo you scan is not trusted. The tool clones it with care.

- git runs with a fixed environment. Nothing from your own git settings applies. A company CA goes in `GIT_SSL_CAINFO` or `SSL_CERT_FILE`, since git's own config files are not read. With Git for Windows, git then checks certificates against the Windows certificate store, so a company CA installed in Windows is trusted. Proxy variables (`HTTPS_PROXY`, `ALL_PROXY`) are passed on.
- Hooks, filters, submodules, symbolic links and redirects are all off.
- The credential goes to git through its environment only. It is never in a command line, a URL or a file.
- Each clone goes in a new private folder named `trustabl-discover-clone-` plus random letters, in the system temp folder. The folder is deleted after the scan, even when the scan fails or runs out of time.
- When an earlier run died and left a folder behind, the next run deletes folders of that name that are older than the run time limit (6 hours).
- A repo over 1 GiB is not cloned.
- The scan needs git 2.32 or later on PATH. If git is missing or older, the run stops at once, before it sends a request.

Nothing from git, the host or your credential is written to the report or the log. A failure is shown as a short code, such as `missing_permission`.

## Gaps in the report

A gap says what the run could not see. The first three are listed on every run, because they are always true. `archived-repos` is listed on every run for GitHub, GitLab and Azure DevOps, and `setup_parts_not_read`, `workflow_scripts_not_read` and `test_files_left_out` on every run for all four. The rest appear only when they happen.

| Gap | What it means |
|---|---|
| `default-branch-only` | Only the default branch was read. Other branches were not. |
| `repos-prefiltered` | Some repos were skipped on their manifests, workflow files and paths alone, without reading their imports. |
| `committers-not-read` | Clones are shallow, so the people who committed are not known. |
| `archived-repos` | Archived or disabled repos were skipped. |
| `setup_parts_not_read` | The code scan reads the parts of a Claude Code setup only, so the parts of any other client's setup, such as a `.mcp.json` that GitHub Copilot also uses, are not read. |
| `workflow_scripts_not_read` | Of a GitHub Actions workflow file only the actions its steps name are read. An agent that a `run:` script starts, or that is inside another action or a workflow of another repo, is not found. |
| `test_files_left_out` | What only test files show is not listed, such as a sample agent in a folder named `tests` or `testdata`. When the Analyzer finds agents there, the terminal and the HTML report say how many. [Code scan](code-scan.md#test-files) has the rule. |
| `workflow_files_not_read` | Some workflow files could not be read in full, so an agent that one of them starts may be missing. |
| `installed-apps-not-checked` | GitHub only. The AI apps installed on an organization were not checked, or not all of them. |
| `leaked-keys-not-checked` | GitHub only. Not every repo was checked for leaked keys of AI providers. |
| `repos-not-listed` | The list of repos was cut short, for example by an error on a later page, or an Azure DevOps organization refused the credential. The reason says why. |
| `repos-not-scanned` | Some repos that should have been scanned were not. A clone failed, the scan failed, a repo had no usable name, or time ran out. The reason says which: `missing_permission` (the credential cannot read it), `unreachable`, `timeout`, `provider_error`, `credential_refused`, `rate_limited`, `budget_spent` or `limit_reached`, and `partial` for a repo with no usable name. |
| `repos-over-limit` | There were more candidate repos than `max_repos`. |
| `repos-too-large` | Some repos were over 1 GiB and were not cloned. |

A gap the code scan reports about a repo is added as it is, with the reason `partial`. The gaps that are listed on every run do not make the source partial, and neither do `workflow_files_not_read`, `installed-apps-not-checked` and `leaked-keys-not-checked`: they leave what is known of every other agent as it is. Every other gap does.

An organization with no repos, or only archived and empty ones, is a good run. It reads as used and clones nothing.

## Fix the usual problems

- `credential_refused`: the credential is wrong, expired or revoked. Give a new one.
- `missing_permission` on `repos-not-scanned`: the credential can list a repo but not clone it. Give it read access to the repo.
- `rate_limited`: the host's limit would outlast the pass, which ends after 6 hours. Run again later.
- `provider_error` with a message that git is not installed, or is older than 2.32: install or update git and run again.
