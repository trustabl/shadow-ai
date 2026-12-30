# The HTML report

This page is for people who read the HTML report, and for people who write tools that read the data inside it.

The run writes `report.html` beside `report.json` and `report.sarif` in the `--out` folder. It is the Agent Exposure Report: one file that opens in any current browser, with no network and no other file. `--format json,sarif` leaves it out. See [run.md](run.md).

## What it shows

- **Overview.** How many agents the run found, how many score high, medium and low, how many have no owner, how many reach sensitive data, what to do next for each, and the kinds of agents. Then what is new, changed or gone [since the last run](run.md#new-changed-and-gone-agents), and how many agents could not be compared, and why. Then the five highest scores, the sources, and the sources that would fill what was not checked, with the command that connects each. It names the repositories and the installed apps that may be agents and are not listed, and says how many MCP servers repositories set up for coding agents.
- **Agents.** Every agent with what found it, its owner, what it touches, its risks, its score, its stage, how ready it is for isolation and the next step. Filters narrow the list by owner, score band, kind, stage, sensitive data and name, and to what is new or changed since the last run. Records of the same tool are grouped, and agent records with low confidence and no id are listed apart. So are the agents that are gone since the last run, and the sources that could not say whether agents they saw before are still there.
- **One page per agent.** What it is, what changed since the last run, how its score is built, what it can reach, and for a coding agent what it runs with: plugins, MCP servers, skills, subagents, instruction files, hooks and permission settings. Its evidence says which source saw it, when, and the record id or path. This is the only place the report names the source of each record.
- **Sources.** Every source with its status, where its credential came from, what it read, what it fills in, whether it was tested against a real account and how long it took. Then the coding-agent setups found in repositories: what each holds, its MCP servers by name, and what the Analyzer found in it.

When the run read no connected tool, only this machine and local repos, the overview says so and shows how to connect one.

A report made with [`--pseudonymize`](pseudonymize.md) says so at the top of every page, and has stand-ins for the names of people, accounts and machines.

A machine has one name in the whole report, also when your sources name it differently: the name its own scan gives. For a machine this run did not scan, it is the name the fewest of your machines have, and then the one most sources give. An agent's page lists the other names of its machine, and a search in the agents list finds the agent by each of them.

The page uses the same three states as the report. A column that no source could check reads "Not checked", never empty or zero. A score with something unchecked reads "at least", and the agent's page names what was not checked. The score is Discover's own, from what this run saw, and the page says so.

A control that is not seen to block a call, such as a policy that only logs, shows as Observed, and the page never says that it enforces anything. For each control read from a file, the agent's page names that file.

## Safe to open

- **Nothing loads and nothing is sent.** The style and the script are inside the page. Its content security policy allows that one style and that one script by their hashes, and nothing else: no request of any kind, not even a font or an image. The page reads no cookie and keeps nothing in the browser.
- **Values are text.** Every name, path and value is drawn as text, never as markup, so a name that holds a script shows as text. The data block is escaped for a script element.
- **Keep it private.** It holds what `report.json` holds, people and devices included, and is written the same way: readable by you only.
- **Pushed or not.** Without `--push`, the footer says nothing in the report left this machine. With `--push`, it names the Console the report went to and whether the push worked. The run writes `report.html` again once the push ends. If the run stops before then, the footer still says it is sending the report.

The page works by keyboard alone and is checked against WCAG 2.2 AA in CI. It has a dark and a light theme, and prints in the light theme with every row and column.

## The data in the page

The page holds one JSON block, `<script type="application/json" id="report-data">`, with two members:

```json
{"page": {"version": "1", "...": "..."}, "report": {"schema_version": "2", "...": "..."}}
```

`report` is the report as `report.json` holds it in version 2 of the [report schema](report-schema.md). The page always holds version 2, whatever `--schema` says.

`page` holds what the run knows that the report does not. It has its own version, "1". A later build may add a field in the same version. A field that changes its meaning, or goes away, takes a new version. A field with nothing to say is left out.

| Field | What it holds |
|---|---|
| `version` | `"1"`. |
| `ms` | How long the run took, in milliseconds, from loading the detection data to writing the report. |
| `machine` | The machine the run scanned, as the report names it. Left out when the machine was not scanned. |
| `run_by` | Who ran the command: the git email set in the home folder that ran it, as the machine scan found it, or else that home's account name. Left out when the machine was not scanned. With `--pseudonymize`, a stand-in with no domain. |
| `org` | The domain of `run_by`, when `run_by` is an address. Left out for an address that names no company: one at a public mail provider, such as gmail.com, or a no-reply address of a code host. |
| `powershell` | `true` when the page writes a command that sets a variable for PowerShell: the command ran on Windows, and not from Git Bash. Left out otherwise. |
| `repos` | How many repositories the code scan read on this machine. The report names only those in which something was found. Left out when it read none. |
| `push` | `to`, the host the report was sent to, and `outcome`: `sending`, `sent` or `failed`. Left out when the run did not push. |
| `sources` | For each source id: `name`, its display name; `origin`, where its credential came from (`env`, `keychain`, `prompt`, `found`, `ambient` for no key given: an AWS role or profile, or a trace store with no sign-in, or `built_in` for this machine and the code scan); `where`, the domain, tenant, region or host its calls go to, from the source's address settings; `ms`, the time spent reading it; `counts`, for a source that says how much of what it read it could use, a list of `what` it counted, in plain words, and `n`, how many; `standing`, the gaps the source can name without being partly read, such as what it can never see; `setup`, a sentence that says what a source that was not read needs, for one that `connect` cannot set up here: it takes no credential, or the OS keychain cannot be used; and `left_out`, the flag that left the source out of this run, such as `left out with --skip`. Such a source may well be set up, whatever its `setup` says. |
| `names` | The display name of each signature id the report uses for a coding agent, a hook's program or a control, such as `claude` for Claude Code. |
| `blocking_events` | For each coding agent whose parts the report holds, the hook events that can stop a call. A hook on any other event is not shown as a control. |
| `device_aliases` | For each agent id whose machine has other names too: those names, as your sources give them. The report's `devices` hold one name for a machine. Left out when there are none. |
| `apps` | The apps the run found that people sign in to, such as the Claude desktop app: `name`; `servers`, the MCP servers in the app's settings files, by name; and `listed`, `true` when the report lists the app on this machine as an agent, because another source does. An app that a source saw on other machines has `source`, the source's id, and `machines`, how many they are; those on which the report lists the app as an agent are an entry of their own. Left out when the run found none. |
| `setups` | What each repository sets up for each coding agent, also when the Analyzer did not read it: `repo`; `client`, the coding agent's id in the signatures; `files`, how many files the repository has of each kind, such as `skill` or `settings`; `servers`, the MCP servers in its settings files, by name; and `unread`, `true` when there can be more of them. Left out when there are none. |
| `setups_no_name` | How many repositories more set up a coding agent and are not in `setups`, because the run does not know their names. Left out when there are none. |
| `members` | For each entry of the report's `agents`, in order, the indexes of its observations in the report's `observations`. |
| `unlisted` | The indexes of agent observations that no agent entry names: records with low confidence and no id. |

The page data never holds a credential, a token, a file path or a full address with a path. `where` keeps only the host of an address and settings that are plain names, and leaves out any other value, such as a file path, a query or a user name.
