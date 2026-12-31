# Signatures bundle

This page is for people who read, check or extend the detection data of Trustabl Discover.

## What the bundle is

One data file, `signatures/signatures.json`, holds everything the tool recognizes: coding agents and other products, the agents people sign in to, agent frameworks and MCP SDKs, where MCP servers are configured, AI provider hosts, the GitHub actions that start an agent, the kinds of AI provider keys GitHub can find, programs and toolkits that enforce policy, and the settings that decide when two observations are one. It is built into the binary. No detection list lives in Go code.

The tool never checks for updates and makes no network call to read the bundle. To use newer data without a new binary, pass `--signatures FILE` (see below).

## The format (format 1)

The file is JSON. A key that is not in the format is refused, and so is a key that appears twice in one object. A list may be left out, and is then empty, unless it is marked required. Format 1 stays open until the first release; after that, a new field means format 2, and a binary refuses a format it does not read (it exits with code 2 and tells you to update).

Terms used below:

- A **label** is 1 to 128 printable ASCII characters without `<`.
- **Sources** is 1 to 12 distinct `https` URLs with a host, each at most 512 characters. It is required on every entry that has it.
- A **pattern** is a Go (RE2) regular expression, 1 to 512 characters, always matched case-insensitively and compiled once at load. It may have at most one capture group, may not set its own flags, and may not name a group (`(?:` is the only `(?` allowed).
- A **path template** is 1 to 256 printable ASCII characters with forward slashes, no `//`, no trailing `/`, no `.` or `..` segment, and `*` inside a segment (never `**`). Its root follows its scope: `user` starts with `~/`; `project` and `local` are relative; `managed` starts with `/`, `%ProgramFiles%/` or `%ProgramData%/`.

### Top level

| Field | Rule |
|---|---|
| `format` | integer, must be 1 |
| `version` | the bundle's date, `YYYY-MM-DD`, a real date |
| `products` | required, at least one |
| `personal_agents`, `frameworks`, `mcp_configs`, `ai_hosts`, `workflow_actions`, `secret_types`, `enforcement_programs`, `policy_toolkits`, `owner_fields` | optional lists |
| `correlation` | required |

### Products

| Field | Rule |
|---|---|
| `id` | lowercase letters, digits, `.`, `_`, `-`, up to 64 characters, accepted in a `process:<id>` fingerprint, unique |
| `name` | label, required |
| `vendor`, `publisher` | label, optional |
| `kind` | `agent` or `lead` |
| `layer` | 1 to 4 |
| `agent_type` | an agent type the report schema knows |
| `confidence` | 1 to 100 |
| `capabilities` | from `shell`, `file_write`, `network`, `browser`, `mcp_client`, `computer_use`; no repeats |
| `enforcement` | from `hooks`, `mcp_gateway`, `agt`, `identity`; no repeats |
| `npm`, `python`, `brew`, `packages`, `snap`, `flatpak`, `extensions`, `mac_apps`, `msix`, `jetbrains`, `browser` | exact names, 1 to 214 printable ASCII; unique across products within the same field, compared in lowercase (`python` compared after PEP 503 normalization) |
| `process` | executable names, lowercase, no `.exe`; two products may list the same name |
| `win_apps` | list of `name` (pattern) and `publisher` (lowercase prefix, may be empty) |
| `configs` | path endings that start with `/`, unique across products |
| `paths` | patterns |
| `no_product_version` | true when the binary's own version must not be read |
| `reader` | which reader takes the parts on a machine: `claude`, `codex`, `copilot`, `cursor` or `gemini`; required when a layout has the scope `user` or `managed`, refused otherwise |
| `layouts` | where the parts of a coding agent live (below) |
| `blocking_hook_events` | names of hook events that can block an action |
| `sources`, `note` | sources (required), a note of up to 512 characters |

A product needs at least one of `npm`, `python`, `brew`, `packages`, `snap`, `flatpak`, `extensions`, `mac_apps`, `msix`, `jetbrains`, `browser`, `process`, `win_apps`, `configs`, `paths`.

`packages` holds the names of deb and rpm packages, `snap` those of snaps, and `flatpak` the ids of Flatpak apps. `msix` holds package family names, `Name_PublisherId`. Windows makes the publisher id, 13 characters, from the name on the publisher's certificate, so a package by anyone else has another one.

A layout has `part` (`settings`, `hooks`, `policy`, `skill`, `subagent`, `plugins`, `marketplaces`, `instructions`), `scope` (`user`, `project`, `local`, `managed`), `managed_source` (`file`, `mdm`, `user_policy`; required for `managed`, refused otherwise), `os` (any of `darwin`, `linux`, `windows`; empty means all), `kind`, `format` and `sources`. Kind `file` or `folder` takes a `path`. Kind `plist` takes a reverse-DNS `domain` and `os` of `["darwin"]`. Kind `registry` takes a `key` (an `HKLM` or `HKCU` path) and a `value`, and `os` of `["windows"]`. A key that ends in `\*` means each key below it, and the value `*` means that each setting is a value of its own.

In the `path` of a `file` with the scope `user` or `managed`, one segment may be `**`: any number of folders, or none. At least two folders come before it. `defaults` is true for managed settings a person's own settings win over. `shared` is true for a folder of skills that several agents read; it is read for an agent only when the agent was found on the machine.

### The other lists

- `personal_agents`: `id`, `name`, `vendor`, `lead_signatures` (product ids, each used by one personal agent only), `client_ids` (provider to a list of ids, unique per provider; for `github`, the App ID of a GitHub App), `names` (unique after lowercasing and collapsing spaces), `words`, `enforcement`, `sources`, `note`.
- `frameworks`: `id`, `name`, `vendor`, `kind` (`agent_framework` or `mcp_sdk`), `packages` (by `npm`, `pypi`, `go`, `maven`, `nuget`; unique per ecosystem; npm, maven and nuget names compared in lowercase, pypi names after PEP 503, Go module paths as written; a maven name holds exactly one `:`), `imports` (patterns by `python`, `javascript`, `go`, `java`, `csharp`), `enforcement`, `sources`, `note`. At least one package or import. A source line takes the first framework in bundle order whose pattern matches it, so a framework built on another (LangGraph on LangChain) is listed before it.
- `mcp_configs`: `client` (a product id), `scope` (`user`, `project`, `managed`), `os`, `path` (path template), `format` (`json`, `jsonc`, `json5`, `toml`, `yaml`, `mcpb`), `key` (a dotted path of up to 8 names, where `*` stands for any one key), `types` (up to 8), `sources`. Under the key, the servers are listed by name, or in a list where each one has a `name`. Some clients keep other things in the same list: with `types`, an entry is a server only when its `type` is one of these. A client that takes two layouts in one file has two entries, one after the other. The format `mcpb` is the `manifest.json` of an installed desktop extension (a `.mcpb` or `.dxt` package), in a folder of its own, for the scope `user` only. An extension is one server, under the `key` `server`, and has its `display_name`, or its `name` when that one does not fit. It counts only when the app has it turned on, which it keeps in `<folder of the extension>.json` of a folder beside theirs that ends in ` Settings`.
- `ai_hosts`: `host` (lowercase; at most one `*`, inside one label, never in the last two labels; unique), `provider`, `sources`.
- `workflow_actions`: `id` (not the id of a framework), `name`, `vendor`, `actions` (the actions that start the agent, as `owner/repo` or `owner/repo/path` without a version; unique across entries, compared in lowercase), `job` (the id of the one job in which the action starts the agent, for a generated workflow that uses it in other jobs too), `enforcement`, `sources`, `note`. List an action only when it runs an agent, not when it only asks a model for text.
- `secret_types`: `type` (the name GitHub's secret scanning has for a kind of key, unique), `provider`, `sources`. List a kind only when its keys are for an AI provider.
- `enforcement_programs`: `id`, `name`, `vendor`, `trustabl` (true for the project's own policy program), `programs` (program names), `scripts` (for a program that `node` runs, the ends of its scripts' paths, such as `folder/hook.mjs`), `agents` (product ids), `sources`. An entry has 1 to 8 programs and scripts together, each unique across all entries.
- `policy_toolkits`: toolkits that hold an agent to a policy from the inside (below).
- `correlation`: `junk_values` (placeholder values that never identify a machine) and `key_cap` (1 to 1000). It has no sources because it holds settings.
- `owner_fields`: `id`, `files` (1 to 4 path templates under `~/`), `format` (`gitconfig`), `key`, `sources`.
- `log_records`: how the log records that a client sends over OpenTelemetry are told from those of other programs. `client` (a product id, listed once), `reader` (`claude`, `codex` or `gemini`), `sources`, and `scope` (how the name of its logger begins), `event` (how the names of its events begin) or both, when one is enough to know it by. No two clients' may begin the same way. The name of the service is no sign, because anyone can change it.
- `tracers`: how the spans that a client sends over OpenTelemetry are told from those of other programs. `client` (a product id), `scope` (the name of its tracer; unique), `services` (the names it gives its service, at least one), `sources`. Both are compared as a whole, and a span needs both. An agent that a company builds with the client's SDK has the same tracer, so a service with any other name is taken for the company's own. The log records of the client are told from those of such an agent by the same `services`.

### Policy toolkits

A policy toolkit is a package that a team calls in an agent's code, or adds to a coding agent, to hold the agent to a policy. That an agent could be held by one is the `enforcement` list of its framework. That it is held by one is what this list finds. The package alone never counts, so its packages and imports stay in `frameworks`.

| Field | Rule |
|---|---|
| `mechanism` | the control it is in a report: `agt`; unique |
| `framework` | the id of its entry in `frameworks`, whose packages and imports show that a project has it |
| `calls` | lines of code that call it (below) |
| `policies` | its policy files (below) |
| `clients` | how it runs in a coding agent (below) |

It needs at least one call, policy or client.

- A call has `language` (one the framework entry has imports for), `effect`, `pattern` (compared with one line of a file that imports the toolkit, without its comments and the text in its strings, which only a `logs` pattern sees) and `sources`. The `effect` is `blocks` for a call that stops what the policy denies, `decides` for one that only returns the answer, and `logs` for a mode that stops nothing.
- A policy has `key` (the top-level key that marks the file), `values` (what the key holds; empty means anything) and `sources`. To judge what the policy does it also has `rules_key` (the list of rules), `default_key` (what happens when no rule matches; a policy without it denies), `action_keys` (where a rule keeps its action; the first one a rule has counts, and a rule with none denies), `passes` (the actions that let a call through), `limit_key` (a rule's rate limit), `enabled_key` (false turns a rule off) and `extends_key` (other policies it adds to).
- A client has `client` (a product id, once per toolkit), `program` (the id of the enforcement program its hooks run), `plugin` (as `plugin@marketplace`), `policy` (the policy file, a path template under `~/`), `policy_env` (the variable that names another one), `mode_key` and `log_modes` (the policy file's mode, and the modes that stop nothing) and `sources`. It needs a `program` or a `plugin`.

What counts as a control is in [code-scan.md](code-scan.md#controls-in-the-code) for an agent in code, and in [endpoint.md](endpoint.md#controls-on-claude-code) for a coding agent on a machine.

## How a row is matched and its version read

An observed row (a package, an app, a process, a file path) is matched against the products in bundle order. Exact names are compared in lowercase. A process name is the executable's file name in lowercase without `.exe`, and a name that two products list never matches by name alone. Paths are matched after they are normalized (forward slashes, each home written as `~/`). The first matching product wins for paths, config files and Windows apps.

Homebrew writes a release channel or a version after an `@`. A Homebrew name that is not listed is compared once more without it, so `claude-code@latest` is `claude-code`. A versioned formula such as `postgresql@14` matches nothing, because the part before the `@` is not listed either. A name listed in full always wins.

The version is the row's own version where its source has one. For a file found by path it is the pattern's capture group, then the binary's Windows product version unless `no_product_version` is set. Otherwise the version is left out, never guessed.

## Which packages go in

A package name goes in when it is confirmed in the maker's own docs or package repository, or on the store's page.

Someone other than the maker may publish the package, as with many Homebrew formulae and most snaps. It goes in when it holds the maker's own program, and the product's `note` says who does not make it. A package that only puts a window around the maker's web page stays out.

## Which apps go in

An app or a command line tool goes in when its maker says that it is an agent, or that it acts on the machine or in the person's apps. Its name is confirmed as for a package. It stays out when it is:

- a program for something else that has an agent as one of its features, such as a terminal
- a program that starts or watches other makers' agents, since the scan finds those by their own names
- a program that runs models, or that only chats

An app that people sign in to is a `lead`, and needs its entry in `personal_agents`. A coding agent is an `agent`, signed in to or not.

One agent is one product: its app, its command line tool and its editor plugin are in the same entry. A command line tool has an entry of its own when the plugin keeps its MCP servers somewhere else, so that each is listed with its own servers.

A process name that other programs have too stays out, or is listed by both products so that the name alone matches neither. Such a program is found by its install path, its package or the settings file it writes.

The same goes for a settings file that two products read. When the command line tool has an entry of its own, a file it shares with the maker's app or editor plugin stays out of `configs`: someone who only has the plugin would be reported as having the tool.

## Which extensions and plugins go in

Stores list thousands of browser extensions and editor plugins with AI in the name, and most only work on the text they are given. One goes in when its maker says it does at least one of these:

- It acts: it clicks, types or opens pages, runs commands, or changes files.
- It hands the signed-in browser or the editor to another agent.
- It answers from the company's own apps, files or code.

One that only writes, translates, sums up or explains what it is given stays out. So does the general extension of a service that has an agent as one of its features: that it is installed does not say that anyone uses the agent.

Its id is confirmed on the store's own page or in the maker's docs, and that page is its source. An id that cannot be confirmed stays out.

- `browser` holds the id in the Chrome Web Store or the Microsoft Edge store, or a Firefox add-on's id as Firefox writes it. Some of those are a GUID in braces, and the braces stay.
- `jetbrains` holds the plugin's id in the JetBrains Marketplace and the name it is listed under. The machine scan goes by the id, and by the name only when the plugin gives no id. Fleet gives only the name.

An AI browser is a `personal_agent` whose only capability is `browser`, and so is an extension that works for the person. An extension that hands the browser to another agent is an `mcp_server`. The run never proposes to isolate an AI browser or an agent found only as an extension (see [run.md](run.md)).

## Check and use a newer bundle

A newer bundle is published with the release, with a `checksums.txt` list in the same folder as the file. Download both into one folder, then run:

```sh
trustabl-discover version --signatures ./signatures.json
```

The tool checks the file against `checksums.txt` before it reads it. You can check it yourself first, as for any release file (see [Verifying releases](verifying-releases.md)):

```sh
sha256sum --check --ignore-missing checksums.txt
```

On macOS:

```sh
shasum -a 256 signatures.json
grep signatures.json checksums.txt
```

On Windows (PowerShell):

```powershell
Get-FileHash .\signatures.json -Algorithm SHA256
Select-String signatures.json checksums.txt
```

The checksum proves the file is the one that was published. It is not a signature.

The tool exits with code 2 when the file is unreadable, larger than 4 MiB, has no `checksums.txt` beside it, has no line for its name in that list, does not match its checksum, is refused by the parser (the message names the field), or is a format this build does not read.

A file that is not newer than the built-in bundle is not an error. A recipe that pins last month's bundle keeps working after the binary is upgraded: the run goes on with the built-in bundle and prints a note on stderr.

## Freshness

The `version` is the bundle's date. `trustabl-discover version` prints it with its age, for example `signatures: 2026-12-30 (3 days old)`. When the data is more than 120 days old the tool warns on stderr that the detection data is stale, and a report records the gap as `signatures_stale`. Update the binary, or pass a newer bundle.

## Add an entry

1. Find a public `https` source for every fact and put it in `sources`.
2. Add the entry to `signatures/signatures.json`, keeping the two-space indent and the field order of the tables above.
3. Add a fixture to `signatures/testdata/rows.json`: a row as a reader sees it on a real machine (normalized path, real version) for a product, a grant for a personal agent, also for a GitHub App, a package name or import line for a framework, a host, a step's `uses` value for a workflow action, a hook command, or lines of code for a toolkit's calls. A kind of key needs none, because GitHub does the matching.
4. Run `go test ./signatures/`. The tests refuse a bundle that breaks any rule on this page. They also check that every entry and every pattern matches a fixture, that no product row matches two products, and that no detection data has crept into Go code.
