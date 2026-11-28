// The outages page: the outages of the line the box recorded, newest first, the open one on top.
// The box keeps a short list (64 rows); it is asked once and again when the outage topic changes.

let c = null;
let n = null;
let seen = null;

function build() {
  const head = c.el('tr');
  [c.t('outages.start'), c.t('outages.end'), c.t('outages.duration'), c.t('outages.cause'), c.t('outages.lost')].forEach((h, i) => {
    head.appendChild(c.el('th', i === 2 || i === 4 ? 'num' : '', h));
  });
  n = { body: c.el('tbody'), empty: c.el('p', 'muted', c.t('outages.none')), today: c.el('p', 'muted'), store: c.el('p', 'muted') };
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), n.body);
  c.show(n.empty, false);
  c.add(c.root, c.el('h1', '', c.t('page.outages.title')), n.today,
    c.add(c.el('section', 'card'), c.add(c.el('div', 'scroll'), tb), n.empty), n.store);
}

function makeRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 5; i++) tr.appendChild(c.el('td', i === 2 || i === 4 ? 'num' : ''));
  return tr;
}

function fillRow(tr, r) {
  const cells = tr.children;
  const open = !r.end_ts;
  let cause = c.code('cause', r.cause);
  if (r.end) cause += ', ' + c.code('end', r.end);
  if (r.clock) cause += ', ' + c.code('clock', r.clock);
  c.bind(cells[0], c.fmt.time(r.start_ts));
  c.bind(cells[1], open ? c.t('outages.open') : c.fmt.time(r.end_ts));
  c.state(cells[1], open ? 'down' : '');
  c.bind(cells[2], open ? '' : c.fmt.duration(r.duration_ms));
  c.bind(cells[3], cause);
  c.bind(cells[4], c.fmt.int(r.lost));
}

async function load() {
  const mine = c;
  try {
    const page = await c.api('/api/outages');
    if (c !== mine || !n) return;
    const list = Array.isArray(page.rows) ? page.rows : [];
    c.rows(n.body, list, (r) => (r.end_ts ? r.id : 'open'), makeRow, fillRow);
    c.show(n.empty, list.length === 0);
    c.bind(n.store, typeof page.store === 'string' ? c.t('outages.store', { store: c.code('store', page.store) }) : '');
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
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
    if (topic !== 'outage' || !n || !v) return;
    c.bind(n.today, typeof v.today === 'number' ? c.t('outages.today', { n: v.today }) : '');
    const mark = JSON.stringify([v.current || null, v.last || null]);
    if (seen !== null && mark !== seen) load();
    seen = mark;
  },
  unmount() {
    c = null;
    n = null;
  },
};
