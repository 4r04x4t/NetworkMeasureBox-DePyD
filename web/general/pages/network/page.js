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
// Joining a picked network (package WIFI-CLIENT): POST /api/wifi/join {ssid, passphrase, hidden,
// open, save, current_password}; when it left a connected network, "Keep" sends POST
// /api/wifi/confirm before confirm_by_ts or netd goes back. GET /api/wifi/saved lists saved
// names; /api/wifi/saved/activate {ssid, current_password} and /saved/delete {ssid}.
// LAN and WAN settings have their own page (pages/lanwan).
// WireGuard has its own page (pages/vpn), the DNS blocker too (pages/adblock).

let c = null;
let n = null;

const POLL_MS = 2000;
const CODES = {
  link_missing: 'network.code_link_missing', guard_unverified: 'network.code_guard_unverified', unsupported: 'network.code_unsupported',
  invalid_plan: 'common.code_invalid_plan', confirm_pending: 'common.code_confirm_pending', rules_failed: 'network.code_rules_failed',
  rollback_failed: 'network.code_rollback_failed', unknown_change: 'network.code_unknown_change',
};
const pick = (key) => (typeof key === 'string' && Object.hasOwn(CODES, key) ? CODES[key] : '');
const fam = (v) => (c.num(v) === 6 ? 'IPv6' : 'IPv4');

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
    keep: c.el('button', '', c.t('common.keep')), change: '', polling: false };
  n.msg.setAttribute('role', 'alert');
  for (const b of [n.router, n.back, n.keep]) b.type = 'button';
  c.show(n.keep, false);
  c.show(n.pending, false);
  n.router.addEventListener('click', () => send({ mode: 'router', lan: n.lan.i.value.trim(), wan: n.wan.i.value.trim(), dmz: n.dmz.i.value.trim() }));
  n.back.addEventListener('click', () => send({ mode: 'standalone' }));
  n.keep.addEventListener('click', () => keep());
  const form = c.add(c.el('div', 'login'), n.lan.label, n.wan.label, n.dmz.label,
    c.add(c.el('label', '', c.t('login.password')), n.pw), n.router, n.back);
  c.add(c.root, c.el('h1', '', c.t('page.network.title')), c.el('p', 'muted', c.t('network.intro')), n.state, n.fw, n.pending, n.keep, form, n.msg);
  buildViews();
}

function buildViews() {
  n.links = c.table([c.t('common.link_name'), c.t('network.link_kind'), c.t('iperfsrv.col_state'), c.t('common.link_addresses'), c.t('network.link_routes')]);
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
  n.leases = c.table([c.t('trace.col_ip'), c.t('network.lease_host'), c.t('network.lease_mac'), c.t('network.lease_expires')]);
  n.leasesNote = c.el('p', 'muted');
  n.uplinks = c.table([c.t('network.uplink_priority'), c.t('common.link_name'), c.t('network.uplink_role'), c.t('iperfsrv.col_state'), c.t('network.uplink_health'), c.t('network.uplink_metric')]);
  n.uplinksMode = c.el('p');
  n.uplinksFailover = c.el('p');
  n.uplinksNote = c.el('p', 'muted');
  c.rootCard(c.t('network.uplinks_title'), c.el('p', 'muted', c.t('network.uplinks_intro')), n.uplinksMode, n.uplinksFailover, n.uplinks.el, n.uplinksNote);
  c.rootCard(c.t('network.links_title'), n.links.el, n.linksNote);
  buildWifi();
  c.rootCard(c.t('network.measuring_title'), n.measuring, n.dead, n.deadNote);
  c.rootCard(c.t('iperfsrv.col_firewall'), n.fwState, n.fwRules, n.fwOwners);
  c.rootCard(c.t('common.mode_title'), n.modeState, n.modeLast);
  c.rootCard(c.t('network.dhcp_title'), n.dhcp, n.dhcpNote, n.leases.el, n.leasesNote);
}

function check(text) {
  const i = c.el('input');
  i.type = 'checkbox';
  return { i, label: c.add(c.el('label', '', text), i) };
}

// The Wi-Fi card: the radios and the networks seen, netd's station, and joining a picked network.
function buildWifi() {
  n.wifi = c.el('div');
  n.wifiNote = c.el('p', 'muted');
  const w = { state: c.el('p'), pw: c.el('input'), msg: c.el('p', 'notice'), ssid: c.el('input'), pass: c.el('input'), names: c.el('datalist'),
    hidden: check(c.t('network.wifi_hidden_net')), open: check(c.t('network.wifi_open_net')), save: check(c.t('network.wifi_save')),
    confirm: c.el('p', 'notice'), saved: c.table([c.t('network.wifi_saved'), '']) };
  w.pw.type = w.pass.type = 'password';
  w.pw.autocomplete = 'current-password';
  w.pass.autocomplete = 'off';
  w.ssid.name = 'ssid';
  w.pass.name = 'passphrase';
  w.ssid.maxLength = 32;
  w.pass.maxLength = 64;
  w.names.id = 'wifi-names';
  w.ssid.setAttribute('list', w.names.id);
  w.save.i.checked = true;
  const wb = (text, fn) => { const b = c.el('button', '', text); b.type = 'button'; b.addEventListener('click', fn); return b; };
  w.keep = wb(c.t('network.wifi_keep'), () => wifiCall('/api/wifi/confirm', false));
  n.st = w;
  const join = () => wifiCall('/api/wifi/join', true, { ssid: w.ssid.value, passphrase: w.pass.value, hidden: w.hidden.i.checked, open: w.open.i.checked, save: w.save.i.checked });
  c.rootCard(c.t('common.wifi_title'), n.wifi, n.wifiNote, w.state, w.confirm, w.keep, c.add(c.el('label', '', c.t('login.password')), w.pw),
    c.add(c.el('p'), wb(c.t('network.wifi_scan'), () => wifiCall('/api/wifi/scan', false)), wb(c.t('network.wifi_connect'), () => wifiCall('/api/wifi/connect', true)),
      wb(c.t('network.wifi_disconnect'), () => wifiCall('/api/wifi/disconnect', true))),
    c.add(c.el('label', '', c.t('network.wifi_ssid')), w.ssid, w.names), c.add(c.el('label', '', c.t('network.wifi_pass')), w.pass),
    w.hidden.label, w.open.label, w.save.label, wb(c.t('network.wifi_join'), join), w.msg, w.saved.el);
  c.show(w.keep, false);
}

// c.textRow(texts): a row of text cells.

function rows(body, items, cells) { c.refill(body, items.map(c.obj), (x) => c.textRow(cells(x))); }

function linkState(l) {
  const o = c.str(l.operstate);
  const op = o === 'up' ? c.t('network.op_up') : ['down', 'dormant', 'lowerlayerdown'].includes(o) ? c.t('network.op_down') : c.t('network.op_unknown');
  const parts = [l.admin_up === true ? op : c.t('network.op_admin_down')];
  if (l.carrier === false) parts.push(c.t('network.no_carrier'));
  return parts.join(' · ');
}

function route(r) {
  const line = c.t('network.route_line', { family: fam(r.family), gateway: c.str(r.gateway) || '-', metric: c.num(r.metric) ?? '-' });
  return r.linkdown === true ? line + ' · ' + c.t('network.route_dead') : line;
}

function fillLinks(v) {
  const links = c.arr(v.links);
  rows(n.links.body, links, (l) => [c.str(l.name), c.str(l.kind), linkState(l), c.arr(l.addresses).map(c.str).join(', '), c.arr(l.default_routes).map((r) => route(c.obj(r))).join('; ')]);
  c.bind(n.linksNote, v.state === 'ok' ? (links.length ? '' : c.t('network.links_none')) : c.t('network.links_unknown'));
}

function fillMeasuring(m, dead) {
  const link = c.str(m.link);
  c.bind(n.measuring, link ? c.t('network.measuring_line', { link, state: c.str(m.state) || '-' }) : c.t('network.measuring_none', { reason: c.str(m.reason) || '-' }));
  for (const li of [...n.dead.children]) n.dead.removeChild(li);
  for (const d of dead.map(c.obj)) {
    const marks = [d.foreign === true ? c.t('network.dead_foreign') : '', d.removed === true ? c.t('network.dead_removed') : ''].filter(Boolean);
    const text = c.t('network.dead_row', { link: c.str(d.link) || '-', family: fam(d.family), metric: c.num(d.metric) ?? '-' });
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

// failoverLine: the WAN failover's or load balancing's state (packages G5b, GAPS-6 item 2); '' when it is off or not reported.
function failoverLine(f) {
  if (f.state === 'standby') return c.t('network.failover_standby', { target: c.str(f.target) || '-' });
  if (f.state === 'on_backup') return c.t('network.failover_active', { min: Math.floor((c.num(f.since_sec) ?? 0) / 60) });
  if (f.state === 'balancing') return c.t('network.balance_both', { target: c.str(f.target) || '-' });
  if (f.state === 'primary_only') return c.t('network.balance_primary');
  if (f.state === 'backup_only') return c.t('network.balance_backup');
  return '';
}

// fillUplinks: nmb-netd's uplinks (package G5a); u is absent when nmb-netd does not report them.
function fillUplinks(u) {
  const links = c.arr(u.links);
  rows(n.uplinks.body, links, (l) => [String(c.num(l.priority) ?? '-'), c.str(l.name),
    uplinkRole(l.role), uplinkState(l.state) + (l.active === true ? ' · ' + c.t('network.uplink_in_use') : ''),
    uplinkHealth(l.health), String(c.num(l.metric) ?? '-')]);
  c.bind(n.uplinksFailover, u.state === 'ok' ? failoverLine(c.obj(u.failover)) : '');
  c.bind(n.uplinksMode, u.state === 'ok' ? c.t('network.uplinks_mode', { mode: wanMode(u.wan_mode) }) : '');
  const note = u.state === 'ok' ? (links.length ? '' : c.t('network.uplinks_none')) : u.state === 'config_invalid' ? c.t('network.uplinks_invalid') : c.t('network.uplinks_unknown');
  c.bind(n.uplinksNote, note);
}

function fillFirewall(fw) {
  c.bind(n.fwState, c.t('network.firewall', { state: c.str(fw.state) || '-' }) + ' · ' + (fw.enforce === true ? c.t('network.fw_enforcing') : c.t('network.fw_not_enforcing')));
  c.bind(n.fwRules, c.t('network.fw_rules', { n: c.num(fw.rules) ?? 0 }));
  const owners = c.arr(fw.owner_links).map(c.str).filter(Boolean);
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
  const st = c.str(d.state);
  const foreign = c.arr(d.foreign_servers).map(c.str).join(', ');
  if (!st) c.bind(n.dhcp, c.t('network.dhcp_off'));
  else c.bind(n.dhcp, dhcpState(st, foreign || '-') + ' · ' + c.t('network.dhcp_leases', { n: c.num(d.leases) ?? 0 }));
  c.bind(n.dhcpNote, d.warning === 'foreign_server_seen' ? c.t('network.dhcp_warning', { ids: foreign || '-' }) : '');
  const leases = c.arr(d.lease_list);
  rows(n.leases.body, leases, (l) => [c.str(l.ip), c.str(l.hostname) || '-', c.str(l.mac), c.num(l.expires_ts) ? c.fmt.time(l.expires_ts * 1000) : c.t('network.lease_infinite')]);
  const note = d.lease_list_truncated === true ? c.t('network.leases_truncated', { n: leases.length }) : leases.length ? '' : c.t('network.leases_none');
  c.bind(n.leasesNote, st ? note : '');
}

function loadLinks() {
  return c.load('/api/links', fillLinks, () => {
    rows(n.links.body, [], () => []);
    c.bind(n.linksNote, c.t('network.links_unknown'));
  });
}

function wifiIface(x) {
  const l = c.obj(x.link);
  const mbit = (v) => (c.num(v) ? (v / 1000).toFixed(1) : '-');
  const head = c.el('p', '', c.t('network.wifi_iface', { name: c.str(x.name) || '-', type: c.str(x.type) || '-', mhz: c.num(x.freq_mhz) ?? '-' }));
  const link = c.str(x.type) !== 'station' ? null : c.el('p', l.connected === true ? '' : 'muted', l.connected === true
    ? c.t('network.wifi_link', { dbm: c.num(l.signal_dbm) ?? '-', tx: mbit(l.tx_kbps), rx: mbit(l.rx_kbps) }) : c.t('network.wifi_not_connected'));
  const scan = c.arr(x.scan);
  const t = c.table([c.t('network.wifi_scan_name'), c.t('network.wifi_scan_freq'), c.t('network.wifi_col_channel'), c.t('network.wifi_col_security'), c.t('network.wifi_scan_signal')]);
  rows(t.body, scan, (b) => [(c.str(b.ssid) || c.t('network.wifi_hidden')) + (b.associated === true ? ' · ' + c.t('network.wifi_joined') : ''),
    String(c.num(b.freq_mhz) ?? '-'), String(c.num(b.channel) || '-'), secWord(c.str(b.security)), String(c.num(b.signal_dbm) ?? '-')]);
  for (const b of scan.map(c.obj)) if (c.str(b.ssid)) c.add(n.st.names, Object.assign(c.el('option'), { value: c.str(b.ssid) }));
  const r = c.obj(x.radio);
  const caps = x.radio ? c.el('p', 'muted', c.t('network.wifi_caps', { bands: c.arr(r.bands).map(c.str).join(', ') || '-',
    both: r.ap_and_station === true ? '\u2713' : '\u2717' })) : null;
  return [head, caps, link, scan.length ? t.el : c.el('p', 'muted', c.t('network.wifi_scan_none'))].filter(Boolean);
}

// secWord: a security code as shown; codes are protocol names except "open".
const secWord = (s) => (s === 'open' ? c.t('network.wifi_sec_open') : s === 'enterprise' ? '802.1X' : s.toUpperCase().replace('_', '/') || '-');

function fillWifi(v) {
  for (const el of [...n.wifi.children]) n.wifi.removeChild(el);
  for (const el of [...n.st.names.children]) n.st.names.removeChild(el);
  const ifaces = c.arr(v.ifaces);
  if (c.str(v.state) === 'ok' && ifaces.length) c.add(n.wifi, ...ifaces.flatMap((x) => wifiIface(c.obj(x))));
  const none = c.str(v.state) === 'none' ? c.t('network.wifi_none') : c.t('network.wifi_unknown');
  c.bind(n.wifiNote, c.str(v.state) === 'ok' && ifaces.length ? c.t('network.wifi_note') : none);
}

function fillStation(s) {
  const st = c.str(s.state) || 'off';
  const where = c.str(s.iface) ? c.str(s.iface) + ': ' : '';
  const extra = st === 'connected' ? ' · ' + [c.str(s.ssid), c.num(s.freq_mhz) ? s.freq_mhz + ' MHz' : '', c.str(s.key_mgmt)].filter(Boolean).join(' · ') : '';
  const word = (Object.hasOwn(STATION, st) ? STATION[st] : STATION.failed)();
  c.bind(n.st.state, where + word + extra + (c.str(s.reason) ? ' (' + c.str(s.reason) + ')' : ''));
}

const STATION = {
  off: () => c.t('network.wifi_station_off'), refused: () => c.t('network.wifi_station_refused'),
  starting: () => c.t('network.wifi_station_starting'), idle: () => c.t('network.wifi_station_idle'),
  connecting: () => c.t('network.wifi_station_connecting'), connected: () => c.t('network.wifi_station_connected'),
  failed: () => c.t('network.wifi_station_failed'), plan_invalid: () => c.t('network.wifi_station_plan_invalid'),
};

const WIFI_ERR = { not_running: 'network.wifi_not_running', open_not_ticked: 'network.wifi_err_open', bad_network: 'network.wifi_err_bad',
  access_point: 'network.wifi_err_ap', confirm_pending: 'network.wifi_err_pending' };

function fillConfirm(by) {
  c.show(n.st.keep, by > 0);
  c.bind(n.st.confirm, by > 0 ? c.t('network.wifi_confirm', { time: c.fmt.time(by * 1000) }) : '');
}

async function wifiCall(path, pw, body) {
  const mine = c;
  c.say(n.st.msg, '');
  try {
    const a = c.obj(await c.post(path, Object.assign(pw ? { current_password: n.st.pw.value } : {}, body || {})));
    if (c === mine && n) {
      n.st.pw.value = n.st.pass.value = '';
      fillStation(c.obj(a.station));
      fillConfirm(c.num(a.confirm_by_ts) || 0);
      const e = c.str(a.error);
      c.say(n.st.msg, Object.hasOwn(WIFI_ERR, e) ? WIFI_ERR[e] : e ? 'network.wifi_failed' : 'network.wifi_done');
    }
  } catch (e) {
    if (c === mine && n) c.say(n.st.msg, e.code === 'bad_credentials' ? 'common.wrong_pw' : e.key || 'error.unreachable');
  }
  if (c === mine && n) await loadWifi();
}

async function loadSaved() {
  const mine = c;
  const v = c.obj(await c.api('/api/wifi/saved').catch(() => ({})));
  if (c !== mine || !n) return;
  const list = c.arr(v.saved).map(c.obj);
  const btn = (text, fn) => { const b = c.el('button', '', text); b.type = 'button'; b.addEventListener('click', fn); return b; };
  c.refill(n.st.saved.body, list, (x) => c.add(c.el('tr'), c.el('td', '', c.str(x.ssid)), c.add(c.el('td'),
    btn(c.t('network.wifi_use'), () => wifiCall('/api/wifi/saved/activate', true, { ssid: c.str(x.ssid) })),
    btn(c.t('network.wifi_delete'), () => wifiCall('/api/wifi/saved/delete', false, { ssid: c.str(x.ssid) })))));
  c.show(n.st.saved.el, list.length > 0);
}

async function loadWifi() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/wifi'));
    if (c === mine && n) { fillWifi(v); fillStation(c.obj(v.station)); await loadSaved(); }
  } catch (e) {
    if (c === mine && n) fillWifi({});
  }
}

function modeName(m) {
  if (m === 'router') return c.t('code.mode.router');
  if (m === 'bridge') return c.t('network.mode_bridge');
  return c.t('network.mode_standalone');
}

function fill(body) {
  const m = c.obj(body.mode);
  const fw = c.obj(body.firewall);
  c.bind(n.state, c.t('network.active', { mode: modeName(c.str(m.active)) }));
  c.bind(n.fw, c.t('network.firewall', { state: c.str(fw.state) || '-' }) + (fw.forwarding === true ? ' · ' + c.t('network.forwarding_on') : ''));
  const last = c.obj(m.last_switch);
  c.bind(n.modeState, c.t('network.mode_state', { mode: modeName(c.str(m.active)), state: c.str(m.state) || '-' }));
  c.bind(n.modeLast, c.str(last.to) ? c.t('network.mode_last', { from: modeName(c.str(last.from)), to: modeName(c.str(last.to)),
    result: [c.str(last.result), c.str(last.code)].filter(Boolean).join(' · ') || '-' }) : c.t('network.mode_last_none'));
  fillFirewall(fw);
  fillMeasuring(c.obj(body.measuring), c.arr(body.dead_routes));
  fillUplinks(c.obj(body.uplinks));
  fillDHCP(c.obj(body.dhcp_server));
  const p = c.obj(m.pending_confirm);
  const left = typeof p.left_ms === 'number' && p.left_ms > 0 ? Math.ceil(p.left_ms / 1000) : 0;
  const waiting = c.str(p.change_id) !== '' && left > 0;
  if (waiting) n.change = c.str(p.change_id);
  c.show(n.pending, waiting);
  c.show(n.keep, waiting);
  if (waiting) c.bind(n.pending, c.t('network.pending', { s: left }));
  return waiting;
}

function refused(e) {
  if (e.code === 'invalid' && e.field === 'mode' && pick(e.reason)) return c.say(n.msg, pick(e.reason));
  if (e.code === 'invalid' || e.code === 'missing_field' || e.code === 'pattern') return c.say(n.msg, 'network.bad_links');
  if (e.code === 'bad_credentials') return c.say(n.msg, 'common.wrong_pw');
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
    const a = c.obj(await c.post('/api/network/mode', body));
    body.current_password = '';
    if (c !== mine || !n) return;
    n.change = c.str(a.change_id);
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
    if (c === mine && n) c.say(n.msg, 'common.kept');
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
    while (c === mine && n && (await load())) await c.pause(POLL_MS);
  } finally {
    if (n) n.polling = false;
  }
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/network/mode');
    return c === mine && n ? fill(c.obj(body)) : false;
  } catch (e) {
    if (c === mine && n) c.say(n.msg, 'common.unreachable');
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
