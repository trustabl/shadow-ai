# Amazon Bedrock AgentCore

Source id `bedrock-agentcore`. Fills: found, access. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real AWS account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads the AgentCore control plane of one AWS account, in the regions you name, and reports each agent runtime and each gateway that serves MCP. A runtime is code you deployed, so it is a workload, or an MCP server when it serves MCP. A gateway is a managed MCP server when its protocol type is MCP, or when one of its targets serves MCP. Those targets are the tools it offers, with what each one reaches. A gateway with nothing behind it that serves MCP, such as one for model traffic, is no agent and no MCP server. It is not listed, and the report says that there was one.

## What it reads

Every call is signed with AWS Signature Version 4 and goes to `https://bedrock-agentcore-control.<region>.amazonaws.com` (with `.cn` added in China regions). All list calls ask for 100 items per page.

- `POST /runtimes/`: lists runtimes (a list call that uses POST). Keeps id, ARN, name, status.
- `GET /runtimes/{id}/`: for each runtime, keeps the server protocol (`MCP` makes it an MCP server) and the digest of its container image when the image is named by digest. A runtime in `CREATE_FAILED` or `DELETING` is skipped.
- `GET /gateways/`: lists gateways. Keeps id, name, status.
- `GET /gateways/{id}/`: keeps the gateway ARN and its protocol type.
- `GET /gateways/{id}/targets/`: lists a gateway's targets.
- `GET /gateways/{id}/targets/{id}/`: keeps what the target reaches: a host (`mcp:<host>` or `http:<host>`), the name of a hosted MCP server that the gateway adds by name (`mcp:github`), a Lambda function name, an API Gateway API id, an AgentCore runtime id, or the kind of the target (`openapi`, `smithy`, `model-provider`, the name of one of AWS's own connectors such as `web-search`, or the target type). Never a path or query.

The run counts a gateway's targets as what it touches. A target that serves MCP adds its tool. Another AgentCore runtime, another web address and a model provider add none, because the gateway only passes their traffic on. An MCP server, a Lambda function, an API Gateway API and an AgentCore runtime count as sensitive reach, a host does not. What names only its kind adds no reach. A runtime's touches stay "not checked", because what its code calls is not in the control plane. See [what the score reads](../run.md#agents-on-builder-platforms).

It also calls AWS STS to sign in (see Footprint). It does not read runtime code, environment variables or logs.

## Set it up

You need an AWS account that runs Amazon Bedrock AgentCore, and an IAM role with the permissions below.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| regions | `TRUSTABL_BEDROCK_AGENTCORE_REGIONS` | yes | Comma-separated AWS regions, for example `us-east-1,us-west-2`. Only these are read. Sign-in goes to the first one. |
| role_arn | `TRUSTABL_BEDROCK_AGENTCORE_ROLE_ARN` | no | Another IAM role to assume, for example `arn:aws:iam::111122223333:role/discover-read`. |
| external_id | `TRUSTABL_BEDROCK_AGENTCORE_EXTERNAL_ID` | no | The external id that role requires. |

Set the regions, and the source reads with the IAM role of the place it runs on: the task role of an ECS task, the role of an EKS pod (from EKS Pod Identity or IAM roles for service accounts) or the role of an EC2 instance.

```sh
export TRUSTABL_BEDROCK_AGENTCORE_REGIONS=us-east-1
trustabl-discover --only bedrock-agentcore
```

With `role_arn`, that role assumes the one you name, for example to read another account.

In the [Docker image](../docker.md#read-aws-with-an-iam-role), a role is the only way to read AWS. Outside it, the source also uses an AWS profile that it finds on the machine, and that comes before the role of a task or an instance. [credentials.md](../credentials.md#aws-outside-the-docker-image) says what else the source takes there.

The role is used without asking when the regions come from `TRUSTABL_BEDROCK_AGENTCORE_REGIONS` or the keychain. When a region was only found on the machine, the role counts as borrowed: it is used only when you name the source with `--only bedrock-agentcore` or say yes when a run in a terminal asks. When no role is found, the source is reported as not connected and the run prints what to set. On a machine that is not an EC2 instance, `AWS_EC2_METADATA_DISABLED=true` skips the short wait for an instance role.

Detect reads local signals only and never calls AWS or a metadata address. It takes the region from `AWS_REGION` or `AWS_DEFAULT_REGION`, and notices, by name only, the variables that offer a role: `AWS_CONTAINER_CREDENTIALS_RELATIVE_URI`, `AWS_CONTAINER_CREDENTIALS_FULL_URI` and `AWS_WEB_IDENTITY_TOKEN_FILE`. An EC2 instance's role shows no sign, so set the regions variable there.

Where there is a keychain, `trustabl-discover connect bedrock-agentcore` stores the regions in it.

## Least permissions

The identity needs only these six actions: `bedrock-agentcore:ListAgentRuntimes`, `bedrock-agentcore:GetAgentRuntime`, `bedrock-agentcore:ListGateways`, `bedrock-agentcore:GetGateway`, `bedrock-agentcore:ListGatewayTargets` and `bedrock-agentcore:GetGatewayTarget`. A broader identity would add nothing the connector uses. With `role_arn`, the starting identity must be allowed to assume that role, and the six actions go on the role. The code does not refuse or warn on a broader identity.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| STS `AssumeRole` | 1 with `role_arn`, else 0 | Session name `trustabl-discover`. The SDK makes up to 3 attempts. |
| STS `GetCallerIdentity` | 1 without `role_arn`, else 0 | Checks the role before any read. |
| `POST /runtimes/` | per region: ceil(R / 100), at least 1 | R is the runtimes in the region. |
| `GET /runtimes/{id}/` | per region: R' | R' is the runtimes not failed or deleting. |
| `GET /gateways/` | per region: ceil(G / 100), at least 1 | |
| `GET /gateways/{id}/` | per region: G' | G' is the gateways not deleting. |
| `GET /gateways/{id}/targets/` | per gateway: ceil(T / 100), at least 1 | |
| `GET /gateways/{id}/targets/{id}/` | per gateway: T | T is the targets of that gateway. |

Total: STS (0 to 1) + for each of N regions, ceil(R / 100) + R' + ceil(G / 100) + G' + the sum over gateways of ceil(T / 100) + T. An empty region costs 2 requests. STS is called once per run, not once per region. The STS calls go through the AWS SDK, not the shared client, so they do not count against the budget and do not appear in the request log that `feedback` writes. Getting the role of the task, pod or instance is also done by the SDK and is not counted.

The request budget for the `agentcore` API is the default 10,000 (the connector sets none), shared by all regions. A listing stops at 1,000 pages. A throttled request (an AWS error 400 the shared client does not retry) is sent again up to 3 times, waiting at most 10 seconds each time. The shared client also retries 429, 502, 503 and 504 answers. Each try counts against the budget. A pass stops after 10 minutes.

## Audit events

The connector signs in (an STS call: `AssumeRole` with `role_arn`, else `GetCallerIdentity`), then sends list and get reads. An assumed role's session carries the name `trustabl-discover` in your audit trail, as the code states. Whether AWS records the AgentCore reads in your audit trail is not verified. Check your AWS audit log after a first run.

## What it cannot see

- `runtime-tools`: which tools, models and gateways a runtime's code calls is in the code, which the control plane does not show. Always named.
- `unlisted-regions`: only the regions you name are read. Always named.
- `runtimes-unreadable`, `gateways-unreadable`, `gateway-targets-unreadable`: AWS refused the identity that part of a region (or a listing was cut at its page cap), so it is not reported.
- `regions-unreadable`: a region could not be read (for example AWS refused both its runtimes and its gateways). If no region could be read at all, the run fails with the first error instead.
- `unrecognised-resources`: a runtime, gateway or target whose id or ARN is not of the documented shape was left out.
- `gateways-without-mcp`: nothing behind a gateway serves MCP, such as when it has no targets yet or only passes on model traffic, so it is not listed. The agent runtimes behind it are.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback bedrock-agentcore`. It writes `./trustabl-discover-feedback/bedrock-agentcore-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
