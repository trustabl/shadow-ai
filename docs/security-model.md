# Security model

This page is for security teams. It says what Trustabl Discover reads, what it never reads, keeps or sends, and how to check that a release file is the one this project built.

## What it is

Trustabl Discover is one program. It runs when you start it, writes or prints its report, and exits. It installs nothing, and it leaves no service, background process or scheduled task. It runs with the rights of the account that starts it. Run as an administrator, the machine scan reads every account's home. The one command that stays up is `mcp`: a coding agent starts it, and it ends with that coding agent.

## What each command reads and calls

| Command | Reads | Network |
|---|---|---|
| `endpoint` | Names and settings on this machine: apps, packages, editor extensions and plugins, browser extensions, whether config files exist, process names and paths, MCP server lists, how five coding agents are set up (Claude Code, Codex, Cursor, Gemini CLI and GitHub Copilot), and each account's git email. See [endpoint.md](endpoint.md). | None, unless `--push` is given. The scan runs no other program. On a Mac, `--pseudonymize` runs the programs of macOS that [reach the keychain](#where-data-is-kept). |
| `code` | Manifests, imports, MCP client configs, coding-agent setup files, A2A agent cards, GitHub workflow files, deploy files and CODEOWNERS in the repos you name. It runs `git` to read a repo's remote and who committed to a file, or with `--pseudonymize` to the repo, and the Analyzer when it is installed, which reads the repo's source files. See [code-scan.md](code-scan.md). | None, unless `--push` is given. `git` runs with its network protocols turned off, and the Analyzer with rule updates and telemetry off. |
| (the run) | Everything the `endpoint` and `code` rows above read, from this machine and the repos it scans, with the same limits. To find sources, it reads what the `connections` row lists, and may run the same tools. For each source it connects, only what that source's connector asks for, with the least permissions on its page in [connectors](connectors/README.md). The OpenTelemetry files at the path you set, when you set one: traces, and the log records of coding agents. See [run.md](run.md). | Read-only calls to the sources it finds, to check a credential and to read the connected ones. For `--org`, `git` clones each candidate repo over https (see [org-scan.md](org-scan.md)). The Console address you give to `--push`. The machine and code scans make none: on local repos, `git` and the Analyzer run as in the `code` row. With `--base`, `git` also reads the base commit into a temporary folder it then deletes. |
| `push` | The report file you name. | The Trustabl Console address you give. |
| `connections` | Files, installed apps, running processes, programs on PATH and environment variables, to find sources and their credentials, and the OS keychain. To find a signed-in session it may run a service's own command line tool, such as `az` or `sf`, but not when it runs as root, as SYSTEM or elevated. | A few read-only calls to each source that is set up, to see whether its credential works. What they answer is not kept. |
| `connect` | The credential you type at a hidden prompt, the variables of that source, and the OS keychain. For GitLab, it may ask `glab` which server it is set up for. | A few read-only calls to that source, to see whether the credential works. What they answer is not kept. |
| `disconnect` | The OS keychain. | None. |
| `doctor` | Its own state folder, whether it can write to that and to the report folder, the OS keychain, and on a Mac whether it may list the folders of browsers. It runs `git` and the Analyzer to ask for their versions, and has the Analyzer read an empty folder. | None. The Analyzer runs with rule updates and telemetry off. |
| `feedback` | The source's call record in the state folder. | None. It prints a link and uploads nothing. |
| `mcp` | The newest report of a run, which it finds with a note in the state folder, or the report you name with `--report`. | None, and it opens no port. What it answers goes to the coding agent that started it, which usually sends it on to the company that runs its model. See [mcp-server.md](mcp-server.md). |
| `sources`, `version` | Nothing on the machine. | None. |

The run, `version`, `doctor`, `connections`, `connect`, `endpoint` and `code` also read the signatures file given with `--signatures`, when one is given.

Connectors for services make read-only calls only, with the least permissions listed on each source's page in [connectors](connectors/README.md). The run is the command that runs them. A pass is stopped after 10 minutes, or 6 hours when it reads every repo of an organization. To try a credential, `connections` and `connect` begin the same pass and stop it after its first few calls, within 20 seconds.

## What it never reads, keeps or sends

- **File contents.** On a machine, Discover reads names and settings, never the contents of your files. In a repo, it reads manifests, configs, import lines, and the calls and policy files of a policy toolkit it knows. In the traces you point it at, in files or in a trace store, it keeps a fixed list of names and ids, and drops everything else as it reads them, such as prompts, answers and what a tool was given or gave back. Reports hold no file contents.
- **Browsing.** In a browser, Discover looks only for AI extensions it knows, by their folder names or by Firefox's list of add-ons. It never opens history, cookies, bookmarks, saved passwords, sign-in data or preferences.
- **Secrets and commands.** Reports never hold the text of a skill, subagent or instruction file, what an allow or deny list holds, a hook's command line (read in memory only, to match the program it runs), a process's command line or environment, an MCP server's environment values, headers or arguments other than the package it launches or the host it connects to, the prompt or any other value a GitHub workflow gives an agent, or API keys and tokens. When it asks GitHub for leaked AI keys, it asks GitHub to leave the key out of the answer. Credentials are removed from git remote URLs.
- **Telemetry.** Discover sends no telemetry, no crash report and no update check. The only call it makes to anything Trustabl is the push, `push` or `--push`, and only when you ask for it.
- **Credentials in files.** Discover stores a credential only in the OS keychain, never in a plain file, and never prints one. It can also take one from environment variables or from a service's own signed-in tool. The two AWS sources can also read with the role or profile the machine has: the AWS SDK then reads the AWS configuration files and asks AWS, or the address on the host that gives a role, for a short-lived credential, which is kept in memory only. In the Docker image they read with an IAM role only, and no AWS file is read. See [credentials.md](credentials.md).

## Network rules

- `push` sends only to the address you give, over https. Plain http goes only to this machine (`localhost`, `127.0.0.1` or `::1`). An address with a user name, a password, a query or a fragment is refused. Redirects are not followed. No message holds the token, a value from the report, or the text of the Console's answer. See [push.md](push.md).
- Connectors share one HTTP client. It follows no redirects, caps the size of a response, and turns a refusal into an error that holds the status and the provider's error code. The error never holds the body, the URL, or a header other than the scope a refusal names.
- The [Docker image](docker.md) adds one call. When the Analyzer's rules in it are more than 30 days old, the container gets the current ones from the project's rule releases on GitHub before a run or a `code` command.

## Reading files it does not trust

- Links are not followed at the last part of a path, nor at any part below a home. Only regular files are read: pipes, sockets and devices are skipped.
- The machine scan's reads have limits: 16 MiB for a file, 200,000 entries, 16 folders deep, 256 MiB per account, 2 seconds for one file and 5 minutes for the whole scan. What is skipped is named in the report's `not_covered` list and counted in the summary line.
- Discover never runs what it reads. In the code scan, `git` does not see the repo's own settings, nor the system or global git config. It runs in a temporary folder with settings that Discover writes, and the stored objects are all it reads from the repo. So it starts no hook or other program that a repo names, and knows no remote to connect to. On Windows, Discover does not read a repo whose git files name a path on another machine's network share, because opening it would connect to that machine. The same goes for a path Discover cannot check.
- The parsers for JSON with comments, property lists, TOML, YAML and rpm databases have fuzz tests. So have the `mcp` command's readers of messages and reports.
- The machine scan starts no program: no package manager, no PowerShell and no WSL distribution.

## Where data is kept

- **Reports** from `endpoint` and `code` go to stdout, and Discover keeps no copy. The run writes its report as files, each readable by you only (mode 0600), in a folder it makes private (mode 0700) or one that already exists, and warns when that folder is inside a git work tree. `report.html` makes no request when you open it: its content security policy allows only its own inline style and script. See [html-report.md](html-report.md). On Linux and macOS, an existing folder that other users can write to is refused. A report names people and devices, so keep it where only the people who need it can read it. [deploying-to-employees.md](deploying-to-employees.md) lists those fields. With `--pseudonymize`, a report holds stand-ins for the names of people, accounts and machines: [pseudonymize.md](pseudonymize.md) says what that protects against and what it does not.
- **State** lives in a folder only your account can read, holds no credentials, and is refused on Linux and macOS when other users can write to it. The run keeps it, and notes in it where the newest report is. It names agents, their owners and machines and what they touch, so that the next run can say what changed. `--no-compare` keeps none of that but the keys that agents are known by. `endpoint` and `code` use it only for the key of `--pseudonymize`. See [state.md](state.md).
- **Credentials** live in the macOS Keychain, the Windows Credential Manager or the Linux Secret Service, under the service name `trustabl-discover`. There is no plaintext fallback. On a Mac, Discover reaches the Keychain through Apple's `/usr/bin/security`, and runs `/bin/launchctl managername` to learn whether somebody at the screen could open a locked one. A keychain keeps a credential from the other accounts of the machine, not from programs that run as the same person: see [credentials.md](credentials.md#the-keychain).
- **The key of `--pseudonymize`** is no credential and opens nothing, but it can show who a stand-in is. It is kept in the same keychain. Where that cannot be used, as on a machine with none or over SSH on a Mac, it is in a file in the state folder that only your account can read. Discover gives it to no program it starts, except on a Mac to `/usr/bin/security`, which keeps it in the keychain.
- **Feedback files** go to `trustabl-discover-feedback/` in the folder where you run `feedback`, readable only by your account. Read one before you share it.

## Release files

Each release has an archive per platform, an SBOM for each binary, and `checksums.txt`, which lists the SHA-256 of every file. Every file in `checksums.txt` has a GitHub build attestation.

- **Identity.** Release binaries are not code signed yet, so there is no Apple Developer ID or Windows signing identity to list. Each file's attestation names the workflow that built it: `trustabl/shadow-ai/.github/workflows/release.yml`, in this repository. Check it with:

  ```sh
  gh attestation verify <file> --repo trustabl/shadow-ai \
    --signer-workflow trustabl/shadow-ai/.github/workflows/release.yml
  ```

- **Docker image.** It is built from a release's attested Linux archives and has an attestation of its own, from `trustabl/shadow-ai/.github/workflows/image.yml`. It does not run as root. See [docker.md](docker.md).
- **Hashes.** `checksums.txt` on each release lists the SHA-256 of every archive and SBOM. [verifying-releases.md](verifying-releases.md) shows how to check them on Linux, macOS and Windows.
- **Code signing.** Release binaries are checksummed and attested. When a release is code signed, its notes say so, and this page and [verifying-releases.md](verifying-releases.md) will list the signing identities.
- **Dependencies.** Each SBOM lists the Go modules built into its binary, and [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md) lists their licenses. CI and the release workflow run `govulncheck`.

## Reporting a vulnerability

See [SECURITY.md](../SECURITY.md).
