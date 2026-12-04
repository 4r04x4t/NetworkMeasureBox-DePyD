// The outages page of the general build (U-01-1, U-01-2 on S-02c): the outage events of F-04c
// 3.4.5 read with events.list (GET /api/events: newest first, next_cursor for older events, the
// from/to filters as days), outage_start with its cause and outage_end with its duration joined by
// the outage number, plus status.get's count and total. An event timed on a clock that was not
// synced (params.clock "unsynced") is marked. The first page is read again when status.get's
// outages_count changes.

let c = null;
let n = null;
let seen = null;
let events = [];

const LIMIT = 100;
const KINDS = ['outage_start', 'outage_end'];
const DAY = /^\d{4}-\d{2}-\d{2}$/;
const obj = (v) => (v && typeof v === 'object' ? v : {});
const unsynced = (e) => Boolean(e) && obj(e.params).clock === 'unsynced';

function dayInput(name) {
  const i = c.el('input');
  i.type = 'date';
  i.name = name;
  i.addEventListener('change', () => load(true));
  return i;
}

function build() {
  const head = c.el('tr');
  [c.t('outages.start'), c.t('outages.end'), c.t('outages.duration'), c.t('outages.cause')].forEach((h, i) => {
    head.appendChild(c.el('th', i === 2 ? 'num' : '', h));
  });
  n = { body: c.el('tbody'), empty: c.el('p', 'muted', c.t('outages.none')), sum: c.el('p', 'muted'), from: dayInput('from'), to: dayInput('to'),
    more: c.el('button', '', c.t('outages.more')), cursor: '' };
  n.more.type = 'button';
  n.more.addEventListener('click', () => load(false));
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), n.body);
  c.show(n.empty, false);
  c.show(n.more, false);
  const filters = c.add(c.el('p'), c.add(c.el('label', '', c.t('outages.from')), n.from), c.add(c.el('label', '', c.t('outages.to')), n.to));
  c.add(c.root, c.el('h1', '', c.t('page.outages.title')), n.sum, filters,
    c.add(c.el('section', 'card'), c.add(c.el('div', 'scroll'), tb), n.empty, n.more), c.el('p', 'hint', c.t('outages.unsynced_hint')),
    report(), exportCard([[c.t('export.outages_csv'), '/api/report/csv/outages', true], [c.t('export.events_csv'), '/api/report/csv/events', true]]));
}

// report: the SLA dossier of a chosen period (R-03b), opened as its own page in the page's language.

function reportLang() {
  return (document.documentElement.lang || 'en').toLowerCase().replace('-', '_');
}

function report() {
  const pick = c.el('select');
  const option = (w, text) => {
    const o = c.el('option', '', text);
    o.value = w;
    pick.appendChild(o);
  };
  option('24h', c.t('outages.report.24h'));
  option('7d', c.t('outages.report.7d'));
  option('31d', c.t('outages.report.31d'));
  pick.value = '24h';
  const open = c.el('a', 'button', c.t('outages.report.open'));
  open.setAttribute('target', '_blank');
  open.setAttribute('rel', 'noreferrer'); // implies noopener
  const href = () => { open.setAttribute('href', '/api/report/dossier?window=' + encodeURIComponent(pick.value) + '&lang=' + encodeURIComponent(reportLang())); };
  pick.addEventListener('change', href);
  href();
  return c.add(c.el('section', 'card'), c.el('h2', '', c.t('outages.report.title')),
    c.add(c.el('p'), c.add(c.el('label', '', c.t('outages.report.window')), pick), open), c.el('p', 'hint', c.t('outages.report.hint')));
}

function makeRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 4; i++) tr.appendChild(c.el('td', i === 2 ? 'num' : ''));
  return tr;
}

// when: the time of an event, marked when its clock was not synced.
function when(e) {
  const time = c.fmt.time(e.ts) || c.t('common.not_known');
  return unsynced(e) ? c.t('outages.unsynced', { time }) : time;
}

function fillRow(tr, r) {
  const cells = tr.children;
  const open = r.end === null;
  c.bind(cells[0], r.start ? when(r.start) : c.t('common.not_known'));
  c.state(cells[0], unsynced(r.start) ? 'unsynced' : '');
  c.bind(cells[1], open ? c.t('outages.open') : when(r.end));
  c.state(cells[1], open ? 'down' : unsynced(r.end) ? 'unsynced' : '');
  c.bind(cells[2], open ? '' : c.fmt.duration(obj(r.end.params).duration_ms));
  c.bind(cells[3], r.start && typeof obj(r.start.params).cause === 'string' ? c.code('cause', obj(r.start.params).cause) : '');
}

// join: one row per outage number, newest first, its start and its end event when there are.
function join(list) {
  const rows = new Map();
  for (const e of list) {
    const id = obj(e.params).outage;
    if (!Number.isInteger(id) || !KINDS.includes(e.kind)) continue;
    const row = rows.get(id) || { id, start: null, end: null };
    if (e.kind === 'outage_start') row.start = e;
    else row.end = e;
    rows.set(id, row);
  }
  return Array.from(rows.values()).sort((a, b) => b.id - a.id);
}

// dayEnd: the last ms of a UTC day as epoch ms (a time_arg form of the box): the box reads a day
// as its 00:00 UTC, so "to" a day would leave out that day's own events.
function dayEnd(day) {
  const [y, m, d] = day.split('-').map(Number);
  return Date.UTC(y, m - 1, d + 1) - 1;
}

function query(first) {
  let q = '/api/events?limit=' + LIMIT;
  if (DAY.test(n.from.value)) q += '&from=' + n.from.value;
  if (DAY.test(n.to.value) && Number.isFinite(dayEnd(n.to.value))) q += '&to=' + dayEnd(n.to.value);
  return first ? q : q + '&cursor=' + encodeURIComponent(n.cursor);
}

// load(first): the first page again, or the next older page added to what is shown. A page with no
// event and a cursor is valid (the box scanned without a match): the button stays.
async function load(first) {
  const mine = c;
  n.more.disabled = true;
  try {
    const body = await c.api(query(first));
    if (c !== mine || !n) return;
    const got = Array.isArray(body.events) ? body.events.filter((e) => e && typeof e === 'object') : [];
    events = first ? got : events.concat(got);
    const rows = join(events);
    c.rows(n.body, rows, (r) => r.id, makeRow, fillRow);
    c.show(n.empty, rows.length === 0);
    n.cursor = typeof body.next_cursor === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(body.next_cursor) ? body.next_cursor : '';
    c.show(n.more, n.cursor !== '');
  } catch (err) {
    if (c !== mine) return;
    // a cursor the box no longer takes (400 pattern, for example after its store changed): from the top
    if (!first && err.code === 'pattern') return load(true);
    c.notice(err.key || 'error.unreachable');
  }
  if (n && c === mine) n.more.disabled = false;
}


// exportCard (package EXPORTS): the data files of a chosen period, owner only and signed by the
// box: CSV files (downloaded) and, on the speed page, the detailed speed test log (HTML, opened
// or downloaded). An entry is [text, path, true for a CSV | false to open | 'dl' to download].
function exportCard(files) {
  const pick = c.el('select');
  for (const [w, text] of [['24h', c.t('export.24h')], ['7d', c.t('export.7d')], ['31d', c.t('export.31d')]]) {
    const o = c.el('option', '', text);
    o.value = w;
    pick.appendChild(o);
  }
  pick.name = 'export_window';
  pick.value = '24h';
  const lang = (document.documentElement.lang || 'en').toLowerCase().replace('-', '_');
  const links = files.map(([text, path, csv]) => {
    const a = c.el('a', 'button', text);
    a.dataset.path = path;
    a.dataset.kind = csv === true ? 'csv' : csv || 'open';
    if (csv === true) a.setAttribute('download', '');
    else a.setAttribute('target', '_blank');
    a.setAttribute('rel', 'noreferrer');
    return a;
  });
  const href = () => links.forEach((a) => {
    const q = '?window=' + encodeURIComponent(pick.value) + (a.dataset.kind === 'csv' ? '' : '&lang=' + encodeURIComponent(lang)) +
      (a.dataset.kind === 'dl' ? '&download=1' : '');
    a.setAttribute('href', a.dataset.path + q);
  });
  pick.addEventListener('change', href);
  href();
  return c.add(c.el('section', 'card'), c.el('h2', '', c.t('export.title')), c.add(c.el('p'), c.add(c.el('label', '', c.t('export.window')), pick)),
    c.add(c.el('p', 'actions'), ...links), c.el('p', 'hint', c.t('export.hint')));
}

export default {
  id: 'outages',
  mount(ctx) {
    c = ctx;
    seen = null;
    events = [];
    build();
    load(true);
  },
  update(topic, v) {
    if (topic !== 'status' || !n || !v) return;
    const count = typeof v.outages_count === 'number' ? v.outages_count : null;
    const total = typeof v.total_outage_sec === 'number' ? c.fmt.duration(v.total_outage_sec * 1000) : null;
    const known = c.t('common.not_known');
    c.bind(n.sum, v.outages_count === undefined ? '' : c.t('outages.summary', { n: count === null ? known : count, time: total || known }));
    if (seen !== null && count !== seen) load(true);
    seen = count;
  },
  unmount() {
    c = null;
    n = null;
    events = [];
  },
};
