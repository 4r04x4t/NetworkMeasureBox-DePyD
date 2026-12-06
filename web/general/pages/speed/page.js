// The speed tests page of the general build (U-01-1, U-01-2 on the S-02b routes). The results are
// GET /api/speed/results (speed.results: newest first, next_cursor for older rows, ?status
// ok|error|all, skipped_count shown as one line, a failed row with its reason_code, the public,
// server and bound addresses: owner decision 2026-12-03). The stream topic speed is {job, latest,
// paused}: the page's or a person's job (queued, running, stopping, done, cancelled, failed with
// error {code, key}), the newest row (a new one reloads the first page) and the engines in a
// refusal pause, each shown as "paused until HH:MM UTC (server refused)". Start and stop are
// speed.run and speed.stop, sent by ctx.post with the CSRF token. The settings are a sub-page,
// /speed/settings. No timer.

let c = null;
let n = null;
let job = null;
let latestId = null;
let paused = [];
let measuring = false;
let queue = Promise.resolve();

const LIMIT = 20;
const ACTIVE = ['queued', 'running', 'stopping'];
const FILTERS = ['all', 'ok', 'error'];
const COLS = 12;
// setupCode: the text of a row's setup code (package SETUPCOL); "" for another member.
function setupCode(k, v) {
  if (!word(v)) return '';
  switch (k) {
    case 'box_mode': return c.code('boxmode', v);
    case 'uplink_kind': return c.code('uplink', v);
    case 'isp_path': return c.code('isppath', v);
    case 'setup_source': return c.code('setupsrc', v);
    default: return '';
  }
}
const NUMS = [3, 4, 5];
const word = (v) => (typeof v === 'string' && /^[a-z0-9_]{1,40}$/.test(v) ? v : '');
const obj = (v) => (v && typeof v === 'object' ? v : null);
// c.known(v, text): null is "not known" (as the dashboard); an absent member is empty.

function build() {
  const head = c.el('tr');
  [c.t('common.speed_time'), c.t('common.speed_result'), c.t('speed.reason'), c.t('common.speed_down'), c.t('common.speed_up'), c.t('speed.ping'), c.t('speed.server'),
    c.t('speed.engine'), c.t('speed.trigger'), c.t('speed.client_ip'), c.t('speed.bound_ip'), c.t('speed.setup')].forEach((h, i) => {
    head.appendChild(c.el('th', NUMS.includes(i) ? 'num' : '', h));
  });
  n = { body: c.el('tbody'), empty: c.el('p', 'muted', c.t('speed.none')), now: c.el('p', 'muted'), gate: c.el('p', 'muted'), paused: c.el('section', 'card'), skipped: c.el('p', 'muted'),
    start: c.el('button', '', c.t('speed.start')), stop: c.el('button', '', c.t('speed.stop')), settings: c.el('a', '', c.t('page.settings.title')),
    more: c.el('button', '', c.t('speed.more')), filter: c.el('select'), cursor: '', next: null,
    detail: c.el('section', 'card'), detailList: c.el('dl', 'kv') };
  c.add(n.detail, c.el('h2', '', c.t('speed.detail_title')), n.detailList);
  c.show(n.detail, false);
  n.body.addEventListener('click', (e) => {
    const tr = e.target && typeof e.target.closest === 'function' ? e.target.closest('tr') : null;
    if (tr && tr.row) detail(tr.row);
  });
  n.settings.setAttribute('href', '/speed/settings');
  for (const b of [n.start, n.stop, n.more]) b.type = 'button';
  n.start.addEventListener('click', start);
  n.stop.addEventListener('click', stop);
  n.more.addEventListener('click', () => load(false));
  const names = { all: c.t('speed.filter_all'), ok: c.t('speed.filter_ok'), error: c.t('speed.filter_error') };
  for (const f of FILTERS) {
    const o = c.el('option', '', names[f]);
    o.value = f;
    n.filter.appendChild(o);
  }
  n.filter.name = 'status';
  n.filter.value = 'all';
  n.filter.addEventListener('change', () => load(true));
  c.show(n.stop, false);
  c.show(n.more, false);
  c.show(n.skipped, false);
  c.show(n.paused, false);
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), n.body);
  c.add(c.root, c.el('h1', '', c.t('page.speed.title')), n.now, n.gate, n.paused, c.add(c.el('p'), n.start, n.stop), c.add(c.el('p'), n.settings),
    c.add(c.el('label', '', c.t('speed.filter')), n.filter), c.el('p', 'hint', c.t('speed.detail_hint')),
    c.add(c.el('section', 'card'), c.add(c.el('div', 'scroll'), tb), n.empty, n.skipped, n.more), n.detail, c.exportCard([[c.t('export.speed_csv'), '/api/report/csv/speed', true], [c.t('export.speed_detailed_csv'), '/api/report/csv/speed_detailed', true], [c.t('export.speedlog_open'), '/api/report/speedlog', false],
    [c.t('export.speedlog_download'), '/api/report/speedlog', 'dl']]));
}

function makeRow() {
  const tr = c.el('tr');
  for (let i = 0; i < COLS; i++) tr.appendChild(c.el('td', NUMS.includes(i) ? 'num' : ''));
  return tr;
}

const joined = (...v) => v.map(c.str).filter(Boolean).join(' · ');
// fallback: an Ookla row whose chosen server failed (OOKLA-FAILOVER): "fallback from #id (reason)".
function fallback(v) {
  const f = v && typeof v === 'object' ? v : {};
  if (!Number.isInteger(f.from) || f.from < 1) return '';
  return c.t('speed.fallback', { id: f.from, reason: word(f.reason) ? c.code('reason', f.reason) : '' });
}

// crossText: a result likely disturbed by other traffic on the link during the test (G7a).
function crossText(r) {
  if (r.cross_disturbed !== true || !Number.isInteger(r.cross_other_bps) || r.cross_other_bps < 0) return '';
  return c.t('speed.cross_disturbed', { rate: c.fmt.mbit(r.cross_other_bps) });
}

function fillRow(tr, r) {
  const cells = tr.children;
  const ok = r.status === 'ok';
  c.bind(cells[0], c.fmt.time(r.ts) || c.t('common.not_known'));
  c.bind(cells[1], word(r.status) ? c.code('speed', r.status) : '');
  c.state(cells[1], ok ? 'ok' : 'failed');
  c.bind(cells[2], joined(!ok && word(r.reason_code) ? c.code('reason', r.reason_code) : '', crossText(r)));
  c.bind(cells[3], c.known(r.down_bps, c.fmt.mbit(r.down_bps)));
  c.bind(cells[4], c.known(r.up_bps, c.fmt.mbit(r.up_bps)));
  c.bind(cells[5], c.known(r.ping_us, c.fmt.ms(r.ping_us)));
  c.bind(cells[6], joined(r.server_name, r.server_location, r.server_host, r.server_ip, fallback(r.server_fallback)));
  c.bind(cells[7], word(r.engine) ? c.code('engine', r.engine) : '');
  c.bind(cells[8], word(r.trigger) ? c.code('trigger', r.trigger) : '');
  c.bind(cells[9], joined(r.client_ip, r.client_ipv6));
  c.bind(cells[10], joined(r.bound_iface, r.bound_ip));
  c.bind(cells[11], setupText(r));
}

// setupText: "Router · Ethernet · behind another router", and the source when the mode changed.
function setupText(r) {
  const parts = ['box_mode', 'uplink_kind', 'isp_path'].map((k) => setupCode(k, r[k]));
  if (r.setup_source === 'changed' || r.setup_source === 'derived') parts.push(setupCode('setup_source', r.setup_source));
  return joined(...parts);
}

// detail: every member of one result row (the row the person clicked), as the box sent it; an
// object member is left out, a long text is cut.
function detail(r) {
  const keys = Object.keys(r).filter((k) => /^[a-z0-9_]{1,40}$/.test(k) && r[k] !== undefined && typeof r[k] !== 'object').sort().slice(0, 120);
  const items = [];
  for (const k of keys) {
    const v = r[k];
    const text = k === 'ts' || k.endsWith('_ts') ? c.fmt.time(v) || String(v) : k.endsWith('_bps') ? c.fmt.mbit(v) : k.endsWith('_us') ? c.fmt.ms(v) : setupCode(k, v) || String(v);
    items.push(c.el('dt', '', k), c.el('dd', '', String(text).slice(0, 300)));
  }
  n.detailList.replaceChildren();
  c.add(n.detailList, ...items);
  c.show(n.detail, true);
  if (n.detail.scrollIntoView) n.detail.scrollIntoView({ block: 'nearest' });
}

function rowKey(r) { return Number.isInteger(r.id) ? 'id' + r.id : 'ts' + String(r.ts) + '/' + c.str(r.engine); }

function showPage(body, first) {
  const got = Array.isArray(body.results) ? body.results.filter((r) => r && typeof r === 'object') : [];
  const have = first ? [] : Array.from(n.body.children).map((tr) => tr.row);
  const seen = new Set(have.map(rowKey));
  const list = have.concat(got.filter((r) => !seen.has(rowKey(r))));
  c.rows(n.body, list, rowKey, makeRow, (tr, r) => { tr.row = r; fillRow(tr, r); });
  c.show(n.empty, list.length === 0);
  n.cursor = typeof body.next_cursor === 'string' && /^[A-Za-z0-9_-]{1,64}$/.test(body.next_cursor) ? body.next_cursor : '';
  c.show(n.more, n.cursor !== '');
  const skipped = Number.isInteger(body.skipped_count) && body.skipped_count > 0 ? body.skipped_count : 0;
  c.bind(n.skipped, skipped ? c.t('speed.skipped', { n: skipped }) : '');
  c.show(n.skipped, skipped > 0);
}

// load(first): one read at a time, in the order asked (a reload never races an older page).
function load(first) {
  const mine = n;
  queue = queue.then(() => (n === mine ? read(first) : undefined));
  return queue;
}

// read(first): the first page again (first) or the next older one; a page with nothing on it and
// a cursor is valid (the box scanned without a match): the button stays. A cursor the box refuses
// (400 pattern) is dropped and the list read again from the top.
async function read(first) {
  const mine = c;
  const filter = FILTERS.includes(n.filter.value) ? n.filter.value : 'all';
  let path = '/api/speed/results?limit=' + LIMIT + '&status=' + filter;
  if (!first) path += '&cursor=' + encodeURIComponent(n.cursor);
  n.more.disabled = true;
  try {
    const body = await c.api(path);
    if (c === mine && n) showPage(body, first);
  } catch (e) {
    if (c === mine && !first && e.code === 'pattern') {
      n.cursor = '';
      return read(true);
    }
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
  if (n && c === mine) n.more.disabled = false;
  return undefined;
}

// refusal: the notice of a start or stop the box refused (a wait, busy with the job it names, a
// test this build cannot run).
function refusal(e) {
  if (e.code === 'rate_limited' && e.retry !== null) return c.notice('shell.retry_after', { n: e.retry });
  if (e.code === 'busy' && e.job) return c.notice('speed.busy_job');
  if (e.code === 'not_supported') return c.notice('speed.not_supported');
  return c.notice(e.key || 'error.unreachable');
}

async function start() {
  const mine = c;
  n.start.disabled = true;
  try {
    const body = await c.post('/api/speedtest', {});
    if (c !== mine) return;
    c.notice('');
    if (obj(body.job)) showJob(body.job);
  } catch (e) {
    if (c === mine) refusal(e);
  }
  if (n && c === mine) n.start.disabled = false;
}

// stop: 202 {job: stopping}, 200 {running: false} (nothing to stop), 200 {running: true,
// stoppable: false} (a scheduled test runs; the page cannot stop it).
async function stop() {
  const mine = c;
  n.stop.disabled = true;
  try {
    const body = await c.post('/api/speedtest/stop', {});
    if (c !== mine) return;
    if (obj(body.job)) {
      c.notice('');
      showJob(body.job);
    } else if (body.running === true && body.stoppable === false) c.notice('speed.not_stoppable');
    else if (body.running === false) c.notice('speed.nothing_running');
  } catch (e) {
    if (c === mine) refusal(e);
  }
  if (n && c === mine) buttons();
}

// jobText: the line of a job: its state, since when it runs (only when the box knows it), why it failed.
function jobText(j) {
  const s = word(j.state);
  if (!s) return '';
  let text = c.code('speedstate', s);
  const since = c.fmt.time(j.started_ts);
  if (since && ACTIVE.includes(s)) text = c.t('speed.job_since', { state: text, time: since });
  const err = obj(j.error);
  if (s === 'failed' && err && word(err.code)) text = c.t('speed.job_failed', { state: text, reason: c.code('reason', err.code) });
  return text;
}

function showJob(j) {
  job = obj(j);
  buttons();
  now();
}

function buttons() {
  const active = Boolean(job && ACTIVE.includes(job.state));
  c.show(n.start, !active && !measuring);
  c.show(n.stop, active || measuring);
  n.stop.disabled = Boolean(job && job.state === 'stopping');
}

function now() {
  const text = job ? jobText(job) : '';
  c.bind(n.now, text || (measuring ? c.code('speedstate', 'running') : n.next ? c.t('speed.next', { time: n.next }) : ''));
}

function status(v) {
  measuring = v.is_measuring === true;
  const sched = obj(v.scheduler_status) || {};
  n.next = sched.available === true ? c.fmt.time(sched.next_run_ts) : null;
  buttons();
  now();
}

// clock: the hour and minute of a time in UTC (a pause's end is within hours).
const two = (v) => (v < 10 ? '0' : '') + v;
function clock(ms) {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return null;
  const d = new Date(ms);
  return c.t('fmt.utc', { time: two(d.getUTCHours()) + ':' + two(d.getUTCMinutes()) });
}

// showPaused: the refusal pause card (package HEAL): one line per paused engine with its end
// and the time left, a button that ends that pause and one that ends all; members not of their
// form are left out. Hidden while no engine is paused.
function showPaused(list) {
  paused = Array.isArray(list) ? list.slice(0, 16) : [];
  n.paused.replaceChildren(c.el('h2', '', c.t('speed.pause_title')));
  let shown = 0;
  for (const p of paused) {
    const e = obj(p);
    const until = e && clock(e.until_ms);
    if (!e || !word(e.engine) || !until) continue;
    const left = typeof e.left_ms === 'number' && e.left_ms > 0 ? Math.ceil(e.left_ms / 60000) : null;
    const text = left === null ? c.t('speed.paused', { engine: c.code('engine', e.engine), time: until })
      : c.t('speed.paused_left', { engine: c.code('engine', e.engine), time: until, min: left });
    n.paused.appendChild(c.add(c.el('div', 'actions'), c.el('p', '', text), clearButton(e.engine, c.t('speed.pause_clear'))));
    shown++;
  }
  if (shown > 1) n.paused.appendChild(c.add(c.el('p'), clearButton('all', c.t('speed.pause_clear_all'))));
  n.paused.appendChild(c.el('p', 'hint', c.t('speed.pause_hint')));
  c.show(n.paused, shown > 0);
}

function clearButton(engine, text) {
  const b = c.button(text, () => clearPause(engine, b));
  return b;
}

// clearPause: POST speed.antiban.clear after a confirm; the answer's card replaces the list.
async function clearPause(engine, b) {
  if (!window.confirm(c.t('speed.pause_confirm'))) return;
  const mine = c;
  b.disabled = true;
  try {
    const a = obj(await c.post('/api/speed/anti-ban/clear', { engine }));
    if (c !== mine || !n) return;
    c.notice('speed.pause_cleared');
    showPaused(obj(a && a.view) ? a.view.paused : []);
  } catch (e) {
    if (c === mine && n) {
      refusal(e);
      b.disabled = false;
    }
  }
}

// gate: the traffic gate's line (LOGFIX 6)
async function gate() {
  const mine = c;
  let a;
  try {
    a = obj(await c.api('/api/automation'));
  } catch (e) {
    return;
  }
  if (c !== mine || !n || !a) return;
  const g = obj(a.gate);
  const line = g && g.state && g.state !== 'off' ? gateLine(g) : '';
  c.bind(n.gate, line);
  c.show(n.gate, Boolean(line));
}

// speedTopic: {job, latest, paused}; a latest row with a new id reloads the first page.
function speedTopic(v) {
  showJob(v.job);
  showPaused(v.paused);
  const latest = obj(v.latest);
  const id = latest && Number.isInteger(latest.id) ? latest.id : null;
  if (id !== null && latestId !== null && id !== latestId) load(true);
  if (id !== null) latestId = id;
}

// gateLine: the traffic gate's line (LOGFIX 6)
function gateLine(g) {
  const f = (v) => (Number.isFinite(v) ? v : '?'), k = g.last_skip_ts;
  const p = { kbps: f(g.effective_kbps), rate: f((g.last || {}).rate_kbps) };
  const s = g.state === 'waiting' ? c.t('speed.gate_waiting', p) : g.state === 'idle' ? c.t('speed.gate_idle', p)
    : g.state === 'busy' ? c.t('speed.gate_busy', p) : '';
  return s && s + (k > 0 ? ' · ' + c.t('speed.gate_last_skip', { time: c.fmt.time(k) }) : '');
}

export default {
  id: 'speed',
  mount(ctx) {
    c = ctx;
    job = null;
    latestId = null;
    paused = [];
    measuring = false;
    build();
    load(true);
    gate();
  },
  update(topic, v) {
    if (!n || !v || typeof v !== 'object') return;
    if (topic === 'status') status(v);
    if (topic === 'speed') speedTopic(v);
  },
  unmount() {
    c = null;
    n = null;
  },
};
