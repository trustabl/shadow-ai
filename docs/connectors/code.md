# Code scan

Source id `code`. Fills: found, identity, access, risk, control. Mode: snapshot.

**Live-tested on 2026-12-17 over real repos.** They were the project's own, never a customer's. Its tests also run on fixture repos. If you run it on other repos, please [send feedback](#feedback).

It looks through repos already on your machine for AI agents and prints one report. The discovery run does the same scan (see [run.md](../run.md)). It makes no network call unless you send the report with `--push`. For detail, see [Code scan](../code-scan.md). The four org connectors ([GitHub](github.md), [GitLab](gitlab.md), [Azure DevOps](azure-devops.md), [Bitbucket](bitbucket.md)) clone repos and run this same scan on each clone.

## What it reads

- Files in each repo you name: manifests, source files (the first 256 KiB of each, for import lines), MCP client configs, coding-agent setup files, A2A agent cards, GitHub workflow files and deploy files. It keeps names and settings, never file contents.
- For the control of an agent, the calls and policy files of Microsoft's Agent Governance Toolkit (AGT) in the agent's own project. The package alone does not count. See [Controls in the code](../code-scan.md#controls-in-the-code).
- Never a report Discover wrote. It skips the default report folder, `trustabl-discover-report`, and any JSON report of this tool kept in the repo under another name, so a report kept beside the code does not change the next run.
- The first address of the `origin` remote in the repo's own git config, to name the repo. The raw address is not stored or printed.
- CODEOWNERS and the git history of a path (the last 90 days, at most 200 lookups per repo), to name an owner.
- With `--pseudonymize`, who wrote the newest 20,000 commits of a repo with agents, to know whose names to leave out. See [pseudonymize.md](../pseudonymize.md).
- The output of the Analyzer (`trustabl`, the free open-source scanner), when it is installed.

## Set it up

No credential is needed.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| `--repo` | none | no | A local repo to scan. Repeat it for more. Default `.`. |
| `--no-analyze` | none | no | Do not run the Analyzer. Repos are then reported as candidates. |
| `--signatures` | none | no | Use a newer signatures bundle (every command takes this). |
| `--collector NAME` | none | no | Collector name. Default `discover`. |
| `--push URL` | `TRUSTABL_COLLECTOR_TOKEN` | no | Send the report to a Trustabl Console. See [push.md](../push.md). |

To list each agent, install the Analyzer so `trustabl` is on your PATH, and run `trustabl rules pull` once. Discover never runs `rules pull` itself. Without the Analyzer, repos where the finder saw something are listed as candidates. With it, so is a repo that uses an agent framework and in which the Analyzer lists no agent.

## Least permissions

Read access to the repo folders you name, and to the `.git` folder for the remote and history lookups. It writes nothing to the repos. It needs no account on any service and no token.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| Network requests | 0 | The code scan makes none. `--push` sends the report, see [push.md](../push.md). |
| `git` (`config`, `log`) | up to 201 per repo | One `config` and at most 200 `log` lookups. Local only, in a temporary folder with settings that Discover writes. 30 seconds for each `log`. |
| `trustabl version` | 1 per run | 30 seconds. |
| `trustabl scan --format json --no-rules-update <repo>` | 1 per repo with a lead | Local. 10 minutes each, run with `CI=1` and `TRUSTABL_TELEMETRY=disabled`. Output is read up to 256 MiB. |

The finder has depth 32, 200,000 entries, 1 MiB per manifest, config, deploy or workflow file, 500 workflow files, 256 MiB read in all and 2 minutes. A report holds at most 1000 observations. The Analyzer is run with `--no-rules-update`, so it does not fetch rules. Whether the Analyzer makes network calls on its own is not covered here.

## Audit events

It calls no vendor, so no vendor audit log records it. It runs local programs (git and the Analyzer) and reads files, so a security product on the machine may notice the process or the file reads. Whether yours does is not verified.

## What it cannot see

The code scan names these in the report: `analyzer_not_installed`, `analyzer_skipped`, `analyzer_too_old`, `analyzer_version_unknown`, `analyzer_failed`, `analyzer_timeout`, `analyzer_rules_not_cached`, `analyzer_wrong_binary`, `analyzer_bad_output`, `analyzer_files_skipped`, `analyzer_rules_stale`, `analyzer_rules_skipped`, `repo_no_remote`, `git_not_installed`, `git_failed`, `setup_parts_not_read`, `workflow_scripts_not_read`, `workflow_files_not_read`, `test_files_left_out`, `values_left_out`, `skipped_cap`, `scan_deadline`, `skipped_special_file`, `read_denied.repo` and `signatures_stale`. Each one's meaning is in the gap table of [Code scan](../code-scan.md). `setup_parts_not_read`, `workflow_scripts_not_read`, `workflow_files_not_read` and `test_files_left_out` do not make the source partial on their own. Folders such as `node_modules`, `.venv` and `vendor` are not entered.

## Feedback

This scan keeps no interaction log, because it makes no network call. `trustabl-discover feedback code` still writes a file with the source, version, system and status to `./trustabl-discover-feedback/code-<date>.log` and prints a link to open an issue. Read the file before you share it. Nothing is uploaded.
