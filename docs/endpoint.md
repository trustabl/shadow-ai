# The endpoint command

`trustabl-discover endpoint` scans the machine it runs on for AI agents and prints one report on stdout. It installs nothing, runs no helper program and makes no network call, unless `--push` asks it to send the report to a Trustabl Console. It reads names and settings, never the contents of your files. The discovery run ([run.md](run.md)) scans the machine the same way, without `--person` or `--person-domain`, and puts the result in its report files.

```
trustabl-discover endpoint --machine dev-0142 --person-domain corp.test > report.json
```

Run it as an administrator (root on Linux and macOS, an elevated prompt on Windows) to read every account on the machine. Run as an ordinary user, it reads only that user's account and says how many other accounts it did not read.

### Full Disk Access on a Mac

macOS keeps the data folders of some apps from other programs. On macOS 27, the scan is refused those of Chrome, Edge and Brave, so AI extensions in these browsers are missed. An administrator is refused them too, and no question shows on the screen. The scan then names `no_full_disk_access` and exits with 5.

To let it read them, give Full Disk Access to the app that runs the scan, not to `trustabl-discover`: in System Settings, under Privacy & Security, open Full Disk Access and turn on Terminal, or whichever app you run it in. That app can then read all your files, so turn it off again when you are done. A sandbox around the scan, such as one a coding agent runs its commands in, is refused in the same way, and Full Disk Access does not help there: run the scan outside it. For a rollout, see [deploying-to-employees.md](deploying-to-employees.md#macs).

## What it reads

The signatures bundle says what to look for and where (see [signatures.md](signatures.md)). The command has one reader for each kind of place.

| Reader | What it looks at |
|---|---|
| Machine | The device name, the operating system and its version, and a hashed serial number and hardware id where the system gives them (see "Device ids"). |
| Homes | Which accounts have a home folder. On Windows the profile list in the registry; elsewhere the home folders. |
| Applications | The record each installer leaves of an app: macOS app bundles, Windows uninstall keys and MSIX packages, and dpkg, rpm, snap and Flatpak packages on Linux (see "Installed apps"). |
| Packages | Global npm packages, Python packages, pipx and uv tools, Homebrew formulae and casks, and scoop apps. A cask that links to an app listed as an application is that same app, and is not listed again. When the app is not listed, as when it is kept elsewhere, the cask is, without a version: such an app updates itself. |
| Extensions | The names of the extension folders of VS Code and VSCodium (their Insiders builds too), code-server, Cursor, Windsurf (now Devin Desktop), TRAE, Google Antigravity, Kiro, Qoder and Positron in each home, and of the server each runs on a machine somebody works on from another. An extension that the editor marked for removal, in the file `.obsolete` beside those folders, is left out. |
| Browser extensions | The names of the extension folders in each profile of a Chromium browser, and `extensions.json` in each Firefox profile (see "Browsers and JetBrains editors"). |
| JetBrains plugins | `META-INF/plugin.xml`, the file that says which plugin it is, in each plugin installed in a JetBrains editor or Android Studio. |
| Config files | Whether each product's config file exists in a home. Nothing is read from it. |
| Processes | The name and program path of each running process, and on Windows the account that runs it, which ties a program outside every home to that account. A path outside every home stays in the report only under a machine-wide program folder (such as `/usr`, `/opt` or Program Files); otherwise only the name is kept. |
| MCP configs | The MCP server lists at the locations the bundle names, in each home and in the folders an organization manages. For the Claude desktop app also each of its extensions, because an extension is an MCP server: its `manifest.json`, and the file that says whether it is turned on. One that is turned off is left out. |
| Parts | What Claude Code, Codex, Cursor, Gemini CLI and GitHub Copilot run with: settings, hooks, skills, subagents, plugins and the names of instruction files, in the user's home and in the machine's managed locations (files, macOS managed preferences, the Windows registry). See "What a coding agent runs with". |
| Owner | The git email of each home, from the files the bundle names. |

Product names and the paths of their config files come from the signatures file, not from the program. The program holds only a few fixed facts: the folders it walks for packages, editor extensions, browser profiles and editor plugins. Kernel files under `/proc` and `/sys` are read directly, because no user can change them (and `/proc/<pid>/exe` is a link by design).

## Which agents it knows

On a machine, the scan goes by the names of the agents, apps and MCP servers in the signatures bundle. One that is not listed here is not named and not counted. A [Fleet](connectors/fleet.md) server's inventory is matched with the same list.

| Kind | Names |
|---|---|
| Coding agents | Aider, Amazon Q, Amp, Auggie, Claude Code, Cline, CodeBuddy, Codex, Continue, Crush, Cursor, Cursor Agent, DeepSeek Harness, Devin CLI, Factory Droid, Gemini CLI, GitHub Copilot, Google Antigravity, Goose, Grok Build, Jcode, JetBrains Air, Junie, Kilo Code, Kimi Code, Kiro, Letta Code, Mistral Vibe, Muse Code, oh-my-pi, Open Interpreter, OpenCode, OpenHands, Pi, Qoder, Qoder CLI, Qwen Code, Roo Code, TRAE, Warp Agent CLI, Windsurf, ZCode |
| Coding agents in an editor only | Augment Code, Cody, DevoxxGenie, Firebender, Gemini Code Assist, GitLab Duo, JetBrains AI Assistant, ProxyAI, Qoder CN, Qodo, Refact, Sweep, Tabnine, Zencoder |
| Personal agents | Hermes Agent, LM Studio Bionic, NemoClaw, OpenClaw |
| Desktop apps people sign in to | ChatGPT desktop app, Claude desktop app, Claude Duet, Gemini desktop app, Grok desktop app, Manus desktop app, Muse desktop app, Perplexity desktop app, WorkBuddy |
| AI browsers | Aside, BrowserOS, ChatGPT Atlas, Comet, Dia |
| AI browser extensions | Bardeen, ChatGPT browser extension, Claude for Chrome, Do Browser, Genspark browser extension, Glean browser extension, HARPA AI, Manus Browser Operator, Merlin AI, Microsoft Browser Operator, Monica, Nanobrowser, Perplexity browser extension, Retriever AI, Sider |
| MCP servers | Brave Search MCP server, Browser MCP server, Chrome DevTools MCP server, Context7 MCP server, Fetch MCP server, Filesystem MCP server, Git MCP server, GitHub MCP server, mcp-remote bridge, Memory MCP server, Notion MCP server, Playwright MCP server, PostgreSQL MCP server, Puppeteer MCP server, Sentry MCP server, Sequential Thinking MCP server, Slack MCP server |

[This machine](connectors/endpoint.md) says which of them were found on a real machine so far.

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

## What a coding agent runs with

For five coding agents the scan also reads the files that say how the agent is set up, in each home and in the places an organization manages. Each thing it finds is one part of the agent.

| Coding agent | Settings | Hooks | Skills and subagents | Plugins | Instruction files |
|---|---|---|---|---|---|
| Claude Code | `~/.claude/settings.json`. Managed: `managed-settings.json` and the folder `managed-settings.d`, managed preferences on macOS, the registry on Windows. | In the settings. | `skills` and `agents` in `~/.claude`. | The list of installed plugins, and the folder of each. | `CLAUDE.md` and `rules` in `~/.claude`, and the managed `CLAUDE.md`. |
| Codex | `~/.codex/config.toml`. Managed: `config.toml`, `managed_config.toml` and `requirements.toml` in `/etc/codex`, managed preferences on macOS, `%ProgramData%\OpenAI\Codex\requirements.toml` on Windows. | In the settings, and in `hooks.json` beside them. | `~/.agents/skills`, `/etc/codex/skills` and `~/.codex/agents`. | Not read. | `AGENTS.md` and `AGENTS.override.md` in `~/.codex`. |
| Cursor | `permissions.json` and `sandbox.json` in `~/.cursor`. | `~/.cursor/hooks.json`. Managed: `hooks.json` in `/etc/cursor`, `/Library/Application Support/Cursor` or `%ProgramData%\Cursor`. | `~/.cursor/skills`, `~/.agents/skills` and `~/.cursor/agents`. | The ones in `~/.cursor/plugins/local`. | Not read. |
| Gemini CLI | `~/.gemini/settings.json`, and the policy files in `~/.gemini/policies`. Managed: `settings.json`, `system-defaults.json` and `policies` in `/etc/gemini-cli`, `/Library/Application Support/GeminiCli` or `%ProgramData%\gemini-cli`. | In the settings. | `~/.gemini/skills`, `~/.agents/skills` and `~/.gemini/agents`. | The extensions in `~/.gemini/extensions`. | `~/.gemini/GEMINI.md`, or the names its settings give instead. |
| GitHub Copilot: its command line tool, and VS Code | `~/.copilot/settings.json`, and VS Code's user settings, those of each profile too. Managed: `managed-settings.json`, managed preferences on macOS, the registry on Windows. | In the settings, and in `~/.copilot/hooks`. Managed: the folder `policy.d`, and the registry on Windows. | `~/.copilot/skills`, `~/.agents/skills`, `~/.copilot/agents`, and `*.agent.md` in VS Code's `prompts` folder. | The ones in `~/.copilot/installed-plugins`. For VS Code the ones on its list, `~/.vscode/agent-plugins/installed.json`, and the folders that `chat.pluginLocations` names. | `copilot-instructions.md` and `instructions` in `~/.copilot`, and `*.instructions.md` in VS Code's `prompts` folder. |

A plugin can bring skills, subagents, hooks, MCP servers and instruction files of its own. Those are listed with the plugin's name. The `layouts` in the signatures bundle hold every place, each with the vendor's page about it (see [signatures.md](signatures.md)).

How they are read:

- Names and declared settings only. An instruction file is named, never opened. Of a skill or subagent only the head is read, for its name, tools and model. The entries of an allow or deny list are counted, and what they say is not kept. A hook's command line is read in memory only, to match its program with the bundle.
- What the settings switch off is listed as off: a hook, a skill, a subagent or a plugin. The MCP servers of a plugin that is off are left out.
- The MCP servers of a plugin come from its manifest and its server file, with or without the key `mcpServers` around them. A server that comes as a package (a `.mcpb` or `.dxt` file, or a link to one) is not opened. It is counted under `skipped_label`, and so is one that the manifest takes from outside the plugin or writes in a form the scan does not read.
- `~/.agents/skills` is one folder that several agents read. A skill in it is listed for each of them that is on the machine.
- A part joins an agent only when the agent itself was found. Files an agent left behind do not make it show up as installed.

Flags on a part say what that file switches off. The score looks at all the files of the agent together, the way the agent does, so a managed setting that forbids something takes its flag away.

| Flag | What sets it |
|---|---|
| `shell_any` | Any shell command runs without asking. Claude Code: `Bash` with no limit on the allow list, or in a skill's tools. Gemini CLI: a rule or a list that allows the whole shell tool. GitHub Copilot: a skill that allows `shell` with no limit. |
| `approvals_off` | Nothing asks. Claude Code: `bypassPermissions`. Codex: `approval_policy` is `never`. Gemini CLI: a rule that allows every tool. GitHub Copilot: the mode is `allow-all`, or VS Code starts its sessions that way. |
| `sandbox_off` | Commands run with no sandbox. Codex: `sandbox_mode` is `danger-full-access`. Cursor: `sandbox.json` has the type `insecure_none`. |
| `auto_approve` | A whole kind of tool runs without asking. Cursor and Gemini CLI: every tool of every MCP server is allowed. VS Code: `chat.tools.global.autoApprove` is on. |

With no flag, an agent's privileged access says "none found". It says "not checked" instead when the scan may have missed a setting of the machine or of a home. That is always so for Cursor and GitHub Copilot, which keep some approvals where the scan does not look. For the others it is so when a settings file could not be read, for Gemini CLI also when its settings name policy files in other places, and for Claude Code also when a Windows account that uses it is not signed in and the machine has no policy: the account may have one of its own, which could then not be read.

What this does not see:

- What the app or the vendor's server keeps, and a few places the scan does not read yet. The report names each with a `parts.` code (see "What it says it could not cover").
- Whether a person trusted a hook of Codex. Codex runs a person's own hook only after that.
- A session that a person started with approvals or the sandbox off, such as with a flag on the command line, because it leaves no setting. The [log records](connectors/opentelemetry.md#who-uses-a-coding-agent) of Claude Code, Codex and Gemini CLI show it.
- What one agent takes over from another agent's folder, such as the Claude Code hooks Cursor can run. Those are listed with the agent whose folder it is.
- Whether Gemini CLI refuses an extension because of `security.allowedExtensions` or `security.blockGitExtensions`.
- Whether a plugin of VS Code is on. VS Code keeps that in its own database. The plugin is listed with what it brings, and nothing says that it is on or off.
- Which harness VS Code uses. Only its Local harness reads the `prompts` folder, and Microsoft plans to remove that one in February 2027.
- The files in a project folder, such as `.claude/` or `.cursor/`. The code scan reads repositories (see [code-scan.md](code-scan.md)).

## What counts as a control

Only what a person cannot change counts as a control: what an organization manages on the machine. What a person or a project sets is listed as a part of the agent, and is no control. When one of an agent's managed places could not be read, no control is named for it.

A managed hook counts when it runs a program the bundle knows, at an event that can stop an action, the agent waits for its answer, and no person can switch it off. That means:

- A managed hook of Codex counts only when a requirements file turns hooks on, because a person can switch them off otherwise.
- A hook of Gemini CLI never counts, because a person can switch any hook off by its name. A managed policy file does count when it refuses a whole tool in every mode, and no rule with a higher rank lets that tool run or asks first.
- A hook of GitHub Copilot never counts. The report has one record for Copilot in every editor, and a policy reaches only some of them. When the machine has a policy for Copilot, its stage says "not checked".
- A hook that runs a policy toolkit counts as that toolkit, and only in Claude Code, where the scan reads the toolkit's policy.

The managed file must be out of a person's reach too:

- On Linux and macOS, root owns the file and every folder above it, and neither the group nor others may write to them. The access lists of macOS are not read.
- On Windows, an administrator owns the file and every folder above it, and nobody else may change the file or take one of the folders over. Everybody may add files to `C:\ProgramData`, so a file there can be a person's own. The administrators are `SYSTEM`, `TrustedInstaller`, the Administrators group, the built-in Administrator, and the Domain Admins and Enterprise Admins of a domain.

A managed file that a person can change is still listed as a part of the agent, and is no control. When the scan cannot tell who may change it, the same goes, and the report names `read_denied.managed`. Gemini CLI itself takes no policy from a machine folder that others can write to, so the policies in one are listed as not in force.

### Controls on Claude Code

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

- Kept: product names and versions, the paths of the files and folders where things were found (with `~/` standing for a home), skill, subagent, plugin, marketplace, instruction file and MCP server names, the id of a browser extension and which browser it is in, the name and vendor of an editor plugin, the tools a skill or subagent lists, hook event names and the program a hook runs when the bundle knows it, permission rule counts, the settings that turn approvals or the sandbox off, and for an MCP server the launched package or the host.
- Never kept: the content of any file, the text of a skill, subagent or instruction file, what an allow or deny list holds, a hook's command line, a process's command line or environment, an MCP server's `env`, headers or arguments other than the launched package, and API keys or tokens.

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
| `skipped_cap` | A file or folder went past a limit: 16 MiB for a file, 200,000 entries, 16 folders deep, 256 MiB read per account, or 2 seconds for one file. A call that gets no answer in that time (a hung network share, say) is counted once, and the rest of that account's home is then skipped. A skill or subagent whose front matter opens but does not close in the first 64 KiB is counted here too, and its part is still reported. An editor plugin has limits of its own: 64 jars, 400 MiB for one jar, 16 MiB read from it, and 1 MiB for its `plugin.xml`. So has an rpm database (64 MiB read from it) and the registry (20,000 keys in one list, and 1 MiB for one value). A file with the settings, hooks or plugins of Codex, Cursor, Gemini CLI or GitHub Copilot may be 1 MiB, a list in one may name 100 files or folders, and a folder of their skills, subagents or instructions is searched five folders deep. The Gemini CLI policy files of one place may hold 20,000 rules. One scan keeps 1,000 parts of each agent in each home, and 20,000 of all homes. |
| `skipped_outside` | Something is kept in a folder the scan does not go to: an installed plugin outside the home it belongs to, a Gemini CLI extension that is linked from another folder, a folder of skills that GitHub Copilot's settings name, a policy file that Gemini CLI's settings name, or an instruction file named with a path. |
| `skipped_unparsed` | A file could not be understood as the format it should have. An empty settings, hooks or MCP file is not counted, because nothing is in it. An editor plugin whose `plugin.xml` could not be read or found is counted here once, and so is an rpm database that is damaged, or an SQLite one that an install is changing. What could be read before the damage is still reported. |
| `skipped_label` | A name or other field did not fit the report's rules and was left out. An MCP server that has no name, such as a hub block of Continue (`uses:`), or that is written in a form the scan does not read, is counted here too. |
| `skipped_invalid` | An observation could not be made valid and was dropped. |
| `read_denied.<class>` | The account running the scan was not allowed to read part of a class of places: `home`, `config`, `managed`, `plugins`, `apps`, `packages`, `extensions`, `browser_extensions`, `jetbrains_plugins`, `registry` or `processes`. `read_denied.stat` means that it could not even check whether a file is there. |
| `no_full_disk_access` | macOS only: one or more of the reads under `read_denied.<class>` were refused by macOS itself, as when the app that runs the scan does not have [Full Disk Access](#full-disk-access-on-a-mac). |
| `scan_deadline` | The scan reached its time limit (5 minutes) and reports what it had. |
| `other_accounts` | Accounts that were not read: other accounts when the scan was not elevated, and Windows profiles that sit on a network share. |
| `lead_without_person` | A personal-agent app was found but no person could be named, so it was left out. Pass `--person` or `--person-domain`. |
| `registry_unloaded` | Windows only: a profile whose registry hive is not loaded, as when its account is not signed in. Its uninstall keys, its WSL distributions and its own Claude Code policy were not read. |
| `snap_settings` | Linux only: an AI app installed as a snap keeps its settings in `~/snap/<name>`, which is not read. |
| `wsl.<name>` | Windows only: a WSL distribution on the machine. Nothing inside it was read (see "Installed apps"). One whose name does not fit here, and every one after the first 16, is counted as `wsl`. |
| `server_managed_policy` | Claude Code, Codex, Cursor, Gemini CLI or GitHub Copilot is on the machine, and no local managed policy was found for it. Policy that only a server holds cannot be seen from here. |
| `signatures_stale` | The detection data is old. |
| `browser_builtin_ai` | AI that is built into a browser, such as Gemini in Chrome or Copilot in Edge. Not read in this release. |
| `other_browsers` | Extensions in a browser the scan does not know (see "Browsers and JetBrains editors"). Not read in this release. |
| `other_editors` | AI extensions in an editor the scan does not know: any editor that is not in the row "Extensions" of "What it reads" and is not a JetBrains editor or Android Studio. Not read in this release. |
| `jetbrains_bundled` | Plugins that come with a JetBrains editor, in the editor's own program folder. Not read in this release. |
| `safari_extensions` | Safari extensions. Not read in this release (macOS). |
| `parts.claude-claude.ai-connectors` | The connectors of the claude.ai account a person signed in to Claude Code with. Claude Code uses them as MCP servers, and gets them from claude.ai, not from a settings file. |
| `parts.claude-session-plugins` | The plugins that Claude Code is given for one session, by the Claude desktop app or with `--plugin-dir`, and what they bring. Not read in this release. |
| `parts.codex-plugins` | The plugins of Codex. Not read in this release. |
| `parts.codex-rules` | The `.rules` files of Codex, which say what it does with a command that starts with certain words: run it, ask or refuse. Not read in this release. |
| `parts.cursor-marketplace-plugins` | The plugins of Cursor that came from a marketplace. The app keeps them. |
| `parts.cursor-run-mode` | The setting in Cursor that says what runs without asking. The app keeps it. |
| `parts.cursor-user-rules` | The rules a person wrote in Cursor's settings. The app keeps them. |
| `parts.github-copilot-editor-policies` | The device policies of VS Code itself, such as the one about approving tools. Not read in this release. |
| `parts.github-copilot-saved-approvals` | The approvals a person saved while working with GitHub Copilot. Not read in this release. |
| `parts.github-copilot-settings-in-other-editors` | The settings of GitHub Copilot in any editor but VS Code. Not read in this release. |

A `parts.` code is in every report, whether or not the agent is on the machine.

Which of these make the exit code 5: `scan_deadline`, `skipped_cap` and every `read_denied.<class>`. A link, a special file, a placeholder, a file that does not parse, another account, a WSL distribution, a snap's settings, anything "not read in this release" and what an app keeps do not.

## Who owns what

Each home belongs to an account, and each agent found in a home is tied to a person.

- With one person account on the machine, `--person` is the owner of the device and of everything on it. A person account is counted only when its home holds something the scan found (an agent, a part or an MCP server). A home with nothing found, such as a setup account, a service home or the stale profile of a former user, does not change who `--person` names, and neither do the other accounts a scan that is not elevated cannot read. If the scan ran out of time it cannot tell which homes hold something, so it counts every person home it listed.
- With several, `--person` goes only on machine-wide items. Each home's items take `account@DOMAIN` from `--person-domain`, else that home's git email, else nobody.
- The `root` home counts as machine-wide.
- A lead, such as the ChatGPT desktop app, needs a person. With none known it is left out and counted as `lead_without_person`. An agent, such as an AI browser, is reported either way. The report of a whole run counts no lead as an agent. The Sources tab of its HTML page names each such app, also one that was left out, with the MCP servers in its settings files. The overview and the terminal summary name up to three that the report does not list as agents.

The report also tells the Console how each person was learned: by the person domain (a strong claim) or from the account name and git email (a weaker one), and whether every owner file of the home was looked at.

## Device ids

So the Console can tell that two reports are about one device, every observation carries the device keys the scan knows:

- `device-name:<name>`
- `device-serial:<hash>`, the SHA-256 in hex of the serial number, trimmed and upper-cased.
- `device-uuid:<hash>`, the SHA-256 in hex of the hardware UUID, trimmed and lower-cased.

An empty value, a placeholder value on the bundle's junk list, and an all-`F` UUID give no key. The serial number and UUID themselves are never in the report.

## Known limits

- On macOS, no serial number is read, because it takes a system library this build does not load. The hardware id is read, with the system call osquery uses. So a Mac that Fleet also lists is one device in a run. A source that lists a Mac by its serial number alone gives a second one. On a real Mac the hardware id was the one that the system itself shows. A run with that Mac in Fleet too was not tried.
- On Windows, a profile whose registry hive is not loaded gives no uninstall keys and no WSL distributions. Its MSIX packages and the files in its home are still read, and `registry_unloaded` is named. A Claude Code policy of the account's own is in that hive too. Where the machine has a policy, that one wins and nothing is missed. Where it has none and the account uses Claude Code, the stage of Claude Code on that machine says "not checked".
- Inside a WSL distribution there is no serial number or hardware id, so the scan there has only the name you give it.
- On macOS, managed preferences are read at the device level only (`/Library/Managed Preferences/<domain>.plist`). The per-user folders under it name an account, so they are not read.
- A signed-in command line tool's address is not read. The owner fields in the bundle hold git only.
- Safari extensions, AI built into a browser, the plugins that come with a JetBrains editor, and what is inside a WSL distribution are not read in this release. Neither are some parts of Codex, Cursor and GitHub Copilot (see "What a coding agent runs with"), nor the parts of any other coding agent.
- MCP servers are read from the settings files of a person and of the machine, from the extensions of the Claude desktop app, and from the plugins of Claude Code, Cursor, Gemini CLI and GitHub Copilot. Almost every coding agent takes servers from other places too: a project folder, other plugins, another tool's files, or the person's account with the maker. So an agent with no server found says "not checked", never "none found". The policy with which an organization can turn off the servers and extensions of the Claude desktop app is not read either.
- An agent that runs as `node` or `python`, such as Gemini CLI from npm, is not seen while it runs, because command lines are never read. Its package record names it all the same.
- A coding agent that a script installed has no record with a package manager. It is found while it runs, or by the settings file it writes in the home. Not every one writes a file of its own: Auggie, Devin CLI and Qoder CLI share theirs with the maker's app or editor plugins, so the file does not count.
- What a browser extension or an editor plugin may do is not read, so its privileged access and reach say "not checked".
- An AI extension in any other editor, such as Visual Studio, Eclipse, Zed or Neovim, is not looked for. The report names that as `other_editors`. Nor is one in a folder that somebody chose for the editor (`--extensions-dir`).

## Moving from the V1 endpoint collector

Machines that send reports to a Trustabl Console through Trustabl's V1 endpoint collector, the one that needs osquery, can run `trustabl-discover endpoint --schema 1` instead, with no osquery. The agents and leads it reports carry the same fingerprints as the V1 collector's: `process:<id>`, with the same tool ids, names, kinds, layers and agent types. The Console keeps one agent record per fingerprint, and it counts a machine once by its name. A machine you move therefore keeps its records and does not show twice. Keep the same machine name (both commands default to the host name in lower case) and the same `--person` or `--person-domain`. With `--push`, the report goes in the version 1 form with or without `--schema 1`.

The tests in `endpoint/v1compat_test.go` check this against the V1 golden report (`schema/testdata/v1/report-endpoint.json`) and against every tool the V1 collector knows.

Two things differ:

- The reports go under the collector name `discover-endpoint`, so the Console needs a token for that name (see [push.md](push.md)).
- A running process named like an MCP server that no signature names is not reported. The V1 collector reports one by a hash of its program file (`binary:sha256:<digest>`), and this command never reads the contents of program files.
