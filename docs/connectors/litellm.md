# LiteLLM

Source id `litellm`. Fills: found, access, control. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real LiteLLM proxy. Its tests run against a fake server written from LiteLLM's public source, version 1.115.1. If you run it, please [send feedback](#feedback).

It reads the management API of one LiteLLM proxy and reports the agents registered there, who holds its virtual keys, the models and MCP servers each may use, and which of them the gateway holds to a limit.

A key is not an agent. A key that names an agent adds what it may use, and its limits, to that agent. The other keys make one record for each person, service or team that holds them, and none of those count as an agent:

| The gateway has | The report has |
|---|---|
| An agent registered in it | An agent. When one person holds all its live keys, that person is its owner, known by an API key. |
| Keys of a person, with no agent | One lead: someone who holds a key may use an agent with it. |
| Keys of a user with no address | One service. |
| Keys of a team, with no user | One team. Its name is written after the gateway's address, with a hyphen for each space or mark. |
| MCP servers | One MCP server, the gateway itself, with the servers behind it. |

## What it reads

Every request is a `GET`, with the key as a bearer token.

- `/key/info`: the key's own record: its user, team, allowed routes and MCP scope.
- `/user/list`, first for the key's own user and then for everyone: user id, address, role, models, budget and rates, and whether the user has rules of their own.
- `/key/list` with `return_full_object=true`: for each key its user, team, agent, models, budget and rates, MCP scope, access groups, whether it is blocked and when it expires.
- `/v2/team/list`: for each team its id, alias, models, budget and rates, access groups and whether it is blocked.
- `/team/info`: what one team is granted of MCP, which the listing leaves out.
- `/v1/agents`: agent id, name, whether it is enabled, its rates, its grants and access groups.
- `/v1/agents/{agent_id}`: the same, for an agent that a key names and the listing left out.
- `/v1/mcp/server`: server id, name, alias, allowed tools, access groups, the id of the user who submitted it, whether it is open to all keys and whether it is approved.

A key counts as access only while it works: not blocked, not expired, and its team not blocked. The keys a sign-in to LiteLLM's dashboard makes are left out, and so is the key this source uses.

An agent that is turned off is reported as disabled. LiteLLM takes no call from one that has an identity of its own, so nothing is listed as its access. The keys of any other agent still work, and still count.

What it keeps per record: names and ids, models as `model:<name>`, MCP servers as `mcp:<alias>`, and tools by name where a list limits them. `model:all-proxy-models` means every model. The run counts MCP servers and tools as what an agent touches. Models are listed on the agent's page but are not touches.

It never keeps a key or its hash, a key's name or alias, an amount, a header, a credential, an address of a server, a command, an environment variable, metadata, a prompt, instructions, a description or an agent card. A hash of each key's hash is held in memory during a run, to tell one key from another.

## How a limit is read

A limit that LiteLLM holds a key to becomes a control, with the mechanism `mcp-gateway`. These count:

- a budget, a budget for a length of time, tokens or requests a minute, tokens a day, or requests at once. Zero counts: it lets nothing through;
- a list of models that leaves some out;
- a list of tools on every MCP server the key may use, when the run knows all of those servers. It does not for a key of an admin or a viewer, for a key whose user or team could not be read, or for a person's key that is on no team and names no server itself.

They count from the key, the budget linked to it, its team, or its user when it has no team. An agent's own tokens or requests a minute count too when LiteLLM takes calls from it, with a live key or with an identity of its own. So do the lists of an agent that has an identity of its own. These do not count: an agent's rates for one session (an agent can leave the session out), an empty or missing value, an empty list, a list with `*`, `all-proxy-models` or `all-team-models`, a soft budget (it only sends an alert), a budget for one model, and a grant of MCP servers on its own.

An agent or a holder gets the control only when none of its live keys is without a limit. When the keys could not all be read, no limit on them counts. The report says that a limit exists and which listing shows it, never how high it is. An agent with no limit keeps the stage "not checked".

## Set it up

You need a LiteLLM proxy with a database, and a virtual key for this source.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| url | `TRUSTABL_LITELLM_URL` | yes | The address of your proxy, for example `https://llm.corp.test`. It must start with `https://`, since the key is never sent over plain http. A path prefix is allowed and makes a different gateway. |
| api_key | `TRUSTABL_LITELLM_API_KEY` | yes | The virtual key, on one line with no spaces. |

Make a user with the role `proxy_admin_viewer` ("Admin (View Only)" in the dashboard), then a key for that user. An admin can do both from a shell:

```sh
curl "$LITELLM_URL/user/new" -H "Authorization: Bearer $LITELLM_MASTER_KEY" -H "Content-Type: application/json" \
  -d '{"user_id": "trustabl-discover", "user_role": "proxy_admin_viewer", "auto_create_key": false}'
curl "$LITELLM_URL/key/generate" -H "Authorization: Bearer $LITELLM_MASTER_KEY" -H "Content-Type: application/json" \
  -d '{"user_id": "trustabl-discover", "duration": "90d"}'
```

Put the key on no team, and set no `allowed_routes` and no permission of its own (`object_permission`) on it: LiteLLM cuts the list of MCP servers for a key that has any of them.

LiteLLM shows this key only the agents granted to it, and those that other keys name are read one by one. To see the rest, put them in a LiteLLM access group and give the key that group (`access_group_ids`). Do not grant them on the key itself: that sets a permission on it, and MCP servers go missing.

Run `trustabl-discover connect litellm` to store the key in the keychain. Detect finds no credential. It only notices the variable `LITELLM_PROXY_URL` on this machine, so you still give the address and the key.

## Least permissions

A virtual key of a user with the role `proxy_admin_viewer`. That role reads what an admin reads, cannot call a model and cannot change the gateway.

The master key, a sign-in token and an admin's key are refused, because each can change the gateway. A key of a narrower role still runs, but LiteLLM then leaves out records without saying so. The same goes for a key whose role LiteLLM does not tell, which could be an admin's. The run names the `litellm-role` gap for both and counts no limit read from keys.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /key/info` | 1 | |
| `GET /user/list` | 1 for the key's own user, then ceil(U / 100), at least 1 | U is the number of users. |
| `GET /key/list` | ceil(K / 100), at least 1 | K is the number of keys, dead ones included. |
| `GET /v1/agents` | 1 | It never asks for LiteLLM's health check, which would call the agents. |
| `GET /v1/mcp/server` | 1 | See below. |
| `GET /v1/agents/{agent_id}` | at most A | A is the number of agents that keys name and the listing left out. |
| `GET /v2/team/list` | ceil(T / 100), at least 1 | T is the number of teams. None when no live key is on a team. |
| `GET /team/info` | at most the teams of live keys | One for each team that has MCP grants or that the listing left out. |

The request budget for the `litellm` API is 5,000 per pass. A listing stops at 1,000 pages. A pass stops after 10 minutes.

LiteLLM 1.75 to 1.80 connects to every MCP server and lists its tools each time its server list is read, to show whether the server answers. This source cannot turn that off. Later versions do not do it.

## Audit events

LiteLLM's own audit log, an option of its paid edition, has entries for records that are created, changed, deleted, blocked or rotated, and this source does none of that. Whether a proxy keeps a log of these reads in another place, such as its web server's access log, is not verified.

## What it cannot see

Named in every report:

- `litellm-hidden-agents`: LiteLLM lists only the agents granted to the key it is asked with. Agents that keys name are read one by one, so an agent that no key names and that was not granted to this key is missing.
- `litellm-other-rules`: what an organization, a project, a team member, an end user, a person's own MCP list or the gateway's config file allows or limits is not read. An agent can be held to more than the report says, and a person can use less. A person's key on no team can also reach the MCP servers of all that person's teams, when the config file says so.

Named when a run meets them:

- `litellm-role`: the key's role is not `proxy_admin_viewer`, or could not be read, so an empty or short list proves nothing.
- `litellm-keys`: the keys could not be read in full.
- `litellm-people`: the users could not be read in full, so a key's holder may show as an id, and what an admin's key may use can be missing.
- `litellm-teams`: a team of a live key could not be read, so what it grants is not known.
- `litellm-agents`: the agents could not be read in full, or one that a key names could not be read. A LiteLLM that has no agents, such as 1.74, answers 404 and gets this gap.
- `litellm-mcp-servers`: the MCP servers could not be read in full, or this source's key has a scope that makes LiteLLM cut them.
- `litellm-access-groups`: a key, a team or an agent also gets models or MCP servers through an access group or a toolset, which is not followed.
- `litellm-other-keys`: a key names no agent, user or team, so nobody can be named for it.
- `values-left-out`: a name or id did not fit the report format, or a record had more than 200 tools or servers.

The gateway's own list of models is not read: a model shows only where a key, a team, a user or an agent names it.

## The live check it still needs

Nobody has run this source against a real proxy. A live check would:

1. Start a LiteLLM proxy with its Postgres database and add two MCP servers, a team with a list of models, two agents (one with a key that has a budget, one with a key that has none), a person's key, a team's key, a blocked key and an expired key.
2. Make the viewer's key as above and run `trustabl-discover --only litellm`. Every record should match the dashboard, and only the agent whose key has the budget should have a control.
3. Run it with the master key and with an admin's key. Both should be refused.
4. Put an agent that no key names in an access group, give the viewer's key that group, and check that the agent then shows and that no MCP server went missing.
5. Search the report, the log and the feedback file for the keys, their hashes and the servers' addresses. None should be there.
6. Do steps 2 and 3 once more on an older version, such as 1.80, and look at what its server list calls.

## Feedback

Run `trustabl-discover feedback litellm`. It writes `./trustabl-discover-feedback/litellm-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
