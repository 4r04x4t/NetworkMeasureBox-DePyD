// iPerf3 server (package G3c), at /speed/iperf, owner only. GET /api/iperf/server gives the
// state of nmb-iperf3 (off by default), its port, netd's firewall state and its counts; POST
// /api/iperf/server {state} switches it on or off. The server takes only devices of the box's own
// private networks; the page says so and shows the command for such a device. States and codes
// are data; the page translates them. The public servers (package MISCGAPS a): GET
// /api/iperf/servers gives the bundled list's size and the best-server switch, POST
// /api/iperf/probe {} probes the list, POST /api/iperf/best {on} switches the schedule's option.

let c = null;
let n = null;

const FIREWALL = { open: 'iperfsrv.fw_open', closed: 'iperfsrv.fw_closed', not_enforced: 'iperfsrv.fw_not_enforced',
  unreachable: 'iperfsrv.fw_unreachable', refused: 'iperfsrv.fw_refused' };
const LAST = { done: 'iperfsrv.c_done', refused_params: 'iperfsrv.c_refused_params', streams_missing: 'iperfsrv.c_streams_missing',
  time_expired: 'iperfsrv.c_time_expired', control_closed: 'iperfsrv.c_control_closed', protocol_error: 'iperfsrv.c_protocol_error',
  cancelled: 'iperfsrv.c_cancelled' };
const REFUSED = { listen_failed: 'iperfsrv.listen_failed', store_failed: 'iperfsrv.store_failed' };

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
    c.add(c.el('div', 'login'), c.button(c.t('iperfsrv.on'), () => send('on')), c.button(c.t('iperfsrv.off'), () => send('off'))),
    w.msg, c.add(c.el('table'), w.body)));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('iperfsrv.use')), w.use));
  buildPublic(w);
}

function buildPublic(w) {
  Object.assign(w, { best: c.el('input'), hint: c.el('p', 'muted'), pmsg: c.el('p', 'notice'), top: c.el('tbody') });
  w.best.type = 'checkbox';
  w.best.addEventListener('change', () => pub('/api/iperf/best', { on: w.best.checked }));
  w.pmsg.setAttribute('role', 'alert');
  c.rootCard(c.t('iperfsrv.pub_title'), w.hint, c.add(c.el('label'), w.best, c.t('iperfsrv.pub_best_on')),
    c.add(c.el('p'), c.button(c.t('iperfsrv.pub_probe'), () => pub('/api/iperf/probe', {}))), w.pmsg, c.add(c.el('table'), w.top));
  c.load('/api/iperf/servers', (v) => { w.hint.textContent = c.t('iperfsrv.pub_hint', { n: c.num(v.count) ?? 0 }); w.best.checked = v.best_on === true; },
    () => c.say(w.pmsg, 'iperfsrv.unreachable'));
}

// pub posts to the public area: a probe shows the best server and the five fastest.
async function pub(path, body) {
  const mine = c;
  try {
    const v = c.obj(await c.post(path, body));
    if (c !== mine || !n) return;
    const w = n.w;
    if (typeof v.best_on === 'boolean') { w.best.checked = v.best_on; c.say(w.pmsg, 'common.dd_saved'); return; }
    while (w.top.firstChild) w.top.removeChild(w.top.firstChild);
    const ok = (Array.isArray(v.results) ? v.results : []).filter((r) => c.num(r.rtt_ms) !== null).sort((a, b) => a.rtt_ms - b.rtt_ms);
    for (const r of ok.slice(0, 5)) c.add(w.top, c.add(c.el('tr'), c.el('td', '', c.str(r.host) + ':' + c.num(r.port)), c.el('td', '', [c.str(r.site), c.str(r.country)].join(' ')), c.el('td', '', c.num(r.rtt_ms) + ' ms')));
    if (ok.length) c.say(w.pmsg, 'iperfsrv.pub_best', { host: c.str(ok[0].host), ms: c.num(ok[0].rtt_ms) });
    else c.say(w.pmsg, 'iperfsrv.pub_none');
  } catch (e) {
    if (c === mine && n) c.say(n.w.pmsg, e.key || 'iperfsrv.unreachable');
  }
}

function fill(v) {
  const w = n.w;
  while (w.body.firstChild) w.body.removeChild(w.body.firstChild);
  const on = v.state === 'on';
  const port = String(c.num(v.port) ?? 5201);
  row(c.t('iperfsrv.col_state'), '', on ? (v.listening === true ? 'iperfsrv.st_on' : 'iperfsrv.st_on_closed') : 'iperfsrv.st_off');
  row(c.t('iperfsrv.col_port'), port);
  row(c.t('iperfsrv.col_firewall'), '–', FIREWALL[c.str(v.firewall)]);
  row(c.t('iperfsrv.col_tests'), String(c.num(v.tests) ?? 0));
  row(c.t('iperfsrv.col_failed'), String(c.num(v.failed) ?? 0));
  row(c.t('iperfsrv.col_busy'), String(c.num(v.busy_refused) ?? 0));
  row(c.t('iperfsrv.col_peers'), String(c.num(v.peers_refused) ?? 0));
  const last = c.num(v.last_end_ts);
  if (last === null) row(c.t('iperfsrv.col_last'), '', 'iperfsrv.none');
  else row(c.t('iperfsrv.col_last') + ' (' + (c.fmt.time(last * 1000) || '') + ')', '', LAST[c.str(v.last_code)] || 'iperfsrv.c_protocol_error');
  if (v.running === true) row(c.t('iperfsrv.col_running'), '', 'iperfsrv.running');
  const cmd = 'iperf3 -c ' + c.t('iperfsrv.addr') + ' -p ' + port;
  w.use.textContent = cmd + '\n' + cmd + ' -R';
}

function load() {
  return c.load('/api/iperf/server', fill, (e) => c.say(n.w.msg, e.key || 'iperfsrv.unreachable'));
}

async function send(state) {
  const mine = c;
  try {
    const v = c.obj(await c.post('/api/iperf/server', { state }));
    if (c === mine && n) {
      c.say(n.w.msg, '');
      fill(v);
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, REFUSED[c.str(e.reason)] || e.key || 'iperfsrv.unreachable');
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
