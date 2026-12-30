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
- Where the newest JSON report is, so that [`mcp`](mcp-server.md) can answer from it.

- The key of [`--pseudonymize`](pseudonymize.md), only when the OS keychain cannot hold it.

It keeps no observations, no credentials and no cursors. Credentials stay in the OS keychain or in environment variables.

With no cursor, every run reads each source in full, as far back as the source goes: the last 90 days of the Okta System Log, the last 7 days of Entra sign-ins, and the last 180 days of the Google Workspace and Slack audit logs. A report holds everything its run read, not only what is new since the last run. A connector whose page says `Mode: incremental` can go on from a cursor, but this release gives it none. A cap that one run reaches, the next run reaches again. Those logs are read newest first, so a run that stops at a cap leaves out the oldest entries. Each connector page says what a run reads.

The folder holds `state.json`, the state itself, `state.lock`, the lock below, and `last-report.json`, the path of the newest JSON report. After a run with `--pseudonymize` and no key in a variable there is also `pseudonym.key`: it holds the key, or says that the key is in the OS keychain. A `feedback` folder in it keeps one small record per connector that has run: what its last pass sent (methods, path templates, statuses, retries, page counts, error codes and times), never a header, body, token, host or record id. `trustabl-discover feedback ID` reads that record to write its log file. A run writes it for every connector that reached its source. Nothing in the folder expires yet.

## Ids

An agent gets its id from its best key the first time it is seen, and it keeps that id when sources are added or removed. When two agents turn out to be one, the one first seen earliest keeps its id, and the report lists the other id in `aliases`. If they part again later, each gets its own id back. Machines follow the same rules.

## How it is kept safe

- **Atomic writes.** A save writes a temp file and then puts it in place of `state.json`. A run that stops during a save leaves the old state.
- **One run at a time.** A run holds a lock on `state.lock`. A second run on the same folder stops with exit code 2 and says the folder is in use. The system frees the lock when a run ends, even after a crash.
- **Owner only.** A folder the tool makes can be read by you only: mode 0700 on Linux and macOS, an access list with only your user on Windows. Every file it writes is the same: mode 0600, or that access list. On Windows that leaves out other accounts, administrators too, until they take ownership.
- **No shared folders.** On Linux and macOS, a folder that other users can write to is refused. Make it private with `chmod 700`, or use another folder. On Windows, a folder that already exists keeps its access list, so pick one that only you can write to.
- **Checked on load.** Every entry of `state.json` is checked when it is read. A file that is damaged, or written by a newer version, stops the run and names the file. Move it away to start fresh.

## In CI

A CI job starts with an empty folder unless you keep one. To keep ids and first-seen dates, cache the `--state-dir` folder between runs. Without a cache, each run starts fresh: ids come from keys alone, and every agent is first seen on that run. If your cache restores the folder so that other users can write to it, run `chmod 700` on it before the scan.
