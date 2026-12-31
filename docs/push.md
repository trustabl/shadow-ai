# Push to a Trustabl Console

A run keeps its report on your machine. If your organization runs a Trustabl Console, you can also send the report there. The push is the only call the tool makes to anything Trustabl, and it happens only when you ask for it.

```
trustabl-discover --push https://console.example.com
trustabl-discover push report.json --to https://console.example.com
trustabl-discover endpoint --push https://console.example.com > report.json
trustabl-discover code --repo ./agents --push https://console.example.com
```

`push FILE --to URL` sends a report file that a run wrote. `--push URL` on the run, and on the `endpoint` and `code` commands, sends the report once it is written or printed.

## The token

The Console takes a report only with a collector token, which its operator makes. Put the token in the `TRUSTABL_COLLECTOR_TOKEN` environment variable. The tool sends it as a bearer token and never prints it. If the token is missing, or the address is not one the tool takes, the command stops before it reads anything and exits 2.

A token writes as one collector name. The run and `code` report as `discover`, and `endpoint` as `discover-endpoint`, unless `--collector NAME` says otherwise. `push` sends under the name in the file, or under `--collector NAME`. If the name differs from the token's, the Console answers 403.

## Setting up the Console

The Console needs no change for Trustabl Discover, only a token for each collector name. Its operator:

1. Makes one token per collector name, a random string of at least 32 characters, for example with `openssl rand -hex 32`.
2. Adds them to the Console's `INVENTORY_COLLECTOR_TOKENS` setting as `name=token` pairs, comma separated: `discover=<token>,discover-endpoint=<token>`.
3. Restarts the Console service. It reads `INVENTORY_COLLECTOR_TOKENS` only when it starts.

A kind of run that should keep its own coverage, such as a nightly CI scan, gets its own name and token: `--collector ci-nightly` with `ci-nightly=<token>`.

## What is sent

The report goes in schema version 1, the form every Console reads (see [report-schema.md](report-schema.md)). The tool checks it against the version 1 rules itself first, the same rules the Console applies:

- Names that version 1 keeps in lower case are lowered. A default macOS name such as `Sams-MacBook-Pro.local` is sent as `sams-macbook-pro.local`.
- Version 1 holds agents and leads only. Devices, parts, controls and the report's blocks stay in the local report.
- An agent or lead that version 1 cannot hold is left out, and each one is listed on stderr, for example `push: left out: observations[4]: evidence.kind is not a known value`.
- If every agent and lead is left out, nothing is sent and the push fails. An empty report would read as a machine with nothing on it.

With `--pseudonymize`, the run, `endpoint` and `code` send stand-ins for the names of people, accounts and machines. The collector name goes as it is, because the token belongs to it. A Console keeps a stand-in like any other name, so send it either reports with stand-ins or reports without. `push` itself sends a file as it is. See [pseudonymize.md](pseudonymize.md).

The address must be https. Plain http is taken only for this machine (`localhost`, `127.0.0.1` or `::1`). An address with a user name, a password, a query or a fragment is refused. The tool adds the collector route (`/api/collect/inventory/observations`) to the address, unless the address already ends with it.

## Parts

One request holds at most 1,000 observations and 2 MiB. A larger report goes in parts, each with the report's own fields: collector, time, machine and gaps. The parts are sent in turn. When the Console refuses every observation in a part, it keeps nothing of that part, and the push goes on with the next one, so the outcome is the one a single request would have had. If a part fails in any other way, the push stops there and says how many parts the Console took. Sending the whole report again is safe: the Console counts what it already holds as a repeat.

## Retries

A part is sent again when the Console, or a proxy in front of it, answers 429, 502, 503 or 504, or when the connection fails. It gets up to 5 tries, with waits of 1, 2, 4 and 8 seconds, or what a `Retry-After` header in seconds asks, held to 1 to 60 seconds. A refusal (400, 401, 403, 412 or 413) is never sent again, and neither is a 500. Redirects are not followed. A certificate the tool does not accept stops the push at once, with no retry.

## What it prints

On success, one line: `The Console accepted the report: 12 agents, 3 with no owner.` `push` prints it on stdout, and so does the run, after its summary. `endpoint --push` and `code --push` print it on stderr, because stdout holds the report. `endpoint` prints it before its summary line, which stays the last line.

The line counts the agents the Console took. A version 2 report lists its agents, and an agent has no owner when its entry names none. A version 1 report has no such list, so each agent fingerprint counts once, with no owner when none of its observations names a person. Leads are not agents.

Anything the Console refuses is listed by observation, field and reason, never by value:

```
push: refused by the Console: observations[7]: observed_at is in the future
```

`observations[N]` is the observation's place in the report as it was printed or written, counting from 0.

A failed push is explained in one line on stderr. No message holds the token, a value from the report, or the text of the Console's answer.

| Answer | Meaning | Exit |
|---|---|---|
| 200 | The Console took the report. | 0 |
| 207 | The Console took the report but refused some observations. Each is listed. | 0 |
| 200 or 207 without the Console's counts | Something else answered, such as a sign-in page or a proxy, so the push cannot tell what was stored. | 6 |
| 400 | The Console refused the report whole, or every observation in it. A refused report time usually means this machine's clock is wrong. | 6 |
| 401 | The Console did not take the token. | 6 |
| 403 | The token writes under another collector name. | 6 |
| 404, 405 | No collector route answered at that address. | 6 |
| 412 | The Console's collector route is off: it has no collector tokens yet. | 6 |
| 413 | A part was too large, most likely for a proxy in front of the Console. | 6 |
| 429, 502, 503, 504, no answer | Busy or unreachable after 5 tries. | 6 |
| A redirect | Not followed. Use the address it points to. | 6 |

## Exit codes

- `push`: 0 the Console took the report, 2 bad usage or a file that is not a report, 6 the push failed.
- The run with `--push`: 6 when the push failed and no earlier code applies. Codes are checked in the order 2, 5, 4, 6 (see [run.md](run.md)).
- `endpoint --push` and `code --push`: 6 when the push failed. For `endpoint`, a partial scan still exits 5: codes are checked in the order 2, 3, 5, 6.

## Report files from Windows

`push` reads UTF-8 with or without a byte order mark, and UTF-16 with a byte order mark, which is what Windows PowerShell's `>` writes. A file larger than 256 MiB is refused.

## Known limits

These hold until the Console reads schema version 2.

- The Console keeps one coverage row per collector, and each push overwrites its gaps and its refused count.
- So an endpoint report is sent with one fixed `not_covered` list, the same from every machine: everything this release does not read, on any operating system (`browser_builtin_ai`, `jetbrains_bundled`, `other_browsers`, `other_editors`, `parts.claude-claude.ai-connectors`, `parts.claude-session-plugins`, `parts.codex-plugins`, `parts.codex-rules`, `parts.cursor-marketplace-plugins`, `parts.cursor-run-mode`, `parts.cursor-user-rules`, `parts.github-copilot-editor-policies`, `parts.github-copilot-saved-approvals`, `parts.github-copilot-settings-in-other-editors`, `safari_extensions`, `wsl`), plus `signatures_stale` when the detection data is old. A machine's own gaps, such as a denied read, an account it could not read or the name of a WSL distribution, stay in its local report and in the summary line on stderr, which an MDM keeps in its script log.
- For a report sent in parts, the refused count the Console shows is the last part's, so it can be lower than the total. `push` lists every part's refusals itself.
- Runs of different kinds under one collector name overwrite each other's gaps. Give each kind its own name and token.
- Devices, parts, controls and the report's blocks are not sent, because version 1 holds agents and leads only.
