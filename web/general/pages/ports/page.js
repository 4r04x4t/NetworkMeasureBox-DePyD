// Port check (package G3b), at /network/ports, owner only. POST /api/portcheck/run starts one
// check of the fixed table (no host or port is sent: the box never connects anywhere else) as a
// job; /stop ends it; GET /api/portcheck/status gives the newest run, read again on each status
// update while it runs. Each port's rate is compared with port 443's; without a baseline the
// verdict is "unknown", never a made-up number. Verdicts are data; the page translates them.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const arr = (v) => (Array.isArray(v) ? v : []);
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);

const STATE = { running: 'ports.st_running', stopping: 'ports.st_stopping', done: 'ports.st_done',
  cancelled: 'ports.st_cancelled' };
const VERDICT = { ok: 'ports.v_ok', throttled: 'ports.v_throttled', blocked: 'ports.v_blocked',
  error: 'ports.v_error', unknown: 'ports.v_unknown' };
const REFUSED = { busy: 'ports.busy', not_running: 'ports.not_running' };

function button(text, fn) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

function said(tag, key) {
  const e = c.el(tag);
  c.say(e, key);
  return e;
}

function build() {
  const w = { msg: c.el('p', 'notice'), state: c.el('p', 'muted'), body: c.el('tbody') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  const head = c.add(c.el('tr'), c.el('th', '', c.t('ports.col_port')), c.el('th', '', c.t('ports.col_endpoint')),
    c.el('th', '', c.t('ports.col_rate')), c.el('th', '', c.t('ports.col_ratio')), c.el('th', '', c.t('ports.col_verdict')));
  c.add(c.root, c.el('h1', '', c.t('page.ports.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('ports.hint')),
    c.add(c.el('div', 'login'), button(c.t('ports.run'), () => send('/run')), button(c.t('ports.stop'), () => send('/stop'))),
    w.msg, w.state, c.add(c.el('table'), c.add(c.el('thead'), head), w.body)));
}

function rate(bps) {
  const v = num(bps);
  return v === null ? '–' : (v / 1e6).toFixed(2) + ' Mbit/s';
}

function fillRows(results) {
  const w = n.w;
  while (w.body.firstChild) w.body.removeChild(w.body.firstChild);
  for (const r of arr(results).map(obj)) {
    const ratio = num(r.ratio);
    c.add(w.body, c.add(c.el('tr'), c.el('td', '', String(num(r.port) ?? '')), c.el('td', '', str(r.endpoint)),
      c.el('td', '', rate(r.bps)), c.el('td', '', ratio === null ? '–' : Math.round(ratio * 100) + ' %'),
      said('td', VERDICT[str(r.verdict)] || 'ports.v_error')));
  }
}

function fill(v) {
  const last = v.latest ? obj(v.latest) : null;
  const w = n.w;
  n.running = v.running === true;
  while (w.state.firstChild) w.state.removeChild(w.state.firstChild);
  if (!last) {
    c.add(w.state, said('span', 'ports.none'));
    fillRows([]);
    return;
  }
  c.add(w.state, said('span', STATE[str(last.state)] || 'ports.st_running'));
  fillRows(last.results);
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/portcheck/status'));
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
