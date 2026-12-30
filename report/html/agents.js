// agents.js: the agent table, its filters and the low-confidence records.
// The filter state lives here, so going to an agent and back keeps it.

const AG_PER_PAGE = 15;
const AG_PRIORITY = { propose_isolation: 3, move_to_constrain: 2, manage_in_trustabl: 1 };
const AG_VIA = { agt: 'a policy toolkit' };
const AG_SEVERITY = { critical: 4, high: 3, medium: 2, low: 1 };
const AG_SIGNIN = /^(openid|profile|email|offline_access|user\.read|users:read|userinfo\.(email|profile)|user:email)$/i;

let agState = null;
let agLastArg = null;
let agRows = null;

// Coming to the agents screen from anywhere but an agent's own page applies
// the filters its address names again, even the same ones as last time.
window.addEventListener('hashchange', (ev) => {
  const from = String(ev.oldURL || '').split('#')[1] || '';
  if (from.indexOf('agent/') !== 0 && from.indexOf('agents') !== 0) agLastArg = null;
});

function agFresh() {
  return { q: '', kind: 'all', stage: 'all', sort: 'high', grouped: true, unowned: false, sens: false, fresh: false, changed: false, bands: {}, action: '', page: 1, open: null };
}

function agUnique(list) {
  return list.filter((v, i) => list.indexOf(v) === i);
}

// agPreset starts from the filters the address names (#agents/<preset>).
function agPreset(arg) {
  const st = agFresh();
  st.open = agState ? agState.open : null;
  const p = (arg || '').trim();
  if (p === 'no-owner') st.unowned = true;
  else if (p === 'high' || p === 'medium' || p === 'low') st.bands[p] = true;
  else if (p === 'sensitive') st.sens = true;
  else if (p === 'new') st.fresh = true;
  else if (p === 'changed') st.changed = true;
  else if (p.indexOf('kind:') === 0) st.kind = p.slice(5);
  else if (p.indexOf('stage:') === 0) st.stage = p.slice(6) === 'not_checked' ? 'nc' : p.slice(6);
  else if (p.indexOf('action:') === 0) st.action = p.slice(7);
  return st;
}

// ---------------------------------------------------------------- the row model

function agWhere(x) {
  const a = x.a;
  if (a.devices && a.devices.length) return a.devices.join(', ');
  if (a.agent_type === 'code_agent') {
    const o = x.obs.find((v) => /^repo:/.test(v.source || ''));
    if (o) {
      const parts = o.source.replace(/^repo:/, '').split('/');
      if (parts.length > 2 && parts[0].indexOf('.') > 0) parts.shift();
      return parts.join('/');
    }
  }
  const names = agUnique((a.sources || []).map(sourceName));
  let where = list(names);
  const o = x.obs.find((v) => v.evidence && (v.evidence.environment || v.evidence.host));
  if (o && !throughGateway(a)) {
    const e = o.evidence;
    if (e.host && !e.environment) {
      where = e.host + (e.port ? ':' + e.port : '');
    } else {
      let env = String(e.environment);
      const colon = env.indexOf(':');
      if (/^\d{8,}:/.test(env) && colon > 0) env = env.slice(colon + 1);
      if (/^default-/.test(env)) env = 'default environment';
      else if (/^[0-9a-f-]{20,}$/i.test(env) || /^[0-9A-Za-z]{15,}$/.test(env) || /^\d{8,}$/.test(env)) env = '';
      if (env && names.length === 1 && env.indexOf('.') < 0 && env.indexOf(':') < 0 && /[a-z]/.test(env)) where += ', ' + env;
      else if (env && env.indexOf(':') >= 0) where = env;
    }
  }
  return where;
}

function agScopeWord(v) {
  const t = String(v).toLowerCase();
  const last = t.split(/[\/:]/).pop();
  if (AG_SIGNIN.test(last) || AG_SIGNIN.test(t)) return 'signin';
  if (/mail/.test(t)) return 'Mail';
  if (/calendar/.test(t)) return 'Calendars';
  if (/history/.test(t)) return 'Channel history';
  if (/channel|chat|message/.test(t)) return 'Channel messages';
  if (/sites|sharepoint/.test(t)) return 'SharePoint sites';
  if (/drive|files/.test(t)) return 'Files';
  if (/mcp/.test(t)) return 'MCP';
  if (/ticket/.test(t)) return 'Tickets';
  return 'other';
}

function agTouches(a) {
  if (notChecked(a, 'touches')) return { text: NOT_CHECKED, quiet: true };
  const t = a.touches || [];
  if (!t.length) {
    if (a.agent_type === 'code_agent') return { text: 'No tools found', quiet: true };
    if (a.agent_type === 'personal_agent') return { text: 'No access found', quiet: true };
    return { text: 'None found', quiet: true };
  }
  const by = {};
  t.forEach((x) => { (by[x.kind] = by[x.kind] || []).push(x.value); });
  const bits = [];
  if (by.mcp_server) bits.push(plural(by.mcp_server.length, 'MCP server', 'MCP servers'));
  if (by.tool) bits.push(plural(by.tool.length, 'tool', 'tools'));
  if (by.oauth_scope) {
    const order = ['Mail', 'Calendars', 'Files', 'SharePoint sites', 'Channel history', 'Channel messages', 'MCP', 'Tickets'];
    const words = agUnique(by.oauth_scope.map(agScopeWord)).sort((p, q) => (order.indexOf(p) < 0 ? 99 : order.indexOf(p)) - (order.indexOf(q) < 0 ? 99 : order.indexOf(q)));
    const named = words.filter((w) => w !== 'signin' && w !== 'other');
    const others = by.oauth_scope.filter((v) => agScopeWord(v) === 'other').length;
    if (!named.length && !others) bits.push('Sign-in only');
    else {
      const shown = named.map((w, i) => (i === 0 || /^(SharePoint|MCP)/.test(w) ? w : w.charAt(0).toLowerCase() + w.slice(1)));
      const other = words.length > 1 ? 'other permission' : 'permission';
      if (others) shown.push(plural(others, other, other + 's'));
      bits.push(shown.join(', '));
    }
  }
  Object.keys(by).forEach((k) => {
    if (k !== 'mcp_server' && k !== 'tool' && k !== 'oauth_scope') bits.push(plural(by[k].length, k.replace(/_/g, ' '), k.replace(/_/g, ' ') + 's'));
  });
  const text = bits.join(', ');
  return { text: text, quiet: text === 'Sign-in only' };
}

function agRisks(a) {
  if (notChecked(a, 'risks')) return { kind: 'nc' };
  const r = a.risks || [];
  if (!r.length) return { kind: 'none' };
  return {
    kind: 'list',
    items: r.map((x) => {
      let text;
      if (x.signal === 'finding') {
        const n = x.sources || 1;
        text = n + ' ' + (x.severity || '') + (n === 1 ? ' finding' : ' findings');
      } else if (x.signal === 'credential_leaked') {
        text = 'Leaked AI key';
      } else {
        text = capital(String(x.signal || 'risk').replace(/_/g, ' '));
      }
      return { text: text.replace('  ', ' '), cls: x.severity === 'medium' || x.severity === 'low' ? 'badge-medium' : 'badge-warning' };
    }),
  };
}

function agStage(a) {
  if (!a.stage || notChecked(a, 'stage')) return { nc: true, word: 'not checked', badge: NOT_CHECKED, note: '' };
  const c = a.control || {};
  let note = '';
  if (a.stage === 'constrained' && c.mechanism) note = 'via ' + (AG_VIA[c.mechanism] || String(c.mechanism).replace(/_/g, ' '));
  else if (a.stage === 'observed') note = 'not seen to block';
  return { nc: false, word: stageWord(a).toLowerCase(), badge: stageWord(a), note: note, good: stageGood(a) };
}

function agOwner(a) {
  const o = a.owner;
  if (o && (o.person || o.account)) {
    const text = o.person || o.account;
    if (o.strength === 'weak') return { kind: 'suggested', text: text, note: 'Suggested owner' };
    if (o.via === 'codeowners') return { kind: 'code', text: text, note: 'From its code' };
    return { kind: 'named', text: text, note: '' };
  }
  if (a.unowned) return { kind: 'none', text: 'No owner', note: '' };
  return { kind: 'nc', text: NOT_CHECKED, note: '' };
}

// goneWhere says where an agent that is gone was.
function goneWhere(g) {
  if (g.devices && g.devices.length) return g.devices.join(', ');
  if (g.repo) return g.repo.replace(/^[^/]*\.[^/]*\//, '');
  return list(g.sources.map(sourceName));
}

// goneFrom says what no longer has an agent: a repo, a machine, or the sources
// that listed it.
function goneFrom(g) {
  if (g.repo) return 'in ' + goneWhere(g);
  if (g.sources.join() === 'endpoint') return 'on ' + goneWhere(g);
  return 'in ' + list(g.sources.map(sourceName));
}

// agDiff says what changed of one fact, under its value.
function agDiff(a, facts) {
  const lines = facts.map((fact) => {
    const f = changedFact(a, fact);
    if (!f) return null;
    return h('div', { class: ['hint', 'ag-diff'] }, SET_FACT[fact] ? capital(setWords(f, 1)) : 'was ' + factValue(fact, f.was));
  }).filter(Boolean);
  return lines.length ? lines : null;
}

function agBuildRows() {
  const mixed = agMixedTests();
  return AGENTS.map((x) => {
    const a = x.a;
    const lvl = a.isolation && typeof a.isolation.level === 'number' ? a.isolation.level : null;
    const row = {
      x: x,
      a: a,
      id: a.id,
      n: a.name || a.id,
      k: kindWord(a.agent_type),
      type: a.agent_type,
      w: agWhere(x),
      on: (a.devices || []).concat(otherNames(a)).join(' '),
      src: Math.max((a.sources || []).length, 1),
      owner: agOwner(a),
      touch: agTouches(a),
      risk: agRisks(a),
      stage: agStage(a),
      iso: lvl,
      nx: a.action || '',
      score: a.score == null ? -1 : a.score,
      band: a.band || '',
      sens: sensitive(a),
      ut: mixed && (a.sources || []).some((id) => sourceTested(id) === 'untested'),
    };
    return row;
  });
}

function sourceTested(id) {
  const s = SOURCES.find((v) => v.id === id);
  return s ? s.tested : '';
}

// agMixedTests is true when some, but not all, of the sources behind the agents were tested.
function agMixedTests() {
  const ids = agUnique([].concat.apply([], AGENTS.map((x) => x.a.sources || [])));
  const un = ids.filter((id) => sourceTested(id) === 'untested').length;
  return un > 0 && un < ids.length;
}

function agIntro() {
  const ids = agUnique([].concat.apply([], AGENTS.map((x) => x.a.sources || [])));
  const un = ids.filter((id) => sourceTested(id) === 'untested').length;
  let tested;
  if (!ids.length) tested = '';
  else if (un === ids.length) tested = ' Scores are Discover’s own, and every source behind them is Untested.';
  else if (un === 0) tested = ' Scores are Discover’s own, and every source behind them was tested live.';
  else tested = ' Scores are Discover’s own, and ' + un + ' of the ' + ids.length + ' sources behind them are Untested.';
  const rest = UNLISTED.length
    ? ' The ' + plural(UNLISTED.length, 'record', 'records') + ' with no id ' + (UNLISTED.length === 1 ? 'is' : 'are') + ' listed under the table.'
    : '';
  return 'One record per agent, joined from every source that saw it, and grouped by tool. “At least” marks a partial score: some of its factors could not be checked.' + tested + rest;
}

// ---------------------------------------------------------------- filter, group, page

function agMatches(r, st) {
  if (st.unowned && r.owner.kind !== 'none') return false;
  if (st.sens && !r.sens) return false;
  if (st.fresh && !isNew(r.a)) return false;
  if (st.changed && !CHANGED_BY_ID[r.id]) return false;
  if ((st.bands.high || st.bands.medium || st.bands.low) && !st.bands[r.band]) return false;
  if (st.kind !== 'all' && r.type !== st.kind) return false;
  if (st.stage !== 'all') {
    if (st.stage === 'nc' ? !r.stage.nc : (r.stage.nc || r.a.stage !== st.stage)) return false;
  }
  if (st.action && r.nx !== st.action) return false;
  const q = st.q.trim().toLowerCase();
  if (q) {
    const hay = (r.n + ' ' + r.w + ' ' + r.owner.text + ' ' + r.k + ' ' + r.on).toLowerCase();
    if (hay.indexOf(q) < 0) return false;
  }
  return true;
}

function agByName(a, b) {
  return a.n.localeCompare(b.n);
}

function agEntries(list, st) {
  let entries = [];
  if (st.grouped) {
    const by = {};
    const order = [];
    list.forEach((r) => {
      const key = r.n + '|' + r.type;
      if (!by[key]) { by[key] = []; order.push(key); }
      by[key].push(r);
    });
    order.forEach((key) => {
      const items = by[key].slice().sort((a, b) => (b.score - a.score) || a.w.localeCompare(b.w));
      entries.push(items.length === 1
        ? { group: false, r: items[0], score: items[0].score, n: items[0].n }
        : { group: true, key: key, items: items, score: items[0].score, n: items[0].n });
    });
  } else {
    entries = list.map((r) => ({ group: false, r: r, score: r.score, n: r.n }));
  }
  // An agent with no score goes last, whichever way the scores run.
  const none = (e) => (e.score < 0 ? 1 : 0);
  entries.sort((a, b) => st.sort === 'name'
    ? (agByName(a, b) || (b.score - a.score))
    : (none(a) - none(b)) || (st.sort === 'low' ? (a.score - b.score) : (b.score - a.score)) || agByName(a, b));
  return entries;
}

// ---------------------------------------------------------------- drawing rows

function agCell(extra, children) {
  return h('div', { role: 'cell', class: ['ac', extra] }, children);
}

function agIsoCell(level, note) {
  if (level == null) return agCell(null, h('span', { class: 'c3' }, NOT_CHECKED));
  const segs = [1, 2, 3, 4, 5].map((i) => h('span', { class: ['seg', i <= level ? 'seg-on' : 'seg-off'] }));
  return agCell(null, [h('span', { class: 'ag-iso' },
    h('span', { class: 'ag-iso-n' }, 'L' + level, h('span', { class: 'sr-only' }, ' of 5')),
    h('span', { class: 'ag-segs', 'aria-hidden': 'true' }, segs)),
  note ? h('div', { class: 'hint' }, note) : null]);
}

function agRiskCell(risk, note) {
  let body;
  if (risk.kind === 'list') body = h('div', { class: 'fills' }, risk.items.map((i) => h('span', { class: ['badge', i.cls] }, i.text)));
  else body = h('span', { class: 'c3' }, risk.kind === 'nc' ? NOT_CHECKED : 'None found');
  return agCell(null, [body, note ? h('div', { class: 'hint' }, note) : null]);
}

function agStageCell(badge, plainText, plainQuiet, note, good) {
  let body;
  if (badge) body = h('span', { class: ['badge', good ? 'badge-success' : 'badge-neutral'] }, badge);
  else body = h('span', { class: plainQuiet ? 'c3' : 'c2' }, plainText);
  return agCell(null, [body, note ? h('div', { class: 'hint' }, note) : null]);
}

// agWhy is the reason for an agent's next step. An agent that scores high can be sent to
// isolation also when it has an enforcement point, and the report does not say
// whether it has one, so the reason is its score.
function agWhy(r) {
  if (r.nx === 'propose_isolation') return r.band === 'high' ? 'High score' : 'No enforcement point';
  return r.nx === 'manage_in_trustabl' ? 'A control already enforces it' : '';
}

function agNextCell(label, strong, why) {
  return agCell(null, [h('span', { class: strong ? 'ag-strong' : null }, label), why ? h('div', { class: 'hint' }, why) : null]);
}

// agBreaks lets a long address break after its @ first, not in mid-word.
function agBreaks(text) {
  const parts = text.split('@');
  return parts.map((p, i) => (i < parts.length - 1 ? [p + '@', h('wbr')] : p));
}

function agNameCell(opts) {
  const line = h('div', { class: 'ag-name' });
  if (opts.toggle) line.appendChild(opts.toggle);
  if (opts.href) line.appendChild(h('a', { href: opts.href, class: opts.child ? null : 'ag-link' }, agBreaks(opts.text)));
  else line.appendChild(h('span', { class: 'ag-link' }, opts.text));
  if (opts.fresh) line.appendChild(newBadge(opts.fresh));
  if (opts.changed) line.appendChild(h('span', { class: ['badge', 'badge-neutral'] }, opts.changed));
  if (opts.ut) line.appendChild(h('span', { class: ['badge', 'badge-neutral'] }, 'Untested'));
  return h('div', { role: 'cell', class: ['ac', opts.child ? 'ag-child-pad' : null] },
    line, h('div', { class: ['hint', 'clip'], title: opts.kw }, opts.kw));
}

function agRowShell(child, id) {
  return h('div', { role: 'row', class: ['agrid', 'ag-row', child ? 'ag-child' : null], id: id });
}

function agOneRow(r, child, id) {
  const apart = noMachine(r.a) || inProfile(r.a);
  const row = agRowShell(child, id);
  const nameText = child ? (apart && r.owner.kind !== 'none' && r.owner.kind !== 'nc' ? r.owner.text : r.w) : r.n;
  const kw = child && !apart ? r.k + ' · ' + r.n : r.k + ' · ' + r.w;
  row.appendChild(agNameCell({ text: nameText, href: '#agent/' + r.id, child: child, ut: r.ut, fresh: isNew(r.a) && 'New', changed: CHANGED_BY_ID[r.id] && 'Changed', kw: kw }));
  row.appendChild(agCell(null, [h('div', { class: 'ag-strong2' }, String(r.src)), h('div', { class: 'hint' }, r.src === 1 ? 'source' : 'sources')]));
  row.appendChild(agCell('ag-owner', [
    h('span', { class: r.owner.kind === 'none' || r.owner.kind === 'nc' ? 'c3' : null }, agBreaks(r.owner.text)),
    r.owner.note ? h('div', { class: 'hint' }, r.owner.note) : null, agDiff(r.a, ['owner'])]));
  row.appendChild(agCell(null, [h('span', { class: r.touch.quiet ? 'c3' : null }, r.touch.text), agDiff(r.a, Object.keys(SET_FACT))]));
  row.appendChild(agRiskCell(r.risk));
  row.appendChild(agCell(null, [scoreBadge(r.a), agDiff(r.a, ['band'])]));
  const staged = changedFact(r.a, 'stage');
  row.appendChild(agStageCell(r.stage.nc ? null : r.stage.badge, NOT_CHECKED, true, [r.stage.note, staged ? 'was ' + factValue('stage', staged.was) : ''].filter(Boolean).join(', '), r.stage.good));
  row.appendChild(agIsoCell(r.iso));
  const act = ACTION[r.nx];
  row.appendChild(act ? agNextCell(act.label, r.nx === 'propose_isolation', agWhy(r)) : agCell('c3', NOT_CHECKED));
  return row;
}

function agGroupRow(e, open, childIds, onToggle) {
  const it = e.items;
  const top = it[0];
  const n = it.length;
  const cnt = (f) => it.filter(f).length;
  // mark says of how many of the group something is true, since a group can be closed.
  const mark = (word, f) => (cnt(f) === n ? word : cnt(f) ? cnt(f) + ' ' + word.toLowerCase() : '');
  const what = it.every((r) => (r.a.devices || []).length || inProfile(r.a)) ? ' installs' : ' records';
  const row = agRowShell(false, null);

  const btn = h('button', {
    type: 'button', class: ['chev', 'no-print'], 'aria-expanded': open ? 'true' : 'false', 'data-key': e.key,
    'aria-label': (open ? 'Hide the ' : 'Show the ') + n + what + ' of ' + top.n,
    'aria-controls': childIds.join(' '),
    on: { click: onToggle },
  }, icon('chevron', open ? 'ic ag-open' : 'ic'));
  row.appendChild(agNameCell({ text: top.n, toggle: btn, ut: it.some((r) => r.ut), fresh: mark('New', (r) => isNew(r.a)), changed: mark('Changed', (r) => !!CHANGED_BY_ID[r.id]), kw: top.k + ' · ' + n + what }));

  const srcs = it.map((r) => r.src);
  const lo = Math.min.apply(null, srcs);
  const hi = Math.max.apply(null, srcs);
  row.appendChild(agCell(null, [h('div', { class: 'ag-strong2' }, lo === hi ? String(lo) : lo + ' to ' + hi), h('div', { class: 'hint' }, hi === 1 ? 'source' : 'sources')]));

  const named = it.filter((r) => r.owner.kind === 'named' || r.owner.kind === 'code').map((r) => r.owner.text);
  const sug = cnt((r) => r.owner.kind === 'suggested');
  const none = cnt((r) => r.owner.kind === 'none');
  const ncO = cnt((r) => r.owner.kind === 'nc');
  let ownerText;
  if (named.length === n) {
    const u = agUnique(named);
    ownerText = u.length <= 2 ? u.join(', ') : u.length + ' people';
  } else {
    const p = [];
    if (named.length) p.push(named.length + ' named');
    if (sug) p.push(sug + ' suggested');
    if (none) p.push(none + ' no owner');
    if (ncO) p.push(ncO + ' not checked');
    ownerText = p.join(', ');
  }
  row.appendChild(agCell('ag-owner', h('span', { class: named.length || sug ? null : 'c3' }, agBreaks(ownerText))));

  const tv = it.map((r) => r.touch.text);
  const tNc = tv.filter((v) => v === NOT_CHECKED).length;
  const tKnown = tv.filter((v) => v !== NOT_CHECKED);
  const tSame = tv.every((v) => v === tv[0]);
  const touchText = tSame ? tv[0] : (tKnown.every((v) => v === tKnown[0]) ? tKnown[0] : 'Varies');
  const quietTouch = it.some((r) => r.touch.text === touchText && r.touch.quiet) || touchText === NOT_CHECKED;
  row.appendChild(agCell(null, [h('span', { class: quietTouch ? 'c3' : null }, touchText), !tSame && tNc > 0 ? h('div', { class: 'hint' }, 'Not checked on ' + tNc) : null]));

  const rNc = cnt((r) => r.risk.kind === 'nc');
  const sevOf = (r) => Math.max.apply(null, [0].concat((r.a.risks || []).map((x) => AG_SEVERITY[x.severity] || 0)));
  const worst = it.filter((r) => r.risk.kind === 'list').reduce((p, q) => (p && sevOf(p) >= sevOf(q) ? p : q), null);
  row.appendChild(agRiskCell(worst ? worst.risk : { kind: rNc ? 'nc' : 'none' }, worst && rNc > 0 ? 'Not checked on ' + rNc : ''));

  row.appendChild(agCell(null, [scoreBadge(top.a), h('div', { class: 'hint' }, 'highest of ' + n)]));

  const stv = it.map((r) => r.stage.word);
  const stSame = stv.every((v) => v === stv[0]);
  const counts = {};
  stv.forEach((v) => { counts[v] = (counts[v] || 0) + 1; });
  const stSummary = Object.keys(counts).map((k) => counts[k] + ' ' + k).join(', ');
  if (stSame && !top.stage.nc) row.appendChild(agStageCell(top.stage.badge, '', false, '', top.stage.good));
  else row.appendChild(agStageCell(null, stSame ? NOT_CHECKED : stSummary, stSame, '', false));

  const isos = it.map((r) => r.iso).filter((v) => v != null);
  const isoNc = n - isos.length;
  row.appendChild(agIsoCell(isos.length ? Math.max.apply(null, isos) : null, isos.length && isoNc ? 'Not checked on ' + isoNc : ''));

  const best = it.slice().sort((a, b) => (AG_PRIORITY[b.nx] || 0) - (AG_PRIORITY[a.nx] || 0))[0].nx;
  const nxCount = cnt((r) => r.nx === best);
  const act = ACTION[best];
  row.appendChild(act ? agNextCell(act.label, best === 'propose_isolation', nxCount < n ? 'on ' + nxCount + ' of ' + n : '') : agCell('c3', NOT_CHECKED));
  return row;
}

// ---------------------------------------------------------------- the low-confidence records

function agUnlistedWhere(o) {
  const e = o.evidence || {};
  const bits = [sourceName(o.connector)];
  if (e.cluster) bits.push('cluster ' + e.cluster);
  const m = /\/([a-z]{2}-[a-z]+-\d)$/.exec(o.source || '');
  if (m) bits.push(m[1]);
  if (e.namespace) bits.push('namespace ' + e.namespace);
  return bits.join(', ');
}

function agUnlistedWorkload(o) {
  const e = o.evidence || {};
  const at = o.attributes || {};
  let t = e.workload || e.path || at.app || at.workload || '';
  const img = /sha256:([0-9a-f]{8})/.exec(e.image || '');
  if (t && img && /^(service|deployment)\//.test(t)) {
    // The image tells two records with the same workload name apart.
    if (UNLISTED.filter((v) => v.name === o.name && (v.evidence || {}).workload === t).length > 1) t += ', image ' + img[1];
  }
  return t || 'Not recorded';
}

// agGoneCard lists the agents that are gone since the last run.
function agGoneCard() {
  if (!GONE.length) return null;
  const or = (value, none) => h('td', null, value || h('span', { class: 'c3' }, none));
  const rows = GONE.map((g) => h('tr', null,
    h('td', { class: 'ag-strong2' }, g.name, h('div', { class: 'hint' }, kindWord(g.agent_type))),
    h('td', null, goneWhere(g)),
    or(g.owner && agBreaks(g.owner), 'Not known'),
    or(BAND[g.band], 'No score'),
    h('td', null, day(g.last_seen)),
    h('td', null, list(g.sources.map(sourceName)))));
  return h('section', { class: 'card', id: 'ag-gone', 'aria-labelledby': 'ag-gone-h' },
    h('div', { class: 'card-h' }, h('h2', { id: 'ag-gone-h', class: 'title' }, 'Gone since the last run'),
      h('span', { class: 'hint' }, plural(GONE.length, 'agent', 'agents'))),
    h('div', { class: ['card-b', 'ag-noid-note'] }, 'Every source that saw these agents before was read in full in this run, and none of them has them any more.'),
    h('div', { class: 'ag-scroll', role: 'region', 'aria-label': 'Agents that are gone', tabindex: '0' },
      h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, ['Agent', 'Where', 'Owner', 'Score', 'Last seen', 'No longer in'].map((t) => h('th', { scope: 'col' }, t)))),
        h('tbody', null, rows))));
}

// agUnsureCard says which sources could not tell whether the agents they saw
// before are still there.
function agUnsureCard() {
  const open = (CHANGES.not_checked || []).filter((x) => x.agents);
  if (!open.length) return null;
  const n = open.reduce((t, x) => t + x.agents, 0);
  return h('section', { class: 'card', 'aria-labelledby': 'ag-unsure-h' },
    h('div', { class: 'card-h' }, h('h2', { id: 'ag-unsure-h', class: 'title' }, 'Seen before, not checked this time'),
      h('span', { class: 'hint' }, plural(n, 'agent', 'agents'))),
    h('div', { class: ['card-b', 'ag-noid-note'] }, 'Earlier runs saw these agents, and this run could not tell whether they are still there. They are not in the table above, and they do not count as gone.'),
    h('div', { class: 'ag-scroll', role: 'region', 'aria-label': 'Sources that could not tell', tabindex: '0' },
      h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, ['Source', 'Why', 'Agents'].map((t) => h('th', { scope: 'col' }, t)))),
        h('tbody', null, open.map((x) => h('tr', null, h('td', { class: 'ag-strong2' }, sourceName(x.source)), h('td', null, capital(UNSURE[x.why])), h('td', null, String(x.agents))))))));
}

function agUnlistedCard() {
  if (!UNLISTED.length) return null;
  const rows = UNLISTED.map((o) => h('tr', null,
    h('td', { class: 'ag-strong' }, o.name || 'Unnamed'),
    h('td', null, kindWord(o.agent_type)),
    h('td', { class: 'c2' }, agUnlistedWhere(o)),
    h('td', { class: 'mono ag-work' }, agUnlistedWorkload(o))));
  return h('section', { class: 'card', 'aria-labelledby': 'ag-noid-h' },
    h('div', { class: 'card-h' }, h('h2', { id: 'ag-noid-h', class: 'title' }, 'Low confidence, no id'),
      h('span', { class: 'hint' }, plural(UNLISTED.length, 'record', 'records') + ', with no score')),
    h('div', { class: ['card-b', 'ag-noid-note'] }, 'These records look like agents, but no source gave them a key that is strong enough to follow from run to run, so they have no score. They stay in the report so that nothing is dropped.'),
    h('div', { class: 'ag-scroll', role: 'region', 'aria-label': 'Records with no id', tabindex: '0' },
      h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, ['Name', 'Kind', 'Where', 'Workload'].map((t) => h('th', { scope: 'col' }, t)))),
        h('tbody', null, rows))));
}

// ---------------------------------------------------------------- the screen

function agScreen(arg) {
  if (!agRows) agRows = agBuildRows();
  if (!agState) agState = agPreset('');
  if (arg !== agLastArg) {
    if (arg) agState = agPreset(arg);
    agLastArg = arg;
  }
  const st = agState;
  const ROWS = agRows;

  if (!st.open) {
    // As the board shows: the first tool with several records starts open.
    st.open = {};
    const first = agEntries(ROWS.filter((r) => agMatches(r, st)), st).find((e) => e.group);
    if (first) st.open[first.key] = true;
  }

  // controls
  const search = h('input', {
    id: 'agent-search', class: 'input ag-search', type: 'search', value: st.q,
    placeholder: 'Search agents, people, machines, repositories',
    on: { input: (ev) => { st.q = ev.target.value; st.page = 1; render(); } },
  });
  search.value = st.q;

  const kinds = KIND_ORDER.slice();
  ROWS.forEach((r) => { if (r.type && kinds.indexOf(r.type) < 0) kinds.push(r.type); });
  if (st.kind !== 'all' && kinds.indexOf(st.kind) < 0) kinds.push(st.kind);
  const kindSel = h('select', { class: ['input', 'ag-sel'], on: { change: (ev) => { st.kind = ev.target.value; st.page = 1; render(); } } },
    h('option', { value: 'all' }, 'All kinds'),
    kinds.map((k) => h('option', { value: k }, kindWord(k, true))));
  const stageSel = h('select', { class: ['input', 'ag-sel'], on: { change: (ev) => { st.stage = ev.target.value; st.page = 1; render(); } } },
    h('option', { value: 'all' }, 'Any stage'),
    h('option', { value: 'unconstrained' }, 'Unconstrained'),
    h('option', { value: 'observed' }, 'Observed'),
    h('option', { value: 'constrained' }, 'Constrained'),
    h('option', { value: 'isolated' }, 'Isolated'),
    h('option', { value: 'nc' }, NOT_CHECKED));
  const sortSel = h('select', { class: ['input', 'ag-sel'], on: { change: (ev) => { st.sort = ev.target.value; st.page = 1; render(); } } },
    h('option', { value: 'high' }, 'Highest score first'),
    h('option', { value: 'low' }, 'Lowest score first'),
    h('option', { value: 'name' }, 'Name, A to Z'));

  const press = (btn, on) => btn.setAttribute('aria-pressed', on ? 'true' : 'false');
  const groupBtn = h('button', { type: 'button', class: ['btn', 'btn-sm', 'btn-ghost'], 'aria-pressed': 'true', on: { click: () => { st.grouped = !st.grouped; st.page = 1; render(); } } }, 'Group by tool');

  const since = COMPARED ? [
    { label: 'New', on: () => st.fresh, count: (r) => isNew(r.a), flip: () => { st.fresh = !st.fresh; } },
    { label: 'Changed', on: () => st.changed, count: (r) => !!CHANGED_BY_ID[r.id], flip: () => { st.changed = !st.changed; } },
  ] : [];
  const chipDefs = since.concat([
    { label: 'No owner', on: () => st.unowned, count: (r) => r.owner.kind === 'none', flip: () => { st.unowned = !st.unowned; } },
    { label: 'High', on: () => !!st.bands.high, count: (r) => r.band === 'high', flip: () => { st.bands.high = !st.bands.high; } },
    { label: 'Medium', on: () => !!st.bands.medium, count: (r) => r.band === 'medium', flip: () => { st.bands.medium = !st.bands.medium; } },
    { label: 'Low', on: () => !!st.bands.low, count: (r) => r.band === 'low', flip: () => { st.bands.low = !st.bands.low; } },
    { label: 'Reaches sensitive data', on: () => st.sens, count: (r) => r.sens, flip: () => { st.sens = !st.sens; } },
  ]);
  const chips = chipDefs.map((c) => {
    const b = h('button', { type: 'button', class: ['btn', 'btn-sm', 'btn-ghost'], 'aria-pressed': 'false', on: { click: () => { c.flip(); st.page = 1; render(); } } },
      c.label, ' ', h('span', { class: 'count' }, String(ROWS.filter(c.count).length)));
    c.btn = b;
    return b;
  });
  const actionChip = h('button', { type: 'button', class: ['btn', 'btn-sm', 'btn-ghost'], 'aria-pressed': 'true', on: { click: () => { st.action = ''; st.page = 1; render(); } } });

  // the table
  const body = h('div', { role: 'rowgroup' });
  const emptyBox = h('div', { class: 'ag-empty' }, ROWS.length ? [
    h('span', { class: 'ag-strong' }, 'No agents match these filters'),
    h('button', { type: 'button', class: ['btn', 'btn-sm', 'btn-secondary'], on: { click: clear } }, 'Clear filters'),
  ] : [h('span', { class: 'ag-strong' }, 'No agent was found.'), h('span', null, ovMaybe())]);
  const status = h('span', { class: 'ag-range', role: 'status', 'aria-live': 'polite' });
  const pageText = h('span', { class: 'ag-page' });
  const prev = h('button', { type: 'button', class: ['btn', 'btn-sm', 'btn-ghost', 'ag-pg'], on: { click: () => { if (st.page > 1) { st.page--; render(); } } } }, 'Previous');
  const next = h('button', { type: 'button', class: ['btn', 'btn-sm', 'btn-ghost', 'ag-pg'], on: { click: () => { if (!next.lastPage) { st.page++; render(); } } } }, 'Next');
  const pager = h('div', { class: ['ag-pager', 'no-print'] }, pageText, prev, next);

  function head(t, on) {
    return h('div', { role: 'columnheader', class: ['ah', on ? 'ag-on' : null] }, t);
  }
  const table = h('div', { role: 'table', 'aria-label': 'Agents', class: 'ag-table' },
    h('div', { role: 'rowgroup' },
      h('div', { role: 'row', class: ['agrid', 'ag-head'] },
        ['Agent', 'Found', 'Owner', 'Touches', 'Risks', 'Score', 'Stage', 'Isolation ready', 'Next step'].map((t) => head(t, t === 'Score')))),
    body);

  function clear() {
    const keep = st.open;
    Object.assign(st, agFresh());
    st.open = keep;
    search.value = '';
    render();
    search.focus();
  }

  function render() {
    const list = ROWS.filter((r) => agMatches(r, st));
    const entries = agEntries(list, st);
    const pages = PRINTING ? 1 : Math.max(1, Math.ceil(entries.length / AG_PER_PAGE));
    // Printing draws every row and leaves the page the reader was on alone.
    if (!PRINTING) st.page = Math.min(Math.max(st.page, 1), pages);
    const start = PRINTING ? 0 : (st.page - 1) * AG_PER_PAGE;
    const slice = PRINTING ? entries : entries.slice(start, start + AG_PER_PAGE);

    const keyHad = document.activeElement && document.activeElement.getAttribute ? document.activeElement.getAttribute('data-key') : null;
    const rows = [];
    slice.forEach((e, ei) => {
      if (!e.group) { rows.push(agOneRow(e.r, false, null)); return; }
      const open = PRINTING || !!st.open[e.key];
      const ids = e.items.map((r, i) => 'ag-' + (start + ei) + '-' + i);
      rows.push(agGroupRow(e, open, ids, () => { st.open[e.key] = !st.open[e.key]; render(); }));
      if (open) e.items.forEach((r, i) => rows.push(agOneRow(r, true, ids[i])));
    });
    body.replaceChildren.apply(body, rows);
    if (keyHad) {
      const again = body.querySelector('button[data-key]');
      const all = body.querySelectorAll('button[data-key]');
      for (let i = 0; i < all.length; i++) if (all[i].getAttribute('data-key') === keyHad) { all[i].focus(); break; }
      void again;
    }

    emptyBox.hidden = entries.length > 0;
    table.hidden = entries.length === 0;

    const noun = st.grouped ? 'rows' : 'agents';
    const tail = st.grouped ? ' (' + plural(list.length, 'agent', 'agents') + ', grouped by tool)' : '';
    status.textContent = entries.length === 0
      ? (ROWS.length ? 'No agents match' : 'No agents')
      : 'Showing ' + (start + 1) + ' to ' + (start + slice.length) + ' of ' + entries.length + ' ' + noun + tail;
    pageText.textContent = 'Page ' + st.page + ' of ' + pages;
    const atFirst = st.page <= 1;
    const atLast = st.page >= pages;
    next.lastPage = atLast;
    prev.setAttribute('aria-disabled', atFirst ? 'true' : 'false');
    next.setAttribute('aria-disabled', atLast ? 'true' : 'false');
    pager.hidden = PRINTING;

    search.value = st.q;
    kindSel.value = st.kind;
    stageSel.value = st.stage;
    sortSel.value = st.sort;
    press(groupBtn, st.grouped);
    chipDefs.forEach((c) => press(c.btn, c.on()));
    const act = ACTION[st.action];
    actionChip.hidden = !st.action;
    actionChip.replaceChildren('Next step: ' + (act ? act.label : st.action), ' ', h('span', { class: 'sr-only' }, '(on, press to remove)'));
  }

  const head1 = h('section', { class: 'ag-head-block' },
    h('h1', null, 'Agents'),
    h('p', { class: 'ag-intro' }, agIntro()));

  const filters = h('section', { class: ['ag-filters', 'no-print'], 'aria-label': 'Filters' },
    h('div', { class: 'ag-bar' },
      h('div', { class: 'ag-searchbox' },
        h('label', { for: 'agent-search', class: 'sr-only' }, 'Search agents'),
        icon('search', 'ic ag-search-ic'), search),
      h('label', { class: 'ag-lab' }, 'Kind', kindSel),
      h('label', { class: 'ag-lab' }, 'Stage', stageSel),
      h('label', { class: 'ag-lab' }, 'Sort', sortSel),
      groupBtn),
    h('div', { class: 'ag-chips' }, chips, actionChip));

  const tableCard = h('section', { class: 'tbl-wrap', 'aria-label': 'Agents' },
    h('div', { class: 'ag-scroll', role: 'region', 'aria-label': 'Agents table, scrolls sideways', tabindex: '0' }, table),
    emptyBox,
    h('div', { class: 'ag-foot' }, status, pager));

  render();
  return {
    title: 'Agents',
    tab: 'agents',
    at: arg === 'gone' ? 'ag-gone-h' : '',
    node: h('div', { class: 'ag-screen' }, head1, filters, tableCard, agGoneCard(), agUnsureCard(), agUnlistedCard()),
  };
}

SCREENS.agents = agScreen;
