# n8n

Source id `n8n`. Fills: found, access. Mode: snapshot.

**Live-tested on 2026-12-18 against a self-hosted n8n.** The live check ran against n8n 3.6.5 Community Edition twice: with an API key that holds only `workflow:list` and `workflow:read`, and with one that also holds `agent:list` and `agent:read`. It covered a published workflow with an unpublished draft, a draft-only workflow, an agent used as another agent's tool, HTTP, MCP and vector store tools, a Databricks AI Agent node, message-an-agent tools that call a standalone agent or run one defined inline, standalone agents (published with a later draft change, available in MCP, and draft only), and the archived workflows and agents, disabled nodes and agents with no model that it must skip. Its tests also run against a fake server built from the vendor's documented API and from recordings of real answers. If you run it on another version, please [send feedback](#feedback).

It reads the workflows and the standalone agents of one n8n instance and reports each AI agent in them. In a workflow, an agent is a node of type AI Agent, an agent used as another agent's tool, an OpenAI Assistant or a Databricks AI Agent, or a Message an Agent node that defines its agent inline. An agent node with no chat model attached is skipped, except an OpenAI Assistant, which brings its own. A standalone agent is one built in n8n's Agents section; one with no model is skipped. For each agent it adds its model's provider, the tools it can call and the systems those tools reach.

## What it reads

- `GET /api/v1/workflows`: a page of workflows, with `limit=25` and `excludePinnedData=true`, then the next page by cursor.
- `GET /api/v1/agents`: a page of standalone agents, with `limit=100`, then the next page by cursor.
- `GET /api/v1/agents/{agentId}/versions/{versionId}`: for each standalone agent, the one version it runs.

It keeps nothing of a workflow or an agent except what is listed here. A published workflow or agent is read as its published version. One that was never published is read as its draft. Archived workflows and agents are skipped, and so are disabled nodes and tools.

What it keeps per agent:

- The agent's name. In a workflow: the workflow name, plus the node name when a workflow holds more than one agent. A standalone agent: its own name.
- Tool names, as the model sees them: the nodes attached to a workflow agent as tools, and a standalone or inline agent's tools, MCP servers, vector store search tools and web search.
- Connectors: `model:<provider>` for each model provider the agent uses (`openai`, `anthropic`, `azure-openai`, `databricks` and so on), `http:<host>` or `mcp:<host>` for an HTTP or MCP tool (the host only, never a path or query), `credential:<kind>` for each kind of credential a node or tool uses, and `n8n-agent:<agent id>` for each standalone agent it calls through a message-an-agent tool or as a sub-agent. The agent it calls is reported once, as itself.
- Knowledge: `vector-store` when a vector store sits behind a tool or is one of a standalone agent's stores. The walk behind a tool goes at most 3 steps.
- Channels of a standalone agent: `mcp` when it is available in MCP, and the type of each integration that reaches it (for example `slack`).

The run counts tools, MCP servers, hosts and credentials as what the agent touches. An MCP server counts as sensitive reach, a host or a credential does not. The model, knowledge and a called agent are listed on the agent's page but are not touches. See [what the score reads](../run.md#agents-on-builder-platforms).

It never keeps which credential a node uses, only its kind. It never keeps node parameters, pinned data, prompts, an agent's instructions or description, its skills, or its tools' code.

## Set it up

You need an n8n instance with its public API turned on.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| url | `TRUSTABL_N8N_URL` | yes | The address of your instance, for example `https://n8n.corp.test`. It must start with `https://`, since the key is never sent over plain http. A path prefix is allowed and makes a different instance. |
| api_key | `TRUSTABL_N8N_API_KEY` | yes | An n8n API key, sent as the `X-N8N-API-KEY` header. |

There is one credential form. Detect finds no credential. It only notices signs of n8n on this machine (a running process named `n8n`, a `~/.n8n` folder), so you still give the URL and the key. Run `trustabl-discover connect n8n` to store the key in the keychain.

## Least permissions

An API key with `workflow:list`, `workflow:read`, `agent:list` and `agent:read`. Use an owner's or an admin's key, so that every project's workflows and agents are read. The connector names no gap for workflows or agents a narrower key cannot see. A key without the two agent scopes still reads the workflows, and the run names the `agents` gap for the standalone agents it could not read. The connector does not need any write scope.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /api/v1/workflows` | ceil(W / 25), at least 1 | W is the number of workflows, archived ones included. |
| `GET /api/v1/agents` | ceil(A / 100), at least 1 | A is the number of standalone agents n8n lists (it leaves archived ones out). |
| `GET /api/v1/agents/{agentId}/versions/{versionId}` | at most A | At most one per listed agent, none for an archived one. |

Total: at most ceil(W / 25) + ceil(A / 100) + A requests. The request budget for the `n8n` API is the default 10,000 (the connector sets none). The workflows are read first. Each listing stops at 4,000 pages, and a cursor that repeats also ends it. An instance with thousands of standalone agents can spend the budget before every version is read, and the run then names the `agents` gap. A pass stops after 10 minutes.

## Audit events

The connector sends an API key on each request. It lists workflows and agents and reads agent versions, and it sends no write. Whether n8n records these reads in its own audit log is not verified. Check your n8n audit log after a first run.

## What it cannot see

- `sub-workflow-tools`: an agent calls another workflow as a tool, and what that workflow reaches is not followed.
- `expression-urls`: an HTTP or MCP tool's address is an expression, or has no host to read, so it is known only when the workflow runs.
- `expression-agents`: a message-an-agent node names the agent it calls, or holds its inline agent, as an expression, so it is known only when the workflow runs.
- `published-version-unread`: a workflow is published but the listing did not carry its published version, so its draft was read, which may differ.
- `workflows`: the listing stopped before its end (an error after some pages, a repeated cursor, or the page cap). An error on the first page fails the run instead.
- `agents`: the standalone agents could not all be read: the key lacks `agent:list` or `agent:read`, an error came on a page or a version, a cursor repeated, the page cap was reached or the budget ran out. A version that is not found skips only that agent; any other error stops the version reads. An n8n without the Agents API answers 404 on the first page, and no gap is named.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback n8n`. It writes `./trustabl-discover-feedback/n8n-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
