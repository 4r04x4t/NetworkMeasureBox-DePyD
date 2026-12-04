// The measurement automation page of the general build (package AUTO; Python's "Measurement
// Automation & Server Fleet" tab), at /speed/automation. GET /api/automation tells what the
// schedule runs on (cron or the engines' intervals), its next run, Ookla's safe interval, the
// traffic gate and its newest sample and the iPerf3 servers. GET /api/config gives the values;
// a field is shown only when the box lets the page set it (its member is in the answer). A save
// sends the changed members and current_password as POST /api/config; choosing the engines'
// intervals clears speedtest.schedule_cron. "Test now" is POST /api/automation/test_server, a
// speed job. The script preview is the same change as nmbd --config-set lines for root.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const isNum = (v) => typeof v === 'number' && Number.isFinite(v);
const list = (v) => (Array.isArray(v) ? v.filter((x) => typeof x === 'string').slice(0, 16) : []);
const CRON = 'speedtest.schedule_cron';
const FLEET = 'iperf.extra_servers';
// SERVER_ID is the key's api_name (not the dotted key); an empty field is the program's own choice.
const SERVER_ID = 'speedtest_server_id';
const MAX_FLEET = 8;
const ENGINES = ['ookla', 'cloudflare', 'fastcom', 'rtr', 'librespeed', 'iperf3'];
const BRAND = { ookla: 'Ookla', cloudflare: 'Cloudflare', fastcom: 'Fast.com', rtr: 'RTR-NetTest', librespeed: 'LibreSpeed', iperf3: 'iPerf3', all: '' };
const PRESETS = ['*/15 * * * *', '*/30 * * * *', '0 * * * *', '0 */2 * * *', '0 */4 * * *', '0 */6 * * *', '0 */12 * * *', '0 3 * * *'];

function presetText(expr) {
  const words = {
    '*/15 * * * *': c.t('automation.every_min', { n: 15 }), '*/30 * * * *': c.t('automation.every_min', { n: 30 }),
    '0 * * * *': c.t('automation.every_hour'), '0 */2 * * *': c.t('automation.every_hours', { n: 2 }),
    '0 */4 * * *': c.t('automation.every_hours', { n: 4 }), '0 */6 * * *': c.t('automation.every_hours', { n: 6 }),
    '0 */12 * * *': c.t('automation.every_hours', { n: 12 }), '0 3 * * *': c.t('automation.nightly'),
  };
  return Object.hasOwn(words, expr) ? words[expr] : c.t('automation.custom_cron', { cron: expr });
}

function option(sel, value, text) {
  const o = c.el('option', '', text);
  o.value = value;
  sel.appendChild(o);
}

function select(pairs) {
  const sel = c.el('select');
  for (const [v, text] of pairs) option(sel, v, text);
  return sel;
}

function input(type, name) {
  const i = c.el('input');
  i.type = type;
  i.name = name;
  return i;
}

function row(label, ctl, hint) {
  return c.add(c.el('label', ''), c.el('span', '', label), ctl, hint ? c.el('small', 'hint', hint) : null);
}

function section(title, ...body) {
  return c.add(c.el('section', 'card'), c.el('h2', '', title), ...body);
}

function build() {
  n = { f: new Map(), loaded: new Map(), fleet: [], saved: [], msg: c.el('p', 'notice'), test: c.el('p', 'notice'), present: new Set() };
  n.msg.setAttribute('role', 'alert');
  n.state = c.el('dl');
  n.mode = pair(n.state, c.t('automation.mode'));
  n.next = pair(n.state, c.t('automation.next_run'));
  n.gateNow = pair(n.state, c.t('automation.gate_now'));
  n.ookla = c.el('p', 'notice');
  const f = n.f;
  f.set('speedtest.schedule_mode', select([['scheduled', c.t('automation.mode_scheduled')], ['manual', c.t('automation.mode_manual')]]));
  n.kind = select([['interval', c.t('automation.kind_interval')], ['cron', c.t('automation.kind_cron')]]);
  n.preset = select(PRESETS.map((p) => [p, presetText(p)]).concat([['custom', c.t('automation.preset_custom')]]));
  f.set(CRON, input('text', 'cron'));
  f.get(CRON).maxLength = 128;
  f.set('speedtest.automated_engine', select(ENGINES.concat(['all']).map((e) => [e, BRAND[e] || c.t('automation.engine_all')])));
  n.mixed = new Map(ENGINES.map((e) => [e, input('checkbox', 'mixed_' + e)]));
  f.set(SERVER_ID, input('text', 'server_id'));
  f.set('iperf_target_host', input('text', 'iperf_host'));
  f.set('iperf_port', input('number', 'iperf_port'));
  f.set('idle_threshold_mode', select([['percent', c.t('automation.gate_percent')], ['fixed', c.t('automation.gate_fixed')]]));
  f.set('idle_threshold_percent', input('number', 'gate_pct'));
  f.get('idle_threshold_percent').step = '0.1';
  f.set('idle_threshold_kbps', input('number', 'gate_kbps'));
  for (const k of ['data_cap.wired_mb', 'data_cap.wifi_mb', 'data_cap.usb_mb', 'data_cap.lag_mb']) f.set(k, input('number', k.replace('.', '_')));
  f.set('data_cap.period', select([['month', c.t('automation.period_month')], ['day', c.t('automation.period_day')]]));
  n.fleetList = c.el('ul');
  n.fleetNew = input('text', 'fleet_new');
  n.fleetNew.placeholder = '192.0.2.10:5201';
  const add = c.el('button', '', c.t('automation.fleet_add'));
  add.type = 'button';
  add.addEventListener('click', addServer);
  n.pw = input('password', 'current_password');
  n.pw.autocomplete = 'current-password';
  n.pw.maxLength = 128;
  n.save = c.el('button', '', c.t('automation.save'));
  n.save.type = 'submit';
  n.preview = c.el('pre');
  n.form = c.add(c.el('form', 'login'),
    section(c.t('automation.schedule'), row(c.t('automation.mode'), f.get('speedtest.schedule_mode')), row(c.t('automation.kind'), n.kind),
      n.cronBox = c.add(c.el('div'), row(c.t('automation.preset'), n.preset), row(c.t('automation.cron'), f.get(CRON), c.t('automation.cron_hint')))),
    section(c.t('automation.engines'), row(c.t('automation.engine'), f.get('speedtest.automated_engine')),
      c.add(c.el('fieldset'), c.el('legend', '', c.t('automation.mixed')), ...ENGINES.map((e) => c.add(c.el('label'), n.mixed.get(e), c.el('span', '', BRAND[e])))),
      row(c.t('automation.ookla_server'), f.get(SERVER_ID), c.t('automation.ookla_server_hint')), chooser(), n.ookla),
    section(c.t('automation.servers'), row(c.t('automation.iperf_host'), f.get('iperf_target_host')), row(c.t('automation.iperf_port'), f.get('iperf_port')),
      c.el('p', 'hint', c.t('automation.fleet_hint')), n.fleetList, c.add(c.el('div'), n.fleetNew, add), n.test),
    section(c.t('automation.gate'), c.el('p', 'hint', c.t('automation.gate_hint')), row(c.t('automation.gate_mode'), f.get('idle_threshold_mode')),
      row(c.t('automation.gate_pct'), f.get('idle_threshold_percent')), row(c.t('automation.gate_kbps'), f.get('idle_threshold_kbps'))),
    section(c.t('automation.caps'), c.el('p', 'hint', c.t('automation.caps_hint')), row(c.t('automation.cap_period'), f.get('data_cap.period')),
      row(c.t('automation.cap_wired'), f.get('data_cap.wired_mb')), row(c.t('automation.cap_wifi'), f.get('data_cap.wifi_mb')),
      row(c.t('automation.cap_usb'), f.get('data_cap.usb_mb')), row(c.t('automation.cap_lag'), f.get('data_cap.lag_mb'))),
    section(c.t('automation.preview'), c.el('p', 'hint', c.t('automation.preview_hint')), n.preview),
    row(c.t('automation.password'), n.pw), n.save, n.msg);
  n.kind.addEventListener('change', kindChanged);
  n.preset.addEventListener('change', () => {
    if (n.preset.value !== 'custom') f.get(CRON).value = n.preset.value;
    preview();
  });
  n.form.addEventListener('input', preview);
  n.form.addEventListener('submit', (e) => {
    e.preventDefault();
    save();
  });
  c.add(c.root, c.el('h1', '', c.t('page.automation.title')), c.el('p', 'muted', c.t('automation.intro')),
    section(c.t('automation.now'), n.state), n.form);
}

// chooser is Python's "Choose server" list: GET /api/automation/ookla_servers (nmb-ookla's
// server list, nearest first; the box keeps it an hour), a search box over id, sponsor, place
// and country, and "automatic (nearest)" first, which empties the field.
function chooser() {
  n.pick = select([['', c.t('automation.ookla_auto')]]);
  n.pick.name = 'ookla_pick';
  n.pick.disabled = true;
  n.find = input('search', 'ookla_find');
  n.find.maxLength = 64;
  n.find.placeholder = c.t('automation.ookla_search');
  n.find.disabled = true;
  n.listMsg = c.el('p', 'notice');
  n.servers = [];
  const get = c.el('button', '', c.t('automation.ookla_choose'));
  get.type = 'button';
  get.addEventListener('click', loadServers);
  n.find.addEventListener('input', drawServers);
  n.pick.addEventListener('change', () => {
    if (n.f.get(SERVER_ID).disabled) return;
    n.f.get(SERVER_ID).value = n.pick.value;
    missingCheck();
    preview();
  });
  // OOKLA-FAILOVER: the fallback list (up to 5 ids from the list), then automatic or not
  n.fb = { ids: [], auto: true, list: c.el('ul'), autoBox: input('checkbox', 'ookla_fallback_auto'), msg: c.el('p', 'notice'),
    gone: c.el('p', 'notice'), missing: c.el('p', 'notice'), health: new Map() };
  const addFb = c.el('button', '', c.t('automation.fb_add'));
  addFb.type = 'button';
  addFb.addEventListener('click', addFallback);
  const saveFb = c.el('button', '', c.t('automation.fb_save'));
  saveFb.type = 'button';
  saveFb.addEventListener('click', saveFallback);
  n.fb.autoBox.checked = true;
  for (const x of [n.fb.gone, n.fb.missing]) c.show(x, false);
  return c.add(c.el('div'), n.fb.gone, get, row(c.t('automation.ookla_find'), n.find), row(c.t('automation.ookla_list'), n.pick), n.listMsg,
    n.fb.missing, c.add(c.el('fieldset'), c.el('legend', '', c.t('automation.fb_title')), c.el('p', 'hint', c.t('automation.fb_hint')),
      n.fb.list, addFb, c.add(c.el('label'), n.fb.autoBox, c.el('span', '', c.t('automation.fb_auto'))), saveFb, n.fb.msg));
}

function healthText(id) {
  const h = n.fb.health.get(id);
  if (h === 'ok') return c.t('automation.health_ok');
  if (h === 'failing') return c.t('automation.health_failing');
  return c.t('automation.health_unknown');
}

function drawFallback() {
  n.fb.list.replaceChildren();
  for (const id of n.fb.ids) {
    const s = n.servers.find((x) => x.id === id);
    const del = c.el('button', '', c.t('automation.fleet_remove'));
    del.type = 'button';
    del.addEventListener('click', () => {
      n.fb.ids = n.fb.ids.filter((x) => x !== id);
      drawFallback();
    });
    n.fb.list.appendChild(c.add(c.el('li'), c.el('span', '', (s ? serverText(s) : '#' + id) + ' · ' + healthText(id)), del));
  }
}

function addFallback() {
  const id = Number(n.pick.value);
  if (!Number.isInteger(id) || id < 1) return c.say(n.fb.msg, 'automation.fb_pick');
  if (n.fb.ids.includes(id) || n.fb.ids.length >= 5) return c.say(n.fb.msg, 'automation.fb_full');
  c.say(n.fb.msg, '');
  n.fb.ids.push(id);
  drawFallback();
}

async function saveFallback() {
  const mine = c;
  const body = { ids: n.fb.ids.map(String), auto: n.fb.autoBox.checked === true, current_password: n.pw.value };
  n.pw.value = '';
  try {
    const a = await c.post('/api/automation/ookla_fallback', body);
    body.current_password = '';
    if (c !== mine || !n) return;
    status(obj(a));
    c.say(n.fb.msg, 'automation.saved');
  } catch (e) {
    body.current_password = '';
    if (c !== mine || !n) return;
    if (e.code === 'bad_credentials') return c.say(n.fb.msg, 'automation.bad_password');
    if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(n.fb.msg, 'shell.retry_after', { n: e.retry });
    c.say(n.fb.msg, e.key || 'error.unreachable');
  }
}

// failover: GET /api/automation's ookla_failover: the list, the switch, the health per id and
// the chosen id that seems gone.
function failover(v) {
  const f = obj(v);
  n.fb.ids = (Array.isArray(f.ids) ? f.ids : []).filter((x) => Number.isInteger(x) && x > 0 && x < 2147483648).slice(0, 5);
  n.fb.autoBox.checked = f.auto !== false;
  health(f.health);
  const gone = Number.isInteger(f.gone) && f.gone > 0 ? f.gone : 0;
  c.bind(n.fb.gone, gone ? c.t('automation.fb_gone', { id: gone }) : '');
  c.state(n.fb.gone, gone ? 'failed' : '');
  c.show(n.fb.gone, gone > 0);
  drawFallback();
}

function health(v) {
  n.fb.health = new Map();
  for (const x of (Array.isArray(v) ? v : []).slice(0, 64)) {
    const h = obj(x);
    if (Number.isInteger(h.id) && (h.state === 'ok' || h.state === 'failing')) n.fb.health.set(h.id, h.state);
  }
}

// missingCheck: the chosen id is not in the server list Ookla gives now.
function missingCheck() {
  const id = Number(n.f.get(SERVER_ID).value);
  const gone = Number.isInteger(id) && id > 0 && n.servers.length > 0 && !n.servers.some((s) => s.id === id);
  c.bind(n.fb.missing, gone ? c.t('automation.fb_missing', { id }) : '');
  c.state(n.fb.missing, gone ? 'failed' : '');
  c.show(n.fb.missing, gone);
}

function serverText(s) {
  const place = [s.location, s.country].filter(Boolean).join(', ');
  const parts = ['#' + s.id, s.sponsor, place];
  if (isNum(s.distance_km)) parts.push(c.t('automation.ookla_km', { km: Math.round(s.distance_km) }));
  if (n.fb.health.has(s.id)) parts.push(healthText(s.id));
  return parts.filter(Boolean).join(' · ');
}

function drawServers() {
  const q = n.find.value.trim().toLowerCase().replace(/^#/, '');
  while (n.pick.children.length > 1) n.pick.removeChild(n.pick.children[n.pick.children.length - 1]);
  for (const s of n.servers) {
    const t = serverText(s);
    if (q && !t.toLowerCase().includes(q)) continue;
    option(n.pick, String(s.id), t);
  }
  n.pick.value = n.servers.some((s) => String(s.id) === n.f.get(SERVER_ID).value) ? n.f.get(SERVER_ID).value : '';
}

// cleanServers keeps the members the page shows, checked again (the box checked them).
function cleanServers(v) {
  const out = [];
  for (const x of (Array.isArray(v) ? v : []).slice(0, 100)) {
    const s = obj(x);
    if (!Number.isInteger(s.id) || s.id < 1 || s.id > 2147483647 || typeof s.sponsor !== 'string') continue;
    out.push({ id: s.id, sponsor: s.sponsor.slice(0, 128), location: str(s.location).slice(0, 128), country: str(s.country).slice(0, 64),
      distance_km: isNum(s.distance_km) ? s.distance_km : null });
  }
  return out;
}

async function loadServers() {
  const mine = c;
  c.say(n.listMsg, 'automation.ookla_loading');
  try {
    const a = await c.api('/api/automation/ookla_servers');
    if (c !== mine || !n) return;
    n.servers = cleanServers(obj(a).servers);
    if (Array.isArray(obj(a).health)) health(obj(a).health);
    n.find.disabled = false;
    n.pick.disabled = n.f.get(SERVER_ID).disabled;
    drawServers();
    drawFallback();
    missingCheck();
    c.say(n.listMsg, n.servers.length ? '' : 'automation.ookla_empty');
  } catch (e) {
    if (c !== mine || !n) return;
    if (e.code === 'rate_limited' && e.retry !== null) return c.say(n.listMsg, 'shell.retry_after', { n: e.retry });
    c.say(n.listMsg, e.code === 'busy' ? 'automation.ookla_busy' : e.key || 'error.unreachable');
  }
}

function pair(dl, label) {
  const dd = c.el('dd');
  c.add(dl, c.el('dt', '', label), dd);
  return dd;
}

function kindChanged() {
  const cron = n.kind.value === 'cron';
  c.show(n.cronBox, cron);
  if (cron && !n.f.get(CRON).value) n.f.get(CRON).value = '0 * * * *';
  preview();
}

// --- the fleet ---

function drawFleet() {
  n.fleetList.replaceChildren();
  n.fleet.forEach((s, i) => {
    const del = c.el('button', '', c.t('automation.fleet_remove'));
    del.type = 'button';
    del.addEventListener('click', () => {
      n.fleet.splice(i, 1);
      drawFleet();
      preview();
    });
    const test = c.el('button', '', c.t('automation.fleet_test'));
    test.type = 'button';
    test.disabled = !n.saved.includes(s);
    test.addEventListener('click', () => testServer(s));
    n.fleetList.appendChild(c.add(c.el('li'), c.el('code', '', s), test, del));
  });
}

// addServer takes an IP address with a port ([v6]:port); the box checks it again.
function addServer() {
  const v = n.fleetNew.value.trim();
  const ok = /^(\d{1,3}(\.\d{1,3}){3}|\[[0-9a-fA-F:.]{2,45}\]):\d{1,5}$/.test(v);
  if (!ok || n.fleet.includes(v) || n.fleet.length >= MAX_FLEET) return c.say(n.test, 'automation.fleet_bad');
  c.say(n.test, '');
  n.fleet.push(v);
  n.fleetNew.value = '';
  drawFleet();
  preview();
}

async function testServer(s) {
  const mine = c;
  c.say(n.test, 'automation.test_started');
  try {
    await c.post('/api/automation/test_server', { server: s });
    if (c === mine && n) c.say(n.test, 'automation.test_queued');
  } catch (e) {
    if (c !== mine || !n) return;
    if (e.code === 'rate_limited' && e.retry !== null) return c.say(n.test, 'shell.retry_after', { n: e.retry });
    c.say(n.test, e.code === 'invalid' ? 'automation.test_not_listed' : e.key || 'error.unreachable');
  }
}

// --- values ---

function values() {
  const out = new Map();
  for (const [name, el] of n.f) if (n.present.has(name)) out.set(name, el.value);
  if (n.present.has('speedtest.mixed_engines')) out.set('speedtest.mixed_engines', ENGINES.filter((e) => n.mixed.get(e).checked).join(','));
  if (n.present.has(FLEET)) out.set(FLEET, n.fleet.join(','));
  if (n.kind.value !== 'cron') out.delete(CRON);
  return out;
}

function changes() {
  const set = {};
  for (const [k, v] of values()) if (v !== n.loaded.get(k)) set[k] = k === SERVER_ID && v.trim() === '' ? 'auto' : v;
  const clear = n.kind.value !== 'cron' && n.loaded.get(CRON) ? [CRON] : [];
  return { set, clear };
}

// preview: the change as root's command lines (single quotes, a quote in a value escaped).
function preview() {
  const { set, clear } = changes();
  const q = (s) => "'" + String(s).replace(/'/g, "'\\''") + "'";
  const lines = Object.keys(set).map((k) => 'nmbd --config-set ' + k + ' ' + q(set[k]));
  for (const k of clear) lines.push('# ' + c.t('automation.preview_clear', { key: k }));
  c.bind(n.preview, lines.length ? lines.join('\n') : c.t('automation.preview_none'));
}

// editable: a member the box lets the page set is in config_meta (its value may be null: not
// set); one root's file fixes, or every one when root's [web] actions is off, is read only.
function editable(body, metas, name) {
  return Object.hasOwn(metas, name) && obj(metas[name]).locked !== true && body.web_settings !== 'off';
}

function fill(body) {
  n.present.clear();
  n.loaded.clear();
  const metas = obj(body.config_meta);
  for (const [name, el] of n.f) {
    const has = editable(body, metas, name);
    const v = Object.hasOwn(body, name) ? body[name] : null;
    if (has) n.present.add(name);
    el.disabled = !has;
    el.value = v !== null && v !== undefined && !(name === SERVER_ID && v === 'auto') ? String(v) : '';
    if (has) n.loaded.set(name, el.value);
  }
  const mixed = str(body['speedtest.mixed_engines']).split(',');
  if (editable(body, metas, 'speedtest.mixed_engines')) {
    n.present.add('speedtest.mixed_engines');
    n.loaded.set('speedtest.mixed_engines', ENGINES.filter((e) => mixed.includes(e)).join(','));
  }
  for (const e of ENGINES) n.mixed.get(e).checked = mixed.includes(e);
  n.saved = str(body[FLEET]).split(/[,;]/).map((s) => s.trim()).filter(Boolean);
  if (editable(body, metas, FLEET)) n.present.add(FLEET);
  n.fleet = n.saved.slice(0, MAX_FLEET);
  n.loaded.set(FLEET, n.fleet.join(','));
  const cron = str(body[CRON]);
  n.kind.value = n.auto && n.auto.schedule && n.auto.schedule.kind === 'cron' ? 'cron' : 'interval';
  n.preset.value = PRESETS.includes(cron) ? cron : 'custom';
  c.show(n.cronBox, n.kind.value === 'cron');
  drawFleet();
  preview();
}

function status(a) {
  n.auto = a;
  const s = obj(a.schedule);
  const manual = s.mode === 'manual';
  c.bind(n.mode, manual ? c.t('automation.mode_manual') : s.kind === 'cron' ? presetText(str(s.cron)) : c.t('automation.kind_interval'));
  c.bind(n.next, isNum(s.next_run_ts) ? c.fmt.time(s.next_run_ts) : c.t('common.not_known'));
  const g = obj(a.gate);
  const last = a.gate && a.gate.last ? obj(a.gate.last) : null;
  const limit = c.t('automation.gate_limit', { kbps: isNum(g.effective_kbps) ? g.effective_kbps : '?' });
  c.bind(n.gateNow, !last ? limit : isNum(last.rate_kbps)
    ? (last.gated ? c.t('automation.gate_busy', { rate: last.rate_kbps, kbps: g.effective_kbps })
      : c.t('automation.gate_quiet', { rate: last.rate_kbps, kbps: g.effective_kbps }))
    : c.t('automation.gate_unread'));
  const o = obj(a.ookla);
  c.say(n.ookla, o.used ? (o.warn ? 'automation.ookla_warn' : 'automation.ookla_note') : '', { safe: isNum(o.safe_min) ? o.safe_min : 60 });
  failover(a.ookla_failover);
}

async function load() {
  const mine = c;
  try {
    const a = await c.api('/api/automation');
    if (c === mine && n) status(a);
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
  try {
    const body = await c.api('/api/config');
    if (c === mine && n) fill(body);
    // a chosen server: the list at once, so a server Ookla no longer names is said (the
    // service keeps the list an hour; at most one program run a minute)
    if (c === mine && n && Number(n.f.get(SERVER_ID).value) > 0) loadServers();
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

async function save() {
  const mine = c;
  const { set, clear } = changes();
  const body = Object.assign({}, set, { current_password: n.pw.value });
  if (clear.length) body.clear = clear;
  n.pw.value = '';
  n.save.disabled = true;
  try {
    await c.post('/api/config', body);
    body.current_password = '';
    if (c !== mine || !n) return;
    await load();
    if (c === mine && n) c.say(n.msg, 'automation.saved');
  } catch (e) {
    body.current_password = '';
    if (c !== mine || !n) return;
    if (e.code === 'invalid' && e.issues.length) c.say(n.msg, 'automation.not_saved', { reason: e.issues.map((i) => i.field + ': ' + c.code('issue', i.code)).join('; ') });
    else if (e.code === 'bad_credentials') c.say(n.msg, 'automation.bad_password');
    else c.say(n.msg, e.key || 'error.unreachable');
  } finally {
    if (n) n.save.disabled = false;
  }
}

export default {
  id: 'automation',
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
