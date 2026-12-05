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

function load() {
  c.load('/api/wifi/guest/saved', (v) => fillSaved(v.saved), () => {});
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
