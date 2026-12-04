// The settings page of the general build (U-01-2 on S-02d; package SETTINGS-ALL), at
// /speed/settings. GET /api/config/keys lists every active key of nmb.conf with its spec (type,
// range, allowed words, default, class, apply, confirm) and its state: editable (a key of the web
// table: an input here), read_only (the build reads it from root's nmb.conf only: its value is
// shown) or not_in_build (nothing of this build reads it: hidden behind a filter, no value).
// Every key has its label and help in the page language (config.<key>.label/.help, generated
// from keys.json). A secret is never sent: only set or not set. GET /api/config gives the
// editable values flat by their API names with config_meta[name] {source, locked, min, max,
// allowed} and web_settings (off, no_stick, none, applied, refused). A save sends only the
// changed members and current_password as POST /api/config, then reads both again; "Remove the
// settings of this page" sends {clear: [names set on this page], current_password}. A refusal 400
// invalid lists every issue {field, code} at once. The box checks every value, never corrects.
//
// The Tailscale part (owner, 2026-12-03; routes of N-15g): GET /api/tailscale for the state;
// POST /api/tailscale/up, /down, /logout and /set, each with current_password. After Up, a
// needs_login state shows the login link (a new tab) and the page asks for the state again until
// it is running.

let c = null;
let n = null;
let loaded = null;

const MAX_ROUTES = 16;
const TS_POLL_MS = 3000;
const TS_POLL_MAX = 200;

// pick: a word for a code the box sent; only the table's own keys (no prototype member).
const pick = (table, key) => (typeof key === 'string' && Object.hasOwn(table, key) ? table[key] : undefined);
const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const isNum = (v) => typeof v === 'number' && Number.isFinite(v);
const str = (v) => (typeof v === 'string' ? v : '');
const keyName = (v) => (typeof v === 'string' && /^[a-z0-9_]{1,40}\.[a-z0-9_]{1,40}$/.test(v) ? v : '');
const words = (v) => (Array.isArray(v) ? v.filter((o) => typeof o === 'string').slice(0, 64) : []);
const pause = (ms) => new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done));

function vocabulary() {
  return {
    option: {
      both: c.t('settings.opt_both'), download: c.t('settings.opt_download'), upload: c.t('settings.opt_upload'),
      true: c.t('settings.opt_true'), false: c.t('settings.opt_false'),
    },
    source: {
      file: c.t('settings.source_file'), web: c.t('settings.source_web'), default: c.t('settings.source_default'),
      invalid: c.t('settings.source_invalid'), unreadable: c.t('settings.source_unreadable'),
    },
    state: { off: c.t('settings.state_off'), refused: c.t('settings.state_refused'), no_stick: c.t('settings.state_no_stick') },
    kind: {
      editable: c.t('settings.state_editable'), read_only: c.t('settings.state_read_only'), not_in_build: c.t('settings.state_not_in_build'),
    },
    ts: {
      not_running: c.t('settings.ts_state_not_running'), starting: c.t('settings.ts_state_starting'), needs_login: c.t('settings.ts_state_needs_login'),
      needs_approval: c.t('settings.ts_state_needs_approval'), running: c.t('settings.ts_state_running'), stopped: c.t('settings.ts_state_stopped'),
      key_expired: c.t('settings.ts_state_key_expired'), in_use_other_user: c.t('settings.ts_state_in_use_other_user'),
      error: c.t('settings.ts_state_error'), unknown: c.t('settings.ts_state_unknown'),
    },
  };
}

function build() {
  n = { w: vocabulary(), sections: c.el('div'), form: c.el('form', 'login'), msg: c.el('p', 'notice'), issues: c.el('ul', 'notice'),
    state: c.el('p', 'muted'), inputs: new Map(), keys: [], byApi: new Map(), rows: new Map(), heads: new Map(), absent: false, ts: null };
  n.msg.setAttribute('role', 'alert');
  n.pw = password('current_password');
  n.save = c.el('button', '', c.t('settings.save'));
  n.save.type = 'submit';
  n.reset = c.el('button', '', c.t('settings.reset'));
  n.reset.type = 'button';
  n.filter = c.el('input');
  n.filter.type = 'checkbox';
  [n.filter.name, n.filter.dataset.nodirty] = ['show_absent', '1'];
  n.filter.addEventListener('change', () => {
    n.absent = n.filter.checked === true;
    draw();
  });
  c.show(n.msg, false);
  c.show(n.issues, false);
  c.show(n.form, false);
  c.add(n.form, c.add(c.el('label'), n.filter, c.el('span', '', c.t('settings.filter_absent'))), n.sections,
    c.add(c.el('label', '', c.t('settings.password')), n.pw), n.save, n.reset, n.issues, n.msg, c.el('p', 'hint', c.t('login.hint_plain_http')));
  n.form.addEventListener('submit', (e) => {
    e.preventDefault();
    send(changed());
  });
  n.reset.addEventListener('click', () => send({ clear: fromWeb() }));
  n.ts = tsBuild();
  c.add(c.root, c.el('h1', '', c.t('page.settings.title')), c.el('p', 'muted', c.t('settings.intro')), n.state, n.form, n.ts.box);
}

function password(name) {
  const pw = c.el('input');
  pw.type = 'password';
  pw.name = name;
  pw.autocomplete = 'current-password';
  pw.maxLength = 128;
  return pw;
}

function control(m, k) { // a choice of allowed words; a text field otherwise and for a list of words
  const allowed = words(m.allowed);
  if (!allowed.length || str(k && k.type).startsWith('list')) return c.el('input');
  const sel = c.el('select');
  for (const o of allowed) {
    const opt = c.el('option', '', pick(n.w.option, o) || o);
    opt.value = o;
    sel.appendChild(opt);
  }
  return sel;
}

// limits: the type, range, allowed words and length limits of a key, as one line.
function limits(k) {
  const parts = [c.t('settings.type', { type: str(k.type) })];
  if (isNum(k.min) && isNum(k.max)) parts.push(c.t('settings.range', { min: k.min, max: k.max }));
  else if (isNum(k.min)) parts.push(c.t('settings.at_least', { min: k.min }));
  else if (isNum(k.max)) parts.push(c.t('settings.at_most', { max: k.max }));
  const allowed = words(k.allowed);
  if (allowed.length) parts.push(c.t('settings.allowed', { list: allowed.map((o) => pick(n.w.option, o) || o).join(', ') }));
  if (isNum(k.maxlen) && k.maxlen > 0) parts.push(c.t('settings.max_len', { n: k.maxlen }));
  if (isNum(k.maxitems) && k.maxitems > 0) parts.push(c.t('settings.max_items', { n: k.maxitems }));
  return parts.join(' · ');
}

function defaultText(k) {
  if (k.default_rule === 'detect') return c.t('settings.default_detect');
  if (k.default_rule === 'generated') return c.t('settings.default_generated');
  if (typeof k.default !== 'string') return '';
  return c.t('settings.default', { value: k.default === '' ? c.t('settings.empty') : pick(n.w.option, k.default) || k.default });
}

function applyText(k) {
  const a = str(k.apply);
  const parts = [a.startsWith('restart:') ? c.t('settings.apply_restart', { component: a.slice(8) }) : c.t('settings.apply_live')];
  if (k.confirm === 'timed') parts.push(c.t('settings.confirm_timed'));
  return parts.join(' · ');
}

function valueText(k) {
  if (k.set === true) return c.t('settings.secret_set');
  if (k.set === false) return c.t('settings.secret_unset');
  const src = pick(n.w.source, k.source) || '';
  if (typeof k.value !== 'string') return src;
  const v = k.value === '' ? c.t('settings.empty') : pick(n.w.option, k.value) || k.value;
  return [c.t('settings.value', { value: v }), src].filter(Boolean).join(' · ');
}

// row: one key's block: its label, help, state, limits, default, apply and value.
function row(k) {
  const name = keyName(k.key);
  const r = { box: c.el('div', 'setting'), head: c.el('label', '', c.t('config.' + name + '.label')), help: c.el('p', 'hint', c.t('config.' + name + '.help')),
    meta: c.el('p', 'hint'), value: c.el('p', 'muted'), hint: c.el('span', 'hint') };
  r.box.dataset.key = name;
  c.add(r.box, r.head, r.help, r.meta, r.value);
  return r;
}

function fillRow(r, k) {
  r.box.dataset.state = str(k.state);
  c.bind(r.meta, [pick(n.w.kind, k.state) || '', limits(k), defaultText(k), applyText(k)].filter(Boolean).join(' · '));
  c.bind(r.value, k.state === 'editable' ? '' : valueText(k));
  c.show(r.box, k.state !== 'not_in_build' || n.absent);
}

// draw: the sections of the list, made once per key and updated in place.
function draw() {
  for (const k of n.keys) {
    const name = keyName(k.key);
    const sec = name.split('.')[0];
    if (!n.heads.has(sec)) {
      const h = c.el('h2', '', c.t('config.' + sec + '.label'));
      n.heads.set(sec, { h, keys: [] });
      c.add(n.sections, h);
    }
    let r = n.rows.get(name);
    if (!r) {
      r = row(k);
      n.rows.set(name, r);
      c.add(n.sections, r.box);
    }
    n.heads.get(sec).keys.push(k);
    fillRow(r, k);
  }
  for (const s of n.heads.values()) {
    c.show(s.h, n.absent || s.keys.some((k) => k.state !== 'not_in_build'));
    s.keys = [];
  }
}

// fillKeys(list): the list of config.keys; only well-formed entries, in section order.
function fillKeys(list) {
  const keys = (Array.isArray(list) ? list : []).filter((k) => k && typeof k === 'object' && keyName(k.key) && Object.hasOwn(n.w.kind, k.state)).slice(0, 512);
  n.keys = keys.sort((a, b) => (a.key < b.key ? -1 : 1));
  n.byApi = new Map(n.keys.filter((k) => k.state === 'editable' && typeof k.api === 'string').map((k) => [k.api, k]));
  draw();
}

function hint(m) {
  const parts = [pick(n.w.source, m.source) || ''];
  if (isNum(m.min) && isNum(m.max)) parts.push(c.t('settings.range', { min: m.min, max: m.max }));
  if (m.locked === true) parts.push(c.t('settings.locked'));
  return parts.filter(Boolean).join(' · ');
}

// text: a value of config.get as the field's text; null (not set) is empty.
function text(v) {
  if (v === null || v === undefined) return '';
  return typeof v === 'object' ? '' : String(v);
}

// fill(body): the inputs of config.get, put into the rows of their keys.
function fill(body) {
  const metas = obj(body.config_meta);
  loaded = new Map();
  for (const [api, k] of n.byApi) {
    const r = n.rows.get(keyName(k.key));
    if (!r || !Object.hasOwn(body, api) || !Object.hasOwn(metas, api)) continue;
    const m = obj(metas[api]);
    let f = n.inputs.get(api);
    if (!f) {
      f = { input: control(m, k), source: '' };
      f.input.name = api;
      n.inputs.set(api, f);
      c.add(r.head, f.input);
      c.add(r.box, r.hint);
    }
    f.input.value = text(body[api]);
    f.input.disabled = m.locked === true || body.web_settings === 'off';
    f.source = typeof m.source === 'string' ? m.source : '';
    c.bind(r.hint, hint(m));
    loaded.set(api, text(body[api]));
  }
  const off = body.web_settings === 'off';
  c.bind(n.state, pick(n.w.state, body.web_settings) || '');
  n.save.disabled = off || n.inputs.size === 0;
  n.reset.disabled = off || fromWeb().length === 0;
  c.show(n.form, true);
}

function changed() {
  const out = {};
  for (const [name, f] of n.inputs) {
    if (!f.input.disabled && f.input.value !== loaded.get(name)) out[name] = f.input.value;
  }
  return out;
}

function fromWeb() { return Array.from(n.inputs).filter(([, f]) => f.source === 'web').map(([name]) => name); }

function labelOf(field) {
  const k = n.byApi.get(field);
  if (k) return c.t('config.' + keyName(k.key) + '.label');
  return field.startsWith('clear[') ? c.t('settings.reset') : field;
}

// showIssues: every refused member at once, by its label and the text of its code.
function showIssues(issues) {
  n.issues.replaceChildren();
  for (const i of issues) {
    n.issues.appendChild(c.el('li', '', c.t('settings.bad_value', { field: labelOf(i.field), reason: c.code('issue', i.code) })));
  }
  c.show(n.issues, issues.length > 0);
}

function refused(e, msg) {
  if (e.code === 'invalid' && e.issues.length && msg === n.msg) {
    showIssues(e.issues);
    return c.say(msg, 'settings.not_saved');
  }
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(msg, 'shell.retry_after', { n: e.retry });
  if (e.code === 'bad_credentials') return c.say(msg, 'settings.bad_password');
  return c.say(msg, e.key || 'error.unreachable');
}

async function send(fields) {
  const mine = c;
  n.save.disabled = true;
  n.reset.disabled = true;
  showIssues([]);
  c.say(n.msg, '');
  fields.current_password = n.pw.value;
  n.pw.value = '';
  try {
    const body = await c.post('/api/config', fields);
    fields.current_password = '';
    if (c !== mine || !n) return;
    const saved = Array.isArray(body.saved_keys) ? body.saved_keys.length : 0;
    await load();
    if (c === mine && n) c.say(n.msg, saved ? 'settings.saved' : 'settings.unchanged');
  } catch (e) {
    fields.current_password = '';
    if (c !== mine || !n) return;
    refused(e, n.msg);
    n.save.disabled = false;
    n.reset.disabled = fromWeb().length === 0;
  }
}

async function load() {
  const mine = c;
  try {
    const list = await c.api('/api/config/keys');
    if (c === mine && n) fillKeys(list.keys);
  } catch (e) {
    if (c === mine && n) c.notice('settings.keys_unavailable');
  }
  try {
    const body = await c.api('/api/config');
    if (c === mine && n) fill(body);
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

// --- Tailscale (N-15g routes) ---

function check(name, label) {
  const box = c.el('input');
  box.type = 'checkbox';
  box.name = name;
  return { box, label: c.add(c.el('label'), box, c.el('span', '', label)) };
}

function tsBuild() {
  const s = { box: c.el('section'), state: c.el('p'), facts: c.el('p', 'muted'), via: c.el('p', 'notice'), msg: c.el('p', 'notice'),
    on: c.el('button', '', c.t('settings.ts_on')), off: c.el('button', '', c.t('settings.ts_off')), logout: c.el('button', '', c.t('settings.ts_logout')),
    login: c.el('a', 'button', c.t('settings.ts_login')), loginHint: c.el('p', 'hint', c.t('settings.ts_login_hint')), exit: c.el('select'),
    adv: check('advertise_exit_node', c.t('settings.ts_advertise_exit')), accept: check('accept_routes', c.t('settings.ts_accept_routes')),
    routes: c.el('textarea'), apply: c.el('button', '', c.t('settings.ts_apply')), pw: password('ts_password'), form: c.el('div', 'login'),
    polling: false, last: null, loaded: { exit: '', adv: false, accept: false, routes: '' } };
  s.msg.setAttribute('role', 'alert');
  s.login.setAttribute('target', '_blank');
  s.login.setAttribute('rel', 'noreferrer');
  s.routes.name = 'advertise_routes';
  s.routes.rows = 4;
  s.exit.name = 'exit_node';
  for (const b of [s.on, s.off, s.logout, s.apply]) b.type = 'button';
  for (const x of [s.via, s.msg, s.login, s.loginHint, s.form, s.on, s.off, s.logout]) c.show(x, false);
  s.on.addEventListener('click', () => tsSend('/api/tailscale/up', {}));
  s.off.addEventListener('click', () => tsSend('/api/tailscale/down', {}));
  s.logout.addEventListener('click', () => tsSend('/api/tailscale/logout', {}));
  s.apply.addEventListener('click', () => tsApply());
  c.add(s.form, c.add(c.el('label', '', c.t('settings.ts_exit_node')), s.exit), s.adv.label, s.accept.label,
    c.add(c.el('label', '', c.t('settings.ts_routes', { n: MAX_ROUTES })), s.routes), s.apply);
  c.add(s.box, c.el('h2', '', c.t('settings.ts_title')), c.el('p', 'muted', c.t('settings.ts_intro')), s.state, s.facts, s.via, s.login, s.loginHint,
    s.on, s.off, s.logout, s.form, c.add(c.el('label', '', c.t('settings.password')), s.pw), s.msg);
  return s;
}

// loginLink: the status answer's login link when it is an https address without credentials.
function loginLink(v) {
  if (typeof v !== 'string' || v.length > 2048) return '';
  try {
    const u = new URL(v);
    return u.protocol.length === 6 && u.protocol.startsWith('https') && !u.username && !u.password ? u.href : '';
  } catch (x) {
    return '';
  }
}

function tsFill(st) {
  const s = n.ts;
  s.last = st;
  const state = typeof st.state === 'string' && Object.hasOwn(n.w.ts, st.state) ? st.state : 'unknown';
  c.bind(s.state, c.t('settings.ts_state', { state: n.w.ts[state] }));
  s.state.dataset.state = state;
  const facts = [];
  if (typeof st.tailscale_ipv4 === 'string') facts.push(c.t('settings.ts_address', { ip: st.tailscale_ipv4 }));
  if (typeof st.hostname === 'string') facts.push(c.t('settings.ts_name', { name: st.hostname }));
  if (typeof st.online === 'boolean') facts.push(st.online ? c.t('settings.ts_online') : c.t('settings.ts_offline'));
  if (isNum(st.peers_count) && isNum(st.peers_online)) facts.push(c.t('settings.ts_peers', { online: st.peers_online, count: st.peers_count }));
  c.bind(s.facts, facts.join(' · '));
  const link = state === 'needs_login' ? loginLink(st.login_url) : '';
  if (link) s.login.setAttribute('href', link);
  else s.login.removeAttribute('href');
  c.show(s.login, Boolean(link));
  c.show(s.loginHint, Boolean(link));
  const on = state === 'running' || state === 'starting' || state === 'needs_login' || state === 'needs_approval';
  c.show(s.on, !on && state !== 'not_running' && state !== 'error');
  c.show(s.off, on);
  c.show(s.logout, state === 'running' || state === 'stopped' || state === 'key_expired');
  const via = st.measuring_through_exit_node === true;
  c.bind(s.via, via ? c.t('settings.ts_measuring_via') : '');
  c.show(s.via, via);
  tsPrefs(st, state === 'running');
}

// tsPrefs: the exit node picker (only the peers that offer themselves as exit nodes) and the prefs.
function tsPrefs(st, running) {
  const s = n.ts;
  const prefs = obj(st.prefs);
  const opts = (Array.isArray(st.exit_node_options) ? st.exit_node_options : [])
    .filter((o) => o && typeof o.id === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(o.id)).slice(0, 256);
  s.exit.replaceChildren();
  const none = c.el('option', '', c.t('settings.ts_exit_none'));
  none.value = '';
  s.exit.appendChild(none);
  for (const o of opts) {
    const opt = c.el('option', '', typeof o.name === 'string' ? o.name : o.id);
    opt.value = o.id;
    s.exit.appendChild(opt);
  }
  s.exit.value = typeof prefs.exit_node_id === 'string' && opts.some((o) => o.id === prefs.exit_node_id) ? prefs.exit_node_id : '';
  s.adv.box.checked = prefs.advertise_exit_node === true;
  s.accept.box.checked = prefs.accept_routes === true;
  s.routes.value = words(prefs.advertise_routes).filter((r) => r !== '0.0.0.0/0' && r !== '::/0').join('\n');
  s.loaded = { exit: s.exit.value, adv: s.adv.box.checked, accept: s.accept.box.checked, routes: s.routes.value };
  c.show(s.form, running);
}

// routeList: the routes field as a list, or the text key of the server rule it breaks.
function routeList(value) {
  const list = value.split(/[\s,]+/).filter(Boolean);
  if (list.length > MAX_ROUTES) return { err: 'settings.ts_too_many' };
  for (const r of list) if (r.length > 43 || !/^[0-9a-fA-F.:]+\/[0-9]{1,3}$/.test(r)) return { err: 'settings.ts_bad_routes' };
  return { list };
}

function tsApply() {
  const s = n.ts;
  const body = {};
  if (s.exit.value !== s.loaded.exit) body.exit_node = s.exit.value;
  if (s.adv.box.checked !== s.loaded.adv) body.advertise_exit_node = s.adv.box.checked;
  if (s.accept.box.checked !== s.loaded.accept) body.accept_routes = s.accept.box.checked;
  if (s.routes.value !== s.loaded.routes) {
    const r = routeList(s.routes.value);
    if (r.err) return c.say(s.msg, r.err, { n: MAX_ROUTES });
    body.advertise_routes = r.list;
  }
  if (!Object.keys(body).length) return c.say(s.msg, 'settings.unchanged');
  return tsSend('/api/tailscale/set', body);
}

const TS_CODES = { not_running: 'settings.ts_not_running', forbidden: 'settings.ts_not_operator', upstream: 'settings.ts_refused' };

async function tsSend(path, body) {
  const mine = c;
  const s = n.ts;
  body.current_password = s.pw.value;
  s.pw.value = '';
  c.say(s.msg, '');
  try {
    const st = await c.post(path, body);
    body.current_password = '';
    if (c !== mine || !n) return;
    tsFill(obj(st));
    c.say(s.msg, 'settings.ts_done');
    if (path.endsWith('/up')) tsPoll(mine);
  } catch (e) {
    body.current_password = '';
    if (c !== mine || !n) return;
    if (e.code === 'invalid' && e.field === 'exit_node') return c.say(s.msg, 'settings.ts_bad_exit');
    if (e.code === 'invalid' && e.field === 'advertise_routes') return c.say(s.msg, 'settings.ts_bad_routes');
    const key = pick(TS_CODES, e.code);
    if (key) return c.say(s.msg, key);
    refused(e, s.msg);
  }
}

// tsPoll: after Up, the state again every few seconds until it settles (or the page closes).
async function tsPoll(mine) {
  const s = n.ts;
  if (s.polling) return;
  s.polling = true;
  try {
    for (let i = 0; i < TS_POLL_MAX && c === mine && n; i++) {
      const st = s.last ? s.last.state : '';
      if (st === 'running' || st === 'stopped' || st === 'not_running' || st === 'error') return;
      await pause(TS_POLL_MS);
      if (c !== mine || !n) return;
      await tsLoad();
    }
  } finally {
    s.polling = false;
  }
}

async function tsLoad() {
  const mine = c;
  try {
    const st = await c.api('/api/tailscale');
    if (c === mine && n) tsFill(obj(st));
  } catch (e) {
    if (c === mine && n) c.show(n.ts.box, false);
  }
}

export default {
  id: 'settings',
  mount(ctx) {
    c = ctx;
    build();
    load();
    tsLoad();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
    loaded = null;
  },
};
