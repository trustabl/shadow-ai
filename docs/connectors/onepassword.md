# 1Password

Source id `onepassword`. Fills: found, identity, access. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real 1Password account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback). [What to check first](#what-to-check-first) lists what a first run would settle.

It reads 1Password Device Trust, once named Kolide, through its API at `https://api.kolide.com`. It does not read vaults or passwords. Its AI Insights list the AI apps people use on managed machines, who uses each one, what the company decided about it, and the MCP servers set up in it. The connector turns that into agents:

- **An app with an MCP server** is an agent on the machine the server is set up on, with the server's name as a touch. The person the machine is registered to is its owner.
- **A person's use of an app** is an agent of that person, on no machine, because 1Password does not say which machine it was. The connector never guesses one from the person's machines.
- **Use through a browser** is the use of a website. It is never reported as an agent installed on a machine.

A machine and a person that another source also found stay one machine and one person. A machine joins by its serial or its hardware UUID, and a person by address.

## What it reads

- `GET /insights/ai/apps` (100 per page): each AI app's id, name, status, counts of people and use, and last use.
- `GET /insights/ai/apps/{app}/person_usages`: for each app in use, who used it, the counts, the last use and the tools it was used through.
- `GET /insights/ai/integrations`: each MCP server's name and its count of connections.
- `GET /insights/ai/integrations/{server}/connections`: for each server in use, the app, the tool, the machine and the person it is set up for, and when it was last seen.
- `GET /people`: each person's id and address.
- `GET /devices`: each machine's id, name, type, operating system, serial, hardware UUID, last seen time and the person it is registered to.
- `GET /whoami`: only when AI Insights answers 401, to tell a refused key from a feature the account does not have.

**How an app is named.** An app is matched by its whole name to the products in the detection data, together with how it was used: Claude on the command line is Claude Code. An app the detection data does not know is still an AI app to 1Password, so it is listed under the name 1Password gives it, with a confidence of 60. A match has at most 85.

**The company's mark.** Each app is marked discovered, accepted, rejected or ignored in 1Password. The report keeps the mark as the status of the record. It says what was decided, not what is blocked: a rejected app is held back only by a separate check that an admin turns on and sets to block. So the mark is never reported as a control. When two apps hold one tool, as Claude and Claude Code can, the tool shows the mark that asks for the most attention: rejected, then discovered, then accepted.

**What is never kept.** The path and the repository of a project, the notes and the picture of a machine, the names and usernames of people, and how many secrets lie on a disk are not read into the report. The serial and the hardware UUID are kept only as hashes. An MCP server whose name is an address is kept by its host alone, and one whose name is a path on a machine is left out.

## Set it up

You need 1Password Device Trust on a plan with AI Insights: Device Trust Connect or Unified Access Pro. AI Insights must be turned on, under Insights, Enable AI tool insights. 1Password then collects four kinds of data, which are listed in Settings, Device Data Collection.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| api_key | `TRUSTABL_ONEPASSWORD_API_KEY` | yes | A Device Trust API key. It has a prefix, a version and a secret, such as `k2sk_v1_<secret>`. |

To make the key, sign in to Device Trust as an admin with Full Access. Open your profile, then Settings, Developers, API Keys, and choose Create New Key. Give it a name and the admin who answers for it.

Detect finds nothing of its own, because no 1Password variable or command line tool holds a Device Trust key. It notices the Kolide app and `TRUSTABL_ONEPASSWORD_API_KEY` as signs. The 1Password app is not taken as a sign, because most people who have it use it for passwords only. Run `trustabl-discover connect onepassword` to store the key in the keychain.

## Least permissions

A key with no write permission. 1Password gives a new key read access only, and a write permission is added by hand. The connector sends only reads and needs none. It does not refuse or warn on a key that can write.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /insights/ai/apps` | `ceil(apps / 100)`, at least 1 | |
| `GET /insights/ai/apps/{app}/person_usages` | 1 per app in use | One more for each further 100 people of an app. |
| `GET /insights/ai/integrations` | `ceil(servers / 100)`, at least 1 | |
| `GET /insights/ai/integrations/{server}/connections` | 1 per server in use | One more for each further 100 connections of a server. |
| `GET /people` | `ceil(people / 100)` | Not sent when there is no app and no server. |
| `GET /devices` | `ceil(machines / 100)` | Not sent when there is no app and no server. |
| `GET /whoami` | 0 or 1 | Only when AI Insights answers 401. |

The request budgets per pass are 1,000 for apps and their people (`onepassword-apps`), 1,000 for MCP servers and their connections (`onepassword-mcp`), 300 for people (`onepassword-people`, which is 30,000 people) and 300 for machines (`onepassword-machines`, which is 30,000 machines). Each retry of a busy answer counts as a request.

1Password allows 270 requests a minute, and answers 429 with a time to wait above that. The connector waits as it is told. A pass stops at 10 minutes, so a very large account may be read in part, and the gaps say which part. The lists of people and machines are read before the many small ones, so that what was found can be named.

Each run reads everything again (snapshot). It keeps no cursor.

## Audit events

The connector sends the key on each request, and it sends only reads. Whether 1Password records these reads in its own audit log is not verified. Check your Device Trust audit log after a first run.

## What it cannot see

In every run:

- `use-not-collected`: use that 1Password never collects. That is an app missing from its own list of AI apps, private browsing, browser history that was cleared, a machine without Device Trust, and data the account has turned off.
- `app-use-names-no-machine`: the use of an app names a person and no machine. Only an app with an MCP server is tied to a machine.
- `ignored-apps`: 1Password leaves out the use of an app marked ignored.
- `surfaces-past-ten`: for each person and app, 1Password lists only the ten tools used most.

In a run where a part could not be read:

- `ai-insights-refused`: AI Insights was refused as a whole. The plan does not include it, the account has it turned off, or the key may not read it (reason `not_licensed`).
- `ai-insights-off`: AI Insights is not turned on, or has collected nothing yet (reason `not_licensed`).
- `ai-apps` and `ai-mcp-servers`: the list of apps, or of MCP servers, could not be read in full.
- `ai-app-people` and `ai-mcp-connections`: who uses some apps, or where some servers are set up, could not be read. After three failures in a row the rest are not tried.
- `registered-people` and `registered-machines`: the list of people, or of machines, could not be read in full, so some of what was found names no one, or no machine.
- `values-left-out`: an MCP server has a name the report does not take.

A refusal of AI Insights ends as a failed source with one of the first two gaps, never as no agents. A key that 1Password does not accept at all fails the run of this source with `credential_refused`.

An agent's touches read "not checked" when 1Password names no MCP server for it, because it reads neither an agent's tools nor what a person granted it.

## What to check first

The address and every path above were asked for on 2026-12-30 with no key. Each one exists and wants a key, also for an MCP server whose name holds a slash, a dot or a space. Nothing past that was seen in a real answer, so these are not verified:

- the names and ids of apps, such as whether Claude Code is an app of its own or a tool of Claude;
- the words that name the tool of an MCP connection;
- that a plan without AI Insights answers 403, one with it turned off 400, and a key without the permission 401 or 403;
- that a machine's name is its hostname, as other sources give it;
- whether a server that is turned off is listed;
- how long a large company takes at 270 requests a minute.

## Feedback

Run `trustabl-discover feedback onepassword`. It writes `./trustabl-discover-feedback/onepassword-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
