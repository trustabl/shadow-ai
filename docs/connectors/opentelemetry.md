# OpenTelemetry traces

Source id `opentelemetry`. Fills: found, access. Mode: snapshot.

**Live-tested on 2026-12-30 with a self-hosted OpenTelemetry Collector.** The live check read what the file exporter of Collector Contrib 0.167.0 wrote: one file, a folder of rotated files, and files that were compressed or in Protobuf, which the run named with the setting to change. The traces came from the OpenAI Agents SDK and LangGraph with OpenInference, from LiteLLM, and from spans sent with OpenTelemetry's own SDK. Each agent was there with its tools, models and MCP servers and the time it was last seen, and an agent in a Kubernetes workload became one record with what the cluster says of it. One with a quote and a bar in its name was found too, but shows without that name, which does not fit the report. Its tests also run against made-up traces in each format below. The Vercel AI SDK, versions 6 and 7, was checked before that, with spans written through the Collector's own JSON code. If you run it on another version, please [send feedback](#feedback).

It reads the trace files an OpenTelemetry Collector writes, and reports each instrumented agent in them: the tools, MCP servers, models and data sources it was seen using, and when it last ran. It reads files only. It opens no port, receives nothing over the network and asks nothing of the Collector. Traces that you keep in [Jaeger](jaeger.md) or [Grafana Tempo](tempo.md) are read there, by a source for each.

An agent is a service and an agent's name in it, as `platform:opentelemetry:<service>/<agent>`, with the service's namespace first when it has one. When the traces also say which workload the agent runs in, the id carries a mark for it, because the same agent can run in two. In the report, an agent that only its traces show is listed with the cloud workloads.

## What it reads

A line of a trace file is one batch of spans as OTLP JSON. From each span the connector takes its ids, its kind and its times, and only the attributes in this list:

| Written by | Attributes read |
|---|---|
| GenAI semantic conventions | `gen_ai.operation.name`, `gen_ai.agent.name`, `gen_ai.agent.id`, `gen_ai.tool.name`, `gen_ai.data_source.id`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.provider.name`, `gen_ai.system`, `aws.bedrock.knowledge_base.id` |
| MCP semantic conventions | `mcp.method.name`, and next to it `server.address` and `server.port` |
| Microsoft Agent Framework, Google ADK | `microsoft.tool.server.name`, `gcp.mcp.server.destination.id` |
| OpenInference | `openinference.span.kind`, `agent.name`, `graph.node.name`, `graph.node.id`, `graph.node.parent_id`, `tool.name`, `llm.model_name`, `llm.request.model_name`, `embedding.model_name`, `reranker.model_name`, `llm.provider` |
| OpenLLMetry | `traceloop.span.kind`, `traceloop.entity.name`, `traceloop.workflow.name` |
| Vercel AI SDK | `ai.operationId`, `ai.telemetry.functionId`, `ai.model.id`, `ai.toolCall.name` |
| The resource, which says what sent the spans | `service.name`, `service.namespace`, `deployment.environment.name`, `deployment.environment`, `gen_ai.main_agent.name`, `k8s.cluster.name`, `k8s.namespace.name`, `k8s.deployment.name`, `k8s.statefulset.name`, `k8s.daemonset.name`, `k8s.cronjob.name`, `k8s.container.name`, `container.image.repo_digests`, `vcs.repository.url.full`, `cloud.resource_id` |

**Everything else is dropped while the line is read, and never kept.** Traces of agents can hold prompts, answers, system instructions, what a tool was given and what it gave back, user ids and addresses. None of that is read, and neither are span names, span events, links and statuses. An attribute that nobody put on this list is dropped too. A name from the list that does not look like a name (too long, with line breaks, or shaped like a secret) is left out of the report and counted under `values-left-out`.

### Which agent a call belongs to

Most spans of a tool or a model do not name their agent. The connector finds it in this order:

1. The agent the span names.
2. The nearest agent above it in the trace, when that is one of the same service. The two can be in different files.
3. The main agent of its program, when the resource names one.
4. The nearest agent above it, of another service: a tool server's own spans belong to the agent that called it.
5. For a call to a tool or an MCP server: the only agent in the workflow around it. LangGraph puts an agent's tool calls beside its runs. A model or data that the workflow uses outside of those runs is not the agent's.

An agent's run that carries no name takes its service's name. `unknown_service`, which an SDK writes when nobody set one, names no agent. A call that belongs to no agent is counted and named under `spans-without-agent`, never given to one.

The same span in two files, such as after a retry or in a copy, counts once. A span with no usable time counts as of when its file was last written.

## Set it up

Your agents have to send traces, through one of the instrumentations above, to a Collector that writes them to files. Add the `file` exporter to the Collector's traces pipeline, next to any exporter you already have there:

```yaml
exporters:
  file/agents:
    path: /var/lib/otelcol/agents/traces.jsonl
    format: json
    rotation:
      max_megabytes: 100
      max_backups: 20

service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [file/agents]
```

- Keep `format: json`, which is the default. Set no `compression` and no `encoding`: a compressed or binary file is not read, and the run names it.
- Without `rotation` or `append: true`, the exporter empties its file each time the Collector starts.
- Put the exporter in a pipeline with no sampling, or the report shows only what was sampled.
- Give each program a name of its own, for example through `OTEL_SERVICE_NAME`. Agents of the same name in two programs without one are shown as one agent.
- On Linux, the exporter makes files that every account on the machine can read. Traces can hold prompts, so keep the folder where only the people who need it can get in.

Then point Discover at the file, or at a folder of them:

```
TRUSTABL_OPENTELEMETRY_PATH=/var/lib/otelcol/agents trustabl-discover
```

In the [Docker image](../docker.md), mount the folder and give its path inside the container.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| path | `TRUSTABL_OPENTELEMETRY_PATH` | yes | A trace file, or a folder of them, on this machine or a drive it has mounted. Rotated files and folders in the folder are read too. An address (`https://...`) is refused. |

The connector takes no credential, so there is nothing to connect. The Collector can go on writing while the files are read: a last line that is not finished yet is counted and left out. When it starts a new file at the very moment the folder is listed, the next run reads what this one missed.

### Join it with your other sources

An agent in the traces becomes one record with an agent from another source only when both have the same key. A service's name alone never joins two records.

| Seen by | What the resource has to say |
|---|---|
| [Kubernetes](cluster-kubernetes.md) | `k8s.cluster.name`, `k8s.namespace.name`, `k8s.container.name`, and one of `k8s.deployment.name`, `k8s.statefulset.name`, `k8s.daemonset.name` or `k8s.cronjob.name`. The cluster's name has to be the one the Kubernetes source uses, which its `name` setting sets. |
| [Amazon Bedrock AgentCore](bedrock-agentcore.md) | The runtime's ARN, in `cloud.resource_id` or as the agent's `gen_ai.agent.id`. That AgentCore writes it there is not verified. |

The record then keeps what the other source says, and gains the tools and MCP servers from the traces. When several agents run in one workload, or give the same ARN as their id, the one that starts the others is joined. When none does, none is, because the key would make them one agent (`workloads-not-joined`).

The Collector's `k8sattributes` processor can add the Kubernetes attributes, all but the cluster's name. List the ones you need in its `extract.metadata`. When a pod has several containers, the program itself has to send `k8s.container.name` or `container.id`, for example through `OTEL_RESOURCE_ATTRIBUTES`. A `resource` processor can add the cluster's name.

An agent on [Amazon ECS](cloud-ecs.md) is not joined: its key there holds the ECS service, which these attributes do not name. `container.image.repo_digests` and `vcs.repository.url.full` tie an agent to its image and its repository, but do not make them one record.

## Least permissions

Read access to the files, and to list the folder. The connector writes nothing there. It follows the path you give when that is a link, and no link under it, so a trace folder cannot lead it elsewhere on the machine. It opens regular files only, never a pipe or a device, and leaves files and folders whose name begins with a dot alone.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| none | 0 | It reads files and makes no network call. |

One run reads at most:

- 4 GiB of files, 1,000,000 spans and 100,000 different sets of names in them, the newest first. What is over is the oldest, and is named (`older-traces-not-read`).
- 100,000 files and folders under the path, in the order of their names (`files-over-limit`).
- 64 MiB or 2,000,000 values in one line. A line that holds more is passed over (`lines-too-long`).
- 2,000 agents, those seen last (`agents-left-out`).

A pass stops after 10 minutes. Files are read a piece at a time, so large ones cost time and little memory: on a desktop PC, a run over 2.9 GiB of traces with a million spans took 37 seconds and at most 275 MiB.

## Audit events

None. No service is called, so no vendor logs anything. If your system audits file access, it sees the reads.

## What it cannot see

Traces show what ran while they were recorded, not everything an agent can do. So nothing in them ever makes a column read "none found".

Always named:

- `agents-not-instrumented`: an agent that sends no traces is not in them.
- `spans-sampled-out`: a sampler can drop a trace before it is written, and the file does not say so.
- `log-only-tools`: some coding agents report what they do as log records, which are not read. Claude Code and Codex CLI do. With its tracing beta on, Claude Code also sends spans: its model calls then count as calls of no agent, and its tool calls, which have attributes of their own, as not recognized. The scan of a machine finds both products.
- `mcp-servers-not-named`: the conventions have no attribute for an MCP server's name. A server called over the network is named by its host, or by its service's name when only its own spans say which it is. One that a program starts on its own machine is not named, but its tools are.

Named when it happens:

- `no-spans`: there was no span to read, so this says nothing about whether there are agents.
- `spans-not-recognized`: spans were read, and none was written by an instrumentation in the list above. Your agents may use an instrumentation this connector does not know. It does not mean there are no agents.
- `spans-without-agent`: some calls to a tool, a model or a data source belong to no agent that the traces name.
- `services-not-named`: a program sent no `service.name`, so its agents cannot be told from those of the same name in another such program.
- `log-and-metric-lines`: the files also hold logs, metrics or profiles, which are not read.
- `files-compressed`, `files-protobuf`: files in a form that is not read. The run says which, and which setting of the exporter to change.
- `files-not-traces`: files that hold no OpenTelemetry data.
- `files-unreadable`: files or folders that could not be opened. Nothing at the path counts too.
- `links-not-followed`: links under the path.
- `lines-too-long`, `lines-unreadable`: lines that were passed over in a file that was read otherwise.
- `files-over-limit`, `older-traces-not-read`, `agents-left-out`: a limit above was reached.
- `workloads-not-joined`: several agents run in one workload or give the same ARN, so none was joined with what another source says about it.
- `values-left-out`: a name did not fit the report format and was left out.

The run prints how many spans it read, how many it tied to an agent, how many name no agent and how many it did not recognize. The HTML report shows the same numbers under Sources.

## Feedback

Run `trustabl-discover feedback opentelemetry`. It writes `./trustabl-discover-feedback/opentelemetry-<date>.log` and prints a link to open an issue with the source, version and status filled in. This connector makes no calls, so the file holds only the version, the system, how the last recorded pass ended, how long it took and which gaps it named, never a path, a file name or anything from a trace. Read the file before you share it. Nothing is uploaded.
