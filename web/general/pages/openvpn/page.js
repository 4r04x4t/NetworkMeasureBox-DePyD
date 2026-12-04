// The OpenVPN page of the general build (brief N-14, part N-14c; Python's OpenVPN tab), at
// /vpn/openvpn. GET /api/openvpn gives the server, its clients (online null where OpenVPN did not
// answer) and nmb-netd's word on the rules; POST /api/openvpn/state {state} starts or stops it;
// POST /api/openvpn/settings {proto, port, subnet, subnet_ipv6, dns, public_endpoint, lan_access}
// changes it; POST /api/openvpn/clients {name, endpoint, current_password} answers the client's
// .ovpn profile once: the page offers it as a download until "Done" and keeps it nowhere (the
// box keeps no client key, so there is no later download); POST /api/openvpn/clients/delete
// {name} revokes a client. Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const list = (v) => (Array.isArray(v) ? v : []);

function input(name, max, type) {
  const i = c.el('input');
  i.name = name;
  i.maxLength = max;
  i.autocomplete = type === 'password' ? 'current-password' : 'off';
  if (type) i.type = type;
  return i;
}

function button(text, fn) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

const row = (text, el) => c.add(c.el('label', '', text), el);

function build() {
  const w = { state: c.el('p'), facts: c.el('p', 'muted'), count: c.el('p', 'muted'), note: c.el('p', 'notice'), msg: c.el('p', 'notice'),
    fwd: c.el('p'), lan: c.el('p', 'muted'), dns: c.el('p', 'muted'),
    on: button(c.t('ovpn.switch_on'), () => toggle('on')), off: button(c.t('ovpn.switch_off'), () => toggle('off')),
    clients: c.table([c.t('ovpn.col_name'), c.t('ovpn.peer_address'), c.t('ovpn.peer_online'), c.t('ovpn.peer_traffic'), c.t('ovpn.col_until'),
      c.t('ovpn.peer_action')]),
    name: input('name', 64), endpoint: input('endpoint', 260), pw: input('current_password', 128, 'password'),
    issued: c.el('div'), file: c.el('p', 'muted') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.profile = { name: '', text: '' };
  c.add(w.issued, c.el('p', 'notice', c.t('ovpn.once')), w.file, c.add(c.el('p'), button(c.t('ovpn.download'), () => download()), button(c.t('ovpn.hide'), () => hideIssued())));
  c.show(w.issued, false);
  const form = c.add(c.el('div', 'login'), c.el('h3', '', c.t('ovpn.add_title')), row(c.t('ovpn.name'), w.name),
    row(c.t('ovpn.endpoint'), w.endpoint), row(c.t('ovpn.password'), w.pw), button(c.t('ovpn.add'), () => addClient()));
  c.add(c.root, c.el('h1', '', c.t('page.openvpn.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('ovpn.title')), w.state, w.facts, w.count, w.note, w.fwd, w.lan, w.dns,
    c.add(c.el('p'), w.on, w.off), w.clients.el, form, w.issued, w.msg));
  buildSettings(w);
}

// buildSettings: protocol, port, ranges, DNS, public address and LAN access.
function buildSettings(w) {
  const proto = c.el('select');
  proto.name = 'proto';
  for (const p of ['udp', 'tcp']) {
    const o = c.el('option', '', p.toUpperCase());
    o.value = p;
    proto.appendChild(o);
  }
  const lan = c.el('input');
  lan.type = 'checkbox';
  lan.name = 'lan_access';
  w.set = { proto, lan, port: input('port', 5), subnet: input('subnet', 18), subnet6: input('subnet_ipv6', 43), dns: input('dns', 170),
    endpoint: input('public_endpoint', 260), msg: c.el('p', 'notice') };
  const s = w.set;
  s.port.inputMode = 'numeric';
  s.msg.setAttribute('role', 'alert');
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('ovpn.settings_title')),
    c.add(c.el('div', 'login'), row(c.t('ovpn.proto'), s.proto), row(c.t('ovpn.port'), s.port), row(c.t('ovpn.subnet'), s.subnet),
      row(c.t('ovpn.subnet6'), s.subnet6), row(c.t('ovpn.dns'), s.dns), row(c.t('ovpn.public_endpoint'), s.endpoint),
      row(c.t('ovpn.lan_access'), s.lan), button(c.t('ovpn.save'), () => saveSettings())),
    c.el('p', 'muted', c.t('ovpn.settings_note')), s.msg));
}

function stateText(v) {
  const st = str(v.state);
  if (st === 'not_installed') return c.t('ovpn.not_installed');
  if (st === 'running') return c.t('ovpn.state', { state: c.t('ovpn.running') });
  if (st === 'failed') return c.t('ovpn.state', { state: c.t('ovpn.failed', { code: str(v.reason) }) });
  return c.t('ovpn.state', { state: c.t('ovpn.off') });
}

// forwarding: netd's word on the rules that let the clients out, and where they may go.
function forwarding(v, set) {
  const f = obj(v.forwarding);
  const st = str(f.state);
  if (str(v.state) !== 'running') return ['', ''];
  if (st === 'unreachable' || st === 'refused') return [c.t('ovpn.fwd_unreachable'), ''];
  if (st !== 'active') return [c.t('ovpn.fwd_wait', { state: st || 'off' }), ''];
  if (f.forwarding !== true) return [c.t('ovpn.fwd_off'), ''];
  return [c.t('ovpn.fwd_on'), set.lan_access === true ? c.t('ovpn.fwd_lan') : c.t('ovpn.fwd_nolan')];
}

function dnsText(v) {
  if (str(v.dns_source) === 'box') return c.t('ovpn.dns_box');
  return c.t('ovpn.dns_list');
}

function online(p) {
  if (p.online === true) return c.t('ovpn.yes');
  if (p.online === false) return c.t('ovpn.no');
  return c.t('ovpn.unknown');
}

function traffic(p) {
  const s = obj(p.session);
  const rx = num(s.rx_bytes);
  const tx = num(s.tx_bytes);
  return p.session && rx !== null && tx !== null ? c.t('ovpn.traffic', { rx, tx }) : '';
}

function fillSettings(set) {
  const s = n.w.set;
  if (s.filled) return;
  s.filled = true;
  s.proto.value = str(set.proto) === 'tcp' ? 'tcp' : 'udp';
  s.port.value = String(num(set.port) ?? '');
  s.subnet.value = str(set.subnet);
  s.subnet6.value = str(set.subnet_ipv6);
  s.dns.value = list(set.dns).map(str).join(', ');
  s.endpoint.value = str(set.public_endpoint);
  s.lan.checked = set.lan_access === true;
}

function clientRow(p) {
  const tr = c.el('tr');
  const s = obj(p.session);
  const addr = [str(s.virtual4), str(s.virtual6)].filter(Boolean).join(', ');
  for (const text of [str(p.name), addr, online(p), traffic(p), c.fmt.time((num(p.not_after) ?? 0) * 1000) || '']) {
    tr.appendChild(c.el('td', '', text));
  }
  return c.add(tr, c.add(c.el('td'), button(c.t('ovpn.delete'), () => deleteClient(str(p.name)))));
}

function fill(v) {
  const w = n.w;
  const set = obj(v.settings);
  const running = str(v.state) === 'running';
  const clients = list(v.clients).map(obj);
  c.bind(w.state, stateText(v));
  c.bind(w.facts, c.t('ovpn.facts', { proto: str(set.proto).toUpperCase(), port: num(set.port) ?? '', subnet: str(set.subnet), ula: str(set.subnet_ipv6) }));
  const known = clients.filter((p) => typeof p.online === 'boolean');
  const total = clients.length;
  c.bind(w.count, running && known.length === total
    ? c.t('ovpn.count', { total, online: known.filter((p) => p.online).length }) : c.t('ovpn.count_unknown', { total }));
  c.bind(w.note, str(v.reason) === 'register_invalid' ? c.t('ovpn.register_invalid') : '');
  const [fwd, lan] = forwarding(v, set);
  c.bind(w.fwd, fwd);
  c.bind(w.lan, lan);
  c.bind(w.dns, running ? dnsText(v) : '');
  fillSettings(set);
  c.show(w.on, str(v.state) !== 'not_installed' && !running);
  c.show(w.off, running);
  c.refill(w.clients.body, clients, clientRow);
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/openvpn'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) {
      c.bind(n.w.state, c.t('ovpn.unreachable'));
      for (const el of [n.w.facts, n.w.count, n.w.note, n.w.fwd, n.w.lan, n.w.dns]) c.bind(el, '');
      c.show(n.w.on, false);
      c.show(n.w.off, false);
    }
  }
}

function errorKey(e) {
  switch (e.code) {
    case 'unavailable': return 'ovpn.unreachable';
    case 'tool_missing': return 'ovpn.not_installed';
    case 'exists': return 'ovpn.exists';
    case 'conflict': return 'ovpn.register_invalid';
    case 'not_configured': return 'ovpn.no_endpoint';
    case 'apply_failed': return 'ovpn.apply_failed';
    case 'invalid': return e.field === 'name' ? 'ovpn.name_invalid' : 'ovpn.invalid';
    default: return e.key || 'error.unreachable';
  }
}

async function call(path, body, after, msg) {
  const mine = c;
  const out = msg || n.w.msg;
  c.say(out, '');
  try {
    const res = await c.post(path, body);
    if (c === mine && n) after(obj(res));
  } catch (e) {
    if (c === mine && n) c.say(out, errorKey(e));
  }
  if (c === mine && n) await load();
}

const toggle = (state) => call('/api/openvpn/state', { state }, () => c.say(n.w.msg, 'ovpn.done'));
const deleteClient = (name) => call('/api/openvpn/clients/delete', { name }, () => c.say(n.w.msg, 'ovpn.deleted'));

function addClient() {
  const w = n.w;
  const body = { name: w.name.value.trim(), endpoint: w.endpoint.value.trim(), current_password: w.pw.value };
  w.pw.value = '';
  return call('/api/openvpn/clients', body, (out) => {
    w.profile = { name: /^[A-Za-z0-9_-]{1,64}\.ovpn$/.test(str(out.file_name)) ? str(out.file_name) : 'client.ovpn', text: str(out.profile) };
    c.bind(w.file, w.profile.name);
    c.show(w.issued, w.profile.text !== '');
    w.name.value = '';
  });
}

function download() {
  const p = n.w.profile;
  if (!p.text) return;
  const a = c.el('a');
  const url = URL.createObjectURL(new Blob([p.text], { type: 'application/x-openvpn-profile' }));
  a.href = url;
  a.download = p.name;
  a.click();
  URL.revokeObjectURL(url);
}

function hideIssued() {
  n.w.profile = { name: '', text: '' };
  c.bind(n.w.file, '');
  c.show(n.w.issued, false);
}

function saveSettings() {
  const s = n.w.set;
  const port = Number(s.port.value.trim());
  const dns = s.dns.value.split(',').map((x) => x.trim()).filter(Boolean);
  const body = { proto: s.proto.value, port: Number.isInteger(port) ? port : 0, subnet: s.subnet.value.trim(), subnet_ipv6: s.subnet6.value.trim(),
    dns, public_endpoint: s.endpoint.value.trim(), lan_access: s.lan.checked };
  return call('/api/openvpn/settings', body, () => c.say(s.msg, 'ovpn.saved'), s.msg);
}

export default {
  id: 'openvpn',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
