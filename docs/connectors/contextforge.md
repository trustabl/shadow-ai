# IBM ContextForge

Source id `contextforge`. Fills: found, identity, access. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real ContextForge gateway. Its tests run against a fake server written from ContextForge's public source, version 1.1.4. If you run it, please [send feedback](#feedback).

It reads the registry of one ContextForge gateway and reports the agents and the virtual servers registered there, the tools and MCP servers behind them, and the person and the team that own them.

| The gateway has | The report has |
|---|---|
| An A2A agent | An agent, with its owner. |
| A virtual server | One MCP server, with its owner, the tools it offers, and the MCP servers and agents they come from. |
| Tools, and the MCP servers they come from (ContextForge calls those gateways) | One MCP server, the gateway itself, with all of them behind it. |
| A team that owns any of these | One team, with the tools, MCP servers and agents it owns. A team does not count as an agent. |

The team that owns a record is written after the gateway's address, by its name with a hyphen for each space or mark, or by its id when the name still does not fit the report.

ContextForge knows an A2A agent as something it calls. It does not know what that agent uses, so what an agent touches stays "not checked".

## What it reads

Every request is a `GET`, with the token as a bearer token.

- `/v1/auth/email/me`: whether the token's user is an admin, and whether the gateway has A2A turned on.
- `/v1/servers`: for each virtual server its id, name, owner and team, whether it is on, and the tools and agents it offers.
- `/v1/tools`: for each tool its id, name and team, whether it is on, and the MCP server it comes from or the agent ContextForge made it of.
- `/v1/gateways`: for each MCP server its id, name and team, whether it is on, and whether ContextForge only passes its calls on.
- `/v1/a2a`: for each agent its id, name, owner and team, and whether it is on.

These read the gateway's own registry. None of them calls an agent or an MCP server.

What it keeps per record: names, ids, the owner's address and the team, MCP servers as `mcp:<slug>`, agents as `a2a-agent:<slug>`, and tools by name. The run counts MCP servers and tools as what a virtual server touches. Agents are listed on its page but are not touches.

A virtual server or an agent that is turned off is reported as disabled. A tool, an MCP server or an agent that is turned off is left out of what the others reach.

It never keeps a credential, masked or not, a header, the address of an agent or an MCP server, a schema, a configuration, metadata, a tag, a prompt, instructions, a description, or who created a record and from where. It does not ask for resources, prompts, people, tokens, plugins, or the models of ContextForge's own chat.

It reports no control. ContextForge's limits are not part of what it reads, so the stage of these agents stays "not checked".

## Set it up

You need ContextForge 1.0.5 or later, the first version with the `/v1` API, and an API token for this source.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| url | `TRUSTABL_CONTEXTFORGE_URL` | yes | The address of your gateway, for example `https://gateway.corp.test`. It must start with `https://`, since the token is never sent over plain http. A path prefix is allowed and makes a different gateway. |
| token | `TRUSTABL_CONTEXTFORGE_TOKEN` | yes | The API token, on one line with no spaces. |

Make a user that is not an admin, put it in the team you want to see, and make a token for that user and that team. ContextForge gives every such user the role `platform_viewer`, unless your gateway's settings name another. An admin can do all three from a shell. `ADMIN_SESSION` is the `access_token` of a sign-in, since ContextForge does not let an API token make another one:

```sh
curl "$CONTEXTFORGE_URL/v1/auth/email/admin/users" -H "Authorization: Bearer $ADMIN_SESSION" -H "Content-Type: application/json" \
  -d '{"email": "discover@corp.test", "password": "<a long random one>", "is_admin": false}'
curl "$CONTEXTFORGE_URL/v1/teams/$TEAM_ID/members" -H "Authorization: Bearer $ADMIN_SESSION" -H "Content-Type: application/json" \
  -d '{"email": "discover@corp.test", "role": "member"}'
curl "$CONTEXTFORGE_URL/v1/tokens" -H "Authorization: Bearer $ADMIN_SESSION" -H "Content-Type: application/json" \
  -d '{"name": "trustabl-discover", "user_email": "discover@corp.test", "team_id": "'"$TEAM_ID"'", "expires_in_days": 90,
       "scope": {"permissions": ["servers.read", "tools.read", "gateways.read", "a2a.read"]}}'
```

The last answer shows the token once, as `access_token`.

**One token sees one team.** ContextForge shows it the public records and those of its team, and never says what it left out. For another team, make a token for that team and run again. Each run is a report of its own.

Run `trustabl-discover connect contextforge` to store the token in the keychain. Detect finds no credential. It only notices the program `mcpgateway` on this machine, so you still give the address and the token.

## Least permissions

An API token of a user with the role `platform_viewer`, scoped to `servers.read`, `tools.read`, `gateways.read` and `a2a.read`. Do not leave the scope out: that role can also make tokens and join teams, and a member of a team can run its tools.

An admin's token is refused, because it can change the gateway. This source sees whether the user is an admin, not what the token's scope is, so an admin's token with a narrow scope is refused too. A gateway that does not say whose token it is still runs, and the run names the `contextforge-role` gap.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /v1/auth/email/me` | 1 | |
| `GET /v1/servers` | ceil(S / 100), at least 1 | S is the number of virtual servers the token sees. |
| `GET /v1/tools` | ceil(T / 100), at least 1 | T is the number of tools it sees. |
| `GET /v1/gateways` | ceil(G / 100), at least 1 | G is the number of MCP servers it sees. |
| `GET /v1/a2a` | ceil(A / 100), at least 1 | A is the number of agents it sees. None when the gateway has A2A turned off. |

All four counts include what is turned off. The request budget for the `contextforge` API is 5,000 per pass. A listing stops at 1,000 pages. A pass stops after 10 minutes.

## Audit events

ContextForge logs what each API token is used for, and that log is on by default: the path, method, status and time of each request, and the address and client it came from. So every call of this source shows in the usage of its token. ContextForge's audit trail and its log of permission checks are off by default. When an admin turns them on, these reads can add entries there too.

## What it cannot see

Named in every report:

- `contextforge-hidden-items`: the token sees the public records and those of its one team. The records of other teams and other people's private ones are missing.
- `contextforge-people`: the role cannot list the people who use the gateway or their tokens. So who reaches what is not known, and neither is whether an owner still has an account.
- `contextforge-limits`: what ContextForge's plugins, roles, token scopes and rates limit is not read, so an agent can be held to a limit that the report does not show.

Named when a run meets them:

- `contextforge-role`: whether the token is an admin's could not be read. A gateway that does not use ContextForge's own sign-in gets this gap.
- `contextforge-servers`: the virtual servers could not be read in full.
- `contextforge-tools`: the tools could not be read in full, a virtual server offers a tool that this token does not show, or an MCP server is in direct proxy mode, where ContextForge passes calls on for tools it need not list. A tool that is not shown keeps its name, and whether it is on and where it comes from is not known.
- `contextforge-mcp-servers`: the MCP servers could not be read in full.
- `contextforge-agents`: the agents could not be read in full, or a tool or a virtual server leads to one that this token does not show. Version 1.0.5 lists such an agent on a virtual server. Version 1.1.4 leaves it out, so only a tool made of it can show that it is there.
- `values-left-out`: a name or id did not fit the report format, or a record had more than 200 tools or servers.

## The live check it still needs

Nobody has run this source against a real gateway. A live check would:

1. Start a ContextForge gateway and add two MCP servers, one of them turned off, a tool of the gateway's own, two agents, and four virtual servers: one public, one of the viewer's team, one of another team and one private.
2. Make the viewer's token as above and run `trustabl-discover --only contextforge`. Every record should match the gateway's admin pages, with its owner and team, and only the other team's and the private one should be missing.
3. Run it with an admin's token. It should be refused.
4. Make a token without `tools.read` and check that the run names `contextforge-tools` and still lists the rest. Turn A2A off and check that no agent is asked for.
5. Search the report, the log and the feedback file for the token, the credentials and the addresses of the agents and servers. None should be there.
6. Do step 2 once more on version 1.0.5.

## Feedback

Run `trustabl-discover feedback contextforge`. It writes `./trustabl-discover-feedback/contextforge-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
