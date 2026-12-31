// check.mjs checks the HTML report in headless Chrome, with the network off.
//
//   node scripts/html-check/check.mjs DIR
//
// DIR holds the sample reports TestHTMLSamples writes: full.html (the whole
// fixture org, pushed), local.html (no tool connected), nothing.html
// (nothing read and Okta skipped, in the Docker image), one.html (every tool set up, and the
// caller names one that is untested), agents.html (the coding agents of one
// machine and what each runs with), logs.html (what one of them logs of itself
// on two machines of one name), controls.html and observed.html (agents that a
// policy toolkit holds, or only watches), changed.html (the org a third time, with
// agents that are new, changed and gone) and planted.html (a script planted in an
// agent's name).
// Every screen is drawn in both themes and checked with axe-core against
// WCAG 2.2 AA. The page must make no request, log no error or warning, and
// break no rule of its content security policy. The planted script must
// show as text and never run. In the image, which has no keychain, a source
// that needs a credential or a role must say how it is set up, with no
// command that stores a credential. A source that a flag left out must name the
// flag and never read as not set up. An agent's page must say what holds it, and
// a control that only logs must never read as one that enforces. An agent that
// only the code scan found must not read as one with a known runtime, and an MCP
// server on a machine must name that machine. An agent that only its traces or Agent 365
// show must have a known runtime when they name one. The table and an agent's page must give the
// same reason to propose isolation. That a session ran without asking
// must be on the page of its own agent only. What is new, changed or gone since the
// last run must be listed as such, and what could not be compared must be counted
// apart from it. The page of an agent that an admin controls on its platform must
// name the platform, and must not say that it was built on a registry. The keyboard
// alone must reach an agent and open it. In the agent table, on screen and on paper, every cell must
// hold its own text. Printing draws every agent, and no page loses a text at the
// edge of the paper. It prints one line per file and each problem, and exits 1
// when there is a problem.
//
// It uses the Chrome installed on the machine and downloads nothing.

import { createRequire } from 'node:module';
import { existsSync, readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

const require = createRequire(import.meta.url);
const { chromium } = require('playwright-core');
const axeSource = readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8');

const TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];
const THEMES = ['dark', 'light'];
const FILES = ['full.html', 'local.html', 'agents.html', 'logs.html', 'nothing.html', 'one.html', 'controls.html', 'observed.html', 'changed.html', 'planted.html'];
const TOOLKIT = 'Microsoft Agent Governance Toolkit (AGT)';
const SENT = 'This run sent the report to the Trustabl Console at ';
const LOCAL = 'Read-only: nothing in this report left this machine.';
const SCREEN = { width: 1280, height: 900 };
// An upright A4 page between Chrome's margins, the narrowest common paper.
const PAPER = { width: 718, height: 1045 };

const dir = process.argv[2];
if (!dir) {
  console.error('usage: node check.mjs DIR');
  process.exit(2);
}

const problems = [];
function problem(where, what) {
  problems.push(where + ': ' + what);
}

const browser = await chromium.launch({ channel: 'chrome', headless: true });
try {
  for (const name of FILES) {
    const file = join(dir, name);
    if (!existsSync(file)) {
      problem(name, 'the file is missing');
      continue;
    }
    try {
      const checked = await checkFile(name, pathToFileURL(resolve(file)).href);
      console.log(name + ': ' + checked + ' screens checked');
    } catch (e) {
      problem(name, 'the check stopped: ' + e.message.split('\n')[0]);
    }
  }
} finally {
  await browser.close();
}

for (const p of problems) console.log('problem: ' + p);
console.log(problems.length === 0 ? 'html check: no problems' : 'html check: ' + problems.length + ' problems');
process.exit(problems.length === 0 ? 0 : 1);

// checkFile opens one report and checks every screen of it.
async function checkFile(name, url) {
  const context = await browser.newContext({ viewport: SCREEN, offline: true });
  const page = await context.newPage();
  let where = name;
  page.on('request', (r) => {
    const u = r.url();
    if (!u.startsWith('file:') && !u.startsWith('data:')) problem(where, 'a request to ' + u);
  });
  page.on('console', (m) => {
    if (m.type() === 'error' || m.type() === 'warning') problem(where, 'console ' + m.type() + ': ' + m.text());
  });
  page.on('pageerror', (e) => problem(where, 'script error: ' + e.message));
  await page.addInitScript(() => {
    window.policyBroken = [];
    document.addEventListener('securitypolicyviolation', (e) => {
      window.policyBroken.push(e.violatedDirective + ' ' + e.blockedURI);
    });
  });

  await page.goto(url);
  if (!(await page.evaluate(() => document.getElementById('main') !== null))) {
    problem(name, 'the page did not draw');
    await context.close();
    return 0;
  }
  await page.evaluate(axeSource);
  const data = await page.evaluate(() => JSON.parse(document.getElementById('report-data').textContent));
  const agents = data.report.agents || [];

  const routes = ['overview', 'agents', 'sources'];
  if (name === 'full.html') {
    routes.push('agents/no-owner', 'agents/high', 'agents/sensitive', 'agents/kind:coding_agent', 'agents/stage:not_checked', 'agent/no-such-agent');
  }
  if (name === 'changed.html') routes.push('agents/new', 'agents/changed', 'agents/gone');
  for (const a of agents) routes.push('agent/' + encodeURIComponent(a.id));

  let checked = 0;
  for (const theme of THEMES) {
    await setTheme(page, theme);
    for (const r of routes) {
      where = name + ' #' + r + ' ' + theme;
      await go(page, r);
      await axe(page, where);
      const slip = await page.evaluate(() => (document.body.innerText.match(/\ba (?:mcp|agent)\b|-\d+ days?\b/i) || [])[0]);
      if (slip) problem(where, 'the page says "' + slip + '"');
      checked++;
    }
    if (name === 'full.html') {
      where = name + ' #agents ' + theme + ', a group open';
      // The coding agents, because the page keeps the last filter, and the first
      // page of a longer list may hold no group.
      await go(page, 'agents/kind:coding_agent');
      // A group open: the first one starts open, so open another when
      // there is one. Either way, check the table with a group open.
      const opener = page.locator('main button[aria-expanded="false"]').first();
      if (await opener.count()) {
        await opener.click();
        await axe(page, where);
        // What the pointer is left over would show its hover colour from here on.
        await page.mouse.move(0, 0);
        checked++;
      } else if (!(await page.locator('main button[aria-expanded="true"]').count())) {
        problem(where, 'no group to open');
      }
      where = name + ' #agents ' + theme + ', no match';
      await go(page, 'agents');
      const search = page.locator('main input').first();
      await search.fill('no agent has this name');
      await page.waitForTimeout(50);
      const text = await page.evaluate(() => document.getElementById('main').textContent);
      if (!text.includes('No agents match these filters')) problem(where, 'the empty state is not shown');
      await axe(page, where);
      checked++;
    }
  }

  where = name;
  const footer = await page.evaluate(() => document.querySelector('footer').textContent);
  const want = name === 'full.html' ? SENT : LOCAL;
  if (!footer.includes(want)) problem(where, 'the footer does not say "' + want + '"');

  const broken = await page.evaluate(() => window.policyBroken);
  for (const b of broken) problem(where, 'the content security policy blocked ' + b);

  if (name === 'planted.html') await checkPlanted(page, agents);
  if (name === 'agents.html') await checkCodingAgents(page, name, agents);
  if (name === 'logs.html') await checkSessions(page, name, agents);
  if (name === 'nothing.html') await checkSetup(page, name, data.page.sources || {});
  if (name === 'nothing.html' || name === 'one.html') await checkLeftOut(page, name, data.report.sources, data.page.sources || {});
  if (name === 'controls.html' || name === 'observed.html') await checkControls(page, name, agents);
  if (name === 'controls.html') await checkInCode(page, name, agents);
  if (name === 'local.html') await checkRuntime(context, name, url, agents);
  // A repository that uses an agent framework, with no agent listed in it, a folder with
  // no remote, and an app that people sign in to.
  if (name === 'local.html') await checkSays(page, name, 'overview', '1 repository may hold agents that are not listed: acme/desk (desk.py). The agents of a repository with no usable remote are not listed. 1 app on this machine may be an agent that is not listed: the Claude desktop app.');
  // This run read three folders, of which the report names two. Another read one, which it names.
  if (name === 'local.html') await checkSays(page, name, 'overview', 'and 3 repositories were scanned.');
  if (name === 'controls.html') await checkSays(page, name, 'overview', 'and the repository acme/governed were scanned.');
  // Two agents of the Analyzer, and two that a workflow starts, which have two records each.
  if (name === 'local.html') await checkSays(page, name, 'sources', '4 agents in code and 1 repository that may hold agents.');
  // Those two have one name. Nobody installed them.
  if (name === 'local.html') await checkSays(page, name, 'agents', 'Agent in code · 2 records');
  // The machine scan writes a record for each place it saw an agent in, seven for these three.
  if (name === 'local.html') await checkSays(page, name, 'sources', '1 machine, 3 coding agents, 1 MCP server, 1 installed app that may be an agent (the Claude desktop app)');
  // This one has servers of its own.
  if (name === 'agents.html') await checkSays(page, name, 'overview', 'the Claude desktop app (2 MCP servers).');
  if (name === 'agents.html') await checkSays(page, name, 'sources', 'The Claude desktop app has the MCP servers crm and docs.');
  // Four such apps are not listed, and another source lists a fifth.
  if (name === 'planted.html') await checkSays(page, name, 'overview', '4 apps on this machine may be agents that are not listed, such as the ChatGPT desktop app, Claude Duet and the Grok desktop app.');
  if (name === 'planted.html') await checkSays(page, name, 'sources', '4 installed apps that may be agents (the ChatGPT desktop app, Claude Duet, the Grok desktop app and WorkBuddy), 1 installed app that another source lists as an agent (the Claude desktop app)');
  // The same for the machines in Fleet, of which the overview names each app.
  if (name === 'planted.html') await checkSays(page, name, 'overview', '2 apps on machines in Fleet may be agents that are not listed: the ChatGPT desktop app on 214 machines and WorkBuddy on 1 machine.');
  if (name === 'planted.html') await checkSays(page, name, 'sources', '2 installed apps that may be agents (the ChatGPT desktop app on 214 machines and WorkBuddy on 1 machine) and 1 installed app that another source lists as an agent (the Claude desktop app on 3 machines).');
  // What repositories set up for coding agents: with what the Analyzer found, and of a
  // repository that it did not read. One MCP server counts once for two coding agents.
  if (name === 'local.html') await checkSays(page, name, 'overview', '2 MCP servers are set up for coding agents in acme/support-agents.');
  if (name === 'local.html') await checkSays(page, name, 'sources', 'Claude Code1 skill and 2 MCP servers (docs and tickets).None');
  if (name === 'local.html') await checkSays(page, name, 'sources', 'GitHub Copilot2 MCP servers (docs and tickets).None');
  if (name === 'planted.html') await checkSays(page, name, 'sources', 'codex1 settings file.Not checked');
  if (name === 'planted.html') await checkSays(page, name, 'sources', 'CursorNot all of its MCP servers are known: a settings file was not read in full, or a name cannot be shown.Not checked');
  if (name === 'planted.html') await checkSays(page, name, 'sources', '2 repositories set up a coding agent and are not listed, because the run does not know their names. A repository takes its name from its origin remote.');
  if (name === 'planted.html') await checkSays(page, name, 'overview', 'At least 3 MCP servers are set up for coding agents in acme/shop.');
  if (name === 'planted.html') await checkSays(page, name, 'sources', 'windsurf3 MCP servers (crm, ');
  if (name === 'nothing.html') await checkSays(page, name, 'sources', 'No repository was read in this run.');
  // The commands of a first run name the company's domain, when the run knows it, and are
  // for the shell the command ran in.
  if (name === 'local.html') await checkSays(page, name, 'overview', 'See the rest of corp.test');
  if (name === 'local.html') await checkSays(page, name, 'overview', 'TRUSTABL_A2A_CARDS_HOSTS=agents.corp.test trustabl-discover');
  if (name === 'observed.html') await checkSays(page, name, 'overview', "$env:TRUSTABL_A2A_CARDS_HOSTS = 'HOST'; trustabl-discover");
  if (name === 'nothing.html') await checkSays(page, name, 'agents', 'No agent was found.');
  // The agents are on machines that nobody scanned, so the scan is run there.
  if (name === 'logs.html') await checkSays(page, name, 'overview', 'Run the machine scan on their machines: it finds agents the run did not see. Each machine gets a report of its own.');
  if (name === 'full.html') await checkServerRuntime(page, name, agents);
  if (name === 'full.html') await checkNamedRuntime(page, name, agents);
  if (name === 'full.html') await checkNewGrant(context, page, name, url, agents);
  if (name === 'full.html') await checkIsolationReason(context, name, url, agents);
  if (name === 'full.html') await checkMachineNames(page, name, url, data.page.device_aliases || {});
  if (name === 'full.html') await checkPlatforms(page, name, agents);
  if (name === 'full.html') await checkKeyboard(page, name, url);
  await checkChanges(page, name, url, data);
  if (agents.length) {
    await go(page, 'agents');
    await checkCells(page, name + ' #agents');
    await checkPrint(page, name, agents.length);
  }
  await checkPaper(page, name, routes);
  await context.close();
  return checked;
}

// checkSays: a screen says this.
async function checkSays(page, name, route, want) {
  await go(page, route);
  if (!(await page.evaluate(() => document.getElementById('main').textContent)).includes(want)) problem(name + ' #' + route, 'does not say "' + want + '"');
}

async function setTheme(page, theme) {
  await page.evaluate((t) => {
    if (document.documentElement.getAttribute('data-theme') !== t) {
      document.querySelector('header button[aria-label^="Switch to the"]').click();
    }
  }, theme);
}

// go shows a screen and waits for it to be drawn. The address the page is
// already on fires no hashchange, so it goes to another screen first. A
// screen that is not drawn in time fails the check.
async function go(page, route) {
  if (await page.evaluate((r) => location.hash === '#' + r, route)) {
    await go(page, route === 'sources' ? 'overview' : 'sources');
  }
  const before = await page.evaluate(() => document.getElementById('main').getAttribute('data-draws'));
  await page.evaluate((r) => { location.hash = r; }, route);
  await page.waitForFunction((b) => {
    const d = document.getElementById('main').getAttribute('data-draws');
    return d !== b;
  }, before, { timeout: 15000 });
}

async function axe(page, where) {
  // Colours fade for a moment after a theme switch: check the settled page.
  await page.waitForFunction(() => document.getAnimations().every((a) => !(a instanceof CSSTransition) || a.playState !== 'running'));
  const found = await page.evaluate(async (tags) => {
    const r = await window.axe.run(document, { runOnly: { type: 'tag', values: tags }, resultTypes: ['violations'] });
    return r.violations.map((v) => ({
      id: v.id,
      impact: v.impact,
      help: v.help,
      nodes: v.nodes.slice(0, 3).map((n) => n.target.join(' ')),
      more: Math.max(0, v.nodes.length - 3),
    }));
  }, TAGS);
  for (const v of found) {
    problem(where, v.id + ' (' + v.impact + '): ' + v.help + ', at ' + v.nodes.join(' | ') + (v.more ? ' and ' + v.more + ' more' : ''));
  }
}

// checkPlanted: the planted name shows as text, and its script never runs.
async function checkPlanted(page, agents) {
  const planted = agents.find((a) => (a.name || '').includes('<script>'));
  if (!planted) {
    problem('planted.html', 'no agent holds the planted name');
    return;
  }
  for (const r of ['agents', 'agent/' + encodeURIComponent(planted.id)]) {
    const where = 'planted.html #' + r;
    await go(page, r);
    const seen = await page.evaluate((n) => ({
      ran: window.planted !== undefined,
      shown: document.getElementById('main').textContent.includes(n),
      scripts: document.querySelectorAll('script').length,
      loads: document.querySelectorAll('img, iframe, object, embed, frame').length,
    }), planted.name);
    if (seen.ran) problem(where, 'the planted script ran');
    if (!seen.shown) problem(where, 'the planted name is not shown as text');
    if (seen.scripts !== 2) problem(where, 'the page holds ' + seen.scripts + ' script elements, want 2');
    if (seen.loads !== 0) problem(where, 'the page holds an element that loads');
  }
}

// checkCodingAgents: the page of each coding agent whose parts the scan reads
// shows them, and says what was not read, naming each source once. An agent of
// which only the MCP servers are read names them. One with no MCP server found is
// never said to have none.
async function checkCodingAgents(page, name, agents) {
  const every = ['Skills', 'Subagents', 'Hooks', 'Permission settings'];
  const want = {
    'Claude Code': ['Plugins'],
    Codex: ['Instructions', 'This machine did not read its plugins and its rules'],
    Cursor: ['Plugins', 'This machine did not read its marketplace plugins'],
    'Gemini CLI': ['Plugins', 'Instructions', 'Not in force'],
    'GitHub Copilot': ['Instructions', 'This machine did not read its editor policies'],
  };
  for (const client of Object.keys(want)) {
    const where = name + ' #agent ' + client;
    const a = agents.find((x) => x.name === client);
    if (!a) {
      problem(where, 'not in the report');
      continue;
    }
    await go(page, 'agent/' + encodeURIComponent(a.id));
    const text = await page.evaluate(() => document.querySelector('section.ad-parts').textContent);
    for (const w of every.concat(want[client])) if (!text.includes(w)) problem(where, 'does not say "' + w + '"');
  }
  const bare = agents.filter((x) => x.agent_type === 'coding_agent' && !(x.touches || []).length);
  if (!bare.length) problem(name, 'no coding agent without an MCP server');
  for (const a of bare) {
    await go(page, 'agent/' + encodeURIComponent(a.id));
    const text = await page.evaluate(() => document.getElementById('main').textContent);
    if (!text.includes('does not see every MCP server it can have')) problem(name + ' #agent ' + a.name, 'does not say that an MCP server can be missing');
  }
  // Only the MCP servers of Goose are read. Its page names the server, so what
  // it says was not read must leave the servers out.
  const where = name + ' #agent Goose';
  const goose = agents.find((x) => x.name === 'Goose');
  if (!goose) {
    problem(where, 'not in the report');
    return;
  }
  await go(page, 'agent/' + encodeURIComponent(goose.id));
  const text = await page.evaluate(() => document.getElementById('main').textContent);
  for (const w of ['1 MCP server', 'tickets', 'so its plugins, skills,']) if (!text.includes(w)) problem(where, 'does not say "' + w + '"');
  if (text.includes('Read from its settings')) problem(where, 'says that its settings were read, and that they were not');
}

// checkSessions: Sam and Kim each have a Mac, and both have one name. A session of
// Claude Code ran without asking on Sam's, and only the page of that one says so. That
// Kim's always asked is no proof for the next session.
async function checkSessions(page, name, agents) {
  const off = ['It ran with approvals off (last seen ', 'In a session, last seen '];
  const not = ['shows no session with approvals off'];
  for (const [person, says, never] of [['sam@corp.test', off, not], ['kim@corp.test', not, off]]) {
    const where = name + ' #agent of ' + person;
    const a = agents.find((x) => (x.owner || {}).person === person && (x.devices || []).length);
    if (!a) {
      problem(where, 'not in the report');
      continue;
    }
    await go(page, 'agent/' + encodeURIComponent(a.id));
    const text = await page.evaluate(() => document.getElementById('main').innerText);
    for (const w of ['What its telemetry shows', 'github'].concat(says)) if (!text.includes(w)) problem(where, 'does not say "' + w + '"');
    for (const w of never) if (text.includes(w)) problem(where, 'says "' + w + '"');
  }
  await go(page, 'sources');
  const row = await page.evaluate(() => document.getElementById('main').innerText);
  if (!row.includes('2 coding agents in the telemetry.')) problem(name + ' #sources', 'does not say how many coding agents the log records name');
}

// checkSetup: the image has no keychain, so each source that needs a credential
// or a role says in its own words how it is set up, unless a flag left it out, and
// no screen offers the connect command. None sends the reader on to doctor either: it
// says nothing of a source that it does not find.
async function checkSetup(page, name, sources) {
  const own = Object.keys(sources).filter((id) => sources[id].setup && !sources[id].left_out);
  for (const id of ['cloud-ecs', 'entra', 'slack']) {
    if (!own.includes(id)) problem(name, id + ' does not say how it is set up');
  }
  for (const r of ['sources', 'overview']) {
    const where = name + ' #' + r;
    await go(page, r);
    const text = await page.evaluate(() => document.getElementById('main').textContent);
    for (const id of own) {
      if (r === 'sources' && !text.includes(sources[id].setup)) problem(where, 'does not say how ' + id + ' is set up');
    }
    if (text.includes('trustabl-discover connect')) problem(where, 'offers to store a credential');
    if (/doctor\W* shows what it needs/.test(text)) problem(where, 'a source does not say how it is set up');
  }
}

// checkLeftOut: a source that a flag left out names the flag, and no screen counts
// it among those that are not set up. The one source that one.html read is
// untested, and the page says that it has not run against a real account.
async function checkLeftOut(page, name, entries, sources) {
  const left = Object.keys(sources).filter((id) => sources[id].left_out);
  const ran = entries.filter((s) => ['used', 'partial', 'failed'].includes(s.status));
  const one = name === 'one.html';
  const want = one ? Object.keys(sources).filter((id) => id !== 'slack' && id !== 'code') : ['endpoint', 'okta'];
  if (left.sort().join() !== want.sort().join()) problem(name, 'left out are ' + left.join(', '));
  await go(page, 'sources');
  const rows = await page.evaluate(() => [...document.querySelectorAll('table.ov-st tbody tr')].map((r) => r.innerText));
  for (const id of left) {
    if (id === 'openai-frontier') continue; // it says that there is nothing to connect
    const why = sources[id].left_out;
    const row = rows.find((r) => r.startsWith(sources[id].name + '\n')) || '';
    if (!row.includes(why[0].toUpperCase() + why.slice(1) + '.') || /not set up/i.test(row)) problem(name + ' #sources', 'does not say that ' + id + ' was left out');
  }
  if (!one) return;
  if (ran.length !== 1 || ran[0].tested === 'live') problem(name, 'not one untested source ran');
  await go(page, 'overview');
  const text = await page.evaluate(() => document.getElementById('main').innerText);
  for (const w of ['1 source ran', left.length + ' more were left out and the code scan had no local repository to read', 'left out of this run', 'The one source that ran is Untested: it has not run against a real account yet.']) {
    if (!text.includes(w)) problem(name + ' #overview', 'does not say "' + w + '"');
  }
}

// checkControls: the page of each agent says what its control does, and a
// control that is only observed is nowhere said to enforce anything.
async function checkControls(page, name, agents) {
  for (const strength of [0, 1, 2]) {
    if (!agents.some((a) => (a.control ? a.control.strength : 0) === strength)) problem(name, 'no agent has a control of strength ' + strength);
  }
  for (const a of agents) {
    const where = name + ' #agent ' + a.name;
    await go(page, 'agent/' + encodeURIComponent(a.id));
    const text = await page.evaluate(() => document.getElementById('main').innerText);
    const strength = a.control ? a.control.strength : 0;
    const want = [['No control found in its code'], [TOOLKIT + ', not seen to block a call', 'nothing read shows that it blocks'],
      ['Enforced by ' + TOOLKIT, 'A control already enforces it: ' + TOOLKIT]][strength];
    if (a.agent_type === 'coding_agent') want.push(strength === 2 ? 'one counts as a control' : 'Nothing shows that it blocks a call', 'Its event cannot block a call', 'Control file');
    for (const w of want) if (!text.includes(w)) problem(where, 'does not say "' + w + '"');
    const slip = strength < 2 && text.match(/.*(?:\benforce|as a control).*/i);
    if (slip) problem(where, 'the page says "' + slip[0] + '"');
  }
}

// checkInCode: the code of two agents names all they are given, and what a variable gives the
// other two is not known. Only the pages of the first two say that there is none.
async function checkInCode(page, name, agents) {
  const inPart = 'The scan could not see everything its code gives it.';
  const want = {
    refunds_agent: ['None found in its one tool, refund', 'None found: it uses no MCP server', 'No MCP server.'],
    orders_agent: ['No tool found in the code.', 'None found: it uses no MCP server', 'No MCP server.'],
    search_agent: ['WebSearchTool', 'There can be more. ' + inPart, 'Not checked. ' + inPart],
    mail_agent: ['The scan could not see all its code gives it', 'Not checked. ' + inPart],
  };
  for (const n of Object.keys(want)) {
    const where = name + ' #agent ' + n;
    const a = agents.find((x) => x.name === n);
    if (!a) {
      problem(where, 'not in the report');
      continue;
    }
    await go(page, 'agent/' + encodeURIComponent(a.id));
    const text = await page.evaluate(() => document.getElementById('main').textContent);
    for (const w of want[n]) if (!text.includes(w)) problem(where, 'does not say "' + w + '"');
    const open = a.not_checked.includes('touches') || a.not_checked.includes('sensitive_reach');
    if (open !== text.includes(inPart)) problem(where, open ? 'does not say that there can be more' : 'says that there can be more');
    const slip = open && text.match(/No tool found|No MCP server|None found in its|uses no MCP server/);
    if (slip) problem(where, 'the page says "' + slip[0] + '"');
  }
}

// checkChanges: the overview says what is new, changed and gone since the last run, and
// how many agents could not be told, source by source. Each of the three opens a list
// of those agents and no others, also as the first address that is opened. The page of an
// agent that changed says what changed. A name keeps its contrast while the pointer is on
// it. A run that compared nothing says why.
async function checkChanges(page, name, url, data) {
  const c = data.report.changes;
  const total = (rows, of) => (rows || []).reduce((n, x) => n + x[of], 0);
  const says = async (route, where, words) => {
    await go(page, route);
    const text = await page.evaluate((s) => (document.querySelector(s) || {}).textContent || '', where);
    for (const w of words) if (!text.includes(w)) problem(name + ' #' + route, 'does not say "' + w + '"');
  };
  const since = 'section[aria-labelledby="ov-since-h"]';
  if (c.status !== 'compared') {
    await says('overview', since, [c.status === 'off' ? 'to compare nothing and to keep nothing, with --no-compare' : 'There is nothing to compare with yet.']);
    return;
  }
  for (const what of ['new', 'changed', 'gone', 'not_checked', 'first_read', 'oldest']) if (!(c[what] || []).length) problem(name, 'nothing is under ' + what);
  const unsure = c.not_checked.map((x) => data.page.sources[x.source].name);
  await says('overview', since, [
    c.new.length + ' new', c.changed.length + ' changed', c.gone.length + ' gone',
    total(c.first_read, 'agents') + ' agents are not called new',
    total(c.not_checked, 'agents') + ' agents that earlier runs saw were not checked this time',
    'What changed of ' + total(c.not_checked, 'changes') + ' agent could not be checked',
    'is compared with what it said before',
  ].concat(unsure, c.gone.map((g) => g.name)));
  await setTheme(page, 'light');
  await page.locator(since + ' tbody a').first().hover();
  await axe(page, name + ' #overview light, the pointer on a name');
  await page.mouse.move(0, 0);
  for (const [route, ids] of [['agents/new', c.new], ['agents/changed', c.changed.map((x) => x.id)]]) {
    await go(page, route);
    await checkCells(page, name + ' #' + route);
    const shown = await page.evaluate(() => [...new Set([...document.querySelectorAll('main .agrid a[href^="#agent/"]')].map((a) => a.getAttribute('href')))]);
    const want = ids.map((id) => '#agent/' + encodeURIComponent(id));
    if (shown.sort().join() !== want.sort().join()) problem(name + ' #' + route, 'lists ' + shown.join(', ') + ', want ' + want.join(', '));
  }
  await says('agents/gone', 'section[aria-labelledby="ag-gone-h"]', c.gone.flatMap((g) => [g.name, g.owner || 'Not known']));
  await says('agents/gone', 'section[aria-labelledby="ag-unsure-h"]', unsure);
  for (const a of c.changed) await says('agent/' + encodeURIComponent(a.id), 'main', ['Changed since the last run'].concat(...a.facts.map((f) => (f.added || []).concat(f.removed || []))));
  const first = await page.context().newPage();
  await first.goto(url + '#agents/gone');
  const at = await first.evaluate(() => document.activeElement.id + (scrollY ? '' : ', at the top'));
  if (at !== 'ag-gone-h') problem(name + ' #agents/gone', 'opens with the focus on "' + at + '"');
  await first.close();
}

// checkRuntime: level 3 needs only the code, so the page of an agent that only
// the code scan found says that no runtime is linked, and shows that level as not
// reached. The same agent with a machine in the data says that one is.
async function checkRuntime(context, name, url, agents) {
  const inCode = agents.find((a) => a.agent_type === 'code_agent' && (a.isolation || {}).level === 3 && !(a.devices || []).length);
  if (!inCode) {
    problem(name, 'no agent in code is at level 3 with no machine');
    return;
  }
  for (const [device, want] of [['', 'No runtime is linked to this code'], ['build-host', 'A runtime is linked to this code']]) {
    const page = await context.newPage();
    await page.addInitScript(([id, d]) => {
      const parse = JSON.parse;
      JSON.parse = (text) => {
        const data = parse(text);
        for (const a of (data.report || {}).agents || []) if (d && a.id === id) a.devices = [d];
        return data;
      };
    }, [inCode.id, device]);
    await page.goto(url + '#agent/' + encodeURIComponent(inCode.id));
    const seen = await page.evaluate(() => {
      const colour = (level) => {
        const label = [...document.querySelectorAll('.ad-list .ad-strong2')].find((el) => el.textContent.startsWith(level));
        return label ? getComputedStyle(label).color : level + ' is not shown';
      };
      return { text: document.getElementById('main').textContent, found: colour('L1'), runtime: colour('L2') };
    });
    const where = name + ' #agent ' + inCode.name + (device ? ' on a machine' : '');
    if (!seen.text.includes(want)) problem(where, 'does not say "' + want + '"');
    if ((seen.found === seen.runtime) !== !!device) problem(where, 'level 2 looks ' + (device ? 'as if it was not reached' : 'like a level that was reached'));
    await page.close();
  }
}

// checkNamedRuntime: traces can name what an agent runs in, and Agent 365 what built it. The
// page of an agent that nothing else shows then says so, and otherwise that no runtime is known.
async function checkNamedRuntime(page, name, agents) {
  for (const [type, source, level, want] of [
    ['workload', 'opentelemetry', 2, 'Its telemetry names what it runs in'],
    ['workload', 'opentelemetry', 1, 'No runtime is known.'],
    ['workload', 'jaeger', 2, 'Its traces name what it runs in'],
    ['builder_agent', 'agent-365', 2, 'Its platform record names where it runs'],
    ['builder_agent', 'agent-365', 1, 'No runtime is known.'],
  ]) {
    const a = agents.find((x) => x.agent_type === type && x.sources.join() === source && (x.isolation || {}).level === level);
    if (a) await checkSays(page, name, 'agent/' + encodeURIComponent(a.id), want);
    else problem(name, 'no agent that only ' + source + ' shows is at level ' + level);
  }
}

// checkNewGrant: a grant that was made while the run read is newer than the report. The
// page then counts no days, which would be below 0.
async function checkNewGrant(context, page, name, url, agents) {
  let granted;
  for (const a of agents) {
    await go(page, 'agent/' + encodeURIComponent(a.id));
    if (await page.evaluate(() => /Granted [^.]* before this run/.test(document.getElementById('main').textContent))) {
      granted = a;
      break;
    }
  }
  if (!granted) {
    problem(name, 'no page says how long before the run an agent got its access');
    return;
  }
  const fresh = await context.newPage();
  await fresh.addInitScript(() => {
    const parse = JSON.parse;
    JSON.parse = (text) => {
      const data = parse(text);
      const report = data.report || {};
      for (const o of report.observations || []) {
        if (o.kind === 'grant') o.attributes.granted_at = new Date(Date.parse(report.reported_at) + 60000).toISOString().slice(0, 19) + 'Z';
      }
      return data;
    };
  });
  await fresh.goto(url + '#agent/' + encodeURIComponent(granted.id));
  const text = await fresh.evaluate(() => document.getElementById('main').textContent);
  if (!text.includes('Seen before this run')) problem(name + ' #agent ' + granted.name + ', granted a minute after the run began', 'does not say "Seen before this run"');
  await fresh.close();
}

// checkServerRuntime: the page of an MCP server that a machine holds names the
// machine as its runtime. No platform lists such a server.
async function checkServerRuntime(page, name, agents) {
  const servers = agents.filter((a) => a.agent_type === 'mcp_server' && (a.devices || []).length);
  if (!servers.length) problem(name, 'no MCP server is on a machine');
  for (const a of servers) {
    await go(page, 'agent/' + encodeURIComponent(a.id));
    const text = await page.evaluate(() => document.getElementById('main').textContent);
    if (!text.includes('Found on ' + a.devices[0])) problem(name + ' #agent ' + a.name, 'does not say "Found on ' + a.devices[0] + '"');
  }
}

// checkIsolationReason: isolation is proposed for an agent with no enforcement point, and
// for one that scores 70 or more. The table and the agent's page must give the same one of
// the two, and the page must not also say that there is nothing to isolate. No agent in the
// sample scores that high, so the check raises some scores.
async function checkIsolationReason(context, name, url, agents) {
  const sent = agents.find((a) => a.action === 'propose_isolation' && a.score < 70);
  const used = agents.find((a) => a.agent_type === 'personal_agent' && !a.devices && (a.sources || []).join() === 'onepassword');
  if (!sent || !used) {
    problem(name, 'has no agent under 70 to isolate, or no personal agent that 1Password alone saw');
    return;
  }
  const high = { score: 85, band: 'high' };
  for (const [agent, change, inTable, onPage] of [
    [sent, {}, 'No enforcement point', 'under 70, but Discover knows of no place to control it'],
    [sent, high, 'High score', '85, which is High'],
    // As 1Password lists OpenClaw, which runs on its own, when it names no machine.
    [used, { ...high, layer: 2, action: 'propose_isolation' }, 'High score', '85, which is High'],
  ]) {
    const where = name + ' #agent ' + agent.name + ' at ' + (change.score || agent.score);
    const page = await context.newPage();
    await page.addInitScript(([id, values]) => {
      const parse = JSON.parse;
      JSON.parse = (text) => {
        const data = parse(text);
        for (const a of (data.report || {}).agents || []) if (a.id === id) Object.assign(a, values);
        return data;
      };
    }, [agent.id, change]);
    const own = '#agent/' + encodeURIComponent(agent.id);
    await page.goto(url + '#agents');
    // Printing draws every row, also those of the other pages.
    await page.evaluate(() => window.dispatchEvent(new Event('beforeprint')));
    const row = await page.evaluate((h) => [...document.querySelectorAll('main [role=row]')].filter((r) => r.querySelector('a[href="' + h + '"]')).map((r) => r.textContent).join(), own);
    if (!row.includes('Propose isolation' + inTable)) problem(where, 'the table does not say "' + inTable + '"');
    await page.goto('about:blank');
    await page.goto(url + own);
    const text = await page.evaluate(() => document.getElementById('main').textContent);
    if (!text.includes(onPage)) problem(where, 'does not say "' + onPage + '"');
    if (text.includes('nothing to move into a sandbox')) problem(where, 'also says that there is nothing to move into a sandbox');
    await page.close();
  }
}

// checkPlatforms: an admin controls the agents of these platforms there, so the page of such
// an agent names the platform and says that it is not moved into a sandbox. The first one is
// known only from its Entra agent identity, and the registry lists the second as well. Agent
// 365 and Entra only list agents, so no agent was built on them.
async function checkPlatforms(page, name, agents) {
  for (const [agent, where, line] of [
    ['Invoice reconciler', 'Microsoft Entra', 'Listed in Microsoft Entra'],
    ['Acme Sales Agent', 'Microsoft Agent 365', 'Listed in Microsoft Agent 365'],
    ['Researcher', 'Microsoft Agent 365', 'Listed in Microsoft Agent 365'],
    ['Customer Service Agent', 'Salesforce Agentforce', 'Built on Salesforce Agentforce'],
    ['HR helper', 'Microsoft Agent 365 and Microsoft Copilot Studio', 'Built on Microsoft Copilot Studio'],
  ]) {
    const a = agents.find((x) => x.name === agent);
    if (!a) {
      problem(name, 'has no agent ' + agent);
      continue;
    }
    const own = 'agent/' + encodeURIComponent(a.id);
    await checkSays(page, name, own, line + ', in environment ');
    await checkSays(page, name, own, 'an admin can control it in ' + where + '.');
    await checkSays(page, name, own, 'control it in ' + where + ', not to move it into a sandbox.');
  }
}

// checkKeyboard: from the agent table, the keyboard alone skips to the
// report, reaches an agent and opens it, and every stop is visible.
// A search finds an agent by each name of its machine, not only the one shown.
async function checkMachineNames(page, name, url, aliases) {
  const where = name + ' #agents, search by another machine name';
  const ids = Object.keys(aliases);
  if (!ids.length) problem(where, 'no agent is on a machine with two names');
  // A new load, because the page keeps the last filter.
  await page.goto('about:blank');
  await page.goto(url + '#agents');
  const search = page.locator('main input').first();
  for (const id of ids) {
    await search.fill(aliases[id][0]);
    await page.waitForTimeout(50);
    const found = await page.evaluate((h) => [...document.querySelectorAll('main a')].some((a) => a.getAttribute('href') === h), '#agent/' + encodeURIComponent(id));
    if (!found) problem(where, id + ' is not found by ' + aliases[id][0]);
  }
}

async function checkKeyboard(page, name, url) {
  const where = name + ' keyboard';
  // A new load, so the first Tab starts from the top of the page.
  await page.goto('about:blank');
  await page.goto(url + '#agents');
  await page.keyboard.press('Tab');
  const first = await page.evaluate(() => document.activeElement.textContent);
  if (first !== 'Skip to the report') problem(where, 'the first stop is "' + first + '", not the skip link');
  await page.keyboard.press('Enter');
  const inMain = await page.evaluate(() => document.getElementById('main').contains(document.activeElement));
  if (!inMain) problem(where, 'the skip link does not move to the report');
  let reached = false;
  for (let i = 0; i < 300 && !reached; i++) {
    await page.keyboard.press('Tab');
    const stop = await page.evaluate(() => {
      const el = document.activeElement;
      const box = el.getBoundingClientRect();
      return {
        tag: el.tagName.toLowerCase(),
        label: (el.getAttribute('aria-label') || el.textContent || '').trim().slice(0, 40),
        href: el.getAttribute('href') || '',
        seen: box.width > 0 && box.height > 0 && getComputedStyle(el).visibility !== 'hidden',
      };
    });
    if (stop.tag === 'body') {
      problem(where, 'the focus left the page before it reached an agent');
      return;
    }
    if (!stop.seen) problem(where, 'the focus stopped on a hidden ' + stop.tag + ' "' + stop.label + '"');
    reached = stop.href.startsWith('#agent/');
  }
  if (!reached) {
    problem(where, 'Tab never reached an agent');
    return;
  }
  await page.keyboard.press('Enter');
  await page.waitForFunction(() => location.hash.startsWith('#agent/'));
  await page.waitForTimeout(50);
  const focus = await page.evaluate(() => document.activeElement.tagName.toLowerCase());
  if (focus !== 'h1') problem(where, 'opening an agent puts the focus on ' + focus + ', not its heading');
}

// checkCells: in a table nothing runs out of its cell over the next one, and no
// ordinary word is broken in two. Addresses and names from code may break
// anywhere.
async function checkCells(page, where) {
  const found = await page.evaluate(() => {
    const out = new Set();
    for (const cell of document.querySelectorAll('main .agrid > div, main td, main th')) {
      // Both widths are rounded, so one pixel is no overlap.
      if (cell.scrollWidth > cell.clientWidth + 1) out.add('"' + cell.textContent.slice(0, 60) + '" runs out of its cell');
      const texts = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
      while (texts.nextNode()) {
        const node = texts.currentNode;
        for (const word of node.data.matchAll(/(?<!\S)[A-Za-z]{2,14}(?!\S)/g)) {
          const range = document.createRange();
          range.setStart(node, word.index);
          range.setEnd(node, word.index + word[0].length);
          if (new Set([...range.getClientRects()].map((r) => r.top)).size > 1) out.add('"' + word[0] + '" is broken in two');
        }
      }
    }
    return [...out];
  });
  for (const f of found) problem(where, f);
}

// checkPrint: printing the agent table draws every agent, with no paging, and
// fits the paper. So does the overview's table of what is new, changed and gone.
async function checkPrint(page, name, count) {
  const where = name + ' print';
  await go(page, 'agents');
  await page.setViewportSize(PAPER);
  await page.emulateMedia({ media: 'print' });
  await page.evaluate(() => window.dispatchEvent(new Event('beforeprint')));
  const drawn = await page.evaluate(() => {
    const ids = new Set();
    document.querySelectorAll('main a[href^="#agent/"]').forEach((a) => ids.add(a.getAttribute('href')));
    return ids.size;
  });
  if (drawn !== count) problem(where, drawn + ' of ' + count + ' agents are drawn');
  // The table's frame hides what it cannot hold, so measure the table itself.
  const wider = await page.evaluate(() => {
    const table = document.querySelector('main .ag-table');
    return table.offsetWidth - table.parentElement.clientWidth;
  });
  if (wider > 1) problem(where, 'the agent table is ' + wider + ' pixels wider than the paper');
  await checkCells(page, where);
  await go(page, 'overview');
  const off = await page.evaluate(() => [...document.querySelectorAll('main .ov-cht5 td')].find((c) => c.getBoundingClientRect().right > innerWidth + 1)?.textContent);
  if (off) problem(where + ' #overview', '"' + off.slice(0, 60) + '" runs off the paper');
  await page.evaluate(() => window.dispatchEvent(new Event('afterprint')));
  await page.emulateMedia({ media: 'screen' });
  await page.setViewportSize(SCREEN);
}

// checkPaper: paper does not scroll, so on every page each text must end on the
// sheet and inside the frames around it.
async function checkPaper(page, name, routes) {
  await page.setViewportSize(PAPER);
  await page.emulateMedia({ media: 'print' });
  for (const r of routes) {
    await go(page, r);
    await page.evaluate(() => window.dispatchEvent(new Event('beforeprint')));
    const lost = await page.evaluate((sheet) => {
      const out = new Set();
      const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      while (texts.nextNode()) {
        const text = texts.currentNode;
        if (text.parentElement.closest('.sr-only')) continue;
        const range = document.createRange();
        range.selectNodeContents(text);
        const right = Math.max(...[...range.getClientRects()].map((b) => b.right));
        let edge = sheet;
        for (let el = text.parentElement; el; el = el.parentElement) {
          if (getComputedStyle(el).overflowX !== 'visible') edge = Math.min(edge, el.getBoundingClientRect().right);
        }
        // Widths are not whole pixels, so one more is no loss.
        if (right > edge + 1) out.add(text.data.trim().slice(0, 40));
      }
      return [...out];
    }, PAPER.width);
    const where = name + ' #' + r + ' on paper';
    if (lost.length) problem(where, lost.length + ' texts run off the page, such as "' + lost[0] + '"');
    await checkCells(page, where);
    await page.evaluate(() => window.dispatchEvent(new Event('afterprint')));
  }
  await page.emulateMedia({ media: 'screen' });
  await page.setViewportSize(SCREEN);
}
