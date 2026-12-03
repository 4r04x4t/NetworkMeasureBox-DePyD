// The network mode page of the general build (package N-03 part 3), at /network. GET
// /api/network/mode shows nmb-netd's running mode, a change waiting for its confirm and the
// firewall's state. "Try router mode" sends POST /api/network/mode {mode: router, lan, wan, dmz?,
// current_password}; the box applies it and undoes it after its confirm time unless "Keep" sends
// POST /api/network/mode/confirm {change_id}. "Back to standalone" is the same switch the other way.
// A refusal names nmb-netd's code as the first issue's code.
// Read-only views (owner only, like the routes): the links of GET /api/links; from
// /api/network/mode the measuring link, the dead default routes, the firewall (rules count, owner
// links) and the LAN DHCP server with its leases (address, host name; the MAC comes masked to its
// last two bytes from nmb-netd). Every value is text.
// DNS blocker (brief N-12): GET /api/adblock gives its state, today's counts and whether it
// answers on the LAN; POST /api/adblock/state {state: on|off} switches blocking.
// WireGuard (brief N-13): GET /api/wg gives the server and its peers (null where a value is not
// known); POST /api/wg/state {state} starts or stops it; POST /api/wg/peers {name, endpoint,
// current_password} answers the device's profile and QR code once: the page shows them until
// "Done" and keeps them nowhere; POST /api/wg/peers/delete {name} revokes a device.

let c = null;
let n = null;

const POLL_MS = 2000;
const CODES = {
  link_missing: 'network.code_link_missing', guard_unverified: 'network.code_guard_unverified', unsupported: 'network.code_unsupported',
  invalid_plan: 'network.code_invalid_plan', confirm_pending: 'network.code_confirm_pending', rules_failed: 'network.code_rules_failed',
  rollback_failed: 'network.code_rollback_failed', unknown_change: 'network.code_unknown_change',
};
const pick = (key) => (typeof key === 'string' && Object.hasOwn(CODES, key) ? CODES[key] : '');
const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const list = (v) => (Array.isArray(v) ? v : []);
const fam = (v) => (num(v) === 6 ? 'IPv6' : 'IPv4');
const pause = (ms) => new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done));

function field(name, text) {
  const i = c.el('input');
  i.name = name;
  i.maxLength = 15;
  i.autocomplete = 'off';
  return { i, label: c.add(c.el('label', '', text), i) };
}

function build() {
  const pw = c.el('input');
  pw.type = 'password';
  pw.name = 'current_password';
  pw.autocomplete = 'current-password';
  n = { state: c.el('p'), fw: c.el('p', 'muted'), pending: c.el('p', 'notice'), msg: c.el('p', 'notice'), pw,
    lan: field('lan', c.t('network.lan')), wan: field('wan', c.t('network.wan')), dmz: field('dmz', c.t('network.dmz')),
    router: c.el('button', '', c.t('network.try_router')), back: c.el('button', '', c.t('network.back_standalone')),
    keep: c.el('button', '', c.t('network.keep')), change: '', polling: false };
  n.msg.setAttribute('role', 'alert');
  for (const b of [n.router, n.back, n.keep]) b.type = 'button';
  c.show(n.keep, false);
  c.show(n.pending, false);
  n.router.addEventListener('click', () => send({ mode: 'router', lan: n.lan.i.value.trim(), wan: n.wan.i.value.trim(), dmz: n.dmz.i.value.trim() }));
  n.back.addEventListener('click', () => send({ mode: 'standalone' }));
  n.keep.addEventListener('click', () => keep());
  const form = c.add(c.el('div', 'login'), n.lan.label, n.wan.label, n.dmz.label,
    c.add(c.el('label', '', c.t('network.password')), n.pw), n.router, n.back);
  c.add(c.root, c.el('h1', '', c.t('page.network.title')), c.el('p', 'muted', c.t('network.intro')), n.state, n.fw, n.pending, n.keep, form, n.msg);
  buildViews();
}

function table(heads) {
  const head = c.el('tr');
  for (const h of heads) head.appendChild(c.el('th', '', h));
  const body = c.el('tbody');
  return { body, el: c.add(c.el('div', 'scroll'), c.add(c.el('table'), c.add(c.el('thead'), head), body)) };
}

function card(title, ...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', title), ...parts));
}

function buildViews() {
  n.links = table([c.t('network.link_name'), c.t('network.link_kind'), c.t('network.link_state'), c.t('network.link_addresses'), c.t('network.link_routes')]);
  n.linksNote = c.el('p', 'muted');
  n.measuring = c.el('p');
  n.dead = c.el('ul');
  n.deadNote = c.el('p', 'muted');
  n.fwState = c.el('p');
  n.fwRules = c.el('p', 'muted');
  n.fwOwners = c.el('p', 'muted');
  n.modeState = c.el('p');
  n.modeLast = c.el('p', 'muted');
  n.dhcp = c.el('p');
  n.dhcpNote = c.el('p', 'notice');
  n.leases = table([c.t('network.lease_ip'), c.t('network.lease_host'), c.t('network.lease_mac'), c.t('network.lease_expires')]);
  n.leasesNote = c.el('p', 'muted');
  card(c.t('network.links_title'), n.links.el, n.linksNote);
  card(c.t('network.measuring_title'), n.measuring, n.dead, n.deadNote);
  card(c.t('network.firewall_title'), n.fwState, n.fwRules, n.fwOwners);
  card(c.t('network.mode_title'), n.modeState, n.modeLast);
  card(c.t('network.dhcp_title'), n.dhcp, n.dhcpNote, n.leases.el, n.leasesNote);
  n.ab = { state: c.el('p'), today: c.el('p'), where: c.el('p', 'muted'), lists: c.el('p', 'muted'), note: c.el('p', 'notice'),
    on: c.el('button', '', c.t('network.adblock_switch_on')), off: c.el('button', '', c.t('network.adblock_switch_off')), msg: c.el('p', 'notice') };
  n.ab.msg.setAttribute('role', 'alert');
  for (const b of [n.ab.on, n.ab.off]) b.type = 'button';
  n.ab.on.addEventListener('click', () => switchAdblock('on'));
  n.ab.off.addEventListener('click', () => switchAdblock('off'));
  card(c.t('network.adblock_title'), n.ab.state, n.ab.today, n.ab.where, n.ab.lists, n.ab.note, c.add(c.el('p'), n.ab.on, n.ab.off), n.ab.msg);
  buildWG();
}

function input(name, max, type) {
  const i = c.el('input');
  i.name = name;
  i.maxLength = max;
  i.autocomplete = type === 'password' ? 'current-password' : 'off';
  if (type) i.type = type;
  return i;
}

function buildWG() {
  const w = { state: c.el('p'), facts: c.el('p', 'muted'), count: c.el('p', 'muted'), note: c.el('p', 'notice'), msg: c.el('p', 'notice'),
    on: c.el('button', '', c.t('network.wg_switch_on')), off: c.el('button', '', c.t('network.wg_switch_off')),
    peers: table([c.t('network.wg_peer_name'), c.t('network.wg_peer_address'), c.t('network.wg_peer_online'), c.t('network.wg_peer_handshake'),
      c.t('network.wg_peer_traffic'), c.t('network.wg_peer_action')]),
    name: input('name', 32), endpoint: input('endpoint', 260), pw: input('current_password', 128, 'password'),
    add: c.el('button', '', c.t('network.wg_add')), hide: c.el('button', '', c.t('network.wg_hide')),
    issued: c.el('div'), qr: c.el('img', 'qr'), profile: c.el('pre'), applied: c.el('p', 'muted') };
  n.wg = w;
  w.msg.setAttribute('role', 'alert');
  w.qr.alt = c.t('network.wg_qr_alt');
  for (const b of [w.on, w.off, w.add, w.hide]) b.type = 'button';
  w.on.addEventListener('click', () => switchWG('on'));
  w.off.addEventListener('click', () => switchWG('off'));
  w.add.addEventListener('click', () => addPeer());
  w.hide.addEventListener('click', () => hideIssued());
  c.add(w.issued, c.el('p', 'notice', c.t('network.wg_once')), w.qr, w.profile, w.applied, w.hide);
  c.show(w.issued, false);
  const form = c.add(c.el('div', 'login'), c.el('h3', '', c.t('network.wg_add_title')),
    c.add(c.el('label', '', c.t('network.wg_name')), w.name), c.add(c.el('label', '', c.t('network.wg_endpoint')), w.endpoint),
    c.add(c.el('label', '', c.t('network.password')), w.pw), w.add);
  card(c.t('network.wg_title'), w.state, w.facts, w.count, w.note, c.add(c.el('p'), w.on, w.off), w.peers.el, form, w.issued, w.msg,
    c.el('p', 'muted', c.t('network.wg_no_forwarding')));
}

function wgState(v) {
  if (v.supported !== true) return c.t('network.wg_unsupported');
  if (str(v.state) === 'running') return c.t('network.wg_state', { state: c.t('network.wg_running') });
  if (str(v.state) === 'failed') return c.t('network.wg_state', { state: c.t('network.wg_failed', { code: str(v.code) }) });
  return c.t('network.wg_state', { state: c.t('network.wg_off') });
}

function wgNote(v) {
  if (str(v.register) === 'invalid') return c.t('network.wg_register_invalid');
  if (str(v.mismatch) === 'running_while_off') return c.t('network.wg_running_while_off');
  return '';
}

function online(p) {
  if (p.online === true) return c.t('network.wg_yes');
  if (p.online === false) return c.t('network.wg_no');
  if (str(p.state) === 'removing') return c.t('network.wg_removing');
  return c.t('network.wg_unknown');
}

function handshake(p) {
  const age = num(p.handshake_age_s);
  if (age !== null) return c.t('network.wg_ago', { s: age });
  return num(p.rx_bytes) === 0 ? c.t('network.wg_never') : c.t('network.wg_unknown');
}

function traffic(p) {
  const rx = num(p.rx_bytes);
  const tx = num(p.tx_bytes);
  return rx === null || tx === null ? c.t('network.wg_unknown') : c.t('network.wg_traffic', { rx, tx });
}

function fillWG(v) {
  const w = n.wg;
  const running = str(v.state) === 'running';
  c.bind(w.state, wgState(v));
  c.bind(w.facts, c.t('network.wg_facts', { port: num(v.port) ?? '', subnet: str(v.subnet), ula: str(v.subnet_ipv6) }));
  const total = num(v.peers_total) ?? 0;
  const on = num(v.peers_online);
  c.bind(w.count, on === null ? c.t('network.wg_count_unknown', { total }) : c.t('network.wg_count', { total, online: on }));
  c.bind(w.note, wgNote(v));
  c.show(w.on, v.supported === true && !running);
  c.show(w.off, running);
  if (!w.endpoint.value) w.endpoint.value = str(v.endpoint_suggestion);
  for (const tr of [...w.peers.body.children]) w.peers.body.removeChild(tr);
  for (const it of list(v.peers)) {
    const p = obj(it);
    const tr = c.el('tr');
    const addr = [str(p.ipv4), str(p.ipv6)].filter(Boolean).join(', ');
    for (const text of [str(p.name), addr, online(p), handshake(p), traffic(p)]) tr.appendChild(c.el('td', '', text));
    const del = c.el('button', '', c.t('network.wg_delete'));
    del.type = 'button';
    del.addEventListener('click', () => deletePeer(str(p.name)));
    tr.appendChild(c.add(c.el('td'), del));
    w.peers.body.appendChild(tr);
  }
}

async function loadWG() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/wg'));
    if (c === mine && n) fillWG(v);
  } catch (e) {
    if (c === mine && n) {
      c.bind(n.wg.state, c.t('network.wg_unreachable'));
      for (const el of [n.wg.facts, n.wg.count, n.wg.note]) c.bind(el, '');
      c.show(n.wg.on, false);
      c.show(n.wg.off, false);
    }
  }
}

function wgError(e) {
  switch (e.code) {
    case 'unavailable': return 'network.wg_unreachable';
    case 'exists': return 'network.wg_exists';
    case 'full': return 'network.wg_full';
    case 'conflict': return 'network.wg_conflict';
    case 'not_configured': return 'network.wg_no_endpoint';
    case 'apply_failed': return 'network.wg_apply_failed';
    default: return e.key || 'error.unreachable';
  }
}

async function wgCall(path, body, after) {
  const mine = c;
  c.say(n.wg.msg, '');
  try {
    const out = await c.post(path, body);
    if (c === mine && n) after(obj(out));
  } catch (e) {
    if (c === mine && n) c.say(n.wg.msg, wgError(e));
  }
  if (c === mine && n) await loadWG();
}

const switchWG = (state) => wgCall('/api/wg/state', { state }, () => c.say(n.wg.msg, 'network.wg_done'));
const deletePeer = (name) => wgCall('/api/wg/peers/delete', { name }, () => c.say(n.wg.msg, 'network.wg_deleted'));

function addPeer() {
  const w = n.wg;
  const body = { name: w.name.value.trim(), endpoint: w.endpoint.value.trim(), current_password: w.pw.value };
  w.pw.value = '';
  return wgCall('/api/wg/peers', body, (out) => {
    w.qr.src = str(out.qr_png).startsWith('data:image/png;base64,') ? str(out.qr_png) : '';
    c.bind(w.profile, str(out.profile));
    c.bind(w.applied, out.applied === true ? '' : c.t('network.wg_not_applied'));
    c.show(w.issued, true);
    w.name.value = '';
  });
}

function hideIssued() {
  const w = n.wg;
  w.qr.removeAttribute('src');
  c.bind(w.profile, '');
  c.show(w.issued, false);
}

function adblockState(s) {
  if (s === 'on') return c.t('network.adblock_on');
  if (s === 'paused') return c.t('network.adblock_paused');
  return c.t('network.adblock_off');
}

function adblockNote(code) {
  if (code === 'no_upstream') return c.t('network.adblock_no_upstream');
  if (code === 'listener_error') return c.t('network.adblock_listener_error');
  return '';
}

function fillAdblock(v) {
  const st = str(v.state);
  const today = obj(v.today);
  const q = num(today.queries) ?? 0;
  c.bind(n.ab.state, c.t('network.adblock_state', { state: adblockState(st) }));
  c.bind(n.ab.today, q > 0 ? c.t('network.adblock_today', { blocked: num(today.blocked) ?? 0, queries: q }) : c.t('network.adblock_no_queries'));
  c.bind(n.ab.where, v.listening === true ? c.t('network.adblock_listening') : c.t('network.adblock_not_listening'));
  const lists = num(v.lists_enabled) ?? 0;
  c.bind(n.ab.lists, lists > 0 ? c.t('network.adblock_lists', { n: lists, names: num(v.set_size) ?? 0 }) : c.t('network.adblock_no_lists'));
  c.bind(n.ab.note, adblockNote(str(v.code)));
  c.show(n.ab.on, st === 'off');
  c.show(n.ab.off, st !== 'off');
}

async function loadAdblock() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/adblock'));
    if (c === mine && n) fillAdblock(v);
  } catch (e) {
    if (c === mine && n) {
      c.bind(n.ab.state, c.t('network.adblock_unreachable'));
      for (const el of [n.ab.today, n.ab.where, n.ab.lists, n.ab.note]) c.bind(el, '');
      c.show(n.ab.on, false);
      c.show(n.ab.off, false);
    }
  }
}

async function switchAdblock(state) {
  const mine = c;
  c.say(n.ab.msg, '');
  try {
    await c.post('/api/adblock/state', { state });
    if (c === mine && n) c.say(n.ab.msg, 'network.adblock_done');
  } catch (e) {
    if (c === mine && n) c.say(n.ab.msg, e.code === 'unavailable' ? 'network.adblock_unreachable' : e.key || 'error.unreachable');
  }
  if (c === mine && n) await loadAdblock();
}

function rows(body, items, cells) {
  for (const tr of [...body.children]) body.removeChild(tr);
  for (const it of items) {
    const tr = c.el('tr');
    for (const text of cells(obj(it))) tr.appendChild(c.el('td', '', text));
    body.appendChild(tr);
  }
}

function linkState(l) {
  const o = str(l.operstate);
  const op = o === 'up' ? c.t('network.op_up') : ['down', 'dormant', 'lowerlayerdown'].includes(o) ? c.t('network.op_down') : c.t('network.op_unknown');
  const parts = [l.admin_up === true ? op : c.t('network.op_admin_down')];
  if (l.carrier === false) parts.push(c.t('network.no_carrier'));
  return parts.join(' · ');
}

function route(r) {
  const line = c.t('network.route_line', { family: fam(r.family), gateway: str(r.gateway) || '-', metric: num(r.metric) ?? '-' });
  return r.linkdown === true ? line + ' · ' + c.t('network.route_dead') : line;
}

function fillLinks(v) {
  const links = list(v.links);
  rows(n.links.body, links, (l) => [str(l.name), str(l.kind), linkState(l), list(l.addresses).map(str).join(', '), list(l.default_routes).map((r) => route(obj(r))).join('; ')]);
  c.bind(n.linksNote, v.state === 'ok' ? (links.length ? '' : c.t('network.links_none')) : c.t('network.links_unknown'));
}

function fillMeasuring(m, dead) {
  const link = str(m.link);
  c.bind(n.measuring, link ? c.t('network.measuring_line', { link, state: str(m.state) || '-' }) : c.t('network.measuring_none', { reason: str(m.reason) || '-' }));
  for (const li of [...n.dead.children]) n.dead.removeChild(li);
  for (const d of dead.map(obj)) {
    const marks = [d.foreign === true ? c.t('network.dead_foreign') : '', d.removed === true ? c.t('network.dead_removed') : ''].filter(Boolean);
    const text = c.t('network.dead_row', { link: str(d.link) || '-', family: fam(d.family), metric: num(d.metric) ?? '-' });
    n.dead.appendChild(c.el('li', '', [text, ...marks].join(' · ')));
  }
  c.bind(n.deadNote, dead.length ? '' : c.t('network.dead_none'));
}

function fillFirewall(fw) {
  c.bind(n.fwState, c.t('network.firewall', { state: str(fw.state) || '-' }) + ' · ' + (fw.enforce === true ? c.t('network.fw_enforcing') : c.t('network.fw_not_enforcing')));
  c.bind(n.fwRules, c.t('network.fw_rules', { n: num(fw.rules) ?? 0 }));
  const owners = list(fw.owner_links).map(str).filter(Boolean);
  c.bind(n.fwOwners, owners.length ? c.t('network.fw_owner_links', { links: owners.join(', ') }) : c.t('network.fw_owner_none'));
}

function dhcpState(st, ids) {
  if (st === 'serving') return c.t('network.dhcp_serving');
  if (st === 'foreign_server') return c.t('network.dhcp_foreign', { ids });
  if (st === 'probe_failed') return c.t('network.dhcp_probe_failed');
  if (st === 'socket_failed') return c.t('network.dhcp_socket_failed');
  if (st === 'probing') return c.t('network.dhcp_probing');
  return c.t('network.op_unknown');
}

function fillDHCP(d) {
  const st = str(d.state);
  const foreign = list(d.foreign_servers).map(str).join(', ');
  if (!st) c.bind(n.dhcp, c.t('network.dhcp_off'));
  else c.bind(n.dhcp, dhcpState(st, foreign || '-') + ' · ' + c.t('network.dhcp_leases', { n: num(d.leases) ?? 0 }));
  c.bind(n.dhcpNote, d.warning === 'foreign_server_seen' ? c.t('network.dhcp_warning', { ids: foreign || '-' }) : '');
  const leases = list(d.lease_list);
  rows(n.leases.body, leases, (l) => [str(l.ip), str(l.hostname) || '-', str(l.mac), num(l.expires_ts) ? c.fmt.time(l.expires_ts * 1000) : c.t('network.lease_infinite')]);
  const note = d.lease_list_truncated === true ? c.t('network.leases_truncated', { n: leases.length }) : leases.length ? '' : c.t('network.leases_none');
  c.bind(n.leasesNote, st ? note : '');
}

async function loadLinks() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/links'));
    if (c === mine && n) fillLinks(v);
  } catch (e) {
    if (c === mine && n) {
      rows(n.links.body, [], () => []);
      c.bind(n.linksNote, c.t('network.links_unknown'));
    }
  }
}

function modeName(m) {
  if (m === 'router') return c.t('network.mode_router');
  if (m === 'bridge') return c.t('network.mode_bridge');
  return c.t('network.mode_standalone');
}

function fill(body) {
  const m = obj(body.mode);
  const fw = obj(body.firewall);
  c.bind(n.state, c.t('network.active', { mode: modeName(str(m.active)) }));
  c.bind(n.fw, c.t('network.firewall', { state: str(fw.state) || '-' }) + (fw.forwarding === true ? ' · ' + c.t('network.forwarding_on') : ''));
  const last = obj(m.last_switch);
  c.bind(n.modeState, c.t('network.mode_state', { mode: modeName(str(m.active)), state: str(m.state) || '-' }));
  c.bind(n.modeLast, str(last.to) ? c.t('network.mode_last', { from: modeName(str(last.from)), to: modeName(str(last.to)),
    result: [str(last.result), str(last.code)].filter(Boolean).join(' · ') || '-' }) : c.t('network.mode_last_none'));
  fillFirewall(fw);
  fillMeasuring(obj(body.measuring), list(body.dead_routes));
  fillDHCP(obj(body.dhcp_server));
  const p = obj(m.pending_confirm);
  const left = typeof p.left_ms === 'number' && p.left_ms > 0 ? Math.ceil(p.left_ms / 1000) : 0;
  const waiting = str(p.change_id) !== '' && left > 0;
  if (waiting) n.change = str(p.change_id);
  c.show(n.pending, waiting);
  c.show(n.keep, waiting);
  if (waiting) c.bind(n.pending, c.t('network.pending', { s: left }));
  return waiting;
}

function refused(e) {
  if (e.code === 'invalid' && e.field === 'mode' && pick(e.reason)) return c.say(n.msg, pick(e.reason));
  if (e.code === 'invalid' || e.code === 'missing_field' || e.code === 'pattern') return c.say(n.msg, 'network.bad_links');
  if (e.code === 'bad_credentials') return c.say(n.msg, 'network.bad_password');
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(n.msg, 'shell.retry_after', { n: e.retry });
  return c.say(n.msg, e.key || 'error.unreachable');
}

async function send(body) {
  const mine = c;
  if (!body.dmz) delete body.dmz;
  body.current_password = n.pw.value;
  n.pw.value = '';
  c.say(n.msg, '');
  try {
    const a = obj(await c.post('/api/network/mode', body));
    body.current_password = '';
    if (c !== mine || !n) return;
    n.change = str(a.change_id);
    c.say(n.msg, 'network.done');
    poll(mine);
  } catch (e) {
    body.current_password = '';
    if (c === mine && n) refused(e);
  }
}

async function keep() {
  const mine = c;
  try {
    await c.post('/api/network/mode/confirm', { change_id: n.change });
    if (c === mine && n) c.say(n.msg, 'network.kept');
  } catch (e) {
    if (c === mine && n) refused(e);
  }
  if (c === mine && n) await load();
}

// poll: the state again while a change waits for its confirm, so the time left shows.
async function poll(mine) {
  if (n.polling) return;
  n.polling = true;
  try {
    while (c === mine && n && (await load())) await pause(POLL_MS);
  } finally {
    if (n) n.polling = false;
  }
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/network/mode');
    return c === mine && n ? fill(obj(body)) : false;
  } catch (e) {
    if (c === mine && n) c.say(n.msg, 'network.unreachable');
    return false;
  }
}

export default {
  id: 'network',
  mount(ctx) {
    c = ctx;
    build();
    load().then((waiting) => { if (waiting) poll(ctx); });
    loadLinks();
    loadAdblock();
    loadWG();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
