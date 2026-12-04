// Flood protection of the general build (package SEC-FLOOD), at /network/protection. GET
// /api/flood gives nmb-netd's flood settings in use and its state: on (router mode's WAN
// protections or standalone mode's filter), off, failed; the drops per protection rule, the drops
// per minute and whether it sees a possible flood. "Apply" sends POST /api/flood/save with the
// whole set; nmb-netd checks, keeps and applies it at once. The DNS blocker's query rate per
// client comes from GET /api/adblock (status.client_qps) and is set with POST
// /api/adblock/client_qps {qps}. Counters only: no address and no packet is ever shown.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);

// The protection rules' counters, each with its literal label key.
const COUNTERS = [
  ['invalid', () => c.t('protect.count_invalid')], ['echo', () => c.t('protect.count_echo')],
  ['syn_source', () => c.t('protect.count_syn_source')], ['syn_total', () => c.t('protect.count_syn_total')],
  ['forward_conns', () => c.t('protect.count_forward_conns')], ['closed', () => c.t('protect.count_closed')],
  ['service_conns', () => c.t('protect.count_service_conns')], ['wireguard', () => c.t('protect.count_wireguard')],
];
// The bounds: key, label, min, max.
const BOUNDS = [
  ['syn_per_source', () => c.t('protect.label_syn_per_source'), 10, 100000],
  ['syn_total', () => c.t('protect.label_syn_total'), 100, 1000000],
  ['echo_per_second', () => c.t('protect.label_echo_per_second'), 1, 10000],
  ['forward_conns_per_source', () => c.t('protect.label_forward_conns_per_source'), 10, 100000],
];
const STATES = { on: () => c.t('protect.state_on'), off: () => c.t('protect.state_off'), failed: () => c.t('protect.state_failed') };

function card(...parts) {
  const s = c.add(c.el('section', 'card'), ...parts);
  c.add(c.root, s);
  return s;
}

function check(name, label) {
  const i = c.el('input');
  i.type = 'checkbox';
  i.name = name;
  return [i, c.add(c.el('label'), i, c.el('span', '', label))];
}

function build() {
  n = { f: {}, rows: {}, state: c.el('p'), alert: c.el('p', 'notice'), msg: c.el('p', 'notice'), qmsg: c.el('p', 'notice'),
    apply: c.el('button', '', c.t('protect.apply')), qapply: c.el('button', '', c.t('protect.apply')), qps: c.el('input') };
  n.msg.setAttribute('role', 'alert');
  n.qmsg.setAttribute('role', 'alert');
  const table = c.el('table');
  for (const [key, label] of COUNTERS) {
    n.rows[key] = c.el('td', '', '');
    c.add(table, c.add(c.el('tr'), c.el('th', '', label()), n.rows[key]));
  }
  c.show(n.alert, false);
  card(c.el('h2', '', c.t('protect.status')), n.state, n.alert, table);
  const form = c.el('div', 'login');
  let box;
  [n.f.flood_protect, box] = check('flood_protect', c.t('protect.label_flood_protect'));
  c.add(form, box, c.el('p', 'muted', c.t('protect.router_note')));
  [n.f.host_filter, box] = check('host_filter', c.t('protect.label_host_filter'));
  c.add(form, box, c.el('p', 'muted', c.t('protect.host_filter_note')));
  for (const [key, label, lo, hi] of BOUNDS) {
    const i = c.el('input');
    Object.assign(i, { type: 'number', name: key, min: String(lo), max: String(hi), step: '1' });
    n.f[key] = i;
    c.add(form, c.add(c.el('label', '', label()), i));
  }
  n.apply.type = 'button';
  n.apply.addEventListener('click', () => save());
  card(c.el('h2', '', c.t('protect.settings')), form, c.add(c.el('p'), n.apply), n.msg);
  Object.assign(n.qps, { type: 'number', name: 'qps', min: '10', max: '100000', step: '1' });
  n.qapply.type = 'button';
  n.qapply.addEventListener('click', () => saveQPS());
  card(c.el('h2', '', c.t('protect.dns')), c.el('p', 'muted', c.t('protect.dns_note')),
    c.add(c.el('label', '', c.t('protect.dns_qps')), n.qps), c.add(c.el('p'), n.qapply), n.qmsg);
}

function fill(v) {
  if (v.netd !== true) {
    c.bind(n.state, c.t('protect.unreachable'));
    return;
  }
  const st = obj(v.status);
  const set = obj(v.settings);
  const word = Object.hasOwn(STATES, str(st.state)) ? STATES[str(st.state)] : STATES.off;
  c.bind(n.state, word() + ' · ' + c.t('protect.per_minute', { n: String(num(st.per_minute) ?? 0) }));
  c.show(n.alert, st.possible_flood === true);
  if (st.possible_flood === true) c.bind(n.alert, c.t('protect.possible_flood'));
  const counts = obj(st.counters);
  for (const [k] of COUNTERS) c.bind(n.rows[k], String(num(counts[k]) ?? 0));
  if (document.activeElement && n.apply.parentNode.parentNode.contains(document.activeElement)) return;
  n.f.flood_protect.checked = set.flood_protect === true;
  n.f.host_filter.checked = set.host_filter === true;
  for (const [k] of BOUNDS) n.f[k].value = String(num(set[k]) ?? '');
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/flood'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.bind(n.state, c.t('protect.unreachable'));
  }
  try {
    const a = obj(obj(await c.api('/api/adblock')).status);
    if (c === mine && n && document.activeElement !== n.qps && num(a.client_qps) !== null) n.qps.value = String(a.client_qps);
  } catch (e) {
    // the blocker is not running: its field stays empty
  }
}

function refused(el, e) {
  if (e.code === 'invalid' || e.code === 'out_of_range' || e.code === 'missing_field') return c.say(el, 'protect.bad');
  if (e.code === 'rate_limited' && e.retry !== null) return c.say(el, 'shell.retry_after', { n: e.retry });
  return c.say(el, e.key || 'error.unreachable');
}

async function save() {
  const mine = c;
  const body = { flood_protect: n.f.flood_protect.checked === true, host_filter: n.f.host_filter.checked === true };
  for (const [k] of BOUNDS) body[k] = Number(n.f[k].value);
  c.say(n.msg, '');
  try {
    await c.post('/api/flood/save', body);
    if (c === mine && n) c.say(n.msg, 'protect.applied');
  } catch (e) {
    if (c === mine && n) refused(n.msg, e);
  }
  if (c === mine && n) await load();
}

async function saveQPS() {
  const mine = c;
  c.say(n.qmsg, '');
  try {
    await c.post('/api/adblock/client_qps', { qps: Number(n.qps.value) });
    if (c === mine && n) c.say(n.qmsg, 'protect.applied');
  } catch (e) {
    if (c === mine && n) refused(n.qmsg, e);
  }
}

export default {
  id: 'protect',
  mount(ctx) {
    c = ctx;
    c.add(c.root, c.el('h1', '', c.t('page.protect.title')));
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
