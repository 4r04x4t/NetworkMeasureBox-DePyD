// The dashboard of the general build (U-01-1): the members of F-04e status.get (stream topic
// status, or GET /api/status while there is no stream) that the box measures: the ping summary
// and the ping targets, outages and availability, the last speed test, the device. Built once in
// mount; update() changes single values. A member the box does not send (it does not apply) is
// shown empty; a member sent as null (S-02a: not known, for example an outage figure while the
// period is only partly measured) is shown as "not known", never as 0.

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

// tile: one value of the first screen, with a line under it.
function tile(title, cls) {
  const t = { big: c.el('p', 'big'), sub: c.el('p', 'sub') };
  t.box = c.add(c.el('section', cls || 'tile'), c.el('h2', '', title), t.big, t.sub);
  return t;
}

// glance: the first screen: the line, the last speed test, the latency and loss, the outages of the period.
function glance() {
  const g = { line: tile(c.t('dashboard.line')), speed: tile(c.t('dashboard.speed'), ['tile', 'span'].join(' ')), ping: tile(c.t('dashboard.rtt_avg')),
    out: tile(c.t('dashboard.outage_count')) };
  g.box = c.add(c.el('div', 'glance'), g.line.box, g.speed.box, g.ping.box, g.out.box);
  return g;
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
    line: pair(out, c.t('dashboard.line')), since: pair(out, c.t('dashboard.line_since')),
    model: pair(dv, c.t('dashboard.model')), version: pair(dv, c.t('dashboard.version')), clock: pair(dv, c.t('dashboard.box_time')),
  };
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), body);
  n.g = glance();
  n.auto = c.el('p', 'badge');
  c.show(n.auto, false);
  n.gone = c.el('p', 'notice');
  c.show(n.gone, false);
  c.add(c.root, c.el('h1', '', c.t('page.dashboard.title')), n.auto, n.gone, n.g.box,
    c.add(c.el('div', 'grid'), card(c.t('dashboard.ping'), ping), card(c.t('dashboard.outage'), out), card(c.t('dashboard.speed'), sp),
      card(c.t('dashboard.device'), dv), boxCard()), card(c.t('dashboard.targets'), c.add(c.el('div', 'scroll'), tb)),
    exportCard([[c.t('export.ping_csv'), '/api/report/csv/ping', true], [c.t('export.speed_csv'), '/api/report/csv/speed', true],
      [c.t('export.outages_csv'), '/api/report/csv/outages', true], [c.t('export.events_csv'), '/api/report/csv/events', true]]));
}

// boxCard: "This box" from GET /api/box/info (owner only, read only), asked at the mount and
// every BOX_MS while the page is open. No MAC address and nothing secret is in the answer.
const BOX_MS = 30000;
function boxCard() {
  const dl = c.el('dl');
  const svc = c.el('ul', 'services');
  const addrs = c.el('ul', 'addresses');
  n.box = {
    name: pair(dl, c.t('dashboard.box.name')), host: pair(dl, c.t('dashboard.box.hostname')), model: pair(dl, c.t('dashboard.box.model')),
    sys: pair(dl, c.t('dashboard.box.system')), ram: pair(dl, c.t('dashboard.box.ram')), os: pair(dl, c.t('dashboard.box.os')),
    kernel: pair(dl, c.t('dashboard.box.kernel')), version: pair(dl, c.t('dashboard.box.version')),
    up: pair(dl, c.t('dashboard.box.uptime')), nmbd: pair(dl, c.t('dashboard.box.nmbd_uptime')), id: pair(dl, c.t('dashboard.box.box_id')),
    disk: pair(dl, c.t('dashboard.box.disk')), temp: pair(dl, c.t('dashboard.box.cpu_temp')),
    addrs, svc,
  };
  return card(c.t('dashboard.box.title'), dl, c.el('h3', '', c.t('dashboard.box.addresses')), addrs,
    c.el('h3', '', c.t('dashboard.box.services')), svc);
}

async function askBox() {
  const me = c;
  try {
    const b = await me.api('/api/box/info');
    if (c === me && n) boxInfo(obj(b));
  } catch (e) {
    // not answered: the card stays as it was (empty before the first answer)
  }
}

// boxLoop asks while this mount's context is the open one.
async function boxLoop(me) {
  while (c === me) {
    await askBox();
    await new Promise((done) => AbortSignal.timeout(BOX_MS).addEventListener('abort', done));
  }
}

const GIB = 2 ** 30;
const MIB = 2 ** 20;
const fix1 = (v) => v.toFixed(1).replace('.', c.t('fmt.decimal'));
const bytes = (v) => (!num(v) || v < 0 ? null : v >= GIB ? c.t('fmt.gib', { n: fix1(v / GIB) }) : c.t('fmt.mib', { n: v < 10 * MIB ? fix1(v / MIB) : Math.round(v / MIB) }));
const orNot = (v) => (v === null || v === undefined || v === '' ? c.t('common.not_known') : v);

function boxInfo(b) {
  const x = n.box;
  c.bind(x.name, orNot(str(b.name)));
  c.bind(x.host, orNot(str(b.hostname)));
  c.bind(x.model, orNot(str(b.model)));
  c.bind(x.sys, c.t('dashboard.box.system_text', { arch: str(b.arch) || '-', n: num(b.cores) ? b.cores : '-' }));
  c.bind(x.ram, num(b.ram_total_bytes) ? c.t('dashboard.box.ram_text', { total: bytes(b.ram_total_bytes),
    avail: num(b.ram_available_bytes) ? bytes(b.ram_available_bytes) : '-' }) : c.t('common.not_known'));
  c.bind(x.os, orNot(str(b.os)));
  c.bind(x.kernel, orNot(str(b.kernel)));
  const ver = [str(b.version), str(b.commit)].filter(Boolean).join(' · ');
  c.bind(x.version, ver ? ver + (num(b.commit_ts) ? ' (' + c.fmt.time(b.commit_ts * 1000) + ')' : '') : c.t('common.not_known'));
  c.bind(x.up, num(b.box_uptime_s) ? c.fmt.duration(b.box_uptime_s * 1000) : c.t('common.not_known'));
  c.bind(x.nmbd, num(b.nmbd_uptime_s) ? c.fmt.duration(b.nmbd_uptime_s * 1000) : c.t('common.not_known'));
  c.bind(x.id, orNot(str(b.box_id)));
  const d = b.data_disk && typeof b.data_disk === 'object' ? b.data_disk : null;
  c.bind(x.disk, d && num(d.total_bytes) ? c.t('dashboard.box.disk_text', { used: bytes(d.used_bytes) || '-',
    total: bytes(d.total_bytes), free: bytes(d.free_bytes) || '-', folder: bytes(d.folder_bytes) || '-' }) : c.t('common.not_known'));
  c.bind(x.temp, num(b.cpu_temp_c) ? c.t('dashboard.box.temp_text', { n: b.cpu_temp_c.toFixed(1) }) : c.t('dashboard.box.no_sensor'));
  const list = (v) => (Array.isArray(v) ? v.slice(0, 64).filter((r) => r && typeof r === 'object') : []);
  c.rows(x.addrs, list(b.addresses), (r) => str(r.link) + ' ' + str(r.addr), () => c.el('li'), (li, r) => {
    c.bind(li, c.t('dashboard.box.addr_text', { role: c.code('addrrole', str(r.role) || 'other'), link: str(r.link), addr: str(r.addr) }));
  });
  c.rows(x.svc, list(b.services), (r) => str(r.name), () => c.el('li'), (li, r) => {
    const st = /^[a-z_]{1,32}$/.test(str(r.state)) ? r.state : 'unknown';
    c.bind(li, c.t('dashboard.box.svc_text', { name: str(r.name), state: c.code('svc', st) }));
    c.state(li, st === 'running' ? 'ok' : st === 'stopped' || st === 'not_answering' || st === 'failed' ? 'failed' : '');
  });
}

const num = (v) => typeof v === 'number' && Number.isFinite(v);
const msText = (v) => (num(v) ? c.fmt.ms(v * 1000) : null);
const pct = (v) => (num(v) ? c.fmt.percent(v, 100) : null);
const obj = (v) => (v && typeof v === 'object' ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
// known(v, text): the text of a value; null is "not known"; absent is empty.
const known = (v, text) => (v === null ? c.t('common.not_known') : v === undefined ? '' : text);

function targetRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 6; i++) tr.appendChild(c.el('td', i ? 'num' : ''));
  return tr;
}

function targets(list) {
  const rows = Array.isArray(list) ? list.filter((r) => r && typeof r === 'object') : [];
  c.rows(n.rows, rows, (r) => r.target_id, targetRow, (tr, r) => {
    const cells = tr.children;
    c.bind(cells[0], str(r.addr) || c.t('dashboard.target_n', { n: r.target_id }));
    c.bind(cells[1], num(r.sent) ? c.fmt.int(r.sent) : c.t('dashboard.no_data'));
    const measured = num(r.sent);
    c.bind(cells[2], measured ? known(r.lost, c.fmt.int(r.lost)) : '');
    c.bind(cells[3], measured ? known(r.loss_pct, pct(r.loss_pct)) : '');
    c.bind(cells[4], measured ? known(r.avg_rtt_ms, msText(r.avg_rtt_ms)) : '');
    c.bind(cells[5], measured ? known(r.p95_rtt_ms, msText(r.p95_rtt_ms)) : '');
  });
}

function speed(l, measuring) {
  c.bind(n.spTime, l ? c.fmt.time(l.ts) : c.t('dashboard.speed_none'));
  c.bind(n.spStatus, l && str(l.status) ? c.code('speed', l.status) : '');
  c.state(n.spStatus, l && l.status === 'ok' ? 'ok' : l ? 'failed' : '');
  c.bind(n.spDown, l ? known(l.down_bps, c.fmt.mbit(l.down_bps)) : '');
  c.bind(n.spUp, l ? known(l.up_bps, c.fmt.mbit(l.up_bps)) : '');
  c.bind(n.measuring, measuring === true ? c.code('speedstate', 'running') : measuring === false ? c.t('dashboard.not_measuring') : known(measuring, ''));
}

function status(v) {
  const ping = v.ping === null ? { loss_pct: null, avg_rtt_ms: null, p95_rtt_ms: null, jitter_ms: null } : obj(v.ping);
  c.bind(n.loss, known(ping.loss_pct, pct(ping.loss_pct)));
  c.bind(n.avg, known(ping.avg_rtt_ms, msText(ping.avg_rtt_ms)));
  c.bind(n.p95, known(ping.p95_rtt_ms, msText(ping.p95_rtt_ms)));
  c.bind(n.jitter, known(ping.jitter_ms, msText(ping.jitter_ms)));
  targets(v.target_stats);
  c.bind(n.count, known(v.outages_count, c.fmt.int(v.outages_count)));
  c.bind(n.total, known(v.total_outage_sec, num(v.total_outage_sec) ? c.fmt.duration(v.total_outage_sec * 1000) : null));
  c.bind(n.uptime, known(v.uptime_pct, pct(v.uptime_pct)));
  line(v.line);
  speed(v.latest_speedtest && typeof v.latest_speedtest === 'object' ? v.latest_speedtest : null, v.is_measuring);
  const sys = obj(v.system_info);
  c.bind(n.model, known(sys.device_model, str(sys.device_model)));
  c.bind(n.version, known(sys.firmware_version, str(sys.firmware_version)));
  c.bind(n.clock, known(sys.system_time_ms, c.fmt.time(sys.system_time_ms)));
  atGlance(v, ping);
}

// atGlance: the four tiles from the same members as the cards below them.
function atGlance(v, ping) {
  const g = n.g;
  const l = v.latest_speedtest && typeof v.latest_speedtest === 'object' ? v.latest_speedtest : null;
  c.bind(g.line.big, n.line.textContent);
  c.state(g.line.big, n.line.dataset.state);
  c.bind(g.line.sub, n.since.textContent);
  const ok = l && l.status === 'ok';
  c.bind(g.speed.big, ok ? c.t('dashboard.glance_down_up', { down: known(l.down_bps, c.fmt.mbit(l.down_bps)), up: known(l.up_bps, c.fmt.mbit(l.up_bps)) })
    : l ? c.code('speed', str(l.status)) : c.t('dashboard.speed_none'));
  c.state(g.speed.big, l && !ok ? 'failed' : '');
  c.bind(g.speed.sub, l ? c.fmt.time(l.ts) : '');
  c.bind(g.ping.big, known(ping.avg_rtt_ms, msText(ping.avg_rtt_ms)));
  c.bind(g.ping.sub, ping.loss_pct === undefined ? '' : c.t('dashboard.glance_pair', { label: c.t('dashboard.loss'), value: known(ping.loss_pct, pct(ping.loss_pct)) }));
  c.state(g.ping.sub, num(ping.loss_pct) && ping.loss_pct > 0 ? 'warn' : '');
  c.bind(g.out.big, known(v.outages_count, c.fmt.int(v.outages_count)));
  c.state(g.out.big, num(v.outages_count) && v.outages_count > 0 ? 'warn' : '');
  c.bind(g.out.sub, v.uptime_pct === undefined ? '' : c.t('dashboard.glance_pair', { label: c.t('dashboard.uptime_pct'), value: known(v.uptime_pct, pct(v.uptime_pct)) }));
}

// line: status.line {state, since_ts}; since_ts null while the state is unknown since the start.
function line(l) {
  const x = l && typeof l === 'object' ? l : null;
  const s = x && typeof x.state === 'string' && /^[a-z_]{1,32}$/.test(x.state) ? x.state : 'unknown';
  c.bind(n.line, x ? c.code('line', s) : known(l, ''));
  c.state(n.line, x ? s : '');
  c.bind(n.since, x ? known(x.since_ts, c.fmt.time(x.since_ts)) : '');
}

// autoBadge: the measurement automation's mode (package AUTO, GET /api/automation): the
// schedule, the traffic gate's threshold and Ookla's safe interval when Ookla is used.
async function autoBadge() {
  const mine = c;
  let a;
  try {
    a = obj(await c.api('/api/automation'));
  } catch (e) {
    return;
  }
  if (c !== mine || !n) return;
  const s = obj(a.schedule);
  const parts = [s.mode === 'manual' ? c.t('dashboard.auto_manual') : s.kind === 'cron'
    ? c.t('dashboard.auto_cron', { cron: str(s.cron) }) : c.t('dashboard.auto_interval')];
  const g = obj(a.gate);
  if (num(g.effective_kbps)) parts.push(c.t('dashboard.auto_gate', { kbps: g.effective_kbps }));
  const o = obj(a.ookla);
  if (o.used === true) parts.push(c.t('dashboard.auto_ookla', { safe: num(o.safe_min) ? o.safe_min : 60 }));
  c.bind(n.auto, parts.join(' · '));
  c.state(n.auto, o.warn === true ? 'failed' : '');
  c.show(n.auto, true);
  // OOKLA-FAILOVER: the chosen Ookla server failed in 3 runs in a row
  const gone = obj(a.ookla_failover).gone;
  const isGone = Number.isInteger(gone) && gone > 0;
  c.bind(n.gone, isGone ? c.t('dashboard.ookla_gone', { id: gone }) : '');
  c.state(n.gone, isGone ? 'failed' : '');
  c.show(n.gone, isGone);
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
  id: 'dashboard',
  mount(ctx) {
    c = ctx;
    build();
    autoBadge();
    boxLoop(ctx);
  },
  update(topic, value) {
    if (n && topic === 'status') status(obj(value));
  },
  unmount() {
    c = null;
    n = null;
  },
};
