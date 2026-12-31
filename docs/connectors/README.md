# Connectors

Each source Trustabl Discover can read has a page here. `discover sources` lists them with a link to each page, and `discover connections` tries the ones that are set up on your machine.

Each page says:

- what the source reads, and what it never reads;
- how to set it up: its settings, its credential forms and their variables;
- its least permissions;
- its footprint: the calls one run makes, page sizes and request budgets;
- whether the vendor keeps an audit event of the reads;
- what it cannot see, by gap name;
- how to send feedback.

Whatever a provider answers, every record in the report fits the [report format](../report-schema.md). The run checks each one, so any source can name these two gaps, also where its page does not:

- `values-left-out`: a value did not fit the report format, such as a name that is too long, and was left out of its record;
- `records-invalid`: a record did not fit the format without such a value, so all of it was left out.

## Status in this version

`sources` lists these sources, `connect` stores a credential for one, and `connections` finds those that are set up on your machine and tries their credentials. The discovery run (`discover` with no command, see [run.md](../run.md)) reads every source it finds a credential for. Each connector page says what the connector reads.

## Test status

Fleet, Kubernetes, n8n, A2A agent cards, OpenTelemetry traces, Jaeger, Grafana Tempo, LiteLLM and IBM ContextForge have had their live check, against self-hosted servers, GitHub, GitLab, Bitbucket and Okta against free accounts, and Salesforce Agentforce against a developer org. The two scans built into the program have had theirs too: the code scan over real repos, and the endpoint scan on Windows, on Linux and on macOS. They show `live`, the date and the kind of account: `self-hosted`, `free`, `developer`, or `own` for the project's own account, never a customer's.

The sources of traces also know coding agents, and the OpenTelemetry source reads their log records too. Both were checked with real ones of Claude Code only: [its page](opentelemetry.md) says what was not.

Every other source has not run against a real account yet and is marked **Untested, use at your own risk.** Their tests run against fake servers built from each vendor's documented API. The tests of the two scans run against fixture repos and folder trees. Once a source has had its live check, it shows `live`, the date and the kind of account it ran on (for example a developer org), never a company name.

A fact about a vendor that the code cannot show, such as what the vendor writes to its own audit log, is marked not verified.

## Feedback

`discover feedback ID` writes `./trustabl-discover-feedback/ID-DATE.log` and prints a link to open an issue with the source, version and status filled in. For a connector, the file lists what its last recorded pass sent: methods, path templates, statuses, retries, page counts, error codes and times, never a header, body, token, host or record id. A run keeps a record of every pass that reached its source; until one has, the file says that no pass is recorded. The two scans and the OpenTelemetry source make no network call, so their file lists no calls, only the source, version, system and status. Nothing is uploaded and no network call is made. Read the file before you share any of it. The issue form asks what kind of account you ran it on, never which company.

## Sources

Fills says which parts of an agent's record a source can fill: `found` (the agent exists), `identity` (its owner), `access` (what it touches), `risk` (its risks) and `control` (its stage).

| Source | Name | Fills | Tested |
|---|---|---|---|
| [a2a-cards](a2a-cards.md) | A2A agent cards | found | live 2026-12-17, self-hosted |
| [agent-365](agent-365.md) | Microsoft Agent 365 | found, identity | untested |
| [agentforce](agentforce.md) | Salesforce Agentforce | found, access | live 2026-12-17, developer |
| [azure-devops](azure-devops.md) | Azure DevOps organization repos | found, identity, access, risk, control | untested |
| [bedrock-agentcore](bedrock-agentcore.md) | Amazon Bedrock AgentCore | found, access | untested |
| [bitbucket](bitbucket.md) | Bitbucket Cloud workspace repos | found, identity, access, risk, control | live 2026-12-17, free |
| [chrome-enterprise](chrome-enterprise.md) | Chrome Enterprise | found, identity | untested |
| [cloud-ecs](cloud-ecs.md) | Amazon ECS | found | untested |
| [cluster-kubernetes](cluster-kubernetes.md) | Kubernetes | found | live 2026-12-17, self-hosted |
| [code](code.md) | Code scan | found, identity, access, risk, control | live 2026-12-17, own |
| [contextforge](contextforge.md) | IBM ContextForge | found, identity, access | live 2026-12-30, self-hosted |
| [copilot-studio](copilot-studio.md) | Microsoft Copilot Studio | found, access | untested |
| [endpoint](endpoint.md) | This machine | found, identity, access, control | live 2026-12-16, own |
| [entra](entra.md) | Microsoft Entra ID | found, identity, access | untested |
| [fleet](fleet.md) | Fleet | found | live 2026-12-17, self-hosted |
| [github](github.md) | GitHub organization repos | found, identity, access, risk, control | live 2026-12-17, free |
| [gitlab](gitlab.md) | GitLab group repos | found, identity, access, risk, control | live 2026-12-17, free |
| [google-workspace](google-workspace.md) | Google Workspace | found, identity, access | untested |
| [jaeger](jaeger.md) | Jaeger | found, access | live 2026-12-30, self-hosted |
| [litellm](litellm.md) | LiteLLM | found, access, control | live 2026-12-30, self-hosted |
| [m365](m365.md) | Microsoft 365 | found, access | untested |
| [n8n](n8n.md) | n8n | found, access | live 2026-12-18, self-hosted |
| [okta](okta.md) | Okta | found, identity, access | live 2026-12-18, free |
| [onepassword](onepassword.md) | 1Password | found, identity, access | untested |
| [openai-frontier](openai-frontier.md) | OpenAI Frontier | found | untested |
| [opentelemetry](opentelemetry.md) | OpenTelemetry | found, access | live 2026-12-30, self-hosted |
| [slack](slack.md) | Slack | access | untested |
| [tempo](tempo.md) | Grafana Tempo | found, access | live 2026-12-30, self-hosted |

The `endpoint` row is its status on Windows and Linux. On macOS it shows `live 2026-12-31, own`.

The repo sources (GitHub, GitLab, Azure DevOps and Bitbucket) list an organization's repos for the code scan. Credentials and where they are kept are covered in [Credentials](../credentials.md).
