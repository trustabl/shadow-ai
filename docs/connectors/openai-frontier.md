# OpenAI Frontier

Source id `openai-frontier`. Fills: found. Mode: snapshot.

**Untested, use at your own risk.** This connector sends no request, so it has never been checked against a real OpenAI Frontier account. If you use OpenAI Frontier, please [send feedback](#feedback).

This connector reads nothing. Its code states that OpenAI Frontier publishes no API that lists its agents, so there is nothing to connect to. It exists so that the report names this gap instead of staying silent about it. It finds no agents.

## What it reads

Nothing. It sends no request. If you select it, its run ends with a "not connected" problem that says OpenAI Frontier publishes no API that lists its agents.

## Set it up

There is nothing to set up. It has no settings and no credential, and its Detect never finds a sign of it on the machine.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| none | none | no | The connector takes no setting and no credential. |

## Least permissions

None. It uses no credential and calls no service.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| none | 0 | No token request, no whoami check, no listing. |

Total: 0 requests. It has no request budget.

## Audit events

None. It sends no request, so there is nothing for OpenAI to record.

## What it cannot see

- `no-public-api`: the platform publishes no API that lists its agents. This is the only gap the connector names, and it is always named. Agents built on this platform are not in the report unless another source finds them (for example a repo scan).

## Feedback

Run `discover feedback openai-frontier`. It writes `./trustabl-discover-feedback/openai-frontier-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded. Because this connector sends nothing, the file will hold no requests.
