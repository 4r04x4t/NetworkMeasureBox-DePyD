// The dashboard page: the line, the ping targets' last minute, the outage now and the last one,
// the last speed test and the device. Built once in mount; update() changes single values.

let c = null;
let n = null;

function card(title) {
  return c.add(c.el('section', 'card'), c.el('h2', '', title));
}

function pair(dl, label) {
  const dd = c.el('dd');
  c.add(dl, c.el('dt', '', label), dd);
  return dd;
}

function table(heads) {
  const head = c.el('tr');
  heads.forEach((h, i) => head.appendChild(c.el('th', i ? 'num' : '', h)));
  const body = c.el('tbody');
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), body);
  return { wrap: c.add(c.el('div', 'scroll'), tb), body };
}

function build() {
  const line = card(c.t('dashboard.line'));
  const targets = card(c.t('dashboard.targets'));
  const outage = card(c.t('dashboard.outage'));
  const speed = card(c.t('dashboard.speed'));
  const device = card(c.t('dashboard.device'));
  const tt = table([c.t('dashboard.target'), c.t('dashboard.sent'), c.t('dashboard.lost'), c.t('dashboard.loss'), c.t('dashboard.rtt_avg'), c.t('dashboard.rtt_max'), c.t('dashboard.jitter')]);
  const sp = c.el('dl');
  const dv = c.el('dl');
  n = {
    state: c.el('p', 'big'), since: c.el('p', 'muted'),
    minute: c.el('p', 'muted'), rows: tt.body,
    now: c.el('p'), lastOut: c.el('p'), today: c.el('p', 'muted'),
    spTime: pair(sp, c.t('dashboard.speed_time')), spStatus: pair(sp, c.t('dashboard.speed_result')), spDown: pair(sp, c.t('dashboard.speed_down')),
    spUp: pair(sp, c.t('dashboard.speed_up')), spNext: pair(sp, c.t('dashboard.speed_next')),
    health: pair(dv, c.t('dashboard.health')), version: pair(dv, c.t('dashboard.version')), revision: pair(dv, c.t('dashboard.revision')),
    uptime: pair(dv, c.t('dashboard.uptime')), rss: pair(dv, c.t('dashboard.memory')), clock: pair(dv, c.t('dashboard.clock')),
    store: pair(dv, c.t('dashboard.store')), wg: pair(dv, c.t('dashboard.wg')), asof: pair(dv, c.t('dashboard.as_of')),
  };
  n.now.dataset.state = 'down';
  c.add(line, n.state, n.since);
  c.add(targets, n.minute, tt.wrap);
  c.add(outage, n.now, n.lastOut, n.today);
  c.add(speed, sp);
  c.add(device, dv);
  c.add(c.root, c.el('h1', '', c.t('page.dashboard.title')), line, targets, outage, speed, device);
}

function line(v) {
  c.state(n.state, v.state);
  c.bind(n.state, c.code('line', v.state));
  let since = '';
  if (c.fmt.time(v.since_ts)) since = c.t('dashboard.since', { time: c.fmt.time(v.since_ts) });
  else if (v.state === 'up' && c.fmt.time(v.started_ts)) since = c.t('dashboard.since_start', { time: c.fmt.time(v.started_ts) });
  c.bind(n.since, since);
}

function targetRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 7; i++) tr.appendChild(c.el('td', i ? 'num' : ''));
  return tr;
}

function targets(v) {
  c.bind(n.minute, c.fmt.time(v.minute_ts) ? c.t('dashboard.minute', { time: c.fmt.time(v.minute_ts) }) : c.t('dashboard.no_minute'));
  c.rows(n.rows, Array.isArray(v.list) ? v.list : [], (r) => r.n, targetRow, (tr, r) => {
    const cells = tr.children;
    const measured = typeof r.sent === 'number';
    c.bind(cells[0], r.addr || c.t('dashboard.target_n', { n: r.n }));
    c.bind(cells[1], measured ? c.fmt.int(r.sent) : c.t('dashboard.no_data'));
    c.bind(cells[2], c.fmt.int(r.lost));
    c.bind(cells[3], c.fmt.percent(r.lost, r.sent));
    c.bind(cells[4], c.fmt.ms(r.rtt_avg_us));
    c.bind(cells[5], c.fmt.ms(r.rtt_max_us));
    c.bind(cells[6], c.fmt.ms(r.jitter_us));
  });
}

function outage(v) {
  const cur = v.current;
  c.show(n.now, Boolean(cur));
  if (cur) c.bind(n.now, c.t('dashboard.outage_now', { time: c.fmt.time(cur.start_ts), cause: c.code('cause', cur.cause), lost: cur.lost }));
  const prev = v.last;
  c.bind(n.lastOut, prev
    ? c.t('dashboard.outage_last', { time: c.fmt.time(prev.start_ts), duration: c.fmt.duration(prev.duration_ms), cause: c.code('cause', prev.cause) })
    : c.t('dashboard.outage_none'));
  c.bind(n.today, typeof v.today === 'number' ? c.t('dashboard.outages_today', { n: v.today }) : '');
}

function speed(v) {
  const l = v.last;
  c.bind(n.spTime, l ? c.fmt.time(l.ts) : c.t('dashboard.speed_none'));
  c.bind(n.spStatus, l ? c.code('speed', l.status) : '');
  c.state(n.spStatus, l && l.status === 'ok' ? 'ok' : l ? 'failed' : '');
  c.bind(n.spDown, l ? c.fmt.mbit(l.down_bps) : '');
  c.bind(n.spUp, l ? c.fmt.mbit(l.up_bps) : '');
  c.bind(n.spNext, v.state === 'running' ? c.code('speedstate', 'running') : c.fmt.time(v.next_ts));
}

function sys(v) {
  const errors = Array.isArray(v.errors) && v.errors.length ? c.t('dashboard.errors', { codes: v.errors.join(', ') }) : '';
  c.bind(n.health, c.code('daemon', v.state) + (errors ? ' ' + errors : ''));
  c.state(n.health, v.state === 'ok' ? 'ok' : 'degraded');
  c.bind(n.version, v.version);
  c.bind(n.revision, typeof v.revision === 'string' ? v.revision.slice(0, 12) : '');
  c.bind(n.clock, v.clock_synced === true ? c.t('common.yes') : v.clock_synced === false ? c.t('dashboard.clock_unsynced') : c.t('common.not_known'));
  c.state(n.clock, v.clock_synced === false ? 'warn' : '');
  c.bind(n.store, typeof v.store === 'string' ? c.code('store', v.store) : '');
  // WireGuard (router only): the state of nmb-wg and its peer count; no state, no line
  const wg = typeof v.wg_state === 'string' ? c.code('wg', v.wg_state) : '';
  const peers = wg && v.wg_state !== 'off' && typeof v.wg_peers === 'number' ? c.t('dashboard.wg_peers', { n: String(v.wg_peers) }) : '';
  c.bind(n.wg, wg && peers ? wg + ', ' + peers : wg);
  c.state(n.wg, v.wg_state === 'broken' ? 'warn' : v.wg_state === 'on' ? 'ok' : '');
  n.wg.hidden = !wg;
  if (n.wg.previousElementSibling) n.wg.previousElementSibling.hidden = !wg;
}

function mem(v) {
  c.bind(n.uptime, typeof v.uptime_s === 'number' ? c.fmt.duration(v.uptime_s * 1000) : '');
  c.bind(n.rss, c.fmt.kb(v.rss_kb));
  c.bind(n.asof, c.fmt.time(v.ts));
}

const parts = { line, targets, outage, speed, sys, mem };

export default {
  id: 'dashboard',
  mount(ctx) {
    c = ctx;
    build();
  },
  update(topic, value) {
    if (n && value && parts[topic]) parts[topic](value);
  },
  unmount() {
    c = null;
    n = null;
  },
};
