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
// Wi-Fi (brief N-07a): GET /api/wifi gives nmb-netd's read-only view: each wireless interface,
// a station's signal and bit rates, and the networks the kernel has seen (strongest first, no
// hardware address). The station (brief N-07) on [wifi] manage: POST /api/wifi/scan {},
// /api/wifi/connect and /api/wifi/disconnect {current_password}; the network is the settings' one.
// LAN and WAN settings have their own page (pages/lanwan).
// WireGuard has its own page (pages/vpn), the DNS blocker too (pages/adblock).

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

function field(name, text, help) { // help: the hint under the field
  const i = c.el('input');
  i.name = name;
  i.maxLength = 15;
  i.autocomplete = 'off';
  return { i, label: c.add(c.el('label', '', text), i, c.el('span', 'hint', help)) };
}

function build() {
  const pw = c.el('input');
  pw.type = 'password';
  pw.name = 'current_password';
  pw.autocomplete = 'current-password';
  n = { state: c.el('p'), fw: c.el('p', 'muted'), pending: c.el('p', 'notice'), msg: c.el('p', 'notice'), pw,
    lan: field('lan', c.t('network.lan'), c.t('network.lan_help')), wan: field('wan', c.t('network.wan'), c.t('network.wan_help')),
    dmz: field('dmz', c.t('network.dmz'), c.t('network.dmz_help')),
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


function card(title, ...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', title), ...parts));
}

function buildViews() {
  n.links = c.table([c.t('network.link_name'), c.t('network.link_kind'), c.t('network.link_state'), c.t('network.link_addresses'), c.t('network.link_routes')]);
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
  n.leases = c.table([c.t('network.lease_ip'), c.t('network.lease_host'), c.t('network.lease_mac'), c.t('network.lease_expires')]);
  n.leasesNote = c.el('p', 'muted');
  n.uplinks = c.table([c.t('network.uplink_priority'), c.t('network.link_name'), c.t('network.uplink_role'), c.t('network.link_state'), c.t('network.uplink_health'), c.t('network.uplink_metric')]);
  n.uplinksMode = c.el('p');
  n.uplinksFailover = c.el('p');
  n.uplinksNote = c.el('p', 'muted');
  card(c.t('network.uplinks_title'), c.el('p', 'muted', c.t('network.uplinks_intro')), n.uplinksMode, n.uplinksFailover, n.uplinks.el, n.uplinksNote);
  card(c.t('network.links_title'), n.links.el, n.linksNote);
  n.wifi = c.el('div');
  n.wifiNote = c.el('p', 'muted');
  const w = { state: c.el('p'), pw: c.el('input'), msg: c.el('p', 'notice') };
  w.pw.type = 'password';
  w.pw.autocomplete = 'current-password';
  const wb = (text, path, pw) => { const b = c.el('button', '', text); b.type = 'button'; b.addEventListener('click', () => wifiCall(path, pw)); return b; };
  n.st = w;
  card(c.t('network.wifi_title'), n.wifi, n.wifiNote, w.state, c.add(c.el('label', '', c.t('network.password')), w.pw),
    c.add(c.el('p'), wb(c.t('network.wifi_scan'), '/api/wifi/scan', false), wb(c.t('network.wifi_connect'), '/api/wifi/connect', true),
      wb(c.t('network.wifi_disconnect'), '/api/wifi/disconnect', true)), w.msg);
  card(c.t('network.measuring_title'), n.measuring, n.dead, n.deadNote);
  card(c.t('network.firewall_title'), n.fwState, n.fwRules, n.fwOwners);
  card(c.t('network.mode_title'), n.modeState, n.modeLast);
  card(c.t('network.dhcp_title'), n.dhcp, n.dhcpNote, n.leases.el, n.leasesNote);
}

// textRow(texts): a row of text cells.
function textRow(texts) { return c.add(c.el('tr'), ...texts.map((text) => c.el('td', '', text))); }

function rows(body, items, cells) { c.refill(body, items.map(obj), (x) => textRow(cells(x))); }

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

function uplinkRole(v) {
  if (v === 'primary') return c.t('network.uplink_role_primary');
  if (v === 'backup') return c.t('network.uplink_role_backup');
  if (v === 'other') return c.t('network.uplink_role_other');
  return c.t('network.op_unknown');
}

function uplinkState(v) {
  if (v === 'up') return c.t('network.op_up');
  if (v === 'down') return c.t('network.op_down');
  if (v === 'no_address') return c.t('network.uplink_no_address');
  if (v === 'not_found') return c.t('network.uplink_not_found');
  return c.t('network.op_unknown');
}

function wanMode(v) {
  if (v === 'single') return c.t('network.wan_mode_single');
  if (v === 'failover') return c.t('network.wan_mode_failover');
  if (v === 'loadbalance') return c.t('network.wan_mode_loadbalance');
  return c.t('network.op_unknown');
}

function uplinkHealth(v) {
  if (v === 'ok') return c.t('network.health_ok');
  if (v === 'failing') return c.t('network.health_failing');
  if (v === 'unknown') return c.t('network.health_unknown');
  return '-';
}

// failoverLine: the WAN failover's state (package G5b); '' when it is off or not reported.
function failoverLine(f) {
  if (f.state === 'standby') return c.t('network.failover_standby', { target: str(f.target) || '-' });
  if (f.state === 'on_backup') return c.t('network.failover_active', { min: Math.floor((num(f.since_sec) ?? 0) / 60) });
  return '';
}

// fillUplinks: nmb-netd's uplinks (package G5a); u is absent when nmb-netd does not report them.
function fillUplinks(u) {
  const links = list(u.links);
  rows(n.uplinks.body, links, (l) => [String(num(l.priority) ?? '-'), str(l.name),
    uplinkRole(l.role), uplinkState(l.state) + (l.active === true ? ' · ' + c.t('network.uplink_in_use') : ''),
    uplinkHealth(l.health), String(num(l.metric) ?? '-')]);
  c.bind(n.uplinksFailover, u.state === 'ok' ? failoverLine(obj(u.failover)) : '');
  c.bind(n.uplinksMode, u.state === 'ok' ? c.t('network.uplinks_mode', { mode: wanMode(u.wan_mode) }) : '');
  const note = u.state === 'ok' ? (links.length ? '' : c.t('network.uplinks_none')) : u.state === 'config_invalid' ? c.t('network.uplinks_invalid') : c.t('network.uplinks_unknown');
  c.bind(n.uplinksNote, note);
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

function wifiIface(x) {
  const l = obj(x.link);
  const mbit = (v) => (num(v) ? (v / 1000).toFixed(1) : '-');
  const head = c.el('p', '', c.t('network.wifi_iface', { name: str(x.name) || '-', type: str(x.type) || '-', mhz: num(x.freq_mhz) ?? '-' }));
  const link = str(x.type) !== 'station' ? null : c.el('p', l.connected === true ? '' : 'muted', l.connected === true
    ? c.t('network.wifi_link', { dbm: num(l.signal_dbm) ?? '-', tx: mbit(l.tx_kbps), rx: mbit(l.rx_kbps) }) : c.t('network.wifi_not_connected'));
  const scan = list(x.scan);
  const t = c.table([c.t('network.wifi_scan_name'), c.t('network.wifi_scan_freq'), c.t('network.wifi_scan_signal')]);
  rows(t.body, scan, (b) => [(str(b.ssid) || c.t('network.wifi_hidden')) + (b.associated === true ? ' · ' + c.t('network.wifi_joined') : ''),
    String(num(b.freq_mhz) ?? '-'), String(num(b.signal_dbm) ?? '-')]);
  return [head, link, scan.length ? t.el : c.el('p', 'muted', c.t('network.wifi_scan_none'))].filter(Boolean);
}

function fillWifi(v) {
  for (const el of [...n.wifi.children]) n.wifi.removeChild(el);
  const ifaces = list(v.ifaces);
  if (str(v.state) === 'ok' && ifaces.length) c.add(n.wifi, ...ifaces.flatMap((x) => wifiIface(obj(x))));
  const none = str(v.state) === 'none' ? c.t('network.wifi_none') : c.t('network.wifi_unknown');
  c.bind(n.wifiNote, str(v.state) === 'ok' && ifaces.length ? c.t('network.wifi_note') : none);
}

function fillStation(s) {
  const st = str(s.state) || 'off';
  const where = str(s.iface) ? str(s.iface) + ': ' : '';
  const extra = st === 'connected' ? ' · ' + [str(s.ssid), num(s.freq_mhz) ? s.freq_mhz + ' MHz' : '', str(s.key_mgmt)].filter(Boolean).join(' · ') : '';
  const word = (Object.hasOwn(STATION, st) ? STATION[st] : STATION.failed)();
  c.bind(n.st.state, where + word + extra + (str(s.reason) ? ' (' + str(s.reason) + ')' : ''));
}

const STATION = {
  off: () => c.t('network.wifi_station_off'), refused: () => c.t('network.wifi_station_refused'),
  starting: () => c.t('network.wifi_station_starting'), idle: () => c.t('network.wifi_station_idle'),
  connecting: () => c.t('network.wifi_station_connecting'), connected: () => c.t('network.wifi_station_connected'),
  failed: () => c.t('network.wifi_station_failed'), plan_invalid: () => c.t('network.wifi_station_plan_invalid'),
};

async function wifiCall(path, pw) {
  const mine = c;
  c.say(n.st.msg, '');
  try {
    const a = obj(await c.post(path, pw ? { current_password: n.st.pw.value } : {}));
    if (c === mine && n) {
      n.st.pw.value = '';
      fillStation(obj(a.station));
      c.say(n.st.msg, str(a.error) === 'not_running' ? 'network.wifi_not_running' : str(a.error) ? 'network.wifi_failed' : 'network.wifi_done');
    }
  } catch (e) {
    if (c === mine && n) c.say(n.st.msg, e.code === 'bad_credentials' ? 'network.bad_password' : e.key || 'error.unreachable');
  }
  if (c === mine && n) await loadWifi();
}

async function loadWifi() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/wifi'));
    if (c === mine && n) { fillWifi(v); fillStation(obj(v.station)); }
  } catch (e) {
    if (c === mine && n) fillWifi({});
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
  fillUplinks(obj(body.uplinks));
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
    loadWifi();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
