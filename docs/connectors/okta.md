# Okta

Source id `okta`. Fills: found, identity, access. Mode: incremental.

**Live-tested on 2026-12-18 against a free Okta org (the Integrator Free plan).** The live check used an API service app with a private key, only the scopes `okta.logs.read` and `okta.apps.read`, and the Read-only Administrator role. The org had an OIDC app labeled Claude and a custom authorization server where one person had consented to one scope. The run got a token (3 requests, the DPoP steps described below), read the apps (1 request) and the System Log (1 request, newest first), all answered 200, and found one agent: Claude, with its owner from the consent and the scope. It read the single sign-on events of Okta's own apps and dropped them, as the bundle does not name them. The live check found one bug, fixed before this banner: Okta logs a consent with an empty client id and names the app in the detail entry of the consent's grant target, so every real consent was dropped. It also checked what Okta answers when a token lacks one of the two scopes or both, using tokens requested for that, without changing the app's grants (see Least permissions). It did not cover the sign-in of an agent app (the one OIDC sign-in made in the org was logged as an authorization code request, not as single sign-on: see What it cannot see), the `app.oauth2.consent.grant` event (the org had none), an API token, or Detect. Its tests also run against a fake server built from the vendor's documented API. If you run it on another plan, please [send feedback](#feedback).

It reads your Okta org for personal agents. It finds the OAuth consents people gave to agent clients, and the sign-ins people made to agent apps that Okta logs as single sign-on (see [What it cannot see](#what-it-cannot-see)). Each agent it finds gets an Owner (the person), and a Touches entry (the consent and its scopes). It keeps an event only when the signatures bundle names the client or app as a personal agent, and only when the event names a person by address.

## What it reads

- `GET /api/v1/apps` (200 per page): the app id, label and OAuth client id, to name each client. Nothing else from an app is kept.
- `GET /api/v1/logs`: the System Log, only for the events `app.oauth2.as.consent.grant`, `app.oauth2.consent.grant` and `user.authentication.sso`. From each event it uses the time, the outcome, the actor (a person's address) and the targets. A sign-in names its app as a target. A consent has one target, the grant, which is named for its scope and holds the app's client id in its detail entry.
- `POST /oauth2/v1/token`: only with a private key. It asks Okta for an access token.

It skips events that did not succeed. It drops any event for a client or app the bundle does not name as an agent, and any event whose actor is not a person with an address (`records-left-out`). It never reads users, groups or policies.

## Set it up

You need an Okta org. Consent events exist only for custom authorization servers, which need Okta API Access Management (the Integrator Free plan has it). The System Log keeps 90 days, so a run sees the last 90 days only.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| domain | `TRUSTABL_OKTA_DOMAIN` | yes | Your org's Okta domain, such as `acme.okta.com`, in lowercase. It must end in okta.com, oktapreview.com, okta-emea.com or okta-gov.com. |
| client_id | `TRUSTABL_OKTA_CLIENT_ID` | with a private key | The client ID of the API service app. |
| key_id | `TRUSTABL_OKTA_KEY_ID` | no | The key's `kid` as Okta shows it. |
| private_key | `TRUSTABL_OKTA_PRIVATE_KEY` | with form `private_key` | The app's private key in PEM, RSA (2048 bits or more) or P-256. |
| api_token | `TRUSTABL_OKTA_API_TOKEN` | with form `api_token` | An Okta API token. |

Prefer the private key (the connector's own requirements call it recommended). It asks for only two scopes, where an API token reads with all of its administrator's access. With a private key the connector signs a client assertion and asks for a token. A new service app requires DPoP by default. In the live check Okta refused the first token request for a missing proof and the second for a missing nonce, and answered the third with a token. The connector answers each with a DPoP proof made from a key it creates for the run.

To make the service app, in the Okta admin console: Applications, Create App Integration, API Services. Under General, set Client authentication to Public key / Private key and add a public key (Okta shows its key id). Under Okta API Scopes, grant `okta.logs.read` and `okta.apps.read`. Under Admin roles, assign Read-only Administrator. The live check ran with exactly this.

Detect looks for an API token only. It reads `OKTA_CLIENT_ORGURL` with `OKTA_CLIENT_TOKEN`, then the `orgUrl` and `token` lines of `~/.okta/okta.yaml`. It uses them only when the address is an https Okta domain the connector accepts. It checks the token with one call to `GET /api/v1/users/me` and keeps nothing from the answer. It also notices Okta Verify (on macOS and Windows), an `okta` command, the `~/.okta/okta.yaml` file and `TRUSTABL_OKTA_DOMAIN` as signs. Run `trustabl-discover connect okta` to store a credential in the keychain.

## Least permissions

- Scopes: `okta.logs.read` and `okta.apps.read`.
- Role: Read-only Administrator, for the API service app.

The live check ran with exactly these two scopes and this role, and that was enough to get a token, read the apps and read the System Log.

Without `okta.apps.read` the connector still reads the log, but cannot tie a consent to an agent (gap `okta-apps`). Okta leaves a scope the app was not granted out of the token and does not refuse the token request, so the connector finds out when the read is refused. In the live check a token that lacked `okta.apps.read` was refused the apps read with HTTP 403, and a token that lacked `okta.logs.read` was refused the System Log read the same way (gap `okta-system-log`). If the app is granted neither scope, Okta refuses the token request itself (`consent_required`) and the run fails, saying the app is not granted `okta.logs.read` or `okta.apps.read` (a missing permission). An API token of a read-only administrator also works, but it reads with all of that administrator's access. The connector does not need that and does not refuse or warn on it.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /oauth2/v1/token` | 0 with an API token. 1 to 6 with a private key | A bound, not a usual count. Up to 3 tries when Okta asks for a DPoP proof or nonce. The live check sent 3. If Okta answers `invalid_scope`, a second request (up to 3 tries) asks for the log scope alone. Okta did not answer that for a scope the app was not granted, see Least permissions. |
| `GET /api/v1/apps` | 1 to 100 | One per 200 apps, so `ceil(apps / 200)`, at most 100 pages (20,000 apps). |
| `GET /api/v1/logs` | 1 to 100 | One per 1,000 matching events, newest first, sometimes plus one last page that comes back empty, at most 100 pages (100,000 events). |
| `GET /api/v1/users/me` | 0 | Sent only by Detect, once, to check a found API token. |

Total, at most: `token (0 to 6) + ceil(apps / 200) + ceil(events / 1000) + 1`, with at most 100 pages of apps and 100 of logs. The token and DPoP counts are upper bounds, not what a normal run sends. A server that asks for a DPoP nonce can add one request to an API call. Each retry of a busy answer counts as a request. The request budget for the API `okta` is 500 per pass. The page caps stop a large org: a pass reads at most 100,000 log events and 20,000 apps.

Each run reads the last 90 days of the System Log, which is all it keeps, newest first, 100 pages (100,000 events) at most, so a run that stops at the cap leaves out the oldest events, never the newest. The program keeps no cursor between runs (see [state.md](../state.md)), so every run reads the last 90 days again and reports every agent it finds there, not only those new since the last run. The connector itself can go on from a cursor, which is why its mode is incremental: in the live check, a second pass given the first pass's cursor sent 1 log request and read no event again. This release gives it none.

## Audit events

The connector requests an access token (with a private key), lists apps and reads the System Log. It sends only reads. In the live check, the System Log recorded the token requests (`app.oauth2.token.grant` and `app.oauth2.token.grant.access_token`, with the service app as the actor) and nothing for the reads of the apps or of the System Log itself. That was checked with a private key. An API token was not run, so what Okta records for one is not verified. Check your Okta audit log after a first run.

## What it cannot see

- `okta-apps`: Okta apps could not be read in full, so a consent to a client may not be tied to an agent. It is named when the credential lacks `okta.apps.read`, when the org has more than 20,000 apps, or when the read failed. App sign-ins are still read.
- `okta-system-log`: the System Log could not be read, so consents and sign-ins are not seen. Grant `okta.logs.read`. What was read before the failure is kept, and the next run reads the 90 days again.
- `okta-system-log-backlog`: the last 90 days hold more matching events than one run reads. A run reads the newest first and keeps no cursor, so the oldest events are not seen, and the next run stops the same way.
- `records-left-out`: a consent to an agent, or a sign-in to one, names no person with an address, such as the sign-in of a service account, so it is left out.
- `values-left-out`: some scopes were left out because the report does not take them.
- Sign-ins by OAuth authorization code. The connector reads `user.authentication.sso`, which the live org logged for sign-ins to Okta's own apps. Signing in to an OIDC app through its authorization endpoint was logged as an authorization code request (`app.oauth2.authorize.code`, shown as "OIDC authorization code request") and not as `user.authentication.sso`, so that sign-in is not seen. The person is still seen through the consent they gave.

## Feedback

Run `trustabl-discover feedback okta`. It writes `./trustabl-discover-feedback/okta-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
