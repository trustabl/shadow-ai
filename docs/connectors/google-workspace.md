# Google Workspace

Source id `google-workspace`. Fills: found, identity, access. Mode: incremental.

**Untested, use at your own risk.** This connector has never run against a real Google Workspace account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads your Google Workspace domain for personal agents: the OAuth tokens people granted to agent apps. It finds each agent from a person's current grants and from the token audit log, and gives it an Owner (the person) and a Touches entry (the grant and its scopes). It keeps a grant only when the signatures bundle names the client as a personal agent and the grant is tied to a person's address.

## What it reads

- `GET /admin/directory/v1/users` (500 per page, basic projection, ordered by email): the person's id, primary email and whether they are suspended. Suspended people are skipped.
- `GET /admin/directory/v1/users/{id}/tokens`: one person's current grants. It uses the client id, display text and scopes. A 404 for one person is read as no grants.
- `GET /admin/reports/v1/activity/users/all/applications/token` (1,000 per page, `authorize` events only): the time, the actor's email, and the `client_id`, `app_name` and `scope` parameters. A grant event is history. Whether the grant is still in place is for the tokens read to say.
- `POST /token` on Google's OAuth server: access tokens for the service account.

It drops every grant or event for a client the bundle does not name as an agent. It never reads mail, files or calendars.

## Set it up

You need a Google Cloud project with the Admin SDK API enabled, and a service account with a JSON key. In the Google Admin console, give that service account domain-wide delegation of three scopes (see below). Then name an admin for it to act as. That admin must be allowed to read users, their security settings and the audit log.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| admin_email | `TRUSTABL_GOOGLE_WORKSPACE_ADMIN_EMAIL` | yes | The address of the admin the service account acts as, in lowercase. |
| customer | `TRUSTABL_GOOGLE_WORKSPACE_CUSTOMER` | no | `my_customer` (the default) or the account's customer ID. |
| service_account_key | `TRUSTABL_GOOGLE_WORKSPACE_SERVICE_ACCOUNT_KEY` | yes | The service account's JSON key file, as Google downloads it, with an RSA private key. |

The connector never uses the `token_uri` in a key file. The token endpoint is always Google's.

Detect finds a key only: the file named by `GOOGLE_APPLICATION_CREDENTIALS`, else gcloud's `application_default_credentials.json` (in `CLOUDSDK_CONFIG` or the default gcloud folder). It uses a file only when it is a service account key, so a person's own credentials file is passed over. It returns no admin address: you give that. With a client it checks the key with one token request for the service account itself, and keeps nothing from the answer. It also notices `gcloud` and gcloud's default configuration file as signs. Run `trustabl-discover connect google-workspace` to store a credential in the keychain.

## Least permissions

Delegate exactly these three scopes:

- `https://www.googleapis.com/auth/admin.directory.user.readonly`
- `https://www.googleapis.com/auth/admin.directory.user.security`
- `https://www.googleapis.com/auth/admin.reports.audit.readonly`

The connector asks for nothing broader and sends only reads. Whether Google treats `admin.directory.user.security` as read-only is not verified here. The connector does not refuse or warn on a broader delegation, but it does not need one.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /token` | 2 | One for the user and token scopes, one for the audit scope. A refusal is not retried except a busy answer. |
| `GET /admin/directory/v1/users` | 1 to 2 | Pages of up to 500 until 1,000 people are read or the list ends, more if Google sends fewer per page. |
| `GET /admin/directory/v1/users/{id}/tokens` | up to 1,000 | One per person who is not suspended, in the first 1,000 read (suspended people count toward the 1,000). |
| `GET /admin/reports/v1/activity/users/all/applications/token` | 1 to 200 | At least one per 7-day window (about 26 in a run), 1,000 events per page, 200 pages at most per run. |

Total: `2 + user pages + people + report pages`, so at most about 1,204 requests with the caps and full pages. A busy answer that is tried again counts as a request. The request budgets are 10 for the API `google-oauth` and 1,500 for `google-admin` per pass. The caps that stop a large domain: 1,000 people per run and 200 report pages per run.

Each run reads the last 180 days of the audit log (as far as Google answers), one 7-day window at a time, newest first, and reads people from the top of the list, in email order. The program keeps no cursor between runs (see [state.md](../state.md)), so every run reads the same 180 days and starts with the same people. In a domain of more than 1,000 people, every run reads the same first 1,000, and the grants of the rest are seen only through the audit log.

## Audit events

The connector requests access tokens as the admin it acts as, lists users, reads each person's tokens and reads the token audit log. It sends only reads. Whether Google records these reads in its own audit log is not verified. Check your Google Workspace audit log after a first run.

## What it cannot see

- `google-workspace-tokens`: people's tokens were not read, or not after the point where the list of people failed. When the reason is `missing_permission`, grant delegation of the user and security scopes, and act as an admin who may read users' security settings. When it is `rate_limited`, run again later. Also named when the Admin SDK API is not enabled.
- `google-workspace-tokens-partial`: some people's tokens were not read, because the admin may not read them (a super admin's, say), because of a read failure such as Google's rate limit, or because the request budget ran out. The next run reads the list again from the top.
- `google-workspace-token-sweep`: grants are read for 1,000 people a run, and this run did not reach everyone. The next run starts again from the top of the list, so it leaves out the same people.
- `google-workspace-reports`: the token audit log could not be read. When the reason is `missing_permission`, grant delegation of the audit scope, and act as an admin who may read reports. When it is `rate_limited`, run again later.
- `google-workspace-studio`: agents and flows made in Google Workspace Studio are not read. Always named. Google logs what they do in a log of its own, apart from the grants of apps.
- `google-workspace-reports-backlog`: the audit log holds more grants than one run reads. A run reads the newest week first and keeps no cursor, so the oldest weeks are not seen, and the next run stops the same way.
- `records-left-out`: a grant to an agent names no person with an address the report can use, so it is left out.
- `values-left-out`: some scopes of a grant were left out because the report does not take them.

## Feedback

Run `trustabl-discover feedback google-workspace`. It writes `./trustabl-discover-feedback/google-workspace-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
