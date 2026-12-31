# The discovery run

This page is for people who run the tool. `trustabl-discover` with no command does one whole run: it finds the sources you can reach, reads them, scans this machine and your repos, joins what it found into agents, scores them and writes the report files. This page says what it does, its flags, its exit codes and how to use it as a pull request check.

```
trustabl-discover
trustabl-discover --org github:acme --push https://console.example.com
trustabl-discover --repo ./agents --no-endpoint --fail-on high --base origin/main
```

The report is written as files, not printed. The terminal gets a short summary and the paths of the files.

## What one run does

1. **Checks the flags.** A bad flag stops the run before anything is read or written.
2. **Loads the detection data** and opens the [state](state.md) folder. A second run on the same folder stops with exit code 2.
3. **Finds your sources.** It looks for credentials the way `doctor` does: environment variables, the OS keychain and a few tools you are already signed in to. In a terminal it tells you once about each new source it finds, and asks for a credential when a source it found has none, or has one the service refused. For an AWS source it asks whether to use the role or profile the machine has, not for a key. `--yes` turns every prompt off. Under `--yes` or in CI, a credential borrowed from another tool is used only for a source named with `--only`, or for the code host of an organization named with `--org`. A source it finds without a credential is listed as not connected, and one it cannot find is listed as skipped. None is left out.
4. **Reads the connected sources.** Each connector makes read-only calls to its service. The repos of an organization named with `--org` are read by its code host's connector, in the same pass.
5. **Scans this machine,** as `endpoint` does. `--no-endpoint` or `--skip endpoint` skips it.
6. **Scans your local repos,** as `code` does, with the Analyzer when it is installed. `--skip code` skips it.
7. **Joins what it found into agents** with owners, and scores each one from 0 to 100. What could not be checked is marked "not checked", and a score with something unchecked reads "at least".
8. **Compares with the last run** and says which agents are new, changed or gone. See [below](#new-changed-and-gone-agents). `--no-compare` skips it.
9. **Writes the report files and the summary.**
10. **Sends the report** when `--push` is given, saves the state and exits.

Every source is listed in the report with a status: used, partial, failed, not connected or skipped. A source that could not be read never makes the report look clean. The report gives the reason as a code, and the run also prints it in words on stderr, such as which role to use or which variable is missing. See [report-schema.md](report-schema.md).

A source can also be skipped on purpose. A connector that reads hosts, such as the A2A agent cards, is skipped when no host is set and no other source named one.

## What the score reads

Each column of an agent's score is filled by the source that can see it. A column no source in this run could read stays "not checked", and the score reads "at least".

- **Touches and reach.** For a coding agent on the scanned machine, the MCP servers its client declares in its config files and plugins. A personal agent that runs on the machine, such as Hermes Agent, shows the servers found in its config files too. For an agent in code, the tools, hosted tools and MCP servers the Analyzer found (it gives few server names, so most servers are named by their class). They show also when the rest of the code scan was read in part. The agent reads "none found" only when its code names everything it is given and each of those tools is known, which an agent in TypeScript or one with its tools in a variable never does (see [what an agent has and can do](code-scan.md#what-an-agent-has-and-can-do)). Nor does one with a name that cannot be shown, because it looks like a key or a path for example. For an agent a GitHub workflow starts, the write permissions its file gives it, also when the rest of the code scan was read in part. For a personal agent, every scope of an OAuth grant tied to it, and for an app installed on a GitHub organization, its permissions. For an agent on a builder platform, the tools and connections the platform lists (see [below](#agents-on-builder-platforms)). For an agent behind an AI or MCP gateway, the tools and MCP servers the gateway lists for it (see [below](#agents-behind-a-gateway)). For any agent seen in traces, from [files](connectors/opentelemetry.md), [Jaeger](connectors/jaeger.md) or [Grafana Tempo](connectors/tempo.md), the tools and MCP servers it was seen using, on top of what the other sources say. Traces hold only what ran while they were recorded, so they never make a column read "none found". The [log records](connectors/opentelemetry.md#who-uses-a-coding-agent) of a coding agent add the MCP servers it had in its sessions, in the same way. For an app 1Password lists, the MCP servers set up in it, also on top of what the other sources say. Reach is found when an MCP server, an OAuth grant or a cloud resource is found. It reads "none found" only when the source that sees them read the agent in full and found none. The machine scan never says that, because an agent also takes MCP servers from places the scan does not read, such as a project folder or the person's account with the maker. The servers it did find count, also when it could read only a part of the machine. Vault items have no source in this build, so they never add reach. A server in a config file is listed by the name it has there, with a hyphen for spaces and other characters that do not fit: `GitHub MCP` is listed as `GitHub-MCP`. Of a name that is an address only the host is kept. A server whose name cannot be shown at all still counts as reach, and the report says that a name was skipped (`skipped_label`).
- **Privileged access.** In code, a tool that runs commands or code, or an agent that runs code by what it is. With none, it reads "none found" only when everything the agent is given is known, as above. In a GitHub workflow, a write permission other than `id-token`, which only lets the job sign in to other services; a file that gives none leaves it "not checked", because the repo's settings or another credential can. On a machine, settings that let the client run any shell command without asking, or that turn approvals or the sandbox off, as the client applies them. With no such setting found, Cursor and GitHub Copilot stay "not checked", because they keep some approvals where the scan does not look. In a coding agent's log records, a session that ran with approvals or the sandbox off. One that asked says nothing of the others, so log records never make this read "none found". For a grant, a write or admin scope. A grant reads "none found" only when every scope is a sign-in scope or one that only reads; a scope this build does not know leaves it "not checked". A plain install is not privileged.
- **Active risk.** For agents in code only, from two sources: the Analyzer's findings, and a key of an AI provider that GitHub's secret scanning found in the agent's repo (see [Leaked AI keys](connectors/github.md#leaked-ai-keys)). The risks of an agent in code read "none found" only when the Analyzer ran all its rules over all files of its repo, and those of an agent in a GitHub workflow, which the Analyzer does not read, only when its repo was checked for leaked keys. The score still reads "at least" then, because other kinds of risk were not checked.
- **Control.** For a coding agent on the scanned machine, its managed settings and the programs that enforce policy on it. For an agent behind a gateway, a limit the gateway holds it to. For an agent in Python or TypeScript code, Microsoft's Agent Governance Toolkit (AGT) in the agent's own project. The pages for [code](code-scan.md#controls-in-the-code) and [machines](endpoint.md#controls-on-claude-code) say what counts. The controls of any other agent are not read, and in code only AGT is looked for, so with none found the stage stays "not checked", and the score counts it as an agent with no control.
- **A control that only logs.** It stops nothing, so it never counts as enforced: the stage is Observed, not Constrained, and the next step is never Manage in Trustabl. A control that was found, with nothing to show that it blocks a call, counts the same way.
- **Still not checked.** Known vulnerabilities and departed owners have no source in this build. What an agent on a builder platform or behind a gateway is allowed to do with its tools is not checked either. Cloud workloads, and the code an AgentCore runtime runs, give no touches of their own yet, only those their traces show, or the log records of a coding agent they are built with.

### Agents on builder platforms

n8n, Agentforce, Copilot Studio and AgentCore gateways list what an agent is built to use. The run turns each entry into a touch, by name only:

| What the platform lists | Touch | Counts as reach |
|---|---|---|
| A tool or action | tool | no |
| An MCP server (`mcp:`) | MCP server | yes |
| A host an HTTP tool calls (`http:`) | host | no |
| A credential the platform applies (`credential:`, `named-credential:`) | credential | no |
| A Lambda function, an AgentCore runtime or an API Gateway API (`lambda:`, `agentcore-runtime:`, `api-gateway:`) | cloud resource | yes |
| A Copilot Studio connector, such as `shared_office365` | cloud resource | yes |

- **A credential is not reach.** The platform uses it for the agent and lists only its kind or name, and most agents hold one just for their model.
- **Any Copilot Studio connector counts,** as any MCP server does. Its name does not say how sensitive the service is.
- **Left out of the touches:** the model (`model:`), knowledge sources, another agent (`n8n-agent:`), an external service known only by its name (`external-service:`), and a target that names only its kind (such as `openapi` or `smithy`). The agent's page still lists them under "What the platform lists".
- **What was found counts even when the source was read in part.** An agent with nothing found reads "none found" for its touches only when the source was read in full and nothing was left out as above, the model aside. Reach needs more: an agent with a tool, host or credential and no reach found stays "not checked", because a platform names a tool, not everything the tool calls.
- **A Copilot Studio agent never reads "none found",** because its topics are not read and a topic can call a connector.

### Agents behind a gateway

LiteLLM and IBM ContextForge sit between agents and the models and tools they use. LiteLLM lists what each agent may use through it. ContextForge lists what each of its MCP servers offers, not what its agents use, so the touches of those agents stay "not checked". The run turns each entry into a touch, by name only:

| What the gateway lists | Touch | Counts as reach |
|---|---|---|
| A tool | tool | no |
| An MCP server (`mcp:`) | MCP server | yes |

- **It is what an agent may use, not what it used.** An agent can also hold another key, or reach a server without the gateway, so its touches and its reach never read "none found".
- **Left out of the touches:** models (`model:`) and other agents (`a2a-agent:`). The agent's page still lists them.
- **A key is not an agent.** What a key may use counts for the agent it names. A key that names no agent shows who holds it: a person is a lead, and a team or a service is a record of its own. None of these counts as an agent.
- **A limit is a control.** When LiteLLM holds an agent to a limit with every live key it has, such as a budget or a list of models, the agent is Constrained. The limits of ContextForge are not read, so its agents get no control.
- **The gateway is an MCP server too.** It is one record, with everything it serves.

### The next step

The next step follows the detection data. When it names an enforcement point for the agent's product, its personal agent or the SDK its code uses, the agent moves to Constrain, or to Manage in Trustabl once a control is enforced, unless it scores 70 or more. AGT in an agent's code is an enforcement point too, also while it only logs. A gateway is one for what goes through it: its own MCP servers, and each agent that may use something there or that it holds to a limit. It is none for an agent that it only calls. 1Password is one for every app it lists, because an admin can turn on a 1Password check that blocks rejected apps. An agent with no enforcement point keeps "Propose isolation". A coding agent on a machine is never sent to isolation, and neither is an AI browser or an agent found only as a browser extension: each is controlled where it runs. That holds for a coding agent 1Password saw a person use, and for one in log records or traces, also when they do not say on which machine. A personal agent that runs at its vendor, such as ChatGPT known from a grant, is never sent there either, because there is nothing to move into a sandbox. One that a source found on a machine can be, and so can one that runs on its own, such as OpenClaw.

Microsoft Copilot Studio, Salesforce Agentforce and Microsoft Agent 365 are enforcement points for the agents they list, because an admin can limit or block an agent there. For one known only from its Entra agent identity, that place is Microsoft Entra. For one made in Microsoft 365 Copilot Agent Builder, it is the Microsoft 365 admin center. These agents are never sent to isolation either, whatever they score. Agent 365 also lists agents built on other platforms, and an admin can block those there too. n8n and AgentCore are none, and their agents can go into a sandbox: a company can run n8n itself, and the code in an AgentCore runtime is its own.

Two more fields say how far a record can be trusted:

- `third_party_only` is true for an agent seen on a machine that the machine scan did not find, also when the scan did not run. In this build that is an agent only Fleet, Chrome Enterprise or 1Password lists.
- `parts` lists what a coding agent is made of, such as its settings, skills and hooks. `parts_read` is false when none were read and no scan of the machine laid out its client's parts in full.

The hints at the end of the summary name a source for a blank column only when that source can fill it for one of the agents that are blank in it. Code sources are named for agents in code, each only for the repos on its own host, and the machine scan for agents on a machine. Any other source is named only for the agents it found itself, so it shows up under Fix, when it was partly read or failed.

## New, changed and gone agents

The run compares what its sources say with what they said before, in the runs with the same [state folder](state.md). The summary names the agents that are new, changed or gone, and `changes` in the JSON report lists them all. The SARIF file, a push and a version 1 JSON report do not have them.

```
Since the last run (2026-12-14 09:00 UTC): 1 new, 1 changed, 1 gone.
  New: dsc_646ca6d6931511b6 Expense triage (builder_agent), Medium
  Changed: dsc_a99d7d04923c78eb Customer support agent (builder_agent): tool removed: Get weather; host removed: api.weather.gov
  Gone: dsc_577a6d327868b9b6 Invoice matcher (builder_agent), Medium, last seen by n8n on 2026-12-14
  Not checked: 2 agents that earlier runs saw are not in this report and may still be there: okta was not read this time (2).
```

Agents are compared by their ids, never by name.

- **New:** no earlier run saw the agent, and one had looked where it is. When none had, as with a source you just connected or another organization, the agent is not called new. The summary counts it as "Not called new".
- **Changed:** another owner, score band or stage, other sources that list it, or other tools, MCP servers, scopes, cloud resources, hosts or credentials. The report says what each was and is. A new name, a date and the points for the time without governance are not changes. Nor is another form of an MCP server's name, such as the `Team_notes_v2` that traces write for `Team-notes.v2`. What a source says of an agent the first time it is read is not one either. The run counts it as not checked, since it may have been so before.
- **Gone:** every source that saw the agent before was read in full this time, in the same place, and none lists it any more. In any other case it is "not checked", because it may still be there. The next run that can check it says so.

A place is what a source is pointed at: an account, an organization, a region, a repo or a home folder. So a run over one repo says nothing about the agents of another, and `--only okta` says nothing about those that Slack found. These count as another place too: another subfolder of a repo, another number of `days` for Jaeger or Grafana Tempo, and on Linux a machine scan as root or as another user, because only root can read the machine's hardware id. Another branch of the same repo is the same place.

### What it cannot tell

- **The first run** has nothing to compare with, and says so.
- **After an update** of Discover or its detection data, nothing is new, changed or gone the first time a source is read, because the new version may know agents that the old one missed. What differs is counted as not checked. An update of the Analyzer does the same for agents in code. From the second read on, the run compares as always. It then calls an agent gone that the new version no longer finds.
- **Agents in code are never called gone without the Analyzer, or with one that is older than its rules,** because the code scan is then read in part. The same goes for every source that a missing license or permission keeps from being read in full.
- **Some sources never prove that an agent is gone.** Okta, Jaeger, Grafana Tempo and trace files show an agent only while it is used. Slack and 1Password do not say which account was read.
- **Code does not always name what an agent reaches.** It can make the list of tools, or an entry of it, while it runs, and a workflow file can leave its permissions to the settings of the repo. A tool or a permission that such code does not name any more is not called removed ([more on lists in code](code-scan.md#what-an-agent-has-and-can-do)), and a score band that fell with it is not told. The agent is counted as not checked, in that run only. When the code names them all again within 90 days, they are compared with the ones that it named before.
- **A tool that moves to where Discover does not look reads as removed.** An MCP server can move from the settings of a person to a project folder, a tool in code from the list of an agent to a decorator or a task, and a connector of a Copilot Studio agent from a tool to a topic.
- **An agent with an A2A card is gone only when its host says that it has no card.** A host that does not answer, that asks for a sign-in or that no source names any more was not checked.
- **A machine scan passes some things over** and still counts as read in full. When some files cannot be understood and their number is not the same as before, or a Windows account is signed out now, what the scan no longer shows is not checked. There is one exception. The scan follows no links, so when a file becomes a link, what it held reads as removed.
- **An agent can be called new that was there before,** when the last run read its source only in part.
- **Use the same sign-in each time.** When a token sees fewer repos or projects than the one before and the service does not say so, their agents look gone.
- **Two agents that turn out to be one,** or one that turns out to be two, are not compared in that run.

## What it reads and calls

- **Connected sources** are called over the network, read-only. One connector's pass may run for up to 10 minutes. The pass that reads every repo of an organization may run for up to 6 hours. See [credentials.md](credentials.md) and [org-scan.md](org-scan.md).
- **This machine** is read with no network call, for up to 5 minutes. It reads what [endpoint.md](endpoint.md) lists. The run passes no `--person` or `--person-domain`. If no home on the machine can be read, the machine is listed as failed, and the run goes on.
- **Local repos** are read with no network call, as [code-scan.md](code-scan.md) says.
- **OpenTelemetry files**, with traces and log records, are read from the path you set, with no network call, for up to 10 minutes. See [opentelemetry](connectors/opentelemetry.md).

The only call to anything Trustabl is the push, and only when you ask for it. See [security-model.md](security-model.md).

## Flags

| Flag | What it does |
|---|---|
| `--out DIR` | The folder for the report files. The default is `trustabl-discover-report`. |
| `--format FORMATS` | A comma list of `json`, `sarif` and `html`. The default is all three. |
| `--schema N` | The JSON schema version to write, 1 or 2. The default is 2. |
| `--repo PATH` | Scan the local repo at `PATH`. Repeat it for more. With none, the run scans the current folder when it is in a git work tree, and otherwise does no code scan. When `--only` or `--skip` leaves out the code scan, `--repo` is not used, and a note says so. |
| `--org PROVIDER:NAME` | Scan every repo of an organization, such as `github:acme`. Repeat it for more. See [org-scan.md](org-scan.md). |
| `--only IDS`, `--skip IDS` | Use only these sources, or leave these out. A source that `--only` names and that is not set up says what it needs. The two scans are the sources `code` and `endpoint`. Once `--only` names a scan, a scan it does not name is left out. An `--only` list that names no scan limits connectors only: the machine scan then follows `--no-endpoint` and the code scan follows `--repo`. |
| `--yes` | No prompts. |
| `--no-endpoint` | Do not scan this machine. |
| `--no-analyze` | Do not run the Analyzer. Repos where something was seen are then listed as candidates. |
| `--push URL` | Send the report to a Trustabl Console. The token comes from `TRUSTABL_COLLECTOR_TOKEN`. See [push.md](push.md). |
| `--collector NAME` | The collector name in the report and the push. The default is `discover`. |
| `--pseudonymize` | Put a stand-in in place of the name of each person, account and machine, in everything the run writes, prints and sends. See [pseudonymize.md](pseudonymize.md). |
| `--fail-on BAND` | Exit 4 when an agent scores at or above `BAND`: `high` or `medium`. The check's score leaves out the time an agent has gone without governance, so it can be lower than the report's. See [the pull request check](#the-pull-request-check). |
| `--base REF` | With `--fail-on`, count only agents in local repos that are new or changed since `REF`. |
| `--new-only` | With `--fail-on`, count only agents that no earlier run saw. See [only new agents](#only-new-agents). |
| `--no-compare` | Do not say what is new, changed or gone. Keep nothing that a later run could compare with, and delete what earlier runs kept for that. |
| `--signatures FILE` | Use a newer detection bundle. See [signatures.md](signatures.md). |
| `--state-dir DIR` | Keep state in `DIR`. See [state.md](state.md). |

`--base` without `--fail-on` is a usage error, and so is `--base` when `--only` or `--skip` leaves the code scan out. `--new-only` needs `--fail-on` too, and cannot go with `--no-compare`.

## Files

The run writes `report.json`, `report.sarif` and `report.html` into the `--out` folder. `report.html` is the Agent Exposure Report, one page that opens in a browser with no network: see [html-report.md](html-report.md). With `--push`, the run writes `report.html` again once the push ends, so it says how the push went. Each file is readable by you only: mode 0600 on Linux and macOS, an access list with only your user on Windows. A folder the tool makes is private the same way (mode 0700). A folder that already exists keeps its permissions, and on Linux and macOS one that other users can write to is refused. A report names people and devices, so keep it where only the people who need it can read it, or make it with [`--pseudonymize`](pseudonymize.md). If the folder is inside a git work tree, the tool warns you, so the report does not get committed by mistake.

A local report with more than 1,000 observations is one file. A push sends it in parts, as [push.md](push.md) says. For timing and size at a large scale, see [run-size.md](run-size.md).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The report was written and at least one source was read in full. |
| 2 | Bad flags, a report that could not be written, or an error. Nothing is written for a bad flag. |
| 4 | `--fail-on` was met: an agent scored at or above the band. |
| 5 | The report was written, but no source was read in full. With `--fail-on` and `--base`, also when the code scan was not read in full. |
| 6 | The report was written, but the push failed. |

When more than one applies, the first of 2, 5, 4 and 6 wins. Code 3 belongs to the `endpoint` command only. No command uses 1. A push that the Console takes only in part exits 0, and the run lists what it refused on stderr.

## The pull request check

`--fail-on` turns the run into a check. It exits 4 when an agent scores at or above the band, and the summary lists those agents with their scores, under a line that says how the check scores them.

```
trustabl-discover --fail-on high --base origin/main --no-endpoint --repo .
```

Without `--base`, every agent in the report counts. With `--base REF`, only agents the change adds or alters count, so a pull request is not blamed for agents that were already there. It compares the code of the local repos with a git ref, and needs no earlier run. Connected sources and this machine have no such ref: for them, see [only new agents](#only-new-agents).

- **What counts.** An agent counts when it is new since `REF`, or when its tools, MCP servers, findings, parts or settings flags changed. An agent the change removed never fails the check.
- **How `REF` is read.** The tool resolves `REF` in every local repo before it reads anything. It reads the files of that commit with `git` into a temporary folder and scans them the same way as the work tree, then deletes the folder. It never changes your work tree, your index or your branches.
- **It never fetches.** If `REF` is not in the local clone, the run exits 2 and says how to fetch it. In CI, fetch the base first, or check out with full history:

```
git fetch origin main
trustabl-discover --fail-on high --base origin/main --no-endpoint
```

- **It needs the Analyzer.** The check judges agents in code, and those are scored by the Analyzer. If the code scan was not read in full (the Analyzer is not installed, or `--no-analyze` is set), a run with `--base` exits 5 and says so on stderr, because the check cannot pass what it did not read. Without `--base` the run keeps its exit code and prints a note that the check did not judge agents in code.
- **A base that cannot be scanned in full.** If the Analyzer ran on the work tree but could not run on the base, every agent in that repo counts, and the run says so on stderr. The same holds for a base too large to read: the tool leaves out the folders the code scan never enters (such as `vendor` and `node_modules`) and files over its size limit, and when what remains is still past its caps, every agent in that repo counts.
- **The score.** For the check, a score leaves out the time an agent has gone without governance. An agent is judged by what it is, not by how long it has been there. So the check's score can be lower than the report's: an agent the report scores 65, with 5 points for its time without governance, shows score 60 on the check's line, and an agent the report puts in a band can miss that band in the check.

`REF` must be a branch, a tag or a commit. A value that looks like an option, holds a space, a control character or `@{`, or names nothing is refused with exit 2.

### Only new agents

With `--new-only`, the check counts only agents that no earlier run with the same state folder saw. It fits a run on a schedule over your connected sources:

```
trustabl-discover --fail-on high --new-only --state-dir ./discover-state
```

What counts depends on the two flags:

| Flags | Agents in the local repos | All other agents |
|---|---|---|
| `--fail-on` alone | All | All |
| `--base REF` | New or changed since `REF` | None |
| `--new-only` | Those no earlier run saw | Those no earlier run saw |
| Both | New or changed since `REF` | Those no earlier run saw |

- **An agent fails the check in the run that first sees it,** and not in the ones after it, also when it scores higher then. One that was gone and is back is new again.
- **Give each branch of a repo its own state folder.** When two branches take turns with one folder, an agent that is only in the first is gone and new again each time.
- **Do one run without `--fail-on` first.** In a first run there is nothing to compare with, so every agent counts.
- **What may not be new counts too,** because nobody has seen it yet: an agent of a source that was read for the first time, or one first found after an update. The check says how many of those it counted.
- **In CI, keep the state folder also when the check fails.** The failed run has kept what it saw, so the next one passes. If you keep the folder only after a run that passed, the check fails each time until the agent is dealt with.

## State

The run keeps a small amount of state between runs, in the folder `--state-dir` names or in your user config folder. It holds when each agent was first seen, what the sources said of it, when each source was last read in full and where the newest JSON report is, which [`mcp`](mcp-server.md) answers from. It holds no credentials and no cursors, so every run reads each source in full. The report writes when a source was last read in full as `last_ok`. The state is saved after sources are found, and again at the end of a run that wrote its report. The record of what each connector sent, which `feedback` reads, is kept there too. See [state.md](state.md). In CI, cache the `--state-dir` folder to keep first-seen dates and to be told what changed.
