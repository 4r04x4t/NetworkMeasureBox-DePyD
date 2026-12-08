// The router page (package RTUI3): the basic settings of the router itself, in the owner's order
// Wi-Fi, guest Wi-Fi, WAN, LAN with the connected devices, system. Root's helper on the box checks
// every value and applies it; a change needs the password again. A change that can cut this
// page's connection (Wi-Fi, guest, WAN, LAN) is undone by the box after a time unless this page
// confirms that it still reaches the box: the page does that by itself as soon as it can. A
// Wi-Fi key or PPPoE password is never shown: an empty field keeps the one set before.

let c = null;
let n = null;
let turn = 0;

// wait(ms): resolves after ms (a timer that cannot run code from a string)
const wait = (ms) => new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done));
// options shown as they are (numbers, zone names); the others have a text router.opt.VALUE
const RAW = /^([0-9]+|[A-Z][A-Za-z_]+\/[A-Za-z_]+|UTC)$/;

const AREAS = {
  wifi: [['on', 'onoff'], ['ssid', 'text'], ['key', 'secret'], ['enc', ['psk2', 'psk-mixed', 'none']], ['channel', ['auto', '1', '2', '3', '4', '5', '6', '7', '8', '9', '10', '11', '12', '13']], ['country', 'text']],
  guest: [['on', 'onoff'], ['ssid', 'text'], ['key', 'secret']],
  wan: [['proto', ['dhcp', 'static', 'pppoe']], ['ip', 'text'], ['mask', 'text'], ['gw', 'text'], ['dns', 'text'], ['user', 'text'], ['pass', 'secret'], ['nat', 'onoff']],
  lan: [['proto', ['dhcp', 'static']], ['ip', 'text'], ['mask', 'text'], ['dhcp', 'onoff'], ['start', 'text'], ['limit', 'text']],
  system: [['hostname', 'text'], ['zone', ['UTC', 'Europe/London', 'Europe/Lisbon', 'Europe/Dublin', 'Europe/Budapest', 'Europe/Berlin', 'Europe/Vienna', 'Europe/Paris', 'Europe/Rome', 'Europe/Madrid', 'Europe/Prague', 'Europe/Warsaw', 'Europe/Amsterdam', 'Europe/Brussels', 'Europe/Zurich', 'Europe/Stockholm', 'Europe/Bucharest', 'Europe/Kyiv', 'Europe/Athens', 'Europe/Helsinki', 'Europe/Istanbul', 'Europe/Moscow', 'America/New_York', 'America/Chicago', 'America/Denver', 'America/Los_Angeles', 'America/Sao_Paulo', 'Asia/Shanghai', 'Asia/Tokyo', 'Asia/Kolkata', 'Australia/Sydney']]],
  reboot: [],
};
// the show answer's key of each field
const SHOWN = {
  wifi: { on: 'wifi_on', ssid: 'wifi_ssid', enc: 'wifi_enc', channel: 'wifi_channel', country: 'wifi_country' },
  guest: { on: 'guest_on', ssid: 'guest_ssid' },
  wan: { proto: 'wan_proto', ip: 'wan_ip', mask: 'wan_mask', gw: 'wan_gw', dns: 'wan_dns', user: 'wan_user', nat: 'wan_nat' },
  lan: { proto: 'lan_proto', ip: 'lan_ip', mask: 'lan_mask', dhcp: 'lan_dhcp', start: 'lan_start', limit: 'lan_limit' },
  system: { hostname: 'hostname', zone: 'zone' },
};

function control(kind) {
  if (Array.isArray(kind) || kind === 'onoff') {
    const sel = c.el('select');
    for (const v of kind === 'onoff' ? ['1', '0'] : kind) {
      const label = RAW.test(v) ? v : c.t('router.opt.' + (kind === 'onoff' ? 'on' + v : v.replace('-', '_')));
      const o = c.el('option', '', label);
      o.value = v;
      sel.appendChild(o);
    }
    return sel;
  }
  const i = c.el('input');
  if (kind === 'secret') {
    i.type = 'password';
    i.autocomplete = 'new-password';
    i.placeholder = c.t('router.keep_secret');
  }
  return i;
}

function section(area) {
  const s = { form: c.el('form', 'login'), inputs: {}, msg: c.el('p', 'notice'), pw: c.el('input'), btn: c.el('button', '', area === 'reboot' ? c.t('router.reboot') : c.t('router.apply')) };
  s.msg.setAttribute('role', 'alert');
  c.show(s.msg, false);
  s.pw.type = 'password';
  s.pw.autocomplete = 'current-password';
  s.pw.required = true;
  s.btn.type = 'submit';
  c.add(s.form, c.el('h2', '', c.t('router.' + area + '.title')));
  if (area === 'guest') c.add(s.form, c.el('p', 'hint', c.t('router.guest.hint')));
  if (area === 'lan') c.add(s.form, c.el('p', 'hint', c.t('router.lan.hint')));
  for (const [name, kind] of AREAS[area]) {
    s.inputs[name] = control(kind);
    c.add(s.form, c.add(c.el('label', '', c.t('router.field.' + name)), s.inputs[name]));
  }
  c.add(s.form, c.add(c.el('label', '', c.t('router.password')), s.pw), s.btn, s.msg);
  s.form.addEventListener('submit', (e) => {
    e.preventDefault();
    apply(area, s);
  });
  return s;
}

function build() {
  n = { secs: {}, banner: c.el('p', 'notice'), status: c.el('p', 'muted'), devices: c.el('div'), log: c.el('pre') };
  n.banner.setAttribute('role', 'status');
  c.show(n.banner, false);
  c.add(c.root, c.el('h1', '', c.t('page.router.title')), c.el('p', 'muted', c.t('router.intro')), n.banner, n.status);
  for (const area of Object.keys(AREAS)) {
    n.secs[area] = section(area);
    c.add(c.root, n.secs[area].form);
    if (area === 'lan') c.add(c.root, c.el('h2', '', c.t('router.devices')), n.devices);
  }
  c.add(c.root, c.el('h2', '', c.t('router.log')), n.log);
}

function fill(body) {
  for (const [area, keys] of Object.entries(SHOWN)) {
    for (const [name, key] of Object.entries(keys)) {
      if (typeof body[key] === 'string' && body[key] !== '') n.secs[area].inputs[name].value = body[key];
    }
  }
  const mb = (k) => Math.round(Number(body[k] || 0) / 1024);
  c.bind(n.status, c.t('router.status', { up: c.fmt.duration(Number(body.uptime_s || 0) * 1000), free: mb('mem_MemAvailable_kb'), total: mb('mem_MemTotal_kb') }));
  const rows = (Array.isArray(body.lease) ? body.lease : []).map((l) => l.split(' '));
  n.devices.replaceChildren();
  if (!rows.length) c.add(n.devices, c.el('p', 'muted', c.t('router.no_devices')));
  for (const [, mac, ip, name] of rows) c.add(n.devices, c.el('p', '', (name || '?') + ' · ' + ip + ' · ' + mac));
  n.log.textContent = (Array.isArray(body.log) ? body.log : []).join('\n');
  if (Number(body.pending_s) > 0) keepAlive(Number(body.pending_s));
}

// keepAlive(secs): a change waits for this page's word; it is sent as soon as the box takes it
// (one loop at a time: a newer one ends the older).
async function keepAlive(secs) {
  const mine = c;
  const me = ++turn;
  const end = Date.now() + secs * 1000;
  for (;;) {
    await wait(4000);
    if (c !== mine || !n || me !== turn) return;
    const left = Math.max(0, Math.round((end - Date.now()) / 1000));
    c.show(n.banner, true);
    c.bind(n.banner, c.t('router.pending', { s: left }));
    if (left <= 0) {
      c.bind(n.banner, c.t('router.rolled_back'));
      load();
      return;
    }
    try {
      const body = await c.post('/api/router/confirm', null);
      if (c !== mine || !n) return;
      if (body.confirmed === '1' || body.confirmed === '0') {
        c.bind(n.banner, c.t('router.confirmed'));
        load();
        return;
      }
    } catch (e) {
      // too early, or the box cannot be reached (yet): ask again
    }
  }
}

async function apply(area, s) {
  const mine = c;
  const fields = { area, password: s.pw.value };
  s.pw.value = '';
  for (const [name, input] of Object.entries(s.inputs)) fields[name] = input.value;
  s.btn.disabled = true;
  let text = c.t('router.applied');
  try {
    const body = await c.post('/api/router/apply', fields);
    if (c !== mine || !n) return;
    for (const input of Object.values(s.inputs)) if (input.type === 'password') input.value = '';
    if (Number(body.rollback_s) > 0) keepAlive(Number(body.rollback_s));
  } catch (e) {
    if (c !== mine || !n) return;
    const known = Object.prototype.hasOwnProperty.call(s.inputs, e.field);
    const label = known ? c.t('router.field.' + e.field) : e.field;
    if (e.code === 'invalid') text = c.t('router.bad_field', { field: label });
    else if (e.code === 'already_asked') text = c.t('router.wait_confirm');
    else {
      text = '';
      c.notice(e.key || 'error.unreachable');
    }
  }
  c.show(s.msg, Boolean(text));
  c.bind(s.msg, text);
  s.btn.disabled = false;
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/router');
    if (c === mine && n) fill(body);
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

export default {
  id: 'router',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() {
    turn++;
    c = null;
    n = null;
  },
};
