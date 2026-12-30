# Grafana Tempo

Source id `tempo`. Fills: found, access. Mode: snapshot.

**Live-tested on 2026-12-30 against a self-hosted Tempo.** The live check ran against Tempo 3.0.0 with two tenants, behind a proxy with TLS. Each agent of a tenant was there with its tools, models and MCP servers, and none of the other tenant's. One with a quote and a bar in its name was found too, but shows without that name, which does not fit the report. It read one tenant and two at once, 7 days and 30, and signed in with a token and with a user and a password. A wrong one, none, and a run without a tenant were refused. Traces of real Claude Code sessions in it showed as one coding agent. The live check found two bugs, fixed before this banner: an agent that Tempo lists and gives no trace of was passed over in silence, and traces that were sent late were not found. Tempo 2 and Grafana Cloud were not part of it. Its tests also run against a fake server written from Tempo's public source and documentation, version 3.1. If you run it on another version, please [send feedback](#feedback).

It reads the traces one Grafana Tempo server keeps, and reports each instrumented agent in them: the tools, MCP servers, models and data sources it was seen using, and when it last ran. Traces in files are read by the [OpenTelemetry](opentelemetry.md) source, and those in Jaeger by [its own](jaeger.md). All three read a trace in the same way.

An agent is a service and an agent's name in it, as `platform:tempo:<service>/<agent>`, with the service's namespace first when it has one. When the traces also say which workload the agent runs in, the id carries a mark for it, because the same agent can run in two. In the report, an agent that only its traces show is listed with the cloud workloads.

A coding agent that people use, such as GitHub Copilot, sends traces too, and is [listed by its own name](opentelemetry.md#coding-agents-in-traces). It is one agent for each program, with no owner, because who used it is not read from traces.

## What it reads

Every request is a `GET` to Tempo's HTTP API:

- `/api/v2/search/tag/{tag}/values`: which services have agents, and what those agents are called.
- `/api/search`: the ids and times of the newest traces of one agent, found with a TraceQL query.
- `/api/v2/traces/{id}`: one of those traces.

Each agent is looked for by itself, so one that rarely runs is not lost among the traces of a busy one. Up to 20 traces of each are read, the newest first. A service has agents when its traces hold one of these:

- an agent's name, in `gen_ai.agent.name`, `gen_ai.main_agent.name` or `ai.telemetry.functionId`;
- an agent's run: a span with `gen_ai.operation.name` set to `invoke_agent`, `openinference.span.kind` set to `AGENT`, or `traceloop.span.kind` set to `agent`.

When no service has any, up to 20 other traces are read, to tell a store without agents from an empty one.

**Tempo sends whole traces.** They can hold prompts, answers, and what a tool was given or gave back, and all of it crosses your network to the machine the run is on. The connector holds one answer at a time in memory, takes the names and ids on [this list](opentelemetry.md#what-it-reads) and drops the rest. None of the rest gets into the report, the log or an error, and no trace is written to disk.

Which agent a call belongs to is worked out [as for trace files](opentelemetry.md#which-agent-a-call-belongs-to).

## Set it up

You need Tempo 2.6 or later, and agents that send it traces through one of the instrumentations on [the list](opentelemetry.md#what-it-reads).

| Field | Variable | Needed | What it is |
|---|---|---|---|
| url | `TRUSTABL_TEMPO_URL` | yes | The address of Tempo's HTTP API, for example `https://tempo.corp.test`, with its path when a proxy adds one. It is the address Grafana's Tempo data source uses. It must start with `https://`. Plain http is refused, also to `localhost`. |
| tenant | `TRUSTABL_TEMPO_TENANT` | no | The tenant whose traces to read, sent as `X-Scope-OrgID`. Needed when the server has multi-tenancy turned on. Join several with a bar, as in `team-a\|team-b`, when the server allows a query about more than one. |
| days | `TRUSTABL_TEMPO_DAYS` | no | How many days back to read, from 1 to 30. The default is 7. |
| token | `TRUSTABL_TEMPO_TOKEN` | no | A bearer token, on one line with no spaces. |
| user, password | `TRUSTABL_TEMPO_USER`, `TRUSTABL_TEMPO_PASSWORD` | no | A user and a password, sent as basic authentication. |

Tempo has no sign-in of its own. Where a proxy in front of it wants one, give a token, or a user and a password. With both, the source does not run. With neither, it reads without a sign-in. This machine has to trust the server's certificate.

```
TRUSTABL_TEMPO_URL=https://tempo.corp.test TRUSTABL_TEMPO_TENANT=team-a trustabl-discover
```

Or run `trustabl-discover connect tempo` to keep the address and the sign-in in the keychain. Leave the key empty when there is none. `connect` does not ask for `tenant` and `days`, so set their variables when you need them.

Grafana Cloud keeps traces in Tempo too. Its documentation gives the address as `https://tempo-REGION.grafana.net/tempo`, the instance id of your stack as the user, and a Cloud Access Policy token with the scope `traces:read` as the password. This source was not tried with it.

### Join it with your other sources

An agent in the traces becomes one record with an agent from another source only when both have the same key, such as a Kubernetes workload. [The same attributes](opentelemetry.md#join-it-with-your-other-sources) do it as in trace files. That goes for an agent in two trace sources too: without such a key, it is one record in each.

## Least permissions

Read access to the three paths above, with `GET` only, for the tenant you want to see. Tempo has no roles, so whoever may ask for a tenant's traces may ask for all of them. Where a sign-in is wanted, make one for this source alone. Then you can tell its requests apart, and take it away again.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /api/v2/search/tag/{tag}/values` | 6 x W, and up to 7 x W more for each service with agents | W is the number of weeks to read, rounded up: 1 for the default 7 days. Sends `q`, `start` and `end`. |
| `GET /api/search` | 1 to 3 x Q with the default 7 days, 1 to 7 x Q with 30 | Q is the number of agents looked for, 500 at most: each name in each service, and each service with an agent's run, which need not have a name. An id that is new for each run is no name. The last hour is searched first, then the last day, the last week and the rest, until 20 traces are found. Tempo files a trace that was sent late under the time it came, so each of these up to the last week also covers the ones before it. One that is more than a week old and was sent late can be missed. An agent that was busy and has not run for some hours takes up to 6 more. Sends `q`, `start`, `end`, `limit` and `spss`. |
| `GET /api/v2/traces/{id}` | up to 20 x Q, 1,000 at most | The newest trace of every agent is read before the second of any. |

A question covers a week at most, which is what Tempo allows unless it is set up otherwise. After three questions in a row with no answer, nothing more is asked.

The request budget for the `tempo` API is 5,000 per pass. One answer may hold 32 MiB, and one run keeps 1,000,000 spans and 2,000 agents at most. A pass stops after 10 minutes. With 30 days and hundreds of agents, the budget can be spent before all of them were looked for. The run then names `agents-not-looked-for`.

## Audit events

Tempo has no audit log that its documentation names (not verified). Its query frontend writes a line to its own log for every one of these requests: the tenant, and the query or the trace's id. A query holds the names of a service and an agent. A proxy in front of it may log the same.

## What it cannot see

Traces show what ran while they were recorded, not everything an agent can do. So nothing in them ever makes a column read "none found".

Always named:

- `agents-not-instrumented`, `mcp-servers-not-named`: as [for trace files](opentelemetry.md#what-it-cannot-see).
- `log-only-tools`: some tools report what they do as log records only, and Tempo keeps none. The [OpenTelemetry](opentelemetry.md#who-uses-a-coding-agent) source reads those of Claude Code, Codex, Gemini CLI and Qwen Code from files.
- `spans-sampled-out`: a sampler can drop a trace before it is kept. Tempo also refuses what goes over its size limit for one trace, 5 MB unless it is set up otherwise, and a search skips a trace that is over it. No answer says so.
- `traces-before-window`: only the last days are read, as many as `days` says. An agent that has not run since then is not seen. A server may also keep its traces for a shorter time than that, and does not say so.
- `traces-without-agent-not-read`: only traces that name an agent or mark its run are asked for. A call to a model or a tool outside of one is not seen.

Named when it happens:

- `older-traces-not-read`: an agent has more traces than one run reads. It is in the report. A tool that it used only in the others is not. Tempo gives the first traces it finds, which need not be the newest, so for a busy agent the time it was last seen can be off by up to an hour, or by a tenth of how long ago that was.
- `agents-not-looked-for`: some agents were not looked for, so they may be missing. There are more than 500 of them, or of services with agents. Or a list of their names could not be read, or was so long that Tempo may have cut it, which it does at 1 MB unless it is set up otherwise. Or the run came to another limit before them, or the server had stopped answering.
- `agents-without-traces`: Tempo lists an agent, or a service with an agent's run, and its search gave no trace of it, so it is missing from the report. Tempo lists an agent before its search finds the traces. On version 3.0.0 with its default settings that took about half a minute, and about a quarter of an hour for traces that were sent long after they ended. A later run finds them, unless they are more than a week old and were sent late.
- `traces-unreadable`: some traces could not be read, or only a part of one, because the server did not give them, gave something other than its API documents, or had been sent all the requests of the budget.
- `agent-parts`, `coding-agents-without-machine`, `coding-agents-without-person`: there is a coding agent in the traces, and they do not say this of it. None of the three makes the source count as read in part.
- `no-spans`, `spans-not-recognized`, `spans-without-agent`, `services-not-named`, `agents-left-out`, `workloads-not-joined`, `values-left-out`: as [for trace files](opentelemetry.md#what-it-cannot-see).

The run prints how many spans it read, how many it tied to an agent, how many name no agent and how many it did not recognize. The HTML report shows the same numbers under Sources.

## Feedback

Run `trustabl-discover feedback tempo`. It writes `./trustabl-discover-feedback/tempo-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host, query or the id of a trace. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
