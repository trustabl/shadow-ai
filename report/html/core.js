// core.js: the data, the helpers every screen uses, the frame (header, tabs,
// footer) and the router. Every value is drawn as text: h() makes elements and
// text nodes, and nothing in the report parses markup. The screens are in
// overview.js and agents.js; start.js starts the page.

const DATA = JSON.parse(document.getElementById('report-data').textContent);
const REPORT = DATA.report || {};
// The names of people, accounts and machines in the report are stand-ins.
const PSEUDONYMIZED = (REPORT.run || {}).pseudonymized === true;
const PAGE = DATA.page || {};
const SVGNS = 'http://www.w3.org/2000/svg';

// ---------------------------------------------------------------- elements

// Attributes that load, run or send something are never set.
const REFUSED = /^(on|src$|srcdoc$|action$|formaction$|style$|xlink:href$)/i;

function setProps(el, props) {
  if (!props) return;
  Object.keys(props).forEach((k) => {
    const v = props[k];
    if (v == null || v === false) return;
    if (k === 'class') {
      el.setAttribute('class', Array.isArray(v) ? v.filter(Boolean).join(' ') : v);
    } else if (k === 'css') {
      // Inline styles go through the style object, which the policy allows.
      Object.keys(v).forEach((p) => el.style.setProperty(p, v[p]));
    } else if (k === 'on') {
      Object.keys(v).forEach((ev) => el.addEventListener(ev, v[ev]));
    } else if (k === 'href') {
      // Only links inside the page.
      if (typeof v === 'string' && v.charAt(0) === '#') el.setAttribute('href', v);
    } else if (REFUSED.test(k)) {
      throw new Error('refused attribute ' + k);
    } else {
      el.setAttribute(k, v === true ? '' : String(v));
    }
  });
}

function add(el, c) {
  if (c == null || c === false) return;
  if (Array.isArray(c)) {
    c.forEach((x) => add(el, x));
  } else if (typeof c === 'string' || typeof c === 'number') {
    el.appendChild(document.createTextNode(String(c)));
  } else {
    el.appendChild(c);
  }
}

// h makes an element: h('td', {class: 'num'}, 'text', child, [more]).
// Props: class (string or list), css ({property: value}), on ({event: fn}),
// href (only '#...'), and plain attributes. Children: strings become text.
function h(tag, props) {
  const el = document.createElement(tag);
  setProps(el, props);
  for (let i = 2; i < arguments.length; i++) add(el, arguments[i]);
  return el;
}

// s makes an SVG element.
function s(tag, props) {
  const el = document.createElementNS(SVGNS, tag);
  setProps(el, props);
  for (let i = 2; i < arguments.length; i++) add(el, arguments[i]);
  return el;
}

const ICONS = {
  shield: [['path', { d: 'M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z' }], ['path', { d: 'm9 12 2 2 4-4' }]],
  theme: [['path', { d: 'M12 8a2.83 2.83 0 0 0 4 4 4 4 0 1 1-4-4' }], ['path', { d: 'M12 2v2' }], ['path', { d: 'M12 20v2' }], ['path', { d: 'm4.9 4.9 1.4 1.4' }], ['path', { d: 'm17.7 17.7 1.4 1.4' }], ['path', { d: 'M2 12h2' }], ['path', { d: 'M20 12h2' }], ['path', { d: 'm6.3 17.7-1.4 1.4' }], ['path', { d: 'm19.1 4.9-1.4 1.4' }]],
  search: [['circle', { cx: 11, cy: 11, r: 8 }], ['path', { d: 'm21 21-4.3-4.3' }]],
  chevron: [['path', { d: 'm9 18 6-6-6-6' }]],
  warning: [['path', { d: 'm21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3' }], ['path', { d: 'M12 9v4' }], ['path', { d: 'M12 17h.01' }]],
  copy: [['rect', { x: 8, y: 8, width: 14, height: 14, rx: 2 }], ['path', { d: 'M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2' }]],
  send: [['path', { d: 'M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z' }], ['path', { d: 'm21.854 2.147-10.94 10.939' }]],
  check: [['path', { d: 'M20 6 9 17l-5-5' }]],
};

// icon draws a named icon, hidden from assistive technology.
function icon(name, cls) {
  const el = s('svg', {
    class: cls || 'ic', viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor',
    'stroke-width': 2, 'stroke-linecap': 'round', 'stroke-linejoin': 'round',
    'aria-hidden': 'true', focusable: 'false',
  });
  (ICONS[name] || []).forEach((p) => el.appendChild(s(p[0], p[1])));
  return el;
}

// bar draws a stacked bar: parts are [{n, cls}], cls one of sev-high,
// sev-medium, sev-low. label names it for assistive technology.
function bar(parts, label, width) {
  const w = width || 380;
  const total = parts.reduce((t, p) => t + p.n, 0);
  const el = s('svg', { viewBox: '0 0 ' + w + ' 8', preserveAspectRatio: 'none', role: 'img', 'aria-label': label, class: 'bar' });
  if (!total) {
    el.appendChild(s('rect', { x: 0, y: 0, width: w, height: 8, rx: 2, class: 'bar-empty' }));
    return el;
  }
  const shown = parts.filter((p) => p.n > 0);
  const gaps = (shown.length - 1) * 2;
  let x = 0;
  shown.forEach((p, i) => {
    const pw = i === shown.length - 1 ? w - x : Math.round(((w - gaps) * p.n) / total);
    el.appendChild(s('rect', { x: x, y: 0, width: Math.max(pw, 1), height: 8, rx: 2, class: p.cls }));
    x += pw + 2;
  });
  return el;
}

// ---------------------------------------------------------------- words

function plural(n, one, many) {
  return n + ' ' + (n === 1 ? one : many);
}

// list joins words as a sentence does: "a, b and c".
function list(words, last) {
  const w = words.filter(Boolean);
  if (w.length <= 1) return w.join('');
  return w.slice(0, -1).join(', ') + ' ' + (last || 'and') + ' ' + w[w.length - 1];
}

function capital(t) {
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : t;
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

function parseTime(iso) {
  if (!iso) return null;
  const t = Date.parse(iso.length === 10 ? iso + 'T00:00:00Z' : iso);
  return isNaN(t) ? null : new Date(t);
}

// day reads "Dec 15, 2026", in UTC.
function day(iso) {
  const d = parseTime(iso);
  return d ? MONTHS[d.getUTCMonth()] + ' ' + d.getUTCDate() + ', ' + d.getUTCFullYear() : '';
}

// when reads "Dec 18, 2026, 00:00 UTC".
function when(iso) {
  const d = parseTime(iso);
  if (!d) return '';
  const two = (n) => (n < 10 ? '0' : '') + n;
  return day(iso) + ', ' + two(d.getUTCHours()) + ':' + two(d.getUTCMinutes()) + ' UTC';
}

// daysBetween counts whole days from a to b.
function daysBetween(a, b) {
  const x = parseTime(a);
  const y = parseTime(b);
  if (!x || !y) return null;
  return Math.floor((y - x) / 86400000);
}

// took reads a time in milliseconds: "under 1 s", "41 s", "2 min 5 s".
function took(ms) {
  if (ms == null) return '';
  if (ms < 1000) return 'under 1 s';
  const sec = Math.round(ms / 1000);
  if (sec < 60) return sec + ' s';
  const m = Math.floor(sec / 60);
  return m + ' min' + (sec % 60 ? ' ' + (sec % 60) + ' s' : '');
}

// The words for the report's values.
const KIND = {
  builder_agent: ['Builder agent', 'Builder agents'],
  personal_agent: ['Personal agent', 'Personal agents'],
  workload: ['Cloud workload', 'Cloud workloads'],
  coding_agent: ['Coding agent', 'Coding agents'],
  mcp_server: ['MCP server', 'MCP servers'],
  code_agent: ['Agent in code', 'Agents in code'],
};
const KIND_ORDER = ['builder_agent', 'personal_agent', 'workload', 'coding_agent', 'mcp_server', 'code_agent'];

function kindWord(type, many) {
  const k = KIND[type];
  if (!k) return type ? capital(type.replace(/_/g, ' ')) : 'Agent';
  return many ? k[1] : k[0];
}

// aKind is a kind inside a sentence: "a coding agent", "an MCP server".
function aKind(type) {
  const w = kindWord(type);
  const word = /^[A-Z]{2}/.test(w) ? w : w.charAt(0).toLowerCase() + w.slice(1);
  return (/^(?:[aeiou]|MCP)/.test(word) ? 'an ' : 'a ') + word;
}

const BAND = { high: 'High', medium: 'Medium', low: 'Low' };
const BAND_BADGE = { high: 'badge-warning', medium: 'badge-medium', low: 'badge-info' };
const BAND_RULE = 'High from 70, Medium 40 to 69, Low under 40';

const ACTION = {
  propose_isolation: { label: 'Propose isolation', hint: 'Run it in a sandbox' },
  move_to_constrain: { label: 'Move to Constrain', hint: 'Add controls where it runs' },
  manage_in_trustabl: { label: 'Manage in Trustabl', hint: 'A control already enforces it' },
};
const ACTION_ORDER = ['propose_isolation', 'move_to_constrain', 'manage_in_trustabl'];

const STAGE = { unconstrained: 'Unconstrained', observed: 'Observed', constrained: 'Constrained', isolated: 'Isolated' };

const FACTOR = {
  no_owner: 'Owner',
  no_contract: 'Control',
  privileged_access: 'Privileged access',
  sensitive_reach: 'Sensitive reach',
  time_ungoverned: 'Time ungoverned',
  active_risk: 'Active risk',
  detection_confidence: 'Detection confidence',
};
const FACTOR_ORDER = ['no_owner', 'no_contract', 'privileged_access', 'sensitive_reach', 'time_ungoverned', 'active_risk', 'detection_confidence'];
// The factors that measure danger: unchecked, they add nothing, so the score
// is a floor ("at least").
const DANGER = ['privileged_access', 'sensitive_reach', 'active_risk'];

const STATUS = {
  used: { label: 'Used', badge: 'badge-success' },
  partial: { label: 'Partly read', badge: 'badge-medium' },
  failed: { label: 'Failed', badge: 'badge-danger' },
  skipped: { label: 'Skipped', badge: 'badge-neutral' },
  not_connected: { label: 'Not connected', badge: 'badge-neutral' },
};

const TESTED = { untested: 'Untested', live: 'Tested live' };

// ORIGIN names where a source's credential came from (PAGE.sources[id].origin).
const ORIGIN = {
  env: 'Environment variable',
  keychain: 'Keychain',
  prompt: 'Typed in this run',
  found: 'Found on this machine',
  ambient: 'Role or profile, no key',
  built_in: 'Built in',
};

const NOT_CHECKED = 'Not checked';

// ---------------------------------------------------------------- the model

const OBS = REPORT.observations || [];
const MEMBERS = PAGE.members || [];

// AGENTS are the report's agent entries, each with its observations.
const AGENTS = (REPORT.agents || []).map((a, i) => ({
  a: a,
  index: i,
  obs: (MEMBERS[i] || []).map((j) => OBS[j]).filter(Boolean),
}));
const AGENT_BY_ID = Object.create(null);
AGENTS.forEach((x) => { AGENT_BY_ID[x.a.id] = x; });

// UNLISTED are the agent records no entry names: low confidence and no id.
const UNLISTED = (PAGE.unlisted || []).map((j) => OBS[j]).filter(Boolean);

const SOURCES = REPORT.sources || [];

// CHANGES is what is different since the last run. Only a run that compared says
// so: any other says why it did not.
const CHANGES = REPORT.changes || {};
const COMPARED = CHANGES.status === 'compared';
const GONE = CHANGES.gone || [];
const NEW_BY_ID = Object.create(null);
(CHANGES.new || []).forEach((id) => { NEW_BY_ID[id] = true; });
const CHANGED_BY_ID = Object.create(null);
(CHANGES.changed || []).forEach((x) => { CHANGED_BY_ID[x.id] = x.facts || []; });

// own reads a key an object holds itself, never one every object inherits,
// so an address such as #agent/constructor finds nothing.
function own(o, k) {
  return o && Object.prototype.hasOwnProperty.call(o, k) ? o[k] : undefined;
}

function sourceName(id) {
  const p = own(PAGE.sources, id);
  return (p && p.name) || id;
}

function sourceFacts(id) {
  return own(PAGE.sources, id) || {};
}

// GATEWAYS are the AI and MCP gateways: agents reach models and tools through
// them, and the gateway can hold them to limits.
const GATEWAYS = ['contextforge', 'litellm'];

function isGateway(id) {
  return GATEWAYS.indexOf(id) >= 0;
}

// PLATFORMS are those where an admin can limit or block the agents they list.
const PLATFORMS = ['agent-365', 'agentforce', 'copilot-studio'];

// TRACE_SOURCES read the traces agents send. Their records hold what an agent was
// seen using, not what it is set up with.
const TRACE_SOURCES = ['jaeger', 'opentelemetry', 'tempo'];

function readsTraces(id) {
  return TRACE_SOURCES.indexOf(id) >= 0;
}

// tracesWord is what such a source reads: the OpenTelemetry one has the log records of
// coding agents too, and of agents that a company built with one.
function tracesWord(id) {
  return id === 'opentelemetry' ? 'telemetry' : 'traces';
}

// throughGateway is true for an agent that a gateway lists.
function throughGateway(a) {
  return (a.sources || []).some(isGateway);
}

// gatewayRecord is what a gateway says of an agent it lists: its own address, the
// team that owns the record, which the source writes after that address, and whether
// the record is turned off. Null when no gateway lists the agent.
function gatewayRecord(obs) {
  const o = obs.find((x) => x.kind === 'agent' && isGateway(x.connector));
  if (!o) return null;
  const e = o.evidence;
  const at = o.fingerprint.slice(('platform:' + e.platform + ':').length, -('/' + e.agent_id).length);
  return { name: sourceName(o.connector), at: at, team: (e.environment || '').slice(at.length + 1), off: e.status === 'disabled' };
}

// displayName is the name of a signature id (a coding agent, a program).
function displayName(id) {
  return own(PAGE.names, id) || id;
}

function notChecked(a, what) {
  return (a.not_checked || []).indexOf(what) >= 0;
}

// unchecked lists the danger factors no source could check for a.
function unchecked(a) {
  return DANGER.filter((f) => notChecked(a, f));
}

// scoreText is the score as the page reads it: "at least 64" when partial,
// "" when there is none.
function scoreText(a) {
  if (a.score == null) return '';
  return (a.score_partial ? 'at least ' : '') + a.score;
}

// scoreBadge draws the score with its band: "at least 64 Medium".
function scoreBadge(a) {
  if (a.score == null) return h('span', { class: 'c3' }, 'No score');
  return h('span', { class: 'score' },
    a.score_partial ? h('span', { class: 'at-least' }, 'at least') : null,
    h('span', { class: 'score-n' }, String(a.score)),
    a.band ? h('span', { class: ['badge', BAND_BADGE[a.band] || 'badge-neutral'] }, BAND[a.band] || a.band) : null);
}

function factorPoints(a, f) {
  const hit = (a.factors || []).find((x) => x.factor === f);
  return hit ? hit.points : 0;
}

function ownerWord(a) {
  if (a.owner && (a.owner.person || a.owner.account)) return a.owner.person || a.owner.account;
  if (a.unowned) return 'No owner';
  return NOT_CHECKED;
}

// stageGood is true for a stage where a control enforces a policy.
function stageGood(a) {
  return a.stage === 'constrained' || a.stage === 'isolated';
}

function stageWord(a) {
  if (a.stage) return STAGE[a.stage] || capital(a.stage);
  return NOT_CHECKED;
}

function actionOf(a) {
  return ACTION[a.action] || null;
}

// otherNames gives the other names of an agent's machines. Sources can name one
// machine differently, and the report shows one name for it, in a.devices.
function otherNames(a) {
  return own(PAGE.device_aliases, a.id) || [];
}

// noMachine is true for an agent that no machine is known to hold: a personal
// agent known from its grants, or an agent known only from a person's use of it.
function noMachine(a) {
  return (a.agent_type === 'personal_agent' || a.agent_type === 'coding_agent') && !(a.devices || []).length && !inProfile(a);
}

// installed is true for a personal agent that a machine holds, such as an AI
// browser or an extension. Any other personal agent is known from the grants it
// was given.
function installed(a) {
  return a.agent_type === 'personal_agent' && ((a.devices || []).length > 0 || inProfile(a));
}

// inProfile is true for an extension in a managed Chrome profile on a machine
// the company does not manage. Its person tells it apart, not a machine.
function inProfile(a) {
  return !(a.devices || []).length && (a.sources || []).join() === 'chrome-enterprise';
}

// ofExtension is true for evidence of an extension in a browser: that it is
// there, or what Chrome Enterprise says about it.
function ofExtension(e) {
  return e.kind === 'browser_extension' || (e.kind === 'platform_record' && e.platform === 'chrome-enterprise');
}

// sensitive is true when the score found the agent reaching sensitive data
// (mail, files, chat messages, MCP servers or cloud services): its
// sensitive_reach factor.
function sensitive(a) {
  return factorPoints(a, 'sensitive_reach') > 0;
}

// ---------------------------------------------------------------- since the last run

function isNew(a) {
  return !!NEW_BY_ID[a.id];
}

// changedFact is one fact of an agent that changed since the last run, or null.
function changedFact(a, fact) {
  return (CHANGED_BY_ID[a.id] || []).find((f) => f.fact === fact) || null;
}

const SET_FACT = {
  tool: ['tool', 'tools'],
  mcp_server: ['MCP server', 'MCP servers'],
  oauth_scope: ['permission', 'permissions'],
  cloud_resource: ['cloud resource', 'cloud resources'],
  host: ['host', 'hosts'],
  credential: ['credential', 'credentials'],
};

// some names the first few of a list and counts the rest.
function some(names, max) {
  const m = max || 3;
  return names.length <= m ? list(names) : names.slice(0, m).join(', ') + ' and ' + (names.length - m) + ' more';
}

function setWords(f, max) {
  const w = SET_FACT[f.fact];
  const part = (names, did) => (names && names.length ? w[names.length === 1 ? 0 : 1] + ' ' + some(names, max) + ' ' + did : '');
  return [part(f.added, 'added'), part(f.removed, 'removed')].filter(Boolean).join(', ');
}

// factValue is a value of a changed fact as the page reads it. Only an owner can have
// none: then nobody was known.
function factValue(fact, v) {
  if (fact === 'band') return BAND[v] || v;
  if (fact === 'stage') return STAGE[v] || v;
  return v || 'not known';
}

// factWords says in one sentence what changed.
function factWords(f) {
  switch (f.fact) {
    case 'owner':
      return (f.now ? 'Owner is now ' + f.now : 'No owner is known now') + ', was ' + factValue('owner', f.was);
    case 'band':
      return 'Score is now ' + factValue('band', f.now) + ', was ' + factValue('band', f.was);
    case 'stage':
      return 'Stage is now ' + factValue('stage', f.now) + ', was ' + factValue('stage', f.was);
    case 'platform':
      return [(f.added || []).length ? 'Now in ' + some(f.added.map(sourceName)) : '',
        (f.removed || []).length ? 'no longer in ' + some(f.removed.map(sourceName)) : ''].filter(Boolean).join(', ');
    default:
      return SET_FACT[f.fact] ? capital(setWords(f)) : '';
  }
}

// Why a source could not say whether an agent it saw before is still there.
const UNSURE = {
  failed: 'failed',
  not_connected: 'is not connected',
  partial: 'was only partly read',
  not_read: 'was not read this time',
  other_place: 'was read in another place',
  no_account: 'does not say which account it read',
  use_only: 'only shows agents while they are used',
  not_named: 'does not name every tool or permission',
  other_version: 'was last read by another version',
  first_read: 'had not been read before',
};

function newBadge(text) {
  return h('span', { class: ['badge', 'badge-new'] }, text || 'New');
}

// ---------------------------------------------------------------- shared parts

// cmdbox draws a command with a button that copies it.
function cmdbox(command) {
  const status = h('span', { class: 'copied', role: 'status', 'aria-live': 'polite' });
  const code = h('code', { class: 'cmd' }, command);
  const btn = h('button', {
    type: 'button', class: ['iconbtn', 'no-print'], 'aria-label': 'Copy the command', title: 'Copy the command',
    on: { click: () => copyText(command, status) },
  }, icon('copy'));
  return h('div', { class: 'cmdbox' }, code, h('span', { class: 'cmdbox-end' }, status, btn));
}

function copyText(text, status) {
  const done = () => {
    status.textContent = 'Copied';
    setTimeout(() => { status.textContent = ''; }, 2000);
  };
  const fallback = () => {
    const ta = h('textarea', { 'aria-hidden': 'true', class: 'sr-only', readonly: true });
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    try {
      if (document.execCommand('copy')) done();
    } finally {
      ta.remove();
    }
  };
  if (navigator.clipboard && window.isSecureContext) {
    navigator.clipboard.writeText(text).then(done, fallback);
  } else {
    fallback();
  }
}

// card draws a card with a title row and a body.
function card(title, opts) {
  const o = opts || {};
  const head = title ? h('div', { class: 'card-h' }, h(o.level || 'h2', { class: 'title' }, title), o.aside || null) : null;
  return h('section', { class: ['card', o.class], 'aria-label': title ? null : o.label }, head, o.body || null);
}

// ---------------------------------------------------------------- the frame

const SCREENS = Object.create(null);
let PRINTING = false;
let firstDraw = true;
let draws = 0;

// signatureAge is never below 0: the data's date can be a day ahead of a run in UTC.
function signatureAge() {
  const tool = REPORT.tool || {};
  const days = daysBetween(tool.signatures, REPORT.reported_at);
  return days == null ? null : Math.max(0, days);
}

function header() {
  const tool = REPORT.tool || {};
  const meta = h('div', { class: 'run-meta' });
  if (PAGE.org) add(meta, h('span', null, PAGE.org));
  if (REPORT.reported_at) add(meta, h('span', null, when(REPORT.reported_at)));
  if (PAGE.run_by && PAGE.machine) add(meta, h('span', null, 'Run by ' + PAGE.run_by + ' on ' + PAGE.machine));
  else if (PAGE.run_by) add(meta, h('span', null, 'Run by ' + PAGE.run_by));
  else if (PAGE.machine) add(meta, h('span', null, 'Run on ' + PAGE.machine));
  if (PSEUDONYMIZED) add(meta, h('span', null, 'Names of people, accounts and machines are stand-ins'));
  const age = signatureAge();
  if (age != null) {
    const stale = age > 120;
    add(meta, h('span', { class: stale ? 'stale' : null },
      stale ? 'Detection data is ' + plural(age, 'day', 'days') + ' old' : 'Signatures ' + plural(age, 'day', 'days') + ' old'));
  } else if (tool.signatures) {
    add(meta, h('span', null, 'Signatures from ' + day(tool.signatures)));
  }
  const themeBtn = h('button', { type: 'button', class: 'iconbtn', on: { click: toggleTheme } }, icon('theme'));
  labelTheme(themeBtn);
  add(meta, themeBtn);

  const tabs = h('nav', { class: 'tabs-ul', 'aria-label': 'Report' },
    tab('overview', 'Overview'),
    tab('agents', 'Agents', AGENTS.length + UNLISTED.length),
    tab('sources', 'Sources', SOURCES.length));

  return h('header', { class: 'frame-h' }, h('div', { class: 'frame-in' },
    h('div', { class: 'brand-row' },
      h('div', { class: 'brand' }, icon('shield', 'logo'), h('span', { class: 'name' }, 'Trustabl Discover'),
        h('span', { class: 'rule', 'aria-hidden': 'true' }), h('span', { class: 'title' }, 'Agent Exposure Report')),
      meta),
    tabs));
}

function tab(name, label, count) {
  return h('a', { class: 'tab', href: '#' + name, 'data-tab': name }, label,
    count != null ? [' ', h('span', { class: 'count' }, String(count))] : null);
}

function labelTheme(btn) {
  const dark = document.documentElement.getAttribute('data-theme') !== 'light';
  const label = dark ? 'Switch to the light theme' : 'Switch to the dark theme';
  btn.setAttribute('aria-label', label);
  btn.setAttribute('title', label);
}

function toggleTheme(ev) {
  const root = document.documentElement;
  root.setAttribute('data-theme', root.getAttribute('data-theme') === 'light' ? 'dark' : 'light');
  labelTheme(ev.currentTarget);
}

function footer() {
  const tool = REPORT.tool || {};
  let made = 'Made by Trustabl Discover' + (tool.version ? ' ' + tool.version : '');
  if (tool.signatures) made += ' with signatures from ' + day(tool.signatures);
  made += '.';
  const push = PAGE.push;
  const at = push && push.to ? ' at ' + push.to : '';
  let where;
  if (!push) {
    where = 'Read-only: nothing in this report left this machine.';
  } else if (push.outcome === 'sent') {
    where = 'This run sent the report to the Trustabl Console' + at + '.';
  } else if (push.outcome === 'failed') {
    where = 'This run tried to send the report to the Trustabl Console' + at + ', and the push failed.';
  } else {
    where = 'This run is sending the report to the Trustabl Console' + at + '.';
  }
  return h('footer', { class: 'frame-f' }, h('div', { class: 'frame-in' },
    h('span', { class: 'hint', id: 'footer-made' }, made + ' ' + where),
    h('span', { class: 'hint' }, 'Open source under Apache-2.0 · github.com/trustabl/shadow-ai')));
}

// route reads the address: #overview, #agents, #sources, #agent/<id>.
function route() {
  let hash = (location.hash || '').replace(/^#/, '');
  // A broken escape in a typed address must not stop the page.
  try { hash = decodeURIComponent(hash); } catch (e) { /* keep it as typed */ }
  const slash = hash.indexOf('/');
  let name = slash < 0 ? hash : hash.slice(0, slash);
  const arg = slash < 0 ? '' : hash.slice(slash + 1);
  if (!SCREENS[name]) name = 'overview';
  draw(name, arg);
}

// draw puts a screen in the main area. A screen returns {title, node, tab, at}. at is
// the id of a heading further down that the address names.
function draw(name, arg) {
  const main = document.getElementById('main');
  const screen = SCREENS[name](arg);
  main.replaceChildren(screen.node);
  // A count of draws, so a check can tell when a new screen is in.
  main.setAttribute('data-draws', String(++draws));
  document.title = (screen.title ? screen.title + ' · ' : '') + 'Agent Exposure Report';
  const current = screen.tab || name;
  document.querySelectorAll('.frame-h .tab').forEach((t) => {
    const on = t.getAttribute('data-tab') === current;
    t.classList.toggle('on', on);
    if (on) t.setAttribute('aria-current', 'page');
    else t.removeAttribute('aria-current');
  });
  const at = screen.at ? document.getElementById(screen.at) : null;
  // The first screen leaves the focus alone, unless the address names a heading.
  if (!PRINTING && (!firstDraw || at && draws === 1)) {
    const top = at || main.querySelector('h1');
    if (top) {
      top.setAttribute('tabindex', '-1');
      top.focus();
    }
    if (at) at.scrollIntoView();
    else window.scrollTo(0, 0);
  }
  firstDraw = false;
}

// redraw draws the current screen again, keeping the focus where it can.
function redraw() {
  const was = firstDraw;
  firstDraw = true;
  route();
  firstDraw = was;
}

function start() {
  const app = document.getElementById('app');
  app.replaceChildren(
    h('a', { class: 'skip', href: '#main' , on: { click: (ev) => { ev.preventDefault(); document.getElementById('main').focus(); } } }, 'Skip to the report'),
    header(),
    h('main', { id: 'main', class: 'frame-in', tabindex: '-1' }),
    footer());
  window.addEventListener('hashchange', route);
  window.addEventListener('beforeprint', () => { PRINTING = true; redraw(); });
  window.addEventListener('afterprint', () => { PRINTING = false; redraw(); });
  route();
}
