// The outages page of the general build (U-01-1): the outage events of F-04c 3.4.5 read with
// F-04e events.list (outage_start with its cause, outage_end with its duration, joined by the
// outage number), newest first, plus status.get's count and total. The list is read once and again
// when status.get's outages_count changes.

let c = null;
let n = null;
let seen = null;

const LIMIT = 100;
const obj = (v) => (v && typeof v === 'object' ? v : {});

function build() {
  const head = c.el('tr');
  [c.t('outages.start'), c.t('outages.end'), c.t('outages.duration'), c.t('outages.cause')].forEach((h, i) => {
    head.appendChild(c.el('th', i === 2 ? 'num' : '', h));
  });
  n = { body: c.el('tbody'), empty: c.el('p', 'muted', c.t('outages.none')), sum: c.el('p', 'muted') };
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), n.body);
  c.show(n.empty, false);
  c.add(c.root, c.el('h1', '', c.t('page.outages.title')), n.sum, c.add(c.el('section', 'card'), c.add(c.el('div', 'scroll'), tb), n.empty));
}

function makeRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 4; i++) tr.appendChild(c.el('td', i === 2 ? 'num' : ''));
  return tr;
}

function fillRow(tr, r) {
  const cells = tr.children;
  const open = r.end === null;
  c.bind(cells[0], c.fmt.time(r.start_ts));
  c.bind(cells[1], open ? c.t('outages.open') : c.fmt.time(r.end.ts));
  c.state(cells[1], open ? 'down' : '');
  c.bind(cells[2], open ? '' : c.fmt.duration(obj(r.end.params).duration_ms));
  c.bind(cells[3], typeof r.cause === 'string' ? c.code('cause', r.cause) : '');
}

// join: one row per outage number of the start events, with its end event when there is one.
function join(starts, ends) {
  const endOf = new Map();
  for (const e of ends) if (Number.isInteger(obj(e.params).outage)) endOf.set(e.params.outage, e);
  return starts.filter((s) => Number.isInteger(obj(s.params).outage)).map((s) => ({
    id: s.params.outage, start_ts: s.ts, cause: s.params.cause, end: endOf.get(s.params.outage) || null,
  }));
}

async function load() {
  const mine = c;
  const list = (body) => (Array.isArray(body.events) ? body.events.filter((e) => e && typeof e === 'object') : []);
  try {
    const [s, e] = await Promise.all([c.api('/api/events?kind=outage_start&limit=' + LIMIT), c.api('/api/events?kind=outage_end&limit=' + LIMIT)]);
    if (c !== mine || !n) return;
    const rows = join(list(s), list(e));
    c.rows(n.body, rows, (r) => r.id, makeRow, fillRow);
    c.show(n.empty, rows.length === 0);
  } catch (err) {
    if (c === mine) c.notice(err.key || 'error.unreachable');
  }
}

export default {
  id: 'outages',
  mount(ctx) {
    c = ctx;
    seen = null;
    build();
    load();
  },
  update(topic, v) {
    if (topic !== 'status' || !n || !v) return;
    const count = typeof v.outages_count === 'number' ? v.outages_count : null;
    const total = typeof v.total_outage_sec === 'number' ? c.fmt.duration(v.total_outage_sec * 1000) : null;
    c.bind(n.sum, count === null ? '' : c.t('outages.summary', { n: count, time: total || c.t('common.not_known') }));
    if (seen !== null && count !== seen) load();
    seen = count;
  },
  unmount() {
    c = null;
    n = null;
  },
};
