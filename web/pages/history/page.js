// The history page (package RTDONE): three charts of what the box keeps. The ping chart sums the
// probe's minute files over the targets (round trip and loss per bucket) for one day or one
// week; the box answers one day per request (/api/history), so a week is seven requests one
// after the other. The speed chart is the stored speed test rows per engine (pages of
// /api/speed/results), the outage chart the outage list. Charts are SVG drawn here, no library.

const NS = 'http://www.w3.org/2000/svg';
const W = 720;
const H = 160;
const PAD = 40;
const DAY = 86400;
const SPEED_PAGES = 4;

let c = null;
let n = null;
let span = 'day';

function svg(tag, attrs, text) {
  const e = document.createElementNS(NS, tag);
  for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, String(v));
  if (text !== undefined) e.textContent = String(text);
  return e;
}

// chart(series, from, to): one SVG with a time axis from..to (unix s) and series of {cls,
// points: [[t, v]], bars, dots, max, top}, each scaled to max (default: its own maximum); top
// gives the text of that maximum.
function chart(series, from, to) {
  const s = svg('svg', { viewBox: '0 0 ' + W + ' ' + H, class: 'chart', role: 'img' });
  const x = (t) => PAD + ((t - from) / (to - from)) * (W - 2 * PAD);
  s.appendChild(svg('line', { x1: PAD, y1: H - PAD / 2, x2: W - PAD, y2: H - PAD / 2, class: 'axis' }));
  for (const t of [from, (from + to) / 2, to]) {
    const d = new Date(t * 1000);
    const lab = span === 'day' ? String(d.getUTCHours()).padStart(2, '0') + ':00' : d.getUTCMonth() + 1 + '-' + d.getUTCDate();
    s.appendChild(svg('text', { x: x(t), y: H - 4, class: 'tick' }, lab));
  }
  for (const ser of series) {
    const max = ser.max || Math.max(1e-9, ...ser.points.map((p) => p[1]));
    const y = (v) => H - PAD / 2 - (v / max) * (H - PAD);
    if (ser.bars) {
      for (const [t, v] of ser.points) if (v > 0) s.appendChild(svg('rect', { x: x(t), y: y(v), width: Math.max(1, ser.bars(x, t)), height: H - PAD / 2 - y(v), class: ser.cls }));
    } else if (ser.points.length) {
      s.appendChild(svg('polyline', { points: ser.points.map(([t, v]) => x(t).toFixed(1) + ',' + y(v).toFixed(1)).join(' '), class: ser.cls }));
      for (const [t, v] of ser.points) if (ser.dots) s.appendChild(svg('circle', { cx: x(t), cy: y(v), r: 2.5, class: ser.cls }));
    }
    if (ser.top) s.appendChild(svg('text', { x: ser.right ? W - 2 : 2, y: 12, class: 'tick ' + ser.cls + (ser.right ? ' end' : '') }, ser.top(max)));
  }
  return s;
}

function build() {
  n = { ping: c.el('div'), speed: c.el('div'), outages: c.el('div'), day: c.el('button', '', c.t('history.day')), week: c.el('button', '', c.t('history.week')) };
  for (const [b, v] of [[n.day, 'day'], [n.week, 'week']]) {
    b.type = 'button';
    b.addEventListener('click', () => {
      span = v;
      load();
    });
  }
  c.add(c.root, c.el('h1', '', c.t('page.history.title')), c.add(c.el('p'), n.day, n.week),
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('history.ping')), c.el('p', 'muted', c.t('history.ping_hint')), n.ping),
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('history.speed')), n.speed),
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('history.outages')), n.outages));
}

function range() {
  const now = Math.floor(Date.now() / 1000);
  const to = now - (now % 3600) + 3600;
  return [to - (span === 'day' ? DAY : 7 * DAY), to];
}

function put(box, node, empty) {
  box.replaceChildren(node || c.el('p', 'muted', c.t(empty)));
}

async function loadPing(mine, from, to) {
  const step = span === 'day' ? 5 : 30;
  const pts = [];
  for (let t = from; t < to; t += DAY) {
    const page = await c.api('/api/history?from=' + t + '&hours=' + Math.min(24, (to - t) / 3600) + '&step=' + step);
    if (c !== mine) return;
    if (Array.isArray(page.points)) pts.push(...page.points);
  }
  if (!pts.length) return put(n.ping, null, 'history.none');
  const rtt = pts.filter((p) => p[3] >= 0).map((p) => [p[0], p[3] / 1000]);
  const loss = pts.map((p) => [p[0], p[1] > 0 ? (100 * p[2]) / p[1] : 0]);
  const bw = (x, t) => x(t + step * 60) - x(t);
  put(n.ping, chart([
    { cls: 'loss', points: loss, bars: bw, right: true, top: (m) => c.t('history.loss_max', { n: m.toFixed(1) }) },
    { cls: 'rtt', points: rtt, top: (m) => c.fmt.ms(m * 1000) },
  ], from, to));
}

async function loadSpeed(mine, from, to) {
  let rows = [];
  let before = '';
  for (let i = 0; i < SPEED_PAGES; i++) {
    const page = await c.api('/api/speed/results?limit=50' + before);
    if (c !== mine) return;
    const list = Array.isArray(page.rows) ? page.rows : [];
    rows = rows.concat(list);
    if (!page.more || !list.length || list[list.length - 1].ts / 1000 < from) break;
    before = '&before=' + list[list.length - 1].id;
  }
  rows = rows.filter((r) => r.status === 'ok' && r.ts / 1000 >= from).reverse();
  if (!rows.length) return put(n.speed, null, 'history.none');
  const max = Math.max(...rows.flatMap((r) => [r.down_bps || 0, r.up_bps || 0])) / 1e6;
  const series = [];
  const legend = c.el('p', 'muted');
  [...new Set(rows.map((r) => r.engine || '-'))].forEach((eng, i) => {
    for (const [key, dir] of [['down_bps', 'down'], ['up_bps', 'up']]) {
      const pts = rows.filter((r) => (r.engine || '-') === eng && typeof r[key] === 'number').map((r) => [r.ts / 1000, r[key] / 1e6]);
      if (pts.length) series.push({ cls: dir + ' e' + (i % 4), points: pts, dots: true, max });
    }
    legend.appendChild(c.el('span', 'legend e' + (i % 4), eng));
  });
  series[0].top = () => c.fmt.mbit(max * 1e6);
  legend.appendChild(c.el('span', 'legend', c.t('history.speed_key')));
  put(n.speed, c.add(c.el('div'), chart(series, from, to), legend));
}

async function loadOutages(mine, from, to) {
  const page = await c.api('/api/outages');
  if (c !== mine) return;
  const now = Date.now();
  const rows = (Array.isArray(page.rows) ? page.rows : []).filter((r) => (r.end_ts || now) / 1000 >= from);
  if (!rows.length) return put(n.outages, null, 'history.none');
  const ends = new Map(rows.map((r) => [Math.max(from, r.start_ts / 1000), (r.end_ts || now) / 1000]));
  const pts = [...ends.keys()].map((t) => [t, 1]);
  put(n.outages, chart([{ cls: 'down', points: pts, bars: (x, t) => x(Math.min(to, ends.get(t))) - x(t) }], from, to));
}

async function load() {
  const mine = c;
  c.state(n.day, span === 'day' ? 'ok' : '');
  c.state(n.week, span === 'week' ? 'ok' : '');
  const [from, to] = range();
  try {
    await loadPing(mine, from, to);
    if (c !== mine) return;
    await loadSpeed(mine, from, to);
    if (c !== mine) return;
    await loadOutages(mine, from, to);
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

export default {
  id: 'history',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
