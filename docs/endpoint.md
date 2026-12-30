# The endpoint command

`trustabl-discover endpoint` scans the machine it runs on for AI agents and prints one report on stdout. It installs nothing, runs no helper program and makes no network call, unless `--push` asks it to send the report to a Trustabl Console. It reads names and settings, never the contents of your files. The discovery run ([run.md](run.md)) scans the machine the same way, without `--person` or `--person-domain`, and puts the result in its report files.

```
trustabl-discover endpoint --machine dev-0142 --person-domain corp.test > report.json
```

Run it as an administrator (root on Linux and macOS, an elevated prompt on Windows) to read every account on the machine. Run as an ordinary user, it reads only that user's account and says how many other accounts it did not read.

## What it reads

The signatures bundle says what to look for and where (see [signatures.md](signatures.md)). The command has one reader for each kind of place.

| Reader | What it looks at |
|---|---|
| Machine | The device name, the operating system and its version, and a hashed serial number and hardware id where the system gives them (see "Device ids"). |
| Homes | Which accounts have a home folder. On Windows the profile list in the registry; elsewhere the home folders. |
| Applications | The record each installer leaves of an app: macOS app bundles, Windows uninstall keys and MSIX packages, and dpkg, rpm, snap and Flatpak packages on Linux (see "Installed apps"). |
| Packages | Global npm packages, Python packages, pipx and uv tools, Homebrew formulae and casks, and scoop apps. |
| Extensions | Editor extension folders in each home. |
| Browser extensions | The names of the extension folders in each profile of a Chromium browser, and `extensions.json` in each Firefox profile (see "Browsers and JetBrains editors"). |
| JetBrains plugins | `META-INF/plugin.xml`, the file that says which plugin it is, in each plugin installed in a JetBrains editor or Android Studio. |
| Config files | Whether each product's config file exists in a home. Nothing is read from it. |
| Processes | The name and program path of each running process, and on Windows the account that runs it, which ties a program outside every home to that account. A path outside every home stays in the report only under a machine-wide program folder (such as `/usr`, `/opt` or Program Files); otherwise only the name is kept. |
| MCP configs | The MCP server lists at the locations the bundle names. |
| Parts | Claude Code settings, hooks, skills, subagents and plugins, and Codex settings, in the user's home and in the machine's managed locations (files, macOS managed preferences, the Windows registry). |
| Owner | The git email of each home, from the files the bundle names. |

Product names and the paths of their config files come from the signatures file, not from the program. The program holds only a few fixed facts: the folders it walks for packages, editor extensions, browser profiles and editor plugins. Kernel files under `/proc` and `/sys` are read directly, because no user can change them (and `/proc/<pid>/exe` is a link by design).

## Installed apps

The scan goes by what an installer leaves behind. It starts no package manager. An app the bundle does not know is not named and not counted.

| System | What is read | What it says |
|---|---|---|
| macOS | `Info.plist` in each app bundle. | The app, its version, and the account when it is in a home. |
| Windows | The uninstall keys in the registry, machine-wide and for each loaded profile. | The app, its version, and the account when it is that account's own. |
| Windows, MSIX packages (how the Microsoft Store installs) | The list of packages Windows keeps for each account in the registry. A package's full name holds its name, its version and an id of its publisher, so no manifest is opened. The folder the list names must still exist. | The app, its version and the account. |
| Linux, dpkg | `/var/lib/dpkg/status`. | The package and its version. |
| Linux, rpm | rpm's own database, in `/usr/lib/sysimage/rpm` or `/var/lib/rpm`, in all three of its forms (SQLite, ndb and Berkeley DB). Only the names and versions of packages the bundle knows are taken from it. | The package and its version. |
| Linux, snap | The folders in `/snap` or `/var/lib/snapd/snap`, and two lines of each AI app's `snap.yaml`: its version and its confinement. | The snap and its version, when it is turned on. |
| Linux, Flatpak | The folders in `/var/lib/flatpak/app` and `~/.local/share/flatpak/app`. | The app, and the account when it is that account's own. Flatpak keeps no version there. |

What this does not see:

- An MSIX package that is on the machine but that no account the scan read has. For an account that is not signed in, Windows keeps a second list, which can be shorter. `registry_unloaded` is then in the report.
- The settings of a snap. A snap keeps them in a folder of its own, `~/snap/<name>`, so its parts and MCP servers are not read. The report names that as `snap_settings`. A snap with classic confinement uses the usual places, and those are read.
- A Flatpak app that is installed in any other folder.
- What an rpm install that runs during the scan is changing. With the SQLite form of the database it is counted as `skipped_unparsed`. The other two forms do not show that an install is running.

A WSL distribution is a Linux system of its own on a Windows machine. Most keep their files in a disk image that only a running distribution can open, and the scan never starts one. So it reads nothing inside, and names each distribution of a signed-in account in the report as `wsl.<name>`. To see what is in one, run the scan inside it, with a `--machine` name of its own, because a distribution takes the name of the Windows machine.

## Browsers and JetBrains editors

An AI browser, an AI browser extension and an AI plugin in an editor act for the person who uses them. The scan reports each one it knows, with its version and the browser or editor it is in, for the account whose home it is in. The signatures bundle says which ones it knows (see [signatures.md](signatures.md)). An extension or plugin the bundle does not know is not named and not counted.

| Kind | What is read | What it says |
|---|---|---|
| AI browsers, such as Comet or BrowserOS | The app and package records, as for any other app. | It is installed. |
| Extensions in a Chromium browser | Folder names only: `<profile>/Extensions/<id>/<version>_<n>`. No file is opened. | It is installed. Whether it is turned on is in the browser's preferences, which are not opened. |
| Add-ons in Firefox | One file in each profile, `extensions.json`. Only the id, type, version and on or off state of each add-on are taken from it. | It is installed and turned on. An add-on that is turned off is left out. |
| Plugins in JetBrains editors and Android Studio | One entry in the plugin's jars, `META-INF/plugin.xml`. Only the id, name, version and vendor are taken from it. | It is installed. The editor's list of plugins that are turned off is not read. |

The Chromium browsers are Chrome, Edge, Brave, Chromium, Vivaldi, Opera and Yandex on every system, with the test builds of Chrome, Edge and Brave (beta, dev, canary or nightly) and Chrome for Testing. Also Opera GX and Comet on Windows and macOS, BrowserOS on macOS and Linux, and Arc, Dia and Opera Air on macOS. On Linux, the snaps of Chromium and Firefox are read too, and the Flatpak builds of Chrome, Edge, Brave, Chromium, Vivaldi, Opera and Firefox.

Never opened: history, cookies, bookmarks, saved passwords and sign-in data, the files `Preferences`, `Secure Preferences` and `Local State`, and what an extension holds or stores. The name of a profile and the account signed in to it are not read.

What this does not see:

- An extension loaded from a folder of its own (developer mode), and a browser started with a data folder of its own.
- An extension in any other browser or build of one, named `other_browsers` in the report. On Windows that includes Arc, Dia, Opera Air and BrowserOS, because where they keep their profiles there is not confirmed.
- Safari extensions, AI that is built into a browser, and the plugins that come with a JetBrains editor. The report names each of these too.
- A plugin in a folder set with `idea.plugins.path`, and one in an editor from before 2020, which keeps its plugins in another place.

An editor keeps one folder per version. A plugin in the folder of an older version still counts as installed, for as long as that folder is there.

## Controls on Claude Code

Only what a person cannot change counts as a control: the machine's managed settings. What a person or a project sets is listed as a part of the agent, and is no control. When one of the managed places could not be read, no control is named.

| In the managed settings | Control | Strength |
|---|---|---|
| A hook on an event that can stop a call, which runs a program the bundle knows | `hooks` | 2, or 3 for Trustabl's own |
| A deny rule for a whole tool | `vendor-policy` | 2 |
| A hook that runs Microsoft's [Agent Governance Toolkit](https://github.com/microsoft/agent-governance-toolkit) (AGT), or AGT's plugin turned on with `enabledPlugins` and installed | `agt` | 2 when its policy is enforced, 1 when it only logs |

AGT's policy file says which of the two it is. With `"mode": "advisory"` it only logs, and with anything else it enforces. The scan reads the file that `AGT_CLAUDE_POLICY_PATH` names in the managed settings, else in the person's settings, else `~/.claude/agt/policy.json`. Where there is no such file, AGT uses its own policy, which enforces. A policy file that is there and cannot be read counts as only logging. So does a path the scan does not open: one that is not a full path on this machine, and one in a person's settings that is not in that person's home. Only the mode is taken from the file, and only that one variable from the settings' `env`.

One record stands for Claude Code in every home of the machine, so the home where AGT does least decides. While one home that uses Claude Code does not have the plugin yet, AGT is not named as a control.

What the scan cannot rule out or does not see:

- A person can change a policy file in their own home, and the copy of the plugin that Claude Code keeps there. The report says what the files said at the time of the scan.
- `AGT_CLAUDE_POLICY_PATH` set in a shell or in a project's settings, and a plugin loaded for one session with `--plugin-dir`.
- AGT in other coding agents, such as Codex or GitHub Copilot CLI.

## What it prints, and what it never keeps

The report is schema version 2 (see [report-schema.md](report-schema.md)): the device, each agent or lead found, each part, and each control, with the evidence for each. One report line holds only names and declared settings:

- Kept: product names and versions, the paths of the files and folders where things were found (with `~/` standing for a home), skill, subagent, plugin, marketplace and MCP server names, the id of a browser extension and which browser it is in, the name and vendor of an editor plugin, the tools a skill or subagent lists, hook event names and the program a hook runs when the bundle knows it, permission rule counts, the Claude Code and Codex flags that turn approvals or the sandbox off, and for an MCP server the launched package or the host.
- Never kept: the content of any file, the text of a skill or subagent, a hook's command line, a process's command line or environment, an MCP server's `env`, headers or arguments other than the launched package, and API keys or tokens.

A name that is not a plain label (for example one with a line break, `<`, or an emoji) is dropped and counted as `skipped_label`.

## Flags

| Flag | Meaning |
|---|---|
| `--machine NAME` | The device name to report. Default: the machine's host name, lower-cased. |
| `--person ADDRESS` | The person who owns the machine (see "Who owns what"). Optional. A note on stderr then says that staff may need to be told (see [deploying-to-employees.md](deploying-to-employees.md)). |
| `--person-domain DOMAIN` | A mail domain. Each account `dana` is then `dana@DOMAIN`. Optional. A note on stderr then says that staff may need to be told, as with `--person`. |
| `--at TIME` | The report time, RFC 3339 UTC to the second, such as `2026-12-15T09:30:00Z`. Default: now. |
| `--interval-seconds N` | How often the report repeats. 0 (the default) leaves it out. |
| `--schema 1` or `2` | The report version. Default 2. Version 1 holds agents and leads only; the rest is left out and the count is on stderr. |
| `--collector NAME` | The collector name in the report, and the one a push goes under. Default `discover-endpoint`. |
| `--pseudonymize` | Put a stand-in in place of the name of each person, account and machine. The two hashed device ids are then made with a key. The report has a `run` block, which says so. See [pseudonymize.md](pseudonymize.md). |
| `--push URL` | Send the report to the Trustabl Console at `URL`, with the collector token in `TRUSTABL_COLLECTOR_TOKEN` (see [push.md](push.md)). The result goes to stderr, before the summary. |
| `--signatures FILE` | A newer signatures bundle (all commands take this). |
| `--osqueryi PATH`, `--print-pack` | Accepted and ignored in this release, with a note on stderr: this build runs no helper programs. |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The machine was read in full and the report is on stdout. |
| 2 | Bad usage: a flag value that is refused (the message names the flag), or a host name that is not a valid device name (pass `--machine`). Nothing is on stdout. |
| 3 | No home on the machine could be read. Nothing is on stdout. |
| 5 | The report is on stdout, but part of the machine was not read in full: the scan ran out of time, a read was denied, or a size, entry or depth limit was reached. |
| 6 | The report is on stdout, but `--push` could not send it (see [push.md](push.md)). |

Codes are checked in the order 2, 3, 5, 6. The last line on stderr is always a summary, for example `endpoint: 18 observations, 2 homes read; not covered: ...`.

## What it says it could not cover

These codes are in the report's `not_covered` list and in the stderr summary. Counts go only to the summary.

| Code | Meaning |
|---|---|
| `skipped_link` | A link was not followed. Links are skipped at the last part of every path, and at every part below a home. The home folder itself may be a link, and so may the folder that holds the homes (`/home` or `/Users`): that one is followed, and each home path is taken from where it ends. |
| `skipped_special_file` | A pipe, socket or device was not read. |
| `skipped_placeholder` | A file that is only a cloud placeholder (not on disk) was not read. |
| `skipped_cap` | A file or folder went past a limit: 16 MiB for a file, 200,000 entries, 16 folders deep, 256 MiB read per account, or 2 seconds for one file. A call that gets no answer in that time (a hung network share, say) is counted once, and the rest of that account's home is then skipped. A skill or subagent whose front matter opens but does not close in the first 64 KiB is counted here too, and its part is still reported. An editor plugin has limits of its own: 64 jars, 400 MiB for one jar, 16 MiB read from it, and 1 MiB for its `plugin.xml`. So has an rpm database (64 MiB read from it) and the registry (20,000 keys in one list, and 1 MiB for one value). |
| `skipped_outside` | An installed plugin listed a folder outside the home it belongs to, so it was not read. |
| `skipped_unparsed` | A file could not be understood as the format it should have. An editor plugin whose `plugin.xml` could not be read or found is counted here once, and so is an rpm database that is damaged, or an SQLite one that an install is changing. What could be read before the damage is still reported. |
| `skipped_label` | A name or other field did not fit the report's rules and was left out. |
| `skipped_invalid` | An observation could not be made valid and was dropped. |
| `read_denied.<class>` | The account running the scan was not allowed to read part of a class of places: `home`, `config`, `managed`, `plugins`, `apps`, `packages`, `extensions`, `browser_extensions`, `jetbrains_plugins`, `registry` or `processes`. |
| `scan_deadline` | The scan reached its time limit (5 minutes) and reports what it had. |
| `other_accounts` | Accounts that were not read: other accounts when the scan was not elevated, and Windows profiles that sit on a network share. |
| `lead_without_person` | A personal-agent app was found but no person could be named, so it was left out. Pass `--person` or `--person-domain`. |
| `registry_unloaded` | Windows only: a profile whose registry hive is not loaded, as when its account is not signed in. Its uninstall keys and WSL distributions were not read. |
| `snap_settings` | Linux only: an AI app installed as a snap keeps its settings in `~/snap/<name>`, which is not read. |
| `wsl.<name>` | Windows only: a WSL distribution on the machine. Nothing inside it was read (see "Installed apps"). One whose name does not fit here, and every one after the first 16, is counted as `wsl`. |
| `server_managed_policy` | Claude Code is on the machine but no local managed policy was found. Policy that only a server holds cannot be seen from here. |
| `signatures_stale` | The detection data is old. |
| `browser_builtin_ai` | AI that is built into a browser, such as Gemini in Chrome or Copilot in Edge. Not read in this release. |
| `other_browsers` | Extensions in a browser the scan does not know (see "Browsers and JetBrains editors"). Not read in this release. |
| `jetbrains_bundled` | Plugins that come with a JetBrains editor, in the editor's own program folder. Not read in this release. |
| `safari_extensions` | Safari extensions. Not read in this release (macOS). |
| `parts.gemini-cli`, `parts.vscode`, `parts.cursor`, `parts.codex-hooks` | Not read in this release. |

Which of these make the exit code 5: `scan_deadline`, `skipped_cap` and every `read_denied.<class>`. A link, a special file, a placeholder, a file that does not parse, another account, a WSL distribution, a snap's settings, and anything "not read in this release" do not.

## Who owns what

Each home belongs to an account, and each agent found in a home is tied to a person.

- With one person account on the machine, `--person` is the owner of the device and of everything on it. A person account is counted only when its home holds something the scan found (an agent, a part or an MCP server). A home with nothing found, such as a setup account, a service home or the stale profile of a former user, does not change who `--person` names, and neither do the other accounts a scan that is not elevated cannot read. If the scan ran out of time it cannot tell which homes hold something, so it counts every person home it listed.
- With several, `--person` goes only on machine-wide items. Each home's items take `account@DOMAIN` from `--person-domain`, else that home's git email, else nobody.
- The `root` home counts as machine-wide.
- A lead, such as the ChatGPT desktop app, needs a person. With none known it is left out and counted as `lead_without_person`. An agent, such as an AI browser, is reported either way.

The report also tells the Console how each person was learned: by the person domain (a strong claim) or from the account name and git email (a weaker one), and whether every owner file of the home was looked at.

## Device ids

So the Console can tell that two reports are about one device, every observation carries the device keys the scan knows:

- `device-name:<name>`
- `device-serial:<hash>`, the SHA-256 in hex of the serial number, trimmed and upper-cased.
- `device-uuid:<hash>`, the SHA-256 in hex of the hardware UUID, trimmed and lower-cased.

An empty value, a placeholder value on the bundle's junk list, and an all-`F` UUID give no key. The serial number and UUID themselves are never in the report.

## Known limits

- On macOS, a process row carries a name only (no program path), and no serial number is read, because it takes a system library this build does not load. The hardware id is read, with the system call osquery uses. So a Mac that Fleet also lists is one device in a run. A source that lists a Mac by its serial number alone gives a second one. This has not been checked on a real Mac yet.
- On Windows, a profile whose registry hive is not loaded gives no uninstall keys and no WSL distributions. Its MSIX packages and the files in its home are still read, and `registry_unloaded` is named.
- Inside a WSL distribution there is no serial number or hardware id, so the scan there has only the name you give it.
- On macOS, managed preferences are read at the device level only (`/Library/Managed Preferences/<domain>.plist`). The per-user folders under it name an account, so they are not read.
- A signed-in command line tool's address is not read. The owner fields in the bundle hold git only.
- Parts for Gemini CLI, VS Code and Cursor, and Codex hooks, Safari extensions, AI built into a browser, the plugins that come with a JetBrains editor, and what is inside a WSL distribution are not read in this release.
- What a browser extension or an editor plugin may do is not read, so its privileged access and reach say "not checked".

## Moving from the V1 endpoint collector

Machines that send reports to a Trustabl Console through Trustabl's V1 endpoint collector, the one that needs osquery, can run `trustabl-discover endpoint --schema 1` instead, with no osquery. The agents and leads it reports carry the same fingerprints as the V1 collector's: `process:<id>`, with the same tool ids, names, kinds, layers and agent types. The Console keeps one agent record per fingerprint, and it counts a machine once by its name. A machine you move therefore keeps its records and does not show twice. Keep the same machine name (both commands default to the host name in lower case) and the same `--person` or `--person-domain`. With `--push`, the report goes in the version 1 form with or without `--schema 1`.

The tests in `endpoint/v1compat_test.go` check this against the V1 golden report (`schema/testdata/v1/report-endpoint.json`) and against every tool the V1 collector knows.

Two things differ:

- The reports go under the collector name `discover-endpoint`, so the Console needs a token for that name (see [push.md](push.md)).
- A running process named like an MCP server that no signature names is not reported. The V1 collector reports one by a hash of its program file (`binary:sha256:<digest>`), and this command never reads the contents of program files.
