# Code scan

The `code` command looks through local repos for AI agents and prints one
report on stdout. It reads files on your machine only. Discover makes no
network calls itself, unless `--push` asks it to send the report to a
Trustabl Console, and runs the Analyzer with `--no-rules-update`. The
discovery run ([run.md](run.md)) does the same scan of the local repos, and
of each repo it clones for `--org`.

```
trustabl-discover code --repo ./agents --repo ./tools
trustabl-discover code --no-analyze
```

`--repo` can be repeated and defaults to `.`. `--no-analyze` skips the
Analyzer (see below). The report is schema version 2, collector `discover`,
or the name `--collector NAME` gives. `--push URL` sends the report to a
Trustabl Console once it is printed, with the collector token in
`TRUSTABL_COLLECTOR_TOKEN` (see [push.md](push.md)). `--pseudonymize` puts a
stand-in in place of the name of each person, account and machine (see
[pseudonymize.md](pseudonymize.md)). The command exits 0
when the report is written, 2 when it is not (for example, a repo path that
is not a readable folder) and 6 when `--push` could not send it. Run it with
the `--signatures` flag to use a newer signatures bundle.

## Two steps

1. A light finder reads each repo and says where agents may be.
2. For a repo where the finder saw something, the Analyzer lists the agents.

Agents in source code come only from the Analyzer. The finder makes a row by
itself for one thing: an agent that a [GitHub workflow](#github-workflow-files)
starts, which the Analyzer does not read.

## What the finder reads

A repo is worth a closer look when the finder sees any of these:

- a framework package in a manifest, or a framework import in a source file, but
  not one in a comment or a docstring (one in a [test file](#test-files) alone is
  not listed);
- an MCP client config;
- a coding-agent setup file;
- an A2A agent card.

It also reads the repo's GitHub Actions workflow files. An agent found there is
listed as it is, so on its own it does not send the repo to the Analyzer.

Deploy files (for example Bedrock or AgentCore settings) are read for image
digests and ARNs. They do not make a repo a candidate on their own. Image
digests come from deploy files only (YAML, JSON and Terraform), not from
Dockerfiles: a digest in a Dockerfile is a base or build image, not the image
the repo deploys. ARNs in a Dockerfile still count. A shared sidecar image
named in a deploy file can link repos, since image keys only link rows.

The finder uses the signatures bundle for what to look for. It matches
setup files and MCP configs at the repo root only. Limits:

- depth 32 and 200,000 entries;
- 1 MiB for each manifest, config, deploy or workflow file;
- 500 workflow files;
- the first 256 KiB of each source file, for import lines and calls of AGT;
- 256 MiB read in all, and 2 minutes.

These folders are not entered: `.git`, `node_modules`, `.venv`, `venv`,
`__pycache__`, `site-packages`, `.tox`, `.nox`, `bower_components`,
`vendor`, `.terraform`, `.next`, `.nuxt`, `dist`, `build`, `target`,
`.gradle`, `.idea`, `.mypy_cache`, `.pytest_cache` and `.cache`. Links,
devices, pipes and other entries that are not regular files are skipped and
counted (`skipped_special_file`). A limit that is hit is named as a gap, and
the scan still finishes.

MCP configs keep server names only (at most 64 per file). They are read the way
the [machine scan](endpoint.md) reads them, in JSON, JSON with comments, TOML
and YAML.

## Test files

The sample agents of a repo's tests are not agents that a team runs, so they are
not listed. An agent is left out when its file is one of these, much as the
Analyzer keeps such files out of its score:

- in a folder named `test`, `tests`, `testing`, `testdata`, `e2e`, `fixtures`,
  `mocks`, `__tests__`, `__mocks__` or `__fixtures__`, at any depth;
- named as its language names tests, such as `test_agent.py`, `agent_test.go`,
  `agent.spec.ts`, `AgentTest.cs` or `conftest.py`.

An agent framework or an A2A agent card that only such files show does not make
the repo one that may hold agents either. The gap `test_files_left_out` says that
something was left out. When the Analyzer finds agents there, the terminal and the
HTML report say how many. An agent in a folder such as `examples` is listed.

To list the agents of such a folder, scan the folder itself, for example with
`--repo ./agents/testdata`. A file that is named as a test stays left out.

## GitHub workflow files

A workflow can start a coding agent on its own: on a comment, on a pull
request, every night. The finder reads `.github/workflows/*.yml` and `*.yaml`.
A step whose `uses:` names an AI action from the
[signatures bundle](signatures.md) is one agent, such as
`Claude Code Action (review)` for a step in `review.yml`. The report keeps:

- the repo, the file and the line of the step;
- the id of the job;
- the action, and the tag, branch or commit the step pins it to;
- the names of the events that start the workflow, such as `issue_comment`;
- the write permissions the file gives the job's token, such as
  `contents:write`. They count as privileged access, except `id-token:write`:
  on its own it changes nothing, and lets the job sign in to other services.

It never keeps a prompt or any other `with:` value, nor an `env:` value. It
runs nothing, expands nothing and fetches nothing that a file names.

What the file does not say is not checked, never clean. The repo's settings,
or another credential the step is given, can let an agent write when its file
gives no write permission. A file does not say what the agent reaches either.

Two kinds of agent are not found, and `workflow_scripts_not_read` says so for
every repo with a workflow file: one that a `run:` script starts, and one
inside another action, also an action kept in the same repo, or inside a
workflow of another repo that a job calls. The files of other CI systems are
not read for agents. A step that only asks a model for text, such as
`actions/ai-inference`, is not an agent and is not listed.

The file says what can start, not what did. It does not say that the workflow
is turned on, or when it last ran, and a copy of the repo on another host
keeps its workflow files though only GitHub runs them.

Anyone who can open a pull request can write such a file, so an odd one is
never read as clean. A file that is not valid YAML, is over 1 MiB, nests or
repeats too much, holds more than 100 agents, or has a character that ends a
line for some YAML readers only, gives what was found, if anything, and the
gap `workflow_files_not_read`. One over 1 MiB also gives `skipped_cap`, as any
YAML file does.

## Controls in the code

One control is read from code: Microsoft's
[Agent Governance Toolkit](https://github.com/microsoft/agent-governance-toolkit)
(AGT), which a team calls inside an agent to hold it to a policy. It counts for
the Python and TypeScript agents that the Analyzer lists, when it is in the same
project and the same language as the agent.

| What the project has | Control | Strength |
| --- | --- | --- |
| A call that stops what the policy denies, such as `govern(...)` or `control.run_tool(...)`, or one that attaches an adapter, such as `kernel.as_middleware()` | enforced | 2 |
| That call, and beside it the mode `evaluate_only`, or a policy file that cannot be read or whose own rules only allow, warn or log | not enforced | 1 |
| Only calls that return a decision, such as `PolicyEngine(...)`, or an adapter that nothing attaches, such as `LangChainKernel(...)` alone | not enforced | 1 |
| A policy file with the AGT package or an import of it, and no such call | not enforced | 1 |
| The package or an import alone | no control | none |

The calls, packages and policy files are in the [signatures bundle](signatures.md),
each with the public page it comes from. A policy file is known by
`apiVersion: governance.toolkit/v1` at its top level, or by the
`agent_control_specification_version` of a manifest.

A **project** is the nearest folder above a file that holds a dependency manifest
or a file such as `setup.py`, else the whole repo. A policy in another project
never counts. In a folder such as `examples`, `tests` or `docs`, each folder is a
project of its own, so an example says nothing about the agents a team runs.

Calls are read only in files that import AGT, and not in test files, comments or
text in quotes.

The scan does not run the code, so it cannot say:

- which agent of the project a call is around, or which policy file it loads. When
  the signs in one project differ, the weakest one counts;
- that an adapter is attached, when the name it has in the code does not say so.
  `kernel.wrap(chain)` counts and `guard.wrap(chain)` does not;
- what a policy holds that is written in the code, that adds to another policy
  (`extends`), or that is a manifest. A call that blocks still counts as enforced;
- anything about a policy or a call that is outside the project, or past the first
  256 KiB of a file;
- that nothing else holds the agent. With no AGT found, its stage stays not
  checked, and never reads as unconstrained.

## The Analyzer

The Analyzer is `trustabl`, the free open-source scanner. Install it so that
`trustabl` is on your PATH. Discover runs it like this:

```
trustabl scan --format json --no-rules-update <absolute repo path>
```

- It runs in the repo folder, with your environment plus `CI=1` and
  `TRUSTABL_TELEMETRY=disabled`, and with standard input closed.
- It has 10 minutes. After that it is stopped. Only the Analyzer process
  itself is stopped, not any program it started.
- Standard output is read up to 256 MiB. Standard error is kept only to
  tell failures apart. It is never reported.
- Exit 0 and exit 1 are read as results. Exit 2 is sorted by its message:
  one that mentions a valid license gives `analyzer_wrong_binary` (it is the
  licensed Trustabl CLI, not the open-source Analyzer), one that says no
  rules are cached gives `analyzer_rules_not_cached`, and any other message
  gives `analyzer_failed`. Any other exit, or a signal, is `analyzer_failed`.
- The minimum version is 0.1.13. A `dev` build is accepted. A version line
  that cannot be read is refused (`analyzer_version_unknown`), because the
  program may not be the Analyzer.

Discover never runs `trustabl rules pull` (the [Docker image](docker.md) does,
when its rules are old). The Analyzer needs a rule cache
to report agents, so run `trustabl rules pull` yourself, once, and again when
the cache gets old.

When the Analyzer is missing, too old, skipped or failed, a repo where the
finder saw something becomes a candidate (a `lead`). With `--no-analyze`
every such repo is a candidate. So is a repo that uses an agent framework or
holds an A2A agent card, and in which the Analyzer lists no agent, since it
does not know every way to make one. The report says that such a repo may hold
agents, and the HTML report names the file that shows it. When the cause is an
Analyzer that is missing, too old or of an unknown version, the command prints one
note on stderr that says what to do. With `--no-analyze`, the note says to run
again without that flag. The command also prints one note each, after the report,
when a repo has `analyzer_rules_not_cached`, `analyzer_rules_skipped`,
`analyzer_wrong_binary` or `repo_no_remote`.

## The agent id

The id is `agt_` plus the first 8 hex digits of the SHA-256 of
`sdk|class|path|name`, where `path` is the file path with every backslash
turned into a slash. It is the Analyzer's own rule. Other Trustabl scanners
use the same rule, so the same agent gets the same id wherever it is found.
If two agents get the same id in one repo, the second gets the suffix `-2`,
the third `-3`, and so on, in order of path and start line.

For an agent in a workflow file, `sdk` is the action's id in the signatures
bundle, `class` is `workflow` and `name` is the id of the job. The version of
the action is not part of it, so the id stays the same when the action is
updated.

## Observations and keys

A repo needs a name. It is the name the caller gave, else the first address of
the `origin` remote in the repo's own git config, cleaned. User info and a
port are dropped, so `https://user:secret@github.com/acme/agents.git` and
`ssh://git@github.com:22/acme/agents.git` both give
`github.com/acme/agents`. A repo of Azure DevOps is
`dev.azure.com/org/project/repo`, with a hyphen for a space in a name, whether
it was cloned over https or ssh, from `dev.azure.com` or from the older
`visualstudio.com`. An ssh alias that starts with a public host, such as
`github.com-work`, is read as that host. Any other alias, such as
`github-work`, names no host, and the repo has no usable name. The scan of an
organization uses the same names, so a repo that both read is one repo in the
report. The raw URL is never stored or printed. A repo with
no usable name gives no rows, only its gaps (`repo_no_remote`). The Analyzer
still runs on such a repo if the finder saw something, even though the repo
gives no rows. The command prints a note on stderr for it.

A folder that is not inside a git work tree (no `.git` in it or any parent)
is a plain folder. Git is not run for it, it gets `repo_no_remote`, and no
committer is looked up.

A repo that another user owns is read like any other, such as a checkout
mounted into a container, or a WSL folder scanned from Windows. Git refuses
such a repo because its settings could start a program, and Discover does not
give git those settings.

An agent row has:

- kind `agent`, layer 1, agent type `code_agent`, confidence 100;
- source `repo:<host/path>`, for example `repo:github.com/acme/agents`;
- fingerprint `repo:<host/path>:<path>#<agent id>`;
- evidence `repo_file` with `path`, `start_line` (when above 0), and `sdk`
  and `language` when they are safe to print;
- a name: the Analyzer's name, else the file name without its extension,
  else the agent id.

An agent in a workflow file has a second row with the same keys and the
evidence `platform_record`: platform `github-actions`, the job, the version of
the action and the events.

An agent that [AGT holds](#controls-in-the-code) has a `control` row: role
`control`, confidence 90, the agent's fingerprint as its key and its target,
evidence `repo_file` with the path of the file that shows it, mechanism `agt`, and
strength 2 with mode `enforce` or strength 1 with mode `observe`. The source lists
the `control` role only when the report has such a row.

A candidate becomes a lead: kind `lead`, confidence 50, name `<host/path>`,
fingerprint `repo:<host/path>:<file>`. The file is the smallest path among
the framework hits, else among the setup files, else among the MCP configs, else
among the A2A cards. When the Analyzer ran, only the hits of agent frameworks
count, and after them the A2A cards: not an MCP SDK, a setup file or an MCP
config. A lead may go without a `person` when its source is `repo:` and it
carries a `repo-candidate` key.

Keys:

- an agent row carries its `repo:<host/path>:<path>#<id>` key, the repo's
  `repo:<host/path>` key and the repo's image digests (`image:sha256:<hex>`).
  The last two only link rows together;
- a lead carries the repo key and the image digests;
- a part row carries the repo key;
- ARNs found in deploy files stay out of the report. An ARN is a strong key,
  and on every agent row of a repo it would merge them;
- at most 30 image keys and 30 ARNs per repo (`skipped_cap` past that), so
  ARNs cannot push image keys out.

A report holds at most 1000 observations. Past that, agents of workflow files
are left out first and `workflow_files_not_read` is named, so that many such
files cannot push another agent out. When that is not enough, control rows are
left out, then the rest, and `skipped_cap` is named.

## What an agent has and can do

Each agent also has findings counts, a privileged mark, tools and MCP
servers. These are in the scan's typed result, not in the `code` report,
since the version 2 report has no agent field for them yet. The discovery run
uses them to score each agent.

- **Findings.** The agent-scope findings on its file within its line range,
  plus the tool-scope findings on its tools. Info is not counted.
- **Privileged.** It has a tool in the repo that runs commands or code (its
  kind is `shell_invocation`, or its `facts.shells_out` or `facts.code_exec`
  is `"true"`), a tool of its framework or provider that does, such as
  `ShellTool`, `ComputerTool` or `PythonREPLTool`, or `Bash` or `Bash(*)` in the
  Claude Agent SDK. Or it runs code by what it is, such as AutoGen's
  `CodeExecutorAgent`, or a CrewAI agent with `allow_code_execution=True`.
- **Tools and MCP servers.** The run makes them the agent's touches, and an MCP
  server makes its reach found. The Analyzer gives few server names, so most
  servers are named by their class or by the variable that holds them. The ones
  in the `mcpServers` of a TypeScript program's main agent have their names,
  and a tool `mcp__orders__find` of the Claude Agent SDK names the server
  `orders`.

Only names are listed, and a call by the name of what it calls. In Python, an item
of the list can be another expression, such as `search or browse` or
`make_search() if deep else None`. It names no tool, so it is left out, and the
agent does not read "none found". A comment in the list is passed over.

A tool made by a call, as in `search = StructuredTool.from_function(find)`, is
listed by its variable. The Analyzer's findings on it are under its own name,
and they count for the agent too. When several files of a repo have a tool of
one name, the agent has the one in its own file. With none there, the findings on
each of the others count, and the agent is privileged only when all of them run
commands or code. A tool `mcp__orders__find` is looked up as `find` among the tools
that the repo makes for MCP servers.

What was found is shown, whatever else could not be read. "None found" says
more: that the agent has no other tool or server. The Analyzer does not say
when it leaves one out, so an agent reads "none found" only when its code
shows it:

- it is a kind of agent whose code can name everything it is given: in Python,
  `Agent` of the OpenAI Agents SDK, `AgentDefinition` of the Claude Agent SDK,
  `LlmAgent`, `SequentialAgent`, `ParallelAgent` and `LoopAgent` of Google ADK,
  and `create_agent`, `create_react_agent` and `AgentExecutor` of LangChain. A
  CrewAI agent is none of these, because a task can hand it other tools;
- its tools are written out in a list, not held in a variable or made by a call,
  and an `AgentDefinition` has such a list, since it gets every tool without one;
- each of those tools is a function in the repo that the Analyzer read, or one
  known to only read or to run commands;
- it is given no MCP server, and nothing else that can bring tools, such as
  `middleware`, `code_executor` or a prompt kept at the provider.

For any other agent, what was not found is "not checked". That holds for every
agent in TypeScript, because the Analyzer does not list what `{ tools }` or
`{ ...options }` gives it.

The [comparison with the last run](run.md#new-changed-and-gone-agents) asks for
less. A tool or a server that was there is called removed when the lists in the
code are written out and each entry is a name, a text or a call. Nothing of an
agent is called removed when:

- a list is held in a variable, or an entry was left out for having no name;
- the Analyzer does not say all that a list holds, as with the `tools` of the
  Vercel AI SDK, which are an object, and the `mcps` of CrewAI;
- it is in TypeScript or JavaScript and has no `tools`, or has no `mcpServers`
  while the repo has an MCP server for its framework, because `{ tools }` and
  `{ mcpServers }` read the same as none;
- it is one of the Claude Agent SDK with no list or an empty one, since that one
  can use every tool.

Two things are not seen: a tool that the code adds after it made the agent
(`agent.tools.append(...)`), and a command that a tool starts through another
function. Code that a tool in Python runs with `exec` or `eval` does not make
the agent privileged; the Analyzer reports it as a finding.

## Setups and parts

A coding-agent setup is recorded only for a repo where the Analyzer ran, so
its finding counts are real. There is one entry for each client that has
project or local files at the repo root, as listed in the signatures bundle.
A path that two clients list (`.mcp.json`) counts for both.

Parts come only for Claude Code (`claude`), because the Analyzer's JSON
covers that client alone. They are each settings file, skill and subagent.
Plugin manifests in a repo are published plugins, not loaded ones, so they
are not parts. There are no hook parts, because the JSON has no single hooks.
Every other client's setup has no parts and adds `setup_parts_not_read`. That
gap is listed in the report, but it does not make the source partial: it is a
limit of the scan, not a failed read, and no agent's risks or touches come from
setup parts.

The [HTML report](html-report.md) shows more, on its Sources page. It lists the
setups of a repo that was not analyzed too, with their findings as "Not
checked". For each setup it gives how many skills, subagents and settings files
the repo has, and the MCP servers in its MCP configs by name. It says so when
there can be more servers: a config could not be read in full, it names more
than 64, or a name in it cannot be shown. A repo with no name is not listed. The
page says how many of those set up a coding agent. The summary in the terminal
says how many MCP servers the repos set up.

Flags read from repo settings:

- `shell_any` on a settings part: the allow list has a bare `Bash` or
  `Bash(*)`, and no settings file of the same client in the repo denies or
  asks a bare `Bash` or `Bash(*)`;
- `shell_any` on a skill: its `allowed_tools` holds a bare `Bash` or
  `Bash(*)`;
- `bypassPermissions` in a project or local file does not set
  `approvals_off`, since Claude Code ignores it there;
- `default_mode` is kept in lower case (`acceptedits`) when it is a plain
  word.

## Owners

Each agent and each candidate gets an owner claim:

- If CODEOWNERS names an address for its path, that is the owner. This is a
  strong claim (`codeowners`).
- Otherwise, for a local repo, the person with the most commits to that path
  in the last 90 days is a weak claim (`committer`).
- Team handles, comments, section headers and invalid addresses give no
  owner, never a wrong one.

The claim also records whether every lookup that applies could run. At most
200 committer lookups are made for a repo, and the result is kept by path, so
several agents in one file make one lookup. A repo with no commits yet has no
committers to look up; that is not a git failure. A path that is absolute or
climbs out of the repo (`..`) gets no committer lookup.

In the report, `person` on an agent row comes only from CODEOWNERS. A lead
takes either claim. When no address is known, `person` is left out.

## Gaps

A gap says what the scan could not see. Gaps are listed on the `code` source
entry and in `not_covered`. The source has status `used` with no gaps, else
`partial`. Four gaps on their own leave it `used`. `setup_parts_not_read`,
`workflow_scripts_not_read` and `test_files_left_out` are limits of the scan, not
failed reads. An agent that `workflow_files_not_read` hides is missing, which the
gap says, and what is known of every other agent stays as it is.

| Gap | Meaning |
| --- | --- |
| `analyzer_not_installed` | The Analyzer was not found on the PATH. |
| `analyzer_skipped` | `--no-analyze` was set. |
| `analyzer_too_old` | The Analyzer is older than 0.1.13. |
| `analyzer_version_unknown` | Its version line could not be read. |
| `analyzer_failed` | It exited with an error. |
| `analyzer_timeout` | It was stopped at the 10 minute limit. |
| `analyzer_rules_not_cached` | It has no rules cached. Run `trustabl rules pull`. |
| `analyzer_wrong_binary` | The program found is the licensed Trustabl CLI, not the Analyzer. |
| `analyzer_bad_output` | Its output could not be read, or was too big. |
| `analyzer_files_skipped` | It skipped some files, so finding counts may be low. |
| `analyzer_rules_stale` | Its cached rules are past their age limit, so finding counts may be low. |
| `analyzer_rules_skipped` | It skipped the rules it cannot read, because it is older than its rule pack, so finding counts may be low. Update the Analyzer. |
| `repo_no_remote` | No usable remote origin, or not a git work tree. |
| `git_not_installed` | git was not found. |
| `git_failed` | A git command failed, or Discover could not read the repo's git files. On Windows, that includes a repo whose git files name a path on another machine's network share, or one Discover cannot check. |
| `setup_parts_not_read` | A coding-agent setup was found but its parts were not read. Only Claude Code's parts are read. This gap alone does not make the source `partial`. |
| `workflow_scripts_not_read` | The repo has GitHub workflow files, and only the actions their steps name are read. An agent started from a script, inside another action or by a workflow of another repo is not found. This gap alone does not make the source `partial`. |
| `workflow_files_not_read` | Some GitHub workflow files could not be read in full, or the report had no room for their agents, so an agent that one of them starts may be missing. This gap alone does not make the source `partial`. |
| `test_files_left_out` | What only test files show was left out, such as a sample agent (see [Test files](#test-files)). This gap alone does not make the source `partial`. |
| `values_left_out` | The schema refused some values, and they were left out. For a workflow file, `workflow_files_not_read` says so instead. |
| `skipped_cap` | A limit was hit, such as the finder's depth, entry or file size limit, the link keys, or 1000 observations. |
| `scan_deadline` | The finder ran out of time. |
| `skipped_special_file` | Links, devices or pipes were skipped. |
| `read_denied.repo` | A repo folder could not be read. |
| `signatures_stale` | The signatures bundle is past its age limit. |

With one of the three gaps that make finding counts low, an agent in that repo
with no finding reads "not checked", and the findings of the others are shown.
Their tools and servers are read all the same, and a gap in one repo changes
nothing for the agents of another.

## What is read from the Analyzer

Only an allow-listed part of its JSON is decoded: agents (sdk, class,
language, file path, lines, name, tool references, hosted tool references,
MCP server class, `opaque`), tools (name, variable, file, kind, how many
parameters, `facts.shells_out`, `facts.code_exec`), findings (scope, file,
lines, severity), skills, subagents, settings files and the coverage and rules
counts. Of the arguments an agent is made with, only their names are read, the
kind of each value, how many items a list has, and whether a value is `True`. No
other value is, so no prompt is. Unknown fields, nulls and wrong types in
fields it does not read are ignored. A row whose values the schema refuses (an
agent path that climbs out of the repo, for example) is left out and counted
in `values_left_out`.

The Analyzer's JSON does not hold:

- its own version (Discover reads it from `trustabl version`);
- hosts, so no host touches come from code;
- most MCP server names (only class and transport);
- single hooks (only `has_hooks`);
- the parts an SDK agent loads, so no part joins an agent's record and
  `parts_read` stays unset;
- Codex, Gemini CLI and editor settings facts.

## What never leaves the machine

The report holds no file contents, prompts, rule strings, commands, URLs or
environment values. Git remote URLs and ARNs are used to work out names and
keys, and are not printed as they are. MCP servers are in the HTML report and
the terminal by the names the configs give them. Of a name that is a web
address, such as `https://mcp.corp.test/v1`, only the host is kept, and one that
is a path on a machine is left out. Git runs with a fixed, minimal environment
and only reads (`config`, `log`, `rev-parse`).
