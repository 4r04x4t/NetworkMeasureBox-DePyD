// The box's maintenance (package G6), at /maintenance, owner only. GET /api/system/maintenance
// gives the audit the root helper publishes (NMB services, disk, time sync, DNS, kernel tuning
// with its backup, drivers report). POST …/audit asks for a new audit; …/restart {unit, confirm}
// restarts one NMB service of the fixed list; …/sysctl {values ["key=value"], confirm} applies
// kernel tuning from the allow-list (the first values are kept); …/sysctl_revert {confirm} puts
// them back. Every value is shown as text; states are data.
// Self-heal (package HEAL slice 3): the view's audit (the self test's lines), the settings files
// with their state and a restore from the helper's good copy (…/settings_restore {file,
// confirm}), the automatic restart (…/auto {on, failures, minutes, confirm}; off by default),
// the last switch back to the previous nmbd and the helper's last heal steps.

let c = null;
let n = null;

const HELPER = { missing: 'maint.helper_missing', stale: 'maint.helper_stale' };
const ACTIVE = { active: 'maint.svc_active', failed: 'maint.svc_failed', inactive: 'code.svc.stopped', activating: 'maint.svc_activating' };
const SYNC = { yes: 'maint.sync_yes', no: 'maint.sync_no' };
const DNS = { ok: 'maint.dns_ok', failed: 'maint.dns_failed' };
const RESULT = { bad_request: 'maint.r_bad_request', no_backup: 'maint.r_no_backup', write_failed: 'maint.r_write_failed',
  restart_failed: 'maint.r_restart_failed', backup_failed: 'maint.r_backup_failed', not_broken: 'maint.r_not_broken',
  no_good_copy: 'maint.r_no_good_copy', restore_failed: 'maint.r_restore_failed', no_previous: 'maint.r_no_previous',
  rollback_failed: 'maint.r_rollback_failed', daily_limit: 'maint.r_daily_limit' };
const VERDICT = { PASS: 'maint.v_pass', WARN: 'maint.v_warn', FAIL: 'maint.v_fail', SKIP: 'maint.v_skip' };
const FILESTATE = { ok: 'maint.file_ok', broken: 'maint.file_broken', missing: 'maint.file_missing' };
const ROLLBACK = { done: 'maint.roll_done', failed: 'maint.roll_failed', no_previous: 'maint.roll_no_previous' };
const BY = { web: 'code.trigger.web', bot: 'maint.by_bot', auto: 'common.opt_auto' };

function build() {
  const w = { helper: c.el('p', 'notice'), checked: c.el('p', 'muted'), msg: c.el('p', 'notice'), last: c.el('p', 'muted'),
    services: c.el('div'), health: c.el('div'), tuning: c.el('div'), backup: c.el('p', 'muted'), values: c.el('textarea'),
    firmware: c.el('div'), unbound: c.el('div'), audit: c.el('div'), files: c.el('div'), roll: c.el('p', 'muted'),
    history: c.el('div'), autoOn: c.el('input'), autoN: c.el('input'), autoM: c.el('input'), v: {} };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.values.rows = 8;
  w.values.name = 'values';
  w.values.spellcheck = false;
  c.add(c.root, c.el('h1', '', c.t('page.maint.title')));
  c.add(c.root, c.keyCard('maint.audit_title', w.helper, w.checked, w.last, c.keyButton('maint.audit', audit), w.msg));
  c.add(c.root, c.keyCard('maint.services_title', c.el('p', 'muted', c.t('maint.services_hint')), w.services));
  c.add(c.root, c.keyCard('maint.health_title', w.health));
  c.add(c.root, c.keyCard('maint.tuning_title', c.el('p', 'muted', c.t('maint.tuning_hint')), w.tuning, w.backup,
    c.add(c.el('label', '', c.t('maint.tuning_values')), w.values),
    c.keyButton('maint.tuning_proposed', propose), c.keyButton('maint.tuning_apply', apply), c.keyButton('maint.tuning_revert', revert)));
  w.autoOn.type = 'checkbox';
  for (const [i, lo, hi] of [[w.autoN, 2, 10], [w.autoM, 5, 1440]]) {
    i.type = 'number';
    i.min = String(lo);
    i.max = String(hi);
  }
  c.add(c.root, c.keyCard('maint.heal_title', c.el('p', 'muted', c.t('maint.heal_hint')), w.audit));
  c.add(c.root, c.keyCard('maint.files_title', c.el('p', 'muted', c.t('maint.files_hint')), w.files, w.roll));
  c.add(c.root, c.keyCard('maint.auto_title', c.el('p', 'muted', c.t('maint.auto_hint')),
    c.add(c.el('label'), w.autoOn, c.el('span', '', ' ' + c.t('maint.auto_on'))),
    c.add(c.el('label', '', c.t('maint.auto_failures')), w.autoN), c.add(c.el('label', '', c.t('maint.auto_minutes')), w.autoM),
    c.keyButton('common.dd_save', saveAuto)));
  c.add(c.root, c.keyCard('maint.history_title', w.history));
  c.add(c.root, c.keyCard('maint.drivers_title', c.el('p', 'muted', c.t('maint.drivers_hint')), w.firmware, w.unbound));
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

function fillServices(list) {
  const w = n.w;
  c.clear(w.services);
  for (const s of c.arr(list).map(c.obj)) {
    const unit = c.str(s.unit);
    const r = rowKey(unit, s.loaded === true ? ACTIVE[c.str(s.active)] || 'maint.svc_other' : 'common.svc_missing');
    if (s.loaded === true && c.arr(n.w.v.units).includes(unit)) c.add(r, c.keyButton('maint.restart', () => restart(unit)));
    c.add(w.services, r);
  }
}

function fillHealth(v) {
  const w = n.w;
  c.clear(w.health);
  for (const d of c.arr(v.disks).map(c.obj)) {
    const free = String(c.num(d.free_pct) ?? '') + ' % · ' + String(c.num(d.free_mib) ?? '') + ' MiB';
    c.add(w.health, c.kvRow(c.t('maint.disk') + ' ' + c.str(d.path), d.read_only === true ? c.t('maint.disk_readonly') : free));
  }
  c.add(w.health, rowKey(c.t('maint.time_sync'), SYNC[c.str(v.time_sync)] || 'ovpn.unknown'));
  c.add(w.health, rowKey(c.t('maint.dns'), DNS[c.str(v.dns)] || 'ovpn.unknown'));
}

function fillTuning(v) {
  const w = n.w;
  const t = c.obj(v.sysctl);
  const cur = c.obj(t.current);
  const back = c.obj(t.backup);
  c.clear(w.tuning);
  for (const k of c.arr(v.keys).map(c.str)) {
    if (k in cur) c.add(w.tuning, c.kvRow(k, c.str(cur[k])));
  }
  const kept = Object.keys(back).length;
  c.bind(w.backup, kept > 0 ? c.t('maint.backup_kept') + ' ' + String(kept) : c.t('maint.backup_none'));
}

function fillDrivers(v) {
  const w = n.w;
  const d = c.obj(v.drivers);
  c.clear(w.firmware);
  c.clear(w.unbound);
  const fw = c.arr(d.missing_firmware).map(c.str);
  c.add(w.firmware, c.el('p', '', fw.length ? c.t('maint.fw_missing') : c.t('maint.fw_none')));
  for (const f of fw) c.add(w.firmware, c.el('code', '', f), c.el('br'));
  const ub = c.arr(d.unbound).map(c.obj);
  c.add(w.unbound, c.el('p', '', ub.length ? c.t('maint.unbound') : c.t('maint.unbound_none')));
  for (const u of ub) c.add(w.unbound, c.kvRow(c.str(u.bus) + ' ' + c.str(u.name), c.str(u.modalias)));
}

function fillAudit(v) {
  const w = n.w;
  c.clear(w.audit);
  for (const l of c.arr(v.audit).map(c.obj)) {
    const r = rowKey(c.str(l.name), VERDICT[c.str(l.verdict)] || 'ovpn.unknown');
    c.add(r, c.el('code', 'muted', ' ' + c.str(l.detail)));
    c.add(w.audit, r);
  }
}

function fillHeal(v) {
  const w = n.w;
  const h = c.obj(v.heal);
  c.clear(w.files);
  for (const f of c.arr(h.settings).map(c.obj)) {
    const file = c.str(f.file);
    const r = rowKey(file, FILESTATE[c.str(f.state)] || 'ovpn.unknown');
    if (f.good === true && c.num(f.good_at)) c.add(r, c.el('span', 'muted', ' ' + c.t('maint.good_at') + ' '), c.el('time', '', when(c.num(f.good_at))));
    if (c.str(f.state) === 'broken' && f.good === true && c.arr(v.files).includes(file)) c.add(r, c.keyButton('maint.restore', () => restore(file)));
    c.add(w.files, r);
  }
  c.say(w.roll, ROLLBACK[c.str(h.rollback)] || '');
  const p = c.obj(h.policy);
  w.autoOn.checked = p.on === true;
  w.autoN.value = String(c.num(p.failures) ?? 3);
  w.autoM.value = String(c.num(p.minutes) ?? 10);
  c.clear(w.history);
  const hist = c.arr(h.history).map(c.obj);
  if (!hist.length) c.add(w.history, c.el('p', 'muted', c.t('maint.history_none')));
  for (const e of hist.reverse()) {
    const r = c.el('div', 'kv');
    const res = c.el('span');
    c.say(res, c.str(e.result) === 'done' ? 'maint.r_done' : RESULT[c.str(e.reason)] || 'maint.r_failed');
    const by = c.el('span', 'muted');
    c.say(by, BY[c.str(e.by)] || 'ovpn.unknown');
    c.add(r, c.el('time', 'muted', c.num(e.at) ? when(c.num(e.at)) : ''), c.el('code', '', ' ' + c.t('maint.tier') + ' ' + String(c.num(e.tier) ?? '') + ' ' +
      c.str(e.action) + ' ' + c.str(e.target) + ' '), res, c.el('span', '', ' · '), by);
    c.add(w.history, r);
  }
}

function fill(v) {
  const w = n.w;
  w.v = v;
  c.say(w.helper, HELPER[c.str(v.helper)] || '');
  const at = c.num(v.checked);
  c.clear(w.checked);
  if (at) c.add(w.checked, c.el('span', '', c.t('maint.checked')), c.el('span', '', ' '), c.el('time', '', when(at)));
  const res = c.str(v.last_result);
  c.clear(w.last);
  if (res) {
    const out = c.el('span');
    c.say(out, res === 'done' ? 'maint.r_done' : RESULT[c.str(v.reason)] || 'maint.r_failed');
    c.add(w.last, c.el('span', '', c.t('maint.last')), c.el('code', '', ' ' + c.str(v.last_action) + ' '), out);
  }
  fillServices(v.services);
  fillHealth(v);
  fillTuning(v);
  fillDrivers(v);
  fillAudit(v);
  fillHeal(v);
}

async function load() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/system/maintenance'));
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

function restore(file) {
  if (window.confirm(c.t('maint.restore_confirm') + ' ' + file)) post('/settings_restore', { file, confirm: 'YES' });
}

function saveAuto() {
  const w = n.w;
  const failures = Number(w.autoN.value);
  const minutes = Number(w.autoM.value);
  if (!Number.isInteger(failures) || !Number.isInteger(minutes)) {
    c.say(w.msg, 'maint.auto_bad');
    return;
  }
  if (window.confirm(c.t('maint.auto_confirm'))) post('/auto', { on: w.autoOn.checked, failures, minutes, confirm: 'YES' });
}

function propose() {
  const p = c.obj(n.w.v.proposed);
  n.w.values.value = Object.keys(p).sort().map((k) => k + '=' + c.str(p[k])).join('\n');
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
