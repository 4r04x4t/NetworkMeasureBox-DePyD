// The box's maintenance (package G6), at /maintenance, owner only. GET /api/system/maintenance
// gives the audit the root helper publishes (NMB services, disk, time sync, DNS, kernel tuning
// with its backup, drivers report). POST …/audit asks for a new audit; …/restart {unit, confirm}
// restarts one NMB service of the fixed list; …/sysctl {values ["key=value"], confirm} applies
// kernel tuning from the allow-list (the first values are kept); …/sysctl_revert {confirm} puts
// them back. Every value is shown as text; states are data.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const arr = (v) => (Array.isArray(v) ? v : []);
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);

const HELPER = { missing: 'maint.helper_missing', stale: 'maint.helper_stale' };
const ACTIVE = { active: 'maint.svc_active', failed: 'maint.svc_failed', inactive: 'maint.svc_inactive', activating: 'maint.svc_activating' };
const SYNC = { yes: 'maint.sync_yes', no: 'maint.sync_no' };
const DNS = { ok: 'maint.dns_ok', failed: 'maint.dns_failed' };
const RESULT = { bad_request: 'maint.r_bad_request', no_backup: 'maint.r_no_backup', write_failed: 'maint.r_write_failed',
  restart_failed: 'maint.r_restart_failed', backup_failed: 'maint.r_backup_failed' };

function button(key, fn) {
  const b = c.el('button');
  c.say(b, key);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

function card(titleKey, ...kids) {
  const h = c.el('h2');
  c.say(h, titleKey);
  return c.add(c.el('section', 'card'), h, ...kids);
}

function build() {
  const w = { helper: c.el('p', 'notice'), checked: c.el('p', 'muted'), msg: c.el('p', 'notice'), last: c.el('p', 'muted'),
    services: c.el('div'), health: c.el('div'), tuning: c.el('div'), backup: c.el('p', 'muted'), values: c.el('textarea'),
    firmware: c.el('div'), unbound: c.el('div'), v: {} };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.values.rows = 8;
  w.values.name = 'values';
  w.values.spellcheck = false;
  c.add(c.root, c.el('h1', '', c.t('page.maint.title')));
  c.add(c.root, card('maint.audit_title', w.helper, w.checked, w.last, button('maint.audit', audit), w.msg));
  c.add(c.root, card('maint.services_title', c.el('p', 'muted', c.t('maint.services_hint')), w.services));
  c.add(c.root, card('maint.health_title', w.health));
  c.add(c.root, card('maint.tuning_title', c.el('p', 'muted', c.t('maint.tuning_hint')), w.tuning, w.backup,
    c.add(c.el('label', '', c.t('maint.tuning_values')), w.values),
    button('maint.tuning_proposed', propose), button('maint.tuning_apply', apply), button('maint.tuning_revert', revert)));
  c.add(c.root, card('maint.drivers_title', c.el('p', 'muted', c.t('maint.drivers_hint')), w.firmware, w.unbound));
}

function row(label, value) {
  return c.add(c.el('div', 'kv'), c.el('span', 'muted', label), c.el('span', '', value));
}

// rowKey is a row whose value is a text key (a state of the data).
function rowKey(label, key) {
  const v = c.el('span');
  c.say(v, key);
  return c.add(c.el('div', 'kv'), c.el('span', 'muted', label), v);
}

function when(t) {
  return new Date(t * 1000).toLocaleString();
}

function clear(el) {
  while (el.firstChild) el.removeChild(el.firstChild);
}

function fillServices(list) {
  const w = n.w;
  clear(w.services);
  for (const s of arr(list).map(obj)) {
    const unit = str(s.unit);
    const r = rowKey(unit, s.loaded === true ? ACTIVE[str(s.active)] || 'maint.svc_other' : 'maint.svc_missing');
    if (s.loaded === true && arr(n.w.v.units).includes(unit)) c.add(r, button('maint.restart', () => restart(unit)));
    c.add(w.services, r);
  }
}

function fillHealth(v) {
  const w = n.w;
  clear(w.health);
  for (const d of arr(v.disks).map(obj)) {
    const free = String(num(d.free_pct) ?? '') + ' % · ' + String(num(d.free_mib) ?? '') + ' MiB';
    c.add(w.health, row(c.t('maint.disk') + ' ' + str(d.path), d.read_only === true ? c.t('maint.disk_readonly') : free));
  }
  c.add(w.health, rowKey(c.t('maint.time_sync'), SYNC[str(v.time_sync)] || 'maint.unknown'));
  c.add(w.health, rowKey(c.t('maint.dns'), DNS[str(v.dns)] || 'maint.unknown'));
}

function fillTuning(v) {
  const w = n.w;
  const t = obj(v.sysctl);
  const cur = obj(t.current);
  const back = obj(t.backup);
  clear(w.tuning);
  for (const k of arr(v.keys).map(str)) {
    if (k in cur) c.add(w.tuning, row(k, str(cur[k])));
  }
  const kept = Object.keys(back).length;
  c.bind(w.backup, kept > 0 ? c.t('maint.backup_kept') + ' ' + String(kept) : c.t('maint.backup_none'));
}

function fillDrivers(v) {
  const w = n.w;
  const d = obj(v.drivers);
  clear(w.firmware);
  clear(w.unbound);
  const fw = arr(d.missing_firmware).map(str);
  c.add(w.firmware, c.el('p', '', fw.length ? c.t('maint.fw_missing') : c.t('maint.fw_none')));
  for (const f of fw) c.add(w.firmware, c.el('code', '', f), c.el('br'));
  const ub = arr(d.unbound).map(obj);
  c.add(w.unbound, c.el('p', '', ub.length ? c.t('maint.unbound') : c.t('maint.unbound_none')));
  for (const u of ub) c.add(w.unbound, row(str(u.bus) + ' ' + str(u.name), str(u.modalias)));
}

function fill(v) {
  const w = n.w;
  w.v = v;
  c.say(w.helper, HELPER[str(v.helper)] || '');
  const at = num(v.checked);
  clear(w.checked);
  if (at) c.add(w.checked, c.el('span', '', c.t('maint.checked')), c.el('span', '', ' '), c.el('time', '', when(at)));
  const res = str(v.last_result);
  clear(w.last);
  if (res) {
    const out = c.el('span');
    c.say(out, res === 'done' ? 'maint.r_done' : RESULT[str(v.reason)] || 'maint.r_failed');
    c.add(w.last, c.el('span', '', c.t('maint.last')), c.el('code', '', ' ' + str(v.last_action) + ' '), out);
  }
  fillServices(v.services);
  fillHealth(v);
  fillTuning(v);
  fillDrivers(v);
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/system/maintenance'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'maint.unreachable');
  }
}

async function post(path, body) {
  const mine = c;
  c.say(n.w.msg, '');
  try {
    await c.post('/api/system/maintenance' + path, body);
    if (c === mine && n) {
      c.say(n.w.msg, 'maint.sent');
      load();
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.code === 'unavailable' ? 'maint.helper_missing' : e.key || 'error.unreachable');
  }
}

const audit = () => post('/audit', {});

function restart(unit) {
  if (window.confirm(c.t('maint.restart_confirm') + ' ' + unit)) post('/restart', { unit, confirm: 'YES' });
}

function propose() {
  const p = obj(n.w.v.proposed);
  n.w.values.value = Object.keys(p).sort().map((k) => k + '=' + str(p[k])).join('\n');
}

function apply() {
  const values = n.w.values.value.split('\n').map((s) => s.trim()).filter((s) => s.length > 0);
  if (values.length && window.confirm(c.t('maint.tuning_confirm'))) post('/sysctl', { values, confirm: 'YES' });
}

function revert() {
  if (window.confirm(c.t('maint.revert_confirm'))) post('/sysctl_revert', { confirm: 'YES' });
}

export default {
  id: 'maint',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {
    if (n) load();
  },
  unmount() {
    c = null;
    n = null;
  },
};
