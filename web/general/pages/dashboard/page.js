// The dashboard of the general build (U-01-1): the members of F-04e status.get (stream topic
// status, or GET /api/status while there is no stream) that the box measures: the ping summary
// and the ping targets, outages and availability, the last speed test, the device. Built once in
// mount; update() changes single values. A member the box does not send is shown empty.

let c = null;
let n = null;

function card(title, ...body) {
  return c.add(c.el('section', 'card'), c.el('h2', '', title), ...body);
}

function pair(dl, label) {
  const dd = c.el('dd');
  c.add(dl, c.el('dt', '', label), dd);
  return dd;
}

function build() {
  const head = c.el('tr');
  [c.t('dashboard.target'), c.t('dashboard.sent'), c.t('dashboard.lost'), c.t('dashboard.loss'), c.t('dashboard.rtt_avg'), c.t('dashboard.rtt_p95')]
    .forEach((h, i) => head.appendChild(c.el('th', i ? 'num' : '', h)));
  const body = c.el('tbody');
  const [ping, out, sp, dv] = [c.el('dl'), c.el('dl'), c.el('dl'), c.el('dl')];
  n = {
    rows: body,
    loss: pair(ping, c.t('dashboard.loss')), avg: pair(ping, c.t('dashboard.rtt_avg')), p95: pair(ping, c.t('dashboard.rtt_p95')), jitter: pair(ping, c.t('dashboard.jitter')),
    count: pair(out, c.t('dashboard.outage_count')), total: pair(out, c.t('dashboard.outage_time')), uptime: pair(out, c.t('dashboard.uptime_pct')),
    spTime: pair(sp, c.t('dashboard.speed_time')), spStatus: pair(sp, c.t('dashboard.speed_result')), spDown: pair(sp, c.t('dashboard.speed_down')),
    spUp: pair(sp, c.t('dashboard.speed_up')), measuring: pair(sp, c.t('dashboard.measuring')),
    model: pair(dv, c.t('dashboard.model')), version: pair(dv, c.t('dashboard.version')), clock: pair(dv, c.t('dashboard.box_time')),
  };
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), body);
  c.add(c.root, c.el('h1', '', c.t('page.dashboard.title')), card(c.t('dashboard.ping'), ping),
    card(c.t('dashboard.targets'), c.add(c.el('div', 'scroll'), tb)), card(c.t('dashboard.outage'), out),
    card(c.t('dashboard.speed'), sp), card(c.t('dashboard.device'), dv));
}

const num = (v) => typeof v === 'number' && Number.isFinite(v);
const msText = (v) => (num(v) ? c.fmt.ms(v * 1000) : null);
const pct = (v) => (num(v) ? c.fmt.percent(v, 100) : null);
const obj = (v) => (v && typeof v === 'object' ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');

function targetRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 6; i++) tr.appendChild(c.el('td', i ? 'num' : ''));
  return tr;
}

function targets(list) {
  const rows = Array.isArray(list) ? list.filter((r) => r && typeof r === 'object') : [];
  c.rows(n.rows, rows, (r) => r.target_id, targetRow, (tr, r) => {
    const cells = tr.children;
    c.bind(cells[0], str(r.label) || str(r.addr) || c.t('dashboard.target_n', { n: r.target_id }));
    c.bind(cells[1], num(r.sent) ? c.fmt.int(r.sent) : c.t('dashboard.no_data'));
    c.bind(cells[2], c.fmt.int(r.lost));
    c.bind(cells[3], pct(r.loss_pct));
    c.bind(cells[4], msText(r.avg_rtt_ms));
    c.bind(cells[5], msText(r.p95_rtt_ms));
  });
}

function speed(l, measuring) {
  c.bind(n.spTime, l ? c.fmt.time(l.ts) : c.t('dashboard.speed_none'));
  c.bind(n.spStatus, l && str(l.status) ? c.code('speed', l.status) : '');
  c.state(n.spStatus, l && l.status === 'ok' ? 'ok' : l ? 'failed' : '');
  c.bind(n.spDown, l ? c.fmt.mbit(l.down_bps) : '');
  c.bind(n.spUp, l ? c.fmt.mbit(l.up_bps) : '');
  c.bind(n.measuring, measuring === true ? c.code('speedstate', 'running') : measuring === false ? c.t('dashboard.not_measuring') : '');
}

function status(v) {
  const ping = obj(v.ping);
  c.bind(n.loss, pct(ping.loss_pct));
  c.bind(n.avg, msText(ping.avg_rtt_ms));
  c.bind(n.p95, msText(ping.p95_rtt_ms));
  c.bind(n.jitter, msText(ping.jitter_ms));
  targets(v.target_stats);
  c.bind(n.count, c.fmt.int(v.outages_count));
  c.bind(n.total, num(v.total_outage_sec) ? c.fmt.duration(v.total_outage_sec * 1000) : null);
  c.bind(n.uptime, pct(v.uptime_pct));
  speed(v.latest_speedtest && typeof v.latest_speedtest === 'object' ? v.latest_speedtest : null, v.is_measuring);
  const sys = obj(v.system_info);
  c.bind(n.model, str(sys.device_model));
  c.bind(n.version, str(sys.firmware_version));
  c.bind(n.clock, c.fmt.time(sys.system_time_ms));
}

export default {
  id: 'dashboard',
  mount(ctx) {
    c = ctx;
    build();
  },
  update(topic, value) {
    if (n && topic === 'status') status(obj(value));
  },
  unmount() {
    c = null;
    n = null;
  },
};
