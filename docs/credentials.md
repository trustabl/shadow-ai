# Credentials

This page is for users and CI owners. It says how Trustabl Discover finds the sources you can connect, where a credential can come from, where it is kept, and what it does with it.

The rules below apply to every connector built into this version. `discover sources` lists them, and each has a setup page under [connectors](connectors/README.md).

## How a source is found

Discover looks at the machine only: files, installed apps, running processes, programs on PATH and environment variables. It makes no network call to find a source. A network call happens only to check a credential that was found, and it is a read-only call.

## Where a credential comes from

For each source, Discover takes the first of these that has a credential:

1. Environment variables named `TRUSTABL_<ID>_<FIELD>`, for example `TRUSTABL_OKTA_DOMAIN` and `TRUSTABL_OKTA_API_TOKEN`. A dash in the source id becomes an underscore.
2. The OS keychain, where `connect` and the prompts store it.
3. What the source's own connector finds, such as an existing CLI session.
4. For the two AWS sources, `cloud-ecs` and `bedrock-agentcore`, the IAM role of the task, pod or instance they run on. See [Roles on AWS](#roles-on-aws).

The trace stores, `jaeger` and `tempo`, need no credential where the server asks for none. Their address alone sets them up, by variable or with `connect`.

A credential comes whole from one place. If a variable sets only part of a credential, the source is not read, and the missing variable is named. Discover does not fill the gap from the keychain. If you set an address or another setting for a source that needs a credential, and none is found for it, `connections` and the run name the variables it still needs.

Settings, such as a domain, are merged field by field in the same order. Kubernetes can be pointed at a cluster in two ways, by an address or by a kubeconfig. The way you set is used alone, and nothing that was found in the other way is added. A stored credential is used only if the address it was stored for (a domain or tenant) matches the one in use. If not, run `connect` again. The same goes for a login that was found, which is not checked anywhere else either.

For GitHub and GitLab, no address means [github.com](connectors/github.md#which-server-a-credential-is-for) or [gitlab.com](connectors/gitlab.md#which-server-a-token-is-for). On a machine or in a CI job that is set up for another server, a credential with no address may be for either, so Discover does not use it and asks for the address. The same goes for one that you give by variable while another address is stored.

## Roles on AWS

The two AWS sources need no stored credential. Name the regions, with `TRUSTABL_CLOUD_ECS_REGIONS` or `TRUSTABL_BEDROCK_AGENTCORE_REGIONS`, and the source reads with the IAM role it finds: the task role of an ECS task, the role of an EKS pod or the role of an EC2 instance. AWS gives a short-lived credential for it, which is kept in memory only. Outside the Docker image, a source may use your AWS profile instead: see [the next section](#aws-outside-the-docker-image).

Naming the regions, by variable or with `connect`, is what sets the source up, so the role is then used in every run, also under `--yes` and in CI. If the region was only found on the machine, such as in `AWS_REGION`, nobody set the source up. The role is then used only for a source you name with `--only`, or after you say yes to the question a run in a terminal asks. Detection itself never calls AWS.

The [Docker image](docker.md#read-aws-with-an-iam-role) reads AWS with a role only. Given anything else, the AWS sources do not run there.

## AWS outside the Docker image

None of this works in the Docker image. Outside it, such as on your own machine or in a CI job, the two AWS sources read with the AWS SDK's default credential chain. It finds a role as above, and also a profile of your AWS configuration: the one in `AWS_PROFILE`, or `default`. A profile comes before the role of a task or an instance, so on your own machine a source reads as your profile. You can name another one or give an access key instead:

| Field | For `cloud-ecs` | For `bedrock-agentcore` |
|---|---|---|
| profile | `TRUSTABL_CLOUD_ECS_PROFILE` | `TRUSTABL_BEDROCK_AGENTCORE_PROFILE` |
| access_key_id | `TRUSTABL_CLOUD_ECS_ACCESS_KEY_ID` | `TRUSTABL_BEDROCK_AGENTCORE_ACCESS_KEY_ID` |
| secret_access_key | `TRUSTABL_CLOUD_ECS_SECRET_ACCESS_KEY` | `TRUSTABL_BEDROCK_AGENTCORE_SECRET_ACCESS_KEY` |
| session_token | `TRUSTABL_CLOUD_ECS_SESSION_TOKEN` | `TRUSTABL_BEDROCK_AGENTCORE_SESSION_TOKEN` |

- Prefer a role or a profile over a long-lived key. `role_arn` works on top of each.
- A key is whole or left out, and a session token belongs to a key. Half a key is refused, never completed from the chain.
- A profile that runs a `credential_process` is refused. Export its credentials with `aws configure export-credentials --format env`.
- `connect` stores the regions in the keychain, with a key or with none. If that entry cannot be read, the source does not run, unless variables give it a key. `connections` says so.
- A key in the variables of other AWS tools counts as borrowed: `AWS_ACCESS_KEY_ID` with `AWS_SECRET_ACCESS_KEY` and `AWS_SESSION_TOKEN`, or the older `AWS_ACCESS_KEY` with `AWS_SECRET_KEY`. Under `--yes` or in CI it is used only for a source you name with `--only`.
- Detection takes the profile from `AWS_PROFILE` and that profile's region from `~/.aws/config`. It also notices `~/.aws/credentials`.
- With a key and no `role_arn`, STS is not asked, so the source's `GetCallerIdentity` call is left out.

## The keychain

Each source has one item, with service `trustabl-discover` and the source id as the account. It uses the macOS Keychain, the Windows Credential Manager, or the Linux Secret Service. There is no plaintext fallback. One more item, `pseudonym-key`, holds the key of [`--pseudonymize`](pseudonymize.md). An item is kept under 2,000 bytes, and a credential that does not fit is refused.

On Linux, the keychain is used only when a D-Bus session exists. Without one, and in most CI, credentials come from variables only. If the keychain does not answer or refuses, Discover carries on with variables and `doctor` says why.

On a Mac, Discover reaches the keychain through Apple's own program, `/usr/bin/security`. Over SSH the login keychain is locked, and macOS asks nobody to open it. The run then names each source that misses its stored credential, and so does `connections`. Open the keychain with `security unlock-keychain`, or give the credential by variable. For GitHub and GitLab, give the `url` by variable too, because the stored one cannot be read either. Until then no login found on the machine is used for them. While it is locked, `connect` stores nothing, `disconnect` removes nothing, and the run does not ask again for a credential you stored.

A keychain keeps a credential from the other accounts of the machine, not from the programs you run. While it is open, any program that runs as you can read these items. On a Mac no question shows, because macOS trusts the program that stored an item, and that is `/usr/bin/security`. Give Discover a credential that can only read, as each source's page describes.

## Prompts

When you start the discovery run (`discover` with no command) in a terminal, it tells you once about each new source it finds. A source that takes no credential, such as `a2a-cards`, is told about once it can run. If a source has no credential, it asks for one. An AWS source is different: it asks for no key, only whether it may use the role the machine has, or the profile outside the Docker image. For the others, the first question is hidden. Press Enter to skip, and Discover remembers the skip and does not ask again. An answer that does not pass the source's checks is not stored. Press Ctrl-D to stop asking.

To add a skipped source later, run `discover connect <id>`.

## Unattended runs

With `--yes`, or when a CI variable is set, nothing is asked. Credentials from `TRUSTABL_` variables or the keychain are used as usual. A credential borrowed from elsewhere on the machine, such as another tool's variables (`AZURE_CLIENT_SECRET`), a CLI session, or the machine's AWS role for a source nobody set up, is used only for a source you name with `--only`, or in the discovery run for the code host of an organization you name with `--org`, because it was not made for this tool and may be able to write. An `--only` list that names connectors alone leaves the machine and code scans running. One that names `endpoint` or `code` runs only the scans it names.

When Discover runs as root, as SYSTEM, or elevated, it does not run programs found on PATH, so no CLI session is borrowed.

Programs that Discover runs get opt-outs for update checks, prompts and telemetry, such as `DO_NOT_TRACK=1` and `NO_COLOR=1`.

## Commands

`discover connections` tries the credential of each source that is set up on this machine, with a few read-only requests, and says how each one did: it works, the service refused it, the service did not answer. It tries what a run started in the same place would use. A credential that works may still not reach everything: a run asks for much more, and its report names what it could not read. It shows where each credential comes from, never a value, and says what to do about one that does not work. Name sources to try only those: `discover connections okta github`. It keeps nothing, and it can run while a run is going on. It exits with 0 when every credential works and with 5 when one does not, or when a source you named is not set up. So a CI job can run it before the scan. Name the job's sources there, and its organizations as in the run, so that one with no credential at all counts too: `discover connections okta --org github:acme`.

`discover connect <id>` asks for a source's credential, tries it with a few read-only requests and stores it in the keychain. One that does not work is stored only when you say so. It needs a terminal, and it takes no secret on the command line. Use `--form <name>` to choose a credential form, otherwise it asks when there are several. For GitHub it offers the server in `GH_HOST` and for GitLab the one `glab` is set up for, so check that the `url` is the one your credential is for. When another variable names another server, it offers none and asks for the `url`. In scripts and CI, set the variables instead.

`discover disconnect <id>` removes the stored item. A credential in variables or a CLI session is still used. Pass `--skip <id>` to leave the source out of a run.

`discover doctor` checks no credential. It checks [Discover itself](setup.md#check-the-machine).

## Read-only calls only

Discover makes read-only calls only. A borrowed CLI session may still be able to write or administer, so give Discover a read-only credential where you can. `connections` says when a credential can change data or has admin rights, for the services that tell.
