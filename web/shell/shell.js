// NetworkMeasureBox Web UI shell (roadmap 4.4A; router subset of package RT-WEB-1).
// It owns: the texts, the page addresses (History API), the one live stream, the header and the
// login view (package S-01r: every address but /login and the files needs a session; an answer
// 401 shows the login, and the session lives in an HttpOnly cookie the script never sees).
// A page is a module that exports {id, topics, mount(ctx), update(topic, value), unmount()}; it
// is loaded when its address is opened and gets everything it may use through ctx.
// Rules kept here and checked by tools/webbuild: no HTML-making call, no text outside the text
// bundles, no timer, no storage, nothing from another origin.

const doc = document;
const man = JSON.parse(doc.documentElement.dataset.manifest);
const texts = Object.create(null);
const bundles = new Map();
const modules = new Map();
const last = new Map();
const PRODUCT = 'NetworkMeasureBox';
let current = null;
let stream = null;
let streamTopics = '';
let opening = 0;

// ---- texts ----------------------------------------------------------------------------------

function fill(text, params) {
  return text.replace(/\{([a-z_]+)\}/g, (m, name) => (params && name in params ? String(params[name]) : m));
}

// t(key, params): the text of a key in the page language. A key that came as data and has no
// text is shown as the marked "unknown text" line, never as an invented sentence.
function t(key, params) {
  if (key in texts) return fill(texts[key], params);
  return fill(texts['common.unknown_text'] || '{key}', { key });
}

// code(group, value): the text of a code of the box (a state, a cause); an unknown code is shown
// as it is, marked.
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

// ---- DOM helpers (in-place updates only) ----------------------------------------------------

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

// bind(node, value): writes the text only when it differs; null or undefined shows nothing.
function bind(node, value) {
  const s = value === null || value === undefined ? '' : String(value);
  if (node.textContent !== s) node.textContent = s;
}

function state(node, value) {
  const s = String(value || '');
  if (node.dataset.state !== s) node.dataset.state = s;
}

function show(node, on) {
  if (node.hidden === on) node.hidden = !on;
}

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

// ---- formats ---------------------------------------------------------------------------------

function isNum(v) {
  return typeof v === 'number' && Number.isFinite(v);
}

function fixed(v, digits) {
  return v.toFixed(digits).replace('.', texts['fmt.decimal'] || '.');
}

function two(n) {
  return (n < 10 ? '0' : '') + n;
}

const fmt = {
  // a wall time in ms as UTC text, as the box records it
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
  ms(us) {
    return isNum(us) ? t('fmt.ms', { n: fixed(us / 1000, us < 10000 ? 2 : 1) }) : null;
  },
  mbit(bps) {
    return isNum(bps) ? t('fmt.mbit', { n: fixed(bps / 1e6, bps < 1e7 ? 2 : 1) }) : null;
  },
  percent(part, whole) {
    return isNum(part) && isNum(whole) && whole > 0 ? t('fmt.percent', { n: fixed((100 * part) / whole, 1) }) : null;
  },
  kb(n) {
    return isNum(n) ? t('fmt.kb', { n }) : null;
  },
  int(n) {
    return isNum(n) ? String(n) : null;
  },
};

// ---- API -------------------------------------------------------------------------------------

// answer(r): the JSON body of an answer; a refusal is thrown with the error's text key and its
// codes. A 401 shows the login, but for the one that keeps the session (a wrong password of a
// settings change).
async function answer(r) {
  let body = null;
  try {
    body = await r.json();
  } catch (e) {
    body = null;
  }
  const str = (v) => (body && typeof body[v] === 'string' ? body[v] : '');
  if (r.status === 401 && str('code') !== 'reauth_failed') loginView();
  if (!r.ok || body === null) {
    const err = new Error('api');
    err.key = str('key') || 'error.unreachable';
    err.code = str('code');
    err.field = str('field');
    err.reason = str('reason');
    throw err;
  }
  return body;
}

// api(path): one JSON answer of the box.
async function api(path) {
  return answer(await fetch(path, { headers: { Accept: 'application/json' } }));
}

// post(path, fields): one action of the box (package RT-WEB-2). The fields go in a form body,
// never in the address; without fields there is no body.
async function post(path, fields) {
  const init = { method: 'POST', headers: { Accept: 'application/json' } };
  if (fields) init.body = new URLSearchParams(fields);
  return answer(await fetch(path, init));
}

// upload(path, file): the firmware image as the whole body (package RTUI2), never in a form; the
// box reads it as it comes and answers when it has all of it.
async function upload(path, file) {
  const init = { method: 'POST', headers: { Accept: 'application/json', 'Content-Type': 'application/octet-stream' }, body: file };
  return answer(await fetch(path, init));
}

function notice(key) {
  const n = doc.getElementById('notice');
  show(n, Boolean(key));
  bind(n, key ? t(key) : '');
}

// ---- the one live stream ---------------------------------------------------------------------

function onEvent(topic, data) {
  if (last.get(topic) === data) return;
  let value;
  try {
    value = JSON.parse(data);
  } catch (e) {
    return;
  }
  last.set(topic, data);
  notice('');
  if (topic === 'line') header(value);
  if (current && current.mod && current.def.topics.includes(topic)) current.mod.update(topic, value);
}

function closeStream() {
  if (stream) stream.close();
  stream = null;
  streamTopics = '';
}

// openStream: one EventSource for what the open page shows; nothing while the tab is hidden.
function openStream() {
  const topics = current && !doc.hidden ? current.def.topics.join(',') : '';
  if (topics === streamTopics) return;
  closeStream();
  if (!topics) return;
  streamTopics = topics;
  stream = new EventSource('/api/stream?topics=' + topics);
  for (const topic of topics.split(',')) stream.addEventListener(topic, (e) => onEvent(topic, e.data));
  stream.onerror = () => {
    header(null);
    notice('shell.stream_lost');
    // a stream refused or ended for want of a session: the login, not a retry
    session().then((ok) => (ok ? undefined : loginView()), () => undefined);
  };
}

function header(line) {
  const pill = doc.getElementById('live');
  const s = line && typeof line.state === 'string' ? line.state : 'unknown';
  state(pill, s);
  bind(pill, code('line', s));
}

// ---- pages and addresses ---------------------------------------------------------------------

function pageOf(pathname) {
  return man.pages.find((p) => p.path === pathname) || null;
}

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

function title(key) {
  doc.title = t('shell.title', { page: t(key), product: PRODUCT });
}

function markMenu(pathname) {
  for (const a of doc.querySelectorAll('.menu a')) {
    if (a.getAttribute('href') === pathname) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
}

function notFound(main) {
  title('page.notfound.title');
  const home = el('a', '', t('page.notfound.home'));
  home.setAttribute('href', '/');
  add(main, el('h1', '', t('page.notfound.title')), el('p', '', t('page.notfound.text')), add(el('p'), home));
}

function context(root, def) {
  return {
    root, t, code, fmt, el, add, bind, state, show, rows, api, post, upload, notice,
    // the page's own query state (declared parameters only)
    param(name) {
      return def.params && def.params.includes(name) ? new URLSearchParams(location.search).get(name) : null;
    },
  };
}

// open(pathname): shows the page of an address; the module and its texts are loaded once.
async function open(pathname) {
  const turn = ++opening;
  const main = doc.getElementById('main');
  if (current && current.mod) current.mod.unmount();
  current = null;
  closeStream();
  main.replaceChildren();
  markMenu(pathname);
  const def = pageOf(pathname);
  if (!def) return notFound(main);
  title(def.title);
  try {
    if (!modules.has(def.module)) modules.set(def.module, import(def.module));
    const [loaded] = await Promise.all([modules.get(def.module), loadTexts(def.texts)]);
    if (turn !== opening) return undefined;
    current = { def, mod: loaded.default };
    current.mod.mount(context(main, def));
    for (const topic of def.topics) {
      if (last.has(topic)) current.mod.update(topic, JSON.parse(last.get(topic)));
    }
    openStream();
  } catch (e) {
    modules.delete(def.module);
    if (turn === opening) notice('error.unreachable');
  }
  return undefined;
}

// ---- login (package S-01r) ---------------------------------------------------------------

// session(): whether the browser holds a live session (the cookie itself is not readable).
async function session() {
  const r = await fetch('/api/session', { headers: { Accept: 'application/json' } });
  return r.ok;
}

// loginView: the login form in place of the page. The password goes in a POST body only (never
// in an address), and the field is emptied after every try.
function loginView() {
  ++opening;
  if (current && current.mod) current.mod.unmount();
  current = null;
  closeStream();
  show(doc.getElementById('logout'), false);
  markMenu('');
  title('login.title');
  const main = doc.getElementById('main');
  main.replaceChildren();
  const form = el('form', 'login');
  const label = el('label', '', t('login.password'));
  const input = el('input');
  input.type = 'password';
  input.name = 'password';
  input.autocomplete = 'current-password';
  input.required = true;
  input.minLength = 10;
  input.maxLength = 128;
  add(label, input);
  const button = el('button', '', t('login.submit'));
  button.type = 'submit';
  const msg = el('p', 'notice');
  msg.setAttribute('role', 'alert');
  msg.hidden = true;
  add(form, el('h1', '', t('login.title')), label, button, msg, el('p', 'hint', t('login.hint_plain_http')));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submitLogin(input, button, msg);
  });
  add(main, form);
  input.focus();
}

async function submitLogin(input, button, msg) {
  button.disabled = true;
  let key = 'error.unreachable';
  try {
    const r = await fetch('/api/login', { method: 'POST', body: new URLSearchParams({ password: input.value }) });
    input.value = '';
    if (r.ok) {
      show(doc.getElementById('logout'), true);
      const url = new URL(location.href);
      if (url.pathname === '/login') url.pathname = '/';
      go(url, url.pathname !== location.pathname);
      return;
    }
    const body = await r.json();
    if (body && typeof body.key === 'string') key = body.key;
  } catch (e) {
    input.value = '';
  }
  button.disabled = false;
  show(msg, true);
  bind(msg, t(key));
}

async function logout() {
  try {
    await fetch('/api/logout', { method: 'POST' });
  } catch (e) {
    // the view changes anyway; the session ends at its expiry at the latest
  }
  loginView();
}

// enter(url): the login or the page, as the session says.
async function enter(url) {
  let ok = false;
  try {
    ok = await session();
  } catch (e) {
    notice('error.unreachable');
    return;
  }
  if (!ok) {
    loginView();
    return;
  }
  show(doc.getElementById('logout'), true);
  if (url.pathname === '/login') {
    url.pathname = '/';
    history.replaceState(null, '', url.pathname + withLang(url.search));
  }
  open(url.pathname);
}

// The menu as the general build shows it (web/general/shell/ui.js, package RTUI): the same groups
// and headings, a side column on a wide screen that can be folded away, a panel on a narrow one.
// Only the pages this build has are listed; an empty group is not shown.
const GROUPS = [['nav.overview', ['dashboard']], ['nav.measure', ['speed', 'outages']], ['nav.system', ['settings', 'system']]];
const wide = () => Boolean(window.matchMedia && window.matchMedia('(min-width: 60rem)').matches);

function groupMenu() {
  const nav = doc.getElementById('menu');
  const links = new Map(Array.from(nav.querySelectorAll('a')).map((a) => [a.getAttribute('href'), a]));
  for (const [key, ids] of GROUPS) {
    const list = ids.map((id) => man.pages.find((p) => p.id === id)).filter(Boolean).map((p) => links.get(p.path)).filter(Boolean);
    if (list.length) nav.appendChild(add(el('div', 'group'), el('p', 'group-title', t(key)), ...list));
  }
  doc.getElementById('navtoggle').setAttribute('aria-expanded', String(wide()));
}

// navOpen(on): undefined toggles; false closes the narrow panel and leaves the wide column.
function navOpen(on) {
  const w = wide();
  if (on === false && w) return;
  const want = on === undefined ? !(w ? doc.body.dataset.nav !== 'folded' : doc.body.dataset.nav === 'open') : on;
  doc.body.dataset.nav = want ? 'open' : w ? 'folded' : '';
  doc.getElementById('navtoggle').setAttribute('aria-expanded', String(want));
}

function go(url, push) {
  navOpen(false);
  if (push) history.pushState(null, '', url.pathname + withLang(url.search));
  open(url.pathname).then(() => doc.getElementById('main').focus());
}

function onClick(e) {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const a = e.target instanceof Element ? e.target.closest('a[href]') : null;
  if (!a || a.target || a.hasAttribute('download') || a.hasAttribute('hreflang')) return;
  const url = new URL(a.href, location.href);
  if (url.origin !== location.origin || url.pathname.startsWith('/api/')) return;
  e.preventDefault();
  if (url.pathname !== location.pathname || url.search !== location.search) go(url, true);
}

function start() {
  doc.addEventListener('click', onClick);
  window.addEventListener('popstate', () => go(new URL(location.href), false));
  doc.addEventListener('visibilitychange', () => (doc.hidden ? closeStream() : openStream()));
  window.addEventListener('pagehide', closeStream);
  doc.getElementById('logout').addEventListener('click', logout);
  doc.getElementById('navtoggle').addEventListener('click', () => navOpen());
  doc.addEventListener('keydown', (e) => e.key === 'Escape' && doc.body.dataset.nav === 'open' && !wide() && navOpen(false));
  loadTexts(man.texts).then(() => {
    groupMenu();
    enter(new URL(location.href));
  }, () => notice(''));
}

start();
