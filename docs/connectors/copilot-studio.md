# Microsoft Copilot Studio

Source id `copilot-studio`. Fills: found, access. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real Microsoft Copilot Studio account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It lists the Copilot Studio agents of a tenant, with the tools, connectors and knowledge sources each is built with. It reads two Microsoft APIs, either or both. With both, the inventory says which agents exist and Dataverse fills in what they use. Each agent is one record per environment: the same agent in test and in production is two records. The `agent-365` connector runs after this one and reads the agent ids found here.

## What it reads

The Power Platform inventory API (needs a refresh token):

- `POST /resourcequery/resources/query`: one query for `microsoft.copilotstudio/agents`, 1000 rows a page. It keeps the agent's name and id, its environment id, the ids of the connectors it uses with their enabled operations and what each is used as (tool or knowledge), and whether web search is on for knowledge. The list holds agents of Copilot Studio and of Microsoft 365 Copilot Agent Builder; an Agent Builder one is marked as such. It reads the counts of connectors and operations to see whether a list was cut.

Dataverse, once per environment you list (needs a client secret):

- `GET /api/data/v9.2/bots`: active agents. It keeps `botid`, `name` and `schemaname`.
- `GET /api/data/v9.2/botcomponents`: the parts of each agent. The answer carries each part's content, but the connector keeps only a tool's name, the connector and operation it uses, and a knowledge source's kind and site host (never the site's path). It keeps none of the content. Topics come in the same answer, and the connector drops them. A part can belong to a component collection that several agents use, and then each of those agents gets it.
- `GET /api/data/v9.2/bots` with `$expand=bot_botcomponentcollection`: which agents use which collections. Asked only in an environment that has a tool or knowledge source in a collection.
- `GET /api/data/v9.2/connectionreferences`: which connector each reference points to.

Where both APIs list an agent, a tool goes by the name Dataverse has for it. A connector operation that only a topic uses goes by its operation id from the inventory, since topics are not read.

The run counts tools and connectors as what the agent touches, and every connector as sensitive reach, even one used only for knowledge or whose operations are all switched off, because the agent is still connected to it. Other knowledge sources are listed on the agent's page but are not touches. Topics are not read, and a topic can call a connector, so an agent with no tool and no connector found reads "not checked", never "none found". See [what the score reads](../run.md#agents-on-builder-platforms).

Token requests go to `POST /{id}/oauth2/v2.0/token`. The inventory's API takes only a person's delegated token and is up to 20 minutes late. It lists V2 agents only, drafts and published ones, but not the changes to a published agent that are not published yet. Dataverse also holds classic chatbots.

## Set it up

You need a Microsoft Entra tenant with Copilot Studio, and an Entra app registration. Give a refresh token for the inventory, a client secret plus at least one Dataverse environment for Dataverse, or both. With neither, the connector will not run.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| `tenant_id` | `TRUSTABL_COPILOT_STUDIO_TENANT_ID` | yes | The tenant's id or domain. |
| `client_id` | `TRUSTABL_COPILOT_STUDIO_CLIENT_ID` | yes | The app registration's client id. |
| `dataverse` | `TRUSTABL_COPILOT_STUDIO_DATAVERSE` | with the client secret | A comma-separated list, each item `<environment id>=<https URL>`, for example `env1=https://acme.crm.dynamics.test`. No user information, query or fragment. |
| `client_secret` | `TRUSTABL_COPILOT_STUDIO_CLIENT_SECRET` | for Dataverse | The app registration's client secret. |
| `refresh_token` | `TRUSTABL_COPILOT_STUDIO_REFRESH_TOKEN` | for the inventory | A refresh token of a person with an eligible role. |

The inventory needs a person's token, because an app's own token is refused (403) by that API. Dataverse needs the app's own token. Use both when you can: the inventory finds agents in environments you did not list, and Dataverse names their tools. When a client secret is also given, it is sent with the refresh token. A new refresh token Entra returns is kept in memory for the run only and never written anywhere. The code does not say how to get a refresh token. How you get one is not verified.

Detection reads only `TRUSTABL_ENTRA_TENANT_ID` and `TRUSTABL_ENTRA_CLIENT_ID` (both needed) and `TRUSTABL_ENTRA_CLIENT_SECRET`, shared with `agent-365`. It does not use an Azure CLI session, and it never calls Microsoft. You still give the `dataverse` list yourself. Run `trustabl-discover connect copilot-studio` to store a credential in the OS keychain.

## Least permissions

- Inventory: a person who holds one of Power Platform administrator, Dynamics 365 administrator, Global reader, AI administrator or AI reader (the setup lists AI reader or Global reader). The app registration also needs the delegated permission `ResourceQuery.Resources.Read` (Query resources) of the Power Platform API, with admin consent. The token scope is `https://api.powerplatform.com/.default` with `offline_access`.
- Dataverse: add the app as an application user in each environment, with read access to the `bot`, `botcomponent`, `botcomponentcollection` and `connectionreference` tables only. Without `botcomponentcollection` the rest is still read, and the report says what is missing. The token scope is the environment's URL with `/.default`.

The connector only reads. The code does not warn about a broader credential, and it needs none.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `POST /{id}/oauth2/v2.0/token` | 1 for the inventory, plus 1 for each Dataverse environment | One more when a token is within 2 minutes of expiring. Budget `entra-login`: default 10,000. |
| `POST /resourcequery/resources/query` | `ceil(agents / 1000)`, at least 1, at most 250 | Budget `power-platform`: default 10,000. |
| `GET /api/data/v9.2/bots` | `ceil(bots / 50)` for each environment | At most 2000 pages for each table. |
| `GET /api/data/v9.2/bots` with `$expand` | `ceil(bots / 50)` for each environment with a part in a component collection | None where there is no such part. |
| `GET /api/data/v9.2/botcomponents` | `ceil(components / 50)` for each environment | Pages are small because a part's content can be up to 1 MB. |
| `GET /api/data/v9.2/connectionreferences` | `ceil(references / 50)` for each environment | |

Total: `(1 + E) + max(1, ceil(A / 1000)) + the sum over E environments of the table page counts`, where E is the number of Dataverse environments you list (0 without a client secret) and A the agents in the inventory (the inventory term is 0 without a refresh token). This connector declares no request budget, so each API gets the default of 10,000 requests per run, `dataverse` across all environments together. A large tenant is stopped by 250 inventory pages, 2000 pages a table, and those budgets. An environment that fails is left out whole.

## Audit events

Each run requests tokens from Microsoft Entra ID, then queries the inventory and reads Dataverse tables. It sends no write. Whether Microsoft records these reads in its own audit logs (Entra, Power Platform or Dataverse) is not verified. Check them after a first run.

## What it cannot see

- `classic-agents`: the inventory leaves out classic chatbots (Power Virtual Agents, V1), which only Dataverse holds.
- `unpublished-changes`: the inventory does not show the changes to a published agent that are not published yet.
- `environments-without-dataverse`: an environment the inventory lists agents in that this run cannot read through Dataverse. Its agents' tools are only their connector operations, by operation id, and their knowledge sources are not known. It also marks a Dataverse list given with no client secret.
- `unlisted-environments`: with no refresh token given, so no inventory read, only the environments in the `dataverse` setting are read.
- `dataverse-unreadable`: an environment you listed could not be read this run, for instance because its application user is missing. Its agents are left out of this run.
- `components-unreadable`: a part of an agent could not be read, so a tool or knowledge source may be missing.
- `inventory-unread`: the inventory could not be read, and Dataverse was read in its place, so agents Dataverse does not hold are missing.
- `component-collections-unread`: an environment has tools or knowledge sources in component collections, and which agents use them could not be read, for instance because the application user may not read `botcomponentcollection`. Its agents may be missing some, and keep the tools the inventory named.
- `connectors-cut`: the inventory lists at most 200 connectors and 200 operations of an agent, picked at random past that. An agent reached that limit, so some may be missing. Dataverse can give the rest of its tools, but not what only its topics use.

The inventory names an agent's owner by an Entra object id, with no address, and the connector does not turn it into a person. So an agent only this source saw lists `owner` under not checked, never as having no owner.

A value the report format refuses is left out, and the report says so (`values-left-out`).

## Feedback

Run `trustabl-discover feedback copilot-studio`. It writes `./trustabl-discover-feedback/copilot-studio-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
