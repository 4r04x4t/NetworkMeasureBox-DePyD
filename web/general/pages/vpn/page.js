// The VPN page of the general build (brief N-13), at /vpn. GET /api/wg gives the server, its
// peers (null where a value is not known) and nmb-netd's word on forwarding; POST /api/wg/state
// {state} starts or stops it; POST /api/wg/peers {name, endpoint, current_password} answers the
// device's profile and QR code once: the page shows them until "Done" and keeps them nowhere;
// POST /api/wg/peers/delete {name} revokes a device; POST /api/wg/settings {port, subnet,
// subnet_ipv6, dns, public_endpoint} changes the server (new ranges only without devices).
// Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const list = (v) => (Array.isArray(v) ? v : []);

function table(heads) {
  const head = c.el('tr');
  for (const h of heads) head.appendChild(c.el('th', '', h));
  const body = c.el('tbody');
  return { body, el: c.add(c.el('div', 'scroll'), c.add(c.el('table'), c.add(c.el('thead'), head), body)) };
}

function card(title, ...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', title), ...parts));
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
    on: c.el('button', '', c.t('vpn.switch_on')), off: c.el('button', '', c.t('vpn.switch_off')),
    peers: table([c.t('vpn.peer_name'), c.t('vpn.peer_address'), c.t('vpn.peer_online'), c.t('vpn.peer_handshake'),
      c.t('vpn.peer_traffic'), c.t('vpn.peer_action')]),
    name: input('name', 32), endpoint: input('endpoint', 260), pw: input('current_password', 128, 'password'),
    add: c.el('button', '', c.t('vpn.add')), hide: c.el('button', '', c.t('vpn.hide')),
    issued: c.el('div'), qr: c.el('img', 'qr'), profile: c.el('pre'), applied: c.el('p', 'muted'), fwd: c.el('p'), fwd6: c.el('p', 'muted') };
  n.wg = w;
  w.msg.setAttribute('role', 'alert');
  w.qr.alt = c.t('vpn.qr_alt');
  for (const b of [w.on, w.off, w.add, w.hide]) b.type = 'button';
  w.on.addEventListener('click', () => switchWG('on'));
  w.off.addEventListener('click', () => switchWG('off'));
  w.add.addEventListener('click', () => addPeer());
  w.hide.addEventListener('click', () => hideIssued());
  c.add(w.issued, c.el('p', 'notice', c.t('vpn.once')), w.qr, w.profile, w.applied, w.hide);
  c.show(w.issued, false);
  const form = c.add(c.el('div', 'login'), c.el('h3', '', c.t('vpn.add_title')),
    c.add(c.el('label', '', c.t('vpn.name')), w.name), c.add(c.el('label', '', c.t('vpn.endpoint')), w.endpoint),
    c.add(c.el('label', '', c.t('vpn.password')), w.pw), w.add);
  c.add(c.root, c.el('h1', '', c.t('page.vpn.title')));
  card(c.t('vpn.title'), w.state, w.facts, w.count, w.note, w.fwd, w.fwd6, c.add(c.el('p'), w.on, w.off), w.peers.el, form, w.issued, w.msg);
  buildSettings(w);
}

// buildSettings: port, ranges, DNS and the public address (POST /api/wg/settings).
function buildSettings(w) {
  w.set = { port: input('port', 5), subnet: input('subnet', 18), subnet6: input('subnet_ipv6', 43), dns: input('dns', 170),
    endpoint: input('public_endpoint', 260), save: c.el('button', '', c.t('vpn.save')), msg: c.el('p', 'notice') };
  const s = w.set;
  s.port.inputMode = 'numeric';
  s.save.type = 'button';
  s.msg.setAttribute('role', 'alert');
  s.save.addEventListener('click', () => saveSettings());
  const row = (text, el) => c.add(c.el('label', '', text), el);
  card(c.t('vpn.settings_title'), c.add(c.el('div', 'login'), row(c.t('vpn.port'), s.port), row(c.t('vpn.subnet'), s.subnet),
    row(c.t('vpn.subnet6'), s.subnet6), row(c.t('vpn.dns'), s.dns), row(c.t('vpn.public_endpoint'), s.endpoint), s.save),
  c.el('p', 'muted', c.t('vpn.settings_note')), s.msg);
}

function wgState(v) {
  if (v.supported !== true) return c.t('vpn.unsupported');
  if (str(v.state) === 'running') return c.t('vpn.state', { state: c.t('vpn.running') });
  if (str(v.state) === 'failed') return c.t('vpn.state', { state: c.t('vpn.failed', { code: str(v.code) }) });
  return c.t('vpn.state', { state: c.t('vpn.off') });
}

function wgNote(v) {
  if (str(v.register) === 'invalid') return c.t('vpn.register_invalid');
  if (str(v.mismatch) === 'running_while_off') return c.t('vpn.running_while_off');
  return '';
}

function online(p) {
  if (p.online === true) return c.t('vpn.yes');
  if (p.online === false) return c.t('vpn.no');
  if (str(p.state) === 'removing') return c.t('vpn.removing');
  return c.t('vpn.unknown');
}

function handshake(p) {
  const age = num(p.handshake_age_s);
  if (age !== null) return c.t('vpn.ago', { s: age });
  return num(p.rx_bytes) === 0 ? c.t('vpn.never') : c.t('vpn.unknown');
}

function traffic(p) {
  const rx = num(p.rx_bytes);
  const tx = num(p.tx_bytes);
  return rx === null || tx === null ? c.t('vpn.unknown') : c.t('vpn.traffic', { rx, tx });
}

// forwarding: netd's word on the rules that let the clients out (brief N-13 4.9).
function forwarding(v) {
  const f = obj(v.forwarding);
  const st = str(f.state);
  if (str(v.state) !== 'running' && !str(v.mismatch)) return ['', ''];
  if (st === 'unreachable' || st === 'refused') return [c.t('vpn.fwd_unreachable'), ''];
  if (st !== 'active') return [c.t('vpn.fwd_wait', { state: st || 'off' }), ''];
  if (f.forwarding !== true) return [c.t('vpn.fwd_off'), ''];
  const six = f.forwarding6 === true ? c.t('vpn.fwd_v6') : (str(f.reason6) === 'accept_ra' ? c.t('vpn.fwd_no_v6') : '');
  return [c.t('vpn.fwd_on'), six];
}

function fillSettings(v) {
  const s = n.wg.set;
  if (s.filled) return;
  s.filled = true;
  s.port.value = String(num(v.port) ?? '');
  s.subnet.value = str(v.subnet);
  s.subnet6.value = str(v.subnet_ipv6);
  s.dns.value = list(v.dns).map(str).join(', ');
  s.endpoint.value = str(v.public_endpoint);
}

function fillWG(v) {
  const w = n.wg;
  const running = str(v.state) === 'running';
  c.bind(w.state, wgState(v));
  c.bind(w.facts, c.t('vpn.facts', { port: num(v.port) ?? '', subnet: str(v.subnet), ula: str(v.subnet_ipv6) }));
  const total = num(v.peers_total) ?? 0;
  const on = num(v.peers_online);
  c.bind(w.count, on === null ? c.t('vpn.count_unknown', { total }) : c.t('vpn.count', { total, online: on }));
  c.bind(w.note, wgNote(v));
  const [fwd, fwd6] = forwarding(v);
  c.bind(w.fwd, fwd);
  c.bind(w.fwd6, fwd6);
  fillSettings(v);
  c.show(w.on, v.supported === true && !running);
  c.show(w.off, running);
  if (!w.endpoint.value) w.endpoint.value = str(v.endpoint_suggestion);
  for (const tr of [...w.peers.body.children]) w.peers.body.removeChild(tr);
  for (const it of list(v.peers)) {
    const p = obj(it);
    const tr = c.el('tr');
    const addr = [str(p.ipv4), str(p.ipv6)].filter(Boolean).join(', ');
    for (const text of [str(p.name), addr, online(p), handshake(p), traffic(p)]) tr.appendChild(c.el('td', '', text));
    const del = c.el('button', '', c.t('vpn.delete'));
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
      c.bind(n.wg.state, c.t('vpn.unreachable'));
      for (const el of [n.wg.facts, n.wg.count, n.wg.note]) c.bind(el, '');
      c.show(n.wg.on, false);
      c.show(n.wg.off, false);
    }
  }
}

function wgError(e) {
  switch (e.code) {
    case 'unavailable': return 'vpn.unreachable';
    case 'exists': return 'vpn.exists';
    case 'full': return 'vpn.full';
    case 'conflict': return e.reason === 'peers_exist' ? 'vpn.peers_exist' : 'vpn.conflict';
    case 'not_configured': return 'vpn.no_endpoint';
    case 'apply_failed': return 'vpn.apply_failed';
    case 'invalid': return e.field === 'port' ? 'vpn.port_reserved' : 'vpn.invalid';
    default: return e.key || 'error.unreachable';
  }
}

async function wgCall(path, body, after, msg) {
  const mine = c;
  const out = msg || n.wg.msg;
  c.say(out, '');
  try {
    const res = await c.post(path, body);
    if (c === mine && n) after(obj(res));
  } catch (e) {
    if (c === mine && n) c.say(out, wgError(e));
  }
  if (c === mine && n) await loadWG();
}

const switchWG = (state) => wgCall('/api/wg/state', { state }, () => c.say(n.wg.msg, 'vpn.done'));
const deletePeer = (name) => wgCall('/api/wg/peers/delete', { name }, () => c.say(n.wg.msg, 'vpn.deleted'));

function addPeer() {
  const w = n.wg;
  const body = { name: w.name.value.trim(), endpoint: w.endpoint.value.trim(), current_password: w.pw.value };
  w.pw.value = '';
  return wgCall('/api/wg/peers', body, (out) => {
    w.qr.src = str(out.qr_png).startsWith('data:image/png;base64,') ? str(out.qr_png) : '';
    c.bind(w.profile, str(out.profile));
    c.bind(w.applied, out.applied === true ? '' : c.t('vpn.not_applied'));
    c.show(w.issued, true);
    w.name.value = '';
  });
}

function saveSettings() {
  const s = n.wg.set;
  const port = Number(s.port.value.trim());
  const dns = s.dns.value.split(',').map((x) => x.trim()).filter(Boolean);
  const body = { port: Number.isInteger(port) ? port : 0, subnet: s.subnet.value.trim(), subnet_ipv6: s.subnet6.value.trim(), dns,
    public_endpoint: s.endpoint.value.trim() };
  return wgCall('/api/wg/settings', body, () => c.say(s.msg, 'vpn.saved'), s.msg);
}

function hideIssued() {
  const w = n.wg;
  w.qr.removeAttribute('src');
  c.bind(w.profile, '');
  c.show(w.issued, false);
}

export default {
  id: 'vpn',
  mount(ctx) {
    c = ctx;
    n = {};
    buildWG();
    loadWG();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
