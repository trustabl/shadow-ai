# Set up Trustabl Discover

This page is for the person who installs Trustabl Discover and runs it for a team. It covers installing it, connecting sources, and sending reports to a Trustabl Console, which is optional. To try it first on one machine and one repo, see [evaluate.md](evaluate.md).

## Install

The newest build is an alpha, `v1.0.0-alpha.4`. Download the archive for your system from the [releases page](https://github.com/trustabl/shadow-ai/releases), check it as [verifying-releases.md](verifying-releases.md) shows, and put `discover` on your PATH. There is no Homebrew or Scoop package yet. To build from source instead, you need Go 1.26 or newer, and git.

```sh
git clone https://github.com/trustabl/shadow-ai.git
cd shadow-ai
go build ./cmd/discover
./discover version
```

`version` prints the build and the date of its detection data. On Windows, the program is `discover.exe`. Debian and Ubuntu have a package for hardware detection with a program of the same name. When the first line of `discover version` says `Trustabl Discover`, you run this one.

Each release has an archive for each platform, with SHA-256 checksums, build attestations and an SBOM for each binary. [verifying-releases.md](verifying-releases.md) shows how to check a download. Release binaries are checksummed and attested. They are not code signed yet.

There is a Docker image too, with the Analyzer and its rules in it. It scans repos and connected sources, but not the machine. See [docker.md](docker.md).

### The Analyzer, for the code scan

The code scan lists the agents in a repo only when the [Trustabl Analyzer](https://github.com/trustabl/agent-reliability-analyzer), the free open-source `trustabl` scanner, is on your PATH. It needs version 0.1.13 or newer. Run `trustabl rules pull` once, and again when its rule cache gets old. Without the Analyzer, repos where something was seen are listed as candidates.

Either way, a repo needs an `origin` remote, because the report names a repo by it. A folder without one gives no rows, only the `repo_no_remote` gap and a note on stderr.

## Check the machine

```sh
./discover doctor
```

`doctor` checks what Discover itself needs: how old its detection data is, whether it can write to its state folder and to the report folder, whether the OS keychain is open, and whether `git` and the Analyzer are here and can be used. On a Mac it also says whether macOS keeps the folders of some browsers from the scan. For each thing that is not as it should be, it says what to do.

It sends nothing, and it checks no login. It exits with 0 when a run can work and with 2 when it cannot, such as when the state folder cannot be written.

## Connect sources

The machine scan (`endpoint`) and the code scan (`code`) need no credentials. Neither do [A2A agent cards](connectors/a2a-cards.md) and [OpenTelemetry](connectors/opentelemetry.md) traces and log records, which need to know where to look: the hosts, or the folder with the files. The trace stores [Jaeger](connectors/jaeger.md) and [Grafana Tempo](connectors/tempo.md) need their address, and a credential only when they ask for a sign-in.

Connectors for services such as GitHub, Okta and Microsoft Entra ID are built in. The discovery run (`./discover` with no command, see [run.md](run.md)) reads every source it finds a credential for. Set up their credentials with:

```sh
./discover sources
./discover connect okta
./discover connections
./discover disconnect okta
```

- `sources` lists every source, what it fills, whether it has been tested and its setup page.
- `connect ID` asks for a source's credential at a hidden prompt, tries it with a few read-only requests and keeps it in the OS keychain. It takes no secret on the command line.
- `connections` tries the credential of every source that is set up here, also one it found in another tool, and says which ones work. It never shows a value.
- `disconnect ID` removes the stored credential.

`connections` came after `v1.0.0-alpha.4`, and so did a `doctor` that checks Discover itself. Until the next release, build from source to use them.

Each source's page in [connectors](connectors/README.md) lists the least permissions it needs. Give Discover a read-only credential. In CI and scripts, set variables named `TRUSTABL_<ID>_<FIELD>` instead, such as `TRUSTABL_OKTA_DOMAIN` and `TRUSTABL_OKTA_API_TOKEN`. [credentials.md](credentials.md) says where a credential can come from and how it is kept.

Fleet, Kubernetes, n8n and A2A agent cards have run against self-hosted servers, GitHub, GitLab, Bitbucket and Okta against free accounts, and Salesforce Agentforce against a developer org. These are marked live, with the date. Every other connector has not run against a real account yet, so each is marked "Untested, use at your own risk". `discover feedback ID` writes a source's call log to a local file, with a link to tell us how it went.

## Send reports to a Trustabl Console (optional)

The `endpoint` and `code` scans print their report on stdout, and the discovery run writes its report files to a folder. None of them sends a report anywhere by itself. If your organization runs a Trustabl Console, `--push` also sends the report there. This is the only call Discover makes to anything Trustabl, and it happens only when you ask for it.

### On the Console

The Console needs no change for Trustabl Discover, only a token for each collector name. Its operator:

1. Makes one token per collector name, a random string of at least 32 characters, for example with `openssl rand -hex 32`.
2. Adds the tokens to the Console's `INVENTORY_COLLECTOR_TOKENS` setting as `name=token` pairs, comma separated: `discover=<token>,discover-endpoint=<token>`. `endpoint` reports as `discover-endpoint`, and `code` and the discovery run as `discover`.
3. Restarts the Console service. It reads `INVENTORY_COLLECTOR_TOKENS` only when it starts.

A kind of run that should keep its own coverage, such as a nightly CI scan, gets its own name and token: `--collector ci-nightly` with `ci-nightly=<token>`.

### Where Discover runs

To run it in CI or through an MDM, start from the [recipes](recipes/README.md).

Put the token for the run's collector name in the `TRUSTABL_COLLECTOR_TOKEN` environment variable, and add `--push` with the Console's address:

```sh
export TRUSTABL_COLLECTOR_TOKEN="$(cat discover-endpoint.token)"
./discover endpoint --push https://console.example.com > machine-report.json
```

`--push URL` on the discovery run and on `code` works the same way with the `discover` token, and `push FILE --to URL` sends a report file that a run wrote earlier. Discover sends the token as a bearer token and never prints it. [push.md](push.md) covers the address rules, parts, retries, what is printed and the exit codes.

### Known limits

These hold until the Console reads schema version 2.

- **Each collector has one fixed list of gaps.** The Console keeps one coverage row per collector, so an endpoint report is sent with the same `not_covered` list from every machine: everything this release does not read on any operating system, plus `signatures_stale` when the detection data is old. A machine's own gaps stay in its local report and in its summary line on stderr.
- **The refused count can be too low for a push sent in parts.** A report with more than 1,000 observations or 2 MiB goes in parts, and the Console shows only the last part's refused count. `push` lists every part's refusals on stderr.

### From the osquery endpoint collector

If your machines send reports to a Trustabl Console through Trustabl's osquery-based endpoint collector, `discover endpoint --schema 1` writes a report in the same version 1 form, with no osquery needed. Its agents and leads carry the same fingerprints, so a machine you move keeps its records in the Console and does not show twice. Use it where a script expects that report. `--push` sends the version 1 form with or without `--schema 1`. The reports go under the collector name `discover-endpoint`, so the Console needs a token for that name. [Moving from the V1 endpoint collector](endpoint.md#moving-from-the-v1-endpoint-collector) says what stays the same and what differs.

## Run size

Discover supports runs of up to 100,000 agents, the largest size measured. Reading the sources comes on top of the run's own work, and a pass over the repos of a large organization may take hours. [run-size.md](run-size.md) gives the time, memory and file sizes measured at each size, how they were measured, and the limits for large runs.
