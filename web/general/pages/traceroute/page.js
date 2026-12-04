// Traceroute (package G3a), at /network/traceroute, owner only. POST /api/traceroute/run starts
// one trace (target, method udp|icmp, max_hops 1..64, ip_version) as a job; /stop ends it;
// GET /api/traceroute/status gives the newest run with its hops, read again on each status
// update while it runs. A hop that did not answer has no address and no time: shown as "no
// answer", never as a value. States and end codes are data; the page translates them.

let c = null;
let n = null;

const STATE = { running: 'trace.st_running', stopping: 'trace.st_stopping', done: 'trace.st_done',
  failed: 'trace.st_failed', cancelled: 'trace.st_cancelled' };
const END = { reached: 'trace.end_reached', max_hops: 'trace.end_max_hops', unreachable: 'trace.end_unreachable',
  time_limit: 'trace.end_time_limit', stopped: 'trace.end_stopped', resolve: 'trace.end_resolve',
  no_address_of_family: 'trace.end_no_family', socket: 'trace.end_socket' };
const TYPE = { target: 'trace.type_target', lan: 'trace.type_lan', cgnat: 'trace.type_cgnat',
  public: 'trace.type_public', timeout: 'trace.type_timeout' };
const REFUSED = { busy: 'trace.busy', not_running: 'trace.not_running', invalid: 'trace.bad_target' };

function select(pairs) {
  const s = c.el('select');
  for (const [v, text] of pairs) {
    const o = c.el('option', '', text);
    o.value = v;
    s.append(o);
  }
  return s;
}

function form() {
  const w = n.w;
  w.target.maxLength = 253;
  w.target.autocomplete = 'off';
  w.hops.type = 'number';
  w.hops.min = '1';
  w.hops.max = '64';
  w.hops.value = '30';
  return c.add(c.el('div', 'login'), c.add(c.el('label', '', c.t('trace.target')), w.target),
    c.add(c.el('label', '', c.t('trace.method')), w.method), c.add(c.el('label', '', c.t('trace.max_hops')), w.hops),
    c.add(c.el('label', '', c.t('trace.family')), w.family), c.button(c.t('trace.run'), run), c.button(c.t('trace.stop'), stop));
}

function build() {
  const w = { msg: c.el('p', 'notice'), state: c.el('p', 'muted'), body: c.el('tbody'), target: c.el('input'),
    hops: c.el('input'), method: select([['icmp', c.t('trace.m_icmp')], ['udp', c.t('trace.m_udp')]]),
    family: select([['auto', c.t('trace.f_auto')], ['ipv4', c.t('trace.f_v4')], ['ipv6', c.t('trace.f_v6')]]) };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  const head = c.add(c.el('tr'), c.el('th', '', c.t('trace.col_hop')), c.el('th', '', c.t('trace.col_ip')),
    c.el('th', '', c.t('trace.col_type')), c.el('th', '', c.t('trace.col_rtt')), c.el('th', '', c.t('trace.col_lost')));
  c.add(c.root, c.el('h1', '', c.t('page.traceroute.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('trace.hint')), form(), w.msg, w.state,
    c.add(c.el('table'), c.add(c.el('thead'), head), w.body)));
}

function rtts(list) {
  const v = c.arr(list).map(c.num).filter((x) => x !== null);
  return v.length ? v.map((x) => x.toFixed(1)).join(' / ') + ' ms' : c.t('trace.no_answer');
}

function fillRows(hops) {
  const w = n.w;
  while (w.body.firstChild) w.body.removeChild(w.body.firstChild);
  for (const h of c.arr(hops).map(c.obj)) {
    const ip = c.str(h.ip);
    const lost = c.num(h.lost);
    const sent = c.num(h.sent);
    c.add(w.body, c.add(c.el('tr'), c.el('td', '', String(c.num(h.hop) ?? '')),
      c.el('td', '', ip || c.t('trace.no_answer')), c.said('td', TYPE[c.str(h.type)] || 'trace.type_timeout'),
      c.el('td', '', rtts(h.rtt_ms)), c.el('td', '', lost !== null && sent !== null ? lost + '/' + sent : '')));
  }
}

function fill(v) {
  const last = v.latest ? c.obj(v.latest) : null;
  n.running = v.running === true;
  if (!last) {
    while (n.w.state.firstChild) n.w.state.removeChild(n.w.state.firstChild);
    c.add(n.w.state, c.said('span', 'trace.none'));
    fillRows([]);
    return;
  }
  const w = n.w;
  while (w.state.firstChild) w.state.removeChild(w.state.firstChild);
  let dest = c.str(last.target);
  if (c.str(last.address) && c.str(last.address) !== dest) dest += ' (' + c.str(last.address) + ')';
  c.add(w.state, c.said('span', STATE[c.str(last.state)] || 'trace.st_running'), c.el('span', '', ' · ' + dest + ' · '),
    c.said('span', END[c.str(last.end)] || ''));
  fillRows(last.hops);
}

async function load() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/traceroute/status'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key || 'trace.unreachable');
  }
}

async function send(path, body) {
  const mine = c;
  try {
    await c.post('/api/traceroute' + path, body);
    if (c === mine && n) c.say(n.w.msg, '');
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, REFUSED[e.code] || e.key || 'trace.unreachable');
  }
  if (c === mine && n) load();
}

function run() {
  const w = n.w;
  send('/run', { target: w.target.value.trim(), method: w.method.value, max_hops: Number(w.hops.value) || 30,
    ip_version: w.family.value });
}

function stop() {
  send('/stop', {});
}

export default {
  id: 'traceroute',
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
