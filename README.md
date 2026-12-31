<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.png">
  <img alt="Trustabl Discover finds the shadow AI agents your company runs." src="docs/assets/banner-light.png">
</picture>

# Trustabl Discover: open-source shadow AI agent discovery

Trustabl Discover is an open-source command-line tool that discovers the shadow AI agents a company runs, on its machines, in its code and in connected services, scores their risk and builds an agent inventory. Its command is `discover`. With no subcommand it does one whole run: it reads the sources you can reach, scans this machine and your repos, joins what it found into agents, scores them and writes the report files.

Shadow AI agents are AI agents, assistants and MCP servers that run without IT or security approval.

Learn more at [trustabl.ai/shadow-ai-agents](https://www.trustabl.ai/shadow-ai-agents/).

## Shadow AI agents it finds

- **On a machine:** AI agents and assistants that are running, or installed as apps (AI browsers too), packages, browser extensions, or editor extensions and plugins. Also the MCP servers they are set up to use, and the settings, hooks, skills, subagents, plugins and instruction files of Claude Code, Codex, Cursor, Gemini CLI and GitHub Copilot.
- **In code:** agent frameworks in manifests and imports, MCP client configs, coding-agent setup files and A2A agent cards in local repositories, and the agents that a GitHub Actions workflow starts, such as Claude Code or Codex on a pull request. With the Trustabl Analyzer installed, each repo where something was seen gets a list of its agents.
- **On a GitHub organization:** the AI apps installed on it, with what they may read and write, and agents whose repo holds a leaked key of an AI provider.

What to look for comes from a dated detection bundle built into the program: products ([the list](docs/endpoint.md#which-agents-it-knows)), agent frameworks and MCP SDKs, the MCP config locations of 40 clients (such as Claude Code, Claude Desktop, Codex, Cursor, Gemini CLI, GitHub Copilot, OpenCode and Windsurf) and programs that enforce policy on agents. Each scan warns when the bundle is more than 120 days old, and `--signatures FILE` runs with a newer one. See [docs/signatures.md](docs/signatures.md).

## Sources

The run reads all of the sources below. The machine and the local repos also have a command of their own.

| Source | Command | What it reads |
|---|---|---|
| This machine | `endpoint` | Apps, packages, editor extensions and plugins, browser extensions, whether config files exist, process names and paths, MCP server lists, how five coding agents are set up (Claude Code, Codex, Cursor, Gemini CLI and GitHub Copilot), and the git email of each account |
| Local repositories | `code` | Manifests, imports, MCP client configs, coding-agent setup files, A2A agent cards, GitHub workflow files, deploy files for image digests and ARNs, CODEOWNERS, and the address with the most commits in the last 90 days to each file where it found something |

Both scans have had a live check, on the project's own machines and repos: the code scan over real repos (live 2026-12-17, own) and the machine scan on Windows 11, on Ubuntu 22.04 under WSL2 (live 2026-12-16, own) and on macOS 27 (live 2026-12-31, own).

The run reads the services below with their connectors. Fleet, Kubernetes, n8n, A2A agent cards, OpenTelemetry traces, Jaeger, Grafana Tempo, LiteLLM and IBM ContextForge have had a live check against self-hosted servers, GitHub, GitLab, Bitbucket and Okta against free accounts, and Salesforce Agentforce against a developer org. The others have not run against a real account yet, so each one is marked Untested. `sources` lists every source with what it fills, its test status and its setup page in [docs/connectors](docs/connectors/README.md).

- **Repositories across an organization:** GitHub, GitLab and Bitbucket Cloud (live 2026-12-17, free); Azure DevOps (Untested)
- **Device management:** Fleet (live 2026-12-17, self-hosted); Chrome Enterprise and 1Password Device Trust (Untested)
- **Identity and SaaS:** Okta (live 2026-12-18, free); Microsoft Entra ID, Microsoft 365, Google Workspace and Slack (Untested)
- **Agent platforms and cloud:** Microsoft Agent 365, Microsoft Copilot Studio, OpenAI Frontier, Amazon Bedrock AgentCore and Amazon ECS (Untested), Salesforce Agentforce (live 2026-12-17, developer), Kubernetes and A2A agent cards (live 2026-12-17, self-hosted), and n8n (live 2026-12-18, self-hosted)
- **AI and MCP gateways:** LiteLLM and IBM ContextForge (live 2026-12-30, self-hosted)
- **What agents did:** traces, from the files of an OpenTelemetry Collector, Jaeger or Grafana Tempo (live 2026-12-30, self-hosted), which show the tools, MCP servers, models and data sources each instrumented agent used. Coding agents in them, such as GitHub Copilot, are listed by name. Prompts, answers and what a tool was given or gave back are never kept
- **Who uses a coding agent, and how:** the log records of Claude Code, Codex, Gemini CLI and Qwen Code in the files of an OpenTelemetry Collector, which show the people, their MCP servers and the sessions with approvals or the sandbox off (checked with real records of Claude Code only)

## Quick start

The newest build is an alpha, `v1.0.0-alpha.4`. Download the archive for your system from the [releases page](https://github.com/trustabl/shadow-ai/releases), check it as [docs/verifying-releases.md](docs/verifying-releases.md) shows, and put `discover` on your PATH. There is no Homebrew or Scoop package yet. Or build from source, with Go 1.26 or newer:

```sh
git clone https://github.com/trustabl/shadow-ai.git
cd shadow-ai
go build ./cmd/discover
```

Or run the Docker image, with nothing to install. In the repo you want to scan:

```sh
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" \
  ghcr.io/trustabl/trustabl-discover:1.0.0-alpha.4
```

[docs/docker.md](docs/docker.md) has the command for Windows, and how to connect sources to it.

The examples below run the binary you built, `./discover`. A downloaded binary on your PATH runs as `discover`.

Do one whole run. It scans this machine and, when you are in a git work tree, that repo, and it writes `report.json`, `report.sarif` and `report.html` into `trustabl-discover-report`:

```sh
./discover
```

Each later run also says which agents are new, changed or gone since the last one.

Add `--org github:acme` to scan every repo of an organization, `--push URL` to send the report to a Trustabl Console, or `--fail-on high --base origin/main` to use it as a pull request check. [docs/run.md](docs/run.md) has every flag and the exit codes, and [docs/recipes](docs/recipes/README.md) has CI and MDM files to copy.

To scan only this machine and print the report:

```sh
./discover endpoint > machine-report.json
```

Run it as an administrator (root on Linux and macOS, an elevated prompt on Windows) to read every account on the machine. As an ordinary user, it reads only your own account and says how many other accounts it did not read. On a Mac, also give the app you run it in, such as Terminal, [Full Disk Access](docs/endpoint.md#full-disk-access-on-a-mac), or macOS can keep the folders of Chrome, Edge and Brave from it.

Scan local repositories:

```sh
./discover code --repo ./agents --repo ./tools > code-report.json
```

For a list of the agents in each repo, install the [Trustabl Analyzer](https://github.com/trustabl/agent-reliability-analyzer), the free open-source `trustabl` scanner, so that `trustabl` is on your PATH. Then run `trustabl rules pull` once, and again when its rule cache gets old. Without the Analyzer, or with `--no-analyze`, repos where something was seen are listed as candidates.

Check the build and the age of its detection data:

```sh
./discover version
```

On Windows, the program is `discover.exe`.

[docs/evaluate.md](docs/evaluate.md) walks through a first scan of one machine and one repo, and how to read the report. [docs/setup.md](docs/setup.md) covers setting it up for a team: connecting sources and the optional push.

## Outputs

The run writes `report.json`, `report.sarif` and `report.html` to the `--out` folder and prints a short summary. `report.html` is the Agent Exposure Report: one page that opens in a browser and makes no network request. See [docs/html-report.md](docs/html-report.md). Together the reports are an agent inventory: each agent with what it is, where it was found, who owns it, its risk score and the next step. `endpoint` and `code` each print one JSON report on stdout, and notes for you on stderr. Every report follows version 2 of the schema in [docs/report-schema.md](docs/report-schema.md). `--schema 1` writes the older form.

With `--push URL`, the run, `endpoint` and `code` also send the report to a Trustabl Console, and `push FILE --to URL` sends a report file. The token comes from `TRUSTABL_COLLECTOR_TOKEN`. See [docs/push.md](docs/push.md).

With `--pseudonymize`, the run, `endpoint` and `code` put a stand-in in place of the name of each person, account and machine. See [docs/pseudonymize.md](docs/pseudonymize.md).

With `mcp`, a coding agent such as Claude Code, Codex, Cursor or VS Code can ask about the newest report on this machine, for example which AI agents have no owner. It only reads the report, but what it answers goes where the coding agent sends its conversation. See [docs/mcp-server.md](docs/mcp-server.md).

The run exits 0 when it wrote the report and read a source in full, 2 on bad flags or an error, 4 when `--fail-on` was met, 5 when no source was read in full (or, with `--base`, the code scan was not), and 6 when the push failed. See [docs/run.md](docs/run.md).

`endpoint` exits 0 when it read the machine in full, 5 when the report printed but part of the machine was not read in full, 3 when no account could be read, and 2 on an error such as bad usage. `code` exits 0 when the report is written and 2 when it is not. A push that the Console refuses, or that cannot reach it after retries, exits 6, unless `endpoint` already exits 5. A push the Console takes only in part exits 0 and lists what it refused on stderr. `connections` exits 0 when every credential works and 5 when one does not. `doctor` exits 0 when a run can work and 2 when it cannot. The other commands exit 0 when they work and 2 when they do not. No command uses 1.

[docs/run.md](docs/run.md), [docs/endpoint.md](docs/endpoint.md) and [docs/code-scan.md](docs/code-scan.md) describe the flags, fields and limits.

## How it keeps your data safe

- **Read only.** Discover only reads. On a machine it reads names and settings, never the contents of your files. In a repo it reads manifests, configs, import lines, and the calls and policy files of a policy toolkit it knows. When installed, the Analyzer reads the repo's source files to list its agents. From its output the report keeps a fixed set of facts, such as each agent's name, file, line, framework and language, and the tools and permission counts of coding-agent setups. Reports hold no file contents.
- **Installs nothing.** Discover is one program that runs, writes or prints its report, and exits. Only `mcp` stays up, for as long as the coding agent that started it. The machine scan runs no helper program. The code scan runs `git` with its network protocols turned off, and the Analyzer when it is installed (`--no-analyze` skips it).
- **Nothing goes to Trustabl unless you push it.** The discovery run calls the connected services with read-only calls, while the machine and code scans make no network call, and the code scan runs the Analyzer with rule updates and telemetry off. The run writes reports to files only you can read, and `endpoint` and `code` print theirs on stdout. Only `push`, or `--push`, sends a report, and only to the Trustabl Console address you give, over https (plain http goes only to this machine).
- **No secrets in reports.** Discover never keeps a process's command line or environment, an MCP server's environment values, headers or arguments other than the package it launches or the host it connects to, or API keys and tokens. Code scans keep MCP server names only, and credentials are removed from git remote URLs.
- **Reports can name people.** A machine report can hold the address given with `--person`, addresses built with `--person-domain`, and each account's git email. A code report can hold the address CODEOWNERS gives for an agent's file. For a repo listed as a candidate, it can hold the CODEOWNERS address or the address with the most commits in the last 90 days to the file that made it a candidate. To share a report without the names, make it with [`--pseudonymize`](docs/pseudonymize.md). Before you scan staff machines, see [docs/deploying-to-employees.md](docs/deploying-to-employees.md).
- **Credentials in the OS keychain.** `discover connect` stores a source's credential in the macOS Keychain, the Windows Credential Manager or the Linux Secret Service, never in a plain file. It asks for the secret at a hidden prompt and never takes it on the command line. Variables named `TRUSTABL_<ID>_<FIELD>` work too, for CI. The run calls each connected source with read-only calls only. See [docs/credentials.md](docs/credentials.md).
- **Private state.** What Discover keeps between runs sits in a folder only you can read, and holds no credentials. On Linux and macOS it refuses a folder that other users can write to. See [docs/state.md](docs/state.md).

For security teams, [docs/security-model.md](docs/security-model.md) says what each command reads and calls, what Discover never reads, keeps or sends, and how to check a release.

## Status

Alpha. The newest build, `v1.0.0-alpha.4`, is on the [releases page](https://github.com/trustabl/shadow-ai/releases). Commands, flags and the report format can still change before 1.0.0.

- The run is built: `discover` with no subcommand reads every source it can reach, scans this machine and your repos, groups what it found into agents, scores each agent from 0 to 100, says which are new, changed or gone since the last run, writes the report as JSON, SARIF and an HTML page, and can send the report to a Trustabl Console. The pull request check (`--fail-on`, `--base`, `--new-only`) is built too.
- The `endpoint` and `code` commands can also be run on their own, and `push` sends a report file to a Trustabl Console.
- `mcp` answers a coding agent's questions about the newest report.
- `doctor` checks Discover itself: its detection data, its folders, the OS keychain, `git` and the Analyzer. `connections` tries the credential of each source that is set up and says which ones work. `connect` tries a source's credential and stores it in the OS keychain, and `disconnect` removes it. `sources` lists every source, and `feedback` writes a source's call log to a local file, with a link to tell us how it went. The run keeps what each connector sent, and `feedback` writes it out.
- Fleet, Kubernetes, n8n, A2A agent cards, OpenTelemetry traces, Jaeger, Grafana Tempo, LiteLLM and IBM ContextForge have had a live check against self-hosted servers, GitHub, GitLab, Bitbucket and Okta against free accounts, and Salesforce Agentforce against a developer org. Every other connector is marked Untested until it has had one.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Commits need a DCO sign-off (`git commit -s`).

## Security

To report a vulnerability, see [SECURITY.md](SECURITY.md). To check a release download, see [docs/verifying-releases.md](docs/verifying-releases.md).

## License

Apache-2.0. See [LICENSE](LICENSE), [NOTICE](NOTICE) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
