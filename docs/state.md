# State between runs

This page is for users and CI owners. It says what Trustabl Discover keeps between runs, where it keeps it, and how it guards it.

## Where it lives

By default, state lives in a `trustabl-discover` folder in your user config folder:

- Linux: `$XDG_CONFIG_HOME/trustabl-discover`, or `~/.config/trustabl-discover` when `XDG_CONFIG_HOME` is not set.
- macOS: `~/Library/Application Support/trustabl-discover`.
- Windows: `%AppData%\trustabl-discover`.

`--state-dir DIR` keeps it in another folder.

On Windows, an app that is installed as a package, such as the Claude desktop app, can get its own private copy of this folder, so runs started from that app keep their own ids and first-seen dates. When the files are split between the two folders, the run stops with exit code 2: pass `--state-dir` with a folder outside AppData, and the same one each time, to share one state.

Run the tool as the same user each time. A run with `sudo` can leave files in your folder that only root can open, so give such runs their own `--state-dir`.

## What it keeps

- For each agent and each machine: its id, when it was first seen, and the keys it is known by. A key can hold a person's address, such as the email in an OAuth grant.
- The tools it has announced as new, and the credential prompts you skipped.
- For each source, when it last read in full. Reports show this as `last_ok`. The run sets it for every source it read in full, the machine and the code scan too.
- What the sources said of each agent, so that the next run can say what is new, changed or gone. See [what it keeps to compare runs](#what-it-keeps-to-compare-runs).
- Where the newest JSON report is, so that [`mcp`](mcp-server.md) can answer from it.
- The key of [`--pseudonymize`](pseudonymize.md), only when the OS keychain cannot hold it.

It keeps no credentials and no cursors. Credentials stay in the OS keychain or in environment variables.

With no cursor, every run reads each source in full, as far back as the source goes: the last 90 days of the Okta System Log, the last 7 days of Entra sign-ins, and the last 180 days of the Google Workspace and Slack audit logs. A report holds everything its run read, and says which of it is new. A connector whose page says `Mode: incremental` can go on from a cursor, but this release gives it none. A cap that one run reaches, the next run reaches again. Those logs are read newest first, so a run that stops at a cap leaves out the oldest entries. Each connector page says what a run reads.

The folder holds `state.json`, the state itself, `state.lock`, the lock below, `seen.json.gz`, what the sources said of each agent, and `last-report.json`, the path of the newest JSON report. After a run with `--pseudonymize` and no key in a variable there is also `pseudonym.key`: it holds the key, or says that the key is in the OS keychain. A `feedback` folder in it keeps one small record per connector that has run: what its last pass sent (methods, path templates, statuses, retries, page counts, error codes and times), never a header, body, token, host or record id. `trustabl-discover feedback ID` reads that record to write its log file. A run writes it for every connector that reached its source. Nothing in the folder expires but what is in `seen.json.gz`.

## What it keeps to compare runs

`seen.json.gz` holds what the next run needs to say [which agents are new, changed or gone](run.md#new-changed-and-gone-agents):

- **For each agent:** its ids, name, type, repo, machines, owner, score band and stage, and the names of what it touches, such as its tools and MCP servers, and whether there is more than its code names. Beside each it says which sources told it, and when they last did.
- **For each source:** when it was read, whether in full, and which places it covered, such as an organization, a repo or a home folder. A place is kept as a hash.

It holds no evidence, such as a path, a record id or the time of an event, and no history: only the latest of each. The names are the real ones, also after a run with `--pseudonymize`.

- **How long.** An agent stays in it for as long as runs see it, and leaves it with the run that calls it gone. An agent that no run could see or check for 90 days leaves it too, but never before one more run had a chance to. No report says so: nobody knows whether that agent is gone.
- **What a source said of an agent** also leaves after 90 days in which no run could check it, such as a tool that its code does not name any more. From then on only the other sources count, and what they all stop naming reads as removed. That the source listed the agent stays, so nothing calls the agent gone while that source is not read.
- **To keep nothing,** use `--no-compare` in every run. It deletes the file, compares nothing, and the report says so. The ids, keys and first-seen dates in `state.json` stay as they are.
- **To start over,** delete `seen.json.gz`. The next run has nothing to compare with, and says so. To delete everything, delete the folder.

Only the discovery run reads and writes it. `endpoint` and `code` on their own compare nothing.

## Ids

An agent gets its id from its best key the first time it is seen, and it keeps that id when sources are added or removed. When two agents turn out to be one, the one first seen earliest keeps its id, and the report lists the other id in `aliases`. If they part again later, each gets its own id back. Machines follow the same rules.

## How it is kept safe

- **Atomic writes.** A save writes a temp file and then puts it in place of `state.json`, and so for `seen.json.gz`. A run that stops during a save leaves the old state.
- **What was seen is saved last,** after the report was written. A run that stops before that loses no news: the next run compares with the same as the one that stopped.
- **One run at a time.** A run holds a lock on `state.lock`. A second run on the same folder stops with exit code 2 and says the folder is in use. The system frees the lock when a run ends, even after a crash.
- **Owner only.** A folder the tool makes can be read by you only: mode 0700 on Linux and macOS, an access list with only your user on Windows. Every file it writes is the same: mode 0600, or that access list. On Windows that leaves out other accounts, administrators too, until they take ownership.
- **No shared folders.** On Linux and macOS, a folder that other users can write to is refused. Make it private with `chmod 700`, or use another folder. On Windows, a folder that already exists keeps its access list, so pick one that only you can write to.
- **Checked on load.** Every entry of `state.json` and `seen.json.gz` is checked when it is read. A file that is damaged, or written by a newer version, stops the run and names the file. Move it away to start fresh.

## In CI

A CI job starts with an empty folder unless you keep one. To keep ids and first-seen dates, and to be told what is new, changed or gone, cache the `--state-dir` folder between runs. The folder names people, repos and machines, so keep it as private as a report. Without a cache, each run starts fresh: ids come from keys alone, every agent is first seen on that run, and there is nothing to compare with. If your cache restores the folder so that other users can write to it, run `chmod 700` on it before the scan.
