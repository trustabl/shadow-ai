# Salesforce Agentforce

Source id `agentforce`. Fills: found, access. Mode: snapshot.

**Live-tested on 2026-12-17 against a free Salesforce Developer Edition org.** The org held one active Agentforce agent with five subagents, an Apex action, and an action that reaches an outside system through an External Service and a Named Credential. The connector signed in with the client credentials flow of an External Client App, run as a user with the Salesforce license, the Read Only profile and one permission set holding only View Setup and Configuration, and that user could read every object the connector asks for. It listed the one agent with its two actions and the named credential as its connector, and named the one gap it always names. It sent 8 requests, all answered 200, which matches the Footprint table below. With the older of the agent's two versions active, it read that version's one action and nothing from the newer one. With no version active, it read the newest. It covered the client credentials form on one org only: the access token form, the Salesforce CLI session, a sandbox or a production org, an org with more than one agent, an action that reaches an MCP server and a data library were not run. The live check also found three bugs, fixed before this banner: the planner's version link was asked of the wrong API, so every org got an error; a named credential made the new way was never found; and an action built in Agentforce Builder was shown by a record id instead of its system. Its tests also run against a fake server built from the vendor's documented API. If you run it on another org, please [send feedback](#feedback).

It lists the Agentforce agents in one Salesforce org. For each agent it adds the actions the agent can take, the outside systems those actions reach (a named credential, an external service or an MCP server), and whether an action reads a data library. Salesforce has no endpoint that lists agents, so the connector reads the objects that describe them.

## What it reads

All calls are reads. The first three use SOQL through the REST API. The rest use the Tooling API.

- `POST /services/oauth2/token` (client credentials form only): asks for an access token. It keeps the token, the instance address and the org id. The token lives for the run only.
- `GET /services/data/{version}/query`:
  - `BotDefinition` (every agent type except `Bot`, that is ExternalCopilot or InternalCopilot): id, developer name, label.
  - `BotVersion`: id, agent id, version number, status. Only the active version of each agent counts, or the newest if none is active.
  - `GenAiPlannerDefinition`: id and the version it is linked to. Only the REST API has that column; the Tooling API refuses it.
  - `Organization` (access token form only): the org id.
- `GET /services/data/{version}/tooling/query`:
  - `GenAiFunctionDefinition` (an action): id, developer name, label, invocation target and its type, planner id, topic id.
  - `GenAiFunctionDefinition` again, one call for each external service action of an agent that runs whose invocation target is a record id: its `Metadata`, which holds the `<registration>.<operation>` name. An action made in the Agentforce Builder has a record id as its target, which names no system, and the Tooling API answers `Metadata` for one row at a time. At most 50 calls. A record id is never kept as a connector.
  - `GenAiPluginDefinition` (a topic): id and planner id. If the Tooling API cannot query it (`INVALID_TYPE`, `INVALID_FIELD` or `INSUFFICIENT_ACCESS`), the connector tries the REST API.
  - `ExternalServiceRegistration`: developer name and named credential. The named credential is the old `NamedCredential` text when the registration has it, or else the developer name of the named credential it is tied to by lookup (`NamedCredentialReference`), which is how an org with new-style named credentials fills it. The lookup comes in the same call.
- `GET /services/data/{version}/query/{locator}` and `GET /services/data/{version}/tooling/query/{locator}`: the next page of a listing. A next link must be a path on the same instance for the same API version, or it is refused.

What it keeps per agent: the agent's name, its action names, and its connectors (`named-credential:<name>`, `external-service:<name>`, `mcp:<target>`) and `data-library`. The name of a data library is never kept. It does not read topic text, instructions, prompts, flows or Apex code.

The run counts actions, MCP servers and named credentials as what the agent touches. An MCP server counts as sensitive reach, a named credential does not. An external service and a data library are listed on the agent's page but are not touches. An agent with actions and no MCP server keeps its reach "not checked", because what a flow or Apex action calls is not read. See [what the score reads](../run.md#agents-on-builder-platforms).

## Set it up

You need a Salesforce org with Agentforce. The API version must be written like `v65.0` and be v65.0 or later, the first version in which an action names its agent. The default is `v65.0`.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| my_domain_url | `TRUSTABL_AGENTFORCE_MY_DOMAIN_URL` | yes | Your org's My Domain address, for example `https://acme.my.salesforce.com`. It must be on a Salesforce domain (`.salesforce.com`, `.force.com`, `.salesforce.mil`, `.sfcrmproducts.cn`), or no credential is sent. |
| client_id | `TRUSTABL_AGENTFORCE_CLIENT_ID` | with client_secret | The client id of the External Client App. |
| client_secret | `TRUSTABL_AGENTFORCE_CLIENT_SECRET` | with form client_secret | The client secret, used with the client credentials flow. |
| access_token | `TRUSTABL_AGENTFORCE_ACCESS_TOKEN` | with form access_token | A Salesforce access token. |
| api_version | `TRUSTABL_AGENTFORCE_API_VERSION` | no | The API version, for example `v65.0`. |

Two credential forms exist. Prefer `client_secret`: the connector signs in itself, and if a token expires (a 401 answer) it signs in again once and repeats the request. With `access_token` there is no re-login, so a token that expires mid-run ends that listing with an error.

Detect looks for the Salesforce CLI (`sf`). It runs `sf org display --json` (20 second limit), and if the CLI is signed in it uses that session's access token and instance address. It never calls Salesforce. Under `--yes` or in CI, that borrowed token is used only when you name the source with `--only agentforce`. Run `trustabl-discover connect agentforce` to store a credential in the keychain.

## Least permissions

The connector needs the External Client App with the client credentials flow turned on, and a run-as user that can only read. It does not need a user that can change anything, and it sends no write call.

The live check ran as a user with the Salesforce license and the Read Only profile, plus one permission set holding only View Setup and Configuration, and that user could read every object the connector asks for. The Salesforce Integration license could not be given that permission, so it was not used. Whether a user without that permission, or with a smaller set, can read these objects was not tried. If the user cannot read an object, the connector reports a gap instead of failing (see below). A CLI session token has the access of the user signed in to the CLI, which may be more than read-only.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /services/oauth2/token` | 1 (0 with `access_token`) | One more after a 401 on a signed-in session, at most once for each page asked for. |
| `GET /services/data/{version}/query` | 3, or 4 with `access_token` | `BotDefinition`, `BotVersion`, `GenAiPlannerDefinition`, and `Organization` (token form). Plus 1 if the plugin listing falls back to REST. |
| `GET /services/data/{version}/tooling/query` | 3, plus 1 for each external service action whose target is a record id (at most 50) | Function, plugin, registration, then each such action's `Metadata`. |
| `GET .../query/{locator}` and `GET .../tooling/query/{locator}` | pages of each listing minus 1 | Salesforce sets the rows per page, not the connector (the size is not verified). |

Total: 1 + the sum of pages over 6 or 7 listings, plus up to 50 `Metadata` calls, each listing at most 500 pages. The minimum is 7 requests. The request budget for the `salesforce` API is the default 10,000 (the connector sets none). The 500 page cap per listing stops a large org first. A pass also stops after 10 minutes.

## Audit events

The connector signs in with a token request (client credentials form), then lists objects with SOQL reads. It sends no write. Whether Salesforce records these reads in its own audit log is not verified. Check your Salesforce audit log after a first run.

## What it cannot see

- `flow-and-apex-callouts`: what a flow or an Apex action calls is in the flow or the code, which the agent objects do not show. Always named.
- `topic-actions`: an action in a topic could not be tied to an agent, because the org does not let topics be queried or a topic names no planner.
- `connected-systems`: the org does not let external service registrations be read, so an external service action's named credential is not known. It is also named when an external service action's own name could not be read: the org refused its `Metadata`, it holds no name, or more than 50 actions asked for one. That action is left out of the connectors, and a record id is never shown as one.
- `queries-incomplete`: a listing ended without its last page, so agents or actions may be missing.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback agentforce`. It writes `./trustabl-discover-feedback/agentforce-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
