# Microsoft Entra ID

Source id `entra`. Fills: found, identity, access. Mode: incremental.

**Untested, use at your own risk.** This connector has never run against a real Microsoft Entra ID account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads your Entra tenant through Microsoft Graph for personal agents. It looks at the delegated permissions people and admins granted to apps, and at people's sign-ins to those apps. An app becomes an agent in the report only when the signatures bundle names it as a personal agent. A grant one person gave is tied to that person (Owner). A grant an admin gave for everyone is kept once for the tenant, with no person. The connector does not read who owns the app, so the report says that agent's owner was not checked, unless another source looked for one.

## What it reads

- `POST /{tenant}/oauth2/v2.0/token`: gets an app-only Graph token. Sent only with a client secret.
- `GET /oauth2PermissionGrants`: every delegated grant. It keeps `clientId`, `consentType`, `principalId`, `resourceId` and `scope`.
- `GET /servicePrincipals/{id}`: the app behind a grant, once per app per run. It keeps `id`, `appId` and `displayName`.
- `GET /users/{id}`: the person who gave a one-person grant, once per person per run. It keeps `userPrincipalName` and `mail`, to get an address.
- `GET /auditLogs/signIns`: interactive sign-ins of the last 7 days, newest first. It keeps `createdDateTime`, `userPrincipalName`, `appId`, `appDisplayName` and the status error code.

Only sign-ins that succeeded and belong to a known agent are kept, one per person and app (the latest). It reads no other field of any answer. Graph's v1.0 sign-in log holds interactive sign-ins only. The program keeps no cursor between runs (see [state.md](../state.md)), so every run reads the last 7 days again.

## Set it up

Use one of two forms of credential.

- An app registration in the tenant with a client secret. An admin gives it the application permissions listed under Least permissions.
- A Microsoft Graph access token, such as the one `az account get-access-token --resource-type ms-graph` prints. It carries only the signed-in person's own rights, so the run reads only what that person may. It expires within the hour.

Sign-in logs need Microsoft Entra ID P1 or P2. Without either, grants are still read and the report says sign-ins were not read.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| `tenant_id` | `TRUSTABL_ENTRA_TENANT_ID` | yes | The tenant's ID (a GUID) or its primary domain, in lowercase. |
| `client_id` | `TRUSTABL_ENTRA_CLIENT_ID` | with the client secret | The app registration's Application (client) ID. |
| `client_secret` | `TRUSTABL_ENTRA_CLIENT_SECRET` | with the client secret | The app registration's client secret value. |
| `access_token` | `TRUSTABL_ENTRA_ACCESS_TOKEN` | with the access token | A Microsoft Graph access token. |

Prefer the client secret. The token reads only what one person may read and it ends within the hour.

When you set nothing, detection looks for `AZURE_TENANT_ID`, `AZURE_CLIENT_ID` and `AZURE_CLIENT_SECRET`, and then for a session of the Azure CLI (`az account get-access-token --resource-type ms-graph`). It also notices the `az` command and `~/.azure/azureProfile.json`. A credential it finds is checked with a token request and one read of `GET /organization`; nothing from the answer is kept. A credential found in the `AZURE_` variables or the Azure CLI counts as borrowed: under `--yes` or in CI it is used only when you name the source with `--only entra`. Run `trustabl-discover connect entra` to store a credential in the OS keychain.

It reads Microsoft's public cloud only. A login that is found for another cloud, such as the US government or the China one, is not used:

- **In the `AZURE_` variables**, when `AZURE_AUTHORITY_HOST`, `AZURE_ENVIRONMENT` or `AZURE_CLOUD_NAME` names another cloud, or when `AZURE_AUTHORITY_HOST` is not set and the Azure CLI is set up for another one.
- **In the Azure CLI**, when it is set up for another cloud. `az cloud show` prints which one it is.

`doctor` says why, and so does a run that names the source or asks for its credential. When nothing on the machine names another cloud, a login counts as one for the public cloud. Do not give it a credential of a tenant in another cloud either: it would be sent to the sign-in server of the public one.

## Least permissions

Microsoft Graph application permissions, granted by an admin to the app registration:

- `Directory.Read.All` (delegated grants)
- `Application.Read.All` (apps behind grants)
- `User.Read.All` (who gave a grant)
- `AuditLog.Read.All` (sign-in logs)

The connector only reads. A broader credential would add nothing it uses, and the code does not warn about one. If one permission is missing, only that read is lost (see What it cannot see).

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /{tenant}/oauth2/v2.0/token` | 1 with a client secret, 0 with an access token | Budget `entra-login`: 10 requests. |
| `GET /oauth2PermissionGrants` | 1 to 200 pages | The code sets no page size. Graph's own default is not verified. |
| `GET /servicePrincipals/{id}` | 1 per distinct app in the grants, plus 1 per distinct API of a grant to a known agent | Stops after the first failure other than "not found". |
| `GET /users/{id}` | 1 per distinct person behind a one-person grant to a known agent | Stops after the first failure other than "not found". |
| `GET /auditLogs/signIns` | 1 to 50 pages of up to 1000 | `$top=1000`. |

Total, with a client secret: `1 + G + S + U + N`, where G is at most 200, N is at most 50, and S and U depend on your tenant. Budget for `graph`: 5000 requests per run. A large tenant is stopped by 200 grant pages, 50 sign-in pages (up to 50,000 sign-ins, the newest first) and the 5000 budget.

## Audit events

Each run requests a token (with a client secret) and then lists and reads, in Microsoft Graph. It sends no write. Whether Microsoft records these reads in its own audit log is not verified. Check your Microsoft Entra audit log after a first run.

## What it cannot see

- `entra-grants`: the credential could not read delegated grants (`Directory.Read.All`) past the pages already read.
- `entra-grants-backlog`: the tenant holds more delegated grants than one run reads.
- `entra-apps`: the credential could not read all service principals (`Application.Read.All`), so a grant cannot always be tied to an agent.
- `entra-users`: the credential could not read users (`User.Read.All`), so a grant a person gave cannot be tied to them.
- `entra-sign-ins`: the credential could not read sign-in logs (`AuditLog.Read.All`).
- `entra-sign-ins-licence`: the tenant has no Microsoft Entra ID P1 or P2, so agents seen only in sign-ins are not found.
- `entra-sign-ins-backlog`: the last 7 days hold more sign-ins than one run reads. A run reads the newest first and keeps no cursor, so the oldest are not seen, and the next run stops the same way.
- `entra-non-interactive-sign-ins`: Graph's v1.0 sign-in log holds interactive sign-ins only.
- `records-left-out`: a grant to an agent, or a sign-in to one, names no person with an address the report can use, so it is left out.

A value the report format refuses is left out, and the report says so (`values-left-out`).

## Feedback

Run `trustabl-discover feedback entra`. It writes `./trustabl-discover-feedback/entra-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
