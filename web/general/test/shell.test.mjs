// Tests of the general build's shell and page modules (package U-01-1) without a browser: node's
// own test runner and a small stand-in for the DOM, fetch and EventSource. The fake box answers
// as S-01g does (session answer, JSON error body, CSRF header) and, when asked, without the
// stream route (S-01g-3 not merged), so the polling fallback is tested too.
// Run: node --test web/general/test/
import test from 'node:test';
import assert from 'node:assert/strict';
import { copyFileSync, mkdtempSync, readFileSync } from 'node:fs';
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
  copyFileSync(path.join(web, 'shell', 'shell.js'), out.shell);
  for (const p of tables.pages) {
    out[p.id] = path.join(dir, p.id + '.mjs');
    copyFileSync(path.join(web, 'pages', p.id, 'page.js'), out[p.id]);
  }
  return out;
}

class Element {
  constructor(tag) {
    Object.assign(this, { tagName: tag.toUpperCase(), children: [], parentNode: null, attrs: new Map(), dataset: {}, className: '', hidden: false, text: '', writes: 0, value: '' });
  }
  get textContent() { return this.text + this.children.map((c) => c.textContent).join(''); }
  set textContent(v) { this.children = []; this.text = String(v); this.writes++; }
  get firstChild() { return this.children[0] || null; }
  get nextSibling() { const s = this.parentNode ? this.parentNode.children : []; return s[s.indexOf(this) + 1] || null; }
  appendChild(c) { return this.insertBefore(c, null); }
  insertBefore(c, ref) {
    if (c.parentNode) c.parentNode.removeChild(c);
    this.children.splice(ref ? this.children.indexOf(ref) : this.children.length, 0, c);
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

const json = (status, body) => ({ ok: status >= 200 && status < 300, status, json: async () => body });
const refusal = (status, code, more = {}) => json(status, { error: { code, key: 'api.error.' + code, ...more } });

// boot starts the shell at an address against a fake S-01g box; box.* change how it answers.
async function boot(address, box = {}) {
  const env = { made: [], pushed: [], fetched: [], posts: [], sources: [], listeners: {},
    box: { session: true, mustChange: false, stream: true, ...box } };
  const byId = { live: new Element('span'), notice: new Element('p'), main: new Element('main'), logout: new Element('button') };
  byId.logout.hidden = true;
  byId.notice.hidden = true;
  const menu = tables.pages.map((p) => { const a = new Element('a'); a.setAttribute('href', p.path); return a; });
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
    documentElement: { dataset: { manifest: JSON.stringify(manifest) } }, title: '', hidden: false,
    createElement(tag) { const e = new Element(tag); env.made.push(e); return e; },
    getElementById: (id) => byId[id], querySelectorAll: () => menu,
    addEventListener(name, fn) { env.listeners[name] = fn; },
  };
  globalThis.window = { addEventListener(name, fn) { env.win = env.win || {}; env.win[name] = fn; } };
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
  assert.equal(env.inputs().length, 0, 'the password fields stay');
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
  for (const want of ['0.8 %', '9.46 ms', '15.9 ms', '0.73 ms', '192.0.2.1', 'gateway', '2.5 %', '40.2 ms', 'no data', '2', '1 min 25 s', '99.5 %',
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
  env.box.post = (u) => (u === '/api/settings/save' ? refusal(401, 'bad_credentials') : null);
  env.box.api = (u) => (u === '/api/settings' ? { values: [{ field: 'duration', value: 10, source: 'default', min: 1, max: 30 }] } : null);
  await env.settle();
  env.byId.main.all().find((e) => e.tagName === 'FORM').on.submit({ preventDefault() {} });
  await env.settle();
  assert.equal(document.title, 'Speed test settings – NetworkMeasureBox', 'the page was left');
  const env2 = await boot('/outages');
  assert.ok(env2.inputs().length === 0);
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
  env.live().emit('status', { system_info: { firmware_version: evil }, target_stats: [{ target_id: 1, label: evil }], line: { state: '<b>' } });
  assert.equal(env.byId.live.textContent, 'Unknown', 'a state that is not a code word is not shown');
  assert.ok(mainText(env).includes(evil));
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

test('speed page: rows from status.speed_tests, start and stop follow is_measuring, the job state of the speed topic', async () => {
  const env = await boot('/speed');
  assert.equal(env.live().url, '/api/stream?topics=status,speed');
  env.live().emit('status', status);
  const shown = mainText(env);
  for (const want of ['2026-11-28 13:03:20 UTC', '93.5 Mbit/s', '8.10 ms', 'speed.example', 'scheduled', 'Failed', 'manual', 'Next scheduled test: 2026-11-28 18:20:00 UTC']) {
    assert.ok(shown.includes(want), `"${want}" is not shown; shown: ${shown.join(' | ')}`);
  }
  const btn = (text) => env.byId.main.all().find((e) => e.tagName === 'BUTTON' && e.text === text);
  assert.equal(btn('Start a test now').hidden, false);
  assert.equal(btn('Stop my test').hidden, true);
  env.live().emit('status', { ...status, is_measuring: true });
  assert.equal(btn('Start a test now').hidden, true);
  assert.equal(btn('Stop my test').hidden, false);
  env.live().emit('speed', { state: 'queued' });
  assert.ok(mainText(env).includes('Your test waits for its turn'));
});

test('outages page: outage_start and outage_end events of events.list are joined by outage number', async () => {
  const env = await boot('/outages', { api: (u) => {
    if (u === '/api/events?kind=outage_start&limit=100') return { events: [{ id: 9, ts: 1795874400000, kind: 'outage_start', params: { outage: 8, cause: 'all_targets_lost' } },
      { id: 5, ts: 1795871400000, kind: 'outage_start', params: { outage: 7, cause: 'new_cause' } }] };
    if (u === '/api/events?kind=outage_end&limit=100') return { events: [{ id: 6, ts: 1795871442500, kind: 'outage_end', params: { outage: 7, duration_ms: 42500 } }] };
    return null;
  } });
  env.live().emit('status', status);
  const shown = mainText(env);
  for (const want of ['2026-11-28 14:00:00 UTC', 'in progress', 'all targets lost', '2026-11-28 13:10:00 UTC', '2026-11-28 13:10:42 UTC', '42 s', 'Code: new_cause',
    'Outages in the report period: 2, together 1 min 25 s.']) {
    assert.ok(shown.includes(want), `"${want}" is not shown; shown: ${shown.join(' | ')}`);
  }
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

// M4: a code the box sends is looked up only among the page's own words, never a prototype member.
test('settings: codes like constructor or __proto__ are not words of the page', async () => {
  const env = await boot('/speed/settings', { api: (u) => (u === '/api/settings' ? { web_settings: 'constructor', values: [
    { field: 'constructor', value: 1, source: 'default' },
    { field: '__proto__', value: 1, source: 'default' },
    { field: 'duration', value: 10, source: 'toString', min: 1, max: 30 }] } : null) });
  await env.settle();
  const labels = env.byId.main.all().filter((e) => e.tagName === 'LABEL').map((e) => e.text);
  assert.ok(labels.includes('Test time (seconds)'));
  assert.equal(env.byId.main.all().filter((e) => e.tagName === 'INPUT' && e.name !== 'password').length, 1, 'a field named by a prototype member was made');
  for (const s of mainText(env)) assert.ok(!/function|\[object/.test(s), 'a prototype member was shown: ' + s);
});
