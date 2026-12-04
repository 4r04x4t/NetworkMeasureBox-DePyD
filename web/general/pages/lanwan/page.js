// LAN and WAN settings of the general build (orchestrator 2026-12-04), at /network/settings.
// GET /api/network/settings gives nmb-netd's values (the PPPoE password only as "set"), the keys
// root's file locks and a change waiting for its confirm. "Apply" sends POST
// /api/network/settings with the changed keys and current_password; nmb-netd applies them at once
// and undoes them after 300 s unless "Keep" sends POST /api/network/settings/confirm {change_id}.
// Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const list = (v) => (Array.isArray(v) ? v : []);

function card(...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), ...parts));
}

// The settings' fields, each with its literal label key.
const SETTINGS = [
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
];

const CHOICES = {
  wan_proto: ['dhcp', 'static', 'pppoe'], dhcp_enabled: ['true', 'false'], dns_mode: ['auto', 'custom'], dns_fallback_enabled: ['true', 'false'],
  wifi_enabled: ['true', 'false'], wifi_security: ['wpa2', 'wpa3', 'mixed', 'open'], wifi_band: ['auto', '2.4ghz', '5ghz'],
  wifi_channel_width: ['auto'], wifi_standard: ['auto'], wan_mode: ['single', 'failover', 'loadbalance'],
};
const SECRETS = ['pppoe_password', 'wifi_psk'];

function buildSettings() {
  const s = { f: {}, was: {}, pw: c.el('input'), apply: c.el('button', '', c.t('lanwan.settings_apply')),
    keep: c.el('button', '', c.t('lanwan.keep')), pending: c.el('p', 'notice'), msg: c.el('p', 'notice'), change: '' };
  const form = c.el('div', 'login');
  for (const [key, label] of SETTINGS) {
    let i;
    if (Object.hasOwn(CHOICES, key)) {
      i = c.el('select');
      for (const v of CHOICES[key]) c.add(i, Object.assign(c.el('option', '', v), { value: v }));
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
  card( c.el('p', 'muted', c.t('lanwan.settings_note')), form,
    c.add(c.el('label', '', c.t('lanwan.password')), s.pw), c.add(c.el('p'), s.apply, s.keep), s.pending, s.msg);
}

function fillSettings(v) {
  const s = n.set;
  const vals = obj(v.values);
  const locked = list(v.locked);
  for (const [key] of SETTINGS) {
    const i = s.f[key];
    const val = str(vals[key]);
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
  s.change = str(v.pending_change);
  c.show(s.keep, s.change !== '');
  c.show(s.pending, s.change !== '');
  if (s.change) c.bind(s.pending, c.t('lanwan.settings_waiting'));
}

async function loadSettings() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/network/settings'));
    if (c === mine && n) fillSettings(v);
  } catch (e) {
    if (c === mine && n) c.say(n.set.msg, 'lanwan.unreachable');
  }
}

function settingsRefused(e) {
  const s = n.set;
  if (e.code === 'bad_credentials') return c.say(s.msg, 'lanwan.bad_password');
  if (e.code === 'busy') return c.say(s.msg, 'lanwan.code_confirm_pending');
  if (e.code === 'invalid' && e.reason === 'locked_by_file') return c.say(s.msg, 'lanwan.settings_locked');
  if (e.code === 'invalid' && e.reason === 'invalid_plan') return c.say(s.msg, 'lanwan.code_invalid_plan');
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
    const a = obj(await c.post('/api/network/settings', body));
    if (c !== mine || !n) return undefined;
    for (const k of SECRETS) s.f[k].value = '';
    s.change = str(a.change_id);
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
    if (c === mine && n) c.say(n.set.msg, 'lanwan.kept');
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
    loadSettings();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
