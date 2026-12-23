# Amazon Bedrock AgentCore

Source id `bedrock-agentcore`. Fills: found, access. Mode: snapshot.

**Untested, use at your own risk.** This connector has never run against a real AWS account. Its tests run against a fake server built from the vendor's documented API. If you run it, please [send feedback](#feedback).

It reads the AgentCore control plane of one AWS account, in the regions you name, and reports each agent runtime and each gateway. A runtime is code you deployed, so it is a workload, or an MCP server when it serves MCP. A gateway is a managed MCP server. Its targets are the tools it offers, with what each one reaches.

## What it reads

Every call is signed with AWS Signature Version 4 and goes to `https://bedrock-agentcore-control.<region>.amazonaws.com` (with `.cn` added in China regions). All list calls ask for 100 items per page.

- `POST /runtimes/`: lists runtimes (a list call that uses POST). Keeps id, ARN, name, status.
- `GET /runtimes/{id}/`: for each runtime, keeps the server protocol (`MCP` makes it an MCP server) and the digest of its container image when the image is named by digest. A runtime in `CREATE_FAILED` or `DELETING` is skipped.
- `GET /gateways/`: lists gateways. Keeps id, name, status.
- `GET /gateways/{id}/`: keeps the gateway ARN.
- `GET /gateways/{id}/targets/`: lists a gateway's targets.
- `GET /gateways/{id}/targets/{id}/`: keeps what the target reaches: a host (`mcp:<host>` or `http:<host>`), a Lambda function name, an API Gateway API id, an AgentCore runtime id, or the kind of the target (`openapi`, `smithy` or the target type). Never a path or query.

The run counts a gateway's targets as what it touches. An MCP server, a Lambda function, an API Gateway API and an AgentCore runtime count as sensitive reach, a host does not. A target that names only its kind adds its tool and nothing else. A runtime's touches stay "not checked", because what its code calls is not in the control plane. See [what the score reads](../run.md#agents-on-builder-platforms).

It also calls AWS STS to sign in (see Footprint). It does not read runtime code, environment variables or logs.

## Set it up

You need an AWS account that runs Amazon Bedrock AgentCore.

| Field | Variable | Needed | What it is |
|---|---|---|---|
| regions | `TRUSTABL_BEDROCK_AGENTCORE_REGIONS` | yes | Comma-separated AWS regions, for example `us-east-1,us-west-2`. Only these are read. The first one is where a role is assumed and the default chain is asked. |
| role_arn | `TRUSTABL_BEDROCK_AGENTCORE_ROLE_ARN` | no | An IAM role to assume, for example `arn:aws:iam::111122223333:role/discover-read`. |
| external_id | `TRUSTABL_BEDROCK_AGENTCORE_EXTERNAL_ID` | no | The external id the role requires. |
| profile | `TRUSTABL_BEDROCK_AGENTCORE_PROFILE` | no | A profile of your AWS shared config, used with the default chain. |
| access_key_id | `TRUSTABL_BEDROCK_AGENTCORE_ACCESS_KEY_ID` | with form access_key | An access key id. Needs the secret too. |
| secret_access_key | `TRUSTABL_BEDROCK_AGENTCORE_SECRET_ACCESS_KEY` | with form access_key | The secret for that key. |
| session_token | `TRUSTABL_BEDROCK_AGENTCORE_SESSION_TOKEN` | no | A session token, only with an access key. |

The simplest setup is a role and no key. Set the regions, and the source reads with the AWS SDK's default credential chain: an ECS task role, an EKS pod role, an EC2 instance role or a profile.

```sh
export TRUSTABL_BEDROCK_AGENTCORE_REGIONS=us-east-1
trustabl-discover --only bedrock-agentcore
```

One credential form, `access_key`. The key is whole or left out: half a key is refused, never completed from the chain. If the keychain holds an entry that cannot be read, the source does not run, and `doctor` says so. A role in `role_arn` is assumed on top of either. Prefer a role over a long-lived key. A profile that runs a `credential_process` is refused; export its credentials with `aws configure export-credentials --format env`.

The chain is used without asking when the regions come from `TRUSTABL_BEDROCK_AGENTCORE_REGIONS` or the keychain. When a region was only found on the machine, from `AWS_REGION` or a profile, the chain counts as borrowed: it is used only when you name the source with `--only bedrock-agentcore` or say yes when a run in a terminal asks. When the chain finds nothing, the source is reported as not connected and the run prints what to set. On a machine that is not an EC2 instance, `AWS_EC2_METADATA_DISABLED=true` skips the short wait for an instance role.

Detect reads local signals only and never calls AWS or a metadata address. It takes `AWS_ACCESS_KEY_ID` with `AWS_SECRET_ACCESS_KEY` (and `AWS_SESSION_TOKEN`), or the older `AWS_ACCESS_KEY` with `AWS_SECRET_KEY`, as the key, `AWS_PROFILE` as the profile, and the region from `AWS_REGION`, `AWS_DEFAULT_REGION` or the profile's region in `~/.aws/config`. It also notices `~/.aws/credentials`, `~/.aws/config` and, by name only, the variables that offer a role: `AWS_CONTAINER_CREDENTIALS_RELATIVE_URI`, `AWS_CONTAINER_CREDENTIALS_FULL_URI` and `AWS_WEB_IDENTITY_TOKEN_FILE`. An EC2 instance's role shows no sign, so set the regions variable there.

A key found in the `AWS_` variables is borrowed: under `--yes` or in CI it is used only when you name the source with `--only bedrock-agentcore`. Run `trustabl-discover connect bedrock-agentcore` to store the regions in the keychain, with a key or with none.

## Least permissions

The identity needs only these six actions: `bedrock-agentcore:ListAgentRuntimes`, `bedrock-agentcore:GetAgentRuntime`, `bedrock-agentcore:ListGateways`, `bedrock-agentcore:GetGateway`, `bedrock-agentcore:ListGatewayTargets` and `bedrock-agentcore:GetGatewayTarget`. A broader identity would add nothing the connector uses. With `role_arn`, the starting identity must be allowed to assume that role, and the six actions go on the role. The code does not refuse or warn on a broader identity.

## Footprint

| Call | How many per run | Notes |
|---|---|---|
| STS `AssumeRole` | 1 with `role_arn`, else 0 | Session name `trustabl-discover`. The SDK makes up to 3 attempts. |
| STS `GetCallerIdentity` | 1 with the default chain and no role, else 0 | Checks the credential before any read. |
| `POST /runtimes/` | per region: ceil(R / 100), at least 1 | R is the runtimes in the region. |
| `GET /runtimes/{id}/` | per region: R' | R' is the runtimes not failed or deleting. |
| `GET /gateways/` | per region: ceil(G / 100), at least 1 | |
| `GET /gateways/{id}/` | per region: G' | G' is the gateways not deleting. |
| `GET /gateways/{id}/targets/` | per gateway: ceil(T / 100), at least 1 | |
| `GET /gateways/{id}/targets/{id}/` | per gateway: T | T is the targets of that gateway. |

Total: STS (0 to 1) + for each of N regions, ceil(R / 100) + R' + ceil(G / 100) + G' + the sum over gateways of ceil(T / 100) + T. An empty region costs 2 requests. STS is called once per run, not once per region. The STS calls go through the AWS SDK, not the shared client, so they do not count against the budget and do not appear in the request log that `feedback` writes. Any other credential lookup the default chain makes (for example a profile) is also done by the SDK and is not counted.

The request budget for the `agentcore` API is the default 10,000 (the connector sets none), shared by all regions. A listing stops at 1,000 pages. A throttled request (an AWS error 400 the shared client does not retry) is sent again up to 3 times, waiting at most 10 seconds each time. The shared client also retries 429, 502, 503 and 504 answers. Each try counts against the budget. A pass stops after 10 minutes.

## Audit events

The connector signs in (an STS call: `AssumeRole`, or `GetCallerIdentity` on the default chain), then sends list and get reads. An assumed role's session carries the name `trustabl-discover` in your audit trail, as the code states. Whether AWS records the AgentCore reads in your audit trail is not verified. Check your AWS audit log after a first run.

## What it cannot see

- `runtime-tools`: which tools, models and gateways a runtime's code calls is in the code, which the control plane does not show. Always named.
- `unlisted-regions`: only the regions you name are read. Always named.
- `runtimes-unreadable`, `gateways-unreadable`, `gateway-targets-unreadable`: AWS refused the identity that part of a region (or a listing was cut at its page cap), so it is not reported.
- `regions-unreadable`: a region could not be read (for example AWS refused both its runtimes and its gateways). If no region could be read at all, the run fails with the first error instead.
- `unrecognised-resources`: a runtime, gateway or target whose id or ARN is not of the documented shape was left out.
- `values-left-out`: a name or value did not fit the report format and was left out.

## Feedback

Run `trustabl-discover feedback bedrock-agentcore`. It writes `./trustabl-discover-feedback/bedrock-agentcore-<date>.log` and prints a link to open an issue with the source, version and status filled in. The file lists what the connector's last recorded pass sent: methods, path templates, page counts, retries, statuses, error codes and durations, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source, and the file is built from the last one. Read the file before you share it. Nothing is uploaded.
