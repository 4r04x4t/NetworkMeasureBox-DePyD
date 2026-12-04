// NetworkMeasureBox Web UI shell of the general build (roadmap 4.4A; package U-01-1). It talks to
// the S-01g API only (session routes, the CSRF token on every POST, JSON bodies, the error body of F-04e 4.8) and owns the texts, the page addresses, the one live stream per tab (polling while the stream route is absent), the header, the login and the change-password views. A page module exports {id, mount(ctx), update(topic, value), unmount()} and reaches the box through ctx only.
const doc = document;
const man = JSON.parse(doc.documentElement.dataset.manifest);
const texts = Object.create(null);
const [bundles, modules, last] = [new Map(), new Map(), new Map()];
const [PRODUCT, OWNER, MIN_PASSWORD, MAX_PASSWORD, MAX_USER] = ['NetworkMeasureBox', 'admin', 10, 128, 64];
const [POLL_MS, CLOSED, JSON_TYPE] = [5000, 2, 'application/json'];
const POLL_ROUTES = new Map([['status', '/api/status']]);
const [TOAST_MS, TOAST_FAIL_MS, MAX_TOASTS] = [5000, 9000, 4];
let [current, stream, streamTopics, polling, opening, csrf, mustChange] = [null, null, '', 0, 0, '', false];
let [inflight, trigger, dirty, boxAt] = [0, null, false, 0];
// GROUPS: the menu in four groups by page id (UX); a page of no group stays after them.
const GROUPS = [['nav.overview', ['dashboard']], ['nav.measure', ['speed', 'outages']],
  ['nav.network', ['network', 'lanwan', 'vpn', 'remote']], ['nav.system', ['settings', 'backup', 'update', 'account']]];
const byId = (id) => doc.getElementById(id) || null;
const fill = (text, params) => text.replace(/\{([a-z_]+)\}/g, (m, name) => (params && name in params ? String(params[name]) : m));
// t(key, params): the text of a key in the page language; a key without a text is shown marked.
function t(key, params) {
  if (key in texts) return fill(texts[key], params);
  return fill(texts['common.unknown_text'] || '{key}', { key });
}
// code(group, value): the text of a code of the box; an unknown code is shown as it is, marked.
function code(group, value) {
  const key = 'code.' + group + '.' + value;
  return key in texts ? texts[key] : fill(texts['common.unknown_code'] || '{code}', { code: String(value) });
}
function loadTexts(url) {
  if (!bundles.has(url)) {
    bundles.set(url, fetch(url).then((r) => (r.ok ? r.json() : Promise.reject(new Error('texts')))).then((b) => Object.assign(texts, b)));
  }
  return bundles.get(url);
}
function el(tag, cls, text) {
  const e = doc.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined && text !== null) e.textContent = String(text);
  return e;
}
function add(parent, ...children) {
  for (const c of children) if (c) parent.appendChild(c);
  return parent;
}
function bind(node, value) {
  const s = value === null || value === undefined ? '' : String(value);
  if (node.textContent !== s) node.textContent = s;
}
function state(node, value) { if (node.dataset.state !== String(value || '')) node.dataset.state = String(value || ''); }
function show(node, on) { if (node.hidden === on) node.hidden = !on; }
function say(msg, key, params) { show(msg, Boolean(key)); bind(msg, key ? t(key, params) : ''); }
// rows(tbody, items, key, make, update): a keyed list patched in place (insert, move, remove).
function rows(body, items, key, make, update) {
  const have = new Map();
  for (const tr of Array.from(body.children)) have.set(tr.dataset.key, tr);
  let at = body.firstChild;
  for (const item of items) {
    const k = String(key(item));
    let tr = have.get(k);
    if (tr) have.delete(k);
    else {
      tr = make(item);
      tr.dataset.key = k;
    }
    update(tr, item);
    if (tr !== at) body.insertBefore(tr, at);
    else at = at.nextSibling;
  }
  for (const tr of have.values()) body.removeChild(tr);
}
function field(labelKey, type, name, autocomplete) {
  const input = el('input');
  input.type = type;
  input.name = name;
  input.autocomplete = autocomplete;
  input.maxLength = MAX_PASSWORD;
  return { label: add(el('label', '', t(labelKey)), input), input };
}
function isNum(v) { return typeof v === 'number' && Number.isFinite(v); }
function fixed(v, digits) { return v.toFixed(digits).replace('.', texts['fmt.decimal'] || '.'); }
function two(n) { return (n < 10 ? '0' : '') + n; }
const fmt = {
  time(ms) {
    if (!isNum(ms) || ms <= 0) return null;
    const d = new Date(ms);
    const day = d.getUTCFullYear() + '-' + two(d.getUTCMonth() + 1) + '-' + two(d.getUTCDate());
    return t('fmt.utc', { time: day + ' ' + two(d.getUTCHours()) + ':' + two(d.getUTCMinutes()) + ':' + two(d.getUTCSeconds()) });
  },
  duration(ms) {
    if (!isNum(ms) || ms < 0) return null;
    const s = Math.floor(ms / 1000);
    if (s < 60) return t('fmt.seconds', { n: ms < 10000 ? fixed(ms / 1000, 1) : s });
    if (s < 3600) return t('fmt.min_s', { m: Math.floor(s / 60), s: s % 60 });
    if (s < 86400) return t('fmt.h_min', { h: Math.floor(s / 3600), m: Math.floor((s % 3600) / 60) });
    return t('fmt.d_h', { d: Math.floor(s / 86400), h: Math.floor((s % 86400) / 3600) });
  },
  ms: (us) => (isNum(us) ? t('fmt.ms', { n: fixed(us / 1000, us < 10000 ? 2 : 1) }) : null),
  mbit: (bps) => (isNum(bps) ? t('fmt.mbit', { n: fixed(bps / 1e6, bps < 1e7 ? 2 : 1) }) : null),
  percent: (part, whole) => (isNum(part) && isNum(whole) && whole > 0 ? t('fmt.percent', { n: fixed((100 * part) / whole, 1) }) : null),
  kb: (n) => (isNum(n) ? t('fmt.kb', { n }) : null),
  int: (n) => (isNum(n) ? String(n) : null),
};
const word = (v) => (typeof v === 'string' && /^[a-z_]{1,40}$/.test(v) ? v : '');
// issuesOf: the issues of an error body (F-04e 4.8) as {field, code}; field is a member name of the box's own grammar, code a code word; anything else is left out. At most 64.
const issueOK = (i) => i && typeof i === 'object' && typeof i.field === 'string' && /^[a-z0-9_.[\]]{1,80}$/.test(i.field) && word(i.code);
const issuesOf = (list) => (Array.isArray(list) ? list.slice(0, 64).filter(issueOK).map((i) => ({ field: i.field, code: i.code })) : []);
// failure(status, body): the refusal as the pages read it: the error code, its text key, every issue (and the first one's field and code), the wait the box asks for, the job it names. Nothing of the body is shown but through keys.
function failure(status, body) {
  const e = body && typeof body.error === 'object' && body.error ? body.error : {};
  const err = Object.assign(new Error('api'), { status, code: word(e.code), issues: issuesOf(e.issues) });
  err.key = err.code ? 'error.' + err.code : 'error.unreachable';
  [err.field, err.reason] = err.issues.length ? [err.issues[0].field, err.issues[0].code] : ['', ''];
  err.retry = isNum(e.retry_after_s) && e.retry_after_s >= 0 ? Math.ceil(e.retry_after_s) : null;
  const job = e.params && typeof e.params === 'object' ? e.params.job : '';
  err.job = typeof job === 'string' && /^[a-z0-9_-]{1,64}$/.test(job) ? job : '';
  return err;
}
// call(path, init): one JSON answer; only a 2xx with a JSON object is a success. A 401 for a missing or ended session shows the login; a wrong password of a re-check keeps the page.
async function call(path, init) {
  busy(1);
  try { return await request(path, init); } finally { busy(-1); }
}
async function request(path, init) {
  let r;
  try { r = await fetch(path, init); } catch (x) { throw failure(0, null); }
  let body = null;
  try { body = await r.json(); } catch (x) { body = null; }
  const ok = r.status >= 200 && r.status < 300 && body !== null && typeof body === 'object';
  if (ok) return body;
  const err = failure(r.status, body);
  if (r.status === 401 && err.code !== 'bad_credentials') loginView('error.' + (err.code || 'unauthenticated'));
  if (r.status === 403 && err.code === 'password_change_required' && !mustChange) {
    mustChange = true;
    passwordView();
  }
  throw err;
}
function api(path) { return call(path, { headers: { Accept: JSON_TYPE } }); }
// post(path, fields): one action; the fields as a JSON body, the session's CSRF token in its header. post(path, fields): one action; the fields as a JSON body, the session's CSRF token in its header. The button that started it is disabled and marked busy until the answer; the answer is a toast. A page that disables the button itself enables it again.
async function post(path, fields) {
  const headers = { Accept: JSON_TYPE, 'Content-Type': JSON_TYPE, 'X-NMB-CSRF': csrf };
  const [b, mine] = [trigger, trigger && !trigger.disabled];
  trigger = null;
  if (b) [b.disabled, b.dataset.busy] = [true, '1'];
  try {
    const body = await call(path, { method: 'POST', headers, body: JSON.stringify(fields || {}) });
    if (b) { dirty = false; toast('shell.toast_done', 'ok'); }
    return body;
  } catch (err) {
    if (b && err.status !== 401) toast(err.key, 'fail', { n: err.retry === null ? '' : err.retry });
    throw err;
  } finally {
    if (b && b.dataset.busy) [b.disabled, b.dataset.busy] = [mine ? false : b.disabled, ''];
  }
}
// busy(d): the progress bar at the top while any request of the tab runs.
function busy(d) { inflight = Math.max(0, inflight + d); if (byId('busy')) show(byId('busy'), inflight > 0); }
// toast(key, kind, params): a short message at the bottom; it goes by itself or on a click.
function toast(key, kind, params) {
  const box = byId('toasts');
  if (!box || !key) return;
  const [m, fail] = [el('p', 'toast', t(key, params)), kind === 'fail'];
  const drop = () => m.parentNode && m.parentNode.removeChild(m);
  [m.dataset.state, m.tabIndex] = [fail ? 'failed' : 'ok', 0];
  m.setAttribute('role', fail ? 'alert' : 'status');
  m.addEventListener('click', drop);
  while (box.children.length >= MAX_TOASTS) box.removeChild(box.firstChild);
  box.appendChild(m);
  wait(fail ? TOAST_FAIL_MS : TOAST_MS).then(drop);
}
// arm(e): the button a click or a submit starts; valid until the end of the task (capture phase, so the page's own handler that posts at once still finds it).
function arm(e) {
  const tg = e.target instanceof Element ? e.target : null;
  const b = e.submitter || (tg && tg.closest ? tg.closest('button') : null);
  if (!b || b.tagName !== 'BUTTON' || b.id === 'logout' || b.id === 'navtoggle') return;
  trigger = b;
  wait(0).then(() => { if (trigger === b) trigger = null; });
}
// onInput: a changed field of a page form is unsaved until a post started by a button succeeds.
function onInput(e) {
  const x = e.target;
  if (x && current && x.type !== 'password' && !(x.dataset && x.dataset.nodirty) && x.closest && x.closest('form')) dirty = true;
}
// leaving(): true when the open page may be left (no unsaved change, or the owner agrees).
function leaving() { return !dirty || window.confirm(t('shell.unsaved')) ? !(dirty = false) : false; }
function notice(key, params) { say(doc.getElementById('notice'), key, params); }
// wait(ms): resolves after ms; a timer that cannot run code from a string.
function wait(ms) { return new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done)); }
function onEvent(topic, data) {
  if (last.get(topic) === data) return;
  let value;
  try { value = JSON.parse(data); } catch (e) { return; }
  last.set(topic, data);
  if (topic === 'status') header(value);
  if (current && current.mod && current.def.topics.includes(topic)) {
    current.mod.update(topic, value);
    delete byId('main').dataset.loading;
  }
}
function stopLive() {
  if (stream) stream.close();
  stream = null;
  streamTopics = '';
  polling++;
}
// openLive: one EventSource for what the open page shows; nothing while the tab is hidden.
function openLive() {
  const topics = current && !doc.hidden ? current.def.topics.join(',') : '';
  if (topics === streamTopics) return;
  stopLive();
  if (!topics) return;
  streamTopics = topics;
  const s = new EventSource('/api/stream?topics=' + topics);
  stream = s;
  for (const topic of topics.split(',')) s.addEventListener(topic, (e) => onEvent(topic, e.data));
  s.addEventListener('open', () => notice(''));
  s.onerror = () => streamFailed(s, topics);
}
// streamFailed: a stream the box refused (closed for good) becomes polling while the session lives; a broken one is retried by the browser and said in the notice.
async function streamFailed(s, topics) {
  if (s !== stream) return;
  if (s.readyState !== CLOSED) {
    header(null);
    notice('shell.stream_lost');
    return;
  }
  s.close();
  stream = null;
  let live = false;
  try { live = (await readSession()).authenticated === true; } catch (e) { live = false; }
  if (!live) return loginView('error.session_expired');
  if (streamTopics === topics) poll(++polling, topics);
  return undefined;
}
// poll: every POLL_MS, each topic with a GET route of its shape (F-04e 4.12: status.get).
async function poll(turn, topics) {
  notice('shell.polling', { n: POLL_MS / 1000 });
  const routes = topics.split(',').filter((x) => POLL_ROUTES.has(x));
  while (turn === polling && !doc.hidden) {
    for (const topic of routes) {
      try {
        const body = await api(POLL_ROUTES.get(topic));
        if (turn === polling) onEvent(topic, JSON.stringify(body));
      } catch (e) {
        if (turn === polling) notice(e.key);
      }
    }
    await wait(POLL_MS);
  }
}
// header(status): status.line.state (contract addition, U-01 report); else unknown.
function header(status) {
  const line = status && typeof status.line === 'object' ? status.line : null;
  const s = line && typeof line.state === 'string' && /^[a-z_]{1,32}$/.test(line.state) ? line.state : 'unknown';
  head('live', code('line', s), s);
}
function head(id, text, st) { const e = doc.getElementById(id); if (e) [bind(e, text || ''), state(e, st), show(e, Boolean(text))]; }
function boxHeader() { if (Date.now() - boxAt < 60000) return null; boxAt = Date.now(); return api('/api/box/info').then((b) => [head('boxname', typeof b.name === 'string' ? b.name.slice(0, 64) : ''), head('mode', word(b.mode) && code('mode', b.mode), word(b.mode))], () => { boxAt = 0; }); } // name and mode of the box (GET /api/box/info, owner only; package BOXINFO), at most once a minute
function pageOf(pathname) { return man.pages.find((p) => p.path === pathname) || null; }
function langQuery() {
  const lang = new URLSearchParams(location.search).get('lang');
  return lang && man.langs.includes(lang) ? '?lang=' + lang : '';
}
// withLang keeps the chosen view language on an address that does not name one.
function withLang(search) {
  const lang = langQuery();
  if (!lang || new URLSearchParams(search).has('lang')) return search;
  return search ? search + '&' + lang.slice(1) : lang;
}
function title(key) { doc.title = t('shell.title', { page: t(key), product: PRODUCT }); }
function markMenu(pathname) {
  for (const a of doc.querySelectorAll('.menu a')) {
    if (a.getAttribute('href') === pathname) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  navOpen(false);
}
// groupMenu: the flat menu of the build put in its groups, each with a heading.
function groupMenu() {
  const nav = byId('menu');
  if (!nav || nav.dataset.grouped) return;
  nav.dataset.grouped = '1'; if (byId('navtoggle')) byId('navtoggle').setAttribute('aria-expanded', String(wide()));
  const links = new Map(Array.from(doc.querySelectorAll('.menu a')).map((a) => [a.getAttribute('href'), a]));
  for (const [key, ids] of GROUPS) {
    const list = ids.map((id) => man.pages.find((p) => p.id === id)).filter(Boolean).map((p) => links.get(p.path)).filter(Boolean);
    if (list.length) add(nav, add(el('div', 'group'), el('p', 'group-title', t(key)), ...list));
  }
}
const wide = () => Boolean(window.matchMedia && window.matchMedia('(min-width: 60rem)').matches);
// navOpen(on): the menu's state; on a narrow screen it is a panel over the page, on a wide one a side column that can be folded away.
function navOpen(on) {
  const b = byId('navtoggle');
  const w = wide();
  if (!b || !doc.body || (on === false && w)) return;
  const want = on === undefined ? !(w ? doc.body.dataset.nav !== 'folded' : doc.body.dataset.nav === 'open') : on;
  doc.body.dataset.nav = want ? 'open' : w ? 'folded' : '';
  b.setAttribute('aria-expanded', String(want));
}
function notFound(main) {
  title('page.notfound.title');
  const home = el('a', '', t('page.notfound.home'));
  home.setAttribute('href', '/');
  add(main, el('h1', '', t('page.notfound.title')), el('p', '', t('page.notfound.text')), add(el('p'), home));
}
function context(root, def) {
  return {
    root, t, code, fmt, el, add, bind, state, show, rows, api, post, notice, say, toast, refresh: readSession,
    param(name) {
      return def.params && def.params.includes(name) ? new URLSearchParams(location.search).get(name) : null;
    },
  };
}
// leave: the open page stops; nothing of it runs on.
function leave() {
  ++opening;
  if (current && current.mod) current.mod.unmount();
  current = null;
  stopLive();
  notice('');
  dirty = false;
  const main = doc.getElementById('main');
  main.replaceChildren();
  delete main.dataset.loading;
  return main;
}
// open(pathname): shows the page of an address; the module and its texts are loaded once.
async function open(pathname) {
  if (mustChange) return passwordView();
  const main = leave();
  const turn = opening;
  markMenu(pathname);
  const def = pageOf(pathname);
  if (!def) return notFound(main);
  title(def.title);
  add(main, el('p', 'loading', t('shell.loading')));
  main.dataset.loading = '1';
  try {
    if (!modules.has(def.module)) modules.set(def.module, import(def.module));
    const [loaded] = await Promise.all([modules.get(def.module), loadTexts(def.texts)]);
    if (turn !== opening) return undefined;
    main.replaceChildren();
    current = { def, mod: loaded.default };
    current.mod.mount(context(main, def));
    for (const topic of def.topics) {
      if (last.has(topic)) current.mod.update(topic, JSON.parse(last.get(topic)));
    }
    openLive();
  } catch (e) {
    modules.delete(def.module);
    if (turn === opening) { main.replaceChildren(); delete main.dataset.loading; notice('error.unreachable'); }
  }
  return undefined;
}
// readSession: the session answer; its CSRF token is kept for the POSTs of this tab, in memory only.
async function readSession() {
  const s = await api('/api/auth/session');
  csrf = s.authenticated === true && typeof s.csrf === 'string' ? s.csrf : '';
  mustChange = s.authenticated === true && s.must_change_password === true;
  return s;
}
function form(titleKey, introKey) {
  const main = leave();
  markMenu('');
  title(titleKey);
  const f = el('form', 'login');
  const msg = el('p', 'notice');
  msg.setAttribute('role', 'alert');
  msg.hidden = true;
  add(f, el('h1', '', t(titleKey)), introKey ? el('p', 'hint', t(introKey)) : null);
  add(main, f);
  return { f, msg };
}
// loginView(why): the login form in place of the page; the address is kept, so the page the address names opens after the login. The password goes in a POST body only.
function loginView(why) {
  csrf = '';
  mustChange = false;
  show(doc.getElementById('logout'), false);
  const { f, msg } = form('login.title', '');
  const user = field('login.username', 'text', 'username', 'username');
  user.input.value = OWNER;
  user.input.maxLength = MAX_USER;
  const pw = field('login.password', 'password', 'password', 'current-password');
  pw.input.required = true;
  const button = el('button', '', t('login.submit'));
  button.type = 'submit';
  add(f, user.label, pw.label, button, msg, el('p', 'hint', t('login.hint_plain_http')));
  if (why) say(msg, why);
  f.addEventListener('submit', (e) => {
    e.preventDefault();
    submitLogin(user.input, pw.input, button, msg);
  });
  pw.input.focus();
}
function loginKey(err) { return err.code === 'not_configured' ? 'error.no_login' : err.key; }
async function submitLogin(user, pw, button, msg) {
  button.disabled = true;
  const body = { username: user.value, password: pw.value };
  pw.value = '';
  try {
    await call('/api/auth/login', { method: 'POST', headers: { Accept: JSON_TYPE, 'Content-Type': JSON_TYPE }, body: JSON.stringify(body) });
    body.password = '';
    return enter(new URL(location.href));
  } catch (err) {
    body.password = '';
    button.disabled = false;
    say(msg, loginKey(err), { n: err.retry === null ? '' : err.retry });
  }
  return undefined;
}
// passwordView: the change-password screen; while the session says must_change_password, no page opens but this one.
function passwordView() {
  show(doc.getElementById('logout'), true);
  const { f, msg } = form('password.title', mustChange ? 'password.intro_initial' : '');
  const [cur, next, again] = [['current', 'current_password', 'current-password'], ['new', 'new_password', 'new-password'],
    ['repeat', 'repeat_password', 'new-password']].map(([k, n, a]) => field('password.' + k, 'password', n, a));
  for (const x of [cur, next, again]) x.input.required = true;
  next.input.minLength = MIN_PASSWORD;
  const button = el('button', '', t('password.submit'));
  button.type = 'submit';
  add(f, cur.label, next.label, again.label, el('p', 'hint', t('password.rule', { n: MIN_PASSWORD })), button, msg);
  f.addEventListener('submit', (e) => {
    e.preventDefault();
    submitPassword([cur.input, next.input, again.input], button, msg);
  });
  cur.input.focus();
}
// passwordFault: why the new password is refused before it is sent, or ''.
function passwordFault(cur, next, again) {
  if (next.length < MIN_PASSWORD) return 'password.too_short';
  return next !== again ? 'password.mismatch' : next === cur ? 'password.same' : '';
}
// PASSWORD_KEYS: the text of a refused change (S-01h D6) by its code, or by the new password's issue code; a wait the box names is said with its seconds; else the error's own text.
const PASSWORD_KEYS = new Map([['not_found', 'password.not_ready'], ['bad_credentials', 'password.bad_current'], ['weak', 'password.weak'],
  ['same', 'password.same'], ['length', 'password.too_short'], ['control_char', 'password.control_char']]);
const WAITS = ['login_locked', 'rate_limited'];
function passwordKey(err) {
  const by = err.code === 'invalid' ? err.reason : err.code;
  if (PASSWORD_KEYS.has(by)) return PASSWORD_KEYS.get(by);
  return WAITS.includes(err.code) && err.retry !== null ? 'shell.retry_after' : err.key;
}
async function submitPassword(inputs, button, msg) {
  const [cur, next, again] = inputs.map((i) => i.value);
  const fault = passwordFault(cur, next, again);
  for (const i of inputs) i.value = '';
  if (fault) return say(msg, fault, { n: MIN_PASSWORD });
  button.disabled = true;
  try {
    await post('/api/system/credentials', { current_password: cur, username: OWNER, password: next });
  } catch (err) {
    button.disabled = false;
    return say(msg, passwordKey(err), { n: err.retry === null ? MIN_PASSWORD : err.retry });
  }
  // the password is changed; a session that cannot be read now is a login with the new one
  try { await readSession(); } catch (e) { return loginView('password.changed_login'); }
  return enter(new URL(location.href));
}
async function logout() {
  try { await post('/api/auth/logout', {}); } catch (e) { csrf = ''; }
  loginView('login.logged_out');
}
// enter(url): the login, the change-password screen or the page, as the session says.
async function enter(url) {
  let s;
  try { s = await readSession(); } catch (e) { notice(e.key); return; }
  if (s.authenticated !== true) { loginView(''); return; }
  show(doc.getElementById('logout'), true);
  open(url.pathname).then(boxHeader);
}
function go(url, push) {
  if (push) history.pushState(null, '', url.pathname + withLang(url.search));
  open(url.pathname).then(() => doc.getElementById('main').focus()).then(boxHeader);
}
function onClick(e) {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const a = e.target instanceof Element ? e.target.closest('a[href]') : null;
  if (!a || a.target || a.hasAttribute('download') || a.hasAttribute('hreflang')) return;
  const url = new URL(a.href, location.href);
  if (url.origin !== location.origin || url.pathname.startsWith('/api/')) return;
  e.preventDefault();
  if ((url.pathname !== location.pathname || url.search !== location.search) && leaving()) go(url, true);
}
function onVisibility() { return doc.hidden ? stopLive() : openLive(); }
function onPop() {
  if (leaving()) return go(new URL(location.href), false);
  return history.pushState(null, '', current ? current.def.path + withLang('') : '/');
}
function onKey(e) { if (e.key === 'Escape' && doc.body.dataset.nav === 'open' && !wide()) navOpen(false); }
function start() {
  doc.addEventListener('click', onClick);
  for (const [name, fn] of [['click', arm], ['submit', arm], ['input', onInput]]) doc.addEventListener(name, fn, true);
  doc.addEventListener('keydown', onKey);
  if (byId('navtoggle')) byId('navtoggle').addEventListener('click', () => navOpen());
  window.addEventListener('beforeunload', (e) => { if (dirty) e.preventDefault(); });
  window.addEventListener('popstate', onPop);
  doc.addEventListener('visibilitychange', onVisibility);
  window.addEventListener('pagehide', stopLive);
  doc.getElementById('logout').addEventListener('click', logout);
  loadTexts(man.texts).then(() => { groupMenu(); enter(new URL(location.href)); }, () => notice(''));
}

start();
