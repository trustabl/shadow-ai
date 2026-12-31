# Evaluate Trustabl Discover

This page shows how to try Trustabl Discover on one machine and one repo, and how to read what it reports. You need no account, and nothing is sent: both scans make no network call. To build it, see [setup.md](setup.md).

## Scan one machine

```sh
./trustabl-discover endpoint > machine-report.json
```

Run as yourself, it reads your own account and says how many other accounts it did not read. Run it as an administrator to read every account on the machine. On a Mac, macOS can keep some folders from it until the app you run it in has [Full Disk Access](endpoint.md#full-disk-access-on-a-mac).

Notes for you go to stderr. When the scan reads the machine, the last line is a summary:

```
endpoint: 18 observations, 2 homes read; not covered: ...
```

It exits 0 when it read the machine in full, 5 when the report printed but part of the machine was not read in full, 3 when no account could be read, and 2 on bad usage. [endpoint.md](endpoint.md) has the flags and each "not covered" code.

## Scan one repo

```sh
./trustabl-discover code --repo ./my-agents > code-report.json
```

Pick a local clone with an `origin` remote. The report names a repo by that remote, so a folder without one gives no rows, only the `repo_no_remote` gap and a note on stderr. The scan reads the repo's manifests, imports, MCP client configs, coding-agent setup files and A2A agent cards. With the Analyzer installed (see [setup.md](setup.md)), each agent in the repo gets a row. Without it, or with `--no-analyze`, a repo where something was seen is listed once, as a candidate. [code-scan.md](code-scan.md) has the details.

## Read the report

Each report is one line of JSON, in version 2 of the [report schema](report-schema.md).

### The top level

| Field | What it says |
|---|---|
| `schema_version` | `"2"`, or `"1"` for `endpoint --schema 1`. |
| `collector` | `discover-endpoint` for a machine, `discover` for code, or the name `--collector` gave. |
| `reported_at` | When the scan ran, in UTC. |
| `machine` | The device name. Machine scan only. |
| `tool` | The tool's name and version, and the date of its detection data (`signatures`). |
| `run` | The run's id. Code scan only, and any report made with [`--pseudonymize`](pseudonymize.md), which has `pseudonymized: true` here. |
| `sources` | One entry per source: its `status` (`used`, or `partial` when part of it was not read or not checked; a gap that leaves what is known of the listed agents as it is, such as `setup_parts_not_read`, is in `gaps` but does not make it partial), whether it was `tested` against a real account, how many `observations` it made, and its `gaps`. |
| `not_covered` | What the scan knows it could not see. |
| `observations` | What the scan found. |

### Observations

| `kind` | What it is |
|---|---|
| `device` | The machine: its name, operating system and version. |
| `agent` | An AI agent: a coding agent on the machine, such as Claude Code or Cursor, or an agent the Analyzer found in code. |
| `lead` | A sign that an agent exists, such as a personal AI assistant app, or a candidate repo in code. |
| `part` | How a coding agent is set up: its settings, hooks, skills, subagents, plugins and instruction files. `attributes.part_type` says which. |
| `control` | What holds an agent to a policy: a program that the machine's managed settings run, or a policy toolkit in the agent's code. `attributes.mode` is `enforce`, or `observe` for one that is not seen to block anything. |

Each observation has:

- `name`: what it is called.
- `agent_type`, on agents and leads: what kind of agent it is, such as `coding_agent` on a machine or `code_agent` in code.
- `evidence`: how it was found. Its `kind`, such as `installed_app`, `process`, `ide_extension`, `browser_extension`, `file` or `repo_file`, and the fields of that kind, such as `path` or `version`.
- `person`: the person it is tied to, when one is known. [deploying-to-employees.md](deploying-to-employees.md) says where the address comes from.
- `confidence`: how sure the scan is, from 0 to 100.
- `source`: where it was seen, `device:<name>` or `repo:<host/path>`.
- `fingerprint` and `keys`: what a Console uses to match it across reports.
- `attributes`: what a device, part or control says, such as a part's `name`, `scope` and `tools`.

### Settings flags

`attributes.flags` on a part lists settings that widen what a coding agent may do:

- `shell_any`: its settings, or a skill's tools, allow any shell command.
- `approvals_off`: it acts without asking. For example, Claude Code's `defaultMode` is `bypassPermissions`, or Codex's `approval_policy` is `never`.
- `sandbox_off`: its commands run with no sandbox. For example, Codex's `sandbox_mode` is `danger-full-access`.
- `auto_approve`: a whole kind of tool runs without asking, such as every tool of every MCP server.

[The endpoint command](endpoint.md#what-a-coding-agent-runs-with) says what sets each flag, for each coding agent.

### With jq

```sh
# How many of each kind
jq '.observations | group_by(.kind) | map({kind: .[0].kind, count: length})' machine-report.json

# Each agent, its type and its person
jq -r '.observations[] | select(.kind == "agent") | [.name, .agent_type, (.person // "-")] | @tsv' machine-report.json

# Setup parts with a flag
jq -r '.observations[] | select(.kind == "part" and .attributes.flags != null) | [.attributes.part_type, .attributes.name, (.attributes.flags | join(","))] | @tsv' machine-report.json

# What each source covered
jq '.sources[] | {id, status, gaps}' machine-report.json code-report.json
```

### With PowerShell

```powershell
$r = Get-Content machine-report.json -Raw | ConvertFrom-Json
$r.observations | Group-Object kind | Select-Object Name, Count
$r.observations | Where-Object kind -eq 'agent' | Select-Object name, agent_type, person
```

## Next

- [run.md](run.md): one run that reads every source it can reach, scans this machine and your repos, and joins what it found into scored agents.
- [setup.md](setup.md): connect sources and send reports to a Trustabl Console.
- [deploying-to-employees.md](deploying-to-employees.md): before you scan staff machines.
- [security-model.md](security-model.md): what Discover reads, keeps and sends, for security teams.
