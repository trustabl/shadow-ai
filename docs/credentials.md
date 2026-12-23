# Credentials

This page is for users and CI owners. It says how Trustabl Discover finds the sources you can connect, where a credential can come from, where it is kept, and what it does with it.

The rules below apply to every connector built into this version. `trustabl-discover doctor` lists them, and each has a setup page under [connectors](connectors/README.md).

## How a source is found

Discover looks at the machine only: files, installed apps, running processes, programs on PATH and environment variables. It makes no network call to find a source. A network call happens only to check a credential that was found, and it is a read-only call.

## Where a credential comes from

For each source, Discover takes the first of these that has a credential:

1. Environment variables named `TRUSTABL_<ID>_<FIELD>`, for example `TRUSTABL_OKTA_DOMAIN` and `TRUSTABL_OKTA_API_TOKEN`. A dash in the source id becomes an underscore.
2. The OS keychain, where `connect` and the prompts store it.
3. What the source's own connector finds, such as an existing CLI session.
4. For the two AWS sources, `cloud-ecs` and `bedrock-agentcore`, the AWS default credential chain: a task, pod or instance role, or a profile. See [Roles on AWS](#roles-on-aws).

A credential comes whole from one place. If a variable sets only part of a credential, the source shows as incomplete and names the missing field. Discover does not fill the gap from the keychain.

Settings, such as a domain, are merged field by field in the same order. A stored credential is used only if the address it was stored for (a domain or tenant) matches the one in use. If not, run `connect` again.

## Roles on AWS

The two AWS sources need no key. Name the regions, with `TRUSTABL_CLOUD_ECS_REGIONS` or `TRUSTABL_BEDROCK_AGENTCORE_REGIONS`, and with no key set the source reads with the AWS default credential chain. Naming the regions, by variable or with `connect`, is what sets the source up, so the chain is then used in every run, also under `--yes` and in CI.

If the region was only found on the machine (`AWS_REGION`, `AWS_DEFAULT_REGION` or a profile), nobody set the source up. The chain is then used only for a source you name with `--only`, or after you say yes to the question a run in a terminal asks. Detection itself never calls AWS.

## The keychain

Each source has one item, with service `trustabl-discover` and the source id as the account. It uses the macOS Keychain, the Windows Credential Manager, or the Linux Secret Service. There is no plaintext fallback. An item is kept under 2,000 bytes, and a credential that does not fit is refused.

On Linux, the keychain is used only when a D-Bus session exists. Without one, and in most CI, credentials come from variables only. If the keychain does not answer or refuses, Discover carries on with variables and `doctor` says why.

## Prompts

When you start the discovery run (`trustabl-discover` with no command) in a terminal, it tells you once about each new source it finds. A source that takes no credential, such as `a2a-cards`, is told about once it can run. If a source has no credential, it asks for one. An AWS source is different: it asks whether it may use the role or profile the machine has, and asks for no key. For the others, the first question is hidden. Press Enter to skip, and Discover remembers the skip and does not ask again. An answer that does not pass the source's checks is not stored. Press Ctrl-D to stop asking.

To add a skipped source later, run `trustabl-discover connect <id>`.

## Unattended runs

With `--yes`, or when a CI variable is set, nothing is asked. Credentials from `TRUSTABL_` variables or the keychain are used as usual. A credential borrowed from elsewhere on the machine, such as another tool's variables (`AZURE_CLIENT_SECRET`, `AWS_ACCESS_KEY_ID`), a CLI session, or the AWS default credential chain for a source nobody set up, is used only for a source you name with `--only`, or in the discovery run for the code host of an organization you name with `--org`, because it was not made for this tool and may be able to write. An `--only` list that names connectors alone leaves the machine and code scans running. One that names `endpoint` or `code` runs only the scans it names.

When Discover runs as root, as SYSTEM, or elevated, it does not run programs found on PATH, so no CLI session is borrowed.

Programs that Discover runs get opt-outs for update checks, prompts and telemetry, such as `DO_NOT_TRACK=1` and `NO_COLOR=1`.

## Commands

`trustabl-discover doctor` shows each source, whether it was found, which credential it would use and where that comes from. It never shows a value. `--yes`, `--only` and `--skip` show what such a run would use. For a credential that can write or administer, it shows the scopes.

`trustabl-discover connect <id>` asks for a source's credential and stores it in the keychain. It needs a terminal, and it takes no secret on the command line. Use `--form <name>` to choose a credential form, otherwise it asks when there are several. It makes no network call. In scripts and CI, set the variables instead.

`trustabl-discover disconnect <id>` removes the stored item. A credential in variables or a CLI session is still used. Pass `--skip <id>` to leave the source out of a run.

## Read-only calls only

Discover makes read-only calls only. A borrowed CLI session may still be able to write or administer, so give Discover a read-only credential where you can. `doctor` shows the scopes it can see, and says when a credential can change data or has admin rights.
