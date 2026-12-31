# Microsoft Agent 365

Source id `agent-365`. Fills: found, identity. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real Microsoft Agent 365 account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It lists the agents Microsoft names for your tenant, through Microsoft Graph, from two places: the Agent 365 registry (every agent available in the tenant, whatever built it) and Microsoft Entra Agent ID (every agent with an agent identity). An agent both list is one record. It adds who published each agent, the channels it reaches, its status, and its agent identity. The owners the registry names for an agent, and the owners and sponsors of its agent identity, are tied to the agent as people (Owner).

The status is the registry's own category when it gives one: `blocked`, `not-activated`, `draft`, `unavailable` or `available`. Else it comes from whether the package is blocked and who it is available to. A package with a pending request and nothing higher reads as `pending`. An agent made of several packages reads as blocked first, then available, then the rest.

One of those people is shown as the agent's owner, as "from the agent registry" and not confirmed:

- An owner, in the registry or in Microsoft Entra, comes first. With several owners, it is the first address in alphabetical order.
- A sponsor is used only when no owner was read, by the same order.
- Another source can come before both, such as a person's own consent to the same app in Entra.
- With nobody named, an agent only this source saw has no owner when the source was read in full, and its owner is not checked otherwise.
- The report names people, not groups. An agent that a group owns or sponsors, with no person named, has its owner not checked.

The agent's observations in `report.json` keep up to 10 of these people, owners before sponsors, with `person_roles` saying which each one is.

This source knows where an agent runs, which is level 2 of its isolation readiness, only when the agent was built with Copilot Studio or Microsoft 365 Copilot Agent Builder, or is one of Microsoft's own. The registry and Entra Agent ID list agents wherever they run, so any other agent stays at level 1, Found, unless another source shows where it runs. For some agents the registry gives a place they are made for instead, such as `teams` or `web`. That does not count.

This connector runs in phase 2. It needs the `copilot-studio` connector to run first in the same run, and it reads the Copilot Studio agent ids that connector found. A registry agent whose bot `copilot-studio` found takes that record. A registry agent built with Copilot Studio that `copilot-studio` did not find waits, while `copilot-studio` read in this run (see What it cannot see). Without `copilot-studio` in the run, such agents keep a record of their own from this connector.

## What it reads

- `POST /{id}/oauth2/v2.0/token`: gets an app-only Graph token. Sent only with a client secret.
- `GET /v1.0/servicePrincipals/microsoft.graph.agentIdentity`: the agent identities. It keeps `id`, `appId`, `displayName`, `agentIdentityBlueprintId`, `accountEnabled` and `disabledByMicrosoftStatus`.
- `GET /v1.0/servicePrincipals/{id}/microsoft.graph.agentIdentity/owners` and `.../sponsors`: who owns or sponsors each identity. It keeps users, by `mail` or `userPrincipalName`, and whether a group is among them.
- `GET /v1.0/copilot/admin/catalog/packages`: the registry's packages. It keeps `id`, `displayName`, `type`, `isBlocked`, `supportedHosts`, `elementTypes`, `platform`, `version`, `manifestId`, `agentIdentityId`, `availableTo`, `requestStatus`, `governanceMetadata`, `catalogStatus` and `owners`, and only for packages that are agents. It asks Graph to name every `catalogStatus` (`Prefer: include-unknown-enum-members`).
- `GET /v1.0/copilot/admin/catalog/packages/{id}`: the details of an agent package that can name a bot, or whose list entry named no owner. It keeps only bot ids, `owners` and `catalogStatus`.
- `GET /v1.0/users/{id}`: each user the registry names as an owner, once. It keeps only `mail` or `userPrincipalName`.

It never keeps an agent's description, instructions, conversation starters or element definitions, though the registry offers them.

## Set it up

You need a Microsoft 365 tenant, with Microsoft Agent 365 for its registry. Without the registry, agents are read from Entra Agent ID alone.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| `tenant_id` | `TRUSTABL_AGENT_365_TENANT_ID` | with the client secret | The tenant id, a GUID. |
| `client_id` | `TRUSTABL_AGENT_365_CLIENT_ID` | with the client secret | The app registration's client id. |
| `client_secret` | `TRUSTABL_AGENT_365_CLIENT_SECRET` | with the client secret | The app registration's client secret. |
| `access_token` | `TRUSTABL_AGENT_365_ACCESS_TOKEN` | with the access token | A Microsoft Graph access token. |

Prefer the client secret, because the code asks the app for its own permissions. An access token is used as given and carries only the rights of the person it was issued to. With an access token, the tenant id is optional.

Detection looks first for `TRUSTABL_ENTRA_TENANT_ID`, `TRUSTABL_ENTRA_CLIENT_ID` and `TRUSTABL_ENTRA_CLIENT_SECRET`, all three, shared with `copilot-studio`. Otherwise it runs `az account get-access-token --resource https://graph.microsoft.com` and borrows that token and its tenant. Detection never calls Microsoft. A credential borrowed from the Azure CLI is used under `--yes` or in CI only when you name the source with `--only agent-365`. Run `trustabl-discover connect agent-365` to store a credential in the OS keychain.

It reads Microsoft's public cloud only. A login of the Azure CLI is not used when the CLI is set up for another cloud, such as the US government or the China one. `az cloud show` prints which one it is. `doctor` says so, and so does a run that names the source or asks for its credential. Do not give it a credential of a tenant in another cloud either: it would be sent to the sign-in server of the public one.

## Least permissions

Microsoft Graph application permissions on the app registration:

- `CopilotPackages.Read.All` (the registry)
- `AgentIdentity.Read.All` (agent identities, owners and sponsors)
- `User.ReadBasic.All` (the addresses of owners and sponsors: without it Graph gives no mail or user name for a person)

The connector only reads. Microsoft documents only `AgentIdentity.ReadWrite.All` for reading sponsors. A read-only app should not be given it, so sponsors may go unread (see What it cannot see). The code does not warn about a broader credential.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /{id}/oauth2/v2.0/token` | 1 with a client secret, 0 with an access token | A new one only within 2 minutes of expiry. |
| `GET /v1.0/servicePrincipals/microsoft.graph.agentIdentity` | about `I / 100` pages, at most 200 | `$top=100`. Reading stops at 1000 identities. |
| `GET .../{id}/microsoft.graph.agentIdentity/owners` | at least 1 per identity | The code sets no page size. Reads up to 100 per list, and keeps up to 10 people per agent. Not sent for the rest after a refusal. |
| `GET .../{id}/microsoft.graph.agentIdentity/sponsors` | at least 1 per identity | The code sets no page size. Not sent for the rest after a refusal. |
| `GET /v1.0/copilot/admin/catalog/packages` | 1 to 200 pages | The code sets no page size. Reading stops at 1000 agent packages. |
| `GET /v1.0/copilot/admin/catalog/packages/{id}` | 1 per agent package whose element types include a bot or custom engine agent, or whose list entry named no owner | At most 1000. |
| `GET /v1.0/users/{id}` | 1 per distinct user the registry names as an owner | At most 1000. Not sent for the rest after a refusal. |

Total, with a client secret: at least `1 + ceil(I / 100) + 2 * I + PP + D + U` (an owners or sponsors list of more than one page adds pages), where I is the number of agent identities (at most 1000), PP is the registry's pages (at most 200), D is the number of agent packages whose details are read (at most 1000) and U is the number of distinct owners in the registry (at most 1000). Eight reads run at once. This connector declares no request budget, so `entra-login` and `graph` each get the default of 10,000 requests per run.

## Audit events

Each run requests a token (with a client secret) and then lists and reads, in Microsoft Graph. It sends no write. Whether Microsoft records these reads in its own audit log is not verified. Check your Microsoft audit log after a first run.

## What it cannot see

- `agent-365-unlicensed`: the registry refused, because the tenant has no Microsoft Agent 365 licence (it comes with Microsoft 365 E7), the app lacks `CopilotPackages.Read.All`, or the cloud does not offer it. Agents are then read from Entra Agent ID alone.
- `agent-365-unread`: the registry failed this run for another reason.
- `package-details-unread`: a package's details failed, so its bot, and with it its Copilot Studio record, and the owners the registry names for it are unknown this run.
- `agent-identities-unread`: Entra Agent ID refused (no `AgentIdentity.Read.All`) or failed this run.
- `agents-without-identity`: an agent with no Entra agent identity, for which the registry names no owner either, has no owner this source can name. None of the agents without one is seen at all while the registry is unread.
- `people-without-address`: an owner or a sponsor could not be turned into an address, usually because the app lacks `User.ReadBasic.All`, so that person is not named.
- `registry-entries-unknown`: the registry listed an entry of a kind this source does not know, so it is not shown.
- `registry-tools`: the registry lists MCP servers and skills only when a filter asks for them, and this source does not. Every run has this gap.
- `owners-unread` and `sponsors-unread`: an identity's owners or sponsors could not be read. A read-only app usually cannot read sponsors, so an agent with only a sponsor then has its owner not checked. When the owners could not be read, a sponsor may be shown in an owner's place.
- `copilot-studio-agents-pending`: registry agents built with Copilot Studio that the `copilot-studio` connector did not find. They join its records once it does.
- `copilot-studio-agents-ambiguous`: a registry agent names a bot that `copilot-studio` found in more than one environment, so the join would be a guess. The registry agent keeps its own record.
- `entries-unreadable`: an entry Graph sent, or an owner named in one, that could not be read at all.
- `agents-over-limit`: more agents, identities or owners than one run reads.

A value the report format refuses is left out, and the report says so (`values-left-out`). A run fails only when the token is refused, or when neither source could be read for a reason other than a refusal. A refused read becomes a gap.

## Feedback

Run `trustabl-discover feedback agent-365`. It writes `./trustabl-discover-feedback/agent-365-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
