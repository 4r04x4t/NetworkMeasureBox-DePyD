// Guest Wi-Fi receiver (package GAPS-6 item 1), at /network/guest-wifi, owner only. The box stays
// on its wired LAN and joins the owner's upstream guest Wi-Fi as a client on a second radio, to
// measure it: round trips on both links, the isolation check (can the guest Wi-Fi reach the
// LAN?), the device list of the guest subnet (Devices page) and a capture on its interface
// (Packet capture page). Never an access point. GET /api/wifi/guest; POST /api/wifi/guest/<verb>.
// States, verdicts and refusal codes are data; the page translates them.

let c = null;
let n = null;

const OFF = { disabled: 'guest.off_disabled', no_radio: 'guest.off_no_radio', radio_in_use: 'guest.off_in_use',
  plan_invalid: 'guest.off_plan' };
const STATE = { off: 'guest.st_off', refused: 'guest.st_refused', starting: 'guest.st_starting', idle: 'guest.st_idle',
  connecting: 'guest.st_connecting', connected: 'guest.st_connected', failed: 'guest.st_failed', plan_invalid: 'guest.off_plan' };
const VERDICT = { isolated: 'guest.v_isolated', reachable: 'guest.v_reachable', router_only: 'guest.v_router_only',
  shared: 'guest.v_shared', not_checked: 'guest.v_not_checked' };
const ERR = { not_running: 'guest.e_not_running', failed: 'guest.e_failed', bad_network: 'guest.e_bad_network',
  open_not_ticked: 'guest.e_open', not_saved: 'guest.e_not_saved', saved_full: 'guest.e_saved_full',
  save_failed: 'guest.e_failed', busy: 'guest.e_busy', not_connected: 'guest.e_not_connected', plan_invalid: 'guest.off_plan' };

const PSTATE = { open: 'guest.portal_open', portal: 'guest.portal_held', offline: 'guest.portal_offline' };
const PEV = { detected: 'guest.pe_detected', expired: 'guest.pe_expired', passed: 'guest.pe_passed',
  auto_login: 'guest.pe_auto', auto_refused: 'guest.pe_refused', manual_login: 'guest.pe_manual' };

function clear(e) {
  while (e.firstChild) e.removeChild(e.firstChild);
}

function row(dl, label, value) {
  c.add(dl, c.el('dt', '', label), c.el('dd', '', value));
}

function echoText(e) {
  const o = c.obj(e);
  const got = c.num(o.got);
  if (!got) return c.t('guest.no_reply');
  return c.num(o.avg_ms).toFixed(1) + ' ms (' + c.num(o.min_ms).toFixed(1) + '–' + c.num(o.max_ms).toFixed(1) + ') · ' +
    got + '/' + c.num(o.sent);
}

function build() {
  const w = { msg: c.el('p', 'notice'), state: c.el('dl'), probe: c.el('dl'), scan: c.el('tbody'), saved: c.el('ul'),
    ssid: c.el('input'), pass: c.el('input'), hidden: c.el('input'), open: c.el('input'), save: c.el('input') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.ssid.maxLength = 32;
  w.ssid.autocomplete = 'off';
  w.pass.type = 'password';
  w.pass.maxLength = 64;
  w.pass.autocomplete = 'new-password';
  for (const b of [w.hidden, w.open, w.save]) b.type = 'checkbox';
  w.save.checked = true;
  const join = c.add(c.el('div', 'login'), c.add(c.el('label', '', c.t('guest.ssid')), w.ssid),
    c.add(c.el('label', '', c.t('guest.pass')), w.pass), c.add(c.el('label', '', w.hidden, ' ' + c.t('guest.hidden'))),
    c.add(c.el('label', '', w.open, ' ' + c.t('guest.open'))), c.add(c.el('label', '', w.save, ' ' + c.t('guest.save'))),
    c.button(c.t('guest.join'), doJoin));
  const head = c.add(c.el('tr'), c.el('th', '', c.t('guest.col_ssid')), c.el('th', '', c.t('guest.col_signal')),
    c.el('th', '', c.t('guest.col_security')), c.el('th', ''));
  c.add(c.root, c.el('h1', '', c.t('page.guestwifi.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('guest.hint')), w.msg, w.state,
    c.add(c.el('p', 'actions'), c.button(c.t('guest.on'), () => send('/on')), c.button(c.t('guest.off'), () => send('/off')),
      c.button(c.t('guest.connect'), () => send('/connect')),
      c.button(c.t('guest.disconnect'), () => send('/disconnect')), c.button(c.t('guest.scan'), () => send('/scan')))));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('guest.probe_title')), c.el('p', 'muted', c.t('guest.probe_hint')),
    c.button(c.t('guest.probe'), () => send('/probe')), w.probe,
    c.add(c.el('p', 'hint'), c.t('guest.more') + ' ', link('/network/devices', c.t('guest.devices')), ' · ',
      link('/network/capture', c.t('guest.capture')))));
  w.portal = c.el('dl');
  w.relay = c.el('div');
  w.events = c.el('ul');
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('guest.portal_title')), w.portal, w.relay, w.events));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('guest.networks')),
    c.add(c.el('table'), c.add(c.el('thead'), head), w.scan), c.el('h3', '', c.t('guest.saved')), w.saved, join));
}

function link(href, text) {
  const a = c.el('a', '', text);
  a.href = href;
  return a;
}

function fillState(v) {
  const w = n.w;
  clear(w.state);
  const st = c.obj(v.station);
  const off = c.str(v.off);
  if (off) {
    c.add(w.state, c.said('dd', OFF[off] || 'guest.off_plan'));
    return;
  }
  row(w.state, c.t('guest.iface'), c.str(v.iface));
  c.add(w.state, c.el('dt', '', c.t('guest.state')), c.said('dd', STATE[c.str(st.state)] || 'guest.st_failed'));
  if (c.str(st.ssid)) row(w.state, c.t('guest.ssid'), c.str(st.ssid));
  const l = c.obj(v.lease);
  if (c.str(l.addr)) row(w.state, c.t('guest.addr'), c.str(l.addr) + (c.str(l.gateway) ? ' → ' + c.str(l.gateway) : ''));
  if (c.str(v.wired_link)) row(w.state, c.t('guest.wired'), c.str(v.wired_link));
}

function fillProbe(p) {
  const w = n.w;
  clear(w.probe);
  if (!p) return;
  const o = c.obj(p);
  const iso = c.obj(o.isolation);
  row(w.probe, c.t('guest.rtt_guest'), echoText(o.guest));
  row(w.probe, c.t('guest.rtt_lan'), echoText(o.lan));
  c.add(w.probe, c.el('dt', '', c.t('guest.isolation')), c.said('dd', VERDICT[c.str(iso.verdict)] || 'guest.v_not_checked'));
  const sub = [c.str(iso.guest_subnet), c.str(iso.lan_subnet)].filter(Boolean).join(' / ');
  if (sub) row(w.probe, c.t('guest.subnets'), sub);
  if (c.str(iso.answered)) row(w.probe, c.t('guest.answered'), c.str(iso.target) + ' (' + c.str(iso.answered) + ')');
}

function fillScan(list) {
  const w = n.w;
  clear(w.scan);
  for (const b of c.arr(list).map(c.obj).slice(0, 30)) {
    const ssid = c.str(b.ssid);
    const pick = c.el('button', '', c.t('guest.pick'));
    pick.type = 'button';
    pick.disabled = !ssid;
    pick.onclick = () => { n.w.ssid.value = ssid; n.w.open.checked = c.str(b.security) === 'open'; n.w.pass.focus(); };
    c.add(w.scan, c.add(c.el('tr'), c.el('td', '', ssid || c.t('guest.hidden_net')),
      c.el('td', '', String(c.num(b.signal_dbm) ?? '') + ' dBm'), c.el('td', '', c.str(b.security)), c.add(c.el('td'), pick)));
  }
}

function fillSaved(list) {
  const w = n.w;
  clear(w.saved);
  for (const s of c.arr(list).map(c.obj)) {
    const ssid = c.str(s.ssid);
    c.add(w.saved, c.add(c.el('li', '', ssid + ' '), c.button(c.t('guest.use'), () => send('/saved/activate', { ssid })),
      c.button(c.t('guest.forget'), () => send('/saved/delete', { ssid }))));
  }
}

function fill(v) {
  fillState(v);
  fillProbe(v.probe);
  fillScan(v.scan);
}

// The captive portal of the guest link (GAPS-6 item 6): its state always; the relay (the portal's
// page in a frame without scripts, and the box's own form for the user's values) only when the
// box offers it. The box never accepts or pays on the user's behalf.
function fillPortal(v) {
  const w = n.w;
  clear(w.portal);
  clear(w.relay);
  clear(w.events);
  const ck = c.obj(v.check);
  c.add(w.portal, c.el('dt', '', c.t('guest.state')), c.said('dd', PSTATE[c.str(ck.state)] || 'guest.portal_unknown'));
  if (c.str(ck.state) !== 'portal') return;
  if (c.str(ck.portal_url)) row(w.portal, c.t('guest.portal_url'), c.str(ck.portal_url));
  if (c.str(v.mac)) row(w.portal, c.t('guest.portal_mac'), c.str(v.mac));
  if (!v.offered) {
    c.add(w.relay, c.said('p', 'guest.portal_not_offered'));
    return;
  }
  c.add(w.relay, c.said('p', 'guest.portal_warn'), c.button(c.t('guest.portal_show'), showPage));
  if (v.saved_login) {
    const auto = v.auto ? c.button(c.t('guest.portal_auto_off'), () => portal('/auto', { on: false }))
      : c.button(c.t('guest.portal_auto_on'), () => portal('/auto', { on: true }));
    c.add(w.relay, c.add(c.el('p', 'actions'), auto, c.button(c.t('guest.portal_forget'), () => portal('/forget'))));
  }
  for (const e of c.arr(v.events).map(c.obj).slice(-5)) {
    c.add(w.events, c.add(c.el('li'), c.el('time', '', stamp(e.ts)), c.said('span', PEV[c.str(e.what)] || 'guest.pe_detected'),
      c.el('code', '', c.str(e.reason))));
  }
}

function stamp(ts) {
  return new Date(c.num(ts)).toLocaleString();
}

async function showPage() {
  const mine = c;
  let v;
  try {
    v = c.obj(await c.post('/api/wifi/guest/portal/page', {}));
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'guest.unreachable');
    return;
  }
  if (c !== mine || !n) return;
  const w = n.w;
  clear(w.relay);
  if (c.str(v.error)) {
    c.add(w.relay, c.said('p', 'guest.portal_failed'));
    return;
  }
  const pg = c.obj(v.page);
  const f = c.el('iframe', 'portal-frame');
  f.setAttribute('sandbox', '');
  f.setAttribute('referrerpolicy', 'no-referrer');
  f.src = '/api/wifi/guest/portal/frame';
  c.add(w.relay, c.said('p', 'guest.portal_warn'), f);
  if (pg.payment) c.add(w.relay, c.said('p', 'guest.portal_payment'));
  if (pg.human) c.add(w.relay, c.said('p', 'guest.portal_human'));
  c.arr(pg.forms).map(c.obj).forEach((fm, i) => { if (c.str(fm.action)) c.add(w.relay, form(fm, i, !pg.payment && !pg.human)); });
}

function form(fm, i, canSave) {
  const box = c.el('div', 'login');
  const inputs = [];
  let go = '';
  for (const x of c.arr(fm.fields).map(c.obj)) {
    const type = c.str(x.type);
    if (type === 'submit' && !go) go = c.str(x.name);
    if (type === 'hidden' || type === 'submit' || type === 'radio') continue;
    const e = c.el('input');
    e.type = ['password', 'checkbox', 'email', 'tel', 'number'].includes(type) ? type : 'text';
    e.maxLength = 256;
    e.autocomplete = 'off';
    inputs.push([c.str(x.name), e]);
    const lab = c.str(x.label) || c.str(x.name);
    c.add(box, e.type === 'checkbox' ? c.add(c.el('label', '', e, ' ' + lab)) : c.add(c.el('label', '', lab), e));
  }
  const save = c.el('input');
  save.type = 'checkbox';
  if (canSave) c.add(box, c.add(c.el('label', '', save, ' ' + c.t('guest.portal_save'))));
  c.add(box, c.button(c.t('guest.portal_send'), () => {
    const values = {};
    for (const [name, e] of inputs) {
      if (e.type === 'checkbox') { if (e.checked) values[name] = 'on'; } else values[name] = e.value;
      e.value = '';
    }
    if (go) values[go] = '';
    portal('/submit', { form: i, values: JSON.stringify(values), save: canSave && save.checked });
  }));
  return box;
}

async function portal(path, body) {
  const mine = c;
  try {
    const v = c.obj(await c.post('/api/wifi/guest/portal' + path, body || {}));
    if (c === mine && n) c.say(n.w.msg, c.str(v.error) ? 'guest.portal_failed' : '');
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'guest.unreachable');
  }
  if (c === mine && n) load();
}

function load() {
  c.load('/api/wifi/guest/saved', (v) => fillSaved(v.saved), () => {});
  c.load('/api/wifi/guest/portal', fillPortal, () => {});
  return c.load('/api/wifi/guest', fill, (e) => c.say(n.w.msg, e.key || 'guest.unreachable'));
}

async function send(path, body) {
  const mine = c;
  if (c === mine && n) c.say(n.w.msg, path === '/probe' ? 'guest.probing' : '');
  try {
    const v = await c.post('/api/wifi/guest' + path, body || {});
    if (c !== mine || !n) return;
    const err = c.str(c.obj(v).error);
    c.say(n.w.msg, err ? ERR[err] || 'guest.e_failed' : '');
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'guest.unreachable');
  }
  if (c === mine && n) load();
}

function doJoin() {
  const w = n.w;
  const pass = w.pass.value;
  w.pass.value = '';
  send('/join', { ssid: w.ssid.value, passphrase: pass, hidden: w.hidden.checked, open: w.open.checked, save: w.save.checked });
}

export default {
  id: 'guestwifi',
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
