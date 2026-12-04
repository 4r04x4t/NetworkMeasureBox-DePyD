// The Tailscale page of the general build (package TS-UI; Python's Tailscale card, dashboard.html
// 1919-2030), at /network/tailscale, owner only. GET /api/tailscale gives the state, the box's
// addresses, its MagicDNS name and suffix, the peers (count and list) and the prefs. Changes are
// POST /api/tailscale/up, /down, /logout, /set (exit node, advertise exit node, accept routes,
// advertised routes, Tailscale SSH, accept DNS) and /login_key (an auth key, sent once, never
// kept by the page or the box), each with current_password. After Up, a needs_login state shows
// the login link (a new tab) and the page asks for the state again until it settles.

let c = null;
let n = null;

const MAX_ROUTES = 16;
const POLL_MS = 3000;
const POLL_MAX = 200;
const MAX_PEERS = 100;

const pick = (table, key) => (typeof key === 'string' && Object.hasOwn(table, key) ? table[key] : undefined);
const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const isNum = (v) => typeof v === 'number' && Number.isFinite(v);
const str = (v) => (typeof v === 'string' ? v : '');
const words = (v) => (Array.isArray(v) ? v.filter((o) => typeof o === 'string').slice(0, 64) : []);
const pause = (ms) => new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done));

function states() {
  return {
    not_running: c.t('tailscale.state_not_running'), starting: c.t('tailscale.state_starting'), needs_login: c.t('tailscale.state_needs_login'),
    needs_approval: c.t('tailscale.state_needs_approval'), running: c.t('tailscale.state_running'), stopped: c.t('tailscale.state_stopped'),
    key_expired: c.t('tailscale.state_key_expired'), in_use_other_user: c.t('tailscale.state_in_use_other_user'),
    error: c.t('tailscale.state_error'), unknown: c.t('tailscale.state_unknown'),
  };
}

function input(type, name) {
  const i = c.el('input');
  i.type = type;
  i.name = name;
  return i;
}

function check(name, label) {
  const box = input('checkbox', name);
  return { box, label: c.add(c.el('label'), box, c.el('span', '', label)) };
}

function button(text, fn) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

function pair(dl, label) {
  const dd = c.el('dd');
  c.add(dl, c.el('dt', '', label), dd);
  return dd;
}

function section(title, ...body) {
  return c.add(c.el('section', 'card'), c.el('h2', '', title), ...body);
}

function build() {
  n = { w: states(), state: c.el('p'), facts: c.el('dl'), via: c.el('p', 'notice'), msg: c.el('p', 'notice'), open: c.el('p'),
    login: c.el('a', 'button', c.t('tailscale.login')), loginHint: c.el('p', 'hint', c.t('tailscale.login_hint')), exit: c.el('select'),
    adv: check('advertise_exit_node', c.t('tailscale.advertise_exit')), accept: check('accept_routes', c.t('tailscale.accept_routes')),
    ssh: check('tailscale_ssh', c.t('tailscale.ssh')), dns: check('accept_dns', c.t('tailscale.accept_dns')),
    routes: c.el('textarea'), pw: input('password', 'ts_password'), key: input('password', 'auth_key'), form: c.el('div', 'login'),
    peersLine: c.el('p', 'muted'), peersMore: c.el('p', 'hint'), peers: c.el('tbody'), polling: false, last: null, loaded: {} };
  n.f = { ipv4: pair(n.facts, c.t('tailscale.ipv4')), ipv6: pair(n.facts, c.t('tailscale.ipv6')), dns: pair(n.facts, c.t('tailscale.magic_dns_name')),
    host: pair(n.facts, c.t('tailscale.hostname')), suffix: pair(n.facts, c.t('tailscale.dns')), version: pair(n.facts, c.t('tailscale.version')),
    expiry: pair(n.facts, c.t('tailscale.key_expiry')) };
  n.msg.setAttribute('role', 'alert');
  n.login.setAttribute('target', '_blank');
  n.login.setAttribute('rel', 'noreferrer');
  n.routes.name = 'advertise_routes';
  n.routes.rows = 4;
  n.exit.name = 'exit_node';
  n.pw.autocomplete = 'current-password';
  n.pw.maxLength = 128;
  n.key.autocomplete = 'off';
  n.key.maxLength = 200;
  n.key.placeholder = 'tskey-auth-…';
  n.on = button(c.t('tailscale.on'), () => send('/api/tailscale/up', {}));
  n.off = button(c.t('tailscale.off'), () => send('/api/tailscale/down', {}));
  n.logout = button(c.t('tailscale.logout'), () => send('/api/tailscale/logout', {}));
  n.keyBox = c.add(c.el('div'), c.add(c.el('label', '', c.t('tailscale.auth_key')), n.key), c.el('p', 'hint', c.t('tailscale.auth_key_hint')),
    button(c.t('tailscale.auth_key_send'), sendKey));
  for (const x of [n.via, n.msg, n.login, n.loginHint, n.form, n.on, n.off, n.logout, n.keyBox]) c.show(x, false);
  c.add(n.form, c.add(c.el('label', '', c.t('tailscale.exit_node')), n.exit), n.adv.label, n.accept.label, n.ssh.label, n.dns.label,
    c.add(c.el('label', '', c.t('tailscale.routes', { n: MAX_ROUTES })), n.routes), button(c.t('tailscale.apply'), apply));
  const head = c.el('tr');
  for (const k of [c.t('tailscale.peer_name'), c.t('tailscale.peer_ips'), c.t('tailscale.peer_os'), c.t('tailscale.peer_seen'), c.t('tailscale.peer_exit')]) {
    head.appendChild(c.el('th', '', k));
  }
  c.add(c.root, c.el('h1', '', c.t('page.tailscale.title')), c.el('p', 'muted', c.t('tailscale.intro')),
    section(c.t('tailscale.status'), n.state, n.facts, n.open, n.via, n.login, n.loginHint),
    section(c.t('tailscale.control'), n.on, n.off, n.logout, n.keyBox, n.form, c.add(c.el('label', '', c.t('tailscale.password')), n.pw), n.msg),
    section(c.t('tailscale.peers'), n.peersLine, n.peersMore, c.add(c.el('table'), c.add(c.el('thead'), head), n.peers)));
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

// openLinks: this web page over the tailnet: the box's open_urls (its Tailscale IPv4 and
// MagicDNS name with the web port), each kept only when it parses and names one of those hosts.
function openLinks(st) {
  n.open.replaceChildren();
  const hosts = [str(st.tailscale_ipv4), str(st.magic_dns_name).toLowerCase()].filter(Boolean);
  for (const v of words(st.open_urls).slice(0, 2)) {
    let u = null;
    try {
      u = new URL(v);
    } catch (x) {
      continue;
    }
    if (!u.protocol.startsWith('http') || u.username || u.password || !hosts.includes(u.hostname)) continue;
    const a = c.el('a', 'button', c.t('tailscale.open_via', { host: u.host }));
    a.setAttribute('href', u.href);
    a.setAttribute('target', '_blank');
    a.setAttribute('rel', 'noreferrer');
    n.open.appendChild(a);
  }
  c.show(n.open, n.open.children.length > 0);
}

function fill(st) {
  n.last = st;
  const state = typeof st.state === 'string' && Object.hasOwn(n.w, st.state) ? st.state : 'unknown';
  const word = { state: n.w[state] };
  let line = c.t('tailscale.state', word);
  if (st.online === true) line = c.t('tailscale.state_online', word);
  if (st.online === false) line = c.t('tailscale.state_offline', word);
  c.bind(n.state, line);
  n.state.dataset.state = state;
  const none = c.t('tailscale.none');
  c.bind(n.f.ipv4, str(st.tailscale_ipv4) || none);
  c.bind(n.f.ipv6, str(st.tailscale_ipv6) || none);
  c.bind(n.f.dns, str(st.magic_dns_name) || none);
  c.bind(n.f.host, str(st.hostname) || none);
  const suffix = str(st.magic_dns_suffix);
  let dns = suffix || none;
  if (st.magic_dns_enabled === true) dns = c.t('tailscale.dns_on', { suffix: dns });
  if (st.magic_dns_enabled === false) dns = c.t('tailscale.dns_off', { suffix: dns });
  c.bind(n.f.suffix, dns);
  c.bind(n.f.version, str(st.version) || none);
  const exp = Date.parse(str(st.key_expiry));
  c.bind(n.f.expiry, isNum(exp) ? c.fmt.time(exp) : none);
  openLinks(state === 'running' ? st : {});
  const link = state === 'needs_login' ? loginLink(st.login_url) : '';
  if (link) n.login.setAttribute('href', link);
  else n.login.removeAttribute('href');
  c.show(n.login, Boolean(link));
  c.show(n.loginHint, Boolean(link));
  c.show(n.keyBox, state === 'needs_login' || state === 'stopped' || state === 'key_expired');
  const on = state === 'running' || state === 'starting' || state === 'needs_login' || state === 'needs_approval';
  c.show(n.on, !on && state !== 'not_running' && state !== 'error');
  c.show(n.off, on);
  c.show(n.logout, state === 'running' || state === 'stopped' || state === 'key_expired');
  const via = st.measuring_through_exit_node === true;
  c.bind(n.via, via ? c.t('tailscale.measuring_via') : '');
  c.show(n.via, via);
  prefs(st, state === 'running');
  peers(st);
}

function peers(st) {
  n.peers.replaceChildren();
  const list = (Array.isArray(st.peers) ? st.peers : []).slice(0, MAX_PEERS).map(obj);
  if (isNum(st.peers_count)) {
    c.bind(n.peersLine, c.t('tailscale.peers_count', { online: isNum(st.peers_online) ? st.peers_online : 0, count: st.peers_count }));
  } else c.bind(n.peersLine, c.t('tailscale.peers_unknown'));
  const more = list.length > 0 && isNum(st.peers_count) && list.length < st.peers_count;
  c.bind(n.peersMore, more ? c.t('tailscale.peers_shown', { n: list.length }) : '');
  c.show(n.peersMore, more);
  for (const p of list) {
    const seen = p.online === true ? c.t('tailscale.online') : (Date.parse(str(p.last_seen)) ? c.t('tailscale.last_seen', { time: c.fmt.time(Date.parse(p.last_seen)) }) : c.t('tailscale.offline'));
    const tr = c.el('tr');
    for (const v of [str(p.name) || str(p.dns_name), words(p.ips).slice(0, 4).join(', '), str(p.os), seen, p.exit_node === true ? c.t('tailscale.peer_is_exit') : ''])
      tr.appendChild(c.el('td', '', v));
    n.peers.appendChild(tr);
  }
}

// prefs: the exit node picker (only the peers that offer themselves) and the switches.
function prefs(st, running) {
  const p = obj(st.prefs);
  const opts = (Array.isArray(st.exit_node_options) ? st.exit_node_options : [])
    .filter((o) => o && typeof o.id === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(o.id)).slice(0, 256);
  n.exit.replaceChildren();
  const none = c.el('option', '', c.t('tailscale.exit_none'));
  none.value = '';
  n.exit.appendChild(none);
  for (const o of opts) {
    const opt = c.el('option', '', typeof o.name === 'string' ? o.name : o.id);
    opt.value = o.id;
    n.exit.appendChild(opt);
  }
  n.exit.value = typeof p.exit_node_id === 'string' && opts.some((o) => o.id === p.exit_node_id) ? p.exit_node_id : '';
  n.adv.box.checked = p.advertise_exit_node === true;
  n.accept.box.checked = p.accept_routes === true;
  n.ssh.box.checked = p.tailscale_ssh === true;
  n.dns.box.checked = p.accept_dns === true;
  n.routes.value = words(p.advertise_routes).filter((r) => r !== '0.0.0.0/0' && r !== '::/0').join('\n');
  n.loaded = { exit: n.exit.value, adv: n.adv.box.checked, accept: n.accept.box.checked, ssh: n.ssh.box.checked, dns: n.dns.box.checked, routes: n.routes.value };
  c.show(n.form, running);
}

// routeList: the routes field as a list, or the text key of the server rule it breaks.
function routeList(value) {
  const list = value.split(/[\s,]+/).filter(Boolean);
  if (list.length > MAX_ROUTES) return { err: 'tailscale.too_many' };
  for (const r of list) if (r.length > 43 || !/^[0-9a-fA-F.:]+\/[0-9]{1,3}$/.test(r)) return { err: 'tailscale.bad_routes' };
  return { list };
}

function apply() {
  const body = {};
  const l = n.loaded;
  if (n.exit.value !== l.exit) body.exit_node = n.exit.value;
  if (n.adv.box.checked !== l.adv) body.advertise_exit_node = n.adv.box.checked;
  if (n.accept.box.checked !== l.accept) body.accept_routes = n.accept.box.checked;
  if (n.ssh.box.checked !== l.ssh) body.tailscale_ssh = n.ssh.box.checked;
  if (n.dns.box.checked !== l.dns) body.accept_dns = n.dns.box.checked;
  if (n.routes.value !== l.routes) {
    const r = routeList(n.routes.value);
    if (r.err) return c.say(n.msg, r.err, { n: MAX_ROUTES });
    body.advertise_routes = r.list;
  }
  if (!Object.keys(body).length) return c.say(n.msg, 'tailscale.unchanged');
  return send('/api/tailscale/set', body);
}

// sendKey: the auth key leaves the field at once; a key of the wrong shape is not sent.
function sendKey() {
  const key = n.key.value.trim();
  n.key.value = '';
  if (!/^tskey-[A-Za-z0-9-]{10,194}$/.test(key)) return c.say(n.msg, 'tailscale.bad_key');
  return send('/api/tailscale/login_key', { auth_key: key });
}

const CODES = { not_running: 'tailscale.not_running', forbidden: 'tailscale.not_operator', upstream: 'tailscale.refused' };
const FIELDS = { exit_node: 'tailscale.bad_exit', advertise_routes: 'tailscale.bad_routes', auth_key: 'tailscale.bad_key' };

async function send(path, body) {
  const mine = c;
  body.current_password = n.pw.value;
  n.pw.value = '';
  c.say(n.msg, '');
  try {
    const st = await c.post(path, body);
    body.current_password = '';
    body.auth_key = '';
    if (c !== mine || !n) return;
    fill(obj(st));
    c.say(n.msg, 'tailscale.done');
    if (path.endsWith('/up') || path.endsWith('/login_key')) poll(mine);
  } catch (e) {
    body.current_password = '';
    body.auth_key = '';
    if (c !== mine || !n) return;
    if (e.code === 'invalid' && pick(FIELDS, e.field)) return c.say(n.msg, pick(FIELDS, e.field));
    const key = pick(CODES, e.code);
    if (key) return c.say(n.msg, key);
    if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(n.msg, 'shell.retry_after', { n: e.retry });
    if (e.code === 'bad_credentials') return c.say(n.msg, 'tailscale.bad_password');
    c.say(n.msg, e.key || 'error.unreachable');
  }
}

// poll: after Up or a key, the state again every few seconds until it settles (or the page closes).
async function poll(mine) {
  if (n.polling) return;
  n.polling = true;
  try {
    for (let i = 0; i < POLL_MAX && c === mine && n; i++) {
      const st = n.last ? n.last.state : '';
      if (st === 'running' || st === 'stopped' || st === 'not_running' || st === 'error') return;
      await pause(POLL_MS);
      if (c !== mine || !n) return;
      await load();
    }
  } finally {
    if (n) n.polling = false;
  }
}

async function load() {
  const mine = c;
  try {
    const st = await c.api('/api/tailscale');
    if (c === mine && n) fill(obj(st));
  } catch (e) {
    if (c === mine && n) c.notice(e.key || 'error.unreachable');
  }
}

export default {
  id: 'tailscale',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
