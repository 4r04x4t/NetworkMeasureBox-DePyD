// The DNS blocker's page of the general build (briefs N-12, G4), at /network/adblock. Owner only.
// GET /api/adblock gives its state, today's counts, whether it answers on the LAN, the lists with
// their terms, the owner's rules and local names; POST /api/adblock/state {state} switches
// blocking; /pause {minutes}; /update {}; /lists {preset, enabled}; /rules {kind: allow|deny,
// name, enabled}; /lists/active {preset, enabled} switches an enabled list off and on again
// without dropping its download (G4c); /records {name, addr, enabled} adds or removes a local name (G4a), which the
// blocker answers only to the owner's segments. GET /api/adblock/stats (G4b) gives the top names
// asked and blocked, the queries and blocked share per hour of the last day (drawn as meters) and
// the busiest devices as anonymous codes, never addresses. Its texts are the network.adblock_* keys
// (pages.json text_prefixes). Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const list = (v) => (Array.isArray(v) ? v : []);

function card(title, ...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', title), ...parts));
}

// textRow(texts): a row of text cells.
function textRow(texts) { return c.add(c.el('tr'), ...texts.map((text) => c.el('td', '', text))); }

function input(name, max, hint) {
  const i = c.el('input');
  i.name = name;
  i.maxLength = max;
  i.autocomplete = 'off';
  i.placeholder = hint;
  return i;
}

function build() {
  c.add(c.root, c.el('h1', '', c.t('page.adblock.title')));
  n = { state: c.el('p'), today: c.el('p'), where: c.el('p', 'muted'), lists: c.el('p', 'muted'), note: c.el('p', 'notice'),
    on: c.el('button', '', c.t('network.adblock_switch_on')), off: c.el('button', '', c.t('network.adblock_switch_off')), msg: c.el('p', 'notice') };
  n.msg.setAttribute('role', 'alert');
  for (const b of [n.on, n.off]) b.type = 'button';
  n.on.addEventListener('click', () => switchAdblock('on'));
  n.off.addEventListener('click', () => switchAdblock('off'));
  buildAdblockManage();
  card(c.t('network.adblock_title'), n.state, n.today, n.where, n.lists, n.note, c.add(c.el('p'), n.on, n.off),
    c.add(c.el('p'), n.minutes, n.pause, n.update), n.presets.el, n.rules.el, c.add(c.el('p'), n.name, n.allow, n.deny), n.msg);
  buildRecords();
  buildStats();
}

// buildStats: the query statistics (G4b).
function buildStats() {
  const count = c.t('network.adblock_stats_count');
  const name = c.t('network.adblock_stats_name');
  n.stats = { note: c.el('p', 'muted'), hours: c.table([c.t('network.adblock_stats_hour'), c.t('network.adblock_stats_queries'), c.t('network.adblock_stats_blocked')]),
    asked: c.table([name, count]), blocked: c.table([name, count]), clients: c.table([c.t('network.adblock_stats_client'), count]) };
  const s = n.stats;
  card(c.t('network.adblock_stats_title'), s.note, s.hours.el);
  card(c.t('network.adblock_top_asked'), s.asked.el);
  card(c.t('network.adblock_top_blocked'), s.blocked.el);
  card(c.t('network.adblock_top_clients'), c.el('p', 'muted', c.t('network.adblock_clients_note')), s.clients.el);
}

// meterCell: a cell with a meter of value out of max and its text.
function meterCell(value, max, text) {
  const m = c.el('meter');
  m.min = 0;
  m.max = max;
  m.value = value;
  return c.add(c.el('td'), m, c.el('span', '', ' ' + text));
}

function hourRow(h, most) {
  const q = num(h.queries) ?? 0;
  const share = num(h.blocked_share);
  const when = new Date((num(h.start_ts) ?? 0) * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  return c.add(c.el('tr'), c.el('td', '', when), meterCell(q, most, String(q)),
    share === null ? c.el('td') : meterCell(share, 1, Math.round(share * 100) + ' %'));
}

function fillStats(v) {
  const s = n.stats;
  const hours = list(v.hours).map(obj);
  const most = Math.max(1, ...hours.map((h) => num(h.queries) ?? 0));
  let note = c.t('network.adblock_stats_note');
  if (hours.length === 0) note = c.t('network.adblock_stats_none');
  else if (v.estimated === true) note = c.t('network.adblock_stats_estimated');
  c.bind(s.note, note);
  c.refill(s.hours.body, hours, (h) => hourRow(h, most));
  for (const [t, rows] of [[s.asked, v.top_asked], [s.blocked, v.top_blocked], [s.clients, v.top_clients]]) {
    c.refill(t.body, list(rows).map(obj), (e) => textRow([str(e.key), String(num(e.count) ?? 0)]));
  }
}

// buildRecords: the owner's local names (G4a).
function buildRecords() {
  const r = { name: input('record_name', 253, c.t('network.adblock_record_name_hint')), addr: input('record_addr', 45, c.t('network.adblock_record_addr_hint')),
    add: c.el('button', '', c.t('network.adblock_record_add')), none: c.el('p', 'muted'), msg: c.el('p', 'notice'),
    table: c.table([c.t('network.adblock_rule_name'), c.t('network.adblock_record_addr'), c.t('network.adblock_list_action')]) };
  r.msg.setAttribute('role', 'alert');
  r.add.type = 'button';
  r.add.addEventListener('click', () => abCall('/api/adblock/records', { name: r.name.value.trim(), addr: r.addr.value.trim(), enabled: true }, r.msg, recordError)
    .then((ok) => { if (ok) { r.name.value = ''; r.addr.value = ''; } }));
  n.rec = r;
  card(c.t('network.adblock_records_title'), c.el('p', 'muted', c.t('network.adblock_records_note')), r.table.el, r.none,
    c.add(c.el('p'), r.name, r.addr, r.add), r.msg);
}

function fillRecords(v) {
  const r = n.rec;
  const recs = list(v.records).map(obj).map((x) => ({ name: str(x.name), addr: str(x.addr) }));
  c.refill(r.table.body, recs, (x) => c.add(textRow([x.name, x.addr]),
    actionCell(c.t('network.adblock_remove'), () => abCall('/api/adblock/records', { name: x.name, addr: x.addr, enabled: false }, r.msg, recordError))));
  c.bind(r.none, recs.length ? '' : c.t('network.adblock_records_none'));
}

function recordError(e) {
  if (e.reason === 'full') return 'network.adblock_records_full';
  if (e.field === 'addr') return 'network.adblock_bad_addr';
  return abError(e);
}

// buildAdblockManage: pause, update, the presets and the owner's allow and deny names (N-12b).
function buildAdblockManage() {
  const mk = (text) => { const b = c.el('button', '', text); b.type = 'button'; return b; };
  Object.assign(n, { pause: mk(c.t('network.adblock_pause')), update: mk(c.t('network.adblock_update')), allow: mk(c.t('network.adblock_allow')),
    deny: mk(c.t('network.adblock_deny')), minutes: c.el('input'), name: c.el('input'),
    presets: c.table([c.t('network.adblock_list_name'), c.t('network.adblock_list_terms'), c.t('network.adblock_list_names'), c.t('network.adblock_list_action')]),
    rules: c.table([c.t('network.adblock_rule_name'), c.t('network.adblock_rule_kind'), c.t('network.adblock_list_action')]) });
  n.minutes.name = 'minutes';
  n.minutes.inputMode = 'numeric';
  n.minutes.value = '30';
  n.minutes.maxLength = 4;
  n.name.name = 'rule_name';
  n.name.maxLength = 253;
  n.name.placeholder = c.t('network.adblock_rule_hint');
  n.pause.addEventListener('click', () => abCall('/api/adblock/pause', { minutes: Number(n.minutes.value.trim()) || 0 }));
  n.update.addEventListener('click', () => abCall('/api/adblock/update', {}));
  for (const [b, kind] of [[n.allow, 'allow'], [n.deny, 'deny']]) {
    b.addEventListener('click', () => abCall('/api/adblock/rules', { kind, name: n.name.value.trim(), enabled: true }).then(() => { n.name.value = ''; }));
  }
}

function button(text, fn) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

const actionCell = (text, fn) => c.add(c.el('td'), button(text, fn));

function termsText(l) {
  const terms = { attribution: c.t('network.adblock_terms_attribution'), non_commercial: c.t('network.adblock_terms_non_commercial') }[str(l.terms)];
  return c.t('network.adblock_terms', { licence: str(l.licence), terms: terms || c.t('network.adblock_terms_none') });
}

// listCount: an enabled list's names, marked when the owner switched it off (G4c).
function listCount(l) {
  if (l.enabled !== true) return '';
  const names = String(num(l.names) ?? 0);
  return l.active === true ? names : c.t('network.adblock_list_paused', { names });
}

// presetRow: a preset with enable/disable and, when enabled, the switch that keeps its download.
function presetRow(l) {
  const id = str(l.id);
  const add = l.enabled !== true;
  const buttons = [button(add ? c.t('network.adblock_enable') : c.t('network.adblock_disable'), () => abCall('/api/adblock/lists', { preset: id, enabled: add }))];
  if (!add) {
    const on = l.active !== true;
    buttons.push(button(on ? c.t('network.adblock_list_switch_on') : c.t('network.adblock_list_switch_off'),
      () => abCall('/api/adblock/lists/active', { preset: id, enabled: on })));
  }
  return c.add(textRow([str(l.name), termsText(l), listCount(l)]), c.add(c.el('td'), ...buttons));
}

function fillAdblockManage(v) {
  c.refill(n.presets.body, list(v.lists).map(obj), presetRow);
  const rules = [['allow', c.t('network.adblock_kind_allow')], ['deny', c.t('network.adblock_kind_deny')]]
    .flatMap(([kind, key]) => list(v[kind]).map(str).map((name) => ({ kind, key, name })));
  c.refill(n.rules.body, rules, (r) => c.add(textRow([r.name, r.key]),
    actionCell(c.t('network.adblock_remove'), () => abCall('/api/adblock/rules', { kind: r.kind, name: r.name, enabled: false }))));
}

function adblockState(s) {
  if (s === 'on') return c.t('network.adblock_on');
  if (s === 'paused') return c.t('network.adblock_paused');
  return c.t('network.adblock_off');
}

function adblockNote(code) {
  if (code === 'no_upstream') return c.t('network.adblock_no_upstream');
  if (code === 'listener_error') return c.t('network.adblock_listener_error');
  return '';
}

function fillAdblock(v) {
  const st = str(v.state);
  const today = obj(v.today);
  const q = num(today.queries) ?? 0;
  c.bind(n.state, c.t('network.adblock_state', { state: adblockState(st) }));
  c.bind(n.today, q > 0 ? c.t('network.adblock_today', { blocked: num(today.blocked) ?? 0, queries: q }) : c.t('network.adblock_no_queries'));
  c.bind(n.where, v.listening === true ? c.t('network.adblock_listening') : c.t('network.adblock_not_listening'));
  const lists = num(v.lists_enabled) ?? 0;
  c.bind(n.lists, lists > 0 ? c.t('network.adblock_lists', { n: lists, names: num(v.set_size) ?? 0 }) : c.t('network.adblock_no_lists'));
  c.bind(n.note, adblockNote(str(v.code)));
  c.show(n.on, st === 'off');
  c.show(n.off, st !== 'off');
  fillAdblockManage(v);
  fillRecords(v);
}

async function loadAdblock() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/adblock'));
    if (c === mine && n) fillAdblock(v);
  } catch (e) {
    if (c === mine && n) {
      c.bind(n.state, c.t('network.adblock_unreachable'));
      for (const el of [n.today, n.where, n.lists, n.note]) c.bind(el, '');
      c.show(n.on, false);
      c.show(n.off, false);
    }
  }
}

async function loadStats() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/adblock/stats'));
    if (c === mine && n) fillStats(v);
  } catch (e) {
    if (c === mine && n) c.bind(n.stats.note, c.t('network.adblock_unreachable'));
  }
}

const switchAdblock = (state) => abCall('/api/adblock/state', { state });

function abError(e) {
  if (e.code === 'unavailable') return 'network.adblock_unreachable';
  if (e.code === 'busy') return 'network.adblock_busy';
  if (e.reason === 'full') return 'network.adblock_full';
  if (e.field === 'name') return 'network.adblock_bad_name';
  if (e.field === 'minutes') return 'network.adblock_bad_minutes';
  return e.key || 'error.unreachable';
}

// abCall posts body to path; the outcome goes to msg, a refusal named by refuse; true: applied.
async function abCall(path, body, msg = n.msg, refuse = abError) {
  const mine = c;
  let ok = false;
  c.say(msg, '');
  try {
    await c.post(path, body);
    ok = c === mine && n !== null;
    if (ok) c.say(msg, 'network.adblock_done');
  } catch (e) {
    if (c === mine && n) c.say(msg, refuse(e));
  }
  if (c === mine && n) await Promise.all([loadAdblock(), loadStats()]);
  return ok;
}

export default {
  id: 'adblock',
  mount(ctx) {
    c = ctx;
    build();
    loadAdblock();
    loadStats();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
