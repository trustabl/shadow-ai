# Jaeger

Source id `jaeger`. Fills: found, access. Mode: snapshot.

**Live-tested on 2026-12-30 against a self-hosted Jaeger.** The live check ran against Jaeger 2.23.0, which kept its traces in memory. Each agent was there with its tools, models and MCP servers and the time it was last seen, also one that ran before hundreds of web requests of its service. One with a quote and a bar in its name was found too, but shows without that name, which does not fit the report. It signed in to Jaeger with a user and a password, and to a proxy with a token, and was refused with a wrong one. When the server stopped answering during a run, the report said so. Traces of real Claude Code sessions in it showed as one coding agent. Jaeger 1 and other storage, such as Cassandra, were not part of it. Its tests also run against a fake server written from Jaeger's public source, version 2.23. If you run it on another version, please [send feedback](#feedback).

It reads the traces one Jaeger server keeps, and reports each instrumented agent in them: the tools, MCP servers, models and data sources it was seen using, and when it last ran. Traces in files are read by the [OpenTelemetry](opentelemetry.md) source, and those in Grafana Tempo by [its own](tempo.md). All three read a trace in the same way.

An agent is a service and an agent's name in it, as `platform:jaeger:<service>/<agent>`, with the service's namespace first when it has one. When the traces also say which workload the agent runs in, the id carries a mark for it, because the same agent can run in two. In the report, an agent that only its traces show is listed with the cloud workloads.

A coding agent that people use, such as GitHub Copilot, sends traces too, and is [listed by its own name](opentelemetry.md#coding-agents-in-traces). It is one agent for each program, with no owner, because who used it is not read from traces.

## What it reads

Both requests are a `GET` to Jaeger's JSON API:

- `/api/v3/services`: the names of the services that have traces.
- `/api/v3/traces`: the newest traces of one service, 100 of them at first.

Jaeger does not say which services have agents, so every service is asked about. One with more than 100 traces is asked about again, this time for traces with an agent's run in them. That is a span with `gen_ai.operation.name` set to `invoke_agent`, `openinference.span.kind` set to `AGENT`, or `traceloop.span.kind` set to `agent`. Jaeger can look for an attribute since version 2.19. An older version gives its newest traces again, and the run then stops asking.

With Cassandra as its storage, Jaeger gives fewer traces than it is asked for when they are long, and does not say that there are more. So a service with 300 spans or more in fewer than 100 traces is asked about once more, for up to 1,500 traces, to see whether it has others.

**Jaeger sends whole traces.** They can hold prompts, answers, and what a tool was given or gave back, and all of it crosses your network to the machine the run is on. The connector holds one answer at a time in memory, takes the names and ids on [this list](opentelemetry.md#what-it-reads) and drops the rest. None of the rest gets into the report, the log or an error, and no trace is written to disk.

Which agent a call belongs to is worked out [as for trace files](opentelemetry.md#which-agent-a-call-belongs-to).

## Set it up

You need Jaeger 1.55 or later, or any 2.x, and agents that send it traces through one of the instrumentations on [the list](opentelemetry.md#what-it-reads).

| Field | Variable | Needed | What it is |
|---|---|---|---|
| url | `TRUSTABL_JAEGER_URL` | yes | The address Jaeger's web page opens at, for example `https://jaeger.corp.test`, with its base path when it has one. It must start with `https://`. Plain http is refused, also to `localhost`. |
| days | `TRUSTABL_JAEGER_DAYS` | no | How many days back to read, from 1 to 30. The default is 7. |
| token | `TRUSTABL_JAEGER_TOKEN` | no | A bearer token, on one line with no spaces. |
| user, password | `TRUSTABL_JAEGER_USER`, `TRUSTABL_JAEGER_PASSWORD` | no | A user and a password, sent as basic authentication. |

Jaeger has no TLS and no sign-in until somebody sets them up. Discover needs the first, because traces cross your network: turn on TLS in Jaeger, or put a proxy in front of it. This machine has to trust the certificate. Discover needs no sign-in where Jaeger asks for none. Where it does, or a proxy does, give a token, or a user and a password. With both, the source does not run.

```
TRUSTABL_JAEGER_URL=https://jaeger.corp.test trustabl-discover
```

Or run `trustabl-discover connect jaeger` to keep the address and the sign-in in the keychain. Leave the key empty when there is none. `connect` does not ask for `days`, so set its variable when you need it.

A server with multi-tenancy turned on wants to be told a tenant. This source names none, so it cannot read such a server, and the run says so.

### Join it with your other sources

An agent in the traces becomes one record with an agent from another source only when both have the same key, such as a Kubernetes workload. [The same attributes](opentelemetry.md#join-it-with-your-other-sources) do it as in trace files. That goes for an agent in two trace sources too: without such a key, it is one record in each.

## Least permissions

Read access to the two paths above, with `GET` only. Jaeger has no roles, so whoever may ask it for traces may ask for all of them. Where a sign-in is wanted, make one for this source alone. Then you can tell its requests apart, and take it away again.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| `GET /api/v3/services` | 1 | |
| `GET /api/v3/traces` | S, 1 more for each service with long traces, and up to 3 more for each with more traces than one run reads | S is the number of services, 1,000 at most. Sends `query.service_name`, `query.start_time_min`, `query.start_time_max` and `query.num_traces`. The last 3 also send `query.attributes`. |

When an answer is too large or takes too long, or the server fails to give one, the same question is asked again for 25 traces, then for 6 and for 1. After three services in a row with no answer, nothing more is asked.

The request budget for the `jaeger` API is 5,000 per pass. One answer may hold 32 MiB, and one run keeps 1,000,000 spans and 2,000 agents at most. A pass stops after 10 minutes. Services are asked about one after another, in the order of their names, so on a very large server the last ones may not be reached. The run then names `services-not-read`, or `pass-timeout` when its time was up.

## Audit events

Jaeger's documentation names no audit log, and the code of its query server writes no log line per request (seen on version 2.23.0). A proxy in front of it may log each request, with the name of the service and the times it asks for.

## What it cannot see

Traces show what ran while they were recorded, not everything an agent can do. So nothing in them ever makes a column read "none found".

Always named:

- `agents-not-instrumented`, `spans-sampled-out`, `mcp-servers-not-named`: as [for trace files](opentelemetry.md#what-it-cannot-see).
- `log-only-tools`: some tools report what they do as log records only, and Jaeger keeps none. The [OpenTelemetry](opentelemetry.md#who-uses-a-coding-agent) source reads those of Claude Code, Codex, Gemini CLI and Qwen Code from files.
- `traces-before-window`: only the last days are read, as many as `days` says. An agent that has not run since then is not seen. A server may also keep its traces for a shorter time than that, and does not say so.

Named when it happens:

- `older-traces-not-read`: a service has more traces than one run reads, or may have. An agent that ran only in the others is missing. Before Jaeger 2.19 that is more likely, because the traces of agents cannot be asked for by themselves. Jaeger's documentation does not promise that the ones it gives are the newest.
- `traces-unreadable`: some traces could not be read, because the server did not give them, gave something other than its API documents, or had been sent all the requests of the budget.
- `services-not-read`: some services were not asked about. The server knows more than 1,000, or the run came to another limit before them, or the server had stopped answering. The first ones in the order of their names were asked about.
- `agent-parts`, `coding-agents-without-machine`, `coding-agents-without-person`: there is a coding agent in the traces, and they do not say this of it. None of the three makes the source count as read in part.
- `no-spans`, `spans-not-recognized`, `spans-without-agent`, `services-not-named`, `agents-left-out`, `workloads-not-joined`, `values-left-out`: as [for trace files](opentelemetry.md#what-it-cannot-see).

The run prints how many spans it read, how many it tied to an agent, how many name no agent and how many it did not recognize. The HTML report shows the same numbers under Sources.

## Feedback

Run `trustabl-discover feedback jaeger`. It writes `./trustabl-discover-feedback/jaeger-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or the name of a service. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
