# This machine

Source id `endpoint`, the endpoint scan. Fills: found, identity, access, control. Mode: snapshot.

**Live-tested on 2026-12-16 on Windows 11 and on Ubuntu 22.04 under WSL2, and on 2026-12-31 on macOS 27.** All three were the project's own machines, never a customer's. On any other system it is marked **Untested, use at your own risk**. Its tests also run on fixture folder trees. If you run it, please [send feedback](#feedback).

Some readers are newer. This is what was checked by 2026-12-31:

| Reader | Checked on |
|---|---|
| [The agents it knows](../endpoint.md#which-agents-it-knows) | Windows 11: Claude Code, Claude for Chrome, the Claude desktop app, Cline, Cursor, OpenClaw and OpenCode. Ubuntu 22.04: Claude Code, GitHub Copilot and NemoClaw. macOS 27: Claude Code, the Claude desktop app, Codex, Cursor, Gemini CLI and GitHub Copilot, and in Firefox Glean and Kilo Code. The names of the others are confirmed by their makers, package lists or stores, and were tried on made-up data only. |
| MCP server lists | Windows 11, with the servers of Claude Code and the extensions of the Claude desktop app in a real account. macOS 27, with the server of a Claude Code plugin and the extension of the Claude desktop app in a real account, and with settings files of Codex and Gemini CLI written for the check. For the other clients, made-up files laid out as each maker shows. |
| MSIX packages and WSL distributions | Windows 11, with the lists of a real account. |
| rpm packages | Real databases from CentOS, Fedora, SUSE and other systems, in all three forms. Not yet on a machine that uses rpm. |
| snaps | Ubuntu 22.04, with real snaps, none of them an AI app. The AI apps were made-up folders. |
| Flatpak apps | Made-up folders only. |
| Browsers | Windows 11, with the Chrome, Edge and Firefox folders of a real account. macOS 27, with the Chrome folder of a real account and a Firefox set up for the check. On Ubuntu, made-up folders only. |
| JetBrains editors | Made-up folders only. |
| What Claude Code runs with | Windows 11, Ubuntu 22.04 and macOS 27, with real accounts. |
| What Codex, Cursor, Gemini CLI and GitHub Copilot run with | Made-up folders, the VS Code settings of a real account on Windows 11, and on macOS 27 Codex and Gemini CLI, set up for the check with an MCP server and an instruction file each. |
| Who can change a managed file | Files of the system itself only, on Windows, Linux and macOS. |
| Folders that macOS keeps from a program | macOS 27, in a Terminal without Full Disk Access, as a person and as root. |

Not tried on a Mac yet: a machine with a second person account, settings that an organization manages, Full Disk Access given by a management profile, JetBrains editors, GitHub Copilot's command line tool, and a rollout through a device management tool.

It scans the machine it runs on for AI agents and prints one report. The discovery run does the same scan (see [run.md](../run.md)). It makes no network call unless you send the report with `--push`, and installs nothing. It reads names and settings, never the contents of your files. For detail, see [The endpoint command](../endpoint.md).

## What it reads

- The device name, operating system and version, and a hashed serial number and hardware id where the system gives them. The serial number and hardware id themselves are not kept.
- Installed applications: macOS app bundles, Windows uninstall keys and MSIX packages, and dpkg, rpm, snap and Flatpak packages. The records are read directly, and no package manager is run.
- Home folders: global packages, editor extensions, whether each product's config file exists, and MCP server lists. The extensions of the Claude desktop app count as MCP servers.
- What Claude Code, Codex, Cursor, Gemini CLI and GitHub Copilot run with: their settings, hooks, skills, subagents and plugins, and the names of their instruction files, in each home and in the places an organization manages (files, macOS managed preferences, the Windows registry). [The endpoint command](../endpoint.md#what-a-coding-agent-runs-with) lists every place.
- The mode in the policy file of Microsoft's Agent Governance Toolkit, when the managed settings run it in Claude Code (see [Controls on Claude Code](../endpoint.md#controls-on-claude-code)).
- Browsers: the names of the extension folders in each profile of a Chromium browser, and `extensions.json` in each Firefox profile. Only AI extensions the signatures bundle knows are reported. History, cookies, bookmarks, passwords, sign-in data and preferences are never opened.
- JetBrains editors and Android Studio: the file in each installed plugin that says which plugin it is.
- The name and program path of each running process, and on Windows the account that runs it. Command lines and environments are never kept.
- The git email of each home, for the owner, from the files the signatures bundle names.
- On Windows, in the registry: the profile list, the uninstall keys, the list of MSIX packages, and the names of the WSL distributions. The files inside a distribution are not read, and none is started.

## Set it up

No credential is needed.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| `--machine NAME` | none | no | Device name to report. Default: the host name. |
| `--person ADDRESS` | none | no | The person who owns the machine. |
| `--person-domain DOMAIN` | none | no | Mail domain. Each account `dana` becomes `dana@corp.test`. |
| `--at TIME` | none | no | Report time, RFC 3339 UTC to the second. Default: now. |
| `--interval-seconds N` | none | no | How often the report repeats. 0 leaves it out. |
| `--schema 1` or `2` | none | no | Report version. Default 2. |
| `--collector NAME` | none | no | Collector name. Default `discover-endpoint`. |
| `--push URL` | `TRUSTABL_COLLECTOR_TOKEN` | no | Send the report to a Trustabl Console. See [push.md](../push.md). |

`--osqueryi` and `--print-pack` are accepted and ignored. A newer bundle comes with `--signatures`.

## Least permissions

Read access to the files it reads. On a Mac, the app that runs it also needs [Full Disk Access](../endpoint.md#full-disk-access-on-a-mac), or macOS can keep the folders of some browsers from it. A normal run reads your own home only and counts the other accounts it did not read (`other_accounts`). A run as root (Linux, macOS) or elevated on Windows (SYSTEM or an administrator prompt) reads every account's home, and the machine-wide locations. It writes nothing. It does not need more than read access, so prefer a normal run unless you need every account.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| Network requests | 0 | The endpoint scan makes none. `--push` sends the report, see [push.md](../push.md). |
| Local programs | 0 | The scan runs no helper program. On a Mac, `--pseudonymize` runs the programs of macOS that [reach the keychain](../security-model.md#where-data-is-kept), for its key. |

The scan stops after 5 minutes and reports what it had (`scan_deadline`). Per file it allows 16 MiB and 2 seconds; per account 256 MiB read, 200,000 entries and 16 folders deep. Links are not followed.

## Audit events

It calls no vendor, so no vendor audit log records it. A run as root or SYSTEM reads every account's home. A security product on the machine may notice that. Whether yours does is not verified.

## What it cannot see

The scan names these in the report: `skipped_link`, `skipped_special_file`, `skipped_placeholder`, `skipped_cap`, `skipped_outside`, `skipped_unparsed`, `skipped_label`, `skipped_invalid`, `read_denied.<class>`, `scan_deadline`, `other_accounts`, `lead_without_person`, `registry_unloaded`, `snap_settings`, `wsl.<name>`, `server_managed_policy` and `signatures_stale`. It also says what it does not read in this release (for example Safari extensions and AI that is built into a browser), and what it does not see of a coding agent (`parts.<agent>-<what>`, for example `parts.cursor-run-mode`). Each one's meaning is in [The endpoint command](../endpoint.md). Exit code 5 means the report is printed but part of the machine was not read in full. Exit code 3 means no home could be read.

## Feedback

This scan keeps no interaction log, because it makes no network call. `trustabl-discover feedback endpoint` still writes a file with the source, version, system and status to `./trustabl-discover-feedback/endpoint-<date>.log` and prints a link to open an issue. Read the file before you share it. Nothing is uploaded.
