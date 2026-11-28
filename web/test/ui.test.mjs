// Tests of the shell and the page modules without a browser: node's own test runner and a
// small stand-in for the DOM (elements, text, attributes, the history, fetch and EventSource).
// Run: node --test web/test/    (tools/webbuild's Go test runs it when node is installed).
// The topic values of data/topics.json are the ones the server's test holds its answer against
// (internal/web/lite TestStatusTopics): the two sides are tested on the same data.
import test from 'node:test';
import assert from 'node:assert/strict';
import { copyFileSync, mkdtempSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { fileURLToPath, pathToFileURL } from 'node:url';
import path from 'node:path';

const web = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = (p) => JSON.parse(readFileSync(path.join(web, p), 'utf8'));
const texts = read('i18n/en.json');
const topics = read('test/data/topics.json');
const tables = read('pages.json');
// Each start of the shell runs on fresh copies of the modules (a module is evaluated once per file).
function copies() {
  const dir = mkdtempSync(path.join(tmpdir(), 'nmb-ui-test-'));
  const out = { shell: path.join(dir, 'shell.mjs') };
  copyFileSync(path.join(web, 'shell', 'shell.js'), out.shell);
  for (const p of tables.pages) {
    out[p.id] = path.join(dir, p.id + '.mjs');
    copyFileSync(path.join(web, 'pages', p.id, 'page.js'), out[p.id]);
  }
  return out;
}

class Element {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.children = [];
    this.parentNode = null;
    this.attrs = new Map();
    this.dataset = {};
    this.className = '';
    this.hidden = false;
    this.text = '';
    this.writes = 0;
  }
  get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }
  set textContent(v) { this.children = []; this.text = String(v); this.writes++; }
  get firstChild() { return this.children[0] || null; }
  get nextSibling() {
    const s = this.parentNode ? this.parentNode.children : [];
    return s[s.indexOf(this) + 1] || null;
  }
  appendChild(c) { return this.insertBefore(c, null); }
  insertBefore(c, ref) {
    if (c.parentNode) c.parentNode.removeChild(c);
    const at = ref ? this.children.indexOf(ref) : this.children.length;
    this.children.splice(at, 0, c);
    c.parentNode = this;
    return c;
  }
  removeChild(c) { this.children.splice(this.children.indexOf(c), 1); c.parentNode = null; return c; }
  replaceChildren() { for (const c of this.children) c.parentNode = null; this.children = []; this.text = ''; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
  hasAttribute(k) { return this.attrs.has(k); }
  removeAttribute(k) { this.attrs.delete(k); }
  get href() { return this.getAttribute('href'); }
  get target() { return this.getAttribute('target') || ''; }
  closest() { return this.tagName === 'A' && this.attrs.has('href') ? this : null; }
  focus() { this.focused = true; }
  addEventListener(name, fn) { this.on = this.on || {}; this.on[name] = fn; }
  all(out = []) { for (const c of this.children) { out.push(c); c.all(out); } return out; }
}

// boot starts the shell at an address and returns what the test looks at.
async function boot(address, session = true) {
  const env = { made: [], pushed: [], fetched: [], posted: [], sources: [], listeners: {}, winListeners: {}, session };
  const byId = { live: new Element('span'), notice: new Element('p'), main: new Element('main'), logout: new Element('button') };
  byId.logout.hidden = true;
  byId.notice.hidden = true;
  const menu = tables.pages.map((p) => { const a = new Element('a'); a.setAttribute('href', p.path); return a; });
  const url = new URL(address, 'http://127.0.0.1:8080');
  const files = copies();
  const manifest = {
    langs: tables.languages.map((l) => l.id),
    texts: '/assets/t.en.shell.json',
    pages: tables.pages.map((p) => ({ id: p.id, path: p.path, title: p.title_key, topics: p.topics, params: p.params,
      module: pathToFileURL(files[p.id]).href, texts: '/assets/t.en.' + p.id + '.json' })),
  };
  globalThis.Element = Element;
  globalThis.location = { get href() { return url.href; }, get pathname() { return url.pathname; }, get search() { return url.search; }, origin: url.origin };
  const moveTo = (to) => { const n = new URL(to, url.href); url.pathname = n.pathname; url.search = n.search; };
  globalThis.history = { pushState(_s, _t, to) { env.pushed.push(to); moveTo(to); }, replaceState(_s, _t, to) { env.replaced = to; moveTo(to); } };
  globalThis.document = {
    documentElement: { dataset: { manifest: JSON.stringify(manifest) } }, title: '', hidden: false,
    createElement(tag) { const e = new Element(tag); env.made.push(e); return e; },
    getElementById: (id) => byId[id],
    querySelectorAll: () => menu,
    addEventListener(name, fn) { env.listeners[name] = fn; },
  };
  globalThis.window = { addEventListener(name, fn) { env.winListeners[name] = fn; } };
  globalThis.fetch = async (u, init) => {
    env.fetched.push(u);
    if (init && init.method === 'POST') {
      env.posted.push({ u, body: init.body ? String(init.body) : '' });
      const answer = env.login ? env.login(u, init) : { status: 204 };
      if (answer.status === 204) env.session = u === '/api/login';
      return { ok: answer.status === 204, status: answer.status, json: async () => answer.body };
    }
    if (u === '/api/session') return env.session ? { ok: true, status: 204 } : { ok: false, status: 401, json: async () => ({ code: 'login_required', key: 'error.login_required' }) };
    if (u.startsWith('/assets/t.')) return { ok: true, json: async () => texts };
    const body = env.api ? env.api(u) : null;
    return body ? { ok: true, json: async () => body } : { ok: false, json: async () => ({ code: 'unavailable', key: 'error.unavailable' }) };
  };
  globalThis.EventSource = class {
    constructor(u) { this.url = u; this.handlers = {}; this.closed = false; env.sources.push(this); }
    addEventListener(name, fn) { this.handlers[name] = fn; }
    close() { this.closed = true; }
    emit(name, value) { this.handlers[name]({ data: typeof value === 'string' ? value : JSON.stringify(value) }); }
  };
  await import(pathToFileURL(files.shell).href);
  Object.assign(env, { byId, menu, url, settle: () => new Promise((r) => setImmediate(() => setImmediate(r))) });
  env.live = () => env.sources[env.sources.length - 1];
  env.click = (a, more = {}) => { const e = { button: 0, target: a, preventDefault() { e.prevented = true; }, ...more }; env.listeners.click(e); return e; };
  for (let i = 0; i < 5; i++) await env.settle();
  return env;
}

const mainText = (env) => env.byId.main.all().map((e) => e.text).filter(Boolean);

test('dashboard: every value of the topics is shown, formatted, through textContent', async () => {
  const env = await boot('/');
  assert.equal(document.title, 'Dashboard – NetworkMeasureBox');
  assert.equal(env.sources.length, 1);
  assert.equal(env.live().url, '/api/stream?topics=line,targets,outage,speed,sys,mem');
  for (const [name, value] of Object.entries(topics)) env.live().emit(name, value);
  const shown = mainText(env);
  for (const want of ['Up', 'since 2026-11-28 13:10:42 UTC', 'Minute starting 2026-11-28 14:02:00 UTC', '192.0.2.1', '198.51.100.2', '2.5 %', '100.0 %',
    '9.46 ms', '40.2 ms', '0.73 ms', 'Target 4', 'no data', 'Last outage: 2026-11-28 13:10:00 UTC, 42 s (all targets lost)', 'Outages today: 2',
    '2026-11-28 13:03:20 UTC', '93.5 Mbit/s', '9.12 Mbit/s', 'OK', '0.0.0-dev', '87ba37700000', '1 h 8 min', '4712 kB', 'yes', 'USB stick',
    '2026-11-28 14:03:05 UTC']) {
    assert.ok(shown.includes(want), `"${want}" is not shown; shown: ${shown.join(' | ')}`);
  }
  assert.equal(env.byId.live.textContent, 'Up');
  assert.equal(env.byId.live.dataset.state, 'up');
  assert.equal(env.byId.notice.hidden, true);
  assert.equal(env.menu[0].getAttribute('aria-current'), 'page');
});

test('updates are made in place: an unchanged value writes nothing, a changed one only its node', async () => {
  const env = await boot('/');
  for (const [name, value] of Object.entries(topics)) env.live().emit(name, value);
  const nodes = env.byId.main.all();
  const writes = () => nodes.reduce((n, e) => n + e.writes, 0);
  const before = writes();
  env.live().emit('targets', topics.targets);
  env.live().emit('line', topics.line);
  assert.equal(writes(), before, 'the same event wrote to the page');
  const changed = structuredClone(topics.targets);
  changed.list[0].lost = 6;
  env.live().emit('targets', changed);
  assert.equal(writes(), before + 2, 'one changed figure (lost and its percentage) must write two cells');
  assert.deepEqual(env.byId.main.all(), nodes, 'the page was rebuilt');
  assert.ok(mainText(env).includes('5.0 %'));
});

test('hostile values are text, never markup; unknown codes are shown as codes', async () => {
  const env = await boot('/');
  const evil = '<img src=x onerror=alert(1)>';
  env.live().emit('targets', { list: [{ n: 1, addr: evil, sent: 1, lost: 0 }] });
  env.live().emit('sys', { state: 'ok', version: evil, store: 'tape' });
  env.live().emit('line', { state: 'wobbly' });
  env.live().emit('outage', { current: { start_ts: 1795874580000, cause: 'new_cause', lost: 3 } });
  env.live().emit('line', 'not json {');
  const shown = mainText(env);
  assert.ok(shown.includes(evil));
  assert.ok(shown.includes('Code: tape') && shown.includes('Code: wobbly'));
  assert.ok(shown.some((s) => s.includes('(Code: new_cause)')));
  const tags = new Set(env.made.map((e) => e.tagName));
  for (const tag of tags) assert.ok(['H1', 'H2', 'P', 'SECTION', 'DIV', 'TABLE', 'THEAD', 'TBODY', 'TR', 'TH', 'TD', 'DL', 'DT', 'DD', 'A', 'SPAN'].includes(tag), tag);
});

test('page addresses: a link changes the page with the History API, loads its module and reopens the one stream', async () => {
  const env = await boot('/?lang=hu');
  env.api = (u) => (u.startsWith('/api/speed/results') ? { rows: [{ id: 7, ts: 1795871000000, status: 'ok', down_bps: 93450000, up_bps: 9120000, ping_us: 8100, server: 'speed.example', trigger: 'scheduled' },
    { id: 6, status: 'failed', reason: 'no_server' }], more: true } : null);
  const first = env.live();
  const e = env.click(env.menu[1]);
  for (let i = 0; i < 5; i++) await env.settle();
  assert.equal(e.prevented, true);
  assert.deepEqual(env.pushed, ['/speed?lang=hu'], 'the address keeps the chosen language');
  assert.equal(document.title, 'Speed tests – NetworkMeasureBox');
  assert.equal(first.closed, true);
  assert.equal(env.live().url, '/api/stream?topics=line,speed');
  assert.equal(env.sources.filter((s) => !s.closed).length, 1, 'more than one stream is open');
  assert.ok(env.fetched.includes('/api/speed/results?limit=20'));
  const shown = mainText(env);
  for (const want of ['2026-11-28 13:03:20 UTC', '93.5 Mbit/s', '8.10 ms', 'speed.example', 'scheduled', 'Failed (no_server)', 'not known', 'Older']) {
    assert.ok(shown.includes(want), `"${want}" is not shown; shown: ${shown.join(' | ')}`);
  }
  const older = env.byId.main.all().find((x) => x.tagName === 'A' && x.text === 'Older');
  assert.equal(older.getAttribute('href'), '/speed?before=6');
  assert.equal(env.byId.main.focused, true);
  // a click with a modifier key, or on a language link, is left to the browser
  assert.equal(env.click(env.menu[2], { ctrlKey: true }).prevented, undefined);
  const lang = new Element('a');
  lang.setAttribute('href', '?lang=de');
  lang.setAttribute('hreflang', 'de');
  assert.equal(env.click(lang).prevented, undefined);
});

test('an unknown address shows the not-found view and opens no stream', async () => {
  const env = await boot('/router/wifi');
  assert.equal(document.title, 'Page not found – NetworkMeasureBox');
  assert.equal(env.sources.length, 0);
  assert.ok(mainText(env).includes('There is no page at this address.'));
  assert.equal(env.byId.main.all().find((x) => x.tagName === 'A').getAttribute('href'), '/');
});

test('a hidden tab closes the stream; a visible one opens one again; a broken stream is said', async () => {
  const env = await boot('/outages');
  env.api = () => ({ store: 'usb', rows: [{ start_ts: 1795874580000, cause: 'all_targets_lost', lost: 9 }, { id: 2, start_ts: 1795871400000, end_ts: 1795871442500, duration_ms: 42500, cause: 'all_targets_lost', end: 'probe_stopped', lost: 340 }] });
  env.live().emit('outage', topics.outage);
  document.hidden = true;
  env.listeners.visibilitychange();
  assert.equal(env.live().closed, true);
  assert.equal(env.sources.length, 1);
  document.hidden = false;
  env.listeners.visibilitychange();
  assert.equal(env.sources.length, 2);
  assert.equal(env.live().url, '/api/stream?topics=line,outage');
  env.live().onerror();
  assert.equal(env.byId.notice.hidden, false);
  assert.equal(env.byId.notice.textContent, texts['shell.stream_lost']);
  assert.equal(env.byId.live.textContent, 'Unknown');
  env.live().emit('line', topics.line);
  assert.equal(env.byId.notice.hidden, true);
  // the outage topic changed: the list is asked for again
  const asked = env.fetched.filter((u) => u === '/api/outages').length;
  env.live().emit('outage', { current: { start_ts: 1795874580000, cause: 'all_targets_lost', lost: 9 }, today: 3 });
  await env.settle();
  assert.equal(env.fetched.filter((u) => u === '/api/outages').length, asked + 1);
  const shown = mainText(env);
  for (const want of ['in progress', '42 s', 'all targets lost, ended because the probe stopped', '340', 'Outages today: 3', 'List stored on: USB stick']) {
    assert.ok(shown.includes(want), `"${want}" is not shown; shown: ${shown.join(' | ')}`);
  }
  env.winListeners.pagehide();
  assert.equal(env.live().closed, true);
});

test('an API refusal is shown with its text', async () => {
  const env = await boot('/speed');
  assert.equal(env.byId.notice.hidden, false);
  assert.equal(env.byId.notice.textContent, texts['error.unavailable']);
});

// package S-01r: the login view

const field = (env, tag) => env.byId.main.all().find((e) => e.tagName === tag);

test('login: without a session the login form is shown and no stream is opened', async () => {
  const env = await boot('/', false);
  assert.equal(env.sources.length, 0);
  assert.equal(document.title, 'Log in – NetworkMeasureBox');
  const input = field(env, 'INPUT');
  assert.equal(input.type, 'password');
  assert.equal(input.autocomplete, 'current-password');
  assert.ok(mainText(env).includes(texts['login.hint_plain_http']));
  assert.equal(env.byId.logout.hidden, true);
});

test('login: a right password posts a form body only and opens the page', async () => {
  const env = await boot('/', false);
  const input = field(env, 'INPUT');
  input.value = 'correct horse battery';
  field(env, 'FORM').on.submit({ preventDefault() {} });
  for (let i = 0; i < 6; i++) await env.settle();
  assert.deepEqual(env.posted, [{ u: '/api/login', body: 'password=correct+horse+battery' }]);
  assert.equal(input.value, '');
  assert.equal(env.sources.length, 1);
  assert.equal(env.byId.logout.hidden, false);
  assert.ok(!env.fetched.some((u) => u.includes('correct')), 'the password is in no address');
});

test('login: a wrong password shows the answer\'s text and keeps the form', async () => {
  const env = await boot('/login', false);
  env.login = () => ({ status: 401, body: { code: 'login_failed', key: 'error.login_failed' } });
  const input = field(env, 'INPUT');
  input.value = 'wrong password 1';
  field(env, 'FORM').on.submit({ preventDefault() {} });
  for (let i = 0; i < 6; i++) await env.settle();
  assert.ok(mainText(env).includes('Wrong password.'));
  assert.equal(input.value, '');
  assert.equal(env.sources.length, 0);
});

test('login: /login with a session goes to the dashboard; logout shows the login', async () => {
  const env = await boot('/login');
  assert.equal(env.replaced, '/');
  assert.equal(env.sources.length, 1);
  env.byId.logout.on.click();
  for (let i = 0; i < 4; i++) await env.settle();
  assert.deepEqual(env.posted.map((p) => p.u), ['/api/logout']);
  assert.equal(env.live().closed, true);
  assert.ok(field(env, 'FORM'));
});

test('login: a 401 of the API shows the login', async () => {
  const env = await boot('/outages');
  env.session = false;
  const before = globalThis.fetch;
  globalThis.fetch = async (u, init) => (u.startsWith('/api/') ? { ok: false, status: 401, json: async () => ({ code: 'login_required', key: 'error.login_required' }) } : before(u, init));
  env.click(env.menu[1]);
  for (let i = 0; i < 6; i++) await env.settle();
  assert.ok(field(env, 'FORM'));
});
