# OpenTelemetry

Source id `opentelemetry`. Fills: found, access. Mode: snapshot.

**Live-tested on 2026-12-30 with a self-hosted OpenTelemetry Collector.** The live check read what the file exporter of Collector Contrib 0.167.0 wrote: one file, a folder of rotated files, and files that were compressed or in Protobuf, which the run named with the setting to change. The traces came from the OpenAI Agents SDK and LangGraph with OpenInference, from LiteLLM, and from spans sent with OpenTelemetry's own SDK. Each agent was there with its tools, models and MCP servers and the time it was last seen, and an agent in a Kubernetes workload became one record with what the cluster says of it. One with a quote and a bar in its name was found too, but shows without that name, which does not fit the report. Its tests also run against made-up traces in each format below. The Vercel AI SDK, versions 6 and 7, was checked before that, with spans written through the Collector's own JSON code. If you run it on another version, please [send feedback](#feedback).

**What coding agents send was checked with real records of Claude Code only.** The log records were 29 of two short sessions of version 2.1.358 on Windows, written by the same version of the Collector. The run listed both people and the one MCP server whose name was sent. No id, machine name, prompt or other text from the records was in the report, the state or what the run prints. No session with approvals off was among them, and none on a Mac. The traces were of seven more sessions, of versions 2.1.325 and 2.1.358, with the log records of the same sessions beside them. The run listed each person once, with the tools from the traces. Three sessions were run as an agent that a company built would run it, two for a customer each under a service of its own name, and one with a Kubernetes workload on its resource. The run listed those two agents, with no customer among the people. Two more sessions had three MCP servers each, and the log records of one of them left the names out. The run listed each server once, by its name in the settings. The others have not been checked with real records: the tests for Codex, Gemini CLI, GitHub Copilot, Goose, OpenClaw and Qwen Code read records made after the makers' source code and documentation.

It reads the files an OpenTelemetry Collector writes:

- **Traces** show each instrumented agent in them: the tools, MCP servers, models and data sources it was seen using, and when it last ran. Claude Code, Gemini CLI, GitHub Copilot, Goose and Qwen Code send traces too, and are [listed by their own name](#coding-agents-in-traces).
- **Log records** show who uses Claude Code, Codex, Gemini CLI and Qwen Code, which MCP servers they have there, and whether a session ran with approvals or the sandbox off. An agent that your company builds with Claude Code sends them too, and is [an agent of its own](#an-agent-that-your-company-builds-with-one).

It reads files only. It opens no port, receives nothing over the network and asks nothing of the Collector. Traces that you keep in [Jaeger](jaeger.md) or [Grafana Tempo](tempo.md) are read there, by a source for each. Log records are read from files only, not from a log store.

An agent in traces is a service and an agent's name in it, as `platform:opentelemetry:<service>/<agent>`, with the service's namespace first when it has one. When the traces also say which workload the agent runs in, the id carries a mark for it, because the same agent can run in two. In the report, an agent that only its traces show is listed with the cloud workloads. A coding agent is [one person's use of one program](#who-uses-a-coding-agent).

## What it reads

### Traces

A line of traces is one batch of spans as OTLP JSON. From each span the connector takes its ids, its kind, its times and the name of the tracer that made it, and only the attributes in this list:

| Written by | Attributes read |
|---|---|
| GenAI semantic conventions | `gen_ai.operation.name`, `gen_ai.agent.name`, `gen_ai.agent.id`, `gen_ai.tool.name`, `gen_ai.data_source.id`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.provider.name`, `gen_ai.system`, `aws.bedrock.knowledge_base.id` |
| MCP semantic conventions | `mcp.method.name`, and next to it `server.address` and `server.port` |
| Microsoft Agent Framework, Google ADK, for the name of an MCP server | `microsoft.tool.server.name`, `gcp.mcp.server.destination.id` |
| Claude Code, GitHub Copilot in VS Code, OpenClaw, for the same | `anthropic.mcp.server.name`, `github.copilot.tool.parameters.mcp_server_name`, `openclaw.mcp.server` |
| OpenInference | `openinference.span.kind`, `agent.name`, `graph.node.name`, `graph.node.id`, `graph.node.parent_id`, `tool.name`, `llm.model_name`, `llm.request.model_name`, `embedding.model_name`, `reranker.model_name`, `llm.provider` |
| OpenLLMetry | `traceloop.span.kind`, `traceloop.entity.name`, `traceloop.workflow.name` |
| Vercel AI SDK | `ai.operationId`, `ai.telemetry.functionId`, `ai.model.id`, `ai.toolCall.name` |
| [Coding agents](#coding-agents-in-traces) | `session.id`, `gen_ai.conversation.id` |
| The resource, which says what sent the spans | `service.name`, `service.namespace`, `deployment.environment.name`, `deployment.environment`, `gen_ai.main_agent.name`, `k8s.cluster.name`, `k8s.namespace.name`, `k8s.deployment.name`, `k8s.statefulset.name`, `k8s.daemonset.name`, `k8s.cronjob.name`, `k8s.container.name`, `k8s.pod.name`, `container.image.repo_digests`, `vcs.repository.url.full`, `cloud.resource_id`, `session.id` |

### Log records of coding agents

A line of log records is one batch too. The name of the logger or of the event says which program wrote a record, and one of any other program is passed over. From each record the connector takes its times, and only the attributes in this list:

| Written by | On the event | Attributes read |
|---|---|---|
| All four programs | Any | `event.name`, `user.email`, `enduser.id`, `session.id`, `conversation.id` |
| Claude Code | `mcp_server_connection` | `server_name`, `status` |
| Claude Code | `tool_decision`, `safety_event` | `permission_mode` |
| Claude Code | `permission_mode_changed` | `from_mode`, `to_mode` |
| Codex | `codex.conversation_starts` | `mcp_servers`, `approval_policy`, `sandbox_policy` |
| Gemini CLI, Qwen Code | `config` | `mcp_servers`, `approval_mode` |
| Gemini CLI | `plan.approval_mode_switch` | `from_mode`, `to_mode` |
| Gemini CLI | `plan.approval_mode_duration` | `mode` |
| Gemini CLI, Qwen Code | `conversation_finished` | `approvalMode` |
| The resource, which says which program it is, and where it runs | | Those of the resource [in traces](#traces), and `enduser.id`, `user.email`, `os.type`, `host.id`, `host.name` |

The events of Gemini CLI and Qwen Code have the program's name in front, as in `gemini_cli.config`.

### What is dropped

**Everything else is dropped while the line is read, and never kept.** Traces and log records can hold prompts, answers, system instructions, commands, file paths, what a tool was given and what it gave back, ids of people and accounts, costs and token counts. None of that is read, and neither are span names, span events, links and statuses, or the text of a log record. An attribute that nobody put on a list above is dropped too. A name from the lists that does not look like a name (too long, with line breaks, or shaped like a secret) is left out of the report and counted under `values-left-out`.

What is kept of a person is the address that a coding agent's log records give, as its owner. An agent that your company built can name a customer there, and that address is not kept. With [`--pseudonymize`](../pseudonymize.md), a stand-in takes its place and that of a machine's name. The id of a coding agent's session only serves to count the session once, and to put its traces and its log records together. It is hashed at once, and no output holds it.

### Which agent a call belongs to

Most spans of a tool or a model do not name their agent. The connector finds it in this order:

1. The agent the span names.
2. The nearest agent above it in the trace, when that is one of the same service. The two can be in different files.
3. The main agent of its program, when the resource names one.
4. The nearest agent above it, of another service: a tool server's own spans belong to the agent that called it.
5. For a call to a tool or an MCP server: the only agent in the workflow around it. LangGraph puts an agent's tool calls beside its runs. A model or data that the workflow uses outside of those runs is not the agent's.

An agent's run that carries no name takes its service's name. `unknown_service`, which an SDK writes when nobody set one, names no agent. A call that belongs to no agent is counted and named under `spans-without-agent`, never given to one.

The same span in two files, such as after a retry or in a copy, counts once. A span with no usable time counts as of when its file was last written.

### Coding agents in traces

A coding agent sends spans about itself, and some of them name a mode or a subagent, such as `Explore`. None of those is an agent of its own: what they used, the program used. Two names together tell which program it is, that of its tracer and that of its service:

| Program | Tracer | Service |
|---|---|---|
| Claude Code | `com.anthropic.claude_code.tracing` | `claude-code`, `claude-code-desktop` |
| Gemini CLI | `gemini-cli` | `gemini-cli` |
| GitHub Copilot | `copilot-chat` | `copilot-chat` |
| GitHub Copilot | `github.copilot` | `github-copilot` |
| Goose | `goose` | `goose` |
| Qwen Code | `qwen-code` | `qwen-code` |

Below such a span, those of another tracer in the same service are the program's too. Its record gives no environment and joins no image or repository, because one session's are not those of the next.

Its spans are read like those of any other program in three cases:

- **Its service has another name.** An agent that your company builds with the Claude Agent SDK or the GitHub Copilot SDK sends the same spans as the program that people use. Give it a name of its own, for example with `OTEL_SERVICE_NAME`, or it is listed as Claude Code or GitHub Copilot.
- **Its resource says that it runs in a cluster or on AgentCore.** The name of a Kubernetes pod, container or workload is enough. That of a cluster or a node is not, because a Collector can add its own.
- **Another agent's run is above it in the trace.** That agent uses it, so what it calls belongs to that agent, as above.

### Who uses a coding agent

One person's use of one program is one agent, and that person is its owner. Ten sessions of one person are one agent, and the same session in two files counts once. Two people are two agents.

- **Who** is the address the program sends in its log records, or [one that you add](#say-who-uses-it). When only some records of a session give it, the others count for the same person. Records that name nobody are one agent for each program, with no owner (`people-not-named`). A record is no proof: whoever can reach your Collector can send one with another person's address, so keep it closed to others.
- **On which machine** is known for a Mac only, and only when [its records say so](#join-it-with-your-other-sources). With no machine, one coding agent can be listed twice: by its person here, and by its machine in another source (`coding-agents-without-machine`).
- **Its traces** go to the person and the machine that the log records of the same session name. Who used the program is not read from the traces themselves, so a session with traces alone has no owner (`coding-agents-without-person`). For GitHub Copilot and Goose that is always so, because their log records are not read.
- **MCP servers** are those that its log records say it connected to or started with, by the names they have in its settings, and those whose tools it called, by its traces. Claude Code changes a name in its traces: a space, a dot and most other marks become an underscore, so `Team notes.v2` is `Team_notes_v2` there. When its log records, a scan of the same machine or another source give the name as people wrote it, the server is listed once, by that name.
- **Approvals and the sandbox** have the same flags as on a [scanned machine](../endpoint.md#what-a-coding-agent-runs-with), with the last time a session ran like that:

| Flag | Claude Code | Codex | Gemini CLI, Qwen Code |
|---|---|---|---|
| `approvals_off` | `bypassPermissions` | `never` | `yolo` |
| `sandbox_off` | Not in its records | `danger-full-access` | Not in their records |

Older versions of Codex say `never` for every headless run (`codex exec`), because nobody is there to ask. A person can turn approvals off for one session, with nothing in the settings that a scan could find. A session that asked says nothing of the next one either, so privileged access never reads "none found" because of these records.

### An agent that your company builds with one

An agent built with the Claude Agent SDK runs Claude Code, so it sends the same log records. Its maker's documentation shows how to put the customer it works for into them, with the same `enduser.id` that can say who uses the program. Such an agent is told apart as it is [in traces](#coding-agents-in-traces): its service has a name of its own, or its resource says that it runs in a cluster or on AgentCore. It has no owner, and whom it worked for is not in the report (`people-not-listed`). Whether it ran with approvals off is not shown.

It is listed by the name that its traces give it, or else by its service's. When its traces and its log records have the same resource attributes, it is listed once, with the MCP servers that both name. When its traces show several agents, the one that starts the others gets the servers of the log records. When none does, an agent with the service's name gets them.

Three things to know:

- **Give the service a name of its own,** for example with `OTEL_SERVICE_NAME`. An agent that keeps the name `claude-code`, does not say that it runs in a cluster and names a customer is listed as that customer's Claude Code. So is any whose records have lost their `service.name` on the way.
- **An agent built with Codex is not told apart,** because Codex names its service after the program that started it.
- **Leave the service's name of a program that people use as it is.** Under another name it counts as an agent of your company, and so does one that they use in a cluster, such as in a dev container on Kubernetes. It is still a person's when that person signed in to the program, which then says so itself.

## Set it up

Your agents have to send traces, through one of the instrumentations above, to a Collector that writes them to files. Claude Code, Codex, Gemini CLI and Qwen Code send it log records once you [turn that on](#turn-it-on-in-the-coding-agents). Add the `file` exporter to a pipeline for each, next to any you already have there. One exporter serves both, and you can leave out the pipeline you do not need:

```yaml
processors:
  transform/agents:
    log_statements:
      - keep_keys(log.attributes, ["event.name", "user.email", "enduser.id", "session.id", "conversation.id", "server_name", "status", "permission_mode", "from_mode", "to_mode", "mcp_servers", "approval_policy", "sandbox_policy", "approval_mode", "mode", "approvalMode"])
      - keep_keys(resource.attributes, ["service.name", "service.namespace", "deployment.environment.name", "deployment.environment", "gen_ai.main_agent.name", "k8s.cluster.name", "k8s.namespace.name", "k8s.deployment.name", "k8s.statefulset.name", "k8s.daemonset.name", "k8s.cronjob.name", "k8s.container.name", "k8s.pod.name", "container.image.repo_digests", "vcs.repository.url.full", "cloud.resource_id", "enduser.id", "user.email", "os.type", "host.id", "host.name"])
      - set(log.body, "")

exporters:
  file/agents:
    path: /var/lib/otelcol/agents/agents.jsonl
    format: json
    rotation:
      max_megabytes: 100
      max_backups: 20

service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [file/agents]
    logs/agents:
      receivers: [otlp]
      processors: [transform/agents]
      exporters: [file/agents]
```

- Keep `format: json`, which is the default. Set no `compression` and no `encoding`: a compressed or binary file is not read, and the run names it.
- Without `rotation` or `append: true`, the exporter empties its file each time the Collector starts.
- Put the exporter in a pipeline with no sampling, or the report shows only what was sampled.
- Give each program a name of its own, for example through `OTEL_SERVICE_NAME`. Agents of the same name in two programs without one are shown as one agent. Leave the name of a coding agent that people use as it is, because it is [known by it](#coding-agents-in-traces).
- On Linux, the exporter makes files that every account on the machine can read. Traces can hold prompts, so keep the folder where only the people who need it can get in.
- `transform/agents` leaves only what Discover reads of a log record, so no prompt, command or tool input of a coding agent gets into the file that way. The report is the same with it and without it. It needs a Collector with the `transform` processor, such as the Contrib build.
- Every program that sends its logs to the same receiver gets into the file. The records of other programs are passed over (`log-and-metric-lines`), but take up room. A receiver of their own for the coding agents avoids that.
- A `resource_detection` processor (`resourcedetection` in older versions) puts the Collector's own machine in the place of a coding agent's. Keep it out of `logs/agents`, or set `override: false` on it.
- A `k8s_attributes` processor (`k8sattributes` in older versions) adds the pod that a connection comes from. For a person's program behind a proxy in your cluster that is the proxy's pod, and the program then counts as an agent of your company. Keep the processor out of the pipelines that people's machines send to.

Then point Discover at the file, or at a folder of them:

```
TRUSTABL_OPENTELEMETRY_PATH=/var/lib/otelcol/agents trustabl-discover
```

In the [Docker image](../docker.md), mount the folder and give its path inside the container.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| path | `TRUSTABL_OPENTELEMETRY_PATH` | yes | A file of traces or log records, or a folder of them, on this machine or a drive it has mounted. Rotated files and folders in the folder are read too. An address (`https://...`) is refused. |

The connector takes no credential, so there is nothing to connect. The Collector can go on writing while the files are read: a last line that is not finished yet is counted and left out. When it starts a new file at the very moment the folder is listed, the next run reads what this one missed.

### Turn it on in the coding agents

None of the four programs sends anything to your Collector until you set it up. Try it in one person's own settings first, then set it for everyone in the settings your organization manages. Their records say who works with which program and when, so tell people before you collect them.

They also send more than this page reads. The `transform/agents` processor keeps it out of the file, but it does reach the Collector, and every other place your log pipelines send to:

| Program | What it also sends unless you hold it back | How to hold it back |
|---|---|---|
| Claude Code | No prompt, answer, command or tool input | Leave its `OTEL_LOG_` switches off |
| Codex | What each tool was given, such as a command, and the first 2,048 bytes of what came back | `tool_result` with `max_bytes = 0` holds back what came back. Its documentation names no setting for what a tool was given. |
| Gemini CLI | Prompts, answers, what each tool was given, and the command line it was started with | `"logPrompts": false` holds back all but the command line, which can hold a prompt too |
| Qwen Code | Prompts, answers, and what each tool was given | `"logPrompts": false` holds back prompts and answers |

**Claude Code**, in its [managed settings](https://code.claude.com/docs/en/managed-settings) or in `~/.claude/settings.json`:

```json
{
  "env": {
    "CLAUDE_CODE_ENABLE_TELEMETRY": "1",
    "OTEL_LOGS_EXPORTER": "otlp",
    "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc",
    "OTEL_EXPORTER_OTLP_ENDPOINT": "https://collector.corp.test:4317"
  }
}
```

- **`OTEL_LOG_TOOL_DETAILS=1` adds the names of its MCP servers, and much more:** the commands it runs, what each tool was given, such as file paths and web addresses, and full error messages. Without it, the report says that the names are switched off (`mcp-server-names-off`), not that there is no server. Its [traces](#coding-agents-in-traces) name a server without this switch, once one of its tools was called. A [scan of the machine](../endpoint.md) finds the servers without it too.
- `OTEL_RESOURCE_INCLUDE_HOST=1` adds the id and the name of the machine, from version 2.1.326 on. An agent on a Mac is joined to that Mac only with it.
- It names a person who signed in with a Claude account. With an API key or a cloud provider it names nobody.

Its maker's page is [Monitoring](https://code.claude.com/docs/en/monitoring-usage).

**Codex**, in [`requirements.toml`](https://learn.chatgpt.com/docs/enterprise/managed-configuration) for everyone or in `~/.codex/config.toml`:

```toml
[otel]
exporter = { otlp-grpc = { endpoint = "https://collector.corp.test:4317" } }
tool_result = { max_bytes = 0 }
```

It names a person who signed in with ChatGPT. With an API key it names nobody. Its maker's page is [Observability and telemetry](https://learn.chatgpt.com/docs/config-file/config-advanced#observability-and-telemetry).

**Gemini CLI**, in its system settings for everyone or in `~/.gemini/settings.json`:

```json
{
  "telemetry": {
    "enabled": true,
    "target": "local",
    "otlpEndpoint": "https://collector.corp.test:4317",
    "logPrompts": false
  }
}
```

It names a person who signed in with Google. With an API key it names nobody. Its maker's page is [Observability with OpenTelemetry](https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/telemetry.md).

**Qwen Code**, in its system settings for everyone or in `~/.qwen/settings.json`:

```json
{
  "telemetry": {
    "enabled": true,
    "otlpEndpoint": "https://collector.corp.test:4317",
    "logPrompts": false,
    "resourceAttributes": { "enduser.id": "dana@corp.test" }
  }
}
```

It never names a person by itself, so `enduser.id` has to. Its maker's page is [Observability with OpenTelemetry](https://github.com/QwenLM/qwen-code/blob/main/docs/developers/development/telemetry.md).

#### Say who uses it

A coding agent whose records name nobody has no owner in the report. Give each person's program that person's address as the resource attribute `enduser.id`, for example with this variable:

```
OTEL_RESOURCE_ATTRIBUTES=enduser.id=dana@corp.test
```

Claude Code and Qwen Code document the variable. That Codex and Gemini CLI take it too was read in their source code, not tried. Only an address counts: the name or the number of an account names nobody. An address that the program sends itself comes first, for all the records of its session.

### Join it with your other sources

An agent in the traces becomes one record with an agent from another source only when both have the same key. A service's name alone never joins two records.

| Seen by | What the resource has to say |
|---|---|
| [Kubernetes](cluster-kubernetes.md) | `k8s.cluster.name`, `k8s.namespace.name`, `k8s.container.name`, and one of `k8s.deployment.name`, `k8s.statefulset.name`, `k8s.daemonset.name` or `k8s.cronjob.name`. The cluster's name has to be the one the Kubernetes source uses, which its `name` setting sets. |
| [Amazon Bedrock AgentCore](bedrock-agentcore.md) | The runtime's ARN, in `cloud.resource_id` or as the agent's `gen_ai.agent.id`. That AgentCore writes it there is not verified. |
| The [scan of a machine](../endpoint.md), [Fleet](fleet.md), [1Password](onepassword.md) | For a coding agent on a Mac, in its log records: `os.type` with `darwin`, and the Mac's hardware UUID in `host.id`. |

The record then keeps what the other source says, and gains the tools and MCP servers from the traces. When several agents run in one workload, or give the same ARN as their id, the one that starts the others is joined. When none does, none is, because the key would make them one agent (`workloads-not-joined`).

The traces alone can also say what an agent runs in, which is level 2 of its isolation readiness. They do when the agent's id is the ARN of its AgentCore runtime, or when the program it works in names that runtime, its pod (`k8s.pod.name`), its container in the pod (`k8s.container.name`), its workload, or its image by digest (`container.image.repo_digests`). These do not count:

- A program that only calls the agent, because the agent can run elsewhere. That is a client span with nothing below it that the agent did. Some libraries write the runs of their own agents as client spans too, so there a call to a model or a tool has to be below the run.
- Any other `cloud.resource_id`, because a Collector can add its own to all that it passes on.
- What a coding agent sends, because its sessions can run in different places.

The Collector's `k8s_attributes` processor can add the Kubernetes attributes, all but the cluster's name. List the ones you need in its `extract.metadata`. When a pod has several containers, the program itself has to send `k8s.container.name` or `container.id`, for example through `OTEL_RESOURCE_ATTRIBUTES`. A `resource` processor can add the cluster's name.

Of the coding agents, only Claude Code sends both that a Mac needs. On Windows and Linux, `host.id` is not an id that those sources read, and a machine's name is no proof that two machines are one, so nothing is joined there.

An agent on [Amazon ECS](cloud-ecs.md) is not joined: its key there holds the ECS service, which these attributes do not name. `container.image.repo_digests` and `vcs.repository.url.full` tie an agent to its image and its repository, but do not make them one record.

## Least permissions

Read access to the files, and to list the folder. The connector writes nothing there. It follows the path you give when that is a link, and no link under it, so a trace folder cannot lead it elsewhere on the machine. It opens regular files only, never a pipe or a device, and leaves files and folders whose name begins with a dot alone.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| none | 0 | It reads files and makes no network call. |

One run reads at most:

- 4 GiB of files, 1,000,000 spans and 100,000 different sets of names in them, the newest first. Each session of a coding agent counts as one such set. What is over is the oldest, and is named (`older-traces-not-read`).
- 100,000 files and folders under the path, in the order of their names (`files-over-limit`).
- 64 MiB or 2,000,000 values in one line. A line that holds more is passed over (`lines-too-long`).
- As many log records as the 4 GiB hold, because none is kept. The sessions, people and MCP servers in them can be 1,000,000 together. After that no older ones are read (`older-traces-not-read`).
- When there is no more room for spans, log records are read on, and the other way round.
- 200 MCP servers in one log record and 200 of one coding agent, with 100,000 different names in all. One over that is left out (`values-left-out`).
- 2,000 coding agents and 2,000 other agents, those seen last (`agents-left-out`).

A pass stops after 10 minutes. Files are read a piece at a time, so large ones cost time and little memory: on a desktop PC, a run over 2.9 GiB of traces with a million spans took 37 seconds and at most 275 MiB. Log records take about twice as long as traces of the same size, and about 40 MiB of memory (measured over 50 MB).

## Audit events

None. No service is called, so no vendor logs anything. If your system audits file access, it sees the reads.

## What it cannot see

Traces and log records show what ran while they were recorded, not everything an agent can do. So nothing in them ever makes a column read "none found".

Always named:

- `agents-not-instrumented`: an agent that sends no traces is not in them, and neither is a coding agent that is not set up to send log records.
- `spans-sampled-out`: a sampler can drop a trace before it is written, and the file does not say so.
- `log-only-tools`: some tools report what they do as log records only. Those of Claude Code, Codex, Gemini CLI and Qwen Code are read, and those of any other are not.
- `mcp-servers-not-named`: the conventions have no attribute for an MCP server's name. A server called over the network is named by its host, or by its service's name when only its own spans say which it is. One that a program starts on its own machine is named only when the program has an attribute of its own for it, as those [in the list above](#traces) do. GitHub Copilot in VS Code sends it only together with what is said and done (`captureContent`), and OpenClaw leaves out a name with a mark such as a slash. Of any other server, only the tools are listed.

Named when there is a coding agent:

- `agent-parts`: what it sends does not say which skills, hooks and plugins it has. A [scan of the machine](../endpoint.md#what-a-coding-agent-runs-with) does.
- `coding-agents-without-machine`: what it sends seldom gives a machine that another source knows, so one coding agent can be listed twice: here, and by its machine there.
- `coding-agents-without-person`: who uses it is not read from its traces, so one with no log records in the files has no owner.
- `people-not-listed`: an agent that [your company built with one](#an-agent-that-your-company-builds-with-one) names whom it worked for. That can be a customer, so nobody is listed.
- `mcp-server-names-off`: a coding agent has an MCP server and its log records leave out the name. The setting that adds it also sends commands and tool inputs, see [above](#turn-it-on-in-the-coding-agents).
- `people-not-named`: some log records do not say who uses the coding agent, so it has no owner. You can [add who](#say-who-uses-it).

Only the last two make the source count as read in part, because a setting changes them.

Named when it happens:

- `no-spans`: there was no span to read, and no log record of a coding agent, so this says nothing about whether there are agents.
- `spans-not-recognized`: spans were read, and none was written by an instrumentation in the list above. Your agents may use an instrumentation this connector does not know. It does not mean there are no agents.
- `spans-without-agent`: some calls to a tool, a model or a data source belong to no agent that the traces name.
- `services-not-named`: a program sent no `service.name`, so its agents cannot be told from those of the same name in another such program.
- `log-and-metric-lines`: the files also hold metrics, profiles or the log records of other programs, which are not read.
- `files-compressed`, `files-protobuf`: files in a form that is not read. The run says which, and which setting of the exporter to change.
- `files-not-traces`: files that hold no OpenTelemetry data.
- `files-unreadable`: files or folders that could not be opened. Nothing at the path counts too.
- `links-not-followed`: links under the path.
- `lines-too-long`, `lines-unreadable`: lines that were passed over in a file that was read otherwise.
- `files-over-limit`, `older-traces-not-read`, `agents-left-out`: a limit above was reached.
- `workloads-not-joined`: several agents run in one workload or give the same ARN, so none was joined with what another source says about it.
- `values-left-out`: a name did not fit the report format, or was one too many, and was left out.

The run prints how many spans it read, how many it tied to an agent, how many name no agent and how many it did not recognize, and how many log records and sessions of coding agents it read, and log records of agents built with one. The HTML report shows the same numbers under Sources.

## Feedback

Run `trustabl-discover feedback opentelemetry`. It writes `./trustabl-discover-feedback/opentelemetry-<date>.log` and prints a link to open an issue with the source, version and status filled in. This connector makes no calls, so the file holds only the version, the system, how the last recorded pass ended, how long it took and which gaps it named, never a path, a file name or anything from a trace or a log record. Read the file before you share it. Nothing is uploaded.
