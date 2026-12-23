# Amazon ECS

Source id `cloud-ecs`. Fills: found, access. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real AWS account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads the running tasks of every ECS cluster in the regions you name, and reports each agent among their containers. An agent is named by its container in its service or task family, as `resource:aws-ecs:<account>/<region>/<cluster>/<workload>/<container>`, so a new image for that container is still the same agent. The image's digest links the agent to the code it was built from. It runs in phase 2, after the repo sources, because one sign of an agent is an image built from a repo where agents were found.

A container is reported as an agent when any of these is true:

- Its task definition has the label `trustabl.ai/agent` on the container (confidence 100). The value is `true` (which skips known sidecar containers such as `istio-proxy`) or a comma-separated list of container names. `trustabl.ai/agent-type` set to `mcp_server` makes it an MCP server.
- Its image was built from a repo the run found agents in (confidence 90). This needs the `registries` setting.
- It is handed a model provider's key by name, in an environment variable or a secret, from a fixed list of names such as `OPENAI_API_KEY` or `ANTHROPIC_API_KEY` (confidence 70). The value is never read.

## What it reads

All ECS calls are `POST` to `https://ecs.<region>.amazonaws.com/` (`.cn` added in China regions), signed with Signature Version 4, one operation per call.

- `POST /ECS.ListClusters`: cluster ARNs, 100 per page.
- `POST /ECS.ListTasks`: running task ARNs of a cluster (`desiredStatus` RUNNING), 100 per page.
- `POST /ECS.DescribeTasks`: 100 tasks per call. Keeps the group, the task definition ARN, and each container's name, image and image digest.
- `POST /ECS.DescribeTaskDefinition`: once per task definition per region. Keeps each container's name, the names of its environment variables and secrets, and its Docker labels (only the two `trustabl.ai` labels above are used). Environment and secret values are never decoded.
- Image labels, only from registries you list (see Footprint): the registry's anonymous pull API reads an image's manifest and config for the label `org.opencontainers.image.source` (or `org.label-schema.vcs-url`). The connector sends no AWS credential to a registry, so private ECR images are not read.

## Set it up

You need an AWS account with ECS clusters.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| regions | `TRUSTABL_CLOUD_ECS_REGIONS` | yes | Comma-separated AWS regions, for example `us-east-1`. The first one is where a role is assumed and the default chain is asked. |
| registries | `TRUSTABL_CLOUD_ECS_REGISTRIES` | no | Registries whose image labels may be read, for example `ghcr.io`. With none, no label is read. |
| role_arn | `TRUSTABL_CLOUD_ECS_ROLE_ARN` | no | An IAM role to assume. |
| external_id | `TRUSTABL_CLOUD_ECS_EXTERNAL_ID` | no | The external id the role requires. |
| profile | `TRUSTABL_CLOUD_ECS_PROFILE` | no | A profile of your AWS shared config. |
| access_key_id | `TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID` | with form access_key | An access key id. Needs the secret too. |
| secret_access_key | `TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY` | with form access_key | The secret for that key. |
| session_token | `TRUSTABL_CLOUD_ECS_SESSION_TOKEN` | no | A session token, only with an access key. |

The simplest setup is a role and no key. Set the regions, and the source reads with the AWS SDK's default credential chain: an ECS task role, an EKS pod role, an EC2 instance role or a profile.

```sh
export TRUSTABL_CLOUD_ECS_REGIONS=us-east-1
trustabl-discover --only cloud-ecs
```

One credential form, `access_key`. The key is whole or left out: half a key is refused, never completed from the chain. If the keychain holds an entry that cannot be read, the source does not run, and `doctor` says so. A role in `role_arn` is assumed on top of either. Prefer a role over a long-lived key. A profile that runs a `credential_process` is refused; export its credentials with `aws configure export-credentials --format env`.

The chain is used without asking when the regions come from `TRUSTABL_CLOUD_ECS_REGIONS` or the keychain. When a region was only found on the machine, from `AWS_REGION` or a profile, the chain counts as borrowed: it is used only when you name the source with `--only cloud-ecs` or say yes when a run in a terminal asks. When the chain finds nothing, the source is reported as not connected and the run prints what to set. On a machine that is not an EC2 instance, `AWS_EC2_METADATA_DISABLED=true` skips the short wait for an instance role.

Detect reads local signals only and never calls AWS or a metadata address. It takes `AWS_ACCESS_KEY_ID` with `AWS_SECRET_ACCESS_KEY` (and `AWS_SESSION_TOKEN`), or the older `AWS_ACCESS_KEY` with `AWS_SECRET_KEY`, as the key, `AWS_PROFILE` as the profile, and the region from `AWS_REGION`, `AWS_DEFAULT_REGION` or the profile's region in `~/.aws/config`. It also notices `~/.aws/credentials`, `~/.aws/config` and, by name only, the variables that offer a role: `AWS_CONTAINER_CREDENTIALS_RELATIVE_URI`, `AWS_CONTAINER_CREDENTIALS_FULL_URI` and `AWS_WEB_IDENTITY_TOKEN_FILE`. An EC2 instance's role shows no sign, so set the regions variable there.

A key found in the `AWS_` variables is borrowed: under `--yes` or in CI it is used only when you name the source with `--only cloud-ecs`. Run `trustabl-discover connect cloud-ecs` to store the regions in the keychain, with a key or with none.

## Least permissions

`ecs:ListClusters`, `ecs:ListTasks`, `ecs:DescribeTasks` and `ecs:DescribeTaskDefinition`. Nothing else is needed. A broader identity adds nothing the connector uses, and the code does not refuse or warn on one. `DescribeTaskDefinition` can return environment values to the connector. It decodes names only and drops the rest.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| STS `AssumeRole` | 1 with `role_arn`, else 0 | Session name `trustabl-discover`. |
| STS `GetCallerIdentity` | 1 with the default chain and no role, else 0 | |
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

- `agents-without-signs`: a workload that runs an agent but carries none of the signs above is not seen. Always named.
- `regions`: a region's clusters could not be listed.
- `clusters`: a cluster's tasks or a task definition could not be read.
- `unrecognised-resources`: a cluster ARN is not of the shape this reads, so the cluster was left out.
- `image-labels-unread`: you listed registries, and an image's registry is not one of them, or its labels could not be read, so whether a repo built it is not known.
- `images-without-digest`: a container runs an image with no digest to name it.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback cloud-ecs`. It writes `./trustabl-discover-feedback/cloud-ecs-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
