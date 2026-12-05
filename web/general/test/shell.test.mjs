// Tests of the general build's shell and page modules (package U-01-1) without a browser: node's
// own test runner and a small stand-in for the DOM, fetch and EventSource. The fake box answers
// as S-01g does (session answer, JSON error body, CSRF header) and, when asked, without the
// stream route (S-01g-3 not merged), so the polling fallback is tested too.
// Run: node --test web/general/test/
import test from 'node:test';
import assert from 'node:assert/strict';
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { fileURLToPath, pathToFileURL } from 'node:url';
import path from 'node:path';

const web = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const read = (p) => JSON.parse(readFileSync(p, 'utf8'));
const texts = read(path.join(web, 'i18n/en.json'));
const status = read(path.join(web, 'test/data/status.json'));
const tables = read(path.join(web, 'pages.json'));
const CSRF = 'c'.repeat(43);

function copies() {
  const dir = mkdtempSync(path.join(tmpdir(), 'nmb-gui-test-'));
  const out = { shell: path.join(dir, 'shell.mjs') };
  writeFileSync(out.shell, readFileSync(path.join(web, 'shell', 'ui.js'), 'utf8') + '\n' + readFileSync(path.join(web, 'shell', 'shell.js'), 'utf8'));
  for (const p of tables.pages) {
    out[p.id] = path.join(dir, p.id + '.mjs');
    copyFileSync(path.join(web, 'pages', p.id, 'page.js'), out[p.id]);
  }
  return out;
}

class Element {
  static sinks = [];
  constructor(tag) {
    Object.assign(this, { tagName: tag.toUpperCase(), children: [], parentNode: null, attrs: new Map(), dataset: {}, className: '', hidden: false, text: '', writes: 0, value: '' });
  }
  get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }
  set textContent(v) { this.children = []; this.text = String(v); this.writes++; }
  get firstChild() { return this.children[0] || null; }
  get nextSibling() { const s = this.parentNode ? this.parentNode.children : []; return s[s.indexOf(this) + 1] || null; }
  appendChild(c) { return this.insertBefore(c, null); }
  append(...cs) { for (const c of cs) this.appendChild(c); }
  insertBefore(c, ref) {
    if (c.parentNode) c.parentNode.removeChild(c);
    this.children.splice(ref ? this.children.indexOf(ref) : this.children.length, 0, c);
    c.parentNode = this;
    return c;
  }
  removeChild(c) { this.children.splice(this.children.indexOf(c), 1); c.parentNode = null; return c; }
  replaceChildren(...cs) { for (const c of this.children) c.parentNode = null; this.children = []; this.text = ''; for (const c of cs) this.appendChild(c); }
  setAttribute(k, v) { this.attrs.set(k, String(v)); }
  getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
  hasAttribute(k) { return this.attrs.has(k); }
  removeAttribute(k) { this.attrs.delete(k); }
  get href() { return this.getAttribute('href'); }
  get target() { return this.getAttribute('target') || ''; }
  closest(sel) {
    for (let e = this; e; e = e.parentNode) if (sel.startsWith('a') ? e.tagName === 'A' && e.attrs.has('href') : e.tagName === sel.toUpperCase()) return e;
    return null;
  }
  focus() { this.focused = true; }
  addEventListener(name, fn) { this.on = this.on || {}; this.on[name] = fn; }
  set innerHTML(v) { Element.sinks.push(String(v)); }
  get innerHTML() { return ''; }
  all(out = []) { for (const c of this.children) { out.push(c); c.all(out); } return out; }
}

const json = (status, body) => ({ ok: status >= 200 && status < 300, status, json: async () => body });
const refusal = (status, code, more = {}) => json(status, { error: { code, key: 'api.error.' + code, ...more } });

// boot starts the shell at an address against a fake S-01g box; box.* change how it answers.
async function boot(address, box = {}) {
  const env = { made: [], pushed: [], fetched: [], posts: [], sources: [], listeners: {},
    box: { session: true, mustChange: false, stream: true, ...box } };
  const byId = { live: new Element('span'), notice: new Element('p'), main: new Element('main'), logout: new Element('button'),
    menu: new Element('nav'), navtoggle: new Element('button'), toasts: new Element('div'), busy: new Element('div'),
    boxname: new Element('span'), mode: new Element('span'), theme: box.themeLink ? { disabled: true, href: '' } : undefined };
  byId.busy.hidden = true;
  byId.logout.hidden = true;
  byId.notice.hidden = true;
  const menu = tables.pages.map((p) => { const a = new Element('a'); a.setAttribute('href', p.path); byId.menu.appendChild(a); return a; });
  const url = new URL(address, 'http://127.0.0.1:8080');
  const files = copies();
  const manifest = { langs: tables.languages.map((l) => l.id), texts: '/assets/t.en.shell.json',
    pages: tables.pages.map((p) => ({ id: p.id, path: p.path, title: p.title_key, topics: p.topics, params: p.params,
      module: pathToFileURL(files[p.id]).href, texts: '/assets/t.en.' + p.id + '.json' })) };
  globalThis.Element = Element;
  globalThis.location = { get href() { return url.href; }, get pathname() { return url.pathname; }, get search() { return url.search; }, origin: url.origin };
  const moveTo = (to) => { const n = new URL(to, url.href); url.pathname = n.pathname; url.search = n.search; };
  globalThis.history = { pushState(_s, _t, to) { env.pushed.push(to); moveTo(to); }, replaceState(_s, _t, to) { moveTo(to); } };
  globalThis.document = {
    documentElement: { dataset: { manifest: JSON.stringify(manifest) }, classList: (() => { const c = new Set(); return { add: (x) => c.add(x), remove: (x) => c.delete(x), contains: (x) => c.has(x), all: c }; })() }, title: '', hidden: false,
    createElement(tag) { const e = new Element(tag); env.made.push(e); return e; },
    getElementById: (id) => byId[id], querySelectorAll: () => menu, body: new Element('body'),
    addEventListener(name, fn, capture) { env.listeners[name + (capture ? ':capture' : '')] = fn; },
  };
  env.confirms = [];
  globalThis.window = { addEventListener(name, fn) { env.win = env.win || {}; env.win[name] = fn; },
    confirm(q) { env.confirms.push(q); return env.box.confirm === true; },
    matchMedia: () => ({ matches: env.box.wide === true }) };
  globalThis.fetch = async (u, init = {}) => {
    env.fetched.push(u);
    const b = env.box;
    if (b.broken && !u.startsWith('/assets/')) return json(500, { error: '<b>x</b>' });
    if (init.method === 'POST') {
      env.posts.push({ u, headers: init.headers || {}, body: init.body === undefined ? undefined : JSON.parse(init.body) });
      if (b.post) { const a = b.post(u, JSON.parse(init.body)); if (a) return a; }
      if (u === '/api/auth/login') {
        const body = JSON.parse(init.body);
        if (body.password !== 'right-password') return refusal(401, 'bad_credentials');
        b.session = true;
        return json(200, { user: 'admin', role: 'owner', csrf: CSRF, idle_timeout_s: 1800 });
      }
      if ((init.headers || {})['X-NMB-CSRF'] !== CSRF) return refusal(403, 'csrf');
      if (u === '/api/auth/logout') { b.session = false; return json(200, {}); }
      return json(202, {});
    }
    if (u === '/api/auth/session') {
      return json(200, b.session ? { authenticated: true, user: 'admin', role: 'owner', csrf: CSRF, idle_timeout_s: 1800, must_change_password: b.mustChange }
        : { authenticated: false, first_start_open: false });
    }
    if (u.startsWith('/assets/t.')) return json(200, texts);
    if (!b.session) return refusal(401, 'unauthenticated');
    const body = b.api ? b.api(u) : null;
    if (body && body.res) return body.res;
    return body ? json(200, body) : refusal(404, 'not_found');
  };
  globalThis.EventSource = class {
    constructor(u) { Object.assign(this, { url: u, handlers: {}, closed: false, readyState: 0 }); env.sources.push(this); }
    addEventListener(name, fn) { this.handlers[name] = fn; }
    close() { this.closed = true; this.readyState = 2; }
    emit(name, value) { this.handlers[name]({ data: typeof value === 'string' ? value : JSON.stringify(value) }); }
    refuse() { this.readyState = 2; this.onerror({}); }
  };
  await import(pathToFileURL(files.shell).href);
  Object.assign(env, { byId, menu, url, settle: async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); } });
  env.live = () => env.sources[env.sources.length - 1];
  env.inputs = () => byId.main.all().filter((e) => e.tagName === 'INPUT');
  env.submit = () => byId.main.all().find((e) => e.tagName === 'FORM').on.submit({ preventDefault() {} });
  await env.settle();
  return env;
}

const mainText = (env) => env.byId.main.all().map((e) => e.text).filter(Boolean);

test('login: user name and password go as JSON to /api/auth/login, no CSRF header; the page then opens', async () => {
  const env = await boot('/speed', { session: false });
  assert.equal(env.sources.length, 0, 'a stream without a session');
  const [user, pw] = env.inputs();
  assert.equal(user.value, 'admin');
  assert.equal(pw.type, 'password');
  pw.value = 'right-password';
  env.submit();
  await env.settle();
  const p = env.posts[0];
  assert.equal(p.u, '/api/auth/login');
  assert.deepEqual(p.body, { username: 'admin', password: 'right-password' });
  assert.equal(p.headers['Content-Type'], 'application/json');
  assert.equal('X-NMB-CSRF' in p.headers, false);
  assert.equal(pw.value, '', 'the password stays in the field');
  assert.equal(document.title, 'Speed tests – NetworkMeasureBox', 'the address named in the login is opened');
  assert.equal(env.byId.logout.hidden, false);
});

test('login: a refusal shows the text of its error code and keeps the form', async () => {
  const env = await boot('/', { session: false });
  env.inputs()[1].value = 'wrong-password';
  env.submit();
  await env.settle();
  assert.ok(mainText(env).includes('Wrong user name or password.'));
  env.box.post = () => refusal(409, 'not_configured');
  env.submit();
  await env.settle();
  assert.ok(mainText(env).some((s) => s.startsWith('No password is set on the box.')));
});

test('every POST carries the CSRF token of the session answer and a JSON body', async () => {
  const env = await boot('/speed');
  env.live().emit('status', status);
  const start = env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.text === 'Start a test now');
  start.on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/speedtest');
  assert.ok(p, 'no start posted');
  assert.equal(p.headers['X-NMB-CSRF'], CSRF);
  assert.deepEqual(p.body, {});
  assert.equal(env.byId.notice.hidden, true, 'the start was refused');
});

test('must_change_password: only the change-password screen opens, its POST goes to the credentials route', async () => {
  const env = await boot('/outages', { mustChange: true });
  assert.equal(env.sources.length, 0, 'a page opened before the password was changed');
  assert.ok(mainText(env).some((s) => s.startsWith('The box still uses its first password')));
  const [cur, next, again] = env.inputs();
  cur.value = 'admin'; next.value = 'short'; again.value = 'short';
  env.submit();
  await env.settle();
  assert.equal(env.posts.length, 0);
  assert.ok(mainText(env).includes('The new password needs at least 10 characters.'));
  cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'another-password';
  env.submit();
  await env.settle();
  assert.ok(mainText(env).includes('The two new passwords differ.'));
  env.click = env.listeners.click;
  env.box.post = (u) => { if (u === '/api/system/credentials') { env.box.mustChange = false; return json(200, { admin_username: 'admin' }); } return null; };
  cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'a-long-password';
  env.submit();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/system/credentials');
  assert.deepEqual(p.body, { current_password: 'admin', username: 'admin', password: 'a-long-password' });
  assert.equal(p.headers['X-NMB-CSRF'], CSRF);
  assert.equal(document.title, 'Outages – NetworkMeasureBox');
  assert.equal(env.inputs().filter((i) => i.type === 'password').length, 0, 'the password fields stay');
});

test('must_change_password: a box without the credentials route says so, nothing else opens', async () => {
  const env = await boot('/', { mustChange: true });
  const [cur, next, again] = env.inputs();
  cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'a-long-password';
  env.box.post = (u) => (u === '/api/system/credentials' ? refusal(404, 'not_found') : null);
  env.submit();
  await env.settle();
  assert.ok(mainText(env).includes('This box cannot change the password from the web page yet.'));
  assert.equal(env.sources.length, 0);
});

test('stream: one EventSource per tab on the F-04e status topic; status.get members are shown in place', async () => {
  const env = await boot('/');
  assert.equal(env.sources.length, 1);
  assert.equal(env.live().url, '/api/stream?topics=status');
  env.live().emit('status', status);
  const nodes = env.byId.main.all();
  const writes = () => nodes.reduce((n, e) => n + e.writes, 0);
  const before = writes();
  env.live().emit('status', structuredClone(status));
  assert.equal(writes(), before, 'the same value wrote to the page');
  const changed = structuredClone(status);
  changed.target_stats[1].lost = 4;
  env.live().emit('status', changed);
  assert.equal(writes(), before + 1, 'one changed figure must write one cell');
  assert.deepEqual(env.byId.main.all(), nodes, 'the page was rebuilt');
  const shown = mainText(env);
  for (const want of ['0.8 %', '9.46 ms', '15.9 ms', '0.73 ms', '192.0.2.1', '198.51.100.2', '2.5 %', '40.2 ms', 'no data', '2', '1 min 25 s', '99.5 %',
    '2026-11-28 13:03:20 UTC', 'OK', '93.5 Mbit/s', '9.12 Mbit/s', 'no test running', 'Raspberry Pi 4 Model B', '0.0.0-dev', '2026-11-28 14:03:05 UTC']) {
    assert.ok(shown.includes(want), `"${want}" is not shown; shown: ${shown.join(' | ')}`);
  }
  assert.equal(env.byId.live.textContent, 'Up');
});

test('stream route absent: the shell polls /api/status for the page\'s topics, and stops when hidden', async () => {
  const env = await boot('/');
  let polls = 0;
  env.box.api = (u) => (u === '/api/status' ? (polls++, status) : null);
  env.live().refuse();
  await env.settle();
  assert.equal(polls, 1);
  assert.ok(mainText(env).includes('93.5 Mbit/s'), 'the polled values are not shown');
  assert.equal(env.byId.notice.text, 'Live updates are not available: the page asks the box every 5 seconds.');
  document.hidden = true;
  env.listeners.visibilitychange();
  await env.settle();
  assert.equal(env.sources.filter((s) => !s.closed).length, 0);
  document.hidden = false;
  env.listeners.visibilitychange();
  await env.settle();
  assert.equal(env.sources.filter((s) => !s.closed).length, 1, 'visible again: exactly one stream is tried');
});

test('a stream refused for an ended session shows the login, not polling', async () => {
  const env = await boot('/');
  env.box.session = false;
  env.live().refuse();
  await env.settle();
  assert.ok(env.inputs().some((i) => i.type === 'password'));
  assert.ok(mainText(env).includes('The session has ended. Log in again.'));
});

test('an API 401 shows the login; a wrong password of a re-check keeps the page', async () => {
  const env = await boot('/speed/settings');
  env.box.post = (u) => (u === '/api/config' ? refusal(401, 'bad_credentials') : null);
  env.box.api = (u) => (u === '/api/config' ? { iperf_duration: 10, config_meta: { iperf_duration: { source: 'default', locked: false, min: 3, max: 30 } }, web_settings: 'none' }
    : u === '/api/config/keys' ? { keys: [ed('iperf.duration', 'iperf_duration', 'int')] } : null);
  history.pushState(null, '', '/speed/settings');
  env.win.popstate();
  await env.settle();
  env.byId.main.all().find((e) => e.tagName === 'FORM').on.submit({ preventDefault() {} });
  await env.settle();
  assert.equal(document.title, 'Settings – NetworkMeasureBox', 'the page was left');
  const env2 = await boot('/outages');
  assert.ok(!env2.inputs().some((i) => i.type === 'password'));
  env2.box.session = false;
  document.hidden = true;
  env2.listeners.visibilitychange();
  document.hidden = false;
  env2.listeners.visibilitychange();
  env2.live().refuse();
  await env2.settle();
  assert.ok(env2.inputs().some((i) => i.type === 'password'));
});

test('logout posts with the token, then shows the login with its notice', async () => {
  const env = await boot('/');
  env.byId.logout.on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/auth/logout');
  assert.equal(p.headers['X-NMB-CSRF'], CSRF);
  assert.ok(mainText(env).includes('You are logged out.'));
  assert.equal(env.byId.logout.hidden, true);
  assert.equal(env.sources.filter((s) => !s.closed).length, 0);
});

test('page addresses: the speed settings are a sub-page; a link keeps ?lang; an unknown address is not found', async () => {
  const env = await boot('/?lang=de');
  const e = { button: 0, target: env.menu[1], preventDefault() { e.prevented = true; } };
  env.listeners.click(e);
  await env.settle();
  assert.equal(e.prevented, true);
  assert.deepEqual(env.pushed, ['/speed?lang=de']);
  const link = env.byId.main.all().find((x) => x.tagName === 'A' && x.text === 'Settings');
  assert.equal(link.getAttribute('href'), '/speed/settings');
  const nf = await boot('/speed/');
  assert.equal(document.title, 'Page not found – NetworkMeasureBox');
  assert.equal(nf.sources.length, 0);
});

test('a hostile value is text, never markup; a refusal body that is not the error form is the unreachable text', async () => {
  const env = await boot('/');
  const evil = '<img src=x onerror=alert(1)>';
  env.live().emit('status', { system_info: { firmware_version: evil }, target_stats: [{ target_id: 1, addr: evil }], line: { state: '<b>' } });
  assert.equal(env.byId.live.textContent, 'Unknown', 'a state that is not a code word is not shown');
  assert.ok(mainText(env).includes(evil));
  assert.deepEqual(Element.sinks, [], 'a value went to an HTML sink');
  const out = await boot('/outages', { broken: true });
  assert.equal(out.byId.notice.text, 'The box does not answer.');
});

test('header: the line state of status.line; without it the pill says unknown', async () => {
  const env = await boot('/');
  env.live().emit('status', status);
  assert.equal(env.byId.live.textContent, 'Up');
  assert.equal(env.byId.live.dataset.state, 'up');
  env.live().emit('status', { ...status, line: undefined });
  assert.equal(env.byId.live.textContent, 'Unknown');
});

// T1, T2: only same-origin page links are taken by the shell; another origin and /api/ are the browser's.
test('clicks: a link to another origin or below /api/ is left to the browser', async () => {
  const env = await boot('/');
  for (const href of ['http://evil.example/speed', '/api/auth/session']) {
    const a = new Element('a');
    a.setAttribute('href', href);
    const e = { button: 0, target: a, preventDefault() { e.prevented = true; } };
    env.listeners.click(e);
    await env.settle();
    assert.equal(e.prevented, undefined, href + ' was taken by the shell');
  }
  assert.deepEqual(env.pushed, []);
});

// T3: a login view after a 401 forgets the must-change state: a page opened by the history
// afterwards is not hidden behind the password screen. (Its clearing of the CSRF token cannot be
// seen from outside: every session answer sets the token again; it is kept as a second guard.)
test('loginView forgets the must-change state', async () => {
  const env = await boot('/', { mustChange: true });
  const [cur, next, again] = env.inputs();
  cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'a-long-password';
  env.box.post = (u) => (u === '/api/system/credentials' ? refusal(401, 'session_expired') : null);
  env.submit();
  await env.settle();
  assert.ok(mainText(env).includes('The session has ended. Log in again.'));
  env.win.popstate();
  await env.settle();
  assert.equal(document.title, 'Dashboard – NetworkMeasureBox', 'the must-change state outlived the login view');
});

// T4, T5: the password fields are emptied after every try; a new password equal to the current one is refused.
test('password screen: fields emptied after a try; the current password as the new one is refused', async () => {
  const env = await boot('/', { mustChange: true });
  const inputs = env.inputs();
  for (const i of inputs) i.value = 'same-password-1';
  env.submit();
  await env.settle();
  assert.ok(mainText(env).includes('The new password must differ from the current one.'));
  assert.deepEqual(inputs.map((i) => i.value), ['', '', '']);
  assert.equal(env.posts.length, 0);
});

// T6: an error code that is not a plain code word is never made into a text key.
test('an error code outside [a-z_] is the unreachable text, not a key made from it', async () => {
  const env = await boot('/', { session: false });
  env.box.post = () => refusal(400, 'bad_credentials.x');
  env.inputs()[1].value = 'x-password';
  env.submit();
  await env.settle();
  assert.ok(mainText(env).includes('The box does not answer.'));
});

// T3, CSRF half: after a 401 leads to the login view, a POST made before a new session answer
// carries no token of the ended session.
test('loginView forgets the CSRF token: the next POST sends no old token', async () => {
  const env = await boot('/', { mustChange: true });
  const [cur, next, again] = env.inputs();
  cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'a-long-password';
  env.box.post = (u) => (u === '/api/system/credentials' ? refusal(401, 'session_expired') : null);
  env.submit();
  await env.settle();
  env.box.post = null;
  history.pushState(null, '', '/speed');
  env.win.popstate();
  await env.settle();
  const start = env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.text === 'Start a test now');
  start.on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/speedtest');
  assert.ok(p, 'no start posted');
  assert.ok(!p.headers['X-NMB-CSRF'], 'the token of the ended session was sent: ' + p.headers['X-NMB-CSRF']);
});


// ---- U-01-2: the pages on the accepted S-02 areas (S-02a status, S-02b speed, S-02c events,
// S-02d config) and the S-01h must-change flow. Each test fails without the flow it names.

const shown = (env) => mainText(env).join(' | ');
const has = (env, want) => assert.ok(mainText(env).includes(want), `"${want}" is not shown; shown: ${shown(env)}`);
const button = (env, text) => env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.text === text);
const results = (rows, more = {}) => ({ results: rows, skipped_count: 0, ...more });

// U01-2-F1a: the results list is speed.results, newest first as the box sends it, with the
// reason_code of a failed row, the addresses, the engine and the C-02 trigger codes.
test('speed page: rows of GET /api/speed/results with reason, addresses, engine and trigger', async () => {
  const asked = [];
  const env = await boot('/speed', { api: (u) => (u.startsWith('/api/speed/results') ? (asked.push(u), results(status.speed_tests)) : null) });
  assert.deepEqual(asked, ['/api/speed/results?limit=20&status=all']);
  for (const want of ['2026-11-28 13:03:20 UTC', '93.5 Mbit/s', '8.10 ms', 'speed.example · 192.0.2.10', 'schedule', 'manual', 'iPerf3', 'Failed',
    'the test server was busy', '198.51.100.7', 'eth1 · 192.168.1.20']) has(env, want);
  const body = env.byId.main.all().find((e) => e.tagName === 'TBODY');
  assert.deepEqual(body.children.map((tr) => tr.dataset.key), ['id12', 'id11'], 'not newest first');
  assert.equal(body.children[0].children[2].text, '', 'an ok row shows a reason');
});

// U01-2-F1b: next_cursor gives the next older page (strict cursor of the box), added below; an
// empty page with a cursor keeps the button; skipped_count is one line; the filter asks ?status.
test('speed page: older pages by next_cursor, skipped_count line, status filter', async () => {
  const asked = [];
  const env = await boot('/speed', { api: (u) => {
    if (!u.startsWith('/api/speed/results')) return null;
    asked.push(u);
    if (u.includes('cursor=djEuMS4xMQ')) return results([], { next_cursor: 'djEuMS4xMA' });
    if (u.includes('cursor=djEuMS4xMA')) return results([{ id: 3, ts: 1795800000000, status: 'ok', trigger: 'web', engine: 'iperf3', down_bps: 5e7 }]);
    return results([status.speed_tests[0]], { next_cursor: 'djEuMS4xMQ', skipped_count: 4 });
  } });
  has(env, '4 scheduled tests were skipped because the box was busy.');
  const more = button(env, 'Show older tests');
  assert.equal(more.hidden, false);
  more.on.click();
  await env.settle();
  assert.equal(asked[1], '/api/speed/results?limit=20&status=all&cursor=djEuMS4xMQ');
  assert.equal(more.hidden, false, 'an empty page with a cursor ended the list');
  more.on.click();
  await env.settle();
  assert.equal(more.hidden, true);
  const body = env.byId.main.all().find((e) => e.tagName === 'TBODY');
  assert.deepEqual(body.children.map((tr) => tr.dataset.key), ['id12', 'id3']);
  has(env, 'web page');
  const sel = env.byId.main.all().find((e) => e.tagName === 'SELECT');
  sel.value = 'error';
  sel.on.change();
  await env.settle();
  assert.equal(asked[asked.length - 1], '/api/speed/results?limit=20&status=error');
});

// U01-2-F1c: the speed topic is {job, latest}: the state is v.job.state; started_ts absent shows
// no time; a failed job shows its error code's text; a new latest id reloads the list.
test('speed page: speed topic {job, latest} drives the job line and reloads on a new row', async () => {
  let reads = 0;
  const env = await boot('/speed', { api: (u) => (u.startsWith('/api/speed/results') ? (reads++, results([])) : null) });
  env.live().emit('status', status);
  has(env, 'Next scheduled test: 2026-11-28 18:20:00 UTC');
  env.live().emit('speed', { job: { id: 'speed-4', kind: 'speed', state: 'queued', route: 'speed.run' }, latest: { id: 12, status: 'ok' } });
  has(env, 'Your test waits for its turn');
  assert.equal(button(env, 'Stop my test').hidden, false);
  assert.equal(button(env, 'Start a test now').hidden, true);
  env.live().emit('speed', { job: { id: 'speed-4', kind: 'speed', state: 'running', route: 'speed.run', started_ts: 1795871000000 }, latest: { id: 12 } });
  has(env, 'A test is running since 2026-11-28 13:03:20 UTC');
  assert.equal(reads, 1);
  env.live().emit('speed', { job: { id: 'speed-4', kind: 'speed', state: 'failed', route: 'speed.run', error: { code: 'timeout', key: 'api.error.speed.timeout' } }, latest: { id: 13 } });
  await env.settle();
  has(env, 'The test failed: the test took too long');
  assert.equal(reads, 2, 'a new latest row did not reload the list');
  assert.equal(button(env, 'Start a test now').hidden, false);
  env.live().emit('speed', { job: null, latest: null });
  has(env, 'Next scheduled test: 2026-11-28 18:20:00 UTC');
});

// M-06 follow-up: an engine in a refusal pause is shown as "paused until HH:MM UTC (server
// refused)"; an entry not of its form is left out; an empty list clears the lines.
test('speed page: paused engines from the speed topic', async () => {
  const env = await boot('/speed', { api: () => results([]) });
  env.live().emit('status', status);
  const until = Date.UTC(2026, 10, 28, 14, 7, 0);
  env.live().emit('speed', { job: null, latest: null, paused: [{ engine: 'cloudflare', until_ms: until, reason: 'server_refused' },
    { engine: '<b>', until_ms: until }, { engine: 'rtr', until_ms: -1 }] });
  has(env, 'Cloudflare: paused until 14:07 UTC (server refused)');
  assert.equal(shown(env).split('paused until').length, 2, 'entries not of their form were shown');
  assert.ok(!shown(env).includes('<b>'), 'an engine not of its form was shown');
  env.live().emit('speed', { job: null, latest: null, paused: [] });
  assert.ok(!shown(env).includes('paused until'), 'the lines stayed after the pause ended');
});

// U01-2-F1d: the answers of speed.run and speed.stop (S-02b 4.2).
test('speed page: stop answers 202 stopping, running:false, a scheduled test; start refusals 409/429/501', async () => {
  const env = await boot('/speed', { api: () => results([]) });
  env.live().emit('status', { ...status, is_measuring: true });
  const stop = button(env, 'Stop my test');
  const answers = [json(202, { job: { id: 'speed-4', kind: 'speed', state: 'stopping', route: 'speed.run' } }), json(200, { running: false }),
    json(200, { running: true, stoppable: false })];
  env.box.post = (u) => (u === '/api/speedtest/stop' ? answers.shift() : null);
  stop.on.click();
  await env.settle();
  has(env, 'The test is being stopped');
  assert.equal(stop.disabled, true, 'stop stays pressable while stopping');
  stop.on.click();
  await env.settle();
  assert.equal(env.byId.notice.text, 'No test of this page is running.');
  stop.on.click();
  await env.settle();
  assert.equal(env.byId.notice.text, 'A scheduled test is running: it cannot be stopped from this page.');
  env.live().emit('status', status);
  env.live().emit('speed', { job: null, latest: null });
  const start = button(env, 'Start a test now');
  const refusals = [refusal(409, 'busy', { params: { job: 'speed-9' } }), refusal(429, 'rate_limited', { retry_after_s: 42 }), refusal(501, 'not_supported', { params: { engine: 'ookla' } }),
    json(202, { job: { id: 'speed-5', kind: 'speed', state: 'queued', route: 'speed.run' } })];
  env.box.post = (u) => (u === '/api/speedtest' ? refusals.shift() : null);
  for (const want of ['Another test is already running or waiting. Try again when it has finished.', 'Too often. Try again in 42 s.', 'This box cannot run this kind of test.']) {
    start.on.click();
    await env.settle();
    assert.equal(env.byId.notice.text, want);
  }
  start.on.click();
  await env.settle();
  has(env, 'Your test waits for its turn');
  assert.equal(env.byId.notice.hidden, true);
});

// U01-2-F2: status.get / topic status: a null member is "not known", never 0; line {state, since_ts};
// outage figures null while partial.
test('dashboard: null members show not known, never 0; line state and since', async () => {
  const env = await boot('/');
  env.live().emit('status', { ...status, outages_count: null, total_outage_sec: null, uptime_pct: null, ping: { loss_pct: null, avg_rtt_ms: 9.456, p95_rtt_ms: null, jitter_ms: null },
    line: { state: 'down', since_ts: 1795871442500 } });
  const dds = env.byId.main.all().filter((e) => e.tagName === 'DD').map((e) => e.text);
  assert.equal(dds.filter((x) => x === 'not known').length, 6, dds.join(' | '));
  assert.ok(!dds.includes('0') && !dds.includes('0 %') && !dds.includes('0.0 %'), dds.join(' | '));
  has(env, 'Down');
  has(env, '2026-11-28 13:10:42 UTC');
  env.live().emit('status', { ...status, line: { state: 'unknown', since_ts: null } });
  has(env, 'Unknown');
  assert.equal(env.byId.main.all().filter((e) => e.tagName === 'DD' && e.text === 'not known').length, 1, 'since_ts null is not "not known"');
});

// U01-2-F3: events.list with a cursor and the day filters; outage_start/outage_end joined; an
// unsynced clock is marked.
test('outages page: GET /api/events pages by cursor, filters by day, marks unsynced times', async () => {
  const asked = [];
  const env = await boot('/outages', { api: (u) => {
    if (!u.startsWith('/api/events')) return null;
    asked.push(u);
    if (u.includes('cursor=djEuMTc')) return { events: [{ id: 14, ts: 1795871400000, kind: 'outage_start', params: { outage: 7, cause: 'new_cause' } }] };
    return { events: [{ id: 17, ts: 1795874400000, kind: 'outage_start', params: { outage: 8, cause: 'all_targets_lost', clock: 'unsynced' } },
      { id: 15, ts: 1795871442500, kind: 'outage_end', params: { outage: 7, duration_ms: 42500 } }], next_cursor: 'djEuMTc' };
  } });
  assert.deepEqual(asked, ['/api/events?limit=100']);
  env.live().emit('status', status);
  for (const want of ['2026-11-28 14:00:00 UTC (clock not synced)', 'in progress', 'all targets lost', '2026-11-28 13:10:42 UTC', '42 s',
    'Outages in the report period: 2, together 1 min 25 s.']) has(env, want);
  const cells = env.byId.main.all().filter((e) => e.tagName === 'TD');
  assert.equal(cells[0].dataset.state, 'unsynced');
  button(env, 'Show older outages').on.click();
  await env.settle();
  assert.equal(asked[1], '/api/events?limit=100&cursor=djEuMTc');
  has(env, '2026-11-28 13:10:00 UTC');
  has(env, 'Code: new_cause');
  assert.equal(button(env, 'Show older outages').hidden, true);
  const from = env.inputs().find((i) => i.name === 'from');
  from.value = '2026-11-27';
  from.on.change();
  await env.settle();
  assert.equal(asked[2], '/api/events?limit=100&from=2026-11-27');
  from.value = '2026-11-27&kind=x';
  from.on.change();
  await env.settle();
  assert.equal(asked[3], '/api/events?limit=100', 'a value that is not a day went into the query');
});

const CONFIG = {
  iperf_target_host: null, iperf_port: 5201, iperf_duration: 12, iperf_parallel: 2, iperf_direction: 'both', iperf_automated_enabled: false,
  iperf3_interval_min: 60, daily_data_limit_mb: 0, web_settings: 'applied',
  config_meta: {
    iperf_target_host: { source: 'default', locked: false }, iperf_port: { source: 'web', locked: false, min: 1, max: 65535 },
    iperf_duration: { source: 'file', locked: true, min: 3, max: 30 }, iperf_parallel: { source: 'default', locked: false, min: 1, max: 8 },
    iperf_direction: { source: 'default', locked: false, allowed: ['both', 'download', 'upload'] },
    iperf_automated_enabled: { source: 'default', locked: false, allowed: ['true', 'false'] },
    iperf3_interval_min: { source: 'default', locked: false, min: 15, max: 10080 },
    daily_data_limit_mb: { source: 'default', locked: false, min: 0, max: 100000000 },
  },
};
const ed = (key, api, type, more = {}) => ({ key, section: key.split('.')[0], state: 'editable', api, type, class: 'plain', apply: 'live', confirm: 'none', ...more });
const KEYS = { web_settings: 'applied', keys: [
  ed('iperf.target_host', 'iperf_target_host', 'host', { default: '' }), ed('iperf.target_port', 'iperf_port', 'port', { default: '5201', min: 1, max: 65535 }),
  ed('iperf.duration', 'iperf_duration', 'int', { default: '10', min: 3, max: 30 }), ed('iperf.parallel', 'iperf_parallel', 'int', { default: '1', min: 1, max: 8 }),
  ed('iperf.auto_direction', 'iperf_direction', 'enum', { default: 'both', allowed: ['both', 'download', 'upload'] }),
  ed('iperf.automated_enabled', 'iperf_automated_enabled', 'bool', { default: 'false' }),
  ed('speedtest.iperf3_interval_min', 'iperf3_interval_min', 'int', { default: '60', min: 0, max: 10080 }),
  ed('speedtest.daily_data_limit_mb', 'daily_data_limit_mb', 'float', { default: '0.0', min: 0, max: 100000000 }),
  { key: 'data_cap.period', section: 'data_cap', state: 'read_only', type: 'enum', class: 'plain', apply: 'live', confirm: 'none', default: 'month', allowed: ['month', 'day'], value: 'month', source: 'file' },
  { key: 'web.trusted_interfaces', section: 'web', state: 'read_only', type: 'list<ifname>', class: 'plain', apply: 'restart:web', confirm: 'none', default: '', maxitems: 16, value: 'eth0, wlan0', source: 'file' },
  { key: 'telegram.token', section: 'telegram', state: 'not_in_build', type: 'telegram_token', class: 'secret', apply: 'live', confirm: 'none' },
  { key: 'network.lan_ports', section: 'network', state: 'not_in_build', type: 'list<ifname>', class: 'plain', apply: 'live', confirm: 'timed', default_rule: 'detect' },
  { key: 'collector.token', section: 'collector', state: 'read_only', type: 'str', class: 'secret', apply: 'live', confirm: 'none', set: true, source: 'file' },
] };
const settingsBox = (config = CONFIG, more = {}) => (u) => {
  if (u === '/api/config') return structuredClone(config);
  if (u === '/api/config/keys') return structuredClone(KEYS);
  return Object.hasOwn(more, u) ? more[u]() : null;
};
const field = (env, name) => env.byId.main.all().find((e) => (e.tagName === 'INPUT' || e.tagName === 'SELECT' || e.tagName === 'TEXTAREA') && e.name === name);
const block = (env, key) => env.byId.main.all().find((e) => e.dataset.key === key);

// U01-2-F4a: config.get's flat values and config_meta; a save sends only the changed members and
// current_password to POST /api/config, then reads GET /api/config again.
test('settings: GET /api/config fields; save posts changed members + current_password, then reloads', async () => {
  let gets = 0;
  const base = settingsBox();
  const env = await boot('/speed/settings', { api: (u) => { if (u === '/api/config') gets++; return base(u); } });
  assert.equal(gets, 1);
  assert.equal(field(env, 'iperf_port').value, '5201');
  assert.equal(field(env, 'iperf_target_host').value, '', 'a null host is shown as a value');
  assert.equal(field(env, 'iperf_duration').disabled, true, 'a locked key can be edited');
  assert.equal(field(env, 'iperf_direction').tagName, 'SELECT');
  for (const want of ['set on this page · 1 to 65535', 'from nmb.conf · 3 to 30 · fixed by nmb.conf']) has(env, want);
  env.box.post = (u, b) => (u === '/api/config' ? json(200, { saved_keys: Object.keys(b).filter((k) => k !== 'current_password'), warnings: [], apply: { reload: ['speed'], restart: [] } }) : null);
  field(env, 'iperf_parallel').value = '4';
  field(env, 'current_password').value = 'right-password';
  env.submit();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/config');
  assert.deepEqual(p.body, { iperf_parallel: '4', current_password: 'right-password' });
  assert.equal(p.headers['X-NMB-CSRF'], CSRF);
  assert.equal(field(env, 'current_password').value, '');
  assert.equal(gets, 2, 'no GET after the save');
  has(env, 'Saved.');
});

// SETTINGS-ALL: every key with its label, help, type, range, default, apply and state; a read-only
// key shows its value, a secret only set; keys not in this build only behind the filter.
test('settings: every key described; read only and secret values; the filter for keys not in this build', async () => {
  const env = await boot('/speed/settings', { api: settingsBox() });
  const en = (k) => texts[k];
  for (const k of ['iperf.target_port', 'data_cap.period', 'web.trusted_interfaces']) {
    const b = block(env, k);
    assert.ok(b && !b.hidden, k + ' not shown');
    assert.ok(b.textContent.includes(en('config.' + k + '.label')) && b.textContent.includes(en('config.' + k + '.help')), k + ': no description');
  }
  has(env, 'Read only: root sets it in nmb.conf · Type: list<ifname> · at most 16 items · Default: (empty) · Takes effect after a restart of web');
  has(env, 'Value: eth0, wlan0 · from nmb.conf');
  has(env, 'Value: set (secret, not shown)');
  has(env, 'Can be changed here · Type: port · 1 to 65535 · Default: 5201 · Takes effect at once');
  assert.equal(block(env, 'telegram.token').hidden, true, 'a key of no use shown without the filter');
  assert.equal(block(env, 'network.lan_ports').hidden, true);
  const sections = env.byId.main.all().filter((e) => e.tagName === 'H2');
  assert.equal(sections.find((h) => h.text === en('config.telegram.label')).hidden, true);
  assert.equal(sections.find((h) => h.text === en('config.iperf.label')).hidden, false);
  const filter = field(env, 'show_absent');
  filter.checked = true;
  filter.on.change();
  assert.equal(block(env, 'telegram.token').hidden, false);
  assert.ok(block(env, 'network.lan_ports').textContent.includes('Not in this build · Type: list<ifname> · Default: found by the box at run time · Takes effect at once · A change must be confirmed in time, or it is undone'));
  assert.ok(!block(env, 'telegram.token').textContent.includes('Value'), 'a value of a key not in this build');
  assert.equal(env.byId.main.all().filter((e) => e.tagName === 'INPUT' && e.name === 'data_cap.period').length, 0, 'a read-only key got an input');
});

// SETWEB slice 1: the account page posts sys.credentials with the fixed owner
// name, refuses a short or repeated password before sending, reads the session again for the new
// CSRF token and clears every password field.
test('account: change the password', async () => {
  const env = await boot('/account');
  const sessions = () => env.fetched.filter((u) => u === '/api/auth/session').length;
  const form = env.byId.main.all().find((e) => e.tagName === 'FORM');
  const set = (cur, next, again) => { field(env, 'pw_current').value = cur; field(env, 'pw_new').value = next; field(env, 'pw_repeat').value = again; };
  set('old-password', 'short', 'short');
  form.on.submit({ preventDefault() {} });
  await env.settle();
  has(env, 'The new password needs at least 10 characters.');
  assert.equal(env.posts.filter((x) => x.u === '/api/system/credentials').length, 0);
  env.box.post = (u) => (u === '/api/system/credentials' ? refusal(401, 'bad_credentials') : null);
  set('wrong-password', 'a-new-password-1', 'a-new-password-1');
  form.on.submit({ preventDefault() {} });
  await env.settle();
  has(env, 'The current password is wrong.');
  env.box.post = (u) => (u === '/api/system/credentials' ? refusal(409, 'credentials_managed') : null);
  set('old-password', 'a-new-password-1', 'a-new-password-1');
  form.on.submit({ preventDefault() {} });
  await env.settle();
  has(env, 'The password is set by root on the box (nmb.conf); it cannot be changed here.');
  env.box.post = (u) => (u === '/api/system/credentials' ? json(200, { admin_username: 'admin' }) : null);
  const before = sessions();
  set('old-password', 'a-new-password-1', 'a-new-password-1');
  form.on.submit({ preventDefault() {} });
  await env.settle();
  const p = env.posts.filter((x) => x.u === '/api/system/credentials').at(-1);
  assert.deepEqual(p.body, { current_password: 'old-password', username: 'admin', password: 'a-new-password-1' });
  assert.ok(sessions() > before, 'the session was not read again');
  has(env, 'The password is changed. Other sessions have ended.');
  for (const n of ['pw_current', 'pw_new', 'pw_repeat']) assert.equal(field(env, n).value, '');
});

// SETWEB: a list of allowed words (speedtest.mixed_engines) is a text field, a single word a choice.
test('settings: a list of words is a text field', async () => {
  const config = { ...structuredClone(CONFIG), 'speedtest.mixed_engines': 'rtr,iperf3' };
  config.config_meta['speedtest.mixed_engines'] = { source: 'web', allowed: ['ookla', 'rtr', 'iperf3'] };
  const keys = structuredClone(KEYS);
  keys.keys.push(ed('speedtest.mixed_engines', 'speedtest.mixed_engines', 'list<enum>', { allowed: ['ookla', 'rtr', 'iperf3'] }));
  const env = await boot('/speed/settings', { api: (u) => (u === '/api/config' ? structuredClone(config) : u === '/api/config/keys' ? structuredClone(keys) : null) });
  const f = field(env, 'speedtest.mixed_engines');
  assert.equal(f.tagName, 'INPUT');
  assert.equal(f.value, 'rtr,iperf3');
  assert.equal(field(env, 'iperf_direction').tagName, 'SELECT');
});

// The keys list cannot be read: the notice, and nothing can be saved without the rows.
test('settings: config.keys unreachable gives its notice', async () => {
  const env = await boot('/speed/settings', { api: (u) => (u === '/api/config' ? structuredClone(CONFIG) : null) });
  assert.equal(env.byId.notice.hidden, false);
  assert.equal(env.byId.notice.text, 'The full list of settings cannot be shown now.');
  assert.equal(field(env, 'iperf_port'), undefined);
});

// U01-2-F4b: reset is {clear: [names set on this page], current_password}.
test('settings: reset sends clear with the keys set on this page', async () => {
  const env = await boot('/speed/settings', { api: settingsBox() });
  env.box.post = () => json(200, { saved_keys: ['iperf_port'], warnings: [], apply: { reload: ['speed'], restart: [] } });
  field(env, 'current_password').value = 'right-password';
  button(env, 'Remove the settings of this page').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/config').body, { clear: ['iperf_port'], current_password: 'right-password' });
});

// U01-2-F4c: 400 invalid shows every issue at once by label and code text.
test('settings: 400 invalid lists every issue {field, code} at once', async () => {
  const env = await boot('/speed/settings', { api: settingsBox() });
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'iperf_port', code: 'range', key: 'config.error.range' },
    { field: 'iperf_target_host', code: 'name_not_resolved', key: 'config.error.name_not_resolved' },
    { field: 'daily_data_limit_mb', code: 'something_new', key: 'config.error.something_new' }, { field: '<b>', code: 'range' }] });
  field(env, 'iperf_port').value = '70000';
  env.submit();
  await env.settle();
  const items = env.byId.main.all().filter((e) => e.tagName === 'LI').map((e) => e.text);
  assert.deepEqual(items, [texts['config.iperf.target_port.label'] + ': outside the allowed range',
    texts['config.iperf.target_host.label'] + ': a name cannot be used here, give an IP address',
    texts['config.speedtest.daily_data_limit_mb.label'] + ': Code: something_new']);
  has(env, 'Nothing was saved.');
});

// U01-2-F4d: the refusal codes of config.set and the web_settings states.
test('settings: bad_credentials, login_locked, rate_limited, feature_off, unavailable, save_failed; web_settings off', async () => {
  const env = await boot('/speed/settings', { api: settingsBox() });
  const cases = [[refusal(401, 'bad_credentials'), 'Wrong password. Nothing was changed.'], [refusal(429, 'login_locked', { retry_after_s: 120 }), 'Too often. Try again in 120 s.'],
    [refusal(429, 'rate_limited', { retry_after_s: 9.2 }), 'Too often. Try again in 10 s.'], [refusal(409, 'feature_off'), 'nmb.conf does not allow settings from the web page.'],
    [refusal(503, 'unavailable'), 'The box cannot give this data now.'], [refusal(500, 'save_failed'), 'The settings could not be saved. Nothing was changed.']];
  for (const [answer, want] of cases) {
    env.box.post = () => answer;
    field(env, 'iperf_parallel').value = '3';
    env.submit();
    await env.settle();
    has(env, want);
    assert.equal(document.title, 'Settings – NetworkMeasureBox');
  }
  const off = await boot('/speed/settings', { api: settingsBox({ ...CONFIG, web_settings: 'off' }) });
  has(off, 'nmb.conf does not allow settings from this page: the values of nmb.conf are used.');
  assert.equal(field(off, 'iperf_port').disabled, true);
  assert.equal(button(off, 'Save').disabled, true);
  const stick = await boot('/speed/settings', { api: settingsBox({ ...CONFIG, web_settings: 'no_stick' }) });
  has(stick, 'No data stick is mounted: the values of nmb.conf are used and cannot be changed here.');
});

// M4 (kept): a code or name the box sends is looked up only among the page's own words.
test('settings: names like constructor or __proto__ are not fields of the page', async () => {
  const bad = JSON.parse('{"constructor":1,"__proto__":{"x":1},"iperf_duration":10,"web_settings":"constructor",' +
    '"config_meta":{"constructor":{"source":"default"},"iperf_duration":{"source":"toString","min":1,"max":30}}}');
  const keys = { keys: [...KEYS.keys, { key: 'constructor', state: 'editable', api: 'constructor' }, { key: 'x.y', state: '__proto__' }] };
  const env = await boot('/speed/settings', { api: (u) => (u === '/api/config' ? bad : u === '/api/config/keys' ? keys : null) });
  assert.ok(block(env, 'iperf.duration').textContent.includes(texts['config.iperf.duration.label']));
  assert.equal(env.byId.main.all().filter((e) => e.tagName === 'INPUT' && e.type !== 'password' && e.type !== 'checkbox').length, 1);
  assert.equal(block(env, 'x.y'), undefined);
  for (const x of mainText(env)) assert.ok(!/function|\[object/.test(x), 'a prototype member was shown: ' + x);
});

// tsBox answers GET /api/tailscale with f() (TS-UI: the Tailscale page of its own).
const tsBox = (f) => (u) => (u === '/api/tailscale' ? f() : null);
const TS = { state: 'running', online: true, tailscale_ipv4: '100.64.0.5', hostname: 'nmb-box', peers_count: 3, peers_online: 2,
  exit_node_options: [{ id: 'nodeA', name: 'exit-a', online: true }, { id: 'bad id!', name: 'x' }],
  prefs: { want_running: true, accept_routes: false, advertise_exit_node: false, advertise_routes: ['192.168.1.0/24', '0.0.0.0/0'], exit_node_id: null },
  measuring_through_exit_node: false };

// Owner 2026-12-03 (N-15g routes): state and facts, Off, the exit node picker of offered peers only,
// the routes editor, every change with current_password.
test('tailscale page: state, switch, exit node picker, routes, password on every change', async () => {
  const env = await boot('/network/tailscale', { api: tsBox(() => structuredClone(TS)) });
  has(env, 'State: connected · Online');
  has(env, '100.64.0.5');
  has(env, 'nmb-box');
  has(env, '2 of 3 online');
  const exit = field(env, 'exit_node');
  assert.deepEqual(exit.children.map((o) => o.value), ['', 'nodeA'], 'a peer that is no exit node option was offered');
  assert.equal(field(env, 'advertise_routes').value, '192.168.1.0/24');
  assert.equal(button(env, 'Switch on').hidden, true);
  env.box.post = (u) => (u.startsWith('/api/tailscale') ? json(200, { ...structuredClone(TS), measuring_through_exit_node: true, prefs: { ...TS.prefs, exit_node_id: 'nodeA' } }) : null);
  field(env, 'ts_password').value = 'right-password';
  exit.value = 'nodeA';
  field(env, 'advertise_routes').value = '192.168.1.0/24\n10.1.0.0/16';
  button(env, 'Apply').on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/tailscale/set');
  assert.deepEqual(p.body, { exit_node: 'nodeA', advertise_routes: ['192.168.1.0/24', '10.1.0.0/16'], current_password: 'right-password' });
  assert.equal(p.headers['X-NMB-CSRF'], CSRF);
  assert.equal(field(env, 'ts_password').value, '', 'the password stayed in the field');
  has(env, 'Measurements go through the exit node: they show that path, not the line of this box.');
  field(env, 'advertise_routes').value = Array.from({ length: 17 }, (_, i) => '10.' + i + '.0.0/16').join('\n');
  button(env, 'Apply').on.click();
  await env.settle();
  has(env, 'At most 16 networks.');
  field(env, 'advertise_routes').value = 'example.com';
  button(env, 'Apply').on.click();
  has(env, 'A network is not valid: write it as 192.168.1.0/24.');
  assert.equal(env.posts.filter((x) => x.u === '/api/tailscale/set').length, 1, 'a list against the rules was sent');
  field(env, 'ts_password').value = 'right-password';
  button(env, 'Switch off').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/tailscale/down').body, { current_password: 'right-password' });
});

// After Up: needs_login shows the login link (https only, new tab); the page asks again until running.
test('tailscale page: up, needs_login link in a new tab, polling until running', async () => {
  let state = { ...structuredClone(TS), state: 'stopped', online: false };
  const env = await boot('/network/tailscale', { api: tsBox(() => structuredClone(state)) });
  assert.equal(button(env, 'Switch on').hidden, false);
  const login = { ...structuredClone(TS), state: 'needs_login', login_url: 'https://login.tailscale.com/a/abc123' };
  env.box.post = (u) => (u === '/api/tailscale/up' ? json(200, login) : null);
  state = login;
  button(env, 'Switch on').on.click();
  await env.settle();
  const a = env.byId.main.all().find((e) => e.tagName === 'A' && e.text === 'Open the Tailscale login');
  assert.equal(a.hidden, false);
  assert.equal(a.href, 'https://login.tailscale.com/a/abc123');
  assert.equal(a.target, '_blank');
  assert.equal(a.getAttribute('rel'), 'noreferrer');
  state = structuredClone(TS);
  await new Promise((r) => setTimeout(r, 3500));
  await env.settle();
  has(env, 'State: connected · Online');
  assert.equal(a.hidden, true);
  const bad = await boot('/network/tailscale', { api: tsBox(() => ({ ...login, login_url: 'javascript:alert(1)' })) });
  assert.equal(bad.byId.main.all().find((e) => e.tagName === 'A' && e.text === 'Open the Tailscale login').hidden, true, 'a link that is not https');
});

// The refusals of the Tailscale routes have their own texts.
test('tailscale page: not operator, not running, wrong password', async () => {
  const env = await boot('/network/tailscale', { api: tsBox(() => structuredClone(TS)) });
  for (const [answer, want] of [[refusal(403, 'forbidden'), 'tailscaled does not let nmbd change it. As root, run: tailscale set --operator=nmbd'],
    [refusal(503, 'not_running'), 'tailscaled is not running on this box.'], [refusal(401, 'bad_credentials'), 'Wrong password. Nothing was changed.']]) {
    env.box.post = () => answer;
    button(env, 'Log out of the tailnet').on.click();
    await env.settle();
    has(env, want);
  }
});

// U01-2-F5a: a must-change session that reaches a page route (403 password_change_required) gets
// only the change-password form.
test('must-change: 403 password_change_required from any route shows only the change form', async () => {
  const env = await boot('/outages', { api: (u) => (u.startsWith('/api/events') ? { res: refusal(403, 'password_change_required') } : null) });
  assert.ok(mainText(env).some((x) => x.startsWith('The box still uses its first password')), shown(env));
  assert.equal(env.inputs().filter((i) => i.type === 'password').length, 3);
  assert.equal(env.sources.filter((x) => !x.closed).length, 0, 'the stream stayed open');
  env.win.popstate();
  await env.settle();
  assert.equal(env.inputs().filter((i) => i.type === 'password').length, 3, 'another page opened');
});

// U01-2-F5b: the codes of sys.credentials (S-01h D6).
test('must-change: weak, same, length, bad current, credentials_managed, login_locked are said', async () => {
  const env = await boot('/', { mustChange: true });
  const cases = [[refusal(400, 'invalid', { issues: [{ field: 'password', code: 'weak' }] }), 'This password is too easy to guess. Choose another one.'],
    [refusal(400, 'invalid', { issues: [{ field: 'password', code: 'same' }] }), 'The new password must differ from the current one.'],
    [refusal(400, 'invalid', { issues: [{ field: 'password', code: 'control_char' }] }), 'The new password contains a character that cannot be used.'],
    [refusal(401, 'bad_credentials'), 'The current password is wrong.'],
    [refusal(409, 'credentials_managed'), 'The password is set by root on the box; it cannot be changed from this page.'],
    [refusal(429, 'login_locked', { retry_after_s: 30 }), 'Too often. Try again in 30 s.']];
  for (const [answer, want] of cases) {
    env.box.post = (u) => (u === '/api/system/credentials' ? answer : null);
    const [cur, next, again] = env.inputs();
    cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'a-long-password';
    env.submit();
    await env.settle();
    has(env, want);
    assert.equal(env.sources.length, 0);
  }
});

// U01-2-F6: the fixture holds only values the box sends (C-02 trigger CHECK, the runner's engine).
test('fixture: trigger codes schedule|manual|telegram|web, engine iperf3, row status ok|error', () => {
  const rows = [status.latest_speedtest, ...status.speed_tests];
  for (const r of rows) {
    assert.ok(['schedule', 'manual', 'telegram', 'web'].includes(r.trigger), r.trigger);
    assert.equal(r.engine, 'iperf3');
    assert.ok(['ok', 'error'].includes(r.status), r.status);
  }
  for (const k of ['code.trigger.schedule', 'code.trigger.telegram', 'code.trigger.web', 'code.trigger.manual', 'code.speed.error', 'code.engine.iperf3']) assert.ok(k in texts, k);
  assert.ok(!('code.trigger.scheduled' in texts));
});

// ---- U-01-2 fix round 1 (verify of e5303be): B1, m1-m8.

// B1: "to" a day is that whole UTC day: the box reads a day as 00:00 UTC, so the page sends the
// day's last ms (epoch ms, a time_arg form); an outage at noon of that day is listed.
test('outages page: to a day sends the end of that UTC day; an outage at its noon is listed', async () => {
  const noon = Date.UTC(2026, 10, 27, 12);
  const asked = [];
  const env = await boot('/outages', { api: (u) => {
    if (!u.startsWith('/api/events')) return null;
    asked.push(u);
    const to = /[?&]to=(\d+)/.exec(u);
    const all = [{ id: 21, ts: noon, kind: 'outage_start', params: { outage: 10, cause: 'all_targets_lost' } }];
    return { events: all.filter((e) => !to || e.ts <= Number(to[1])) };
  } });
  const to = env.inputs().find((i) => i.name === 'to');
  to.value = '2026-11-27';
  to.on.change();
  await env.settle();
  assert.equal(asked[asked.length - 1], '/api/events?limit=100&to=' + (Date.UTC(2026, 10, 28) - 1));
  has(env, '2026-11-27 12:00:00 UTC');
  assert.ok(mainText(env).some((x) => x.includes('UTC') && x.startsWith('To (day')), 'the day filter does not say UTC');
});

// m1: plants the verify left alive.
test('dashboard: lost null of a measured target, down_bps null of the last test, outages_count null are not known', async () => {
  const env = await boot('/');
  const s = structuredClone(status);
  s.target_stats[0].lost = null;
  s.latest_speedtest.down_bps = null;
  s.outages_count = null;
  env.live().emit('status', s);
  const row = env.byId.main.all().find((e) => e.tagName === 'TR' && e.dataset.key === '1');
  assert.equal(row.children[2].text, 'not known');
  const dds = env.byId.main.all().filter((e) => e.tagName === 'DD');
  const dd = (label) => dds[env.byId.main.all().filter((e) => e.tagName === 'DT').findIndex((e) => e.text === label)].text;
  assert.equal(dd('Download'), 'not known');
  assert.equal(dd('Outages'), 'not known');
  assert.ok(!mainText(env).includes('gateway'), 'target_stats[].label is shown (m4)');
});

test('outages page: a changed outages_count reads the first page again', async () => {
  let reads = 0;
  const env = await boot('/outages', { api: (u) => (u.startsWith('/api/events') ? (reads++, { events: [] }) : null) });
  env.live().emit('status', status);
  assert.equal(reads, 1);
  env.live().emit('status', { ...status, outages_count: 3 });
  await env.settle();
  assert.equal(reads, 2);
});

test('speed page: an ok row never shows a reason; client_ipv6 is shown; the skipped line is visible; null figures not known', async () => {
  const rows = [{ id: 5, ts: 1795871000000, status: 'ok', reason_code: 'partial', client_ip: '198.51.100.7', client_ipv6: '2001:db8::7', engine: 'iperf3', trigger: 'web', down_bps: null, up_bps: 1e7, ping_us: null }];
  const env = await boot('/speed', { api: (u) => (u.startsWith('/api/speed/results') ? results(rows, { skipped_count: 2 }) : null) });
  const tr = env.byId.main.all().find((e) => e.tagName === 'TR' && e.dataset.key === 'id5');
  assert.equal(tr.children[2].text, '', 'an ok row shows a reason');
  assert.equal(tr.children[9].text, '198.51.100.7 · 2001:db8::7');
  assert.equal(tr.children[3].text, 'not known');
  assert.equal(tr.children[5].text, 'not known');
  assert.equal(tr.children[4].text, '10.0 Mbit/s');
  const line = env.byId.main.all().find((e) => e.text === '2 scheduled tests were skipped because the box was busy.');
  assert.equal(line.hidden, false);
});

test('settings: a locked field is never sent, even when its value was changed', async () => {
  const env = await boot('/speed/settings', { api: settingsBox() });
  env.box.post = () => json(200, { saved_keys: [], warnings: [], apply: { reload: [], restart: [] } });
  field(env, 'iperf_duration').value = '25';
  field(env, 'iperf_parallel').value = '3';
  env.submit();
  await env.settle();
  const body = env.posts.find((x) => x.u === '/api/config').body;
  assert.deepEqual(Object.keys(body).sort(), ['current_password', 'iperf_parallel']);
});

// m2: every code the Go sources can send has a text: the runner's reasons and outcomes (and
// "unknown" of web/api/speed's failCode) as code.reason.*, the settings issue codes and S-01g's
// input codes as code.issue.*, S-01g's error codes and the areas' own as error.*.
test('texts: every reason, issue and error code of the Go sources has a text', async () => {
  const fs = await import('node:fs');
  const root = path.resolve(web, '../..');
  const goFiles = (dir) => fs.readdirSync(path.join(root, dir), { recursive: true }).filter((f) => f.endsWith('.go') && !f.endsWith('_test.go'))
    .map((f) => fs.readFileSync(path.join(root, dir, f), 'utf8'));
  const grab = (srcs, re) => srcs.flatMap((src) => Array.from(src.matchAll(re), (m) => m[1] || m[2]));
  const reasons = new Set([...grab(goFiles('internal/speed'), /\b\w+\s+(?:speed\.)?Reason\s*=\s*"([a-z_]+)"/g),
    ...grab(goFiles('internal/speed/runner'), /\boutcome(?!OK)\w*\s*=\s*"([a-z_]+)"/g), 'unknown']);
  const errorsGo = goFiles('internal/web/server').join('\n');
  const errors = new Set([...grab([errorsGo], /\bCode\w+\s*=\s*"([a-z_]+)"/g), ...grab(goFiles('internal/web/api'), /refuse\("([a-z_]+)"|Code:\s*"([a-z_]+)"/g),
    'busy', 'not_supported', 'feature_off', 'save_failed']);
  const input = ['invalid_json', 'not_object', 'duplicate_key', 'unknown_field', 'unknown_param', 'duplicate_param', 'missing_field', 'type', 'range', 'length',
    'not_allowed', 'pattern', 'control_char', 'invalid'];
  const issues = new Set([...grab(goFiles('internal/config/speedconf'), /errCode\s*=\s*"([a-z_]+)"|CodeLockedByFile\s*=\s*"([a-z_]+)"/g),
    ...input.filter((c) => errors.has(c) && c !== 'invalid_json' && c !== 'not_object')]);
  assert.ok(reasons.size > 25 && errors.size > 30 && issues.size > 15, `lists too short: ${reasons.size} ${errors.size} ${issues.size}`);
  const missing = [...[...reasons].map((r) => 'code.reason.' + r), ...[...issues].filter(Boolean).map((r) => 'code.issue.' + r),
    ...[...errors].filter(Boolean).map((r) => 'error.' + r)].filter((k) => !(k in texts));
  assert.deepEqual(missing, []);
});

// m3: a cursor the box refuses (400 pattern) is dropped; the list is read again from the top.
test('speed and outages pages: 400 pattern on a cursor reloads from the top', async () => {
  const asked = [];
  const env = await boot('/speed', { api: (u) => {
    if (!u.startsWith('/api/speed/results')) return null;
    asked.push(u);
    return u.includes('cursor=') ? { res: refusal(400, 'pattern', { params: { field: 'cursor' } }) } : results([status.speed_tests[0]], { next_cursor: 'djEuMS4xMQ' });
  } });
  button(env, 'Show older tests').on.click();
  await env.settle();
  assert.deepEqual(asked, ['/api/speed/results?limit=20&status=all', '/api/speed/results?limit=20&status=all&cursor=djEuMS4xMQ', '/api/speed/results?limit=20&status=all']);
  assert.equal(env.byId.notice.hidden, true);
  const ev = [];
  const out = await boot('/outages', { api: (u) => {
    if (!u.startsWith('/api/events')) return null;
    ev.push(u);
    return u.includes('cursor=') ? { res: refusal(400, 'pattern') } : { events: [], next_cursor: 'djEuMTc' };
  } });
  button(out, 'Show older outages').on.click();
  await out.settle();
  assert.deepEqual(ev, ['/api/events?limit=100', '/api/events?limit=100&cursor=djEuMTc', '/api/events?limit=100']);
});

// m6: params that are not an object break nothing.
test('outages page: an event whose params is not an object is skipped, the page stays', async () => {
  const env = await boot('/outages', { api: (u) => (u.startsWith('/api/events') ? { events: [{ id: 1, ts: 1, kind: 'outage_start', params: null },
    { id: 3, ts: 1795874400000, kind: 'outage_start', params: { outage: 2, cause: 'all_targets_lost' } }, { id: 4, ts: 1795874400000, kind: 'outage_end', params: 'x' }] } : null) });
  has(env, 'all targets lost');
  assert.equal(env.byId.notice.hidden, true);
});

// m7: the change went through but the session cannot be read: say so and ask for a new login.
test('must-change: after a changed password a failed session read asks to log in with the new one', async () => {
  const env = await boot('/', { mustChange: true });
  env.box.post = (u) => {
    if (u !== '/api/system/credentials') return null;
    env.box.broken = true;
    return json(200, { admin_username: 'admin', csrf: CSRF });
  };
  const [cur, next, again] = env.inputs();
  cur.value = 'admin'; next.value = 'a-long-password'; again.value = 'a-long-password';
  env.submit();
  await env.settle();
  has(env, 'The password is changed. Log in again with the new password.');
  assert.ok(env.inputs().some((i) => i.name === 'username'), 'the login form is not shown');
});

// m8: reads of the results are one at a time and in order: a slow first page never lands after a
// reload asked later.
test('speed page: results reads are serialised', async () => {
  let open = 0;
  let most = 0;
  const pending = [];
  const env = await boot('/speed', { api: () => null });
  globalThis.fetch = ((inner) => async (u, init) => {
    if (!String(u).startsWith('/api/speed/results')) return inner(u, init);
    open++;
    most = Math.max(most, open);
    await new Promise((r) => pending.push(r));
    open--;
    return json(200, results(u.includes('status=error') ? [] : [status.speed_tests[0]]));
  })(globalThis.fetch);
  const sel = env.byId.main.all().find((e) => e.tagName === 'SELECT');
  sel.value = 'all';
  sel.on.change();
  sel.value = 'error';
  sel.on.change();
  for (let i = 0; i < 4; i++) {
    await env.settle();
    while (pending.length) pending.shift()();
  }
  await env.settle();
  assert.equal(most, 1, 'two reads at once');
  const body = env.byId.main.all().find((e) => e.tagName === 'TBODY');
  assert.equal(body.children.length, 0, 'an older answer landed last');
});

// Re-check gap: a null outages_count is "not known" in the outages page summary, never 0.
test('outages page: outages_count null shows not known in the summary', async () => {
  const env = await boot('/outages', { api: (u) => (u.startsWith('/api/events') ? { events: [] } : null) });
  env.live().emit('status', { ...status, outages_count: null });
  has(env, 'Outages in the report period: not known, together 1 min 25 s.');
});


// ---- N-03 part 6: the read-only views of the network page (owner only, like its routes).

const netState = (more = {}) => ({
  mode: { active: 'router', state: 'stable', last_switch: { from: 'standalone', to: 'router', reason: 'owner', result: 'applied' } },
  firewall: { state: 'verified', enforce: true, rules: 42, owner_links: ['eth0'], forwarding: true },
  measuring: { state: 'ok', link: 'eth1', reason: '' },
  dead_routes: [{ link: 'wlan0', family: 4, metric: 600, foreign: true, removed: false }],
  dhcp_server: { state: 'serving', leases: 2, requests: 9, lease_list: [
    { ip: '198.51.100.10', hostname: 'laptop', mac: '**:**:**:**:00:0a', expires_ts: 1764331400 },
    { ip: '198.51.100.11', hostname: '<b>x</b>', mac: '**:**:**:**:00:0b', expires_ts: 0 }], lease_list_truncated: false },
  ...more,
});
const linkView = { state: 'ok', links: [{ name: 'eth1', kind: 'ether', admin_up: true, carrier: true, operstate: 'up', addresses: ['203.0.113.5/24'],
  default_routes: [{ family: 4, gateway: '203.0.113.1', metric: 100, nmb: false, linkdown: false }] },
{ name: 'wlan0', kind: 'wlan', admin_up: true, carrier: false, operstate: 'down', addresses: [], default_routes: [{ family: 4, gateway: null, metric: 600, linkdown: true }] }] };
const netAPI = (state, links = linkView) => (u) => (u === '/api/network/mode' ? state : u === '/api/links' ? links : null);

test('network page: links, measuring link, dead routes, firewall, mode and DHCP leases with masked MACs', async () => {
  const env = await boot('/network', { api: netAPI(netState()) });
  assert.ok(env.fetched.includes('/api/links'), 'links not asked');
  for (const want of ['Links', 'eth1', 'ether', 'up', '203.0.113.5/24', 'IPv4 via 203.0.113.1, metric 100', 'down · no carrier', 'IPv4 via -, metric 600 · dead',
    'Measuring link: eth1 (ok)', 'wlan0 IPv4, metric 600 · not NMB\'s', 'Firewall: verified · enforcing', '42 rules loaded', 'Owner links (always open): eth0',
    'Running mode: Router · state stable', 'Last switch: Measuring box (standalone) → Router: applied', 'Serving · 2 leases',
    '198.51.100.10', 'laptop', '**:**:**:**:00:0a', '2025-11-28 12:03:20 UTC', 'never', '<b>x</b>']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a host name became markup');
  assert.ok(!mainText(env).some((t) => /([0-9a-f]{2}:){5}[0-9a-f]{2}/.test(t)), 'a whole MAC is shown');
});

test('network page: DHCP off, refused by a foreign server, a server seen later, a cut list; links not available', async () => {
  let env = await boot('/network', { api: netAPI(netState({ dhcp_server: undefined, dead_routes: [], firewall: { state: 'off', rules: 0, owner_links: [] } }), { res: json(503, {}) }) });
  for (const want of ['The DHCP server is not running.', 'No dead default routes.', 'Firewall: off · not enforcing', '0 rules loaded',
    'Owner links: none known yet', 'The link list is not available.']) has(env, want);
  env = await boot('/network', { api: netAPI(netState({ dhcp_server: { state: 'foreign_server', leases: 0, foreign_servers: ['198.51.100.2'], lease_list: [] } })) });
  has(env, 'Not serving: another DHCP server answers on the LAN (198.51.100.2) · 0 leases');
  has(env, 'No leases.');
  env = await boot('/network', { api: netAPI(netState({ dhcp_server: { state: 'serving', leases: 300, foreign_servers: ['198.51.100.3'], warning: 'foreign_server_seen',
    lease_list: [{ ip: '198.51.100.10', mac: '**:**:**:**:00:0a' }], lease_list_truncated: true } })) });
  has(env, 'Another DHCP server was seen on the LAN (198.51.100.3).');
  has(env, 'Only the first 1 leases are shown.');
  has(env, '-');
});


// ---- G5a: the uplinks on the network page (nmb-netd's view in GET /api/network/mode).

test('network page: uplinks with priority, role, state, the one in use and the route metric', async () => {
  const uplinks = { state: 'ok', wan_mode: 'failover', links: [
    { name: 'eth1', role: 'primary', priority: 1, state: 'up', metric: 50, active: true },
    { name: 'eth2', role: 'backup', priority: 2, state: 'down', metric: null, active: false },
    { name: '<i>u</i>', role: 'other', priority: 3, state: 'no_address', metric: 900, active: false },
    { name: 'ppp0', role: 'evil', priority: 4, state: 'not_found', active: false }] };
  const env = await boot('/network', { api: netAPI(netState({ uplinks })) });
  for (const want of ['Uplinks', 'WAN mode: failover (WAN2 takes over when the WAN fails)', 'primary (WAN)', 'up · in use', '50',
    'backup (WAN2)', 'down', 'other (has a default route)', 'no address', '900', '<i>u</i>', 'not found on the box', 'unknown']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'I'), 'a link name became markup');
});

test('network page: no uplink, invalid uplink settings, nmb-netd without uplinks', async () => {
  let env = await boot('/network', { api: netAPI(netState({ uplinks: { state: 'ok', wan_mode: 'single', links: [] } })) });
  has(env, 'No uplink: no WAN is set and no link has a default route.');
  env = await boot('/network', { api: netAPI(netState({ uplinks: { state: 'config_invalid', links: [] } })) });
  has(env, 'The uplink settings (wan_interface, wan2_interface, wan_mode) are not valid.');
  env = await boot('/network', { api: netAPI(netState()) });
  has(env, 'The uplink list is not available.');
});

test('network page: Wi-Fi client: security and channel, join with the passphrase, keep before the deadline, saved networks (WIFI-CLIENT)', async () => {
  const wifi = { state: 'ok', ifaces: [{ name: 'wlan0', type: 'station', radio: { bands: ['2.4ghz', '5ghz'], ap_and_station: true },
    scan: [{ ssid: 'cafe', freq_mhz: 2412, channel: 1, security: 'wpa2_wpa3', signal_dbm: -50 }, { ssid: '<b>x</b>', freq_mhz: 5180, channel: 36, security: 'open', signal_dbm: -70 }] }],
  station: { state: 'connected', ssid: 'home' } };
  let answer = { station: { state: 'connecting' }, confirm_by_ts: 1764331400 };
  const env = await boot('/network', { api: (u) => (u === '/api/wifi' ? wifi : u === '/api/wifi/saved' ? { saved: [{ ssid: 'cafe', open: false }] } : netAPI(netState())(u)),
    post: (u) => (u.startsWith('/api/wifi/') ? json(200, answer) : null) });
  for (const want of ['Channel', 'Security', 'WPA2/WPA3', 'open', 'Bands: 2.4ghz, 5ghz · access point and station at once: \u2713', 'Saved networks', 'cafe']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a network name became markup');
  field(env, 'ssid').value = 'cafe';
  field(env, 'passphrase').value = 'cafe pass 1';
  button(env, 'Join').on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/wifi/join');
  assert.equal(p.body.ssid, 'cafe');
  assert.equal(p.body.passphrase, 'cafe pass 1');
  assert.equal(p.body.save, true);
  assert.ok(p.body.open !== true, 'open was not ticked');
  assert.equal(field(env, 'passphrase').value, '', 'the passphrase stays in the page');
  assert.ok(shown(env).includes('Joined a new network. Keep it before '), 'no confirm notice');
  button(env, 'Keep this network').on.click();
  await env.settle();
  assert.ok(env.posts.some((x) => x.u === '/api/wifi/confirm'), 'keep did not confirm');
  answer = { station: { state: 'idle' }, error: 'open_not_ticked' };
  button(env, 'Join').on.click();
  await env.settle();
  has(env, 'No passphrase: tick the open network box, or enter the passphrase.');
  button(env, 'Delete').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/wifi/saved/delete').body, { ssid: 'cafe' });
});

test('network page: WAN failover state and each WAN\'s check (G5b)', async () => {
  const links = [{ name: 'eth1', role: 'primary', priority: 1, state: 'up', metric: 100, active: false, health: 'failing' },
    { name: 'eth2', role: 'backup', priority: 2, state: 'up', metric: 10, active: true, health: 'ok' }];
  let env = await boot('/network', { api: netAPI(netState({ uplinks: { state: 'ok', wan_mode: 'failover', links,
    failover: { state: 'on_backup', primary_health: 'failing', backup_health: 'ok', target: '1.1.1.1', since_sec: 125, checks: 9 } } })) });
  for (const want of ['Check', 'no answer', 'answers', 'Failover: the WAN did not answer, the traffic goes through WAN2 (for 2 min). The box moves back after 3 good checks of the WAN.']) has(env, want);
  env = await boot('/network', { api: netAPI(netState({ uplinks: { state: 'ok', wan_mode: 'failover', links: [],
    failover: { state: 'standby', primary_health: 'unknown', backup_health: 'unknown', target: '<b>x</b>' } } })) });
  has(env, 'Failover: on standby. The WAN carries the traffic; both WANs are checked against <b>x</b>.');
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a target became markup');
});

// ---- N-12 slice a: the DNS blocker's page (moved from the network page in G4a).

const abView = (more = {}) => ({ state: 'on', listening: true, today: { queries: 120, blocked: 30, blocked_share: 0.25, counted_since_ts: 1764720000 },
  set_size: 4200, lists_enabled: 1, updating: false, ...more });
const abAPI = (ab) => (u) => (u === '/api/adblock' ? ab : netAPI(netState())(u));

test('ad blocker page: DNS blocker counts, where it answers, lists, and the switch posts on or off', async () => {
  const env = await boot('/network/adblock', { api: abAPI(abView()) });
  for (const want of ['DNS blocker', 'Blocking: on', '30 of 120 queries blocked today', 'Answers DNS on the LAN.', '1 lists enabled, 4200 names']) has(env, want);
  assert.equal(button(env, 'Switch blocking on').hidden, true);
  button(env, 'Switch blocking off').on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/adblock/state');
  assert.deepEqual(p && p.body, { state: 'off' });
  has(env, 'Done.');
});

test('ad blocker page: DNS blocker off, not in router mode, no list, no upstream; unreachable', async () => {
  let env = await boot('/network/adblock', { api: abAPI(abView({ state: 'off', listening: false, lists_enabled: 0, code: 'no_upstream', today: { queries: 0, blocked: 0, blocked_share: null } })) });
  for (const want of ['Blocking: off', 'No queries yet today.', 'Not answering: it serves the LAN in router mode only.',
    'No list enabled yet: nothing is blocked. Enable one below.', 'No upstream DNS server is usable: LAN clients get an error.']) has(env, want);
  assert.equal(button(env, 'Switch blocking off').hidden, true);
  env = await boot('/network/adblock', { api: netAPI(netState()) });
  has(env, 'The DNS blocker does not answer.');
  assert.equal(button(env, 'Switch blocking on').hidden, true);
});

// N-12b: lists with their terms, pause, update, the owner's allow and deny names.
const abManaged = () => abView({ lists: [
  { id: 'adaway', name: 'AdAway', licence: 'CC-BY-3.0', terms: 'attribution', enabled: true, active: true, names: 9000 },
  { id: 'yoyo', name: '<b>Yoyo</b>', licence: 'none_stated', terms: 'none_stated', enabled: false, names: 0 }],
allow: ['ok.ads.example'], deny: ['ads.example'] });

test('ad blocker page: DNS blocker lists, rules, pause and update post what the owner chose', async () => {
  const env = await boot('/network/adblock', { api: abAPI(abManaged()) });
  for (const want of ['AdAway', 'CC-BY-3.0; attribution required', '9000', '<b>Yoyo</b>', 'none_stated; no terms stated', 'ok.ads.example', 'always allowed',
    'ads.example', 'always blocked']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a list name became markup');
  button(env, 'Enable').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/lists').body, { preset: 'yoyo', enabled: true });
  named(env, 'minutes').value = '15';
  button(env, 'Pause (minutes)').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/pause').body, { minutes: 15 });
  button(env, 'Update lists now').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/update').body, {});
  named(env, 'rule_name').value = ' tracker.example ';
  button(env, 'Always block').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/rules').body, { kind: 'deny', name: 'tracker.example', enabled: true });
  env.posts.length = 0;
  env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.text === 'Remove')[0].on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/rules').body, { kind: 'allow', name: 'ok.ads.example', enabled: false });
});

// G4b, G4c: the query statistics with hourly meters and devices as codes; a list switched off and on.
test('ad blocker page: statistics per hour and top tables; an enabled list switched off and on again', async () => {
  const view = abManaged();
  view.lists[0].active = false;
  const stats = { top_asked: [{ key: 'ads.example.com', count: 7 }], top_blocked: [{ key: '<b>x</b>', count: 3 }], top_clients: [{ key: '0123456789abcdef', count: 7 }],
    hours: [{ start_ts: 1764720000, queries: 8, blocked: 4, blocked_share: 0.5 }], estimated: true };
  const env = await boot('/network/adblock', { api: (u) => (u === '/api/adblock/stats' ? stats : abAPI(view)(u)) });
  for (const want of ['9000 (switched off)', 'ads.example.com', '<b>x</b>', '0123456789abcdef', ' 50 %', ' 8', 'Very many different names: the top counts are lower bounds.']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a name became markup');
  assert.equal(env.byId.main.all().filter((e) => e.tagName === 'METER').length, 2);
  button(env, 'Switch on').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/lists/active').body, { preset: 'adaway', enabled: true });
});

test('ad blocker page: DNS blocker refusals are named', async () => {
  const env = await boot('/network/adblock', { api: abAPI(abManaged()) });
  env.box.post = () => refusal(409, 'busy');
  button(env, 'Update lists now').on.click();
  await env.settle();
  has(env, 'A download is already running.');
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'name', code: 'invalid' }] });
  button(env, 'Always allow').on.click();
  await env.settle();
  has(env, 'Not a DNS name (like ads.example.com).');
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'name', code: 'full' }] });
  button(env, 'Always allow').on.click();
  await env.settle();
  has(env, 'The rule list is full (500 names).');
  env.box.post = () => refusal(400, 'range', { issues: [{ field: 'minutes', code: 'range' }] });
  button(env, 'Pause (minutes)').on.click();
  await env.settle();
  has(env, 'Enter 1 to 1440 minutes.');
});


// G4a: the owner's local names: listed as text, added with the name and address trimmed, removed;
// a full list and a bad address are named.
test('ad blocker page: local names are listed, added, removed, and refusals named', async () => {
  const env = await boot('/network/adblock', { api: abAPI(abView({ records: [{ name: 'nas.test', addr: '198.51.100.5' }, { name: '<b>x</b>', addr: '2001:db8::5' }] })) });
  for (const want of ['Local names', 'nas.test', '198.51.100.5', '<b>x</b>']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a local name became markup');
  named(env, 'record_name').value = ' printer.test ';
  named(env, 'record_addr').value = ' 198.51.100.7 ';
  button(env, 'Add name').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/records').body, { name: 'printer.test', addr: '198.51.100.7', enabled: true });
  assert.equal(named(env, 'record_name').value, '');
  env.posts.length = 0;
  env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.text === 'Remove').pop().on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/records').body, { name: '<b>x</b>', addr: '2001:db8::5', enabled: false });
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'name', code: 'full' }] });
  named(env, 'record_name').value = 'x.test';
  button(env, 'Add name').on.click();
  await env.settle();
  has(env, 'No more room: at most 200 local names and 8 addresses per name.');
  assert.equal(named(env, 'record_name').value, 'x.test');
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'addr', code: 'invalid' }] });
  button(env, 'Add name').on.click();
  await env.settle();
  has(env, 'Not an IPv4 or IPv6 address.');
});

// ADB-LISTS: patterns are added and listed with their kind; the query log is shown as text with
// its reasons, filtered, switched; a refused pattern is named.
test('ad blocker page: patterns, the query log with its filter and switch, a refused pattern', async () => {
  const urls = [];
  const log = { queries: [{ ts: 1764720000, client: '0123456789abcdef', name: 'ads.example.com', type: 'A', blocked: true, why: 'deny_regex' },
    { ts: 1764720001, client: '', name: '<b>x</b>', type: 'AAAA', blocked: false, why: 'forwarded' }] };
  const view = abView({ allow: [], deny: [], allow_regex: ['^ok\\.'], deny_regex: [], query_log: true });
  const env = await boot('/network/adblock', { api: (u) => { urls.push(u); return u.startsWith('/api/adblock/querylog') ? log : abAPI(view)(u); } });
  for (const want of ['^ok\\.', 'always allowed · pattern', 'Recent queries', '0123456789abcdef', 'ads.example.com A', 'always blocked · pattern', '<b>x</b> AAAA', 'allowed']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a logged name became markup');
  named(env, 'rule_regex').checked = true;
  named(env, 'rule_name').value = ' ^ads\\. ';
  button(env, 'Always block').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/rules').body, { kind: 'deny_regex', name: '^ads\\.', enabled: true });
  named(env, 'log_client').value = '0123456789abcdef';
  named(env, 'log_q').value = 'ads';
  named(env, 'log_q').on.change();
  await env.settle();
  assert.ok(urls.includes('/api/adblock/querylog?client=0123456789abcdef&q=ads'), urls.join(' '));
  button(env, 'Switch the log off').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/adblock/querylog').body, { enabled: false });
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'name', code: 'full' }] });
  button(env, 'Always allow').on.click();
  await env.settle();
  has(env, 'Pattern refused: not valid, over 150 characters, or no room left.');
});

test('ad blocker page: no local names says so', async () => {
  const env = await boot('/network/adblock', { api: abAPI(abView()) });
  has(env, 'No local names.');
});

// ---- N-13: the VPN page.

const wgView = (more = {}) => ({ supported: true, enabled: true, state: 'running', port: 51820, subnet: '10.8.0.1/24', subnet_ipv6: 'fd42:42:42::1/64',
  register: 'ok', peers_total: 2, peers_online: 1, endpoint_suggestion: '192.0.2.10', peers: [
    { name: 'phone', ipv4: '10.8.0.2', ipv6: 'fd42:42:42::2', state: 'active', online: true, handshake_age_s: 12, rx_bytes: 300, tx_bytes: 200 },
    { name: '<b>x</b>', ipv4: '10.8.0.3', state: 'active', online: null, handshake_age_s: null, rx_bytes: null, tx_bytes: null }], ...more });
const wgAPI = (wg) => (u) => (u === '/api/wg' ? wg : null);
const named = (env, name) => env.byId.main.all().filter((e) => e.tagName === 'INPUT' && e.name === name).pop();

test('vpn page: WireGuard state, peers with unknowns, and the switch', async () => {
  const env = await boot('/vpn', { api: wgAPI(wgView()) });
  for (const want of ['WireGuard VPN', 'Server: running', 'UDP port 51820, addresses 10.8.0.1/24 fd42:42:42::1/64', '2 devices, 1 connected',
    'phone', '10.8.0.2, fd42:42:42::2', 'yes', '12 s ago', '300 in, 200 out', '<b>x</b>', 'unknown']) has(env, want);
  assert.ok(!env.byId.main.all().some((e) => e.tagName === 'B'), 'a peer name became markup');
  assert.equal(named(env, 'endpoint').value, '192.0.2.10');
  assert.equal(button(env, 'Start VPN server').hidden, true);
  button(env, 'Stop VPN server').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/wg/state').body, { state: 'off' });
});

test('vpn page: WireGuard add shows the profile and QR once; Done clears them; revoke posts the name', async () => {
  const env = await boot('/vpn', { api: wgAPI(wgView()) });
  env.box.post = (u) => (u === '/api/wg/peers' ? json(200, { name: 'tab', applied: false, profile: '[Interface]\nPrivateKey = k\n', qr_png: 'data:image/png;base64,iVBO' }) : null);
  named(env, 'name').value = 'tab';
  named(env, 'current_password').value = 'x';
  button(env, 'Add device').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/wg/peers').body, { name: 'tab', endpoint: '192.0.2.10', current_password: 'x' });
  assert.equal(named(env, 'current_password').value, '', 'the password stays in the field');
  has(env, '[Interface]\nPrivateKey = k\n');
  has(env, 'The server is off: the device can connect once the server is started.');
  const img = env.byId.main.all().find((e) => e.tagName === 'IMG');
  assert.equal(img.src, 'data:image/png;base64,iVBO');
  button(env, 'Done: hide the key').on.click();
  assert.ok(!mainText(env).some((t) => t.includes('PrivateKey')), 'the key is still on the page');
  assert.equal(img.hasAttribute('src'), false);
  env.box.post = null;
  button(env, 'Revoke').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/wg/peers/delete').body, { name: 'phone' });
});

test('vpn page: WireGuard refusals, a hostile QR value, unsupported, unreachable', async () => {
  let env = await boot('/vpn', { api: wgAPI(wgView()) });
  env.box.post = () => refusal(409, 'exists');
  button(env, 'Add device').on.click();
  await env.settle();
  has(env, 'A device of that name exists already.');
  env.box.post = () => json(200, { profile: 'p', qr_png: 'javascript:alert(1)' });
  button(env, 'Add device').on.click();
  await env.settle();
  assert.equal(env.byId.main.all().find((e) => e.tagName === 'IMG').src, '');
  env = await boot('/vpn', { api: wgAPI(wgView({ supported: false, state: 'off', peers_online: null, peers: [], peers_total: 0 })) });
  has(env, "This system's kernel has no WireGuard support.");
  has(env, '0 devices; connected unknown (the clock is not synchronised)');
  assert.equal(button(env, 'Start VPN server').hidden, true);
  env = await boot('/vpn', { api: wgAPI(wgView({ mismatch: 'running_while_off', register: 'invalid' })) });
  has(env, 'The device list cannot be read: changes are refused until it is repaired.');
  env = await boot('/vpn', { api: () => null });
  has(env, 'The WireGuard service does not answer.');
});

test('vpn page: forwarding as netd reports it, IPv6 held back by router adverts', async () => {
  let env = await boot('/vpn', { api: wgAPI(wgView({ forwarding: { state: 'active', forwarding: true, forwarding6: false, reason6: 'accept_ra' } })) });
  has(env, "Connected devices reach the internet and the box's own network.");
  has(env, 'IPv6 in the tunnel is not forwarded: an uplink takes its IPv6 router adverts in the kernel.');
  env = await boot('/vpn', { api: wgAPI(wgView({ forwarding: { state: 'unreachable' } })) });
  has(env, 'The network daemon does not answer: a connected device may reach only the box.');
  env = await boot('/vpn', { api: wgAPI(wgView({ forwarding: { state: 'apply_failed' } })) });
  has(env, 'The network daemon has not confirmed the forwarding rules (apply_failed): a connected device reaches only the box.');
});

test('vpn page: settings are prefilled, saved as typed values, and refusals are named', async () => {
  const env = await boot('/vpn', { api: wgAPI(wgView({ dns: ['192.0.2.53', '2001:db8::53'], public_endpoint: 'box.example:4500' })) });
  assert.equal(named(env, 'port').value, '51820');
  assert.equal(named(env, 'dns').value, '192.0.2.53, 2001:db8::53');
  assert.equal(named(env, 'public_endpoint').value, 'box.example:4500');
  named(env, 'port').value = '51821';
  named(env, 'subnet_ipv6').value = '';
  button(env, 'Save settings').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/wg/settings').body,
    { port: 51821, subnet: '10.8.0.1/24', subnet_ipv6: '', dns: ['192.0.2.53', '2001:db8::53'], public_endpoint: 'box.example:4500' });
  has(env, 'Settings saved.');
  env.box.post = () => refusal(409, 'conflict', { issues: [{ field: 'subnet', code: 'peers_exist' }] });
  button(env, 'Save settings').on.click();
  await env.settle();
  has(env, 'Revoke every device before changing the address ranges.');
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'port', code: 'range' }] });
  button(env, 'Save settings').on.click();
  await env.settle();
  has(env, 'That port belongs to another service of the box.');
});

// R-03b: the report link opens the dossier of the chosen period in a new tab, without opener.
test('outages page: the SLA report link follows the chosen period and opens apart', async () => {
  const env = await boot('/outages', { api: (u) => (u.startsWith('/api/events') ? { events: [] } : null) });
  const link = env.byId.main.all().find((e) => e.tagName === 'A' && e.getAttribute('target') === '_blank');
  assert.equal(link.getAttribute('rel'), 'noreferrer');
  assert.equal(link.href, '/api/report/dossier?window=24h&lang=en');
  const pick = env.byId.main.all().find((e) => e.tagName === 'SELECT');
  pick.value = '31d';
  pick.on.change();
  assert.equal(link.href, '/api/report/dossier?window=31d&lang=en');
});

// P-02: the update page fetches nothing until Check; Install appears only for an available
// release and sends the password; a box without a release key says so.
test('update page: check, install with the password, no release key', async () => {
  let state = { state: 'idle' };
  const env = await boot('/update', { api: (u) => (u === '/api/update' ? state : null) });
  assert.equal(env.posts.length, 0, 'the page posted on its own');
  has(env, 'No update check yet.');
  const avail = { state: 'available', available: true, version: '1.2.0', commit: 'b'.repeat(40), installed: 'a'.repeat(40) };
  env.box.post = (u, b) => (u === '/api/update/check' ? json(200, avail)
    : u === '/api/update/apply' ? json(200, { ...avail, state: 'staged', got: b }) : null);
  button(env, 'Check for update').on.click();
  await env.settle();
  has(env, 'Version 1.2.0 (bbbbbbbbbbbb) is available.');
  const install = button(env, 'Install');
  assert.equal(install.hidden, false);
  env.inputs().find((i) => i.name === 'current_password').value = 'right-password';
  install.on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/update/apply');
  assert.equal(p.body.current_password, 'right-password');
  has(env, 'Version 1.2.0 is being installed; the box restarts its measuring service.');
  env.box.post = (u) => (u === '/api/update/check' ? json(200, { state: 'failed', error: 'no_release_key' }) : null);
  button(env, 'Check for update').on.click();
  await env.settle();
  has(env, 'The update did not succeed. No release key is set in this version yet, so no update is accepted.');
  assert.equal(button(env, 'Install').hidden, true);
});

// UX: grouped menu, menu toggle, feedback (busy button, progress bar, toasts), unsaved changes, loading, first screen.
const kids = (e) => e.children;
test('menu: the flat links go into four groups with a heading each; the open page is marked', async () => {
  const env = await boot('/outages');
  const groups = kids(env.byId.menu).filter((g) => g.className === 'group');
  assert.deepEqual(groups.map((g) => g.children[0].text), ['Overview', 'Measure', 'Network', 'System']);
  assert.equal(kids(env.byId.menu).filter((x) => x.tagName === 'A').length, 0, 'a page without a group');
  assert.equal(groups.reduce((n, g) => n + g.children.length - 1, 0), tables.pages.length);
  const measure = groups[1].children.slice(1).map((a) => a.getAttribute('href'));
  assert.deepEqual(measure, ['/speed', '/speed/automation', '/speed/engines', '/speed/iperf', '/outages']);
  assert.equal(env.menu.find((a) => a.getAttribute('href') === '/outages').getAttribute('aria-current'), 'page');
  assert.equal(env.menu.find((a) => a.getAttribute('href') === '/').getAttribute('aria-current'), null);
});

test('menu toggle: on a phone it opens a panel that a page link or Escape closes; on a desktop it folds the side menu', async () => {
  const env = await boot('/');
  const body = document.body;
  assert.equal(env.byId.navtoggle.getAttribute('aria-expanded'), 'false');
  env.byId.navtoggle.on.click();
  assert.equal(body.dataset.nav, 'open');
  assert.equal(env.byId.navtoggle.getAttribute('aria-expanded'), 'true');
  env.listeners.click({ button: 0, target: env.menu[1], preventDefault() {} });
  await env.settle();
  assert.equal(body.dataset.nav, '', 'the panel stays open after a page was chosen');
  env.byId.navtoggle.on.click();
  env.listeners.keydown({ key: 'Escape' });
  assert.equal(body.dataset.nav, '');
  const wide = await boot('/', { wide: true });
  assert.equal(wide.byId.navtoggle.getAttribute('aria-expanded'), 'true');
  wide.byId.navtoggle.on.click();
  assert.equal(document.body.dataset.nav, 'folded');
  assert.equal(wide.byId.navtoggle.getAttribute('aria-expanded'), 'false');
  wide.listeners.click({ button: 0, target: wide.menu[1], preventDefault() {} });
  await wide.settle();
  assert.equal(document.body.dataset.nav, 'folded', 'a page link unfolded the desktop menu');
});

test('a button that posts is disabled and busy until the answer, the progress bar shows, a toast says the result', async () => {
  const env = await boot('/speed');
  env.live().emit('status', status);
  const start = env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.text === 'Start a test now');
  env.listeners['click:capture']({ target: start });
  start.on.click();
  await Promise.resolve();
  assert.equal(start.disabled, true);
  assert.equal(start.dataset.busy, '1');
  assert.equal(env.byId.busy.hidden, false);
  await env.settle();
  assert.equal(start.disabled, false);
  assert.equal(start.dataset.busy, '');
  assert.equal(env.byId.busy.hidden, true);
  const t1 = env.byId.toasts.children.at(-1);
  assert.equal(t1.text, 'Accepted by the box.');
  assert.equal(t1.dataset.state, 'ok');
  env.box.post = () => refusal(409, 'busy');
  env.listeners['click:capture']({ target: start });
  start.on.click();
  await env.settle();
  assert.equal(env.byId.notice.text, texts['error.busy'], 'the page says the refusal');
  assert.equal(env.byId.toasts.children.length, 1, 'the refusal was said twice (page text and toast)');
  env.byId.toasts.children[0].on.click();
  assert.equal(env.byId.toasts.children.length, 0, 'a click does not close the toast');
});


test('a post no button started (a page timer) gives no toast and disables nothing', async () => {
  const env = await boot('/speed');
  env.live().emit('status', status);
  const start = env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.text === 'Start a test now');
  start.on.click();
  await env.settle();
  assert.equal(env.byId.toasts.children.length, 0);
});

test('unsaved changes: a changed field of a form asks before the page is left; a password field does not count', async () => {
  const env = await boot('/');
  const f = document.createElement('form');
  const [pw, x] = [document.createElement('input'), document.createElement('input')];
  pw.type = 'password';
  f.appendChild(pw);
  f.appendChild(x);
  env.byId.main.appendChild(f);
  env.listeners['input:capture']({ target: pw });
  env.listeners.click({ button: 0, target: env.menu[1], preventDefault() {} });
  await env.settle();
  assert.equal(env.confirms.length, 0);
  env.byId.main.appendChild(f);
  env.listeners['input:capture']({ target: x });
  env.listeners.click({ button: 0, target: env.menu[2], preventDefault() {} });
  await env.settle();
  assert.deepEqual(env.confirms, [texts['shell.unsaved']]);
  assert.deepEqual(env.pushed, ['/speed'], 'left a page with unsaved changes without consent');
  env.box.confirm = true;
  env.listeners.click({ button: 0, target: env.menu[2], preventDefault() {} });
  await env.settle();
  assert.deepEqual(env.pushed, ['/speed', '/speed/settings']);
});

test('loading: the page says it loads and marks empty values until its first status arrives', async () => {
  const env = await boot('/');
  assert.equal(env.byId.main.dataset.loading, '1');
  env.live().emit('status', status);
  assert.equal(env.byId.main.dataset.loading, undefined);
});

test('dashboard first screen: line, last speed, latency with loss, outages with availability', async () => {
  const env = await boot('/');
  env.live().emit('status', status);
  const tiles = env.byId.main.all().filter((e) => e.className.startsWith('tile'));
  assert.deepEqual(tiles.map((x) => x.children[0].text), ['Line now', 'Last speed test', 'RTT average', 'Outages'].map((s, i) => [texts['dashboard.line'], texts['dashboard.speed'], texts['dashboard.rtt_avg'], texts['dashboard.outage_count']][i]));
  const big = tiles.map((x) => x.children[1].textContent);
  assert.equal(big[0], 'Up');
  assert.ok(big[1].startsWith('↓ 93.5') && big[1].includes('↑ 9.12'), big[1]);
  assert.ok(big[2].includes('9.46'), big[2]);
  assert.equal(big[3], '2');
  assert.equal(tiles[3].children[1].dataset.state, 'warn');
  assert.ok(tiles[2].children[2].textContent.startsWith(texts['dashboard.loss'] + ': '));
  env.live().emit('status', { ...status, latest_speedtest: null, ping: null, outages_count: null });
  const big2 = tiles.map((x) => x.children[1].textContent);
  assert.deepEqual(big2.slice(1), [texts['dashboard.speed_none'], texts['common.not_known'], texts['common.not_known']]);
});

test('field errors: an issue that names a field marks it and says the issue under it; one message, no toast; typing clears it', async () => {
  const env = await boot('/speed/settings', { api: settingsBox() });
  env.box.post = () => refusal(400, 'invalid', { issues: [{ field: 'iperf_port', code: 'range' }, { field: '<b>', code: 'range' }] });
  field(env, 'iperf_port').value = '70000';
  const save = env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.type === 'submit');
  env.listeners['submit:capture']({ submitter: save });
  env.submit();
  await env.settle();
  const port = field(env, 'iperf_port');
  assert.equal(port.getAttribute('aria-invalid'), 'true');
  assert.equal(port.nextSibling.className, 'field-error');
  assert.equal(port.nextSibling.text, texts['code.issue.range']);
  assert.equal(env.byId.main.all().filter((e) => e.className === 'field-error').length, 1);
  assert.equal(env.byId.toasts.children.length, 0, 'a toast besides the field errors');
  env.listeners['input:capture']({ target: port });
  assert.equal(port.getAttribute('aria-invalid'), null);
  assert.equal(env.byId.main.all().filter((e) => e.className === 'field-error').length, 0);
});

test('stacked rows: each cell of a keyed table carries its column heading for narrow screens', async () => {
  const env = await boot('/');
  env.live().emit('status', status);
  const table = env.byId.main.all().find((e) => e.tagName === 'TABLE');
  assert.equal(table.dataset.stack, '1');
  const cells = table.children[1].children[0].children;
  assert.deepEqual(cells.map((td) => td.dataset.label), ['dashboard.target', 'dashboard.sent', 'dashboard.lost', 'dashboard.loss', 'dashboard.rtt_avg', 'dashboard.rtt_p95'].map((k) => texts[k]));
});

test('help text: the network mode fields each say what to enter under them', async () => {
  const env = await boot('/network');
  for (const k of ['network.lan_help', 'network.wan_help', 'network.dmz_help']) assert.ok(mainText(env).includes(texts[k]), k);
});
// BOXINFO: "This box" from GET /api/box/info; nothing of a MAC; missing facts are "not known".
test('dashboard: the This box card shows GET /api/box/info', async () => {
  const info = { name: 'pi-living', hostname: 'nmb-pi', model: 'Raspberry Pi 4 Model B', arch: 'arm64', cores: 4, ram_total_bytes: 4 * 2 ** 30,
    ram_available_bytes: 2 * 2 ** 30, os: 'Ubuntu 26.04 LTS', kernel: '6.8.0', version: '', commit: 'fedcba987654', commit_ts: null, box_uptime_s: 90061,
    nmbd_uptime_s: 61, box_id: 'abc123', mode: 'standalone', cpu_temp_c: 47.2, data_disk: { total_bytes: 32 * 2 ** 30, free_bytes: 20 * 2 ** 30,
      used_bytes: 12 * 2 ** 30, folder_bytes: 5 * 2 ** 20 }, addresses: [{ role: 'wan', link: 'eth0', addr: '10.0.0.5/24' }],
    services: [{ name: 'netd', state: 'running' }, { name: 'bot', state: 'stopped' }] };
  const env = await boot('/', { api: (u) => (u === '/api/box/info' ? info : null) });
  await env.settle();
  for (const want of ['This box', 'pi-living', 'nmb-pi', 'arm64, 4 cores', '4.0 GiB (2.0 GiB free)', 'Ubuntu 26.04 LTS', 'fedcba987654', '1 d 1 h',
    '1 min 1 s', 'abc123', '12.0 GiB of 32.0 GiB used, 20.0 GiB free; NMB data 5.0 MiB', '47.2 °C', 'WAN · eth0 · 10.0.0.5/24', 'netd: running',
    'bot: stopped']) has(env, want);
});

// BOXINFO: the header shows the name and the network mode badge of GET /api/box/info.
test('header: box name and network mode', async () => {
  const env = await boot('/speed', { api: (u) => (u === '/api/box/info' ? { name: 'pi-living', mode: 'router' } : u.startsWith('/api/speed/results') ? { results: [] } : null) });
  await env.settle();
  assert.equal(env.byId.boxname.text, 'pi-living');
  assert.equal(env.byId.boxname.hidden, false);
  assert.equal(env.byId.mode.text, 'Router');
  assert.equal(env.byId.mode.dataset.state, 'router');
});

// EXPORTS: the data files of a chosen period on the speed page (CSV, detailed CSV, the HTML log
// opened and downloaded) and a click on a row shows every value of that test.
test('speed page: export links follow the period; a row click shows the test details', async () => {
  const env = await boot('/speed', { api: (u) => (u.startsWith('/api/speed/results') ? results(status.speed_tests) : null) });
  const href = (text) => env.byId.main.all().find((e) => e.tagName === 'A' && e.text === text).getAttribute('href');
  assert.equal(href('Speed tests, every detail (CSV)'), '/api/report/csv/speed_detailed?window=24h');
  assert.equal(href('Open the speed test log'), '/api/report/speedlog?window=24h&lang=en');
  const pick = env.byId.main.all().find((e) => e.tagName === 'SELECT' && e.name === 'export_window');
  pick.value = '7d';
  pick.on.change();
  assert.equal(href('Download the speed test log (HTML)'), '/api/report/speedlog?window=7d&lang=en&download=1');
  assert.equal(href('Speed tests (CSV)'), '/api/report/csv/speed?window=7d');
  const body = env.byId.main.all().find((e) => e.tagName === 'TBODY');
  body.on.click({ target: body.children[1].children[3] });
  for (const want of ['Test details', 'engine', 'iperf3']) has(env, want);
});

test('dashboard and outages pages: the CSV files of the period', async () => {
  const env = await boot('/');
  for (const kind of ['ping', 'speed', 'outages', 'events']) {
    assert.ok(env.byId.main.all().some((e) => e.tagName === 'A' && e.getAttribute('href') === '/api/report/csv/' + kind + '?window=24h'), kind);
  }
  const out = await boot('/outages', { api: (u) => (u.startsWith('/api/events') ? { events: [] } : null) });
  assert.ok(out.byId.main.all().some((e) => e.tagName === 'A' && e.getAttribute('href') === '/api/report/csv/events?window=24h'));
});

// TS-UI: the settings page links to the Tailscale page; the facts, the open links, the peers,
// Tailscale SSH and accept DNS, and the auth key (sent once, the field emptied at once).
test('tailscale page: a link from the settings page; the menu lists it under Network', async () => {
  const env = await boot('/speed/settings', { api: settingsBox(CONFIG) });
  const a = env.byId.main.all().find((e) => e.tagName === 'A' && e.getAttribute('href') === '/network/tailscale');
  assert.ok(a, 'no link to the Tailscale page');
  assert.ok(!env.fetched.includes('/api/tailscale'), 'the settings page still reads Tailscale');
});

test('tailscale page: facts, open links, peers with count, SSH and DNS switches', async () => {
  const st = { ...structuredClone(TS), tailscale_ipv6: 'fd7a:115c:a1e0::5', magic_dns_name: 'nmb-box.tail1.ts.net', magic_dns_suffix: 'tail1.ts.net',
    magic_dns_enabled: true, open_urls: ['http://100.64.0.5:8080/', 'http://nmb-box.tail1.ts.net:8080/', 'http://evil.example/'], prefs: { ...TS.prefs, tailscale_ssh: false, accept_dns: true },
    peers: [{ name: 'phone', ips: ['100.64.0.2'], os: 'android', online: true, exit_node: false },
      { name: '<b>exit</b>', ips: ['100.64.0.3'], os: 'linux', online: false, last_seen: '2026-12-01T10:00:00Z', exit_node: true }] };
  const env = await boot('/network/tailscale', { api: tsBox(() => structuredClone(st)) });
  for (const want of ['fd7a:115c:a1e0::5', 'nmb-box.tail1.ts.net', 'MagicDNS on (tail1.ts.net)', 'phone', '<b>exit</b>', 'in use', 'android']) has(env, want);
  const links = env.byId.main.all().filter((e) => e.tagName === 'A' && e.getAttribute('target') === '_blank' && !e.hidden).map((e) => e.getAttribute('href'));
  assert.deepEqual(links, ['http://100.64.0.5:8080/', 'http://nmb-box.tail1.ts.net:8080/']);
  assert.equal(Element.sinks.length, 0, 'markup was written');
  env.box.post = (u) => (u === '/api/tailscale/set' ? json(200, structuredClone(st)) : null);
  field(env, 'tailscale_ssh').checked = true;
  field(env, 'accept_dns').checked = false;
  field(env, 'ts_password').value = 'right-password';
  button(env, 'Apply').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/tailscale/set').body, { tailscale_ssh: true, accept_dns: false, current_password: 'right-password' });
});

test('tailscale page: an auth key is checked, sent once with the password, and leaves the field', async () => {
  const st = { ...structuredClone(TS), state: 'needs_login', online: null };
  const env = await boot('/network/tailscale', { api: tsBox(() => structuredClone(st)) });
  field(env, 'auth_key').value = 'not-a-key';
  button(env, 'Log in with the key').on.click();
  await env.settle();
  has(env, 'This is not a Tailscale auth key (tskey-…).');
  assert.equal(field(env, 'auth_key').value, '');
  assert.equal(env.posts.length, 0);
  env.box.post = (u) => (u === '/api/tailscale/login_key' ? json(200, structuredClone(TS)) : null);
  field(env, 'auth_key').value = 'tskey-auth-kAbC1CNTRL-0123456789';
  field(env, 'ts_password').value = 'right-password';
  button(env, 'Log in with the key').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/tailscale/login_key').body, { auth_key: 'tskey-auth-kAbC1CNTRL-0123456789', current_password: 'right-password' });
  assert.equal(field(env, 'auth_key').value, '');
  has(env, 'State: connected · Online');
});

// AUTO follow-up: the automation page enables a field by config_meta, not by a value: unset keys
// (null, as config.get sends them) are editable and saved; the Ookla "Choose server" list.
function autoBox(more = {}) {
  const metas = {};
  const body = { 'speedtest.schedule_mode': 'scheduled', 'speedtest.schedule_cron': null, 'speedtest.automated_engine': 'all',
    'speedtest.mixed_engines': 'cloudflare', speedtest_server_id: null, iperf_target_host: null, iperf_port: 5201,
    idle_threshold_mode: 'percent', idle_threshold_percent: 2, idle_threshold_kbps: 500, 'data_cap.wired_mb': null,
    'data_cap.wifi_mb': null, 'data_cap.usb_mb': null, 'data_cap.lag_mb': null, 'data_cap.period': null, 'iperf.extra_servers': null,
    web_settings: 'on', ...more };
  for (const k of Object.keys(body)) if (k !== 'web_settings') metas[k] = { source: 'default', locked: false };
  body.config_meta = metas;
  return body;
}

test('automation: unset keys are editable; the server id is saved by its API name', async () => {
  const env = await boot('/speed/automation', { api: (u) => (u === '/api/config' ? autoBox() : u === '/api/automation' ? { schedule: { kind: 'interval' } } : null) });
  for (const name of ['server_id', 'iperf_host', 'iperf_port', 'gate_pct', 'gate_kbps', 'data_cap_wired_mb', 'data_cap_lag_mb', 'cron']) {
    assert.equal(field(env, name).disabled, false, name + ' is disabled');
  }
  assert.equal(field(env, 'server_id').value, '');
  env.box.post = (u) => (u === '/api/config' ? json(200, { saved_keys: [], warnings: [] }) : null);
  field(env, 'server_id').value = '2265';
  field(env, 'data_cap_wired_mb').value = '5000';
  field(env, 'current_password').value = 'right-password';
  env.submit();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/config');
  assert.deepEqual(p.body, { speedtest_server_id: '2265', 'data_cap.wired_mb': '5000', current_password: 'right-password' });
});

test('automation: a key missing from config_meta or locked stays read only', async () => {
  const b = autoBox();
  delete b.config_meta.speedtest_server_id;
  b.config_meta.iperf_port.locked = true;
  const env = await boot('/speed/automation', { api: (u) => (u === '/api/config' ? b : u === '/api/automation' ? {} : null) });
  assert.equal(field(env, 'server_id').disabled, true);
  assert.equal(field(env, 'iperf_port').disabled, true);
  assert.equal(field(env, 'iperf_host').disabled, false);
});

test('automation: Choose server lists Ookla servers, search filters, a pick fills the id, automatic empties it', async () => {
  const list = { servers: [{ id: 2265, sponsor: 'SzemerNet', location: 'Szeged', country: 'Hungary' },
    { id: 11500, sponsor: 'Digi', location: 'Timisoara', country: 'Romania', distance_km: 98.4 }, { id: 'x', sponsor: '<b>' }] };
  let gets = 0;
  const env = await boot('/speed/automation', { api: (u) => {
    if (u === '/api/automation/ookla_servers') { gets++; return list; }
    return u === '/api/config' ? autoBox({ speedtest_server_id: 11500 }) : u === '/api/automation' ? {} : null;
  } });
  assert.equal(gets, 1, 'a chosen server: the list is read at once');
  button(env, 'Choose server').on.click();
  await env.settle();
  assert.equal(gets, 2);
  const pick = field(env, 'ookla_pick');
  assert.deepEqual(pick.children.map((o) => o.text), ['Automatic (nearest)', '#2265 · SzemerNet · Szeged, Hungary', '#11500 · Digi · Timisoara, Romania · 98 km']);
  assert.equal(pick.value, '11500');
  field(env, 'ookla_find').value = 'hung';
  field(env, 'ookla_find').on.input();
  assert.equal(pick.children.length, 2);
  pick.value = '2265';
  pick.on.change();
  assert.equal(field(env, 'server_id').value, '2265');
  pick.value = '';
  pick.on.change();
  assert.equal(field(env, 'server_id').value, '');
});

test('automation: the server list says rate_limited and busy', async () => {
  let answer = refusal(429, 'rate_limited');
  const env = await boot('/speed/automation', { api: (u) => (u === '/api/automation/ookla_servers' ? { res: answer } : u === '/api/config' ? autoBox() : {}) });
  button(env, 'Choose server').on.click();
  await env.settle();
  answer = refusal(409, 'busy');
  button(env, 'Choose server').on.click();
  await env.settle();
  has(env, 'An Ookla test is running; try again when it has ended.');
});

// OOKLA-FAILOVER: the fallback list from the server list with the password, the health per id,
// the warning for a chosen id Ookla no longer lists, the note for a server that seems gone.
test('automation: fallback list, health, a chosen server missing from the list, gone', async () => {
  const list = { servers: [{ id: 2265, sponsor: 'SzemerNet', location: 'Szeged', country: 'Hungary' }, { id: 47964, sponsor: 'WiNext', location: 'Szeged', country: 'Hungary' }],
    health: [{ id: 47964, state: 'failing', fails: 2 }] };
  const auto = { ookla_failover: { ids: [], auto: true, health: [], gone: 999 } };
  const env = await boot('/speed/automation', { api: (u) => (u === '/api/automation/ookla_servers' ? list
    : u === '/api/config' ? autoBox({ speedtest_server_id: 999 }) : u === '/api/automation' ? structuredClone(auto) : null) });
  has(env, 'Ookla no longer lists your chosen server #999: pick another.');
  has(env, 'Your chosen Ookla server #999 failed in 3 runs in a row and seems gone: pick another.');
  const pick = field(env, 'ookla_pick');
  assert.ok(pick.children.some((o) => o.text === '#47964 · WiNext · Szeged, Hungary · failing'), pick.children.map((o) => o.text).join('|'));
  button(env, 'Add the server chosen in the list').on.click();
  has(env, 'Choose a server in the list first.');
  pick.value = '2265';
  button(env, 'Add the server chosen in the list').on.click();
  pick.value = '47964';
  button(env, 'Add the server chosen in the list').on.click();
  field(env, 'ookla_fallback_auto').checked = false;
  env.box.post = (u) => (u === '/api/automation/ookla_fallback' ? json(200, { ookla_failover: { ids: [2265, 47964], auto: false, health: [], gone: 0 } }) : null);
  field(env, 'current_password').value = 'right-password';
  button(env, 'Save the fallback list').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/automation/ookla_fallback').body, { ids: ['2265', '47964'], auto: false, current_password: 'right-password' });
  assert.equal(field(env, 'current_password').value, '');
  has(env, 'Saved.');
});

test('dashboard and speed page: a server that seems gone; a result with a fallback', async () => {
  const env = await boot('/', { api: (u) => (u === '/api/automation' ? { schedule: { mode: 'scheduled', kind: 'interval' }, ookla_failover: { gone: 2265 } } : null) });
  await env.settle();
  has(env, 'Your chosen Ookla server #2265 seems gone: pick another on the Automation page.');
  const row = { id: 1, ts: 1764800000000, status: 'ok', engine: 'ookla', trigger: 'schedule', server_name: 'WiNext', server_fallback: { from: 2265, reason: 'server_not_found', used: 47964 } };
  const sp = await boot('/speed', { api: (u) => (u.startsWith('/api/speed/results') ? results([row]) : null) });
  assert.ok(mainText(sp).some((t) => t.startsWith('WiNext · fallback from #2265 (')), mainText(sp).join(' | '));
});

// SMALLGAPS c: the backup, VPN and network tables become stacked rows under 30rem: each cell of
// a row made through the shell's rows carries its column's heading, also after a refill.
const labelled = (env, label) => env.made.filter((e) => e.tagName === 'TD' && e.dataset.label === label);
test('phone layout: vpn peers and stored backups carry their column labels; the tables stack', async () => {
  const wg = { supported: true, running: true, peers: [{ name: 'phone', ipv4: '10.9.0.2' }, { name: 'tab', ipv4: '10.9.0.3' }] };
  const vpn = await boot('/vpn', { api: (u) => (u === '/api/wg' ? structuredClone(wg) : null) });
  const names = labelled(vpn, 'Device');
  assert.deepEqual(names.map((td) => td.textContent), ['phone', 'tab']);
  assert.equal(names[0].parentNode.parentNode.parentNode.dataset.stack, '1');
  const stored = { stored: [{ slot: 1, made_ts: 1764800000, parts: ['config'] }] };
  const bk = await boot('/backup', { api: (u) => (u === '/api/backup/stored' ? structuredClone(stored) : null) });
  assert.deepEqual(labelled(bk, 'Slot').map((td) => td.textContent), ['1']);
});

// SMALLGAPS e: a read-only system image is named so on the maintenance page, not as 0 % free.
test('maintenance: a read-only image says so; a writable folder shows its free room', async () => {
  const st = { disks: [{ path: '/', free_pct: 0, free_mib: 0, read_only: true }, { path: '/var', free_pct: 80, free_mib: 4000, read_only: false }] };
  const env = await boot('/maintenance', { api: (u) => (u === '/api/system/maintenance' ? structuredClone(st) : null) });
  has(env, 'Read-only system image (always full; not checked)');
  has(env, '80 % · 4000 MiB');
  assert.ok(!mainText(env).includes('0 % · 0 MiB'));
});

// HEAL slice 3: the self test's lines, a broken settings file with a good copy gets a Put back
// button that posts the file of the list; the automatic restart is saved as numbers; the heal
// steps are listed with who asked.
test('maintenance: self-heal audit, restore of a broken settings file, automatic restart, steps', async () => {
  const st = { files: ['bot-settings.conf', 'box-settings.conf'], audit: [{ verdict: 'FAIL', name: 'settings box-settings.conf', detail: 'broken' }],
    heal: { policy: { on: false, failures: 3, minutes: 10 }, rollback: 'no_previous',
      settings: [{ file: 'bot-settings.conf', state: 'ok', good: true }, { file: 'box-settings.conf', state: 'broken', good: true, good_at: 1764800000 }],
      history: [{ at: 1764800000, tier: 3, action: 'nmbd_rollback', target: 'nmbd', by: 'auto', result: 'refused', reason: 'no_previous' }] } };
  const env = await boot('/maintenance', { api: (u) => (u === '/api/system/maintenance' ? structuredClone(st) : null) });
  has(env, 'settings box-settings.conf');
  has(env, 'nmbd crash-looped and no previous version is kept.');
  has(env, 'no previous version is kept');
  has(env, 'automatic');
  const puts = env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.text === 'Put back');
  assert.equal(puts.length, 1, 'only the broken file has a Put back button');
  env.box.confirm = true;
  puts[0].on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/system/maintenance/settings_restore');
  assert.deepEqual(p && p.body, { file: 'box-settings.conf', confirm: 'YES' });
  button(env, 'Save').on.click();
  await env.settle();
  const a = env.posts.find((x) => x.u === '/api/system/maintenance/auto');
  assert.deepEqual(a && a.body, { on: false, failures: 3, minutes: 10, confirm: 'YES' });
});

// P-09t: the theme package's layout, density and icon set become classes of fixed lists on the html element.
test('theme frame: the active theme\'s layout, density and icons are html classes; a word outside the lists is the first word', async () => {
  const active = { id: 'pkg', layout: 'top', density: 'compact', icons: 'solid' };
  const env = await boot('/', { themeLink: true, api: (u) => (u === '/api/theme/active' ? active : null) });
  let cl = document.documentElement.classList;
  assert.ok(env.byId.theme.href.startsWith('/api/theme/active.css?v=') && !env.byId.theme.disabled, 'the sheet is linked');
  assert.deepEqual([...cl.all].sort(), ['nmb-density-compact', 'nmb-icons-solid', 'nmb-layout-top']);
  const odd = { id: 'x', layout: 'floating" onload="x', density: 'compact', icons: 'none' };
  await boot('/', { themeLink: true, api: (u) => (u === '/api/theme/active' ? odd : null) });
  cl = document.documentElement.classList;
  assert.deepEqual([...cl.all].sort(), ['nmb-density-compact', 'nmb-icons-none', 'nmb-layout-side']);
});

// ADDONS-FIX: the shipped add-on files are listed with their colours; Install offers one (the
// offer then asks as for an upload), Use and Remove once installed; no theme is built in but AMOLED.
test('appearance: available extensions offer, use and remove shipped files', async () => {
  const list = { builtin: 'amoled', effective: 'amoled', broken: 0, offers: [], themes: [
    { id: 'navy', name: 'Navy', state: 'ok', colors: { bg: '#0b101b' } }] };
  const shipped = { available: [
    { file: 'gaming-router.nmbtheme', id: 'gaming-router', name: 'Gaming router', version: '1.0.0', signed: false, state: 'shipped', installed: '', colors: { bg: '#09090b', text: 'red;x' } },
    { file: 'navy.json', id: 'navy', name: 'Navy', version: '1.0.0', signed: false, state: 'shipped', installed: '1.0.0', colors: { bg: '#0b101b' } }] };
  const env = await boot('/appearance', { confirm: true, api: (u) => (u === '/api/theme' ? list : u === '/api/theme/shipped' ? shipped : u === '/api/theme/active' ? { id: 'amoled' } : null),
    post: (u, b) => (u === '/api/theme/shipped/offer' || u === '/api/theme/select' || u === '/api/theme/remove' ? json(200, {}) : null) });
  has(env, 'Available extensions');
  has(env, 'Gaming router');
  assert.ok(!env.byId.main.all().some((e) => e.value === 'red;x'), 'a colour that is not #rrggbb is used');
  button(env, 'Install').on.click();
  await env.settle();
  assert.deepEqual(env.posts.at(-1).body, { name: 'gaming-router.nmbtheme' });
  const use = env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.text === 'Use this theme');
  use.at(-1).on.click();
  await env.settle();
  assert.deepEqual(env.posts.at(-1).body, { id: 'navy' });
  const rm = env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.text === 'Remove');
  rm.at(-1).on.click();
  await env.settle();
  assert.deepEqual(env.posts.at(-1).body, { id: 'navy', confirm: 'YES' });
});

// P-09t slice 3: an offer is previewed on this tab only (its own sheet and frame), Stop preview
// returns to the chosen theme, and one button goes back to the default look.
test('appearance: preview of an offer, stop preview, and back to the default look', async () => {
  const h = 'ab'.repeat(16);
  const list = { builtin: 'amoled', effective: 'gaming-router', broken: 0, themes: [], offers: [
    { offer: h, id: 'slate', name: 'Slate', state: 'offered', signed: false, layout: 'top', density: 'roomy', icons: 'line', colors: {} }] };
  const env = await boot('/appearance', { themeLink: true, api: (u) => (u === '/api/theme' ? list : u === '/api/theme/active' ? { id: 'x', layout: 'side' } : null),
    post: (u, b) => (u === '/api/theme/select' ? json(200, { effective: b.id }) : null) });
  const cl = document.documentElement.classList;
  button(env, 'Preview').on.click();
  assert.equal(env.byId.theme.href, '/api/theme/offer.css?offer=' + h);
  assert.ok(cl.contains('nmb-layout-top') && cl.contains('nmb-density-roomy'));
  assert.equal(button(env, 'Stop preview').hidden, false);
  button(env, 'Stop preview').on.click();
  await env.settle();
  assert.ok(env.byId.theme.href.startsWith('/api/theme/active.css?v='), 'the preview did not end');
  assert.ok(cl.contains('nmb-layout-side'));
  button(env, 'Back to the default look').on.click();
  await env.settle();
  assert.deepEqual(env.posts.at(-1), { u: '/api/theme/select', headers: env.posts.at(-1).headers, body: { id: 'amoled' } });
  assert.equal(env.posts.at(-1).headers['X-NMB-CSRF'], CSRF);
});

// TERMS: the Ookla card shows the state; nothing is ticked for the owner; accept posts only
// after every point is ticked, with the password; a link of the answer that is not https is
// not made a link.
test('engines: Ookla terms are accepted only with every point ticked', async () => {
  const st = { ookla: { state: 'not_accepted', version: '1.2.0', summary_version: 1, helper: 'ok',
    links: { eula: 'https://www.speedtest.net/about/eula', terms: 'javascript:alert(1)', privacy: 'https://www.speedtest.net/about/privacy' } } };
  const env = await boot('/speed/engines', { api: (u) => (u === '/api/speed/terms' ? structuredClone(st) : null) });
  has(env, 'Terms not accepted');
  const boxes = env.inputs().filter((i) => i.type === 'checkbox');
  assert.ok(boxes.length >= 3 && boxes.every((b) => b.checked !== true), 'a box was ticked for the owner');
  const links = env.byId.main.all().filter((e) => e.tagName === 'A').map((a) => a.getAttribute('href'));
  assert.deepEqual(links, ['https://www.speedtest.net/about/eula', 'https://www.speedtest.net/about/privacy']);
  button(env, 'I accept').on.click();
  await env.settle();
  assert.equal(env.posts.length, 0);
  has(env, 'Tick every point first.');
  boxes.slice(0, 3).forEach((b) => { b.checked = true; });
  env.inputs().find((i) => i.type === 'password').value = 'pw';
  button(env, 'I accept').on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/speed/terms/ookla/accept');
  assert.deepEqual(p.body, { personal_use: true, licence: true, privacy: true, current_password: 'pw' });
});

// M-13: the OONI card: nothing ticked for the owner; no post without the risks tick; the upload
// is its own tick and stays false unless ticked; a missing runner is named.
test('engines: OONI consent needs the risks tick; upload is off unless ticked', async () => {
  const st = { ookla: { state: 'running', version: '1.2.0', helper: 'ok', links: {} },
    ooni: { state: 'not_accepted', version: 'v3.31.1', upload: false, service: 'missing' } };
  const env = await boot('/speed/engines', { api: (u) => (u === '/api/speed/terms' ? structuredClone(st) : null) });
  has(env, 'OONI Probe');
  const card = env.byId.main.all().find((e) => e.tagName === 'SECTION' && e.dataset.state === 'not_accepted' && e.textContent.includes('OONI'));
  const inCard = (tag) => card.all().filter((e) => e.tagName === tag);
  const boxes = inCard('INPUT').filter((i) => i.type === 'checkbox');
  assert.ok(boxes.every((b) => b.checked !== true), 'a box was ticked for the owner');
  const accept = inCard('BUTTON').find((b) => b.textContent === 'I accept');
  accept.on.click();
  await env.settle();
  assert.equal(env.posts.length, 0);
  boxes.find((b) => b.parentNode.textContent.includes('I understand the risks')).checked = true;
  inCard('INPUT').find((i) => i.type === 'password').value = 'pw';
  accept.on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/speed/terms/ooni/accept');
  assert.deepEqual(p.body, { risks: true, upload: false, current_password: 'pw' });
});

// TERMS slice 2: the RTR card accepts only the version read from RTR, after the owner's tick.
test('engines: RTR terms are accepted in the version read, only after the tick', async () => {
  const st = { ookla: { state: 'running', version: '1.2.0', helper: 'ok', links: {} }, rtr: { state: 'not_accepted', service: 'c01.netztest.at' } };
  const env = await boot('/speed/engines', { api: (u) => {
    if (u === '/api/speed/terms') return structuredClone(st);
    if (u === '/api/speed/terms/rtr/terms') return { version: 231018, url: 'https://www.netztest.at/tc' };
    return null;
  } });
  has(env, 'c01.netztest.at');
  const reads = env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.textContent === 'Read terms');
  reads[1].on.click();
  await env.settle();
  has(env, "RTR's current terms: version 231018");
  const accept = env.byId.main.all().filter((e) => e.tagName === 'BUTTON' && e.textContent === 'I accept')[1];
  accept.on.click();
  await env.settle();
  assert.equal(env.posts.length, 0);
  const tickBox = env.inputs().filter((i) => i.type === 'checkbox').find((b) => b.parentNode.textContent.includes('RTR-NetTest'));
  tickBox.checked = true;
  env.inputs().filter((i) => i.type === 'password')[1].value = 'pw';
  accept.on.click();
  await env.settle();
  const p = env.posts.find((x) => x.u === '/api/speed/terms/rtr/accept');
  assert.deepEqual(p.body, { terms_version: 231018, current_password: 'pw' });
});

// LEFTOVERS-1 item 3: the last import of the SD card's nmb.conf from the helper's status, read
// only; without one nothing is shown.
const bootPage = (...a) => boot(...a);
test('settings: the SD card import line from /api/system/maintenance', async () => {
  const boot = { dir: '/boot/firmware', result: 'imported', keys: ['web.language', 'iperf.duration'], refused: ['telegram.token:secret'], at: 1764849600 };
  const env = await bootPage('/speed/settings', { api: settingsBox(CONFIG, { '/api/system/maintenance': () => ({ boot }) }) });
  has(env, 'SD card settings: last import 2025-12-04 12:00:00 UTC, 2 keys taken, 1 refused. telegram.token:secret');
  const none = await bootPage('/speed/settings', { api: settingsBox(CONFIG, { '/api/system/maintenance': () => ({}) }) });
  assert.ok(!mainText(none).includes('SD card'), 'a line without an import');
});

// LEFTOVERS-1 item 4: an OONI run of one group; a website address goes only with the websites group.
test('engines: OONI run with a group and, for websites only, an address', async () => {
  const st = { ookla: { state: 'running', version: '1.2.0', helper: 'ok', links: {} },
    ooni: { state: 'installed', version: 'v3.31.1', upload: false, service: 'ok', program: 'ready' } };
  const env = await boot('/speed/engines', { api: (u) => (u === '/api/speed/terms' ? structuredClone(st) : u === '/api/ooni/status' || u === '/api/ooni/results' ? {} : null),
    post: (u) => (u === '/api/ooni/run' ? json(202, {}) : null) });
  const sel = env.byId.main.all().find((e) => e.tagName === 'SELECT' && e.parentNode.textContent.startsWith('Tests'));
  const url = env.inputs().find((i) => i.name === 'ooni_url');
  const run = env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.textContent === 'Run now');
  const runs = [];
  for (const [group, want] of [['', {}], ['websites', { group: 'websites', url: 'https://example.com/' }], ['im', { group: 'im' }]]) {
    sel.value = group;
    sel.on.change();
    url.value = ' https://example.com/ ';
    run.on.click();
    await env.settle();
    runs.push([env.posts.filter((x) => x.u === '/api/ooni/run').at(-1).body, want]);
  }
  for (const [got, want] of runs) assert.deepEqual(got, want);
});

// LEFTOVERS-1 item 6: the USB uplink's interface is a field of the LAN/WAN settings; a change
// goes with the other changed keys to POST /api/network/settings.
test('lanwan: USB uplink interface field', async () => {
  const env = await boot('/network/settings', { api: (u) => (u === '/api/network/settings' ? { values: { 'usb_uplink.interface': 'auto' }, locked: [] } : null),
    post: (u) => (u === '/api/network/settings' ? json(200, { change_id: 'c1' }) : null) });
  const f = field(env, 'usb_uplink.interface');
  assert.equal(f.value, 'auto');
  has(env, 'USB interface (auto: the device found)');
  f.value = 'usb0';
  env.inputs().find((i) => i.type === 'password' && i.autocomplete === 'current-password').value = 'pw';
  env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.textContent === 'Apply').on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((x) => x.u === '/api/network/settings').body, { 'usb_uplink.interface': 'usb0', current_password: 'pw' });
});

// BOT-LIVE: the dashboard says "Telegram bot not set up" with a link to its page while the
// helper is installed and the bot is not configured; not once it is, nor without the helper.
test('dashboard: Telegram bot not set up hint links to its page', async () => {
  const hint = async (tg) => {
    const env = await boot('/', { api: (u) => (u === '/api/telegram' ? tg : null) });
    await env.settle();
    const a = env.byId.main.all().find((e) => e.tagName === 'A' && e.getAttribute('href') === '/system/telegram');
    assert.ok(a, 'no link');
    assert.equal(a.text, texts['dashboard.bot_unset']);
    return !a.parentNode.hidden;
  };
  assert.equal(await hint({ helper: 'ok' }), true);
  assert.equal(await hint({ helper: 'ok', status: { installed: true, configured: false } }), true);
  assert.equal(await hint({ helper: 'ok', status: { installed: true, configured: true } }), false);
  assert.equal(await hint({ helper: 'missing' }), false);
});

// BOT-LIVE: Pair shows the one-time code; a pending chat shows its last digits and Confirm, which
// posts the password; each allowed chat has Remove, which posts its place and last digits.
test('telegram: pairing code, confirm with password, remove a chat', async () => {
  const tg = { helper: 'ok', status: { installed: true, active: 'active', token_set: true, chats: 2, configured: true,
    paired: [{ slot: 0, tail: '0007' }, { slot: 1, tail: '4542' }, { slot: 'x', tail: '<b>' }], pending: { tail: '9911', seen: 1, until: 2 } } };
  const env = await boot('/system/telegram', { api: (u) => (u === '/api/telegram' ? tg : null) });
  env.box.post = (u) => (u === '/api/telegram/pair' ? json(202, { id: 'abababababababab', code: 'TTTT2345', until: 1764849600 }) : null);
  await env.settle();
  const all = () => env.byId.main.all();
  const button = (text) => all().find((e) => e.tagName === 'BUTTON' && e.text === text);
  button(texts['telegram.pair']).on.click();
  await env.settle();
  assert.ok(all().some((e) => e.textContent.includes('TTTT2345') && !e.hidden), 'no code shown');
  assert.ok(all().some((e) => e.textContent === texts['telegram.pending'].replace('{tail}', '9911')));
  const items = all().filter((e) => e.tagName === 'LI');
  assert.deepEqual(items.map((li) => li.textContent.startsWith('…')), [true, true], 'a forged row shown');
  items[1].children[0].on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((p) => p.u === '/api/telegram/remove').body, { slot: 1, tail: '4542' });
  const pw = all().filter((e) => e.type === 'password').pop();
  pw.value = 'right-password';
  button(texts['telegram.confirm']).on.click();
  await env.settle();
  assert.deepEqual(env.posts.find((p) => p.u === '/api/telegram/confirm').body, { current_password: 'right-password' });
  assert.equal(pw.value, '');
});
