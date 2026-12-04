// LAN devices (package G2), at /network/devices, owner only. GET /api/network/devices gives the
// hosts the box sees on its LAN (address, full hardware address, vendor, lease name, link,
// state) and the last scan; POST …/scan starts a bounded scan of the LAN's own subnets, …/scan_stop
// ends it; the page reads again on each status update while a scan runs. Every value is shown as text; states are data.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const arr = (v) => (Array.isArray(v) ? v : []);
const str = (v) => (typeof v === 'string' ? v : '');

const LIST = { failed: 'devices.failed', no_lan: 'devices.no_lan' };
const SCAN = { idle: 'devices.scan_idle', running: 'devices.scan_running', done: 'devices.scan_done',
  stopped: 'devices.scan_stopped', no_subnet: 'devices.scan_no_subnet' };
const STATE = { reachable: 'devices.st_reachable', stale: 'devices.st_stale', delay: 'devices.st_probe',
  probe: 'devices.st_probe', permanent: 'devices.st_permanent' };

function button(key, fn) {
  const b = c.el('button');
  c.say(b, key);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

function build() {
  const w = { msg: c.el('p', 'notice'), scan: c.el('p', 'muted'), body: c.el('tbody'), count: c.el('p', 'muted') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  const head = c.add(c.el('tr'), c.el('th', '', c.t('devices.col_ip')), c.el('th', '', c.t('devices.col_name')),
    c.el('th', '', c.t('devices.col_vendor')), c.el('th', '', c.t('devices.col_mac')), c.el('th', '', c.t('devices.col_link')),
    c.el('th', '', c.t('devices.col_state')));
  const table = c.add(c.el('table'), c.add(c.el('thead'), head), w.body);
  const h = c.el('h2');
  c.say(h, 'devices.scan_title');
  c.add(c.root, c.el('h1', '', c.t('page.devices.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('devices.hint')), w.msg, w.count, table));
  c.add(c.root, c.add(c.el('section', 'card'), h, c.el('p', 'muted', c.t('devices.scan_hint')), w.scan,
    button('devices.scan', () => post('/scan')), button('devices.scan_stop', () => post('/scan_stop'))));
}

function cell(text) {
  return c.el('td', '', text);
}

function vendorText(v) {
  return v === '~random' ? c.t('devices.vendor_random') : v;
}

function fillRows(list) {
  const w = n.w;
  while (w.body.firstChild) w.body.removeChild(w.body.firstChild);
  for (const d of arr(list).map(obj)) {
    const st = c.el('td');
    c.say(st, STATE[str(d.state)] || 'devices.st_stale');
    c.add(w.body, c.add(c.el('tr'), cell(str(d.ip)), cell(str(d.name)), cell(vendorText(str(d.vendor))),
      c.add(c.el('td'), c.el('code', '', str(d.mac))), cell(str(d.link)), st));
  }
}

function fill(v) {
  const w = n.w;
  const scan = obj(v.scan);
  c.say(w.msg, LIST[str(v.state)] || '');
  c.bind(w.count, c.t('devices.count') + ' ' + String(arr(v.devices).length) + (v.truncated === true ? '+' : ''));
  c.say(w.scan, SCAN[str(scan.state)] || 'devices.scan_idle');
  fillRows(v.devices);
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/network/devices'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'devices.unreachable');
  }
}

async function post(path) {
  const mine = c;
  try {
    const v = obj(await c.post('/api/network/devices' + path, {}));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'devices.unreachable');
  }
}

export default {
  id: 'devices',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {
    if (n) load();
  },
  unmount() {
    c = null;
    n = null;
  },
};
