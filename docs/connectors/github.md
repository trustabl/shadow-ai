# GitHub organization repos

Source id `github`. Fills: found, identity, access, risk, control. Mode: snapshot.

**Live-tested on 2026-12-17 against a free GitHub organization.** The live check scanned an organization with six repos, with a token from an organization owner. It found four agents in three repos, built with the OpenAI Agents SDK and LangGraph. It cloned a private repo with the token, skipped a repo with no agents on its manifests and paths, skipped an archived repo, and read an empty repo as empty. Its requests matched the Footprint table below. It covered the token form. The GitHub App form ran on 2026-12-18, in a run of the [nightly org scan recipe](../recipes/github.md#nightly-org-scan) on GitHub Actions: signed in as an App with read access to Contents and Metadata, it found the same four agents, the private repo's included. On 2026-12-30 the same organization was read again with an owner's token, now with the two calls about the organization itself. GitHub answered both. The one app installed there was not an AI app, there was no open alert, and secret scanning was off in every repo, so the report said the repos were not checked for leaked keys. On 2026-12-31, with the Claude app installed on the organization, the report listed it with the permissions and the date that GitHub gives. Not run for real: an open alert, a workflow file that starts an agent, GitHub Enterprise Server, an enterprise on `ghe.com`, a fine-grained token's permissions, an App that holds the two optional permissions and repos over 1 GiB. Its tests also run against a fake server built from the vendor's documented API. If you run it on another plan or host, please [send feedback](#feedback).

It lists the repos of a GitHub organization, decides from file paths and manifests which ones may hold an agent, clones those, and runs the code scan on each clone. It finds agents in code, and agents that a GitHub Actions workflow starts, and adds an owner, the things each agent touches and its risks. It also lists the [AI apps installed on the organization](#installed-ai-apps) and checks for [leaked keys of AI providers](#leaked-ai-keys). Setup, permissions and gaps for all four repo hosts are in [Scanning an organization's repos](../org-scan.md). This page adds the GitHub details.

**Status in this build.** The discovery run (`discover --org github:NAME`, see [run.md](../run.md)) runs this connector and hands each clone to the code scan.

## What it reads

- `GET /orgs/{org}/repos` (100 per page): `full_name`, `default_branch`, `archived`, `disabled`, `size`. Archived and disabled repos are skipped.
- `GET /repos/{owner}/{repo}/git/trees/{ref}`: the file `path` of each entry, and whether the list was cut short. A 409 answer (a repo with no commits) is read as an empty repo.
- `GET /repos/{owner}/{repo}/contents/{path}`: up to 10 manifest files per repo, such as `package.json`, `requirements.txt` or `pom.xml`, and up to 10 workflow files in `.github/workflows`. A manifest is read only to look for package names of known agent frameworks, and a workflow file only to look for known AI actions. Neither is kept.
- `GET /orgs/{org}/installations` (100 per page): `app_id`, `repository_selection`, `permissions`, `created_at` and `suspended_at` of each installed app.
- `GET /orgs/{org}/secret-scanning/alerts` (100 per page): `state`, `secret_type`, `validity` and the repo's `full_name`. Every request carries `hide_secret=true`, so GitHub leaves the secret out of its answer, and the connector has no field that could hold one.
- `GET /rate_limit`: only when it borrows a token, to check it.
- With a GitHub App: `GET /orgs/{org}/installation` and `POST /app/installations/{id}/access_tokens`.
- `git clone --depth 1` of each candidate repo from `https://github.com/{owner}/{repo}.git` (your own address when `url` is set), then the code scan reads the clone. See [Code scan](../code-scan.md).

## Installed AI apps

An AI app that an owner installed on the organization is listed as an agent, such as `Claude (installed on acme)`. The report shows:

- its name and its App ID;
- whether it may use all repos or only the ones an owner chose, but not which ones;
- its permissions, and which of them can write;
- when it was installed, and whether it is suspended.

An app is known by its App ID, which the [detection data](../signatures.md) lists. An app with a known name and another ID is not a match. Apps that do not match are counted and never named, so an AI app the detection data does not list is not in the report. GitHub's list does not say who installed an app, so its owner is "not checked". An app on two organizations is two agents.

This list does not hold apps that people connected to their own accounts.

## Leaked AI keys

When secret scanning finds a key in a repo, GitHub opens an alert. An open alert on the key of an AI provider gives every agent found in that repo's code the risk `credential_leaked`:

| GitHub says the key is | Severity |
|---|---|
| active | critical |
| inactive | low |
| unknown, or nothing | high |

The worst open alert counts. The report never holds the key, and does not name its kind or place. To clear the risk, revoke the key at its provider and close the alert.

A repo with no open alert counts as checked only when GitHub says secret scanning is on there. GitHub says so only to an admin of the repo, an organization owner or a security manager. With any other credential, which can include a GitHub App, a leaked key still shows and every other repo stays not checked for leaked keys. An agent the Analyzer read keeps its findings, or that there were none.

The kinds of key asked for are `secret_types` in the [detection data](../signatures.md). Google's general API key is left out, because most of those have nothing to do with AI.

## Set it up

You need an organization and a credential that can read its repos. It can be on github.com, on `SUBDOMAIN.ghe.com` (GitHub Enterprise Cloud with data residency) or on a GitHub Enterprise Server.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| orgs | `TRUSTABL_GITHUB_ORGS` | yes | Organization names to scan. Each must be a GitHub organization name. |
| url | `TRUSTABL_GITHUB_URL` | no | Your own address: `https://SUBDOMAIN.ghe.com`, or the one of your Enterprise Server. https, no path. Default `https://github.com`. |
| max_repos | `TRUSTABL_GITHUB_MAX_REPOS` | no | Most repos to clone in one run, 1 to 100000. Default 1000. |
| token | `TRUSTABL_GITHUB_TOKEN` | with form token | A token on one line, no spaces. |
| private_key | `TRUSTABL_GITHUB_PRIVATE_KEY` | with form app | The GitHub App's RSA private key, in PEM. |
| app_id | `TRUSTABL_GITHUB_APP_ID` | with form app | The App's ID or client ID. |

Give either a token or an App key. The code reads the token first, so a token wins when both are set. Prefer the App: the connector asks GitHub for an installation token that can only read contents and metadata, renews it before it ends, and drops it after the run. With a token, you control what it can do.

Detect looks for, in order, `GH_TOKEN` and `GITHUB_TOKEN`, then the output of `gh auth token`. When `GH_HOST` names an Enterprise Server, it takes `GH_ENTERPRISE_TOKEN` and `GITHUB_ENTERPRISE_TOKEN` instead of the first two. When `GH_HOST` names an address on `ghe.com`, it stays with the first two, as `gh` does. It checks the token with the server it is for before use. Under `--yes` or in CI, a token borrowed from these variables or from `gh` is used only when you name the source with `--only`, or name a GitHub organization with `--org`. Run `discover connect github` to store a credential in the OS keychain.

### Which server a credential is for

A credential is sent only to the server it is for.

- One that you give, by variable or with `connect`, is for the server in `url`, and for github.com when `url` is left out.
- A token that is found on the machine is for the server in `GH_HOST`, and for github.com when that is not set. That server fills `url`. When `url` names another one, the token is not used.

Sometimes a credential may be for another server than that. Then it is not used until you set `TRUSTABL_GITHUB_URL`, also when it is for github.com. For one that `connect` stored with no `url`, run `connect` again. `connections` and the run say so.

- **`GH_HOST` names another server than github.com.** A credential that you give needs its `url`.
- **`connect` stored the `url` of another server than github.com.** A credential that you give by variable needs its own `url`, also when it is for that server.
- **Another variable names another server.** This counts when `GH_HOST` is not set: `GITHUB_SERVER_URL` or `GITHUB_API_URL`, which GitHub sets in a job, or `GITHUB_BASE_URL`, `GITHUB_URL`, `GH_URL`, `GITHUB_HOST` or `GH_REPO`, which `gh` and other tools read. `GH_TOKEN` and `GITHUB_TOKEN` are not borrowed, and a credential that you give needs its `url`. When neither of the two is set, the login that `gh` keeps for github.com is still used there.
- **Something is stored for GitHub and cannot be read**, such as in a locked keychain. Nothing is borrowed, and a credential that you give by variable needs its `url` in a variable too.

## Least permissions

- Read access to `Contents` and `Metadata` on the organization's repos, through a fine-grained token or a GitHub App.
- A classic token needs `repo`, which can also write. The connector does not need that, and it does not warn about it. Prefer the other two.
- Optional, to list installed AI apps: read access to the organization's `Administration`. A token must belong to an organization owner, and a classic one needs `read:org`.
- Optional, to check for leaked AI keys: read access to `Secret scanning alerts`. A token must belong to an organization owner or a security manager, and a classic one needs `repo` or `security_events`.
- A GitHub App token is minted with `contents: read` and `metadata: read`. The two optional permissions are added, to read only, when the App's installation already holds them. Nothing else is asked for, even when the App holds more, so an App set up without them keeps working.

Without an optional permission the rest of the scan is the same, and the report says what was not checked.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /rate_limit` | 0 or 1 | Only when a token is borrowed. |
| `GET /orgs/{org}/installation` | 1 per org | App form only. |
| `POST /app/installations/{id}/access_tokens` | 1 per org, more on a long run | App form only. A new one when under 10 minutes of life is left. |
| `GET /orgs/{org}/repos` | ceil(repo records / 100) per org | At most 1000 pages (100,000 records). More than that is a `repos-not-listed` gap. |
| `GET /repos/{owner}/{repo}/git/trees/{ref}` | 1 per listed repo | Skipped when the default branch name is empty or has a `/`. |
| `GET /orgs/{org}/installations` | ceil(installed apps / 100), at least 1, per org | At most 1000 pages. Sent to github.com only, and not with an App that does not hold the permission. |
| `GET /orgs/{org}/secret-scanning/alerts` | ceil(open alerts on AI keys / 100), at least 1, per org | As above. |
| `GET /repos/{owner}/{repo}/contents/{path}` | 0 to 20 per repo | Up to 10 manifests and 10 workflow files. None when a marker path is seen. More than 10 of either means no reads and a clone. |
| `git clone` (not an API call) | 1 per candidate repo | At most `max_repos` (default 1000), 5 minutes each. |

API requests per run: the rate limit check (0 or 1) + 2 x orgs (App only, more when a token is renewed) + list pages + R + M, where R is the repos listed and M is at most 20 x R. The request budget for `github` is 200,000 per pass; a pass that runs out stops and the report names a gap. Repos over 1 GiB (by the size GitHub reports) are not cloned. A pass in the discovery run may run for up to 6 hours, so a large organization can be read in full. A pass that runs out of time keeps what it read and the report carries a `pass-timeout` gap.

## Audit events

It signs in with a token, or with an App key that mints an installation token (the `POST` above creates a short-lived token and nothing else). It then lists repos, installed apps and open secret scanning alerts, reads trees, manifests and workflow files, and clones over HTTPS with the same credential. It sends no write call. On a free organization, the audit log showed no event for the listing of repos, the tree and manifest reads or the clones. It showed only changes, such as a new repo or pull request. It was not looked at for the lists of installed apps and alerts. Whether a paid plan records them is not verified. Check your GitHub audit log after a first run.

## What it cannot see

The first six are always listed. The rest appear when a pass meets them.

- `default-branch-only`: only the default branch was read.
- `repos-prefiltered`: some repos were skipped on manifests, workflow files and paths alone.
- `committers-not-read`: clones are shallow, so who committed is not known.
- `archived-repos`: archived and disabled repos were skipped.
- `setup_parts_not_read`: the code scan reads the parts of a Claude Code setup only, so the parts of any other client's setup, such as a `.mcp.json` that GitHub Copilot also uses, are not read.
- `workflow_scripts_not_read`: of a workflow file only the actions its steps name are read. An agent that a `run:` script starts, or that is inside another action or a workflow of another repo, is not found.
- `test_files_left_out`: what only test files show is not listed, such as a sample agent in a folder named `tests` or `testdata` ([Test files](../code-scan.md#test-files) has the rule). When the Analyzer finds agents there, the terminal and the HTML report say how many.
- `workflow_files_not_read`: some workflow files could not be read in full, so an agent that one of them starts may be missing.
- `installed-apps-not-checked`: the AI apps installed on an organization were not checked, or not all of them. `missing_permission` says the credential may not list them. `not_visible` says it is not on github.com: an Enterprise Server gives apps IDs of its own, and on `ghe.com` this was not checked yet.
- `leaked-keys-not-checked`: not every repo was checked for leaked AI keys. `missing_permission` says the credential may not list the alerts. `not_visible` says that secret scanning is off in a repo, that GitHub does not say whether it is on, or that it is not on github.com: an Enterprise Server may be too old to leave the secret out of its answer, and on `ghe.com` this was not checked yet.
- `repos-not-listed`: the repo list was cut short, for example by an error on a later page.
- `repos-not-scanned`: a clone or scan failed, a repo had no usable name, or time ran out. The reason is one of `missing_permission`, `unreachable`, `timeout`, `provider_error`, `credential_refused`, `rate_limited`, `budget_spent` or `limit_reached`, and `partial` for a repo with no usable name.
- `repos-over-limit`: more candidates than `max_repos`.
- `repos-too-large`: repos over 1 GiB were not cloned.

Gaps from the code scan on a repo are added with the reason `partial`. Each gap that is not always listed makes the pass partial, except `workflow_files_not_read`, `installed-apps-not-checked` and `leaked-keys-not-checked`: they leave what is known of every other agent as it is.

## Feedback

Run `discover feedback github`. It writes `./trustabl-discover-feedback/github-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
