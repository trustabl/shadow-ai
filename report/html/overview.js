// overview.js: the overview, the sources and the no-tools-connected state.
// Everything here starts with ov or OV so it cannot clash with the other
// screens' files, which share this one script scope.

// ---------------------------------------------------------------- words

// OV_GAPS say, in one short sentence each, what a source could not read. The
// keys are the gap codes the sources put in a report.
const OV_GAPS = {
  // A2A agent cards
  'unlisted-hosts': 'Only the hosts you named, or that other sources saw, are read.',
  'cards-behind-auth': 'A card behind a sign-in is not read.',
  'hosts-unreachable': 'A host you listed could not be reached.',
  'hosts-left-out': 'There were more hosts than one run reads, so the rest were not read.',
  'cards-unreadable': 'A host you listed sent something that is not an agent card.',
  // Microsoft Agent 365
  'agent-365-unlicensed': 'The tenant has no Agent 365 licence, or the app may not read its registry, so agents come from Entra Agent ID alone.',
  'agent-365-unread': 'The registry could not be read in this run.',
  'package-details-unread': 'The details of some packages could not be read, so their bots and owners are not known.',
  'agent-identities-unread': 'Entra agent identities could not be read in this run.',
  'agents-without-identity': 'Some agents have no Entra agent identity, and the registry names no owner for them.',
  'owners-unread': 'The owners of some identities could not be read.',
  'sponsors-unread': 'The sponsors of some identities could not be read.',
  'copilot-studio-agents-pending': 'Some registry agents built with Copilot Studio were not found by the Copilot Studio source.',
  'copilot-studio-agents-ambiguous': 'A registry agent matches a Copilot Studio agent in more than one environment, so it keeps a record of its own.',
  'entries-unreadable': 'Some entries could not be read at all.',
  'agents-over-limit': 'There are more agents, identities or owners than one run reads.',
  'people-without-address': 'The address of some owners or sponsors could not be read, so they are not named.',
  'registry-entries-unknown': 'The registry listed entries of a kind this does not know, so they are not shown.',
  'registry-tools': 'MCP servers and skills listed in the registry are not read.',
  // Amazon Bedrock AgentCore
  'runtime-tools': 'The tools a runtime’s code calls are not shown.',
  'unlisted-regions': 'Only the regions you name are read.',
  'runtimes-unreadable': 'AWS refused to list the runtimes of a region.',
  'gateways-unreadable': 'AWS refused to list the gateways of a region.',
  'gateway-targets-unreadable': 'AWS refused to list the targets of a gateway.',
  'gateways-without-mcp': 'A gateway with nothing behind it that serves MCP, such as one for model traffic, is not listed. It is no agent and no MCP server.',
  'regions-unreadable': 'A region could not be read.',
  'unrecognised-resources': 'A resource with an id of an unexpected shape was left out.',
  // Salesforce Agentforce
  'topic-actions': 'The actions of some topics could not be read.',
  'flow-and-apex-callouts': 'What a flow or an Apex action calls is not shown.',
  'connected-systems': 'External service registrations could not be read, so the credential of an external action is not known.',
  'queries-incomplete': 'A listing ended early, so some agents or actions may be missing.',
  // IBM ContextForge
  'contextforge-hidden-items': 'Its token sees the public records and those of one team, so other teams’ records and private ones are missing.',
  'contextforge-people': 'Who uses the gateway, and with which tokens, is not read.',
  'contextforge-limits': 'What its plugins, roles and tokens limit is not read.',
  'contextforge-role': 'Whether its token is an admin’s could not be read.',
  'contextforge-servers': 'Its virtual servers could not be read in full, so some may be missing.',
  'contextforge-tools': 'Not every tool could be read, so some tools, and the MCP servers they come from, may be missing.',
  'contextforge-mcp-servers': 'Its MCP servers could not be read in full, so some may be missing.',
  'contextforge-agents': 'Its agents could not be read in full, so some may be missing.',
  // Microsoft Copilot Studio
  'classic-agents': 'Classic chatbots are not in its inventory.',
  'unpublished-changes': 'Changes to a published agent that are not published yet are not in its inventory.',
  'environments-without-dataverse': 'Some environments have no Dataverse this run can read, so their agents’ tools and knowledge sources are not fully known.',
  'unlisted-environments': 'Only the environments you name are read.',
  'dataverse-unreadable': 'Dataverse could not be read in one environment.',
  'components-unreadable': 'Some components of an agent could not be read, so a tool or knowledge source may be missing.',
  'inventory-unread': 'The inventory could not be read, so agents that only the inventory holds are missing.',
  'component-collections-unread': 'Which agents use the shared component collections could not be read, so some tools and knowledge sources may be missing.',
  'connectors-cut': 'The inventory lists at most 200 connectors and operations of an agent, so some of an agent’s may be missing.',
  // Amazon ECS, Kubernetes and other workloads
  'regions': 'The clusters of a region could not be listed.',
  'clusters': 'The tasks or task definitions of a cluster could not be read.',
  'agents-without-signs': 'A workload with no sign of an agent is not seen.',
  'image-labels-unread': 'Whether a repo built an image is not known for some workloads.',
  'images-without-digest': 'A container runs an image that has no digest to name it.',
  'cron-jobs-unnamed': 'Cron jobs cannot be listed, so a cron job’s pods are named by their job, which changes on every run.',
  'pods': 'The pod listing stopped before its end.',
  // Microsoft Entra ID
  'entra-grants': 'Delegated permission grants could not be read, so some agents people granted access are not seen.',
  'entra-grants-backlog': 'The tenant holds more grants than one run reads.',
  'entra-apps': 'Not every service principal could be read, so a grant cannot always be tied to an app.',
  'entra-users': 'Users could not be read, so a grant a person gave cannot always be tied to them.',
  'entra-sign-ins': 'Sign-in logs could not be read, so agents seen only in sign-ins are not found.',
  'entra-sign-ins-licence': 'Sign-in logs need Entra ID P1 or P2, which this tenant does not have.',
  'entra-sign-ins-backlog': 'Entra holds more sign-ins than one run reads.',
  'entra-non-interactive-sign-ins': 'Its sign-in log holds interactive sign-ins only.',
  // Google Workspace
  'google-workspace-tokens': 'People’s app grants could not be read.',
  'google-workspace-tokens-partial': 'Some people’s grants could not be read in this run.',
  'google-workspace-token-sweep': 'Grants are read for a thousand people a run, and this run did not reach everyone.',
  'google-workspace-reports': 'The token audit log could not be read.',
  'google-workspace-reports-backlog': 'The token audit log holds more grants than one run reads.',
  'google-workspace-studio': 'Agents and flows made in Google Workspace Studio are not read.',
  // Chrome Enterprise
  'chrome-browsers': 'The managed browsers could not be read in full. An extension on one that was not read is missing, or listed by person only, so it may show twice.',
  'chrome-profiles': 'The managed profiles could not be read in full.',
  'chrome-extensions-unreported': 'Some Chrome profiles or machines list no extensions. They may have none, or Chrome reporting may be off.',
  'chrome-extensions-not-listed': 'Google counts extensions on some machines and does not list them, so they were not read.',
  'chrome-serials': 'Chrome gave no serial number for some machines (it sends none from Linux), so one that another source lists too shows twice.',
  'chrome-unnamed': 'Some Chrome machines have no name, or a managed profile names no person, so their extensions are left out.',
  'chrome-shared-machines': 'Google marks some machine records as shared, so one record may stand for several machines.',
  'chrome-unmanaged': 'Other browsers, and Chrome that the company does not manage, are not seen.',
  // LiteLLM
  'litellm-hidden-agents': 'Only the agents this key was granted, or that a key names, are listed, so some may be missing.',
  'litellm-other-rules': 'What an organization, a project, a team member, an end user or the gateway’s config file allows or limits is not read.',
  'litellm-role': 'Its key is not known to be a viewer’s, so the gateway may have left records out without saying so.',
  'litellm-keys': 'Its keys could not be read in full, so no limit on them is counted.',
  'litellm-other-keys': 'Some keys name no agent, person or team, so nobody can be named for them.',
  'litellm-people': 'The people who hold keys could not be read in full.',
  'litellm-teams': 'Some teams could not be read, so what they allow and limit is not known in full.',
  'litellm-agents': 'Its agents could not be read in full, so some may be missing.',
  'litellm-mcp-servers': 'Its MCP servers could not be read in full, so some may be missing.',
  'litellm-access-groups': 'Some access comes through an access group or a toolset, which is not followed.',
  // Microsoft 365
  'm365-app-permissions': 'The application permissions of some apps could not be read.',
  'm365-app-permissions-backlog': 'The tenant has more apps or permissions than one run reads.',
  'm365-teams-consents': 'The consents on teams could not be read.',
  'm365-teams-partial': 'Some teams’ consents could not be read in this run.',
  'm365-teams-backlog': 'The tenant has more teams than one run reads.',
  'chat-and-user-consents': 'Consents to Teams apps given in one chat or for one person are not read.',
  // n8n
  'sub-workflow-tools': 'What a workflow reaches through another workflow it calls as a tool is not followed.',
  'expression-urls': 'A tool whose address is an expression is known only when the workflow runs.',
  'published-version-unread': 'Some published workflows were read as drafts, which may differ.',
  'workflows': 'The workflow listing stopped before its end.',
  'agents': 'Standalone agents could not be read in full, so some may be missing.',
  'expression-agents': 'An agent that a node names or defines by an expression is known only when the workflow runs.',
  // Okta
  'okta-apps': 'Okta apps could not be read in full.',
  'okta-system-log': 'The Okta system log could not be read.',
  'okta-system-log-backlog': 'The system log holds more events than one run reads.',
  // Slack
  'slack-approved-apps': 'The apps the organization approved could not be read in full.',
  'slack-audit-logs': 'Slack’s audit log could not be read.',
  'slack-audit-logs-backlog': 'Slack’s audit log holds more app installs than one run reads.',
  'slack-workspace-approvals': 'Apps that only one Slack workspace approved are not read.',
  'slack-ai-activity': 'What AI apps and agents do inside Slack is not read.',
  // 1Password
  'ai-insights-refused': '1Password refused AI Insights: the plan does not include it, the account has it turned off, or the key may not read it.',
  'ai-insights-off': 'AI Insights is not turned on, or has collected nothing yet.',
  'ai-apps': 'Not every AI app could be read, so some may be missing.',
  'ai-app-people': 'The people who use some AI apps could not be read.',
  'ai-mcp-servers': 'Not every MCP server could be read, so some may be missing.',
  'ai-mcp-connections': 'The machines some MCP servers are set up on could not be read.',
  'registered-people': 'Not every person could be read, so some of what it found names no one.',
  'registered-machines': 'Not every machine could be read, so some of what it found names no machine.',
  'use-not-collected': 'Some use is never collected: apps 1Password does not know, private browsing, and data the account does not collect.',
  'app-use-names-no-machine': 'A person’s use of an app names no machine, so only an app with an MCP server is tied to one.',
  'ignored-apps': 'The use of an app the company marked ignored is left out.',
  'surfaces-past-ten': 'Only the ten tools each person used an app through most are listed.',
  // OpenAI Frontier
  'no-public-api': 'OpenAI Frontier publishes no API that lists its agents, so this source reads nothing.',
  // The code scan and the Analyzer
  'analyzer_not_installed': 'The Analyzer was not found, so agents in code were not checked for findings.',
  'analyzer_skipped': 'The Analyzer was turned off for this run.',
  'analyzer_too_old': 'The Analyzer is older than this release accepts.',
  'analyzer_version_unknown': 'The Analyzer’s version could not be read.',
  'analyzer_failed': 'The Analyzer stopped with an error.',
  'analyzer_timeout': 'The Analyzer was stopped at its time limit.',
  'analyzer_rules_not_cached': 'The Analyzer has no rules saved on this machine.',
  'analyzer_wrong_binary': 'The program found is not the open-source Analyzer.',
  'analyzer_bad_output': 'The Analyzer’s output could not be read.',
  'analyzer_files_skipped': 'The Analyzer skipped some files.',
  'analyzer_rules_stale': 'The Analyzer’s saved rules are past their signed date.',
  'analyzer_rules_skipped': 'The Analyzer skipped rules it cannot run.',
  'repo_no_remote': 'A repository has no usable remote, so its name is not known.',
  'git_not_installed': 'Git was not found.',
  'git_failed': 'A git command failed.',
  'setup_parts_not_read': 'A coding-agent setup was found, but its parts were not read.',
  'workflow_scripts_not_read': 'An agent that a GitHub workflow starts from a script, inside another action or through a workflow of another repo is not found.',
  'workflow_files_not_read': 'Some GitHub workflow files could not be read in full, so an agent that one of them starts may be missing.',
  'test_files_left_out': 'What only test files show is left out, such as a sample agent in a folder named tests, testdata or fixtures.',
  'values_left_out': 'Some values were left out of the report because it does not take them.',
  'values-left-out': 'Some values were left out of the report because it does not take them.',
  'records-left-out': 'Some records of agents name no person or machine the report can use, so they are left out.',
  'records-invalid': 'Some records do not have the form the report needs, so they are left out.',
  // GitHub, GitLab, Bitbucket and Azure DevOps repos
  'default-branch-only': 'Only the default branch of each repo was read.',
  'repos-prefiltered': 'Repos whose manifests, workflow files and paths show no sign of an agent were not cloned or scanned.',
  'committers-not-read': 'The clones are shallow, so who committed to a repo is not known.',
  'archived-repos': 'Archived and disabled repos were skipped.',
  'repos-not-listed': 'The repo listing stopped before its end.',
  'repos-not-scanned': 'Some repos were not scanned, because a clone or scan failed, a repo had no usable name, or time ran out.',
  'repos-over-limit': 'More repos qualified for a scan than max_repos allows, so the rest were not scanned.',
  'repos-too-large': 'Repos over 1 GiB were not cloned.',
  'leaked-keys-not-checked': 'Not every repo was checked for leaked AI keys. It needs GitHub secret scanning on the repo, and a credential with read access to the organization’s secret scanning alerts.',
  'installed-apps-not-checked': 'The AI apps installed on the GitHub organization were not checked, or not all of them. The credential needs read access to the organization’s Administration.',
  // This machine
  'skipped_outside': 'Some files outside the folders it reads were skipped.',
  'skipped_unparsed': 'Some files could not be understood and were skipped.',
  'skipped_label': 'Some names or entries could not be read or shown, so they were skipped.',
  'read_denied.stat': 'It was not allowed to check whether some files are there.',
  'no_full_disk_access': 'macOS did not let it read some folders, such as those of Chrome, Edge or Brave. The app that runs it usually needs Full Disk Access (System Settings, Privacy & Security).',
  'skipped_invalid': 'Some values were not valid and were skipped.',
  'skipped_link': 'Some links were not followed.',
  'skipped_special_file': 'Some special files were not read.',
  'skipped_placeholder': 'Some placeholder files were not read.',
  'skipped_cap': 'Some items were left out because the scan reached its limit.',
  'scan_deadline': 'The scan reached its time limit before it finished.',
  'other_accounts': 'The home folders of other accounts on the machine were not read.',
  'lead_without_person': 'Some installed apps have no person to name.',
  'registry_unloaded': 'Some accounts are not signed in, so their apps and a Claude Code policy of their own are not seen.',
  'server_managed_policy': 'A policy a vendor’s server sets is not visible from here.',
  'snap_settings': 'An agent installed as a snap keeps its settings in a folder of its own, which is not read.',
  'wsl': 'The files inside a WSL distribution are not read, because that takes a scan inside it.',
  'signatures_stale': 'The detection data is out of date.',
  // This machine, later releases, and Fleet
  'agent-parts': 'It cannot see an agent’s parts, such as its skills and hooks.',
  'mcp-configs': 'Fleet cannot see its MCP settings.',
  'processes': 'Fleet cannot see running processes.',
  'hosts': 'The Fleet host list could not be read in full.',
  'host-software': 'Some hosts listed no software, so nothing on them could be matched.',
  // Traces, and the log records of coding agents
  'agents-not-instrumented': 'An agent that is not set up to send its telemetry is not seen.',
  'spans-sampled-out': 'What a sampler dropped before the traces were kept is not known.',
  'log-only-tools': 'Tools that send only log records are not seen, except the coding agents whose records the OpenTelemetry source reads.',
  'mcp-servers-not-named': 'An MCP server on the agent’s own machine often has no name in a trace, so only its tools are shown.',
  'no-spans': 'There was no span to read, so nothing is known about agents that send traces.',
  'spans-not-recognized': 'The spans come from no instrumentation this source knows, so agents may be missing.',
  'spans-without-agent': 'Some calls name no agent, so what they used is not shown.',
  'services-not-named': 'Some programs send no service name, so agents with the same name in two of them are shown as one.',
  'coding-agents-without-machine': 'What a coding agent sends about itself seldom names a machine that other sources know, so one agent can be listed twice: here, and by its machine there.',
  'coding-agents-without-person': 'Who uses a coding agent is not read from its traces, so one that is known by them alone has no owner.',
  'mcp-server-names-off': 'Some coding agents leave the names of their MCP servers out of their log records, so a server can be missing here: the setting that adds them also sends the agent’s commands and tool inputs.',
  'people-not-named': 'Some log records of coding agents do not say who uses them, so those agents have no owner.',
  'people-not-listed': 'An agent that a company built with a coding agent can name whom it worked for, such as a customer. That person is not listed.',
  'log-and-metric-lines': 'Some of the data is metrics, profiles or log records of other programs, which are not read.',
  'files-compressed': 'Some compressed files were not read, so set the file exporter to format json with no compression.',
  'files-protobuf': 'Some files in protobuf were not read, so set the file exporter to format json.',
  'files-not-traces': 'Some files hold no traces or log records and were not read.',
  'files-unreadable': 'Some files could not be opened.',
  'files-over-limit': 'There are more files than one run lists, so some were not read.',
  'links-not-followed': 'Some links were not followed.',
  'lines-too-long': 'Some lines were longer than one run reads.',
  'lines-unreadable': 'Some lines could not be understood.',
  'older-traces-not-read': 'There was more data than one run reads, so the oldest was left out.',
  'agents-left-out': 'There are more agents than one run reports, so those seen longest ago were left out.',
  // The trace stores, Jaeger and Grafana Tempo
  'traces-before-window': 'It reads only as many days back as its days setting says, so an agent that last ran before that is not seen.',
  'traces-unreadable': 'Some traces could not be read, or only a part of one.',
  'services-not-read': 'Some services were not asked about, so agents may be missing.',
  'traces-without-agent-not-read': 'Only traces that name an agent or mark its run are asked for, so a call to a model outside of one is not seen.',
  'agents-not-looked-for': 'Some agents were not looked for, so they may be missing.',
  'agents-without-traces': 'The server lists agents that it gave no trace of, so they are missing. A later run may find them.',
  'workloads-not-joined': 'Some workloads run more than one agent, so what another source says of the workload is not tied to any of them.',
  // Any source
  'pass-timeout': 'It reached its time limit before it finished.',
  'unnamed-gap': 'It reported a gap whose name could not be shown.',
};

// What a later release will read on a machine, named in a gap.
const OV_LATER = {
  browser_builtin_ai: 'AI features built into a browser',
  jetbrains_bundled: 'plugins that come with a JetBrains editor',
  other_browsers: 'extensions in browsers it does not know',
  other_editors: 'AI extensions in editors it does not know',
  safari_extensions: 'Safari extensions',
};
// The coding agents a gap can name: one part of them, or as a report of an
// earlier version does, all of them.
const OV_PARTS = { claude: 'Claude Code', codex: 'Codex', cursor: 'Cursor', 'gemini-cli': 'Gemini CLI', 'github-copilot': 'GitHub Copilot', vscode: 'VS Code' };

// ovGap is the sentence of one gap code. An unknown code gets a general
// sentence that names it.
function ovGap(code) {
  if (OV_GAPS[code]) return OV_GAPS[code];
  if (code.indexOf('read_denied.') === 0) return 'It was not allowed to read ' + code.slice(12).replace(/[_-]/g, ' ').replace('jetbrains', 'JetBrains') + '.';
  if (code.indexOf('wsl.') === 0) return 'The files inside the WSL distribution ' + code.slice(4) + ' were not read, because that takes a scan inside it.';
  if (code.indexOf('key_conflict.') === 0) return 'Two records disagreed on one ' + code.slice(13) + ' key.';
  return 'This source named a gap, ' + code + ', that this page has no wording for.';
}

// ovGapLines are the sentences of a source's gaps. What a later release will
// read goes in one sentence, and what is not read of a coding agent in one for
// each agent.
function ovGapLines(src) {
  const items = [];
  const whole = [];
  const some = {};
  const out = [];
  (src.gaps || []).forEach((c) => {
    const part = c.indexOf('parts.') === 0 ? c.slice(6) : '';
    const agent = Object.keys(OV_PARTS).find((k) => part.indexOf(k + '-') === 0);
    if (OV_LATER[c]) items.push(OV_LATER[c]);
    else if (agent) (some[agent] = some[agent] || []).push(part.slice(agent.length + 1).replace(/-/g, ' '));
    else if (part) whole.push(OV_PARTS[part] || part);
    else out.push(ovGap(c));
  });
  if (whole.length) items.push('the parts of ' + list(whole));
  const later = items.length ? ['Not read in this release: ' + list(items) + '.'] : [];
  return later.concat(Object.keys(some).map((k) => 'Not read of ' + OV_PARTS[k] + ': its ' + list(some[k]) + '.'), out);
}

// The words that start a sentence and may start a clause when it follows
// another, for lowering the first letter. A name such as Entra stays as it is.
const OV_COMMON = /^(A|An|The|It|Its|Some|Only|More|What|Classic|Whether|Needs|Cards|Owners|Delegated|Registry|External|Tools|Two|This|Not|There|Every|People|Agents|Archived|Repos|Cron|Fleet|Grants|Sign-in|Users|Dataverse|Cluster|Pod|Hosts|Detection|Home)\b/;

function ovLower(t) {
  return OV_COMMON.test(t) ? t.charAt(0).toLowerCase() + t.slice(1) : t;
}

function ovNoDot(t) {
  return t.replace(/\.$/, '');
}

// ovGapPhrase says as one clause, with no final dot, what a source that was partly
// read left out. What it can never see is on the Sources screen, with the rest.
function ovGapPhrase(src) {
  const never = sourceFacts(src.id).standing || [];
  const left = (src.gaps || []).filter((g) => never.indexOf(g) < 0);
  return ovGapLines(left.length ? { gaps: left } : src).map((t) => ovNoDot(ovLower(t))).join('; ');
}

const OV_ROLES = [['found', 'Found'], ['identity', 'Owner'], ['access', 'Touches'], ['risk', 'Risks'], ['control', 'Stage']];

// The words for each owner source, by how the owner is known.
const OV_VIA = {
  codeowners: 'CODEOWNERS',
  device_owner: 'the person’s own machine',
  use: 'the person’s own use',
  home_account: 'this machine’s home folder',
  committer: 'the commit history',
  registry: 'the agent registry',
  oauth_consent: 'the consent of an app',
  delegated_grant: 'a delegated grant',
  cloudtrail_creator: 'the AWS creator record',
  key_creator: 'an API key',
};

// The words for what holds an agent in place.
const OV_MECH = {
  agt: 'A policy toolkit',
  hooks: 'A managed hook',
  'mcp-gateway': 'A gateway',
  openshell: 'A sandbox',
  'strands-box': 'A sandbox',
  'vendor-policy': 'A vendor policy',
  identity: 'Its identity',
};

const OV_PROVIDERS = ['github', 'gitlab', 'bitbucket', 'azure-devops'];
const OV_HOSTS = { 'github.com': 'github', 'gitlab.com': 'gitlab', 'bitbucket.org': 'bitbucket', 'dev.azure.com': 'azure-devops' };
// The sources that keep a credential: discover connect <id> asks for it.
const OV_CONNECT = ['agent-365', 'bedrock-agentcore', 'agentforce', 'chrome-enterprise', 'contextforge', 'copilot-studio', 'cloud-ecs', 'entra', 'fleet', 'google-workspace', 'jaeger', 'litellm', 'n8n', 'okta', 'onepassword', 'slack', 'tempo'];
// What a source adds for a result column, for the "Fill the gaps" lines.
const OV_ADDS = {
  found: 'it finds agents the run did not see',
  owner: 'it names an owner for the agents it lists',
  touches: 'it shows what the agents it lists can reach',
  risks: 'it checks the agents it reads for risks',
};
const OV_COLUMN = { found: 'Found', owner: 'Owner', touches: 'Touches', risks: 'Risks' };

// ---------------------------------------------------------------- facts

// ovProviderRead is true when the run read the repositories of a provider, such as GitHub.
function ovProviderRead() {
  return SOURCES.some((s) => OV_PROVIDERS.indexOf(s.id) >= 0 && (s.status === 'used' || s.status === 'partial'));
}

// ovRepos are the repositories the run names, as host/owner/name. A setup does not say
// whether its repository was read on this machine or at a provider, so with local they
// count only when no provider was read.
function ovRepos(local) {
  const seen = [];
  OBS.forEach((o) => {
    if (o.connector === 'code' && typeof o.source === 'string' && o.source.indexOf('repo:') === 0) {
      const r = o.source.slice(5);
      if (seen.indexOf(r) < 0) seen.push(r);
    }
  });
  if (local && ovProviderRead()) return seen;
  (REPORT.setups || []).concat(PAGE.setups || []).forEach((st) => {
    if (typeof st.repo === 'string' && st.repo && seen.indexOf(st.repo) < 0) seen.push(st.repo);
  });
  return seen;
}

// ovReposRead says what the code scan read on this machine: the one repository by its name,
// when the report knows it, or how many.
function ovReposRead() {
  const names = ovRepos(true);
  return PAGE.repos === 1 && names.length === 1 ? 'the repository ' + adRepo('repo:' + names[0]) : plural(PAGE.repos || 0, 'repository', 'repositories');
}

// ovApp names an app in a sentence: the Claude desktop app.
function ovApp(app) {
  return (/ app$/.test(app.name) ? 'the ' : '') + app.name + (app.source ? ' on ' + plural(app.machines, 'machine', 'machines') : '');
}

// ovMaybe says what may hold or be an agent the report does not list: each repository that
// uses an agent framework or holds an agent card, with the file that shows it, one whose
// name is not known, and each app that people sign in to, on this machine or on those a
// source lists.
function ovMaybe() {
  const files = new Map();
  OBS.forEach((o) => {
    const at = o.kind === 'lead' && /^repo:(.+)$/.exec(o.source || '');
    if (at && !files.has(at[1])) files.set(at[1], (o.evidence || {}).path);
  });
  const repos = Array.from(files.keys()).sort();
  const named = repos.slice(0, 3).map((r) => ovShort(r) + (files.get(r) ? ' (' + files.get(r) + ')' : ''));
  const noName = SOURCES.some((s) => s.id === 'code' && (s.gaps || []).indexOf('repo_no_remote') >= 0);
  const from = Array.from(new Set((PAGE.apps || []).map((a) => a.source)));
  return (repos.length ? ' ' + plural(repos.length, 'repository', 'repositories') + ' may hold agents that are not listed' +
    (repos.length > 3 ? ', such as ' : ': ') + list(named) + '.' : '') +
    (noName ? ' The agents of a repository with no usable remote are not listed.' : '') + from.map(ovMaybeApps).join('');
}

// ovMaybeApps says it of the apps on the machines a source lists, or on this one.
function ovMaybeApps(source) {
  const apps = PAGE.apps.filter((a) => !a.listed && a.source === source);
  if (!apps.length) return '';
  const where = source ? 'on machines in ' + sourceName(source) : 'on this machine';
  const found = apps.slice(0, 3).map((a) => ovApp(a) + (a.servers ? ' (' + plural(a.servers.length, 'MCP server', 'MCP servers') + ')' : ''));
  return ' ' + plural(apps.length, 'app ' + where + ' may be an agent that is not listed', 'apps ' + where + ' may be agents that are not listed') +
    (apps.length > 3 ? ', such as ' : ': ') + list(found) + '.';
}

// ovRepoServers says how many MCP servers the repositories set up for coding agents. There
// can be more when one of their settings files was not read in full.
function ovRepoServers() {
  const having = (PAGE.setups || []).filter((st) => st.servers);
  const repos = Array.from(new Set(having.map((st) => st.repo)));
  const servers = new Set([].concat(...having.map((st) => st.servers)));
  const more = (PAGE.setups || []).some((st) => st.unread);
  return repos.length ? (more ? ' At least ' : ' ') + plural(servers.size, 'MCP server is', 'MCP servers are') + ' set up for coding agents in ' +
    (repos.length === 1 ? ovShort(repos[0]) : repos.length + ' repositories') + '.' : '';
}

// ovShort drops the host from a repository name: acme/support-agents.
function ovShort(repo) {
  return String(repo).replace(/^[^/]*\.[^/]*\//, '');
}

// ovRepoText names a few repositories and counts the rest.
function ovRepoText(repos, max) {
  const names = repos.map(ovShort);
  const m = max || 3;
  if (names.length <= m) return list(names);
  return names.slice(0, m).join(', ') + ' and ' + (names.length - m) + ' more';
}

// ovSafe gives v when it is one plain word that is safe to paste into a
// shell, and def otherwise: a command on the page never runs what a report
// value says.
function ovSafe(v, def) {
  const s = String(v || '');
  return /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(s) ? s : def;
}

// ovOrgCmd is the command that scans an organization. It names the
// organization of a repository the report names, and NAME when it names none.
function ovOrgCmd(provider) {
  const repos = ovRepos();
  for (let i = 0; i < repos.length; i++) {
    const parts = repos[i].split('/');
    const p = OV_HOSTS[parts[0]];
    const owner = ovSafe(parts[1], '');
    if (p && (!provider || p === provider) && owner) return 'discover --org ' + p + ':' + owner;
  }
  return 'discover --org ' + (provider || 'github') + ':NAME';
}

// ovDomain is the company's mail domain, or '' when the run does not know it. The
// domain of whoever ran it is not used: it may be that of a public mail provider.
function ovDomain() {
  return PAGE.org && PAGE.org.indexOf('.') > 0 && PAGE.org.indexOf('@') < 0 ? ovSafe(PAGE.org, '') : '';
}

// ovLeftOut says which flag left a source out of this run, or ''. Such a source may
// well be set up.
function ovLeftOut(id) {
  return sourceFacts(id).left_out || '';
}

// ovRunWith is the command that runs Discover with a variable set, for the shell it ran in.
function ovRunWith(name, value) {
  return PAGE.powershell ? '$env:' + name + " = '" + value + "'; discover" : name + '=' + value + ' discover';
}

// ovSetupCmd is the command that sets up a source that was not set up, or ''.
// A source that says itself how it is set up, or that a flag left out, has none.
function ovSetupCmd(id) {
  if (sourceFacts(id).setup || ovLeftOut(id)) return '';
  if (id === 'code') return 'discover --repo FOLDER';
  if (OV_PROVIDERS.indexOf(id) >= 0) return ovOrgCmd(id);
  if (id === 'a2a-cards') {
    const d = ovDomain();
    return ovRunWith('TRUSTABL_A2A_CARDS_HOSTS', d ? 'agents.' + d : 'HOST');
  }
  if (id === 'opentelemetry') return ovRunWith('TRUSTABL_OPENTELEMETRY_PATH', 'FOLDER');
  if (OV_CONNECT.indexOf(id) >= 0) return 'discover connect ' + id;
  return '';
}

// ovByName puts this machine and the code scan first, then the rest by name.
function ovByName(p, q) {
  const front = (s) => (s.id === 'endpoint' ? 0 : s.id === 'code' ? 1 : 2);
  return (front(p) - front(q)) || sourceName(p.id).localeCompare(sourceName(q.id));
}

// ovStats sorts the sources by how the run went. Those in idle were not read: a flag
// left out those in left, the code scan is in bare when it had no repository, and
// those in unset are not set up.
function ovStats() {
  const by = { used: [], partial: [], failed: [], idle: [] };
  SOURCES.slice().sort(ovByName).forEach((s) => {
    if (s.status === 'used') by.used.push(s);
    else if (s.status === 'partial') by.partial.push(s);
    else if (s.status === 'failed') by.failed.push(s);
    else by.idle.push(s);
  });
  by.left = by.idle.filter((s) => ovLeftOut(s.id));
  by.bare = by.idle.filter((s) => s.id === 'code' && !ovLeftOut(s.id));
  by.unset = by.idle.filter((s) => s.id !== 'code' && !ovLeftOut(s.id));
  return by;
}

// ovToolsLeftOut is true when a flag left a company tool out of this run, so the run
// cannot say that none is connected.
function ovToolsLeftOut() {
  return ovStats().left.some((s) => s.id !== 'endpoint' && s.id !== 'code');
}

// ovLocalOnly is true when the run read no connected tool: every source that
// was used or partly read is the machine scan or the code scan.
function ovLocalOnly() {
  return SOURCES.every((s) => (s.status !== 'used' && s.status !== 'partial') || s.id === 'endpoint' || s.id === 'code');
}

function ovBands() {
  const b = { high: 0, medium: 0, low: 0, scored: 0, partial: 0 };
  AGENTS.forEach((x) => {
    const a = x.a;
    if (a.score == null) return;
    b.scored++;
    if (a.score_partial) b.partial++;
    if (b[a.band] != null) b[a.band]++;
  });
  return b;
}

function ovOwners() {
  const o = { none: [], weak: [], strong: [], unknown: [] };
  AGENTS.forEach((x) => {
    const a = x.a;
    if (a.owner && (a.owner.person || a.owner.account)) (a.owner.strength === 'weak' ? o.weak : o.strong).push(a);
    else if (a.unowned) o.none.push(a);
    else o.unknown.push(a);
  });
  return o;
}

// ovKinds counts every agent record by kind, the listed ones and the others.
function ovKinds() {
  const n = {};
  AGENTS.forEach((x) => { n[x.a.agent_type] = (n[x.a.agent_type] || 0) + 1; });
  UNLISTED.forEach((o) => { n[o.agent_type] = (n[o.agent_type] || 0) + 1; });
  return n;
}

// ovWhere says where an agent is: its machines, its repository, or the sources
// that listed it.
function ovWhere(x) {
  const a = x.a;
  if (a.devices && a.devices.length) {
    const d = a.devices;
    return d.length <= 2 ? list(d) : d.slice(0, 2).join(', ') + ' and ' + (d.length - 2) + ' more';
  }
  const repo = x.obs.find((o) => typeof o.source === 'string' && o.source.indexOf('repo:') === 0);
  if (repo) return ovShort(repo.source.slice(5));
  return list((a.sources || []).map(sourceName));
}

function ovDim(t) {
  return h('span', { class: 'c3' }, t);
}

// narrow: an address may take two lines.
function ovOwnerCell(a, withVia, narrow) {
  const w = ownerWord(a);
  if (!a.owner && !a.unowned) return ovDim(NOT_CHECKED);
  if (!a.owner || !(a.owner.person || a.owner.account)) return ovDim(w);
  let hint = null;
  if (a.owner.strength === 'weak') hint = 'Suggested owner';
  else if (withVia && a.owner.via === 'codeowners') hint = 'From CODEOWNERS';
  return h('div', null, narrow ? agBreaks(w) : w, hint ? h('div', { class: 'hint' }, hint) : null);
}

function ovNext(a) {
  const act = actionOf(a);
  return act ? act.label : ovDim(NOT_CHECKED);
}

function ovName(x) {
  return h('a', { class: 'ov-name', href: '#agent/' + x.a.id }, x.a.name);
}

// A card that holds a heading, a big number or word and some text.
function ovCardB(title, kids, gap) {
  return h('section', { class: 'card' },
    h('div', { class: ['card-b', 'ov-cb', gap ? 'ov-gap' + gap : null] }, h('h2', { class: 'sec ov-sec' }, title), kids));
}

function ovLine(label, value, href, hint) {
  const l = h('span', { class: 'ov-l' }, h('span', { class: 'ov-lt' }, label), hint ? h('span', { class: 'hint' }, hint) : null);
  const v = h('span', { class: 'ov-lv' }, String(value));
  return href ? h('a', { class: 'ov-line', href: href }, l, v) : h('div', { class: 'ov-line' }, l, v);
}

// ---------------------------------------------------------------- overview

// ovLead is the sentence under the heading of the overview.
function ovLead() {
  const by = ovStats();
  const ran = by.used.length + by.partial.length + by.failed.length;
  const bits = [];
  if (by.used.length) bits.push(by.used.length + (by.used.length === 1 ? ' was' : ' were') + ' read in full');
  if (by.partial.length) bits.push(list(by.partial.map((s) => sourceName(s.id))) + ' partly');
  if (by.failed.length) bits.push(list(by.failed.map((s) => sourceName(s.id))) + ' failed');
  let t = '';
  if (ran) {
    t = plural(ran, 'source', 'sources') + ' ran: ' + (bits.length > 2 ? bits.slice(0, -1).join(', ') + ', and ' + bits[bits.length - 1] : bits.join(', and ')) + '.';
  } else {
    t = 'No source ran.';
  }
  const rest = [];
  const count = (set, one, many) => {
    if (set.length) rest.push(set.length + (ran && !rest.length ? ' more' : '') + (set.length === 1 ? one : many));
  };
  count(by.unset, ' is not set up', ' are not set up');
  count(by.left, ' was left out', ' were left out');
  if (by.bare.length) rest.push('the code scan had no local repository to read');
  if (rest.length) t += ' ' + capital(list(rest)) + '.';
  if (ran) t += (ran === 1 ? ' What it saw' : ' What they saw') + ' is joined into one record per agent.';
  if (PAGE.ms != null) t += ' The run took ' + took(PAGE.ms) + '.';
  return t + ovMaybe() + ovRepoServers();
}

function ovRiskCard() {
  const b = ovBands();
  const label = b.high + ' High, ' + b.medium + ' Medium, ' + b.low + ' Low';
  const badge = (n, word, cls, hash) => h('a', { class: ['badge', cls, 'ov-badge'], href: '#agents/' + hash }, n + ' ' + word);
  const notes = [];
  if (b.partial) notes.push(b.partial + (b.partial === 1 ? ' score reads' : ' scores read') + ' “at least”: some of their factors could not be checked.');
  if (UNLISTED.length) {
    notes.push(UNLISTED.length === 1
      ? '1 more record has low confidence and no id, so it has no score.'
      : UNLISTED.length + ' more records have low confidence and no id, so they have no score.');
  }
  return ovCardB('Risk', [
    h('div', { class: 'ov-bigrow' }, h('a', { class: 'ov-big', href: '#agents/high' }, String(b.high)), h('span', { class: 'ov-bigw' }, 'High')),
    bar([{ n: b.high, cls: 'sev-high' }, { n: b.medium, cls: 'sev-medium' }, { n: b.low, cls: 'sev-low' }], label, 380),
    h('div', { class: 'ov-chips' },
      badge(b.high, 'High', 'badge-warning', 'high'), badge(b.medium, 'Medium', 'badge-medium', 'medium'), badge(b.low, 'Low', 'badge-info', 'low')),
    notes.length ? h('span', null, notes.join(' ')) : null,
    h('span', { class: 'hint' }, 'Discover’s own score. ' + BAND_RULE + '.'),
  ]);
}

function ovOwnersCard() {
  const o = ovOwners();
  const n = o.none.length;
  const notes = [];
  if (o.unknown.length) notes.push('For ' + o.unknown.length + ' more, no source could check the owner.');
  if (o.weak.length) notes.push(o.weak.length + (o.weak.length === 1 ? ' has' : ' have') + ' a suggested owner.');
  return ovCardB('Owners', [
    h('div', { class: 'ov-bigrow' }, h('a', { class: 'ov-big', href: '#agents/no-owner' }, String(n)), h('span', { class: 'ov-bigw' }, n === 1 ? 'has no owner' : 'have no owner')),
    notes.length ? h('span', null, notes.join(' ')) : null,
  ]);
}

function ovReachCard() {
  const n = AGENTS.filter((x) => sensitive(x.a)).length;
  const un = AGENTS.filter((x) => notChecked(x.a, 'sensitive_reach')).length;
  return ovCardB('Reach', [
    h('div', { class: 'ov-bigrow' }, h('a', { class: 'ov-big', href: '#agents/sensitive' }, String(n)), h('span', { class: 'ov-bigw' }, n === 1 ? 'reaches sensitive data' : 'reach sensitive data')),
    h('span', null, 'Mail, files, chat messages, MCP servers or cloud services.' + (un ? ' Not checked for ' + plural(un, 'agent', 'agents') + '.' : '')),
  ]);
}

function ovNextCard() {
  const rows = ACTION_ORDER.map((k) => {
    const n = AGENTS.filter((x) => x.a.action === k).length;
    return ovLine(ACTION[k].label, n, '#agents/action:' + k, ACTION[k].hint);
  });
  return ovCardB('Next steps', [rows, h('span', { class: 'hint' }, 'Each one is a step in the Trustabl Console.')], 8);
}

function ovKindsCard() {
  const n = ovKinds();
  const known = KIND_ORDER.filter((k) => n[k]);
  const other = Object.keys(n).filter((k) => KIND_ORDER.indexOf(k) < 0 && n[k]);
  const rows = known.concat(other).map((k) => ovLine(kindWord(k, true), n[k], '#agents/kind:' + k));
  return ovCardB('Kinds', rows.length ? rows : h('span', null, 'No agent was found.'), 4);
}

function ovHighest() {
  const ranked = AGENTS.filter((x) => x.a.score != null)
    .sort((p, q) => (q.a.score - p.a.score) || (p.index - q.index)).slice(0, 5);
  const rows = ranked.map((x) => h('tr', null,
    h('td', null, ovName(x), h('div', { class: 'hint' }, kindWord(x.a.agent_type) + ' · ' + ovWhere(x))),
    h('td', null, ovOwnerCell(x.a, false)),
    h('td', null, scoreBadge(x.a)),
    h('td', null, ovNext(x.a))));
  if (!rows.length) rows.push(h('tr', null, h('td', { colspan: 4, class: 'c3' }, 'No agent has a score.')));
  const total = AGENTS.length + UNLISTED.length;
  return h('section', { class: 'card ov-main', 'aria-labelledby': 'ov-high-h' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title', id: 'ov-high-h' }, 'Highest risk'),
      h('a', { class: 'ov-aside', href: '#agents' }, 'See all ' + total)),
    h('div', { class: 'ov-scroll' }, h('table', { class: 'tbl ov-tbl' },
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, 'Agent'), h('th', { scope: 'col' }, 'Owner'),
        h('th', { scope: 'col', class: 'on' }, 'Score'), h('th', { scope: 'col' }, 'Next step'))),
      h('tbody', null, rows))));
}

function ovSourcesCard() {
  const by = ovStats();
  const ran = by.used.length + by.partial.length + by.failed.length;
  const chips = [];
  if (by.used.length) chips.push(h('span', { class: 'badge badge-pill badge-success' }, by.used.length + ' used'));
  if (by.partial.length) chips.push(h('span', { class: 'badge badge-pill badge-medium' }, by.partial.length + ' partly read'));
  if (by.failed.length) chips.push(h('span', { class: 'badge badge-pill badge-danger' }, by.failed.length + ' failed'));
  if (by.idle.length) chips.push(h('span', { class: 'badge badge-pill badge-neutral' }, by.idle.length + ' skipped'));
  const names = (arr) => list(arr.map((s) => sourceName(s.id)));
  const block = (title, text) => h('div', { class: 'ov-blk' }, h('span', { class: 'sec' }, title), h('span', null, text));
  const kids = [h('div', { class: 'ov-chips' }, chips)];
  if (by.used.length) kids.push(block('Used', names(by.used)));
  if (by.partial.length) {
    kids.push(block('Partly read', by.partial.map((s) => {
      const g = ovGapPhrase(s) || s.problem || 'not read in full';
      return sourceName(s.id) + ': ' + g;
    }).join('. ')));
  }
  if (by.failed.length) {
    kids.push(block('Failed', by.failed.map((s) => sourceName(s.id) + (s.problem ? ': ' + ovNoDot(s.problem) : '')).join('. ')));
  }
  if (by.idle.length) {
    kids.push(block('Skipped', [[by.unset, 'not set up'], [by.bare, 'no local repository to read'], [by.left, 'left out of this run']].filter((p) => p[0].length)
      .map((p) => names(p[0]) + ': ' + p[1]).join('. ')));
  }
  const untested = by.used.concat(by.partial, by.failed).filter((s) => s.tested !== 'live');
  if (untested.length) {
    const one = untested.length === 1;
    const which = untested.length < ran ? untested.length + ' of the ' + ran + ' sources that ran'
      : one ? 'The one source that ran' : 'All ' + ran + ' sources that ran';
    kids.push(h('div', { class: 'ov-warn' }, icon('warning'),
      h('span', null, which + (one ? ' is ' : ' are ') + TESTED.untested + ': ' + (one ? 'it has not' : 'none has') +
        ' run against a real account yet. Use ' + (one ? 'its' : 'their') + ' results at your own risk.')));
  }
  return h('section', { class: 'card ov-side', 'aria-labelledby': 'ov-src-h' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title', id: 'ov-src-h' }, 'Sources'), h('a', { class: 'ov-aside', href: '#sources' }, 'See sources')),
    h('div', { class: 'card-b ov-cb ov-sp14' }, kids));
}

// ovFix draws the "Fill the gaps" part of one recommendation: the lines, and
// the commands that carry them out.
function ovFix(rec) {
  const by = {};
  SOURCES.forEach((s) => { by[s.id] = s; });
  const lines = [];
  const cmds = [];
  const add = (c) => { if (c && cmds.indexOf(c) < 0) cmds.push(c); };
  const fix = {}; // what says more of a source that was not read in full
  (rec.connectors || []).map((id) => ({ id: id })).sort(ovByName).forEach((c) => {
    const id = c.id;
    const s = by[id];
    const name = sourceName(id);
    const adds = OV_ADDS[rec.column] || 'it adds what this run could not see';
    if (s && (s.status === 'partial' || s.status === 'failed')) {
      fix[id === 'endpoint' || id === 'code' ? 'doctor' : 'connections'] = true;
      const why = s.status === 'failed' ? 'its last read failed' + (s.problem ? ' (' + ovNoDot(s.problem) + ')' : '') : 'it was only partly read';
      const gap = s.status === 'partial' ? ovGapPhrase(s) : '';
      lines.push('Fix ' + name + ': ' + why + (gap ? ', and ' + gap : '') + '.');
    } else if (id === 'endpoint' && AGENTS.length) {
      // The agents are on machines that this run did not scan. A scan there reports
      // that one machine, and names people by a mail domain it is given.
      lines.push('Run the machine scan on their machines: ' + adds + '. Each machine gets a report of its own.');
      add('discover endpoint' + (rec.column === 'owner' ? ' --person-domain DOMAIN' : ''));
    } else {
      const left = ovLeftOut(id);
      const how = left ? capital(left) + '.' : sourceFacts(id).setup;
      lines.push('Add ' + name + ': ' + adds + '.' + (how ? ' ' + how : ''));
      add(ovSetupCmd(id));
    }
  });
  const shown = lines.slice(0, 3);
  let more = null;
  if (lines.length > 3) {
    more = 'And ' + (lines.length - 3) + ' more. "discover sources" lists every source, what it fills and what it needs.';
    add('discover sources');
  }
  if (fix.doctor) {
    shown.push('Doctor checks what Discover needs on this machine.');
    cmds.unshift('discover doctor');
  }
  if (fix.connections) {
    shown.push('Connections tries each login and says which ones do not work.');
    cmds.unshift('discover connections');
  }
  return { lines: shown, more: more, cmds: cmds.slice(0, 3) };
}

function ovRecTitle(rec, total) {
  const n = rec.agents;
  if (total === 0) return 'No agent was found yet.';
  if (rec.column === 'found') return plural(n, 'agent is', 'agents are') + ' known only from a machine the machine scan did not read, out of ' + total + '.';
  const what = { owner: 'Owner', touches: 'What it touches', risks: 'Risks' }[rec.column] || capital(rec.column);
  const blank = rec.column === 'owner' && ovOwners().weak.length ? 'blank or only suggested' : 'blank';
  return what + ' is ' + blank + ' for ' + n + ' of ' + total + ' agents.';
}

function ovGaps() {
  const recs = REPORT.recommendations || [];
  const total = AGENTS.length + UNLISTED.length;
  const items = recs.map((rec) => {
    const f = ovFix(rec);
    return h('li', { class: 'ov-rec' },
      h('span', { class: 'badge badge-neutral ov-recb' }, OV_COLUMN[rec.column] || capital(rec.column)),
      h('div', { class: 'ov-recm' },
        h('span', { class: 'ov-rect' }, ovRecTitle(rec, total)),
        f.lines.map((t) => h('span', { class: 'c2' }, t)),
        f.more ? h('span', { class: 'c2' }, f.more) : null),
      f.cmds.length ? h('div', { class: 'ov-cmds' }, f.cmds.map(cmdbox)) : null);
  });
  return h('section', { class: 'card', 'aria-labelledby': 'ov-gaps-h' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title', id: 'ov-gaps-h' }, 'Fill the gaps'),
      h('span', { class: 'hint' }, plural(recs.length, 'suggestion', 'suggestions') + ' from this run')),
    h('ul', { class: 'ov-recs' }, items));
}

// ovOpen is one sentence for each thing that the comparison could not tell.
function ovOpen() {
  const out = [];
  const say = (rows, of, text) => {
    const some = rows.filter((x) => x[of]);
    const n = some.reduce((t, x) => t + x[of], 0);
    if (n) out.push(text(n) + ': ' + list(some.map((x) => sourceName(x.source) + (x.why ? ' ' + UNSURE[x.why] : '') + ' (' + x[of] + ')')) + '.');
  };
  const first = CHANGES.first_read || [];
  const open = CHANGES.not_checked || [];
  say(first.filter((x) => !x.other_version), 'agents', (n) => plural(n, 'agent is', 'agents are') + ' not called new, because no earlier run had looked where ' + (n === 1 ? 'it is' : 'they are'));
  say(first.filter((x) => x.other_version), 'agents', (n) => plural(n, 'agent is', 'agents are') + ' not called new, because ' + (n === 1 ? 'it was' : 'they were') + ' first found after an update and may have been there before');
  say(open, 'agents', (n) => plural(n, 'agent that an earlier run saw was', 'agents that earlier runs saw were') + ' not checked this time, so ' + (n === 1 ? 'it does' : 'they do') + ' not count as gone');
  say(open, 'changes', (n) => 'What changed of ' + plural(n, 'agent', 'agents') + ' could not be checked');
  if (CHANGES.oldest) out.push('A source that the last run did not read is compared with what it said before, back to ' + when(CHANGES.oldest) + '.');
  return out;
}

const OV_SINCE_ROWS = 8;

// ovShare takes the first rows of each list, in turn, until there are enough, so that
// a long list does not hide the others.
function ovShare(lists, max) {
  const take = lists.map(() => 0);
  let left = Math.min(max, lists.reduce((n, l) => n + l.length, 0));
  while (left > 0) {
    lists.forEach((l, i) => {
      if (left > 0 && take[i] < l.length) { take[i]++; left--; }
    });
  }
  return [].concat.apply([], lists.map((l, i) => l.slice(0, take[i])));
}

// ovSince is what is new, changed and gone since the last run. A report that does not
// say whether it was compared shows nothing.
function ovSince() {
  if (!CHANGES.status) return null;
  const aside = COMPARED ? 'Compared with ' + when(CHANGES.since) : '';
  const card = (body) => h('section', { class: 'card', 'aria-labelledby': 'ov-since-h' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title', id: 'ov-since-h' }, 'Since the last run'), aside ? h('span', { class: 'hint' }, aside) : null), body);
  if (!COMPARED) {
    return card(h('div', { class: 'card-b' }, CHANGES.status === 'off'
      ? 'This run was told to compare nothing and to keep nothing, with --no-compare.'
      : 'There is nothing to compare with yet. From the next run on, this shows which agents are new, changed or gone.'));
  }
  const byScore = (p, q) => ((q.a.score || 0) - (p.a.score || 0)) || (p.index - q.index);
  const fresh = AGENTS.filter((x) => isNew(x.a)).sort(byScore);
  const changed = AGENTS.filter((x) => CHANGED_BY_ID[x.a.id]).sort(byScore);
  const count = (n, word, hash) => h(n ? 'a' : 'span', { class: 'ov-ch', href: n ? hash : null }, h('span', { class: 'ov-big' }, String(n)), ' ', h('span', { class: 'ov-bigw' }, word));
  const open = ovOpen();
  const row = (badge, name, hint, what, owner, score) => h('tr', null,
    h('td', { class: 'ov-chb' }, badge), h('td', null, name, h('div', { class: 'hint' }, hint)),
    h('td', { class: 'ov-chw' }, what), h('td', null, owner), h('td', null, score));
  const lists = [
    fresh.map((x) => row(newBadge(), ovName(x), kindWord(x.a.agent_type) + ' \u00b7 ' + ovWhere(x),
      ovTouchWords(x.a), ovOwnerCell(x.a, false, true), scoreBadge(x.a))),
    changed.map((x) => row(h('span', { class: 'badge badge-neutral' }, 'Changed'), ovName(x), kindWord(x.a.agent_type) + ' \u00b7 ' + ovWhere(x),
      CHANGED_BY_ID[x.a.id].map((f) => h('div', null, factWords(f) + '.')), ovOwnerCell(x.a, false, true), scoreBadge(x.a))),
    GONE.map((g) => row(h('span', { class: 'badge badge-neutral' }, 'Gone'), h('span', { class: 'ov-gone' }, g.name), kindWord(g.agent_type) + ' \u00b7 ' + goneWhere(g),
      'No longer ' + goneFrom(g) + '. Last seen ' + day(g.last_seen) + '.', g.owner ? agBreaks(g.owner) : ovDim('Not known'), g.band ? ovDim('was ' + BAND[g.band]) : ovDim('No score'))),
  ];
  const rows = ovShare(lists, PRINTING ? Infinity : OV_SINCE_ROWS);
  const more = fresh.length + changed.length + GONE.length - rows.length;
  return card([
    CHANGES.other_version ? h('div', { class: 'card-b' }, 'This is the first run after an update, so it cannot say which agents are new, changed or gone. The next run can.') : null,
    CHANGES.other_version ? null : h('div', { class: 'card-b ov-chs' }, count(fresh.length, 'new', '#agents/new'), count(changed.length, 'changed', '#agents/changed'), count(GONE.length, 'gone', '#agents/gone')),
    CHANGES.other_version ? null : !rows.length ? h('div', { class: 'card-b ov-cht' }, open.length ? 'No agent is new, changed or gone in what could be compared.' : 'No agent is new, changed or gone.')
      : h('div', { class: 'ov-scroll ov-cht' }, h('table', { class: 'tbl ov-tbl ov-cht5' },
        h('thead', null, h('tr', null, ['', 'Agent', 'What changed', 'Owner', 'Score'].map((t, i) => h('th', { scope: 'col', class: i ? null : 'ov-chb' }, t || h('span', { class: 'sr-only' }, 'Change'))))),
        h('tbody', null, rows))),
    more > 0 ? h('div', { class: 'card-b ov-chn' }, 'And ' + more + ' more. ', h('a', { href: '#agents' }, 'See all agents')) : null,
    open.length ? h('div', { class: 'card-b ov-chn' }, open.map((t) => h('div', null, t))) : null,
  ]);
}

// ovTouchWords says what a new agent touches.
function ovTouchWords(a) {
  const t = agTouches(a);
  if (t.text === NOT_CHECKED) return ovDim('What it touches was not checked');
  if (t.quiet) return ovDim(t.text);
  return 'Touches ' + (/^(SharePoint|MCP)/.test(t.text) ? t.text : t.text.charAt(0).toLowerCase() + t.text.slice(1));
}

function ovMain() {
  const total = AGENTS.length + UNLISTED.length;
  const kids = [
    h('section', { class: 'ov-head' },
      h('div', { class: 'ov-headt' },
        h('h1', { class: 'ov-h1' }, plural(total, 'agent', 'agents') + ' found'),
        h('p', { class: 'ov-lead' }, ovLead())),
      h('a', { class: 'btn btn-secondary ov-btn', href: '#agents' }, 'See all agents')),
    h('section', { class: 'ov-sum', 'aria-label': 'Summary' }, ovRiskCard(), ovOwnersCard(), ovReachCard(), ovNextCard(), ovKindsCard()),
    ovSince(),
    h('div', { class: 'ov-cols' }, ovHighest(), ovSourcesCard()),
  ];
  if ((REPORT.recommendations || []).length) kids.push(ovGaps());
  return h('div', { class: 'ov' }, kids);
}

// ---------------------------------------------------------------- no tools connected

function ovTouches(x) {
  const a = x.a;
  const t = a.touches || [];
  const by = (k) => t.filter((v) => v.kind === k).map((v) => v.value);
  const mcp = by('mcp_server');
  const tools = by('tool');
  const scopes = by('oauth_scope');
  const head = [];
  if (mcp.length) head.push(plural(mcp.length, 'MCP server', 'MCP servers'));
  if (tools.length) head.push(plural(tools.length, 'tool', 'tools'));
  const clouds = by('cloud_resource');
  const hosts = by('host');
  const creds = by('credential');
  if (clouds.length) head.push(plural(clouds.length, 'cloud resource', 'cloud resources'));
  if (hosts.length) head.push(plural(hosts.length, 'host', 'hosts'));
  if (creds.length) head.push(plural(creds.length, 'credential', 'credentials'));
  if (scopes.length) head.push(plural(scopes.length, 'permission', 'permissions'));
  const parts = a.parts || [];
  const bits = [];
  const names = mcp.concat(tools, clouds, hosts, creds);
  if (names.length) bits.push(ovNoDot(some(names, 4)) + '.');
  const kinds = [['plugin', 'plugin', 'plugins'], ['skill', 'skill', 'skills'], ['subagent', 'subagent', 'subagents'], ['hook', 'hook', 'hooks']];
  const have = kinds.map((k) => {
    const n = parts.filter((p) => p.type === k[0]).length;
    return n ? plural(n, k[1], k[2]) : '';
  }).filter(Boolean);
  if (have.length) bits.push(list(have) + '.');
  const flags = {};
  parts.forEach((p) => (p.flags || []).forEach((f) => { flags[f] = true; }));
  const off = [];
  if (flags.approvals_off) off.push('Approvals');
  if (flags.sandbox_off) off.push('the sandbox');
  if (off.length) bits.push(capital(list(off)) + (off.length === 1 && off[0] === 'Approvals' ? ' are off.' : (off.length === 1 ? ' is off.' : ' are off.')));
  if (flags.auto_approve) bits.push('Auto-approve is on.');
  if (flags.shell_any) bits.push('Any shell command is allowed.');
  (a.risks || []).forEach((r) => {
    const sev = r.severity ? r.severity + ' ' : '';
    if (r.signal === 'finding') bits.push('A ' + sev + 'finding from the Analyzer.');
    else if (r.signal === 'credential_leaked') bits.push('A leaked AI key in its repo.');
    else bits.push('A ' + sev + 'risk: ' + String(r.signal || 'unknown').replace(/_/g, ' ') + '.');
  });
  if (!head.length) {
    return h('td', null, h('div', { class: 'c3' }, notChecked(a, 'touches') ? NOT_CHECKED : 'No tools found'),
      bits.length ? h('div', { class: 'hint' }, bits.join(' ')) : null);
  }
  return h('td', null, h('div', null, head.join(', ')), bits.length ? h('div', { class: 'hint' }, bits.join(' ')) : null);
}

function ovStage(a) {
  if (!a.stage || notChecked(a, 'stage')) return h('td', { class: 'c3' }, NOT_CHECKED);
  const good = stageGood(a);
  const by = a.control && a.control.mechanism;
  let hint = '';
  if (by) hint = (OV_MECH[by] || capital(by)) + (good ? '' : ', not seen to block');
  else if (notChecked(a, 'server_managed_policy')) hint = 'Server policy not visible';
  return h('td', null, h('span', { class: ['badge', good ? 'badge-success' : 'badge-neutral'] }, stageWord(a)),
    hint ? h('div', { class: 'hint' }, hint) : null);
}

function ovUnlistedRow(o) {
  const place = String(o.source || '').replace(/^[a-z-]+:/, '');
  return h('tr', null,
    h('td', null, h('span', { class: 'ov-name ov-plain' }, o.name || 'Unnamed'), h('div', { class: 'hint' }, kindWord(o.agent_type) + (place ? ' · ' + place : ''))),
    h('td', { class: 'c3' }, NOT_CHECKED), h('td', { class: 'c3' }, NOT_CHECKED), h('td', { class: 'c3' }, 'No score'),
    h('td', { class: 'c3' }, NOT_CHECKED), h('td', { class: 'c3' }, NOT_CHECKED));
}

function ovLocalTable() {
  const ranked = AGENTS.slice().sort((p, q) => {
    const a = p.a.score == null ? -1 : p.a.score;
    const b = q.a.score == null ? -1 : q.a.score;
    return (b - a) || (p.index - q.index);
  });
  const cap = PRINTING ? Infinity : 10;
  const rows = [];
  ranked.slice(0, cap).forEach((x) => {
    rows.push(h('tr', null,
      h('td', null, ovName(x), h('div', { class: 'hint' }, kindWord(x.a.agent_type) + ' · ' + ovWhere(x))),
      h('td', null, ovOwnerCell(x.a, true)),
      ovTouches(x),
      h('td', null, scoreBadge(x.a)),
      ovStage(x.a),
      h('td', null, ovNext(x.a))));
  });
  const room = cap - rows.length;
  UNLISTED.slice(0, Math.max(room, 0)).forEach((o) => rows.push(ovUnlistedRow(o)));
  const total = AGENTS.length + UNLISTED.length;
  if (!rows.length) rows.push(h('tr', null, h('td', { colspan: 6, class: 'c3' }, ovMachineRead() ? 'No agent was found on this machine.' : 'No agent was found.')));
  return h('section', { class: 'card', 'aria-labelledby': 'ov-agents-h' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title', id: 'ov-agents-h' }, 'Agents'),
      total > cap ? h('a', { class: 'ov-aside', href: '#agents' }, 'See all ' + total) : h('span', { class: 'hint' }, 'Highest score first')),
    h('div', { class: 'ov-scroll' }, h('table', { class: 'tbl ov-tbl ov-tbl6' },
      h('thead', null, h('tr', null, ['Agent', 'Owner', 'Touches'].map((t) => h('th', { scope: 'col' }, t)),
        h('th', { scope: 'col', class: 'on' }, 'Score'), h('th', { scope: 'col' }, 'Stage'), h('th', { scope: 'col' }, 'Next step'))),
      h('tbody', null, rows))));
}

function ovLocalRisk() {
  const b = ovBands();
  const parts = [];
  if (b.high) parts.push(b.high + ' High');
  if (b.medium) parts.push(b.medium + ' Medium');
  if (b.low) parts.push(b.low + ' Low');
  const floors = {};
  AGENTS.forEach((x) => { if (x.a.score != null && x.a.score_partial) unchecked(x.a).forEach((f) => { floors[f] = true; }); });
  const fw = FACTOR_ORDER.filter((f) => floors[f]).map((f) => (FACTOR[f] || f).toLowerCase());
  const kids = [
    h('span', { class: 'big' }, parts.length ? parts.join(', ') : 'No scores'),
    bar([{ n: b.high, cls: 'sev-high' }, { n: b.medium, cls: 'sev-medium' }, { n: b.low, cls: 'sev-low' }], b.high + ' High, ' + b.medium + ' Medium, ' + b.low + ' Low', 300),
    h('span', { class: 'hint' }, (b.high ? '' : '0 High. ') + BAND_RULE + '. Discover’s own score.'),
  ];
  if (b.partial) {
    kids.push(h('span', null, b.partial + ' of the ' + b.scored + (b.partial === 1 ? ' score is a floor' : ' scores are floors') +
      ' (“at least”): ' + (fw.length ? list(fw) + ' could not be checked here.' : 'some factors could not be checked here.')));
  }
  return card('Risk', { body: h('div', { class: 'card-b ov-cb' }, kids) });
}

function ovLocalOwners() {
  const o = ovOwners();
  const kids = [];
  let big;
  if (o.none.length) big = o.none.length + (o.none.length === 1 ? ' has no owner' : ' have no owner');
  else if (o.weak.length) big = o.weak.length + (o.weak.length === 1 ? ' has a suggested owner' : ' have a suggested owner');
  else if (o.strong.length) big = o.strong.length + (o.strong.length === 1 ? ' has an owner' : ' have an owner');
  else big = AGENTS.length ? NOT_CHECKED : 'No agents';
  kids.push(h('span', { class: 'big' }, big));
  const persons = (arr) => {
    const seen = [];
    arr.forEach((a) => { const p = a.owner.person || a.owner.account; if (seen.indexOf(p) < 0) seen.push(p); });
    return seen;
  };
  if (o.weak.length) {
    const via = [];
    o.weak.forEach((a) => { const w = OV_VIA[a.owner.via] || a.owner.via; if (via.indexOf(w) < 0) via.push(w); });
    const txt = list(persons(o.weak).slice(0, 3)) + ', from ' + list(via) + ', which only suggests an owner.';
    kids.push(h('span', null, o.none.length ? o.weak.length + ' have a suggested owner: ' + txt : txt));
  }
  const groups = {};
  o.strong.forEach((a) => {
    const via = a.owner.via === 'device_owner' && noMachine(a) ? 'use' : a.owner.via;
    (groups[via] = groups[via] || []).push(a);
  });
  Object.keys(groups).forEach((via) => {
    const arr = groups[via];
    const who = list(persons(arr).slice(0, 3));
    if (via === 'codeowners') {
      kids.push(h('span', null, (arr.length === 1 ? 'The agent in code names ' : 'The ' + arr.length + ' agents in code name ') + who + ' in CODEOWNERS.'));
    } else {
      kids.push(h('span', null, plural(arr.length, 'agent has', 'agents have') + ' an owner from ' + (OV_VIA[via] || via) + ': ' + who + '.'));
    }
  });
  if (o.unknown.length) kids.push(h('span', null, 'For ' + o.unknown.length + ' more, no source could check the owner.'));
  return card('Owners', { body: h('div', { class: 'card-b ov-cb ov-gap6' }, kids) });
}

function ovLocalSaw() {
  const by = ovStats();
  const ranIds = by.used.concat(by.partial).map((s) => s.id);
  const row = (k, v) => h('div', { class: 'ov-line' }, h('span', null, k), h('span', { class: 'ov-lv' }, v));
  return card('What this run saw', {
    body: h('div', { class: 'card-b ov-cb ov-gap6' },
      row('Machines', ranIds.indexOf('endpoint') >= 0 ? '1, this one' : '0'),
      row('Repositories', String(PAGE.repos || 0)),
      row('Company tools', ovToolsLeftOut() ? '0 read' : '0 connected')),
  });
}

function ovRestCard(title, aside, text, command, hint, badge) {
  const t = badge ? [title, ' ', h('span', { class: 'badge badge-neutral ov-tb' }, badge)] : title;
  return card(t, {
    level: 'h3',
    aside: aside ? h('span', { class: 'hint' }, aside) : null,
    body: h('div', { class: 'card-b ov-cb' }, h('p', { class: 'ov-p' }, text), cmdbox(command), hint ? h('span', { class: 'hint' }, hint) : null),
  });
}

function ovRest() {
  const org = PAGE.org || 'your company';
  const dom = ovDomain();
  const tested = (id) => { const s = SOURCES.find((x) => x.id === id); return !s || s.tested !== 'live' ? TESTED.untested : ''; };
  const repos = ovRepos();
  const provider = (repos.length && OV_HOSTS[repos[0].split('/')[0]]) || 'github';
  // Okta says how it is set up where connect cannot store its credential.
  const variables = !!sourceFacts('okta').setup;
  const idp = ovRestCard('Your identity provider', 'Okta, Microsoft Entra ID or Google Workspace',
    'Adds the AI apps people granted access to, and the person behind each grant as its owner.',
    variables ? 'discover sources' : 'discover connect okta',
    variables ? 'Lists the setup page of each. Each needs a read-only credential from an admin, set in the variables the Sources tab names.'
      : 'Or entra, or google-workspace. Each needs a read-only credential from an admin, kept in this machine’s keychain.',
    tested('okta'));
  const a2a = ovRestCard('A2A agent cards', 'No account needed',
    'Reads the public agent card of each host you list, and records what each agent offers.',
    ovRunWith('TRUSTABL_A2A_CARDS_HOSTS', dom ? 'agents.' + dom : 'HOST'),
    'A2A has no way to list agents, so it reads only the hosts you name, or that other sources saw.',
    tested('a2a-cards'));
  const machines = ovRestCard('Every machine', '',
    'Your MDM can run the endpoint scan on each machine and collect one report from each.',
    'discover endpoint --person-domain ' + (dom || 'DOMAIN'),
    h('span', null, h('span', { class: 'mono' }, '--person-domain'), ' turns each account into a person, so the account dana is dana@' + (dom || 'DOMAIN') + '.'));
  const code = ovRestCard('Code', '',
    (ovCodeRead() ? 'This run read ' + ovReposRead() + '. ' : 'This run read no repository. ') + 'Scan every repository in your organization.',
    ovOrgCmd(provider),
    'Uses your sign-in to the provider, or the token you set. The Analyzer checks each agent it finds.');
  const rest = ovRestCard('Everything else', '',
    'Cloud accounts, Microsoft 365, Slack, Kubernetes, n8n and more.',
    'discover sources',
    'Lists every source, what it adds and what it needs.');
  return h('section', { class: 'ov-rest', 'aria-labelledby': 'ov-rest-h' },
    h('div', { class: 'ov-resth' },
      h('h2', { class: 'ov-h2', id: 'ov-rest-h' }, PAGE.org ? 'See the rest of ' + org : 'See the rest of your company'),
      h('p', { class: 'ov-lead' }, 'This run ' + (ovToolsLeftOut() ? 'read no company tool' : 'found no company tool' + (ovMachineRead() ? ' on this machine' : '')) + '. Each source below adds what it could not see. Access is read-only.')),
    h('div', { class: 'ov-g2' }, idp, a2a),
    h('div', { class: 'ov-g3' }, machines, code, rest));
}

// ovCodeRead is true when this run read a local repository, whatever it found there.
function ovCodeRead() {
  return SOURCES.some((s) => s.id === 'code' && (s.status === 'used' || s.status === 'partial'));
}

// ovMachineRead is true when this run scanned the machine it ran on.
function ovMachineRead() {
  return SOURCES.some((s) => s.id === 'endpoint' && (s.status === 'used' || s.status === 'partial'));
}

function ovLocal() {
  const by = ovStats();
  const total = AGENTS.length + UNLISTED.length;
  const ran = by.used.concat(by.partial).map((s) => s.id);
  const scanned = [];
  if (ran.indexOf('endpoint') >= 0) scanned.push(PAGE.machine || 'this machine');
  if (ran.indexOf('code') >= 0) scanned.push(ovReposRead());
  const parts = [scanned.length ? 'Only ' + list(scanned) + (scanned.length > 1 || PAGE.repos > 1 ? ' were' : ' was') + ' scanned' : 'Nothing was read in this run'];
  if (!ovToolsLeftOut()) parts.push('No company tools are connected yet');
  else if (scanned.length) parts.push('No company tool was read');
  let lead = parts.join('. ') + ', so app grants, cloud agents and other machines are not in this report.';
  if (ovBands().partial) lead += ' A score marked “at least” has factors no source could check.';
  lead += ovMaybe() + ovRepoServers();
  const kids = [
    h('section', { class: 'ov-head2' },
      h('h1', { class: 'ov-h1' }, plural(total, 'agent', 'agents') + ' found' + (ovMachineRead() ? ' on this machine' : '')),
      h('p', { class: 'ov-lead' }, lead)),
    h('section', { class: 'ov-sum ov-sum3', 'aria-label': 'Summary' }, ovLocalRisk(), ovLocalOwners(), ovLocalSaw()),
    ovSince(),
    ovLocalTable(),
    ovRest(),
    h('section', { class: 'alert ov-alert-accent', 'aria-label': 'Share this report' },
      icon('send', 'ic ov-alert-ic'),
      h('div', null, h('p', { class: 't' }, 'Not an admin?'),
        h('p', { class: 'd' }, 'This report is one file' + (ovMachineRead() && !PSEUDONYMIZED ? ', and it names this machine and its account' : '') + '. Share it only inside your company, with whoever runs your identity provider or your machines. They can run Discover with read-only access to see the whole company.'))),
  ];
  return h('div', { class: 'ov' }, kids);
}

SCREENS.overview = () => ({
  title: 'Overview',
  tab: 'overview',
  node: ovLocalOnly() ? ovLocal() : ovMain(),
});

// ---------------------------------------------------------------- sources

// OV_ENTRY is, for the index of each record, the index of the agent it belongs to.
const OV_ENTRY = {};
MEMBERS.forEach((m, i) => (m || []).forEach((j) => { OV_ENTRY[j] = i; }));

// ovRead counts what a source's records hold.
function ovRead(src) {
  const n = { agent: {}, lead: 0, repo: 0, part: 0, control: 0, observed: 0, grant: 0, principal: 0, device: 0 };
  const seen = {};
  OBS.forEach((o, i) => {
    if (o.connector !== src.id) return;
    // An agent or an app counts once, however many records the source wrote of it: the
    // machine scan writes one for each place it saw it in.
    const key = o.kind === 'agent' && OV_ENTRY[i] != null ? 'agent ' + OV_ENTRY[i]
      : o.kind === 'lead' ? 'lead ' + o.source + ' ' + (o.fingerprint || o.name || i) : '';
    if (key && seen[key]) return;
    if (key) seen[key] = true;
    if (o.kind === 'agent') n.agent[o.agent_type] = (n.agent[o.agent_type] || 0) + 1;
    else if (src.id === 'endpoint' && o.kind === 'control' && (o.attributes || {}).mode === 'observe') n.observed++;
    else if (o.kind === 'lead' && /^repo:/.test(o.source || '')) n.repo++;
    else if (n[o.kind] != null) n[o.kind]++;
  });
  const out = [];
  if (n.device) out.push(plural(n.device, 'machine', 'machines'));
  const gate = isGateway(src.id);
  const noun = { 'a2a-cards': ['agent card', 'agent cards'], 'agent-365': ['registry agent', 'registry agents'], n8n: ['workflow with an AI agent', 'workflows with an AI agent'] }[src.id] ||
    (readsTraces(src.id) ? ['agent in the ' + tracesWord(src.id), 'agents in the ' + tracesWord(src.id)] : null);
  Object.keys(n.agent).sort((p, q) => KIND_ORDER.indexOf(p) - KIND_ORDER.indexOf(q)).forEach((k) => {
    const c = n.agent[k];
    if (gate && k === 'workload') out.push(plural(c, 'registered agent', 'registered agents'));
    else if (readsTraces(src.id) && k === 'coding_agent') out.push(plural(c, 'coding agent', 'coding agents') + ' in the ' + tracesWord(src.id));
    else out.push(noun ? plural(c, noun[0], noun[1]) : c + ' ' + kindWord(k, c !== 1).replace(/^(?!MCP)(.)/, (m) => m.toLowerCase()));
  });
  const apps = ovApps(src);
  const maybe = apps.filter((a) => !a.listed), listed = apps.filter((a) => a.listed);
  const which = (some) => (some.length ? ' (' + list(some.map(ovApp)) + ')' : '');
  const leads = apps.length ? maybe.length : n.lead;
  if (leads) {
    out.push(gate ? plural(leads, 'person who holds a key', 'people who hold a key')
      : plural(leads, 'installed app that may be an agent', 'installed apps that may be agents') + which(maybe));
  }
  if (listed.length) out.push(plural(listed.length, 'installed app that another source lists as an agent', 'installed apps that another source lists as agents') + which(listed));
  if (n.repo) out.push(plural(n.repo, 'repository that may hold agents', 'repositories that may hold agents'));
  // How a session of a coding agent ran is no part of its setup.
  if (n.part && !readsTraces(src.id)) out.push(plural(n.part, 'part of an agent setup', 'parts of agent setups'));
  if (n.control) {
    out.push(gate ? plural(n.control, 'agent or key holder with a limit', 'agents and key holders with a limit')
      : src.id === 'endpoint' ? plural(n.control, 'managed control', 'managed controls')
        : 'a policy toolkit in the code of ' + plural(n.control, 'agent', 'agents'));
  }
  if (n.observed) out.push(plural(n.observed, 'managed control not seen to block', 'managed controls not seen to block'));
  if (n.grant) out.push(plural(n.grant, 'app grant', 'app grants'));
  if (n.principal) {
    out.push(src.id === 'contextforge' ? plural(n.principal, 'team that owns some of them', 'teams that own them')
      : gate ? plural(n.principal, 'team or service that holds a key', 'teams and services that hold a key')
        : plural(n.principal, 'person behind them', 'people behind them'));
  }
  return out.length ? capital(list(out)) + '.' : 'Nothing found.';
}

// ovApps are the apps that people sign in to, as this source saw them.
function ovApps(src) {
  return (PAGE.apps || []).filter((a) => (a.source || 'endpoint') === src.id);
}

// ovServers names the MCP servers of each such app. Those of an agent are on its own page.
function ovServers(src) {
  return ovApps(src).filter((a) => a.servers).map((a) => capital(ovApp(a)) + ' has the MCP ' + (a.servers.length === 1 ? 'server ' : 'servers ') + list(a.servers) + '.');
}

// ovCounts says how much of what a source read it could use, for one that counts it.
function ovCounts(facts) {
  const c = facts.counts || [];
  return c.length ? [capital(list(c.map((x) => x.what + ' ' + x.n))) + '.'] : [];
}

function ovHint(src) {
  const f = sourceFacts(src.id);
  if (src.status === 'skipped' || src.status === 'not_connected') {
    if (src.id === 'openai-frontier') return 'Nothing to connect';
    if (ovLeftOut(src.id)) return 'Left out';
    return src.id === 'code' ? 'No local repository' : 'Not set up';
  }
  let origin = f.origin ? (ORIGIN[f.origin] || f.origin) : (src.id === 'endpoint' || src.id === 'code' ? 'Built in' : 'No credential');
  if (f.origin === 'ambient' && readsTraces(src.id)) origin = 'No sign-in';
  let where = f.where || '';
  if (src.id === 'endpoint') where = PAGE.machine || '';
  if (src.id === 'code') {
    const repos = ovRepos(true);
    where = repos.length ? 'repositories: ' + ovRepoText(repos) : '';
  }
  return origin + (where ? ', ' + where : '');
}

function ovSetupText(src) {
  if (src.id === 'openai-frontier') {
    return h('span', null, 'OpenAI Frontier publishes no API that lists its agents, so this source reads nothing. It is listed so that the report names the gap.');
  }
  const left = ovLeftOut(src.id);
  if (left) return h('span', null, capital(left) + '.');
  if (src.id === 'code') {
    return h('span', null, 'No local repository to read. ', h('span', { class: 'cmd' }, ovSetupCmd('code')), ' scans one.');
  }
  const how = sourceFacts(src.id).setup;
  if (how) return h('span', null, 'Not set up. ' + how);
  const c = ovSetupCmd(src.id);
  if (OV_PROVIDERS.indexOf(src.id) >= 0) {
    return h('span', null, 'Not set up. ', h('span', { class: 'cmd' }, c), ' scans every repository in the organization.');
  }
  if (src.id === 'a2a-cards') {
    return h('span', null, 'Not set up. ', h('span', { class: 'cmd' }, c), ' reads the hosts you name.');
  }
  if (src.id === 'opentelemetry') {
    return h('span', null, 'Not set up. ', h('span', { class: 'cmd' }, c), ' reads the traces and log records an OpenTelemetry Collector wrote to files.');
  }
  if (readsTraces(src.id)) {
    return h('span', null, 'Not set up. ', h('span', { class: 'cmd' }, c), ' stores its address, and the sign-in if it has one, in your keychain.');
  }
  if (c) return h('span', null, 'Not set up. ', h('span', { class: 'cmd' }, c), ' stores its read-only credential in your keychain.');
  return h('span', null, 'Not set up. ', h('span', { class: 'cmd' }, 'discover connections ' + src.id), ' says what it needs.');
}

function ovFills(src) {
  const roles = src.roles || [];
  return h('div', { class: 'fills' }, OV_ROLES.filter((r) => roles.indexOf(r[0]) >= 0).map((r) => h('span', { class: 'badge badge-neutral' }, r[1])));
}

function ovSourceRow(src) {
  const f = sourceFacts(src.id);
  const idle = src.status === 'skipped' || src.status === 'not_connected';
  const st = STATUS[src.status] || { label: capital(src.status), badge: 'badge-neutral' };
  // Agents counts its records the way the overview does: the agents that
  // name this source, and its records with low confidence and no id.
  const agents = AGENTS.filter((x) => (x.a.sources || []).indexOf(src.id) >= 0).length +
    UNLISTED.filter((o) => o.connector === src.id).length;
  let read;
  if (idle) {
    read = h('td', { class: 'c2' }, h('div', null, ovSetupText(src)));
  } else {
    const gaps = ovGapLines(src);
    const lines = [ovRead(src)].concat(ovServers(src), ovCounts(f), gaps);
    if (src.status === 'failed') lines.push(src.problem ? 'Failed: ' + src.problem : 'Failed.');
    else if (src.status === 'partial' && !gaps.length && src.problem) lines.push(src.problem);
    read = h('td', { class: 'c2' }, h('div', null, lines.join(' ')));
  }
  const cells = [
    h('td', null, h('div', { class: 'ov-sname' }, sourceName(src.id)), h('div', { class: 'hint' }, ovHint(src))),
    h('td', null, h('span', { class: ['badge', st.badge] }, st.label)),
    read,
    h('td', null, ovFills(src)),
    h('td', null, h('span', { class: ['badge', src.tested === 'live' ? 'badge-success' : 'badge-neutral'] }, TESTED[src.tested] || capital(src.tested || NOT_CHECKED))),
  ];
  if (idle) cells.push(h('td', { class: 'ov-nr c3', colspan: 2 }, 'Not run'));
  else {
    cells.push(h('td', { class: 'num' }, String(agents)));
    cells.push(h('td', { class: 'num c2' }, f.ms != null ? took(f.ms) : ''));
  }
  return h('tr', null, cells);
}

// ovSetupRows are the setups for coding agents in the repositories: those of the report, and
// those of a repository that the Analyzer did not read, which only the scan saw. seen is what
// the scan saw of each.
function ovSetupRows() {
  const key = (st) => st.repo + ' ' + st.client;
  const seen = new Map((PAGE.setups || []).map((st) => [key(st), st]));
  const rows = (REPORT.setups || []).map((st) => ({ st: st, seen: seen.get(key(st)), read: true }));
  rows.forEach((r) => seen.delete(key(r.st)));
  seen.forEach((st) => rows.push({ st: st, seen: st, read: false }));
  return rows.sort((p, q) => (p.st.repo < q.st.repo ? -1 : p.st.repo > q.st.repo ? 1 : 0));
}

// ovSetupParts says what a setup holds: how many of each kind of part, and the MCP servers
// by name. The Analyzer passes over a file it cannot read, so the scan can have seen more.
function ovSetupParts(st, seen) {
  const names = { skill: ['skill', 'skills'], subagent: ['subagent', 'subagents'], plugin: ['plugin', 'plugins'], hook: ['hook', 'hooks'], settings: ['settings file', 'settings files'] };
  const parts = st.parts || [];
  const files = (seen && seen.files) || {};
  const bits = Object.keys(names).map((k) => {
    const n = Math.max(files[k] || 0, parts.filter((p) => p.type === k).length);
    return n ? plural(n, names[k][0], names[k][1]) : '';
  }).filter(Boolean);
  if (!seen) return bits.length ? capital(list(bits)) + '.' : 'No parts read.';
  const servers = seen.servers || [];
  if (servers.length) bits.push(plural(servers.length, 'MCP server', 'MCP servers') + ' (' + list(servers) + ')');
  const unread = 'Not all of its MCP servers are known: a settings file was not read in full, or a name cannot be shown.';
  if (!bits.length) return seen.unread ? unread : 'No MCP servers.';
  return capital(list(bits)) + '.' + (seen.unread ? ' ' + unread : '');
}

function ovFindings(st) {
  const f = st.findings || {};
  const bits = ['critical', 'high', 'medium', 'low'].filter((k) => f[k]).map((k) => f[k] + ' ' + k);
  if (bits.length) return h('span', null, bits.join(', '));
  const code = SOURCES.find((s) => s.id === 'code');
  const broken = code && (code.gaps || []).some((g) => /^analyzer_(not_installed|skipped|too_old|version_unknown|failed|timeout|rules_not_cached|wrong_binary|bad_output)$/.test(g));
  return broken ? ovDim(NOT_CHECKED) : h('span', { class: 'c2' }, 'None');
}

function ovSetups() {
  const rows = ovSetupRows().map((r) => h('tr', null,
    h('td', null, h('span', { class: 'ov-sname' }, ovShort(r.st.repo))),
    h('td', null, displayName(r.st.client)),
    h('td', { class: 'c2' }, ovSetupParts(r.st, r.seen)),
    h('td', null, r.read ? ovFindings(r.st) : ovDim(NOT_CHECKED))));
  let t = '';
  if (PAGE.setups_no_name) {
    t = plural(PAGE.setups_no_name, 'repository sets', 'repositories set') + ' up a coding agent and ' + (PAGE.setups_no_name === 1 ? 'is' : 'are') +
      ' not listed, because the run does not know ' + (PAGE.setups_no_name === 1 ? 'its name' : 'their names') + '. A repository takes its name from its origin remote.';
  } else if (!rows.length) {
    t = 'No repository was read in this run.';
    if (ovProviderRead()) t = 'None found in the repositories this run read.';
    else if (ovCodeRead()) t = 'None found. This run read ' + ovReposRead() + '.';
  }
  if (t) rows.push(h('tr', null, h('td', { colspan: 4, class: 'c3' }, t)));
  return h('section', { class: 'card', 'aria-labelledby': 'ov-setups-h' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title', id: 'ov-setups-h' }, 'Coding-agent setups in repositories'),
      h('span', { class: 'hint' }, 'A setup applies to everyone who opens the repository with that coding agent')),
    h('div', { class: 'ov-scroll' }, h('table', { class: 'tbl ov-tbl ov-tbl4' },
      h('thead', null, h('tr', null, h('th', { scope: 'col' }, 'Repository'), h('th', { scope: 'col' }, 'Coding agent'),
        h('th', { scope: 'col' }, 'What it sets up'), h('th', { scope: 'col' }, 'Analyzer findings'))),
      h('tbody', null, rows))));
}

function ovUntested() {
  const ranked = SOURCES.filter((s) => s.status === 'used' || s.status === 'partial' || s.status === 'failed');
  const un = SOURCES.filter((s) => s.tested !== 'live');
  if (!un.length) return null;
  const pick = (ranked.find((s) => s.tested !== 'live') || un[0]).id;
  const all = un.length === SOURCES.length;
  return h('section', { class: 'alert ov-alert-warn', 'aria-label': 'Untested sources' },
    icon('warning', 'ic ov-alert-ic'),
    h('div', null, h('p', { class: 't' }, 'Untested, use at your own risk'),
      h('p', { class: 'd' }, (all ? 'Every source in this release is ' : plural(un.length, 'source is ', 'sources are ')) + TESTED.untested +
        ': none has run against a real account yet, so its results may be incomplete. Tell us how one went: ',
        h('span', { class: 'cmd' }, 'discover feedback ' + ovSafe(pick, 'SOURCE')),
        ' writes a redacted log for you to read first, and prints a link to a prefilled issue. Nothing is sent for you.')));
}

SCREENS.sources = () => {
  const by = ovStats();
  const order = (s) => (s.status === 'used' || s.status === 'partial' || s.status === 'failed' ? 0 : 1);
  const sorted = SOURCES.slice().sort((p, q) => (order(p) - order(q)) || ovByName(p, q));
  const stat = (k, v, dim) => h('div', { class: 'card ov-stat' }, h('span', { class: 'stat-k' }, k), h('span', { class: ['stat-v', dim ? 'c3' : null] }, v));
  const totals = [stat('Used', String(by.used.length)), stat('Partly read', String(by.partial.length))];
  if (by.failed.length) totals.push(stat('Failed', String(by.failed.length)));
  totals.push(stat('Skipped', String(by.idle.length)));
  totals.push(PAGE.ms != null ? stat('Run time', took(PAGE.ms)) : stat('Run time', 'Not recorded', true));
  const th = (t, cls) => h('th', { scope: 'col', class: cls }, t);
  const node = h('div', { class: 'ov ov-src' },
    h('section', { class: 'ov-head2' },
      h('h1', { class: 'ov-h1' }, 'Sources'),
      h('p', { class: 'ov-lead' }, 'Where this run looked, and how it got in. Discover makes only read calls to each source, and writes no credential into this report.')),
    h('section', { class: 'ov-totals', 'aria-label': 'Totals' }, totals),
    h('section', { class: 'tbl-wrap', 'aria-label': 'Sources' }, h('div', { class: 'ov-scroll' }, h('table', { class: 'tbl ov-tbl ov-st' },
      h('thead', null, h('tr', null, th('Source', 'ov-w1'), th('Status', 'ov-w2'), th('What it read'), th('Fills', 'ov-w3'), th('Tested', 'ov-w4'),
        th('Agents', 'num ov-w5'), th('Time', 'num ov-w6'))),
      h('tbody', null, sorted.map(ovSourceRow))))),
    ovSetups(),
    ovUntested());
  return { title: 'Sources', tab: 'sources', node: node };
};
