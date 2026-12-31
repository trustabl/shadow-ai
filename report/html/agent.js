// agent.js: the detail view of one agent (#agent/<id>). One screen serves every
// agent: a section shows when the agent has data for it. Every name here starts
// with "ad" so it cannot meet a name in another file of the page script.

const AD_MINUS = '\u2212';

const AD_SDK = {
  openai_agents: 'OpenAI Agents SDK',
  claude_agent_sdk: 'Claude Agent SDK',
  google_adk: 'Google ADK',
  mcp: 'MCP',
  langgraph: 'LangGraph',
  crewai: 'CrewAI',
  autogen: 'AutoGen',
};
const AD_LANG = { python: 'Python', typescript: 'TypeScript', javascript: 'JavaScript', go: 'Go', java: 'Java', csharp: 'C#', ruby: 'Ruby' };
// The editors an extension was found in: by the machine scan, or by osquery through Fleet.
const AD_IDE = {
  vscode: 'VS Code', vscode_insiders: 'VS Code Insiders', vscodium: 'VSCodium', vscodium_insiders: 'VSCodium Insiders',
  code_server: 'code-server', cursor: 'Cursor', windsurf: 'Windsurf', trae: 'TRAE', antigravity: 'Antigravity',
  kiro: 'Kiro', qoder: 'Qoder', positron: 'Positron', jetbrains: 'JetBrains',
};

// The browsers and JetBrains editors whose name is not just the words of their
// id: chrome_beta reads Chrome Beta, and GoLand reads GoLand.
const AD_BROWSER = { chrome_for_testing: 'Chrome for Testing', opera_gx: 'Opera GX', browser_os: 'BrowserOS', browser_os_neo: 'BrowserOS neo' };
const AD_EDITOR = {
  IntelliJIdea: 'IntelliJ IDEA', IdeaIC: 'IntelliJ IDEA Community', PyCharmCE: 'PyCharm Community',
  AndroidStudio: 'Android Studio', AndroidStudioPreview: 'Android Studio Preview',
};

// How an owner is known (owner.via), in words.
const AD_VIA = {
  codeowners: 'CODEOWNERS',
  device_owner: 'the person\u2019s own machine',
  home_account: 'the home folder',
  registry: 'the agent registry',
  oauth_consent: 'the person\u2019s own consent',
  delegated_grant: 'the person\u2019s own grant',
  key_creator: 'its API key',
};

const AD_FLAGS = {
  approvals_off: 'Approvals off',
  shell_any: 'Any shell command',
  sandbox_off: 'Sandbox off',
  auto_approve: 'Auto approve',
};
const AD_FLAG_SENTENCE = {
  approvals_off: 'turn approvals off',
  shell_any: 'allow any shell command',
  sandbox_off: 'turn the sandbox off',
  auto_approve: 'approve its actions on their own',
};
const AD_MODE = { bypasspermissions: 'bypassPermissions', acceptedits: 'acceptEdits', plan: 'plan', default: 'default', dontask: 'dontAsk', 'auto-edit': 'auto_edit' };

// The controls that a coding agent's own managed settings are.
const AD_MANAGED = ['hooks', 'vendor-policy'];

const AD_LEVELS = [
  { n: 1, label: 'Found' },
  { n: 2, label: 'Runtime known' },
  { n: 3, label: 'Source and framework' },
];

// What a permission reaches: [pattern, what each person's copy is, what every copy is].
const AD_REACH = [
  [/mail/i, 'mail', 'every mailbox', 'Mail'],
  [/calendar/i, 'calendar', 'every calendar', 'Calendars'],
  [/drive|files|sites|sharepoint/i, 'files', 'every file it can see', 'Files'],
  [/channel|chat|history|message/i, 'channel messages', 'every channel', 'Chat messages'],
  [/ticket/i, 'tickets', 'every ticket', 'Tickets'],
  [/mcp/i, 'MCP tools', 'every MCP tool', 'MCP tools'],
  [/user|profile|openid|email/i, 'profile', 'every profile', 'Profiles'],
];

// What a GitHub permission covers. The names are GitHub's own, for a workflow's
// token (pull-requests) and for an app (pull_requests).
const AD_GITHUB = {
  actions: 'workflow runs', administration: 'the settings of its repositories', checks: 'check results', contents: 'code, files and releases',
  deployments: 'deployments', discussions: 'discussions', issues: 'issues', members: 'members and teams', metadata: 'the names and basic facts of its repositories',
  'organization-administration': 'the settings of the organization', packages: 'packages', pages: 'GitHub Pages sites', 'pull-requests': 'pull requests',
  secrets: 'the secrets workflows use', 'security-events': 'code scanning alerts', statuses: 'commit statuses', workflows: 'workflow files',
};

// The kinds of risk a source of this release gives: the word for one, for
// several, and the source.
const AD_SIGNAL = {
  finding: ['finding', 'findings', 'the Analyzer'],
  credential_leaked: ['leaked AI key', 'leaked AI keys', 'GitHub secret scanning'],
};

function adSignal(x) {
  return AD_SIGNAL[x.signal] || [x.signal, x.signal + 's', 'its source'];
}

// adSdkWord names what an agent in code is built with. An action of a workflow
// is named as its file names it, owner/repo.
function adSdkWord(sdk) {
  if (sdk && sdk.indexOf('/') > 0) return sdk;
  return AD_SDK[sdk] || (sdk ? capital(sdk.replace(/_/g, ' ')) : '');
}

function adBrowser(id) {
  return own(AD_BROWSER, id) || String(id || 'browser').split('_').map(capital).join(' ');
}

// adEditor names the JetBrains editor a plugin is in, which its path holds:
// ~/.local/share/JetBrains/PyCharmCE2026.1/junie.
function adEditor(path) {
  const hit = /\/(?:JetBrains|Google)\/([A-Za-z]+)(\d+(?:\.\d+)+)\//.exec(path || '');
  return hit ? (own(AD_EDITOR, hit[1]) || hit[1]) + ' ' + hit[2] : '';
}

// adHost is what holds an agent that is only an extension or a plugin: the
// browser, the editor or both. It is blank for any other agent.
function adHost(m) {
  const hosts = m.obs.filter((o) => o.kind === 'agent').map((o) => {
    const e = o.evidence || {};
    return ofExtension(e) ? 'browser' : adEditor(e.path) ? 'editor' : '';
  });
  return hosts.includes('') ? '' : list(hosts.filter((v, i) => hosts.indexOf(v) === i));
}

// adVia says how an agent's owner is known. When Chrome gave the name, it is
// the person signed in to the profile the extension is in. When no machine is
// named, it is the person who was seen using the agent. A coding agent's own log
// records name the person who runs it on a machine.
function adVia(m) {
  const o = m.a.owner;
  const chrome = (o.via === 'home_account' || o.via === 'registry') && o.person &&
    m.obs.some((x) => x.connector === 'chrome-enterprise' && x.person === o.person);
  if (chrome) return 'its Chrome profile';
  if (o.via === 'device_owner' && noMachine(m.a)) return 'the person\u2019s own use of it';
  if (o.via === 'home_account' && o.person && m.obs.some((x) => adIsTelemetry(x) && x.person === o.person)) return 'its log records';
  return AD_VIA[o.via] || (o.via ? o.via.replace(/_/g, ' ') : 'a source');
}

// adChrome words what Chrome says of an extension: how it was installed, what
// the policy says, and that it is off.
function adChrome(status) {
  return String(status).replace(/-(policy-says|turned-off)/g, ', $1').replace(/-/g, ' ');
}

// The ways 1Password saw a person use an app.
const AD_WAYS = { browser: 'in a browser', cli: 'on the command line', 'desktop-app': 'as a desktop app', 'ide-extension': 'in an editor' };

// adUse says how 1Password saw an agent used. It is blank for an agent 1Password
// does not list.
function adUse(m) {
  const obs = m.obs.filter((o) => o.kind === 'agent' && (o.evidence || {}).platform === 'onepassword');
  if (!obs.length) return '';
  const ways = Object.keys(AD_WAYS).filter((w) => obs.some((o) => (o.evidence.channels || []).includes(w)));
  return sourceName('onepassword') + ' saw it ' + (ways.length ? 'used ' + list(ways.map((w) => AD_WAYS[w])) : 'in use') + '.';
}

// adAgentBuilder says whether an agent that Copilot Studio's inventory lists was made in
// Agent Builder, which is a product of its own.
function adAgentBuilder(m) {
  const records = m.obs.filter((o) => o.connector === 'copilot-studio');
  return records.length > 0 && records.every((o) => (o.evidence || {}).built_with === 'microsoft-365-copilot-agent-builder');
}

// adGovernedIn names the platforms where an admin can limit or block an agent, or ''. For
// an agent identity that the Agent 365 registry gives no status, it names Entra, where an
// admin can control every agent identity. An agent made in Agent Builder is blocked in the
// Microsoft 365 admin center, not in Copilot Studio.
function adGovernedIn(m) {
  const records = m.obs.filter((o) => o.connector === 'agent-365').map((o) => o.evidence || {});
  const identityOnly = records.length > 0 && records.every((e) => e.platform === 'entra-agent-id' && !e.status);
  return list((m.a.sources || []).filter((id) => PLATFORMS.indexOf(id) >= 0)
    .map((id) => (id === 'agent-365' && identityOnly ? 'Microsoft Entra'
      : id === 'copilot-studio' && adAgentBuilder(m) ? 'the Microsoft 365 admin center' : sourceName(id))));
}

function adMono(t) {
  return { m: t };
}

// adFrags joins strings and {m: text} pieces with ", " into one element's children.
function adFrags(items, sep) {
  const out = [];
  items.filter((x) => x != null && x !== '').forEach((x, i) => {
    if (i) out.push(sep || ', ');
    out.push(typeof x === 'string' || Array.isArray(x) || (x && x.nodeType) ? x : h('span', { class: 'mono' }, x.m));
  });
  return out;
}

function adSignature(a) {
  const f = (a.fingerprints || []).find((x) => x.indexOf('process:') === 0);
  return f ? f.slice(8) : '';
}

// adOnMachine is true for a coding agent or an assistant the machine scan found. The
// scan knows a settings file with MCP servers for some of them, and for hardly any
// every place. So with none found the page says that some can be missing, and never
// that the scan looked for them.
function adOnMachine(a) {
  return (a.agent_type === 'coding_agent' || a.agent_type === 'personal_agent') && (a.sources || []).indexOf('endpoint') >= 0;
}

function adRepo(source) {
  if (!source || source.indexOf('repo:') !== 0) return '';
  const p = source.slice(5).split('/');
  if (p.length > 2 && p[0].indexOf('.') >= 0) p.shift();
  return p.join('/');
}

function adFoundObs(obs) {
  return obs.filter((o) => o.kind === 'agent' || o.kind === 'grant');
}

function adFirstEvidence(obs, key) {
  for (let i = 0; i < obs.length; i++) {
    const v = (obs[i].evidence || {})[key];
    if (v != null && v !== '') return v;
  }
  return '';
}

function adSrc(ids) {
  return list((ids || []).map((i) => (sourceName(i) === 'This machine' ? 'this machine' : sourceName(i))));
}

function adPts(p) {
  if (p > 0) return '+' + p;
  if (p < 0) return AD_MINUS + (-p);
  return '0';
}

function adSourceTested(id) {
  const s = SOURCES.find((x) => x.id === id);
  return !!s && s.tested === 'untested';
}

// ------------------------------------------------------------ the model

function adPartsOf(a, obs) {
  const sig = adSignature(a);
  const devs = (a.devices || []).concat(otherNames(a)).map((d) => 'device:' + d);
  const seen = new Set();
  const list = [];
  const take = (o) => {
    if (o.kind !== 'part' || seen.has(o)) return;
    seen.add(o);
    const at = o.attributes || {};
    list.push({
      type: at.part_type, client: at.client, name: at.name, scope: at.scope, plugin: at.plugin, tools: at.tools, flags: at.flags,
      marketplace: at.marketplace, marketplace_source: at.marketplace_source, version: at.version,
      enabled: at.enabled, event: at.event, matcher: at.matcher, program: at.program, handler: at.handler, control: at.control,
      managed_source: at.managed_source, rules: at.rules, default_mode: at.default_mode,
      path: (o.evidence || {}).path, source: o.source, connector: o.connector, at: o.observed_at,
    });
  };
  obs.forEach(take);
  // Two machines can have the same name, so a source that did not find this agent
  // gives it no part. What log records say of a session is with its own agent already.
  if (sig) {
    OBS.forEach((o) => {
      if (o.kind === 'part' && !adIsTelemetry(o) && (o.attributes || {}).client === sig && devs.indexOf(o.source) >= 0 && (a.sources || []).indexOf(o.connector) >= 0) take(o);
    });
  }
  (a.parts || []).forEach((p) => {
    const hit = list.find((x) => x.type === p.type && x.name === p.name && x.scope === p.scope);
    if (hit) {
      if (!hit.flags && p.flags) hit.flags = p.flags;
      if (!hit.tools && p.tools) hit.tools = p.tools;
      if (!hit.plugin && p.plugin) hit.plugin = p.plugin;
    } else {
      list.push({ type: p.type, name: p.name, scope: p.scope, plugin: p.plugin, tools: p.tools, flags: p.flags });
    }
  });
  return list;
}

// adControls are the records of what holds an agent. A control on a machine is a
// record of the machine, and names the agent it holds.
function adControls(a, obs) {
  const devs = (a.devices || []).concat(otherNames(a)).map((d) => 'device:' + d);
  return OBS.filter((o) => o.kind === 'control' && (obs.indexOf(o) >= 0
    || (devs.indexOf(o.source) >= 0 && (a.keys || []).indexOf((o.attributes || {}).target) >= 0)));
}

// adManaged says which managed parts of an agent can hold it. A managed skill or
// instruction file cannot.
function adManaged(m) {
  const kinds = m.parts.filter((p) => p.scope === 'managed' && (p.type === 'hook' || p.type === 'settings'))
    .map((p) => (p.type === 'hook' ? 'a managed hook' : 'managed settings'));
  return kinds.filter((w, i) => kinds.indexOf(w) === i);
}

// adIsSession is true for settings that no file holds: a session ran with them, as
// a coding agent's log records say.
function adIsSession(p) {
  return p.type === 'settings' && p.name === 'sessions';
}

const AD_RAN = { approvals_off: 'approvals off', sandbox_off: 'its sandbox off' };

// adRan says what was off in a session of a coding agent and when it was last seen,
// or ''. A person can turn it off for one session, without any setting.
function adRan(m) {
  const last = {};
  m.sessions.forEach((p) => (p.flags || []).forEach((f) => {
    if (!last[f] || (p.at || '') > last[f]) last[f] = p.at || '';
  }));
  const words = Object.keys(AD_RAN).filter((f) => f in last)
    .map((f) => AD_RAN[f] + (last[f] ? ' (last seen ' + day(last[f]) + ')' : ''));
  return words.length ? 'It ran with ' + list(words) : '';
}

// adPartsGaps names the parts a source says it did not read for this agent. The
// scan of its machine reads what the other sources cannot list.
function adPartsGaps(a) {
  const sig = adSignature(a);
  const scanned = (a.sources || []).includes('endpoint') && a.parts_read !== false;
  const out = [];
  (a.sources || []).forEach((id) => {
    const src = SOURCES.find((x) => x.id === id);
    ((src && src.gaps) || []).forEach((g) => {
      if (g === 'agent-parts' && scanned) return;
      if (g === 'agent-parts') out.push({ source: id, what: 'its parts' });
      else if (sig && g.indexOf('parts.' + sig) === 0) {
        const rest = g.slice(6 + sig.length).replace(/^-/, '');
        out.push({ source: id, what: rest ? 'its ' + rest.replace(/-/g, ' ') : 'its parts' });
      }
    });
  });
  return out;
}

// adUnread says who did not read what, each name once.
function adUnread(gaps) {
  const once = (words) => list(words.filter((w, i, arr) => arr.indexOf(w) === i));
  return once(gaps.map((g) => sourceName(g.source))) + ' did not read ' + once(gaps.map((g) => g.what));
}

// adScope turns a permission into words. github is true for a permission of
// GitHub's own: its names look like those of other platforms and mean other things.
function adScope(value, github) {
  if (github) {
    const cut = value.lastIndexOf(':');
    const name = (cut < 0 ? value : value.slice(0, cut)).replace(/_/g, '-');
    const covers = value === 'write-all' ? 'everything in the repository'
      : name === 'id-token' ? '' : AD_GITHUB[name] || name.replace(/-/g, ' ');
    return { value: value, name: value, app: false, access: name === 'id-token' ? 'sign-in' : /:read$/.test(value) ? 'read' : 'write', topic: null, covers: covers };
  }
  const app = value.indexOf('application:') === 0;
  const raw = app ? value.slice(12) : value;
  const name = raw.indexOf('/') >= 0 && /^[0-9a-f-]{20,}\//i.test(raw) ? raw.slice(raw.indexOf('/') + 1) : raw;
  const lower = name.toLowerCase();
  let access = 'unknown';
  if (/write|send|manage|create|delete|modify|full|admin/.test(lower)) access = 'write';
  else if (/read|history|openid|email|profile/.test(lower)) access = 'read';
  const topic = AD_REACH.find((r) => r[0].test(lower));
  return { value: value, name: raw, app: app, access: access, topic: topic || null };
}

function adScopeWhat(sc) {
  const verb = sc.access === 'write' ? 'Change' : sc.access === 'read' ? 'Read' : 'Use';
  if (sc.covers) return verb + ' ' + sc.covers;
  if (sc.covers === '') return 'Sign in to other services as this workflow';
  if (!sc.topic) return sc.access === 'unknown' ? 'Not described by this report' : verb + ' what it covers';
  if (sc.app) return verb + ' ' + sc.topic[2] + ', with no one signed in';
  return verb + ' the ' + sc.topic[1] + ' of each person who uses it';
}

function adScopeAccess(sc) {
  if (sc.access === 'unknown') return { text: 'Not classified', badge: 'badge-neutral' };
  if (sc.access === 'sign-in') return { text: 'Sign-in', badge: 'badge-neutral' };
  const base = sc.access === 'write' ? 'Write' : 'Read';
  if (sc.app && sc.topic) return { text: base + ', ' + sc.topic[2], badge: sc.access === 'write' ? 'badge-warning' : 'badge-medium' };
  return { text: base, badge: sc.access === 'write' ? 'badge-warning' : 'badge-neutral' };
}

function adModel(x) {
  const a = x.a;
  const obs = x.obs;
  const m = { a: a, obs: obs, x: x };
  m.devices = a.devices || [];
  m.sig = adSignature(a);
  const parts = adPartsOf(a, obs);
  m.parts = parts.filter((p) => !adIsSession(p));
  m.sessions = parts.filter(adIsSession);
  m.partsGaps = adPartsGaps(a);
  m.controls = adControls(a, obs);
  m.managed = adManaged(m);
  m.touches = a.touches || [];
  m.tools = m.touches.filter((t) => t.kind === 'tool').map((t) => t.value);
  m.mcps = m.touches.filter((t) => t.kind === 'mcp_server').map((t) => t.value);
  m.clouds = m.touches.filter((t) => t.kind === 'cloud_resource').map((t) => t.value);
  m.hosts = m.touches.filter((t) => t.kind === 'host').map((t) => t.value);
  m.creds = m.touches.filter((t) => t.kind === 'credential').map((t) => t.value);
  m.workflow = (obs.find((o) => (o.evidence || {}).platform === 'github-actions') || {}).evidence || null;
  // The installation of an app on a GitHub organization.
  m.install = (obs.find((o) => (o.evidence || {}).platform === 'github') || {}).evidence || null;
  const github = !!m.workflow || !!m.install;
  m.scopes = m.touches.filter((t) => t.kind === 'oauth_scope').map((t) => adScope(t.value, github));
  // The grant rows: every permission of every grant observation.
  m.grantRows = [];
  const seen = new Set();
  obs.filter((o) => o.kind === 'grant').forEach((o) => {
    const at = o.attributes || {};
    (at.scopes || (o.evidence || {}).scopes || []).forEach((v) => {
      const k = o.connector + '|' + v;
      if (seen.has(k)) return;
      seen.add(k);
      m.grantRows.push({ sc: adScope(v, o.connector === 'github'), connector: o.connector, admin: !!at.admin_consent, person: at.person, granted: at.granted_at });
    });
  });
  m.admin = m.grantRows.some((g) => g.admin);
  m.appPerms = m.scopes.filter((s) => s.app);
  m.repo = adRepo((obs.find((o) => o.source && o.source.indexOf('repo:') === 0) || {}).source);
  m.sdk = adFirstEvidence(obs, 'sdk');
  m.language = adFirstEvidence(obs, 'language');
  m.path = adFirstEvidence(obs, 'path');
  m.line = adFirstEvidence(obs, 'start_line');
  return m;
}

// ------------------------------------------------------------ small parts

function adBadge(text, kind, extra) {
  return h('span', { class: ['badge', kind || 'badge-neutral', extra] }, text);
}

function adTable(cols, rows) {
  return h('table', { class: 'tbl ad-tbl' },
    h('thead', null, h('tr', null, cols.map((c) => h('th', { scope: 'col', class: c.cls }, c.label)))),
    h('tbody', null, rows.map((r) => h('tr', null, r.map((cell, i) => h('td', { class: cols[i].tdcls }, cell))))));
}

function adNote(text) {
  return h('div', { class: 'card-b ad-note' }, text);
}

function adPara(children) {
  return h('p', { class: 'ad-p' }, children);
}

function adSection(title, hint, body, level) {
  return card(title, { level: level || 'h2', aside: hint ? h('span', { class: 'hint' }, hint) : null, body: body });
}

// ------------------------------------------------------------ the head

function adDescription(m) {
  const a = m.a;
  const names = list((a.sources || []).map(sourceName));
  const bits = [];
  if (m.workflow) {
    return h('p', { class: 'ad-desc' }, h('span', { class: 'mono' }, m.sdk), ', started by a GitHub workflow',
      m.repo ? [' in ', h('span', { class: 'mono' }, m.repo)] : '', '.');
  }
  if (a.agent_type === 'code_agent') {
    const lead = [adSdkWord(m.sdk), m.language ? 'in ' + (AD_LANG[m.language] || m.language) : ''].filter(Boolean).join(', ');
    const kids = [lead || 'Found'];
    if (m.repo) kids.push(', in ', h('span', { class: 'mono' }, m.repo));
    else if (!lead) kids.push(' by ' + names);
    kids.push('.');
    return h('p', { class: 'ad-desc' }, kids);
  }
  if (m.install) {
    const on = m.install.connectors || [];
    return h('p', { class: 'ad-desc' }, 'A GitHub app installed on the organization ', h('span', { class: 'mono' }, m.install.environment),
      on[0] === 'repos:all' ? ', for all of its repos.' : on[0] === 'repos:selected' ? ', for some of its repos.' : '.', m.install.status === 'suspended' ? ' It is suspended, so it can do nothing for now.' : '');
  }
  if (noMachine(a) && adUse(m)) return h('p', { class: 'ad-desc' }, adUse(m));
  if (a.agent_type === 'personal_agent' && !installed(a)) {
    bits.push('Known from its grants in ' + names + '.');
    if (m.admin) bits.push('An admin consented to it for everyone.');
    if (m.appPerms.length) bits.push('It holds an app permission (' + list(m.appPerms.map((s) => s.name)) + ').');
    return h('p', { class: 'ad-desc' }, bits.join(' '));
  }
  if (a.agent_type === 'coding_agent' || installed(a)) {
    const sig = [];
    const proc = adFirstEvidence(m.obs, 'process');
    const pv = (m.obs.find((o) => (o.evidence || {}).process) || { evidence: {} }).evidence.version;
    if (proc) sig.push('the ' + proc + ' command' + (pv ? ' ' + pv : ''));
    m.obs.forEach((o) => {
      const e = o.evidence || {};
      if (e.kind === 'ide_extension') sig.push('the ' + (AD_IDE[e.ide] || e.ide) + ' extension');
      if (e.kind === 'browser_extension') sig.push('the ' + adBrowser(e.browser) + ' extension');
      if (ofExtension(e) && inProfile(a)) sig.push('the Chrome extension');
      if (e.kind === 'installed_app') sig.push(adEditor(e.path) ? 'the ' + adEditor(e.path) + ' plugin' : 'the ' + e.app + ' app');
      if (e.kind === 'python_package') sig.push('the ' + e.package + ' package');
    });
    if (!sig.length && m.obs.some((o) => (o.evidence || {}).kind === 'file')) sig.push('its settings files');
    const where = m.devices.length ? ', on ' + list(m.devices) : inProfile(a) ? ', in a managed profile' : '';
    // Two sources that saw the same install say it once.
    const once = sig.filter((v, i) => sig.indexOf(v) === i);
    const by = 'Found by ' + names + (m.obs.length && m.obs.every(adIsTrace) ? ', in its own ' + adTelemetry(m.obs) : '');
    return h('p', { class: 'ad-desc' }, (once.length ? capital(list(once)) : by) + where + '.');
  }
  const gate = gatewayRecord(m.obs);
  if (gate && (a.agent_type === 'workload' || a.agent_type === 'mcp_server')) {
    return h('p', { class: 'ad-desc' }, a.agent_type === 'workload' ? 'An agent registered in ' + gate.name : 'An MCP server that ' + gate.name + ' serves',
      ' at ', h('span', { class: 'mono' }, gate.at), '.',
      gate.team ? [' The team ', h('span', { class: 'mono' }, gate.team), ' owns it.'] : '', gate.off ? ' It is turned off there.' : '');
  }
  if (a.agent_type === 'workload') {
    const where = adFrags([adFirstEvidence(m.obs, 'environment') ? adMono(adFirstEvidence(m.obs, 'environment')) : '',
      adFirstEvidence(m.obs, 'cluster') ? 'cluster ' + adFirstEvidence(m.obs, 'cluster') : '',
      adFirstEvidence(m.obs, 'workload') ? adMono(adFirstEvidence(m.obs, 'workload')) : '']);
    const what = m.obs.every(adIsTrace) ? 'An agent' : 'A cloud workload';
    return h('p', { class: 'ad-desc' }, what + ' found through ' + names, where.length ? [', in '].concat(where) : '', '.');
  }
  if (a.agent_type === 'builder_agent') {
    const env = adFirstEvidence(m.obs, 'environment');
    // Agent 365 lists agents wherever they were built. Any other platform is where its agents were built.
    const on = list((a.sources || []).filter((id) => id !== 'agent-365' && m.obs.some((o) => o.connector === id && o.layer === 3))
      .map((id) => (id === 'copilot-studio' && adAgentBuilder(m) ? 'Microsoft 365 Copilot Agent Builder' : sourceName(id))));
    return h('p', { class: 'ad-desc' }, on ? 'Built on ' + on : 'Listed in ' + adGovernedIn(m), env ? [', in environment ', h('span', { class: 'mono' }, env)] : '', '.');
  }
  if (a.agent_type === 'mcp_server') {
    return h('p', { class: 'ad-desc' }, 'An MCP server found through ' + names + (m.devices.length ? ', on ' + list(m.devices) : '') + '.');
  }
  return h('p', { class: 'ad-desc' }, 'Found through ' + names + '.');
}

function adHead(m) {
  const a = m.a;
  const act = actionOf(a);
  const score = a.score == null
    ? h('span', { class: 'c3' }, 'No score')
    : h('span', { class: 'ad-score' },
      a.score_partial ? h('span', { class: 'ad-atleast' }, 'at least') : null,
      h('span', { class: 'ad-score-n' }, String(a.score)),
      a.band ? adBadge(BAND[a.band] || a.band, BAND_BADGE[a.band] || 'badge-neutral', 'badge-md') : null);
  return h('div', { class: 'ad-top' },
    h('nav', { 'aria-label': 'Breadcrumb', class: 'ad-crumb' },
      h('a', { href: '#agents' }, 'Agents'), ' ', h('span', { 'aria-hidden': 'true' }, '/'), ' ',
      h('span', { 'aria-current': 'page' }, a.name)),
    h('section', { class: 'ad-head', 'aria-label': 'Agent' },
      h('div', { class: 'ad-id' },
        h('div', { class: 'ad-title' },
          h('h1', { class: a.agent_type === 'code_agent' ? 'ad-h1 mono' : 'ad-h1' }, a.name),
          adBadge(kindWord(a.agent_type), 'badge-neutral'), isNew(a) ? newBadge() : null, CHANGED_BY_ID[a.id] ? adBadge('Changed', 'badge-neutral') : null),
        adDescription(m)),
      h('div', { class: 'ad-facts' },
        h('div', { class: 'ad-fact' }, h('span', { class: 'fill-k' }, 'Score'), score),
        h('div', { class: 'ad-vr', 'aria-hidden': 'true' }),
        h('div', { class: 'ad-fact' }, h('span', { class: 'fill-k' }, 'Next step'),
          h('span', { class: 'ad-next' }, act ? act.label : NOT_CHECKED)))));
}

// ------------------------------------------------------------ summary cards

function adOwnerCard(m) {
  const a = m.a;
  const o = a.owner;
  if (o && (o.person || o.account)) {
    const word = adVia(m);
    return [ownerWord(a), o.strength === 'weak' ? 'Suggested by ' + word : 'From ' + word + ', not confirmed'];
  }
  if (a.unowned) return ['No owner', m.admin ? 'A consent for everyone names no person' : 'No source names a person as its owner'];
  return [NOT_CHECKED, m.obs.some(adIsTelemetry) ? 'No log record that was read names who uses it' : 'No source connected to it reads an owner'];
}

function adTouchesCard(m) {
  const a = m.a;
  const parts = [];
  const hints = [];
  if (m.tools.length) { parts.push(plural(m.tools.length, 'tool', 'tools')); hints.push(m.tools); }
  if (m.mcps.length) { parts.push(plural(m.mcps.length, 'MCP server', 'MCP servers')); hints.push(m.mcps); }
  if (m.clouds.length) { parts.push(plural(m.clouds.length, 'cloud resource', 'cloud resources')); hints.push(m.clouds); }
  if (m.hosts.length) { parts.push(plural(m.hosts.length, 'host', 'hosts')); hints.push(m.hosts); }
  if (m.creds.length) { parts.push(plural(m.creds.length, 'credential', 'credentials')); hints.push(m.creds); }
  if (m.scopes.length) {
    const nouns = [];
    m.scopes.forEach((s) => {
      const n = s.topic ? s.topic[3] : '';
      if (n && nouns.indexOf(n) < 0) nouns.push(n);
    });
    parts.push(nouns.length ? list(nouns) : plural(m.scopes.length, 'permission', 'permissions'));
    const reads = m.scopes.filter((s) => s.access === 'read').length;
    if (nouns.length || reads === m.scopes.length) {
      hints.push([plural(m.scopes.length, 'permission', 'permissions') + (reads === m.scopes.length ? ', all read-only' : '')]);
    } else {
      hints.push(m.scopes.filter((s) => s.access !== 'read').map((s) => s.name));
    }
  }
  if (parts.length) {
    const flat = [].concat.apply([], hints);
    const hint = flat.slice(0, 3).join(', ') + (flat.length > 3 ? ' and ' + (flat.length - 3) + ' more' : '');
    return [parts.join(', '), hint];
  }
  if (notChecked(a, 'touches') && adOnMachine(a)) return [NOT_CHECKED, 'The scan does not see every MCP server it can have'];
  if (notChecked(a, 'touches') && m.workflow) return [NOT_CHECKED, 'Its workflow file gives no write permission'];
  if (notChecked(a, 'touches') && a.agent_type === 'code_agent') return [NOT_CHECKED, 'The scan could not see all its code gives it'];
  if (notChecked(a, 'touches')) return [NOT_CHECKED, a.agent_type === 'builder_agent' || throughGateway(a) || m.obs.some(adIsTrace) ? 'No source read all it touches' : 'No source reads what it touches'];
  return ['None found', 'No tool, MCP server or permission'];
}

function adRiskCard(m) {
  const a = m.a;
  const r = a.risks || [];
  if (r.length) {
    const order = ['critical', 'high', 'medium', 'low'];
    const top = order.find((s) => r.some((x) => x.severity === s)) || r[0].severity;
    const total = r.length;
    const words = r.map((x) => adSignal(x)[total === 1 ? 0 : 1]).filter((w, i, arr) => arr.indexOf(w) === i);
    const from = r.map((x) => adSignal(x)[2]).filter((w, i, arr) => arr.indexOf(w) === i);
    const noun = words.length === 1 ? words[0] : 'risks';
    return [r.every((x) => x.severity === top) ? total + ' ' + top + ' ' + noun : total + ' ' + noun + ', worst ' + top, 'From ' + list(from), top === 'high' || top === 'critical' ? 'ad-warn' : ''];
  }
  if (notChecked(a, 'risks')) {
    return [NOT_CHECKED, m.workflow ? 'Its repo was not checked for leaked AI keys'
      : a.agent_type === 'code_agent' ? 'The Analyzer did not check it in full' : 'No source in this release reads them'];
  }
  return ['None found', m.workflow ? 'No leaked AI key in its repo' : 'No finding from the Analyzer'];
}

function adStageCard(m) {
  const a = m.a;
  if (!a.stage || notChecked(a, 'stage')) {
    return [NOT_CHECKED, m.managed.length ? 'Managed settings found, but not known to hold it'
      : a.agent_type === 'coding_agent' || m.workflow ? 'No source read its controls'
        : throughGateway(a) ? 'No limit read from its gateway'
          : a.agent_type === 'code_agent' ? 'No control found in its code'
            : 'Read only for agents in code, coding agents on a machine and agents behind a gateway'];
  }
  const by = a.control ? a.control.mechanism : '';
  let hint = '';
  if (a.stage === 'constrained' && by) {
    hint = m.managed.length && AD_MANAGED.indexOf(by) >= 0 ? capital(list(m.managed))
      : 'Enforced by ' + (by === 'mcp-gateway' ? 'its gateway' : displayName(by));
  } else if (a.stage === 'observed' && by) {
    hint = displayName(by) + ', not seen to block a call';
  } else if (a.stage === 'unconstrained') {
    hint = m.managed.length ? 'Nothing in its managed settings holds it' : 'No managed hook or setting found';
  }
  return [stageWord(a), hint];
}

function adSummary(m) {
  const a = m.a;
  const names = (a.sources || []).map(sourceName);
  const owner = adOwnerCard(m);
  const touches = adTouchesCard(m);
  const risks = adRiskCard(m);
  const stage = adStageCard(m);
  const box = (k, v, hint, cls) => h('div', { class: 'card ad-stat' },
    h('span', { class: 'fill-k' }, k),
    h('span', { class: ['fill-v', cls, v === NOT_CHECKED ? 'c3' : ''] }, v),
    h('span', { class: 'hint' }, hint));
  return h('section', { 'aria-label': 'Summary', class: 'ad-summary' },
    box('Found', plural(names.length, 'source', 'sources'), list(names)),
    box('Owner', owner[0], owner[1]),
    box('Touches', touches[0], touches[1]),
    box('Risks', risks[0], risks[1], risks[2]),
    box('Stage', stage[0], stage[1]));
}

// ------------------------------------------------------------ the score

function adFlagWords(m) {
  const out = [];
  m.parts.filter((p) => p.type === 'settings' && p.flags && p.flags.length).forEach((p) => {
    const w = (p.flags || []).filter((f) => f !== 'auto_approve' || true).map((f) => AD_FLAG_SENTENCE[f] || f.replace(/_/g, ' '));
    out.push({ scope: p.scope, name: p.name, words: w });
  });
  return out;
}

function adControlWords(m) {
  const a = m.a;
  if (!a.control) {
    if (throughGateway(a)) return 'No limit read from its gateway';
    if (!notChecked(a, 'stage')) return 'Nothing constrains it';
    return 'Not checked: ' + (m.managed.length ? 'nothing read shows that its managed settings hold it'
      : a.agent_type === 'code_agent' && !m.workflow ? 'no control found in its code' : 'no source connected to it reads its controls') + ', so it counts as having none';
  }
  const by = a.control.mechanism;
  // Strength 1 is a control that is only observed: it stops nothing.
  if (a.control.strength === 1) return displayName(by) + ' is set up for it, and nothing read shows that it blocks a call';
  if (m.managed.length && AD_MANAGED.indexOf(by) >= 0) {
    const src = m.parts.filter((p) => p.scope === 'managed').map((p) => p.managed_source).filter(Boolean)[0];
    return capital(list(m.managed)) + (src ? ', set by ' + (src === 'mdm' ? 'MDM' : src) + ',' : '') + ' enforce a policy';
  }
  if (by === 'mcp-gateway') return 'Its gateway enforces limits on it';
  return 'A control enforces a policy: ' + displayName(by);
}

function adFactorText(m, f) {
  const a = m.a;
  const pts = factorPoints(a, f);
  switch (f) {
    case 'no_owner': {
      const o = a.owner;
      if (o && (o.person || o.account)) {
        const word = adVia(m);
        return o.strength === 'weak'
          ? ownerWord(a) + ', suggested by ' + word + ': a weak source'
          : ownerWord(a) + ' from ' + word + ': a strong source, not confirmed';
      }
      if (notChecked(a, 'owner')) return 'Not checked: ' + (m.obs.some(adIsTelemetry) ? 'no log record that was read names who uses it' : 'no source connected to it reads an owner') + ', so it counts as no owner';
      if (m.admin) return 'No owner: an admin consented for everyone, so no person holds the grant';
      return pts > 0 ? 'No owner: no source names a person as its owner' : 'Not counted';
    }
    case 'no_contract':
      if (pts === 0 && !a.control) return 'Not counted';
      return adControlWords(m);
    case 'privileged_access': {
      if (m.workflow) {
        const writes = m.scopes.filter((s) => s.access === 'write').map((s) => s.name);
        return pts > 0 ? 'Its workflow gives it ' + list(writes)
          : m.scopes.length ? 'Not checked. Its workflow lets it sign in to other services, and does not say what it may do there.'
            : 'Not checked. Its workflow file gives no write permission, but the repo\u2019s settings or another credential can.';
      }
      if (notChecked(a, f)) {
        if (a.agent_type === 'code_agent') return 'Not checked. ' + AD_CODE_IN_PART;
        if (a.agent_type !== 'coding_agent') return 'Not checked. No source in this release reads what ' + aKind(a.agent_type) + ' can do.';
        if (m.obs.some(adIsTelemetry) && (a.sources || []).indexOf('endpoint') < 0) return 'Not checked. The telemetry that was read shows no session with approvals off, which does not prove that they are always on.';
        return a.parts_read === false ? 'Not checked. No source read what it can do.'
          : 'Not checked. Not every place that can switch its approvals off was read.';
      }
      if (pts > 0) {
        const fl = adFlagWords(m);
        const ran = adRan(m);
        if (ran && !fl.length) return ran;
        if (fl.length) {
          const named = fl.map((x) => (x.scope ? x.scope + ' ' : '') + (x.name || 'settings').replace(/^(user|managed|project) /, ''));
          const words = [].concat.apply([], fl.map((x) => x.words)).filter((w, k, arr) => arr.indexOf(w) === k);
          return (/s$/.test(named[0]) ? 'Its ' + list(named) + ' ' + list(words) : 'In its ' + list(named) + ': ' + list(words.map((w) => w.replace(/^turn (.*) off$/, '$1 off').replace(/^allow /, 'allows ')))) + (ran ? '. ' + ran : '');
        }
        if (m.install) return 'Its installation gives it ' + list(m.scopes.filter((s) => s.access !== 'read').map((s) => s.name));
        return 'It holds a privileged permission or tool';
      }
      if (m.scopes.length && m.scopes.every((s) => s.access === 'read')) return 'None found: every permission only reads';
      if (m.tools.length) return 'None found in its ' + (m.tools.length === 1 ? 'one tool, ' : m.tools.length + ' tools, ') + list(m.tools);
      return 'None found';
    }
    case 'sensitive_reach': {
      if (notChecked(a, f)) {
        if (m.workflow) return 'Not checked. A workflow file does not say what the agent reaches.';
        if (a.agent_type === 'code_agent') return 'Not checked. ' + AD_CODE_IN_PART;
        if (m.touches.length) return 'Not checked. What its source lists does not say everything it reaches.';
        if (a.agent_type === 'builder_agent' || throughGateway(a)) return 'Not checked. No source read everything it reaches.';
        if (adOnMachine(a)) return 'Not checked. The machine scan does not see every MCP server it can have: one can be in a project folder, a plugin or an account.';
        return a.agent_type === 'coding_agent' ? 'Not checked. No source read what it can reach.'
          : 'Not checked. No source in this release reads what ' + aKind(a.agent_type) + ' can reach.';
      }
      if (pts > 0) {
        const doors = [];
        if (m.mcps.length) doors.push(plural(m.mcps.length, 'MCP server', 'MCP servers') + ': ' + list(m.mcps));
        if (m.clouds.length) doors.push(plural(m.clouds.length, 'cloud resource', 'cloud resources') + ': ' + list(m.clouds));
        if (doors.length) return doors.join('. ');
        if (m.install) return 'What ' + m.install.environment + ' keeps on GitHub';
        const nouns = [];
        m.scopes.forEach((s) => { if (s.topic && nouns.indexOf(s.topic[3]) < 0) nouns.push(s.topic[3]); });
        const every = m.appPerms.filter((s) => s.topic).map((s) => s.topic[2]);
        return (nouns.length ? list(nouns) : 'Sensitive data') + (every.length ? ', and ' + list(every) + ' through the app permission' : '');
      }
      if (!m.mcps.length) return 'None found: it uses no MCP server and no sensitive permission';
      return 'None found';
    }
    case 'time_ungoverned': {
      if (pts === 5 || pts === 0) return pts === 5 ? 'First seen in this run' : 'No time counted';
      const g = m.grantRows.map((r) => r.granted).filter(Boolean).sort()[0];
      const days = g ? daysBetween(g, REPORT.reported_at) : null;
      // Access given while the run read is newer than the report.
      return days > 0 ? 'Granted ' + day(g) + ', ' + plural(days, 'day', 'days') + ' before this run' : 'Seen before this run';
    }
    case 'active_risk': {
      const r = a.risks || [];
      if (r.length) return list(r.map((x) => plural(x.sources || 1, x.severity + ' ' + adSignal(x)[0], x.severity + ' ' + adSignal(x)[1]) + ' from ' + adSignal(x)[2]));
      if (notChecked(a, 'risks')) {
        return 'Not checked. ' + (m.workflow ? 'The Analyzer reads no workflow files, and its repo was not checked for leaked AI keys.'
          : a.agent_type === 'code_agent' ? 'The Analyzer did not check it in full.' : 'No source in this release reads risks for ' + aKind(a.agent_type) + '.');
      }
      if (notChecked(a, f)) return m.workflow ? 'No leaked AI key in its repo. No other risk was checked.' : 'No finding from the Analyzer. Not every other risk was checked.';
      return 'None found';
    }
    case 'detection_confidence': {
      if (a.confidence == null) return 'Not counted';
      const n = (a.sources || []).length;
      return a.confidence + '%, ' + (n > 1 ? 'joined from ' + n + ' sources' : 'from ' + adSrc(a.sources));
    }
    default:
      return '';
  }
}

function adScoreCard(m) {
  const a = m.a;
  if (a.score == null) {
    return adSection('How the score is built', 'Discover\u2019s own score', adNote('No score was computed for this agent.'));
  }
  const rows = FACTOR_ORDER.map((f) => {
    const off = DANGER.indexOf(f) >= 0 && notChecked(a, f);
    const pts = off ? 0 : factorPoints(a, f);
    const text = adFactorText(m, f);
    return [f, text, pts, off];
  });
  const body = rows.map((r) => h('tr', null,
    h('td', null, FACTOR[r[0]]),
    h('td', { class: ['c2', /^Not checked/.test(r[1]) ? 'c3' : ''] }, r[1]),
    h('td', { class: 'pts' }, adPts(r[2]))));
  const un = unchecked(a).map((f) => FACTOR[f].toLowerCase());
  const floor = a.score_partial
    ? 'A floor: ' + (un.length ? list(un) + ' ' + (un.length === 1 ? 'was' : 'were') + ' not checked' : 'some factors were not checked')
    : '';
  body.push(h('tr', { class: 'ad-total' },
    h('td', null, 'Score'),
    h('td', null, a.band ? adBadge(BAND[a.band] || a.band, BAND_BADGE[a.band] || 'badge-neutral') : null,
      floor ? h('span', { class: 'hint ad-gap' }, floor) : null,
      h('div', { class: 'hint ad-rule' }, BAND_RULE)),
    h('td', { class: 'pts' }, scoreText(a))));
  return adSection('How the score is built', 'Discover\u2019s own score', h('table', { class: 'tbl ad-tbl ad-score-tbl' },
    h('thead', null, h('tr', null,
      h('th', { scope: 'col', class: 'ad-w-factor' }, 'Factor'), h('th', { scope: 'col' }, 'What we saw'), h('th', { scope: 'col', class: 'pts ad-w-pts' }, 'Points'))),
    h('tbody', null, body)));
}

// ------------------------------------------------------------ kind sections

// adWorkflowCard says how a GitHub workflow starts the agent.
function adWorkflowCard(m) {
  const w = m.workflow;
  if (!w) return null;
  const toks = (l) => h('span', { class: 'fills' }, l.map((v) => h('span', { class: 'badge badge-neutral tok' }, v)));
  const rows = [['Job', h('span', { class: 'mono' }, w.agent_id)]];
  if ((w.channels || []).length) rows.push(['Started by', toks(w.channels.map((c) => c.replace(/-/g, '_')))]);
  rows.push(['Action', h('span', { class: 'mono' }, m.sdk)]);
  if ((w.versions || []).length) rows.push(['Version', toks(w.versions)]);
  return adSection('How its workflow starts it', m.path ? h('span', { class: 'mono' }, m.path) : '', [
    adTable([{ label: 'Setting', tdcls: 'ad-word' }, { label: 'Value' }], rows),
    h('div', { class: 'card-b ad-note ad-note-top' }, 'The report keeps names, never the prompt or any other value in the workflow.'),
  ]);
}

// What the page says of an agent whose code names a tool or a server that the scan does not
// know, or that gives it some without naming them.
const AD_CODE_IN_PART = 'The scan could not see everything its code gives it.';

function adToolsCard(m) {
  const a = m.a;
  if (m.workflow) return null;
  if (a.agent_type !== 'code_agent' && !(m.repo && m.tools.length)) return null;
  const inPart = ['touches', 'privileged_access', 'sensitive_reach'].some((c) => notChecked(a, c));
  const none = (inPart ? 'Not checked. ' + AD_CODE_IN_PART : 'No tool found in the code.');
  const more = inPart && m.tools.length ? 'There can be more. ' + AD_CODE_IN_PART + ' ' : !inPart && !m.mcps.length ? 'No MCP server. ' : '';
  return adSection('Tools in the code', m.path ? h('span', { class: 'mono' }, m.path) : '', [
    m.tools.length ? adTable([{ label: 'Tool' }], m.tools.map((t) => [h('span', { class: 'tok' }, t)])) : adNote(none),
    h('div', { class: 'card-b ad-note ad-note-top' }, more + 'The report keeps tool and server names, never their descriptions.'),
  ]);
}

// adRulesRun reports whether the Analyzer ran every rule over all the code of the sources that
// found the agent. What it left out can be in another repository than the agent's.
function adRulesRun(a) {
  return !SOURCES.some((s) => (a.sources || []).indexOf(s.id) >= 0 && (s.gaps || []).some((g) => /^analyzer_(files_skipped|rules_(stale|skipped))$/.test(g)));
}

function adFindingsCard(m) {
  const a = m.a;
  const r = (a.risks || []).filter((x) => x.signal !== 'credential_leaked');
  if (!r.length && (a.agent_type !== 'code_agent' || m.workflow)) return null;
  let body;
  const inPart = a.agent_type === 'code_agent' && !adRulesRun(a);
  if (!r.length) {
    // With a leaked key and no finding, the report does not say whether the agent was checked.
    body = adNote(notChecked(a, 'risks') ? 'Not checked. The Analyzer did not check this agent\u2019s code in full.'
      : (a.risks || []).length && inPart ? 'None raised, but the Analyzer did not check all the code of this run.' : 'None found.');
  } else {
    const count = r.length;
    const srcs = r.reduce((t, x) => t + (x.sources || 0), 0);
    body = h('div', { class: 'card-b ad-stack' },
      r.map((x) => h('div', { class: 'ad-line' },
        adBadge('1 ' + capital(x.severity), x.severity === 'high' || x.severity === 'critical' ? 'badge-warning' : 'badge-medium'),
        h('span', { class: 'ad-strong' }, plural(x.sources ? 1 : 1, x.signal, x.signal + 's') + ', from ' + plural(x.sources || 1, 'source', 'sources')))),
      adPara(['The report keeps how many findings the Analyzer raised and how severe they are, never what they say.',
        m.repo ? [' Run the Analyzer on ', h('span', { class: 'mono' }, m.repo), ' to read ' + (count === 1 && srcs <= 1 ? 'this one' : 'them') + '.'] : '',
        inPart ? ' The Analyzer did not check all the code of this run, so there can be more.' : '']));
  }
  return adSection('Analyzer findings', 'Counts only', body);
}

// adLeakCard says that an AI key was leaked in the agent's repo.
function adLeakCard(m) {
  const r = (m.a.risks || []).find((x) => x.signal === 'credential_leaked');
  if (!r) return null;
  const known = { critical: 'GitHub says the key still works.', high: 'GitHub does not say whether the key still works.', low: 'GitHub says the key no longer works.' };
  return adSection('Leaked AI key', 'From GitHub secret scanning', h('div', { class: 'card-b ad-stack' },
    h('div', { class: 'ad-line' },
      adBadge(capital(r.severity), r.severity === 'high' || r.severity === 'critical' ? 'badge-warning' : 'badge-medium'),
      h('span', { class: 'ad-strong' }, 'Open alert in this agent\u2019s repository')),
    adPara(['GitHub found the key of an AI provider in ', m.repo ? h('span', { class: 'mono' }, m.repo) : 'the repository', '. ', known[r.severity] || '',
      ' Revoke it at the provider, then close the alert in the repository\u2019s Security tab. Discover never asks GitHub for the key itself.'])));
}

function adReachCard(m) {
  let rows;
  if (m.grantRows.length) {
    rows = m.grantRows.map((g) => {
      const acc = adScopeAccess(g.sc);
      const how = m.install ? 'installed on ' + m.install.environment : g.sc.app ? 'app permission' : g.admin ? 'consented for everyone' : g.person ? 'granted by ' + g.person : 'granted by a person';
      return [
        h('div', null, h('div', { class: 'mono' }, g.sc.name), h('div', { class: 'hint' }, sourceName(g.connector) + ', ' + how)),
        adScopeWhat(g.sc),
        adBadge(acc.text, acc.badge),
      ];
    });
  } else if (m.scopes.length) {
    rows = m.scopes.map((sc) => {
      const acc = adScopeAccess(sc);
      return [h('div', { class: 'mono' }, sc.name), adScopeWhat(sc), adBadge(acc.text, acc.badge)];
    });
  } else {
    return null;
  }
  const reads = rows.length && (m.grantRows.length ? m.grantRows.map((g) => g.sc) : m.scopes).every((s) => s.access === 'read');
  const apps = m.agentApp || '';
  return adSection(m.workflow ? 'What its workflow lets it do' : 'What it can reach',
    plural(rows.length, 'permission', 'permissions') + (apps ? ' for the ' + apps + ' app' : '') + (reads ? ', all read-only' : ''),
    adTable([{ label: 'Permission' }, { label: 'What it allows' }, { label: 'Access', tdcls: 'ad-word' }], rows));
}

// The platform record: names only, merged over its observations.
const AD_PLATFORM_KEYS = [
  ['tools', 'Tools'], ['connectors', 'Connectors'], ['knowledge', 'Knowledge'], ['skills', 'Skills'],
  ['channels', 'Channels'], ['endpoints', 'Endpoints'], ['auth', 'Sign-in'], ['publishers', 'Published by'],
  ['versions', 'Versions'], ['status', 'Status'], ['identity_state', 'Identity'], ['built_with', 'Built with'],
];

// adIsTrace is true for a record made from an agent's traces or log records: what
// it was seen using, not what a platform says it is built with.
function adIsTrace(o) {
  return readsTraces((o.evidence || {}).platform);
}

// adIsTelemetry is true for one made from the files a coding agent's telemetry is in:
// its log records, its traces, or both in one. The other sources read traces alone.
function adIsTelemetry(o) {
  return (o.evidence || {}).platform === 'opentelemetry' && (o.kind === 'part' || o.agent_type === 'coding_agent');
}

function adTelemetry(obs) {
  const of = (o) => tracesWord((o.evidence || {}).platform);
  return obs.some((o) => of(o) === 'telemetry') ? 'telemetry' : 'traces';
}

const AD_TRACE_KINDS = [['mcp:', 'MCP servers'], ['model:', 'Models'], ['data-source:', 'Data sources']];

function adTracesCard(m) {
  const obs = m.obs.filter(adIsTrace);
  if (!obs.length) return null;
  const uses = (field) => obs.reduce((all, o) => all.concat((o.evidence || {})[field] || []), [])
    .filter((v, i, all) => all.indexOf(v) === i);
  const rows = [];
  const add = (label, set) => {
    if (set.length) rows.push([label, h('span', { class: 'fills' }, set.map((v) => h('span', { class: 'badge badge-neutral tok' }, v)))]);
  };
  add('Tools', uses('tools'));
  AD_TRACE_KINDS.forEach((k) => add(k[1], uses('connectors').filter((v) => v.indexOf(k[0]) === 0).map((v) => v.slice(k[0].length))));
  m.sessions.forEach((p) => (p.flags || []).forEach((f) => rows.push([AD_FLAGS[f] || capital(f.replace(/_/g, ' ')), 'In a session, last seen ' + when(p.at)])));
  rows.push(['Last seen', when(adLastTraced(m))]);
  return adSection('What its ' + (adTelemetry(obs) === 'telemetry' ? 'telemetry shows' : 'traces show'), 'Names only', adTable([{ label: 'Kind', tdcls: 'ad-word' }, { label: 'Values' }], rows));
}

// adLastTraced is when an agent's traces or log records last show it running, or ''.
function adLastTraced(m) {
  return m.obs.filter(adIsTrace).map((o) => o.observed_at).filter(Boolean).sort().pop() || '';
}

function adPlatformCard(m) {
  if (m.workflow) return null; // adWorkflowCard says it
  if (m.install) {
    const on = m.install.connectors || [];
    return adSection('How it is installed', 'Names only', adTable([{ label: 'Setting', tdcls: 'ad-word' }, { label: 'Value' }], [
      ['Organization', h('span', { class: 'mono' }, m.install.environment)],
      ['Repositories', on[0] === 'repos:all' ? 'All of them' : on[0] === 'repos:selected' ? 'Only the ones an owner chose' : 'Not given'],
      ['Status', m.install.status === 'suspended' ? 'Suspended' : 'Active'],
    ]));
  }
  const rows = [];
  AD_PLATFORM_KEYS.forEach((k) => {
    const set = [];
    let label = k[1];
    m.obs.filter((o) => !adIsTrace(o)).forEach((o) => {
      const e = o.evidence || {};
      const v = e[k[0]];
      if (v == null || v === '') return;
      const chrome = ofExtension(e);
      if (chrome && k[0] === 'tools') label = 'Permissions';
      // 1Password's status is what the company decided about the app.
      if (e.platform === 'onepassword' && k[0] === 'status') label = 'Company\u2019s mark';
      (Array.isArray(v) ? v : [v]).map((x) => (chrome && k[0] === 'status' ? capital(adChrome(x)) : String(x)))
        .forEach((x) => { if (set.indexOf(x) < 0) set.push(x); });
    });
    if (set.length) rows.push([label, h('span', { class: 'fills' }, set.map((v) => h('span', { class: 'badge badge-neutral tok' }, v)))]);
  });
  if (!rows.length) return null;
  return adSection('What the platform lists', 'Names only', adTable([{ label: 'Kind', tdcls: 'ad-word' }, { label: 'Values' }], rows));
}

// ------------------------------------------------------------ what it runs with

function adNormalize(n) {
  return String(n || '').toLowerCase().replace(/mcp|server/g, '').replace(/[^a-z0-9]/g, '');
}

function adMcpRecord(name, self) {
  const n = adNormalize(name);
  if (!n) return null;
  return AGENTS.find((x) => x.a.id !== self.id && x.a.agent_type === 'mcp_server' && adNormalize(x.a.name) === n) || null;
}

function adSetBy(p) {
  const src = p.managed_source ? (p.managed_source === 'mdm' ? 'MDM' : p.managed_source) : '';
  if (p.scope === 'managed') return 'Managed settings' + (src ? ', from ' + src : '');
  if (p.scope === 'user') return 'User settings';
  if (p.scope === 'project') return 'Project settings';
  if (p.scope === 'plugin') return p.plugin ? ['Plugin ', h('span', { class: 'tok' }, p.plugin)] : 'Plugin';
  return p.scope ? capital(p.scope) : NOT_CHECKED;
}

function adFrom(p) {
  if (p.scope === 'plugin' && p.plugin) return ['Plugin ', h('span', { class: 'tok' }, p.plugin)];
  return p.scope ? capital(p.scope) : NOT_CHECKED;
}

function adToolList(tools, none) {
  if (!tools || !tools.length) return h('span', { class: 'c3' }, none);
  return h('span', { class: 'fills' }, tools.map((t) => h('span', { class: 'tok' }, t)));
}

// adPartName is the name of a part, and whether it is turned off.
function adPartName(p) {
  const name = h('span', { class: 'tok' }, p.name || NOT_CHECKED);
  return p.enabled === false ? h('div', null, name, h('div', { class: 'hint' }, 'Turned off')) : name;
}

function adPartsBody(m) {
  const P = (t) => m.parts.filter((p) => p.type === t);
  const cards = [];
  const plugins = P('plugin');
  if (plugins.length) {
    // A plugin that nothing turns off can still be off where the scan does not look.
    const off = plugins.filter((p) => p.enabled === false).length;
    cards.push(adSection('Plugins', plugins.length + (off ? ', ' + off + ' turned off' : ''),
      adTable([{ label: 'Plugin' }, { label: 'Marketplace' }, { label: 'Version' }, { label: 'Brings' }], plugins.map((p) => {
        const brings = [];
        ['skill', 'subagent', 'hook'].forEach((t) => {
          const n = m.parts.filter((x) => x.type === t && x.plugin === p.name).length;
          if (n) brings.push(plural(n, t, t + 's'));
        });
        return [
          adPartName(p),
          p.marketplace ? h('div', null, h('div', null, p.marketplace), p.marketplace_source ? h('div', { class: 'hint' }, p.marketplace_source) : null) : h('span', { class: 'c3' }, 'Not given'),
          h('span', { class: 'c2' }, p.version || NOT_CHECKED),
          h('span', { class: brings.length ? 'c2' : 'c3' }, brings.length ? list(brings) : 'No skill, subagent or hook'),
        ];
      })), 'h3'));
  }
  const servers = m.mcps.slice();
  P('mcp_server').forEach((p) => { if (servers.indexOf(p.name) < 0) servers.push(p.name); });
  if (servers.length) {
    cards.push(adSection('MCP servers', 'Names only, never their env or headers',
      adTable([{ label: 'Server' }, { label: 'In this report' }], servers.map((s) => {
        const rec = adMcpRecord(s, m.a);
        const touch = m.mcps.indexOf(s) >= 0;
        return [
          h('span', { class: 'tok' }, s),
          h('div', null, h('div', { class: rec ? 'c2' : 'c3' }, touch ? 'As a touch of this agent' : 'As a part of this agent'),
            rec ? h('div', { class: 'hint' }, 'Also a record of its own: ', h('a', { href: '#agent/' + encodeURIComponent(rec.a.id) }, rec.a.name)) : null),
        ];
      })), 'h3'));
  }
  const skills = P('skill');
  if (skills.length) {
    cards.push(adSection('Skills', skills.length + '. Tool names are cut at their first \u201c(\u201d',
      adTable([{ label: 'Skill' }, { label: 'From' }, { label: 'Runs without asking' }], skills.map((p) => [
        adPartName(p), h('span', { class: 'c2' }, adFrom(p)), adToolList(p.tools, 'Nothing, it asks as usual')])), 'h3'));
  }
  const subs = P('subagent');
  if (subs.length) {
    cards.push(adSection('Subagents', String(subs.length),
      adTable([{ label: 'Subagent' }, { label: 'From' }, { label: 'Tools' }], subs.map((p) => [
        adPartName(p), h('span', { class: 'c2' }, adFrom(p)), adToolList(p.tools, 'Not listed')])), 'h3'));
  }
  const texts = P('instructions');
  if (texts.length) {
    cards.push(adSection('Instructions', plural(texts.length, 'file', 'files') + ' it reads by itself. Names only, never opened',
      adTable([{ label: 'File' }, { label: 'From' }], texts.map((p) => [
        h('div', null, adPartName(p), p.path ? h('div', { class: 'hint mono' }, p.path) : null), h('span', { class: 'c2' }, adFrom(p))])), 'h3'));
  }
  const hooks = P('hook');
  if (hooks.length) {
    // The scan marks each managed hook that counts as a control. The hooks of a
    // policy toolkit count as that toolkit, by its mode. So do those of its plugin
    // when the managed settings turn the plugin on, which they need not where they
    // run its program themselves.
    const modes = {};
    m.controls.forEach((o) => { modes[(o.attributes || {}).mechanism] = (o.attributes || {}).mode; });
    const held = (p) => p.scope === 'managed' || (p.scope === 'plugin' && !!own(modes, p.program)
      && !hooks.some((x) => x.scope === 'managed' && x.program === p.program));
    const events = (p) => own(PAGE.blocking_events, p.client) || [];
    const canBlock = (p) => events(p).indexOf(p.event) >= 0;
    const blocks = (p) => !!p.control || (held(p) && p.enabled !== false && canBlock(p) && own(modes, p.program) === 'enforce');
    const why = (p) => (!held(p) ? 'The user can change it'
      : events(p).length && !canBlock(p) ? 'Its event cannot block a call' : 'Nothing shows that it blocks a call');
    const ctl = hooks.filter(blocks).length;
    const who = m.a.owner && m.a.owner.person ? m.a.owner.person.split('@')[0] : 'The user';
    cards.push(adSection('Hooks', hooks.length + (ctl ? ', and ' + (ctl > 1 ? ctl + ' count' : hooks.length > 1 ? 'one counts' : 'it counts') + ' as a control' : ''),
      adTable([{ label: 'Event' }, { label: 'Matcher' }, { label: 'Set by' }, { label: 'Program' }, { label: 'Control' }], hooks.map((p) => [
        h('div', null, h('span', { class: 'tok ad-nowrap' }, p.event || p.name || NOT_CHECKED), p.enabled === false ? h('div', { class: 'hint' }, 'Turned off') : null),
        p.matcher ? h('span', { class: 'tok' }, p.matcher) : h('span', { class: 'c3' }, 'Any'),
        h('span', { class: 'c2' }, adSetBy(p)),
        p.program ? h('span', { class: 'tok' }, displayName(p.program)) : h('span', { class: 'c3' }, p.handler && p.handler !== 'command' ? 'None' : NOT_CHECKED),
        blocks(p)
          ? h('div', null, adBadge('Yes', 'badge-success'), h('div', { class: 'hint' }, p.scope === 'managed' ? who + ' cannot change it' : 'Its managed settings turn it on'))
          : h('div', null, adBadge('No', 'badge-neutral'), h('div', { class: 'hint' }, why(p))),
      ])), 'h3'));
  }
  const sets = P('settings');
  if (sets.length) {
    cards.push(adSection('Permission settings', 'Managed settings win where they conflict, system defaults do not; rule contents are not read',
      adTable([{ label: 'Settings source' }, { label: 'Rules' }, { label: 'Default mode and flags' }], sets.map((p) => {
        const src = p.managed_source ? 'From ' + (p.managed_source === 'mdm' ? 'MDM' : p.managed_source) : '';
        const r = p.rules;
        return [
          h('div', null, h('div', null, p.scope ? capital(p.scope) : NOT_CHECKED),
            p.path ? h('div', { class: 'hint mono' }, p.path) : src ? h('div', { class: 'hint' }, src) : null,
            p.enabled === false ? h('div', { class: 'hint' }, 'Not in force') : null),
          r ? h('span', { class: 'c2' }, (r.allow || 0) + ' allow, ' + (r.ask || 0) + ' ask, ' + (r.deny || 0) + ' deny') : h('span', { class: 'c3' }, 'Rules not read'),
          h('div', null,
            p.default_mode ? h('div', { class: 'c2' }, AD_MODE[p.default_mode] || p.default_mode) : h('div', { class: 'c3' }, 'Not set'),
            (p.flags && p.flags.length)
              ? h('div', { class: 'fills' }, p.flags.map((f) => adBadge(AD_FLAGS[f] || capital(f.replace(/_/g, ' ')), 'badge-medium')))
              : h('div', { class: 'hint' }, 'No flags')),
        ];
      })), 'h3'));
  }
  return cards;
}

function adPartsSection(m) {
  const a = m.a;
  const wants = a.agent_type === 'coding_agent' || m.parts.length || a.parts_read === false;
  if (!wants) return null;
  const devs = m.devices.length ? ' on ' + list(m.devices) : '';
  const gaps = m.partsGaps;
  const none = a.parts_read === false || (!m.parts.length && gaps.some((g) => g.what === 'its parts'));
  const head = h('div', { class: 'ad-parts-head' },
    h('h2', { id: 'ad-parts-h', class: 'ad-h2' }, 'What it runs with'),
    none ? null : h('p', { class: 'ad-p c2' }, 'Read from its settings, plugins and managed preferences files' + devs + '. Names and declared settings only: Discover never keeps what a skill or subagent says, never opens an instruction file, and reads a hook\u2019s command only to recognize its program.'));
  const body = adPartsBody(m);
  const note = [];
  if (none) {
    const why = gaps.length ? ' ' + adUnread(gaps) + '.' : '';
    // Its config files can be read for MCP servers when its parts are not. The servers are then under Touches.
    const servers = notChecked(a, 'touches') ? 'MCP servers, ' : '';
    note.push('Not checked. Discover did not read what ' + a.name + ' runs with' + devs + ', so its plugins, ' + servers + 'skills, subagents, instructions, hooks and permission settings are not listed.' + why);
  } else if (gaps.length) {
    note.push('Not everything was read: ' + adUnread(gaps) + ', so those are not listed.');
  }
  return h('section', { class: 'ad-parts', 'aria-labelledby': 'ad-parts-h' },
    head,
    note.length ? h('div', { class: 'alert ad-alert', role: 'note' }, h('p', null, h('span', { class: 't' }, 'Not checked'), h('span', { class: 'd ad-block' }, note[0].replace(/^Not checked\. /, '')))) : null,
    !none && body.length ? h('div', { class: 'ad-parts-grid' }, body) : null,
    !none && !body.length ? adNote('No plugins, MCP servers, skills, subagents, instructions, hooks or permission settings were found in what was read.') : null);
}

// ------------------------------------------------------------ the side column

function adNextCard(m) {
  const a = m.a;
  const act = actionOf(a);
  if (!act) return null;
  const paras = [];
  const under = a.score != null && a.score < 70;
  const scoreWord = 'Its score' + (a.score_partial ? ' so far' : '') + (a.score == null ? '' : under ? ' is under 70' : ' is ' + (a.score_partial ? 'at least ' : '') + a.score);
  const host = adHost(m);
  const place = host ? 'the ' + host + ' it runs in' + (host.includes(' ') ? ' are' : ' is')
    : a.agent_type === 'code_agent' ? (a.control ? 'the ' + displayName(a.control.mechanism) + ' in its code' : adSdkWord(m.sdk) || 'its framework') + ' is'
      : a.agent_type === 'personal_agent' ? (installed(a) ? 'the machine it runs on' : adUse(m) ? sourceName('onepassword') : 'the grant in ' + list((a.sources || []).map(sourceName))) + ' is'
        : a.agent_type === 'coding_agent' ? 'its hooks and settings are'
          : throughGateway(a) ? 'the gateway it goes through is'
            : 'the platform it runs on is';
  if (a.action === 'move_to_constrain' && adGovernedIn(m)) {
    paras.push(scoreWord + ', and an admin can control it in ' + adGovernedIn(m) + '.');
  } else if (a.action === 'move_to_constrain') {
    paras.push(scoreWord + ', and ' + place + ' a place to control it' + (a.agent_type === 'code_agent' ? ', so it is constrained where it runs rather than moved into a sandbox.' : '.'));
  } else if (a.action === 'manage_in_trustabl' && a.control && a.control.mechanism === 'mcp-gateway') {
    paras.push('Its gateway already enforces limits on it. Manage it in Trustabl from here.');
  } else if (a.action === 'manage_in_trustabl') {
    paras.push('A control already enforces it: ' + adControlWords(m).replace(/,? enforce a policy$/, '').replace(/^A control enforces a policy: /, '').replace(/^A /, 'a ').replace(/^Managed/, 'managed') + '. Manage it in Trustabl from here.');
  } else if (a.action === 'propose_isolation') {
    paras.push(scoreWord + (under ? ', but Discover knows of no place to control it' : ', which is High') + ', so the next step is to run it in a sandbox.');
  } else {
    paras.push(act.hint + '.');
  }
  const owner = a.owner && a.owner.person ? a.owner.person : '';
  const todo = (a.risks || []).filter((r) => r.severity === 'high' || r.severity === 'critical')
    .map((r) => (r.signal === 'credential_leaked' ? 'revoke the leaked AI key' : 'fix the high finding')).filter((w, i, arr) => arr.indexOf(w) === i);
  if (todo.length) paras.push('Meanwhile, ' + (owner ? 'ask ' + owner + ' to ' : 'someone should ') + list(todo) + '.');
  if (m.appPerms.length) {
    paras.push('Ask whoever consented whether it needs ' + list(m.appPerms.map((s) => s.name)) + ' with no one signed in. If it does not, an admin can remove the app permission.');
  }
  const fl = adFlagWords(m);
  const ran = adRan(m);
  const priv = factorPoints(a, 'privileged_access');
  if (fl.length && priv > 0) {
    const words = list([].concat.apply([], fl.map((x) => x.words)).filter((w, i, arr) => arr.indexOf(w) === i));
    paras.push('The score includes privileged access because its settings ' + words + '. Put approvals back and remove those allowances' +
      (ran ? '.' : ', and the score drops to ' + (a.score_partial ? 'at least ' : '') + Math.max(a.score - priv, 0) + '.'));
  }
  if (ran && priv > 0) {
    paras.push(ran + ', which counts as privileged access' + (fl.length ? ' too' : '') + '. A person can turn them off for one session without any setting. Its managed settings can stop that.');
  }
  return h('section', { class: 'card ad-next-card' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title' }, 'Next step: ' + act.label)),
    h('div', { class: 'card-b ad-stack' }, paras.map((t) => adPara(t))));
}

// adRuntime is true when something besides the code shows where an agent runs: a
// machine, a workload, the platform that lists it or the workflow that starts it.
function adRuntime(m) {
  return !!m.workflow || m.devices.length > 0 || m.obs.some((o) => o.layer === 3 || (o.evidence || {}).kind === 'workload');
}

function adLevelRows(m) {
  const a = m.a;
  const level = (a.isolation && a.isolation.level) || 0;
  const rows = [];
  const onDevice = m.devices.length ? ' on ' + list(m.devices) : '';
  const proc = adFirstEvidence(m.obs, 'process');
  // L1
  rows.push({ on: level >= 1, label: 'L1 Found', hint: m.path && a.agent_type === 'code_agent'
    ? ['In ', h('span', { class: 'mono' }, m.path), m.line ? ', line ' + m.line : '']
    : 'Found through ' + adSrc(a.sources) });
  // L2. The code alone is enough for level 3, so that level says nothing of a
  // runtime.
  const runs = level === 2 || (level > 2 && adRuntime(m));
  let h2;
  if (runs) {
    const coding = a.agent_type === 'coding_agent';
    // An app, an extension or a plugin is installed; anything else is a command.
    const added = m.obs.every((o) => o.kind !== 'agent' || ofExtension(o.evidence || {}) || /^(installed_app|ide_extension|platform_record)$/.test((o.evidence || {}).kind));
    if (m.workflow) h2 = 'GitHub Actions runs it';
    else if ((coding || installed(a)) && added) h2 = 'Installed' + onDevice;
    else if (coding || installed(a)) h2 = 'The ' + (proc || adSignature(a) || 'agent') + ' command' + onDevice + (coding ? ' and its settings' : '');
    else if (a.agent_type === 'code_agent') h2 = 'A runtime is linked to this code';
    else if (m.devices.length) h2 = 'Found' + onDevice;
    else if (m.obs.some((o) => (o.evidence || {}).kind === 'workload')) h2 = 'Its cluster names the image it runs';
    else if (m.obs.some((o) => o.layer === 3)) h2 = 'Its platform record names where it runs';
    else h2 = 'Its ' + (adTelemetry(m.obs) === 'telemetry' ? 'telemetry names' : 'traces name') + ' what it runs in';
  } else {
    h2 = a.agent_type === 'code_agent' ? 'No runtime is linked to this code. Source and framework are enough for L3.' : 'No runtime is known.';
  }
  rows.push({ on: runs, label: 'L2 Runtime known', hint: h2 });
  // L3
  rows.push({ on: level >= 3, label: 'L3 Source and framework',
    hint: level >= 3 ? [(a.isolation && a.isolation.source) || m.repo || '', m.sdk ? ', ' + adSdkWord(m.sdk) : ''].join('') : 'Needs its source code and framework, which no source gave.' });
  rows.push({ on: false, label: 'L4 and L5', hint: 'A policy draft from the code, and a linked build. They come in a later release.' });
  return rows;
}

function adIsolationCard(m) {
  const a = m.a;
  const level = (a.isolation && a.isolation.level) || 0;
  const segs = h('span', { class: 'ad-segs', 'aria-hidden': 'true' });
  for (let i = 1; i <= 5; i++) segs.appendChild(h('span', { class: ['seg', i <= level ? 'ad-seg-on' : 'ad-seg-off'] }));
  const aside = h('span', { class: 'ad-level' }, h('span', { class: 'ad-strong' }, level ? 'L' + level : NOT_CHECKED), level ? segs : null);
  const rows = adLevelRows(m);
  let say = '';
  // A personal agent of layer 2 runs on its own, also when no source names its machine.
  if (installed(a) || (a.agent_type === 'personal_agent' && a.layer === 2)) {
    if (a.action !== 'propose_isolation') say = 'It works on a person\u2019s machine, and the next step is to control it there.';
  } else if (a.agent_type === 'personal_agent' && adUse(m)) {
    say = 'People use it on their own machines, so there is nothing to move into a sandbox. Control it there, or through its sign-in, instead.';
  } else if (a.agent_type === 'personal_agent') {
    say = 'Found, but it runs in the vendor\u2019s cloud, so there is nothing to move into a sandbox. Control it through the grant and sign-in instead.';
  } else if (a.agent_type === 'coding_agent') {
    say = 'A coding agent works on a person\u2019s machine, so it is controlled in place, ' + (adHost(m) ? '' : 'through hooks and settings, ') + 'not moved into a sandbox.';
  } else if (a.action === 'move_to_constrain' && adGovernedIn(m)) {
    say = 'The next step is to control it in ' + adGovernedIn(m) + ', not to move it into a sandbox.';
  }
  return h('section', { class: 'card' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title' }, 'Isolation readiness'), aside),
    h('ul', { class: 'ad-list' }, rows.map((r) => h('li', { class: 'row-item' },
      h('div', null, h('div', { class: ['ad-strong2', r.on ? '' : 'c3'] }, r.label), h('div', { class: 'hint' }, r.hint))))),
    say ? h('div', { class: 'card-b ad-note ad-note-top' }, say) : null);
}

// adEvidence says what one observation holds: a record id, path or endpoint.
function adEvidence(o) {
  const e = o.evidence || {};
  const items = [];
  if (o.kind === 'control' && e.path) return adFrags(['Control file', adMono(e.path)], ' ');
  switch (e.kind) {
    case 'repo_file':
      items.push(e.path ? adMono(e.path + (e.start_line ? ' line ' + e.start_line : '')) : '', adSdkWord(e.sdk));
      break;
    case 'file':
      return adFrags(['File', adMono(e.path || '')], ' ');
    case 'process':
      items.push('Process ' + [e.process, e.version].filter(Boolean).join(' '), e.path ? adMono(e.path) : '');
      break;
    case 'installed_app':
      items.push((adEditor(e.path) ? adEditor(e.path) + ' plugin ' : 'App ') + [e.app, e.version].filter(Boolean).join(' '), e.path ? adMono(e.path) : '');
      break;
    case 'browser_extension':
      items.push(adBrowser(e.browser) + ' extension', adMono([e.extension, e.version].filter(Boolean).join(' ')));
      break;
    case 'ide_extension':
      items.push((AD_IDE[e.ide] || e.ide || 'IDE') + ' extension', adMono([e.extension, e.version].filter(Boolean).join(' ')));
      break;
    case 'python_package':
      items.push('Python package', adMono([e.package, e.version].filter(Boolean).join(' ')));
      break;
    case 'platform_record':
      if (adIsTrace(o) && o.agent_type === 'coding_agent') {
        items.push(capital(adTelemetry([o])) + ' it sent about itself');
        break;
      }
      if (adIsTrace(o)) {
        items.push(capital(adTelemetry([o])), adMono(e.agent_id || ''), e.environment ? 'in environment ' + e.environment : '');
        break;
      }
      if (e.platform === 'github-actions') items.push(['Job ', h('span', { class: 'mono' }, e.agent_id), ' in GitHub Actions']);
      // On a machine the extension has a record of its own beside this one.
      else if (ofExtension(e) && /^device:/.test(o.source)) items.push(capital(adChrome(e.status)));
      else if (ofExtension(e)) items.push('Chrome extension', adMono([e.agent_id].concat(e.versions || []).join(' ')), adChrome(e.status));
      else items.push(e.platform ? 'Record in ' + sourceName(e.platform) : 'Platform record', e.agent_id ? adMono(e.agent_id) : '', e.environment ? 'environment ' + e.environment : '');
      break;
    case 'oauth_grant':
      items.push('Grant with ' + plural((e.scopes || []).length, 'permission', 'permissions'), e.client_id ? adMono(e.client_id) : '', e.granted_at ? 'on ' + day(e.granted_at) : '');
      break;
    case 'agent_card':
      items.push('Agent card at', adMono(e.host + (e.port ? ':' + e.port : '')), e.signature ? 'signature ' + e.signature : '');
      break;
    case 'workload':
      items.push('Workload', adMono(e.workload || ''), e.cluster ? 'in cluster ' + e.cluster : '');
      break;
    case 'log_event':
      items.push('Sign-in log event', adMono(e.event || ''));
      break;
    case 'api_record':
      if (o.kind === 'control') items.push(['Limit read from ', h('span', { class: 'mono' }, [e.endpoint, e.record_id].filter(Boolean).join(' '))]);
      else items.push('API record', adMono([e.endpoint, e.record_id].filter(Boolean).join(' ')));
      break;
    default:
      items.push(e.kind ? capital(String(e.kind).replace(/_/g, ' ')) : 'Record');
  }
  return adFrags(items, ', ');
}

function adFoundCard(m) {
  const a = m.a;
  const groups = [];
  m.obs.concat(m.controls.filter((o) => m.obs.indexOf(o) < 0)).forEach((o) => {
    let g = groups.find((x) => x.id === o.connector);
    if (!g) { g = { id: o.connector, at: '', lines: [], keys: new Set(), parts: [] }; groups.push(g); }
    if (o.observed_at && o.observed_at > g.at) g.at = o.observed_at;
    if (o.kind === 'part' && adIsTelemetry(o)) return; // how a session ran, and no part
    if (o.kind === 'part') {
      const p = (o.evidence || {}).path;
      if (p && g.parts.indexOf(p) < 0) g.parts.push(p);
      g.nparts = (g.nparts || 0) + 1;
      return;
    }
    if (o.kind === 'principal') return;
    const key = JSON.stringify(o.evidence || {});
    if (g.keys.has(key)) return;
    g.keys.add(key);
    g.lines.push(adEvidence(o));
  });
  const rows = groups.map((g) => {
    const lines = g.lines.map((l) => h('div', { class: 'hint' }, l));
    if (g.nparts) lines.push(h('div', { class: 'hint' }, [plural(g.nparts, 'part', 'parts') + ' read from ', adFrags(g.parts.map(adMono), ', ')]));
    return h('li', { class: 'row-item ad-col' },
      h('span', { class: 'ad-srcline' },
        h('span', { class: 'ad-strong2' }, sourceName(g.id)),
        adSourceTested(g.id) ? adBadge(TESTED.untested, 'badge-neutral') : null,
        g.at ? h('span', { class: 'hint' }, when(g.at)) : null),
      lines);
  });
  const shared = adSharedKeys(m);
  if (m.obs.length > 1 && shared.length) {
    rows.push(h('li', { class: 'row-item ad-col' },
      h('span', { class: 'ad-strong2' }, 'Why these are one agent'),
      h('span', { class: 'hint' }, 'They share ' + (shared.length === 1 ? 'a key' : 'keys') + ': ', adFrags(shared.map((k) => k.label), '; ')),
      h('span', { class: 'hint' }, 'Records never join on a name alone.')));
  }
  const others = otherNames(a);
  if (others.length) {
    rows.push(h('li', { class: 'row-item ad-col' },
      h('span', { class: 'ad-strong2' }, 'Other names of its machine' + (m.devices.length > 1 ? 's' : '')),
      h('span', { class: 'hint' }, adFrags(others.map((n) => adMono(n)), ', ')),
      h('span', { class: 'hint' }, 'Sources can name one machine differently. This report uses one name for it.')));
  }
  return h('section', { class: 'card' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title' }, 'Where it was found'), h('span', { class: 'hint' }, plural(groups.length, 'source', 'sources'))),
    rows.length ? h('ul', { class: 'ad-list' }, rows) : adNote('No record is kept for it.'));
}

const AD_KEY = {
  'entra-app': 'Entra app id', 'entra-object': 'Entra object id', 'oauth-client': 'OAuth client', platform: 'platform id',
  repo: 'repository', 'process-name': 'process name', 'device-name': 'machine name', sig: 'signature', arn: 'ARN',
};

function adKeyWord(k) {
  const i = k.indexOf(':');
  if (i < 0) return adMono(k);
  const t = k.slice(0, i);
  return [AD_KEY[t] || t.replace(/-/g, ' '), ' ', h('span', { class: 'mono' }, k.slice(i + 1))];
}

// adSharedKeys: the keys that at least two of the agent's records hold. A
// control is no record of the agent, so what it shares joins nothing.
function adSharedKeys(m) {
  const count = {};
  m.obs.filter((o) => o.kind !== 'part' && o.kind !== 'control').forEach((o) => {
    (o.keys || []).forEach((k) => { count[k] = (count[k] || 0) + 1; });
  });
  return Object.keys(count).filter((k) => count[k] > 1).map((k) => ({ key: k, n: count[k], label: adKeyWord(k) }));
}

function adBase(name) {
  return String(name || '').replace(/\s*\(.*\)\s*$/, '').toLowerCase();
}

function adOthersCard(m) {
  const base = adBase(m.a.name);
  const others = AGENTS.filter((x) => x.a.id !== m.a.id && adBase(x.a.name) === base);
  if (!others.length) return null;
  return h('section', { class: 'card' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title' }, 'Other records with this name'), h('span', { class: 'hint' }, String(others.length))),
    h('ul', { class: 'ad-list' }, others.map((x) => h('li', { class: 'row-item ad-col' },
      h('span', { class: 'ad-srcline' },
        h('a', { href: '#agent/' + encodeURIComponent(x.a.id), class: 'ad-strong2' }, x.a.name),
        adBadge(kindWord(x.a.agent_type), 'badge-neutral')),
      h('span', { class: 'hint' }, [ownerWord(x.a) === NOT_CHECKED ? '' : ownerWord(x.a), 'through ' + list((x.a.sources || []).map(sourceName))].filter(Boolean).join(' '))))),
    h('div', { class: 'card-b ad-note ad-note-top' }, 'They share no key with this one, and records never join on a name alone.'));
}

const AD_FACTS = {
  owner: 'Owner',
  band: 'Score',
  stage: 'Stage',
  platform: 'Where it is listed',
  tool: 'Tools',
  mcp_server: 'MCP servers',
  oauth_scope: 'Permissions',
  cloud_resource: 'Cloud resources',
  host: 'Hosts',
  credential: 'Credentials',
};

// adSinceCard says what changed of the agent since the last run.
function adSinceCard(m) {
  const facts = CHANGED_BY_ID[m.a.id];
  if (!facts) return null;
  const one = (f, v) => (f.fact === 'platform' ? list(v.map(sourceName)) : h('span', { class: 'mono' }, v.join(', ')));
  const rows = facts.map((f) => [AD_FACTS[f.fact],
    f.added || f.removed ? h('div', null, (f.added || []).length ? h('div', null, 'Added: ', one(f, f.added)) : null, (f.removed || []).length ? h('div', null, 'Removed: ', one(f, f.removed)) : null)
      : [f.now ? factValue(f.fact, f.now) : 'Not known', h('span', { class: 'c3' }, ', was ' + factValue(f.fact, f.was))]]);
  return adSection('Changed since the last run', when(CHANGES.since), adTable([{ label: 'Fact', cls: 'ad-w-factor' }, { label: 'What changed' }], rows));
}

function adTimelineCard(m) {
  const ev = [];
  const run = REPORT.reported_at;
  const byDay = {};
  m.obs.forEach((o) => {
    const e = o.evidence || {};
    if (e.granted_at && o.kind !== 'part') {
      const k = day(e.granted_at);
      const t = 'Granted in ' + sourceName(o.connector) + (e.scopes ? ': ' + some(e.scopes, 4) : '') + '.';
      byDay[k] = byDay[k] || { at: e.granted_at, texts: [] };
      if (byDay[k].texts.indexOf(t) < 0) byDay[k].texts.push(t);
    }
  });
  Object.keys(byDay).forEach((k) => ev.push({ at: byDay[k].at, text: byDay[k].texts.join(' ') }));
  const seen = m.obs.filter((o) => !adIsTrace(o)).map((o) => o.observed_at).filter(Boolean).sort().pop() || run;
  const traced = adLastTraced(m);
  if (traced) ev.push({ at: traced, text: 'Last seen running in its ' + adTelemetry(m.obs) + '.' });
  m.sessions.forEach((p) => (p.flags || []).forEach((f) => {
    if (p.at) ev.push({ at: p.at, text: 'Last seen running with ' + (AD_RAN[f] || f.replace(/_/g, ' ')) + '.' });
  }));
  const risks = (m.a.risks || []).length;
  const srcs = list((m.a.sources || []).map(sourceName));
  const first = factorPoints(m.a, 'time_ungoverned') === 5;
  ev.push({ at: seen, text: 'This run. ' + (first ? 'First seen' : 'Seen') + ', through ' + adSrc(m.a.sources) + (risks ? ', with ' + plural(risks, 'risk', 'risks') : '') + '.' });
  ev.sort((x, y) => (x.at < y.at ? 1 : -1));
  return h('section', { class: 'card' },
    h('div', { class: 'card-h' }, h('h2', { class: 'title' }, 'Timeline')),
    h('ol', { class: 'ad-list' }, ev.map((e) => h('li', { class: 'row-item' },
      h('span', { class: 'ad-when' }, day(e.at).replace(/, \d{4}$/, '')), h('span', null, e.text)))));
}

// ------------------------------------------------------------ the screen

function adMissing(id) {
  return {
    title: 'No agent with this id',
    tab: 'agents',
    node: h('div', { class: 'ad-top' },
      h('nav', { 'aria-label': 'Breadcrumb', class: 'ad-crumb' },
        h('a', { href: '#agents' }, 'Agents'), ' ', h('span', { 'aria-hidden': 'true' }, '/'), ' ', h('span', { 'aria-current': 'page' }, 'Not found')),
      h('div', { class: 'empty' },
        h('h1', { class: 'ad-h1' }, 'No agent with this id'),
        h('p', { class: 'd' }, 'This report has no agent with the id ' + (id || '(none)') + '.'),
        h('a', { class: 'btn btn-secondary btn-sm', href: '#agents' }, 'Back to the agent table'))),
  };
}

SCREENS.agent = (id) => {
  const x = AGENT_BY_ID[id];
  if (!x) return adMissing(id);
  const m = adModel(x);
  const a = m.a;
  m.agentApp = '';
  const g = m.obs.find((o) => o.kind === 'grant' && (o.attributes || {}).app);
  if (g) m.agentApp = g.attributes.app;

  const left = [adSinceCard(m), adScoreCard(m), adWorkflowCard(m), adToolsCard(m), adLeakCard(m), adFindingsCard(m), adReachCard(m), adPlatformCard(m), adTracesCard(m), adTimelineCard(m)];
  const right = [adNextCard(m), adIsolationCard(m), adFoundCard(m), adOthersCard(m)];
  const node = h('div', { class: 'ad' },
    adHead(m),
    adSummary(m),
    h('div', { class: 'ad-cols' },
      h('div', { class: 'ad-main' }, left),
      h('div', { class: 'ad-side' }, right)),
    adPartsSection(m));
  return { title: a.name, tab: 'agents', node: node };
};
