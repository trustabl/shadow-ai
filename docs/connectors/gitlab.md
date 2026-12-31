# GitLab group repos

Source id `gitlab`. Fills: found, identity, access, risk, control. Mode: snapshot.

**Live-tested on 2026-12-17 against a free GitLab group on gitlab.com.** The live check scanned a group with one subgroup, with a personal access token of the group's owner. The group held six projects: two with agents, a project in the subgroup with only a Claude Code subagent, one with no agents, an archived one with an agent, and an empty one. It found two agents, built with the OpenAI Agents SDK and the Claude Agent SDK, with their owner from CODEOWNERS, their tools and their risks, and read the two subagents as parts. It cloned the private projects with the token, skipped the project with no agents on its manifests and paths, and skipped the archived and the empty ones. Its requests matched the Footprint table below. A second run with `max_repos` set to 1 cloned one project, named the `repos-over-limit` gap and read the pass as partial. It covered the personal token on gitlab.com Free only: a self-managed server, a group or project access token (Free cannot create one), an account below the owner (the Reporter role was not tried) and projects over 1 GiB were not run. The GitLab CI recipe was not run either. Its tests also run against a fake server built from the vendor's documented API. If you run it on another plan or host, please [send feedback](#feedback).

It lists the projects of a GitLab group and its subgroups, decides from file paths and manifests which ones may hold an agent, clones those, and runs the code scan on each clone. It finds agents in code and adds an owner, the things each agent touches and its risks. Setup, permissions and gaps for all four repo hosts are in [Scanning an organization's repos](../org-scan.md). This page adds the GitLab details.

**Status in this build.** The discovery run (`trustabl-discover --org gitlab:NAME`, see [run.md](../run.md)) runs this connector and hands each clone to the code scan.

## What it reads

- `GET /api/v4/groups/{group}/projects` (100 per page, subgroups included, archived left out, with statistics): `id`, `path_with_namespace`, `default_branch`, `archived`, `empty_repo`, `statistics.repository_size`. Archived and empty projects, and projects with no default branch, are skipped.
- `GET /api/v4/projects/{id}/repository/tree` (recursive, 100 per page): the `path` of each file. At most 10 pages for a project.
- `GET /api/v4/projects/{id}/repository/files/{path}/raw`: up to 10 manifest files per project, such as `package.json` or `requirements.txt`, and up to 10 GitHub Actions workflow files, which a project moved from GitHub may still hold. A manifest is read only to look for package names of known agent frameworks, and a workflow file only to look for known AI actions. Neither is kept.
- `GET /api/v4/user`: only when it borrows a token, to check it.
- `git clone --depth 1` of each candidate project, then the code scan reads the clone. See [Code scan](../code-scan.md).

## Set it up

You need a group on gitlab.com or on your own GitLab server, and a token that can read its projects.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| orgs | `TRUSTABL_GITLAB_ORGS` | yes | Group paths to scan, such as `acme/platform`. |
| url | `TRUSTABL_GITLAB_URL` | no | Your self-managed server address. https, no path. Default `https://gitlab.com`. |
| max_repos | `TRUSTABL_GITLAB_MAX_REPOS` | no | Most projects to clone in one run, 1 to 100000. Default 1000. |
| token | `TRUSTABL_GITLAB_TOKEN` | yes | A token on one line, no spaces. |

There is one credential form, a token. Detect looks for `GITLAB_TOKEN`, then the output of `glab config get token`, and may ask `glab config get host` which server that is for. It starts `glab` with its usage reports and update checks off, because a report carries the token in `GITLAB_TOKEN`. It checks the token with the server it is for before use. Under `--yes` or in CI, a token borrowed from `GITLAB_TOKEN` or `glab` is used only when you name the source with `--only`, or name a GitLab group with `--org`. Run `trustabl-discover connect gitlab` to store a token in the OS keychain.

### Which server a token is for

A token is sent only to the server it is for.

- One that you give, by variable or with `connect`, is for the server in `url`, and for gitlab.com when `url` is left out.
- One that is found on the machine is for the server that `glab` is set up for: the one in `GITLAB_HOST`, `GITLAB_URI` or `GL_HOST`, else the one in the settings of `glab`, else gitlab.com. That server fills `url`. When `url` names another one, the token is not used.

Sometimes a token may be for another server than that. Then it is not used until you set `TRUSTABL_GITLAB_URL`, also when it is for gitlab.com. For one that `connect` stored with no `url`, run `connect` again. `doctor` and the run say so.

- **`glab` is set up for another server.** A token that you give needs its `url`.
- **`connect` stored the `url` of another server.** A token that you give by variable needs its own `url`, also when it is for that server.
- **A variable names another server.** This counts when none of the three variables above is set: `CI_SERVER_URL`, which GitLab sets in a CI job, or `GITLAB_API_HOST`, `GITLAB_REPO`, `GITLAB_BASE_URL`, `GITLAB_URL` or `GL_URL`, which `glab` and other tools read. A token in a variable is not borrowed, and one that you give needs its `url`. When no variable holds a token, the login that `glab` keeps for its server is still used there.
- **`glab` is installed and does not answer**, such as in an elevated run, where it is not started. A token in a variable is not borrowed, unless one of the three variables names the server, or `CI_SERVER_URL` names gitlab.com.
- **Something is stored for GitLab and cannot be read**, such as in a locked keychain. Nothing is borrowed, and a token that you give by variable needs its `url` in a variable too.

## Least permissions

- A personal, group or project access token with `read_api` and `read_repository`. On gitlab.com Free only a personal access token can be created, because GitLab asks for Premium to create a group or a project one.
- The account behind it needs at least the Reporter role in the group. The live check used the group's owner, so this floor is not verified.
- A token that can also write would add nothing the connector uses. The code does not refuse or warn about one.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /api/v4/user` | 0 or 1 | Only when a token is borrowed. |
| `GET /api/v4/groups/{group}/projects` | ceil(project records / 100) per group | At most 1000 pages. A next-page number past that is an error and a `repos-not-listed` gap. |
| `GET /api/v4/projects/{id}/repository/tree` | 1 to 10 per project | 100 entries per page. A larger tree counts as cut short, and the project is cloned. |
| `GET /api/v4/projects/{id}/repository/files/{path}/raw` | 0 to 20 per project | Up to 10 manifests and 10 GitHub Actions workflow files. None when a marker path is seen. More than 10 of either means no reads and a clone. |
| `git clone` (not an API call) | 1 per candidate project | At most `max_repos` (default 1000), 5 minutes each. |

API requests per run: the `GET /api/v4/user` check (0 or 1) + list pages + T + M, where T is 1 to 10 for each listed project and M is at most 20 per project. The request budget for `gitlab` is 200,000 per pass; a pass that runs out stops and the report names a gap. Projects over 1 GiB (by the repository size GitLab reports) are not cloned. A pass in the discovery run may run for up to 6 hours, so a large group can be read in full. A pass that runs out of time keeps what it read and the report carries a `pass-timeout` gap. The `GET /api/v4/user` check is sent under the API name `gitlab-api`, while the budget is declared for `gitlab`, so the check has no budget of its own and gets the default of 10,000.

## Audit events

It signs in with a token on every call, lists projects, reads trees and manifests, and clones over HTTPS with the same token. It sends no write call. On a free group there is no audit log to check: GitLab asks for Premium to turn on audit events, and the account's authentication log stayed empty. The only trace of the run was the token's last-used date, which GitLab shows on the token page. Whether a paid plan records these reads or clones in its audit log is not verified. Check your GitLab audit log after a first run.

## What it cannot see

The first six are always listed. The rest appear when a pass meets them.

- `default-branch-only`: only the default branch was read.
- `repos-prefiltered`: some projects were skipped on manifests, workflow files and paths alone.
- `committers-not-read`: clones are shallow, so who committed is not known.
- `archived-repos`: archived projects were skipped.
- `setup_parts_not_read`: the code scan reads the parts of a Claude Code setup only, so the parts of any other client's setup, such as a `.mcp.json` that GitHub Copilot also uses, are not read.
- `workflow_scripts_not_read`: of a GitHub Actions workflow file only the actions its steps name are read. An agent that a `run:` script starts, or that is inside another action or a workflow of another repo, is not found.
- `test_files_left_out`: what only test files show is not listed, such as a sample agent in a folder named `tests` or `testdata` ([Test files](../code-scan.md#test-files) has the rule). When the Analyzer finds agents there, the terminal and the HTML report say how many.
- `workflow_files_not_read`: some GitHub Actions workflow files could not be read in full, so an agent that one of them starts may be missing.
- `repos-not-listed`: the project list was cut short, for example by an error on a later page.
- `repos-not-scanned`: a clone or scan failed, a project had no usable path, or time ran out. The reason is one of `missing_permission`, `unreachable`, `timeout`, `provider_error`, `credential_refused`, `rate_limited`, `budget_spent` or `limit_reached`, and `partial` for a project with no usable name.
- `repos-over-limit`: more candidates than `max_repos`.
- `repos-too-large`: projects over 1 GiB were not cloned.

Gaps from the code scan on a repo are added with the reason `partial`. Each gap that is not always listed makes the pass partial, except `workflow_files_not_read`: it leaves what is known of every other agent as it is.

## Feedback

Run `trustabl-discover feedback gitlab`. It writes `./trustabl-discover-feedback/gitlab-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
