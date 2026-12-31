# Amazon ECS

Source id `cloud-ecs`. Fills: found. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real AWS account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads the running tasks of every ECS cluster in the regions you name, and reports each agent among their containers. An agent is named by its container in its service or task family, as `resource:aws-ecs:<account>/<region>/<cluster>/<workload>/<container>`, so a new image for that container is still the same agent. Where a workload runs more than one agent, each shows with its container's name added, such as `crew/planner`. The image's digest links the agent to the code it was built from. It runs in phase 2, after the repo sources, because one sign of an agent is an image built from a repo where agents were found.

A container is reported as an agent when any of these is true:

- Its task definition has the label `trustabl.ai/agent` on the container (confidence 100). The value is `true` (which skips known sidecar containers such as `istio-proxy`) or a comma-separated list of container names. `trustabl.ai/agent-type` set to `mcp_server` makes it an MCP server.
- Its image was built from a repo with an agent in its code (confidence 90). The run finds the agent through a source such as GitHub, or in a repo you give it with `--repo`. An agent that a workflow of the repo starts does not count: it runs in CI and is not in the image. This needs the `registries` setting.
- It is handed a model provider's key by name, in an environment variable or a secret, from a fixed list of names such as `OPENAI_API_KEY` or `ANTHROPIC_API_KEY` (confidence 70). The variable or secret can be in the task definition, or the variable can be one that a running task was given when it started (an override of that container). The value is never read. Variables that come from a file in S3 (`environmentFiles`) are not seen, since no ECS answer names them.

## What it reads

All ECS calls are `POST` to `https://ecs.<region>.amazonaws.com/` (`.cn` added in China regions), signed with Signature Version 4, one operation per call.

- `POST /ECS.ListClusters`: cluster ARNs, 100 per page.
- `POST /ECS.ListTasks`: running task ARNs of a cluster (`desiredStatus` RUNNING), 100 per page.
- `POST /ECS.DescribeTasks`: 100 tasks per call. Keeps the group, the task definition ARN, each container's name, image and image digest, and of each container override the container's name and the names of its environment variables. Override values are never decoded.
- `POST /ECS.DescribeTaskDefinition`: once per task definition per region. Keeps each container's name, the names of its environment variables and secrets, and its Docker labels (only the two `trustabl.ai` labels above are used). Environment and secret values are never decoded.
- Image labels, only from registries you list (see Footprint): the registry's anonymous pull API reads an image's manifest and config for the label `org.opencontainers.image.source` (or `org.label-schema.vcs-url`). The connector sends no AWS credential to a registry, so private ECR images are not read.

## Set it up

You need an AWS account with ECS clusters, and an IAM role with the permissions below.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| regions | `TRUSTABL_CLOUD_ECS_REGIONS` | yes | Comma-separated AWS regions, for example `us-east-1`. Sign-in goes to the first one. |
| registries | `TRUSTABL_CLOUD_ECS_REGISTRIES` | no | Comma-separated registries whose image labels may be read, each by its host with no path: `ghcr.io`, not `ghcr.io/acme`. With none, no label is read. |
| role_arn | `TRUSTABL_CLOUD_ECS_ROLE_ARN` | no | Another IAM role to assume. |
| external_id | `TRUSTABL_CLOUD_ECS_EXTERNAL_ID` | no | The external id that role requires. |

Set the regions, and the source reads with the IAM role of the place it runs on: the task role of an ECS task, the role of an EKS pod (from EKS Pod Identity or IAM roles for service accounts) or the role of an EC2 instance.

```sh
export TRUSTABL_CLOUD_ECS_REGIONS=us-east-1
trustabl-discover --only cloud-ecs
```

With `role_arn`, that role assumes the one you name, for example to read another account.

In the [Docker image](../docker.md#read-aws-with-an-iam-role), a role is the only way to read AWS. Outside it, the source also uses an AWS profile that it finds on the machine, and that comes before the role of a task or an instance. [credentials.md](../credentials.md#aws-outside-the-docker-image) says what else the source takes there.

The role is used without asking when the regions come from `TRUSTABL_CLOUD_ECS_REGIONS` or the keychain. When a region was only found on the machine, the role counts as borrowed: it is used only when you name the source with `--only cloud-ecs` or say yes when a run in a terminal asks. When no role is found, the source is reported as not connected and the run prints what to set. On a machine that is not an EC2 instance, `AWS_EC2_METADATA_DISABLED=true` skips the short wait for an instance role.

Detect reads local signals only and never calls AWS or a metadata address. It takes the region from `AWS_REGION` or `AWS_DEFAULT_REGION`, and notices, by name only, the variables that offer a role: `AWS_CONTAINER_CREDENTIALS_RELATIVE_URI`, `AWS_CONTAINER_CREDENTIALS_FULL_URI` and `AWS_WEB_IDENTITY_TOKEN_FILE`. An EC2 instance's role shows no sign, so set the regions variable there.

Where there is a keychain, `trustabl-discover connect cloud-ecs` stores the regions in it.

## Least permissions

`ecs:ListClusters`, `ecs:ListTasks`, `ecs:DescribeTasks` and `ecs:DescribeTaskDefinition`. Nothing else is needed. A broader identity adds nothing the connector uses, and the code does not refuse or warn on one. `DescribeTaskDefinition` can return environment values to the connector. It decodes names only and drops the rest. `DescribeTasks` can return values of override variables, which are treated the same way.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| STS `AssumeRole` | 1 with `role_arn`, else 0 | Session name `trustabl-discover`. |
| STS `GetCallerIdentity` | 1 without `role_arn`, else 0 | Checks the role before any read. |
| `POST /ECS.ListClusters` | per region: ceil(C / 100), at least 1 | C is the clusters in the region. |
| `POST /ECS.ListTasks` | per cluster: ceil(T / 100), at least 1 | T is the running tasks. |
| `POST /ECS.DescribeTasks` | per cluster: ceil(T / 100) | |
| `POST /ECS.DescribeTaskDefinition` | per region: D | D is distinct task definitions of running tasks. |
| Registry reads | per distinct image digest in a listed registry: 2 to 5 | Manifest and config (2). When the registry answers the first manifest request with 401 and asks for a token, add the token request and the manifest again (2 more in all, with the config reusing the token). An image that is an index adds one more manifest. Each redirect (for example to a storage host) adds a request, at most 5 followed per fetch. Not at all with no `registries`. The code sets no path template for these requests, so the request log shows each path segment as `{}`. |

Total: STS (0 to 1) + for each of N regions, max(1, ceil(C / 100)) + D + the sum over clusters of (max(1, ceil(T / 100)) + ceil(T / 100)), + registry reads. STS runs once per run and goes through the AWS SDK, so it is not in the budget.

The request budgets are the default 10,000 each for the `ecs` API and for the `registry` API (the connector sets none). A listing stops at 1,000 pages. A spent `ecs` budget stops the pass, and the report names a gap. A spent `registry` budget only leaves image labels unread (gap `image-labels-unread`). Image label reading stops after 2 minutes. A digest whose read failed is not asked again for 10 minutes. A throttled ECS request is sent again up to 3 times, each try counting. Busy answers (429, 502, 503, 504) are also retried by the shared client, each try counting. A pass stops after 10 minutes.

## Audit events

The connector signs in (an STS call), then sends `POST` calls for list and describe operations, which only read. An assumed role's session carries the name `trustabl-discover` in your audit trail, as the code states. Whether AWS records the ECS reads is not verified. Check your AWS audit log after a first run. A registry you list will see anonymous pull requests from this machine, and so will the token service it names.

## What it cannot see

- `agents-without-signs`: a workload that runs an agent but carries none of the signs above is not seen. Always named. This covers a provider key that reaches a container only through a file in S3 (`environmentFiles`, in the definition or in an override): no ECS answer names the variables in it, and the file is not read.
- `regions`: a region's clusters could not be listed.
- `clusters`: a cluster's tasks or a task definition could not be read.
- `unrecognised-resources`: a cluster ARN is not of the shape this reads, so the cluster was left out.
- `image-labels-unread`: you listed registries, and an image's registry is not one of them, or its labels could not be read, or its container has not started yet, so whether a repo built it is not known.
- `images-without-digest`: a container runs an image with no digest to name it, or a container that shows a sign of an agent has not started yet, so it has no digest.
- `values-left-out`: a name or value did not fit the report format and was left out. The name of a cluster or a service of more than 128 characters is cut instead, and ends in a short hash of the whole name.

## Feedback

Run `trustabl-discover feedback cloud-ecs`. It writes `./trustabl-discover-feedback/cloud-ecs-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
