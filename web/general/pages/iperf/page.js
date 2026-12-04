// iPerf3 server (package G3c), at /speed/iperf, owner only. GET /api/iperf/server gives the
// state of nmb-iperf3 (off by default), its port, netd's firewall state and its counts; POST
// /api/iperf/server {state} switches it on or off. The server takes only devices of the box's own
// private networks; the page says so and shows the command for such a device. States and codes
// are data; the page translates them.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const str = (v) => (typeof v === 'string' ? v : '');

const FIREWALL = { open: 'iperfsrv.fw_open', closed: 'iperfsrv.fw_closed', not_enforced: 'iperfsrv.fw_not_enforced',
  unreachable: 'iperfsrv.fw_unreachable', refused: 'iperfsrv.fw_refused' };
const LAST = { done: 'iperfsrv.c_done', refused_params: 'iperfsrv.c_refused_params', streams_missing: 'iperfsrv.c_streams_missing',
  time_expired: 'iperfsrv.c_time_expired', control_closed: 'iperfsrv.c_control_closed', protocol_error: 'iperfsrv.c_protocol_error',
  cancelled: 'iperfsrv.c_cancelled' };
const REFUSED = { listen_failed: 'iperfsrv.listen_failed', store_failed: 'iperfsrv.store_failed' };

function button(text, fn) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

// row: a label (already translated) and a value: text, or a key said through c.say.
function row(label, value, key) {
  const v = c.el('td', '', value);
  if (key) c.say(v, key);
  c.add(n.w.body, c.add(c.el('tr'), c.el('th', '', label), v));
}

function build() {
  const w = { msg: c.el('p', 'notice'), body: c.el('tbody'), use: c.el('pre') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  c.add(c.root, c.el('h1', '', c.t('page.iperf.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('iperfsrv.hint')),
    c.add(c.el('div', 'login'), button(c.t('iperfsrv.on'), () => send('on')), button(c.t('iperfsrv.off'), () => send('off'))),
    w.msg, c.add(c.el('table'), w.body)));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('iperfsrv.use')), w.use));
}

function fill(v) {
  const w = n.w;
  while (w.body.firstChild) w.body.removeChild(w.body.firstChild);
  const on = v.state === 'on';
  const port = String(num(v.port) ?? 5201);
  row(c.t('iperfsrv.col_state'), '', on ? (v.listening === true ? 'iperfsrv.st_on' : 'iperfsrv.st_on_closed') : 'iperfsrv.st_off');
  row(c.t('iperfsrv.col_port'), port);
  row(c.t('iperfsrv.col_firewall'), '–', FIREWALL[str(v.firewall)]);
  row(c.t('iperfsrv.col_tests'), String(num(v.tests) ?? 0));
  row(c.t('iperfsrv.col_failed'), String(num(v.failed) ?? 0));
  row(c.t('iperfsrv.col_busy'), String(num(v.busy_refused) ?? 0));
  row(c.t('iperfsrv.col_peers'), String(num(v.peers_refused) ?? 0));
  const last = num(v.last_end_ts);
  if (last === null) row(c.t('iperfsrv.col_last'), '', 'iperfsrv.none');
  else row(c.t('iperfsrv.col_last') + ' (' + (c.fmt.time(last * 1000) || '') + ')', '', LAST[str(v.last_code)] || 'iperfsrv.c_protocol_error');
  if (v.running === true) row(c.t('iperfsrv.col_running'), '', 'iperfsrv.running');
  const cmd = 'iperf3 -c ' + c.t('iperfsrv.addr') + ' -p ' + port;
  w.use.textContent = cmd + '
' + cmd + ' -R';
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/iperf/server'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'iperfsrv.unreachable');
  }
}

async function send(state) {
  const mine = c;
  try {
    const v = obj(await c.post('/api/iperf/server', { state }));
    if (c === mine && n) {
      c.say(n.w.msg, '');
      fill(v);
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, REFUSED[str(e.reason)] || e.key || 'iperfsrv.unreachable');
  }
}

export default {
  id: 'iperf',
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
