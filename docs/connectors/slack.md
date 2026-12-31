# Slack

Source id `slack`. Fills: access. Mode: incremental.

**Untested, use at your own risk.** This connector has never run against a real Slack account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads a Slack Enterprise organization for personal agents. It adds to your agents what they touch: the apps your organization approved, and the app installs in the audit log (who installed which app, with which scopes). What it records counts as access only, but a run lists each personal agent it recognises among those apps, even when Slack is the only source: an install with the person who made it, and an approved app as approved for the organization. An approved app is recorded as the organization's own record and claims no grant, because approved is not installed. An install is a grant of the person who made it, unless the app was uninstalled after it, in the entries read in the same run.

## What it reads

- `GET /auth.test` on the Web API: the id of your Enterprise organization, which the list of approved apps is asked for. If Slack names none, the list is asked for without it.
- `GET /admin.apps.approved.list` on the Web API (1,000 per page): the app id and name of each app approved for the whole organization. It is read twice, because Slack leaves certified apps out unless they are asked for, and then lists only those (`certified=true`). An app that comes twice is reported once.
- `GET /logs` on the Audit Logs API (1,000 per page): the actions `app_installed`, `app_scopes_expanded`, `app_resources_added` and `app_uninstalled`. It uses the time, the action, the actor's email, the app's id, name, scopes and bot scopes (reported together as its scopes), and the type and id of the place it happened (a workspace or the organization). An uninstall in one workspace removes the earlier installs in that workspace only. An uninstall of the organization, or one with no place, removes them everywhere.

It keeps only apps the signatures bundle names as personal agents. An install with no usable person address is left out (`records-left-out`). It reads no messages, channels or files.

## Set it up

Both APIs belong to Slack's Enterprise plan (Enterprise Grid). On a lower plan there is no API that lists apps by name, so the connector reads nothing and the report says why, as a gap, rather than reading as no agents. You need a user token of the Enterprise organization's Owner, from an app installed on the whole organization.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| token | `TRUSTABL_SLACK_TOKEN` | yes | A Slack user token of the org's Owner, in the form `xoxp-<token>` (or the rotating `xoxe.xoxp-` or `xoxe-` form). |

Detect finds nothing of its own, because no vendor variable or command line tool holds an Enterprise token. It notices the Slack app and `TRUSTABL_SLACK_TOKEN` as signs. Run `trustabl-discover connect slack` to store the token in the keychain.

## Least permissions

- `auditlogs:read`, for the audit log. It takes an org Owner's token.
- `admin.apps:read`, for the approved apps. It takes an org admin's token.

`auth.test` needs no scope. The connector needs nothing else. It does not refuse or warn on a token with more scopes, and it sends only reads.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /auth.test` | 1 | The id of the organization. |
| `GET /admin.apps.approved.list` | 1 to 50 | One per 1,000 apps, read without and with certified apps, so 2 at least when both answer. 50 pages at most for both together. |
| `GET /logs` | 1 to 50 | One per 1,000 matching entries, 50 pages at most. |

There is no token request. Total: 1, plus `ceil(apps / 1000)` for each of the two approved listings (at least 1 each), plus `ceil(entries / 1000)`, at most 101. A busy answer that is tried again counts as a request. The request budget is 100 for the API `slack-api` and 100 for `slack-audit` per pass. The page cap of 50 per source stops a large organization.

Each run reads the last 180 days of the audit log, newest first, up to the page cap. The program keeps no cursor between runs (see [state.md](../state.md)), so every run reads the same 180 days again.

## Audit events

The connector lists approved apps and reads the audit log with the Owner's token. It sends only reads. Whether Slack records these reads in its own audit log is not verified. Check your Slack audit log after a first run.

## What it cannot see

- `slack-approved-apps`: the approved apps could not be read. It needs the Enterprise plan and an org admin's token with `admin.apps:read`, installed on the whole organization. It is also named when the organization approved more apps than 50 pages of 1,000 hold, counting both listings.
- `slack-audit-logs`: the audit log could not be read. It needs the Enterprise plan and an org Owner's token with `auditlogs:read`, installed on the whole organization.
- `slack-audit-logs-backlog`: the audit log holds more app installs than one run reads, so the rest are not seen, and the next run stops the same way.
- `slack-workspace-approvals`: apps that only one workspace approved, not the whole organization, are not read. Named by every run.
- `slack-ai-activity`: what AI apps do through Slack's own MCP server, the MCP servers that Slack manages, and Agentforce agents in Slack are not read. Named by every run.
- `records-left-out`: an install of an agent names no person with an address the report can use, so it is left out.
- `values-left-out`: some scopes were left out because the report cannot hold them.

A refusal of the token itself (such as `invalid_auth` or `token_revoked`) fails the pass instead of becoming a gap. The gap's reason code is `not_licensed`, `missing_permission`, `limit_reached`, `budget_spent` (the request budget ran out) or `provider_error`.

## Feedback

Run `trustabl-discover feedback slack`. It writes `./trustabl-discover-feedback/slack-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
