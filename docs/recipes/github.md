# GitHub Actions

**Pull request check and nightly org scan run on 2026-12-18 with release 1.0.0-alpha.1.** The pull request check ran as written, on GitHub Actions in a public and a private repository of a free organization. The public repository holds two agents, built with the OpenAI Agents SDK and LangGraph, and a `.mcp.json`. The runs on 2026-12-18 covered:

- The install step, in every run. It downloaded the 1.0.0-alpha.1 archive with the job's own token and checked its build attestation with `--signer-workflow` before it installed anything.
- A pull request that changes only the workflow, which passed, and the push to `main` that merged it, which scanned without a gate. Code scanning kept the alert numbers of the earlier runs.
- A pull request that adds an agent the check scores High. The scan step exited 4 and failed the job, both uploads still ran, and code scanning added an alert on the pull request.
- A pull request in the private repository, which has no GitHub Code Security. The upload to code scanning failed, and the job still passed with the scan's result.

The first runs, on 2026-12-17, built Trustabl Discover from source at a pinned commit, since there was no release yet. Every other step ran as written. They covered:

- Three pushes to `main`. The alerts kept their numbers across the runs, and an alert followed its agent when lines were added above it.
- A readme-only pull request, and one that only moved a High agent down a line. Both passed.
- A pull request that adds a second shell tool to a High agent. It failed the job.

The nightly org scan ran once by hand on 2026-12-18, from the private repository of the same organization. Its steps ran as written, with the organization's name, and with a stand-in Console on the runner in place of your Console's address, since the test Console cannot be reached from GitHub's runners. Two added steps started the stand-in and printed what it received. The stand-in checked the collector token and answered as the Console does. The run covered:

- The install steps, as in the pull request check.
- The scan, signed in as a GitHub App with read access to Contents and Metadata, with no token. It found four agents in three repositories, the private one included.
- The push. The stand-in received one report on the Console's path, with the collector token: four agents from the `discover` collector. The scan printed that the Console accepted it.
- The report, kept as an artifact for 7 days.

No run covered a pull request from a fork, a required status check, a scheduled run of the nightly org scan, or its push to a real Console. [How they are tested](README.md#how-they-are-tested) says what else has been checked.

## Pull request check

Copy [github/trustabl-discover.yml](github/trustabl-discover.yml) to `.github/workflows/trustabl-discover.yml` in the repository to check.

It runs on every pull request and on every push to `main`. If your default branch has another name, change `branches: [main]`. The job:

1. Downloads Trustabl Discover with the job's own token and checks the archive's build attestation, with `--signer-workflow`, so only an archive built by this repository's release workflow is installed.
2. Downloads the Analyzer, checks it against the SHA-256 beside its version, and pulls its production rules.
3. On a pull request, fetches the base commit and passes it as `--base` with `--fail-on high`. On a push to `main`, it scans without a gate, so code scanning stays current.
4. Uploads the SARIF report to code scanning under the category `trustabl-discover`, and keeps the report folder as an artifact. Both uploads run when the scan fails.

The check's score leaves out the time an agent has gone without governance, so a new agent the report puts in the High band can still pass `--fail-on high`. In the run above, a new agent with one shell tool scored 70 in the report and passed the check. [The pull request check](../run.md#the-pull-request-check) explains the score.

It needs no secrets. `security-events: write` lets it upload to code scanning, which needs `actions: read` in private repositories. Code scanning in a private or internal repository needs GitHub Code Security. Without it, or with a token that cannot write security events, as a pull request from a fork may get, the upload fails and the job's result stays the scan's.

To block merges, make the `discover` job a required status check in the branch's ruleset or protection rule.

## Nightly org scan

Copy [github/trustabl-discover-nightly.yml](github/trustabl-discover-nightly.yml) to `.github/workflows/` in a repository your security team owns. It runs every day at 02:17 UTC, and by hand from the Actions tab. It scans every repository of the organization and sends the report to your Trustabl Console.

A workflow's own token reads only its own repository, so the scan signs in as a GitHub App:

1. Create a GitHub App with read access to Contents and Metadata, and install it on the organization. [connectors/github.md](../connectors/github.md) lists what the scan calls, and [two optional permissions](../connectors/github.md#least-permissions) that let it list installed AI apps and check for leaked AI keys. The run above did not have those two.
2. In the repository's settings, add the App's ID as the variable `DISCOVER_APP_ID` and its private key as the secret `DISCOVER_APP_PRIVATE_KEY`.
3. Add the Console's token for the `discover` collector as the secret `TRUSTABL_COLLECTOR_TOKEN`. See [push.md](../push.md).
4. In the scan step, replace `corp` with your organization and `https://console.corp.test` with your Console's address.

The report names people, so the workflow keeps it for 7 days. Set `retention-days` to your own retention rule; [deploying-to-employees.md](../deploying-to-employees.md#retention) has more on retention.

## Keeping them current

Each action is pinned to a commit SHA, with its version in a comment. Dependabot keeps the pins current when it watches `.github/workflows`. Trustabl Discover's version is in the install step's name, the release tag and the archive name. The Analyzer's is in `V` and `S` in its step. Change a version and its SHA-256 together; see [changing versions](README.md#changing-versions).
