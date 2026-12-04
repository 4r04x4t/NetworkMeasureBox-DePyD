// Port check (package G3b), at /network/ports, owner only. POST /api/portcheck/run starts one
// check of the fixed table (no host or port is sent: the box never connects anywhere else) as a
// job; /stop ends it; GET /api/portcheck/status gives the newest run, read again on each status
// update while it runs. Each port's rate is compared with port 443's; without a baseline the
// verdict is "unknown", never a made-up number. Verdicts are data; the page translates them.

let c = null;
let n = null;

const STATE = { running: 'ports.st_running', stopping: 'trace.st_stopping', done: 'ports.st_done',
  cancelled: 'trace.st_cancelled' };
const VERDICT = { ok: 'ports.v_ok', throttled: 'ports.v_throttled', blocked: 'ports.v_blocked',
  error: 'common.state_error', unknown: 'ports.v_unknown' };
const REFUSED = { busy: 'ports.busy', not_running: 'ports.not_running' };

function build() {
  const w = { msg: c.el('p', 'notice'), state: c.el('p', 'muted'), body: c.el('tbody') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  const head = c.add(c.el('tr'), c.el('th', '', c.t('iperfsrv.col_port')), c.el('th', '', c.t('common.ookla_list')),
    c.el('th', '', c.t('ports.col_rate')), c.el('th', '', c.t('ports.col_ratio')), c.el('th', '', c.t('common.speed_result')));
  c.add(c.root, c.el('h1', '', c.t('page.ports.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('ports.hint')),
    c.add(c.el('div', 'login'), c.button(c.t('ports.run'), () => send('/run')), c.button(c.t('common.scan_stop'), () => send('/stop'))),
    w.msg, w.state, c.add(c.el('table'), c.add(c.el('thead'), head), w.body)));
}

function rate(bps) {
  const v = c.num(bps);
  return v === null ? '–' : (v / 1e6).toFixed(2) + ' Mbit/s';
}

function fillRows(results) {
  const w = n.w;
  while (w.body.firstChild) w.body.removeChild(w.body.firstChild);
  for (const r of c.arr(results).map(c.obj)) {
    const ratio = c.num(r.ratio);
    c.add(w.body, c.add(c.el('tr'), c.el('td', '', String(c.num(r.port) ?? '')), c.el('td', '', c.str(r.endpoint)),
      c.el('td', '', rate(r.bps)), c.el('td', '', ratio === null ? '–' : Math.round(ratio * 100) + ' %'),
      c.said('td', VERDICT[c.str(r.verdict)] || 'common.state_error')));
  }
}

function fill(v) {
  const last = v.latest ? c.obj(v.latest) : null;
  const w = n.w;
  n.running = v.running === true;
  while (w.state.firstChild) w.state.removeChild(w.state.firstChild);
  if (!last) {
    c.add(w.state, c.said('span', 'ports.none'));
    fillRows([]);
    return;
  }
  c.add(w.state, c.said('span', STATE[c.str(last.state)] || 'ports.st_running'));
  fillRows(last.results);
}

async function load() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/portcheck/status'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'ports.unreachable');
  }
}

async function send(path) {
  const mine = c;
  try {
    await c.post('/api/portcheck' + path, {});
    if (c === mine && n) c.say(n.w.msg, '');
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, REFUSED[e.code] || e.key || 'ports.unreachable');
  }
  if (c === mine && n) load();
}

export default {
  id: 'ports',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {
    if (n && n.running) load();
  },
  unmount() {
    c = null;
    n = null;
  },
};
