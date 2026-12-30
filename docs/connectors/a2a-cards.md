# A2A agent cards

Source id `a2a-cards`. Fills: found. Mode: snapshot.

**Live-tested on 2026-12-17 against self-hosted agents.** The live check read two agents built on A2A's reference Python SDK (a2a-sdk 1.4.1), each serving A2A 1.0 JSON-RPC over https on a private address, with a bearer token required on its endpoint. It read each card's name, provider, version, skills, endpoint and security scheme. It verified the card the SDK signed with ES256 against the key set on the agent's own origin, and read the card it signed with PS256 as `unverifiable`. Its tests also run against a fake server built from the A2A specification and against cards recorded from a2a-sdk 1.3.0. If you run it against another A2A server, please [send feedback](#feedback).

It fetches the Agent Card at `/.well-known/agent-card.json` from hosts the run already knows, and records what each card says the agent is, offers and asks of a caller. A2A has no way to list the agents on a network, so this connector describes hosts. It never finds them, and it scans no host range.

It runs in phase 2, after the other sources. It reads only these hosts:

- The hosts you list in the `hosts` setting.
- Hosts that the identity, cloud and builder sources saw agents reach (a network connection, or an HTTP or MCP address in an agent's connectors). Only the host is kept, so a port on such an address is lost and the card is read over https on the default port. A host written as a private address (loopback, private range, link-local or unspecified) is dropped before this connector sees it.

It never reads a host taken from repo files. With no host to read (no `hosts` setting and no host from another source), the run lists this source as skipped and does not start it. When nothing could give it a host, because no host is listed and no identity, cloud or builder source is connected, `doctor` shows it as `no hosts` and names the variable to set, and the run does not tell you about it as a new source. A connected identity, cloud or builder source can still see no host in a run, and the source is then skipped too.

## What it reads

- `GET /.well-known/agent-card.json` on each host, over https. A 404, 410, 401 or 403 answer means no card and is not an error. A 2xx answer that is not a card (no name, or neither `supportedInterfaces` nor a `url`) counts as unreadable if you listed that host.
- The key set named by a signature's `jku` header (usually `/.well-known/jwks.json`): only when a card carries a signature in an algorithm it checks (ES256, RS256 or EdDSA). The key set must be on the card's own origin (same scheme, host and port), with no user in the URL, or it is not fetched. It is fetched once per distinct key set URL, and at most 4 signatures are checked. The request log shows the fixed path `/.well-known/jwks.json` for these requests, even when the `jku` points to another path on that host.

It keeps, per card: the host and port, the card's name, `provider` (organization), `version`, skill names (or ids), endpoints as `<binding>:<host>` (never a path, query or user), the kinds of security scheme (for example `oauth2`, `api-key`), whether an extended card is offered, and a signature state: `unsigned`, `verified`, `failed` or `unverifiable`. `verified` means the card is the one its own host's key signed. It does not say who wrote it. `failed` means a signature it checked did not hold, as for a changed card. It checks ES256, RS256 and EdDSA signatures; a signature in another algorithm, such as PS256, is not checked, so on its own it leaves the card `unverifiable`, as a key set it cannot read does. A card is its author's claim, so its confidence is 60, and it never makes an agent read as governed.

An extended (authenticated) card is noted and never requested.

## Set it up

No account is needed. The connector sends no credential and no `Authorization` header.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| hosts | `TRUSTABL_A2A_CARDS_HOSTS` | no | A comma-separated list of hosts to read, for example `agents.corp.test,agent2.corp.test:8443`. A host is a name or an https origin, with no path, query or user. An `http://` origin is refused: `doctor` shows the source as incomplete, and a run does not start it. |

The connector counts as detected on every run, because its input is the run itself. The connector has no credential field, so there is nothing to store in the keychain, and nothing to connect: the run tells you about it once it has a host to read, without asking for anything.

## Least permissions

None. Every request is an unauthenticated GET for a public well-known path. The connector refuses to connect to a link-local or cloud metadata address, an unspecified or multicast address, or `0.0.0.0/8`. It checks the address that is actually dialed, so a name that resolves to one is refused. Loopback is refused too. It does not follow redirects. A host that resolves to a private address is read, because internal agents are the point.

Each card is limited to 256 KiB and each key set to 64 KiB. A request waits at most 10 seconds to connect, and one host's whole read takes at most 15 seconds.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /.well-known/agent-card.json` | H, one per host read | H is at most 500. |
| `GET /.well-known/jwks.json` | 0 to 4 per signed card | One per distinct key set URL, at most 4 signatures checked. |

Total: H + (key sets of signed cards), at most 5 per host, so at most 2,500 for 500 hosts. Hosts are read 16 at a time. The request budget for the `a2a` API is the default 10,000 (the connector sets none). Retries after a busy answer count against it.

Past 500 hosts, the hosts you listed come first, then the hosts other sources saw, each in name order. The program keeps no offset between runs (see [state.md](../state.md)), so every run reads the first 500 in that order and leaves the rest out. A pass stops after 10 minutes.

## Audit events

The connector only sends GET requests to well-known paths on each host. The server you point it at will see them in its own logs, if it keeps any. This is the host's own server, not a vendor service, so there is no vendor audit log to check. In the live check, the agents' server (uvicorn, under A2A's reference Python SDK) logged each request with the caller's address: the card, and the key set when the card carried a signature it checks. Whether another host logs them depends on its server, so check the logs of a host you own after a first run.

## What it cannot see

- `unlisted-hosts`: A2A gives no way to list agents, so only hosts other sources saw or you listed are read. Always named.
- `cards-behind-auth`: a card served only to an authenticated caller, or an agent known only through private configuration, is not read. Always named.
- `hosts-unreachable`: a host you listed could not be read this run.
- `hosts-left-out`: more hosts than one run reads. Those past the cap are not read, and the next run, given the same hosts, leaves out the same ones.
- `cards-unreadable`: a host you listed answered, but what it sent is not an Agent Card.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback a2a-cards`. It writes `./trustabl-discover-feedback/a2a-cards-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
