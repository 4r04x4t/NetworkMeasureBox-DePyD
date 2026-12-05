// LAN and WAN settings of the general build (orchestrator 2026-12-04), at /network/settings.
// GET /api/network/settings gives nmb-netd's values (the PPPoE password only as "set"), the keys
// root's file locks and a change waiting for its confirm. "Apply" sends POST
// /api/network/settings with the changed keys and current_password; nmb-netd applies them at once
// and undoes them after 300 s unless "Keep" sends POST /api/network/settings/confirm {change_id}.
// GET /api/network/mac shows the WAN link's MAC address now and its factory one; the buttons put a
// random locally administered address or "" (the factory one) into the wan_mac field.
// GET /api/network/lan-topology lists the wired ports with cable and speed; "Prefer the cable" sends
// POST /api/network/enforce-wired-priority {current_password} (the settings' password field).
// DNS: POST /api/network/dns/test {} lists each resolver's time and answer; /dns/fallback and
// /dns/restore {current_password} are timed settings changes kept with "Keep".
// usb_uplink.* and wifi_share.* (USBUP) go the same way; /api/network/mode's usb_uplink and
// wifi_share parts show the device found and the share's state.
// Every value is text.

let c = null;
let n = null;

function card(...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), ...parts));
}

// The settings' fields, each with its literal label key.
const SETTINGS = [
  ['mode', () => c.t('lanwan.mode')],
  ['gateway_ip', () => c.t('lanwan.gateway_ip')], ['gateway_netmask', () => c.t('lanwan.gateway_netmask')],
  ['dhcp_enabled', () => c.t('lanwan.dhcp_enabled')], ['dhcp_range_start', () => c.t('lanwan.dhcp_range_start')],
  ['dhcp_range_end', () => c.t('lanwan.dhcp_range_end')], ['dhcp_lease_time', () => c.t('lanwan.dhcp_lease_time')],
  ['wan_proto', () => c.t('lanwan.wan_proto')], ['wan_ip', () => c.t('lanwan.wan_ip')],
  ['wan_netmask', () => c.t('lanwan.wan_netmask')], ['wan_gateway', () => c.t('lanwan.wan_gateway')], ['wan_mac', () => c.t('lanwan.wan_mac')],
  ['pppoe_user', () => c.t('lanwan.pppoe_user')], ['pppoe_password', () => c.t('lanwan.pppoe_password')],
  ['pppoe_service_name', () => c.t('lanwan.pppoe_service_name')], ['pppoe_vlan', () => c.t('lanwan.pppoe_vlan')],
  ['dns_mode', () => c.t('lanwan.dns_mode')], ['dns_primary', () => c.t('lanwan.dns_primary')], ['dns_secondary', () => c.t('lanwan.dns_secondary')],
  ['dns_fallback_enabled', () => c.t('lanwan.dns_fallback_enabled')], ['dns_fallback_servers', () => c.t('lanwan.dns_fallback_servers')],
  ['wifi_country_code', () => c.t('lanwan.wifi_country_code')], ['wifi_enabled', () => c.t('lanwan.wifi_enabled')], ['wifi_ssid', () => c.t('lanwan.wifi_ssid')], ['wifi_psk', () => c.t('lanwan.wifi_psk')], ['wifi_security', () => c.t('lanwan.wifi_security')], ['wifi_band', () => c.t('lanwan.wifi_band')], ['wifi_channel', () => c.t('lanwan.wifi_channel')], ['wifi_channel_width', () => c.t('lanwan.wifi_channel_width')], ['wifi_standard', () => c.t('lanwan.wifi_standard')],
  ['wan_interface', () => c.t('lanwan.wan_interface')], ['wan2_interface', () => c.t('lanwan.wan2_interface')],
  ['wan_mode', () => c.t('lanwan.wan_mode')], ['wan2_gateway', () => c.t('lanwan.wan2_gateway')],
  ['usb_uplink.enabled', () => c.t('lanwan.usb_enabled')], ['usb_uplink.interface', () => c.t('lanwan.usb_interface')],
  ['usb_uplink.priority', () => c.t('lanwan.usb_priority')],
  ['wifi_share.enabled', () => c.t('lanwan.share_enabled')], ['wifi_share.lan_interface', () => c.t('lanwan.share_lan')],
  ['wifi_share.address', () => c.t('lanwan.share_address')],
  ['lan_passthrough_enabled', () => c.t('lanwan.pt_enabled')], ['passthrough_ports', () => c.t('lanwan.pt_ports')],
  ['lag_enabled', () => c.t('lanwan.lag_enabled')], ['lag_ports', () => c.t('lanwan.lag_ports')],
  ['lag_mode', () => c.t('lanwan.lag_mode')], ['lag_hash_policy', () => c.t('lanwan.lag_hash')],
];

// network.mode (MODE-AUTO): '' keeps the mode last switched to.
const MODES = { '': () => c.t('lanwan.mode_manual'), auto: () => c.t('lanwan.mode_auto'),
  standalone: () => c.t('lanwan.mode_standalone'), router: () => c.t('lanwan.mode_router') };
const CHOICES = {
  wan_proto: ['dhcp', 'static', 'pppoe'], dhcp_enabled: ['true', 'false'], dns_mode: ['auto', 'custom'], dns_fallback_enabled: ['true', 'false'],
  wifi_enabled: ['true', 'false'], wifi_security: ['wpa2', 'wpa3', 'mixed', 'open'], wifi_band: ['auto', '2.4ghz', '5ghz'],
  wifi_channel_width: ['auto'], wifi_standard: ['auto'], wan_mode: ['single', 'failover', 'loadbalance'], mode: Object.keys(MODES),
  'usb_uplink.enabled': ['false', 'true'], 'usb_uplink.priority': ['backup', 'preferred'], 'wifi_share.enabled': ['false', 'true'],
  lan_passthrough_enabled: ['false', 'true'], lag_enabled: ['false', 'true'],
  lag_mode: ['802.3ad', 'active-backup', 'balance-rr', 'balance-xor', 'balance-tlb', 'balance-alb'], lag_hash_policy: ['layer3+4', 'layer2+3', 'layer2'],
};
// LAN passthrough and aggregation (GAPS-6 item 7): netd's state and its refusal codes.
const TOPO = { up: (v) => c.t('lanwan.topo_up', { dev: c.str(v.ip_device), addr: c.str(v.addr) }), building: () => c.t('lanwan.topo_building'),
  refused: () => c.t('lanwan.topo_refused'), failed: () => c.t('lanwan.topo_failed'), rolled_back: () => c.t('lanwan.topo_rolled_back') };
const TOPO_CODE = { lag_needs_two_ports: () => c.t('lanwan.tc_lag_two'), passthrough_needs_a_port: () => c.t('lanwan.tc_no_port'),
  port_not_wired: () => c.t('lanwan.tc_not_wired'), uplink_not_wired: () => c.t('lanwan.tc_uplink_wired'),
  port_both_uplink_and_passthrough: () => c.t('lanwan.tc_overlap'), port_named_twice: () => c.t('lanwan.tc_twice'),
  port_held_by_other_manager: () => c.t('lanwan.tc_held'), no_uplink: () => c.t('lanwan.tc_no_uplink'),
  standalone_mode_only: () => c.t('lanwan.tc_standalone'), lag_mode_unknown: () => c.t('lanwan.tc_mode') };
const SECRETS = ['pppoe_password', 'wifi_psk'];
const WHY = { router_lease: () => c.t('lanwan.why_lease'), router_answers: () => c.t('lanwan.why_offer'),
  internet_no_dhcp: () => c.t('lanwan.why_internet'), no_cable: () => c.t('lanwan.why_no_cable'),
  no_router: () => c.t('lanwan.why_no_router'), still_no_router: () => c.t('lanwan.why_no_router'),
  pppoe_answers: () => c.t('lanwan.why_pppoe') };
const USB = { off: () => c.t('lanwan.usb_off'), ready: () => c.t('lanwan.usb_ready'), wan: () => c.t('lanwan.usb_wan'),
  no_carrier: () => c.t('lanwan.usb_no_carrier') };
const SHARE = { active: (v) => v.upstream === 'usb'
  ? c.t('lanwan.share_on_usb', { wifi: c.str(v.wifi), lan: c.str(v.lan) }) : c.t('lanwan.share_on', { wifi: c.str(v.wifi), lan: c.str(v.lan) }), no_wifi: () => c.t('lanwan.share_no_wifi'),
  no_port: () => c.t('lanwan.share_no_port'), own_internet: () => c.t('lanwan.share_own'), mode_owned: () => c.t('lanwan.share_mode'),
  failed: () => c.t('lanwan.share_failed') };

function buildSettings() {
  const s = { f: {}, was: {}, pw: c.el('input'), apply: c.el('button', '', c.t('lanwan.settings_apply')),
    keep: c.el('button', '', c.t('common.keep')), pending: c.el('p', 'notice'), msg: c.el('p', 'notice'), change: '' };
  const form = c.el('div', 'login');
  for (const [key, label] of SETTINGS) {
    let i;
    if (Object.hasOwn(CHOICES, key)) {
      i = c.el('select');
      for (const v of CHOICES[key]) c.add(i, Object.assign(c.el('option', '', key === 'mode' ? MODES[v]() : v), { value: v }));
    } else {
      i = c.el('input');
      i.maxLength = 256;
      i.autocomplete = 'off';
      if (SECRETS.includes(key)) { i.type = 'password'; i.autocomplete = 'new-password'; }
    }
    i.name = key;
    s.f[key] = i;
    c.add(form, c.add(c.el('label', '', label()), i));
  }
  s.pw.type = 'password';
  s.pw.autocomplete = 'current-password';
  s.msg.setAttribute('role', 'alert');
  for (const b of [s.apply, s.keep]) b.type = 'button';
  s.apply.addEventListener('click', () => saveSettings());
  s.keep.addEventListener('click', () => keepSettings());
  c.show(s.keep, false);
  c.show(s.pending, false);
  n.set = s;
  n.mode = c.el('p');
  n.usb = c.el('p');
  n.share = c.el('p');
  n.topo = c.el('p');
  card( c.el('p', 'muted', c.t('lanwan.settings_note')), n.mode, n.usb, n.share, n.topo, form,
    c.add(c.el('label', '', c.t('login.password')), s.pw), c.add(c.el('p'), s.apply, s.keep), s.pending, s.msg);
}

// randomMAC: a locally administered unicast address.
function randomMAC() {
  const b = crypto.getRandomValues(new Uint8Array(6));
  b[0] = (b[0] & 0xfc) | 2;
  return [...b].map((x) => x.toString(16).padStart(2, '0')).join(':');
}

function buildMAC() {
  n.mac = c.el('p', 'muted');
  const put = (v) => { n.set.f.wan_mac.value = v; };
  card(n.mac, c.add(c.el('p'), c.button(c.t('lanwan.mac_random'), () => put(randomMAC())), c.button(c.t('lanwan.mac_factory'), () => put(''))));
  c.load('/api/network/mac', (v) => {
    const m = c.obj(v.mac);
    c.bind(n.mac, c.t('lanwan.mac_line', { link: c.str(m.link), now: c.str(m.current) || '-', own: c.str(m.factory) || '-' }));
  }, () => {});
}

function buildPorts() {
  n.ports = c.table([c.t('common.link_name'), c.t('lanwan.port_cable'), c.t('lanwan.port_speed')]);
  n.portMsg = c.el('p', 'notice');
  c.rootCard(c.t('lanwan.ports'), n.ports.el, c.button(c.t('lanwan.prefer_cable'), () => preferCable()), n.portMsg);
}

function loadPorts() {
  c.load('/api/network/lan-topology', (v) => c.refill(n.ports.body, c.arr(v.ports).map(c.obj), (p) => c.textRow([c.str(p.name),
    p.carrier !== true ? c.t('lanwan.cable_no') : p.wired_priority === true ? c.t('lanwan.cable_first') : c.t('lanwan.cable_yes'),
    String(c.num(p.speed_mbps) ?? '-')])), () => {});
}

async function preferCable() {
  const mine = c;
  const pw = n.set.pw.value;
  n.set.pw.value = '';
  try {
    const links = c.arr(c.obj(await c.post('/api/network/enforce-wired-priority', { current_password: pw })).wired).map(c.str);
    if (c === mine && n) c.say(n.portMsg, links.length ? 'lanwan.prefer_done' : 'lanwan.prefer_none', { links: links.join(', ') });
  } catch (e) {
    if (c === mine && n) c.say(n.portMsg, e.reason === 'router_mode' ? 'lanwan.prefer_router' : e.code === 'bad_credentials' ? 'common.wrong_pw' : e.key || 'error.unreachable');
  }
  if (c === mine && n) loadPorts();
}

function buildDNS() {
  n.dns = c.el('ul');
  n.dnsMsg = c.el('p', 'notice');
  card(c.add(c.el('p'), c.button(c.t('lanwan.dns_test'), () => dnsTest()), c.button(c.t('lanwan.dns_use_fallback'), () => dnsChange('fallback')),
    c.button(c.t('lanwan.dns_restore'), () => dnsChange('restore'))), n.dns, n.dnsMsg);
}

function dnsLine(d) {
  const line = d.ok === true ? c.t('lanwan.dns_ok', { server: c.str(d.server), ms: c.num(d.ms) ?? '-', answer: c.str(d.answer) })
    : c.t('lanwan.dns_fail', { server: c.str(d.server) });
  return d.role === 'fallback' ? line + ' · ' + c.t('lanwan.dns_fallback_enabled') : line;
}

async function dnsTest() {
  const mine = c;
  c.say(n.dnsMsg, '');
  try {
    const list = c.arr(c.obj(await c.post('/api/network/dns/test', {})).dns).map(c.obj);
    if (c === mine && n) c.refill(n.dns, list, (d) => c.el('li', '', dnsLine(d)));
  } catch (e) {
    if (c === mine && n) c.say(n.dnsMsg, e.code === 'not_configured' ? 'lanwan.dns_none' : e.key || 'error.unreachable');
  }
}

async function dnsChange(what) {
  const mine = c;
  const pw = n.set.pw.value;
  n.set.pw.value = '';
  try {
    n.set.change = c.str(c.obj(await c.post('/api/network/dns/' + what, { current_password: pw })).change_id);
    if (c === mine && n) c.say(n.dnsMsg, 'lanwan.settings_applied');
  } catch (e) {
    if (c === mine && n) c.say(n.dnsMsg, e.code === 'bad_credentials' ? 'common.wrong_pw' : e.code === 'busy' ? 'common.code_confirm_pending' : 'lanwan.settings_bad');
  }
  if (c === mine && n) loadSettings();
}

function fillSettings(v) {
  const s = n.set;
  const vals = c.obj(v.values);
  const locked = c.arr(v.locked);
  for (const [key] of SETTINGS) {
    const i = s.f[key];
    const val = c.str(vals[key]);
    if (SECRETS.includes(key)) {
      i.value = '';
      i.placeholder = val ? c.t('lanwan.secret_set') : c.t('lanwan.secret_unset');
    } else {
      i.value = val || (i.tagName === 'SELECT' ? i.value : '');
    }
    s.was[key] = SECRETS.includes(key) ? '' : i.value;
    i.disabled = locked.includes(key);
    i.title = i.disabled ? c.t('lanwan.settings_locked') : '';
  }
  s.change = c.str(v.pending_change);
  c.show(s.keep, s.change !== '');
  c.show(s.pending, s.change !== '');
  if (s.change) c.bind(s.pending, c.t('lanwan.settings_waiting'));
}

// The running mode and, in auto, why.
function fillMode(v) {
  const m = c.str(c.obj(v.mode).active);
  const ch = c.obj(v.mode_choice);
  const why = ch.reason === 'router_missing' ? c.t('lanwan.why_waiting', { n: c.num(ch.wait_s) ?? '-' }) : (WHY[ch.reason] || (() => ''))();
  c.bind(n.mode, m ? c.t('lanwan.mode_now', { mode: (MODES[m] || (() => m))(), why }) : '');
  // The USB uplink (USBUP): the link picked, else the first found, with its state.
  const u = c.obj(v.usb_uplink);
  const l = c.obj(c.arr(u.links).find((x) => c.obj(x).link === u.link) || c.arr(u.links)[0]);
  const st = USB[u.state];
  c.bind(n.usb, !u.state ? '' : l.link && st ? c.t('lanwan.usb_line', { link: c.str(l.link), driver: c.str(l.driver), state: st() }) : c.t('lanwan.usb_none'));
  const sh = c.obj(v.wifi_share);
  c.bind(n.share, (SHARE[sh.state] || (() => ''))(sh));
  const tp = c.obj(v.lan_topology);
  const codes = c.arr(tp.codes).map((x) => (TOPO_CODE[c.str(x)] || (() => ''))()).filter(Boolean).join(' ');
  c.bind(n.topo, tp.state ? ((TOPO[tp.state] || (() => ''))(tp) + (codes ? ' ' + codes : '')) : '');
}

function loadSettings() {
  c.load('/api/network/mode', fillMode, () => {});
  return c.load('/api/network/settings', fillSettings, () => c.say(n.set.msg, 'common.unreachable'));
}

function settingsRefused(e) {
  const s = n.set;
  if (e.code === 'bad_credentials') return c.say(s.msg, 'common.wrong_pw');
  if (e.code === 'busy') return c.say(s.msg, 'common.code_confirm_pending');
  if (e.code === 'invalid' && e.reason === 'locked_by_file') return c.say(s.msg, 'lanwan.settings_locked');
  if (e.code === 'invalid' && TOPO_CODE[e.field]) return c.bind(s.msg, TOPO_CODE[e.field]());
  if (e.code === 'invalid' && e.reason === 'invalid_plan') return c.say(s.msg, 'common.code_invalid_plan');
  if (e.code === 'invalid' || e.code === 'pattern' || e.code === 'missing_field') return c.say(s.msg, 'lanwan.settings_bad');
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(s.msg, 'shell.retry_after', { n: e.retry });
  return c.say(s.msg, e.key || 'error.unreachable');
}

async function saveSettings() {
  const mine = c;
  const s = n.set;
  const body = {};
  for (const [key] of SETTINGS) {
    const i = s.f[key];
    if (!i.disabled && i.value !== s.was[key]) body[key] = i.value;
  }
  c.say(s.msg, '');
  if (!Object.keys(body).length) return c.say(s.msg, 'lanwan.settings_nothing');
  body.current_password = s.pw.value;
  s.pw.value = '';
  try {
    const a = c.obj(await c.post('/api/network/settings', body));
    if (c !== mine || !n) return undefined;
    for (const k of SECRETS) s.f[k].value = '';
    s.change = c.str(a.change_id);
    c.say(s.msg, 'lanwan.settings_applied');
  } catch (e) {
    if (c === mine && n) settingsRefused(e);
  }
  body.current_password = '';
  if (c === mine && n) await loadSettings();
  return undefined;
}

async function keepSettings() {
  const mine = c;
  try {
    await c.post('/api/network/settings/confirm', { change_id: n.set.change });
    if (c === mine && n) c.say(n.set.msg, 'common.kept');
  } catch (e) {
    if (c === mine && n) settingsRefused(e);
  }
  if (c === mine && n) await loadSettings();
}

export default {
  id: 'lanwan',
  mount(ctx) {
    c = ctx;
    n = {};
    c.add(c.root, c.el('h1', '', c.t('page.lanwan.title')));
    buildSettings();
    buildMAC();
    buildPorts();
    buildDNS();
    loadSettings();
    loadPorts();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
