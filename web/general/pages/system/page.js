// The owner's system actions of the general build (package G1), at /system. A reboot and a
// restart of NMB's services (each after a confirmation and the owner's password), and three
// read-only views the root helper fills on request: tasks, the journal, OS package updates.
// GET /api/system/actions|tasks|syslog|updates read; POST /api/system/reboot,
// /api/system/restart-services, /api/system/tasks, /api/system/syslog, /api/system/updates/check
// ask. Every value is text; states are words, never shown text.

let c = null;
let n = null;

// A read-only request waits for the helper's result with its id; each status update looks again.
const WAIT_UPDATES = 40;

function select(values) {
  const s = c.el('select');
  for (const v of values) {
    const o = c.el('option', '', v);
    o.value = v;
    s.append(o);
  }
  return s;
}

function build() {
  const w = { helper: c.el('p', 'notice'), msg: c.el('p', 'notice'), unit: select(['all']), pw: c.passwordInput(),
    sure: c.el('input'), tasks: c.el('div'), log: c.el('div'), upd: c.el('div'), logUnit: select(['system']),
    tasksAt: c.el('p', 'muted'), logAt: c.el('p', 'muted'), updAt: c.el('p', 'muted') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.sure.type = 'checkbox';
  c.add(c.root, c.el('h1', '', c.t('page.system.title')), w.helper);
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('system.power')), c.el('p', 'muted', c.t('system.power_hint')),
    c.add(c.el('div', 'login'), c.add(c.el('label', '', c.t('common.service')), w.unit),
      c.add(c.el('label', ''), w.sure, c.el('span', '', c.t('system.sure'))),
      c.add(c.el('label', '', c.t('common.password_')), w.pw),
      c.button(c.t('system.restart'), () => act('restart')), c.button(c.t('system.reboot'), () => act('reboot'))), w.msg));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('system.tasks')), c.el('p', 'muted', c.t('system.tasks_hint')),
    c.button(c.t('system.refresh'), () => ask('tasks', '/api/system/tasks', {})), w.tasksAt, w.tasks));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('system.journal')), c.el('p', 'muted', c.t('system.journal_hint')),
    c.add(c.el('label', '', c.t('system.source')), w.logUnit),
    c.button(c.t('system.refresh'), () => ask('syslog', '/api/system/syslog', { unit: w.logUnit.value })), w.logAt, w.log));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('system.updates')), c.el('p', 'muted', c.t('system.updates_hint')),
    c.button(c.t('system.check'), () => ask('updates', '/api/system/updates/check', {})), w.updAt, w.upd));
}

const stamp = (sec) => new Date(sec * 1000).toLocaleString();

function when(sec) {
  if (!sec) return c.t('system.none_yet');
  return [c.t('system.as_of'), stamp(sec)].join(' ');
}

function table(head, rows) {
  const t = c.el('table');
  const hr = c.el('tr');
  for (const h of head) hr.append(c.el('th', '', h));
  t.append(hr);
  for (const r of rows) {
    const tr = c.el('tr');
    for (const v of r) tr.append(c.el('td', '', v));
    t.append(tr);
  }
  return t;
}

function fillTasks(v) {
  const r = c.obj(v.result);
  c.bind(n.w.tasksAt, when(c.num(r.done)));
  n.w.tasks.replaceChildren(table([c.t('system.pid'), c.t('common.box.name'), c.t('system.user'), c.t('system.memory'), c.t('system.cpu')],
    c.arr(r.tasks).map((x) => [String(c.num(x.pid) ?? ''), c.str(x.name), c.str(x.user) || String(c.num(x.uid) ?? ''),
      String(Math.round((c.num(x.rss_kb) || 0) / 1024)) + ' MiB', String(c.num(x.cpu_s) ?? '') + ' s'])));
}

function fillLog(v) {
  const r = c.obj(v.result);
  c.bind(n.w.logAt, [when(c.num(r.done)), c.str(r.unit)].filter(Boolean).join(' · '));
  n.w.log.replaceChildren(table([c.t('system.time'), c.t('common.service'), c.t('system.message')],
    c.arr(r.journal).map((x) => [new Date((c.num(x.time_us) || 0) / 1000).toLocaleString(), c.str(x.unit), c.str(x.message)])));
}

function fillUpd(v) {
  const r = c.obj(v.result);
  const u = c.obj(r.updates);
  c.bind(n.w.updAt, when(c.num(r.done)));
  const lines = [];
  if (r.outcome === 'failed') lines.push(c.t('system.check_failed'));
  else if (u.manager === 'none') lines.push(c.t('system.no_manager'));
  else if (u.manager) {
    lines.push(c.t('system.manager') + ' ' + c.str(u.manager));
    if (c.num(u.count) !== null) lines.push(c.t('system.count') + ' ' + String(u.count));
    if (c.str(u.version)) lines.push(c.t('system.version') + ' ' + c.str(u.version));
    if (c.str(u.cached)) lines.push(c.t('system.cached') + ' ' + c.str(u.cached));
    if (u.staged === true) lines.push(c.t('system.staged'));
  }
  n.w.upd.replaceChildren(...lines.map((l) => c.el('p', '', l)), ...arr(u.packages).map((p) => c.el('p', 'muted', c.str(p))));
}

const FILL = { tasks: fillTasks, syslog: fillLog, updates: fillUpd };

async function load(which) {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/system/' + which));
    if (c === mine && n) FILL[which](v);
    return v;
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'system.unreachable');
    return {};
  }
}

async function loadState() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/system/actions'));
    if (c !== mine || !n) return;
    c.bind(n.w.helper, c.str(v.helper) === 'missing' ? c.t('system.helper_missing') : '');
    if (n.w.unit.options.length === 1) for (const u of c.arr(v.units)) n.w.unit.append(Object.assign(c.el('option', '', c.str(u)), { value: c.str(u) }));
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'system.unreachable');
  }
}

function errKey(e) {
  if (e.code === 'unavailable') return 'system.helper_missing';
  return e.key || 'error.unreachable';
}

// ask sends a read-only request; update() then looks for the helper's result with that id.
async function ask(which, path, body) {
  const mine = c;
  c.say(n.w.msg, '');
  try {
    const id = c.str(c.obj(await c.post(path, body)).id);
    if (c === mine && n && id) n.wait[which] = { id, left: WAIT_UPDATES };
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, errKey(e));
  }
}

async function poll() {
  for (const which of Object.keys(n.wait)) {
    const p = n.wait[which];
    const got = c.str(c.obj((await load(which)).result).id) === p.id;
    if (!n) return;
    if (got) delete n.wait[which];
    else if (--p.left <= 0) {
      delete n.wait[which];
      c.say(n.w.msg, 'common.no_answer');
    }
  }
}

async function act(what) {
  const w = n.w;
  const mine = c;
  if (!w.sure.checked) {
    c.say(w.msg, 'system.confirm_first');
    return;
  }
  const body = what === 'reboot' ? { confirm: 'reboot', current_password: w.pw.value }
    : { unit: w.unit.value, confirm: 'restart', current_password: w.pw.value };
  w.pw.value = '';
  w.sure.checked = false;
  try {
    await c.post(what === 'reboot' ? '/api/system/reboot' : '/api/system/restart-services', body);
    if (c === mine && n) c.say(w.msg, what === 'reboot' ? 'system.rebooting' : 'system.restarting');
  } catch (e) {
    if (c === mine && n) c.say(w.msg, errKey(e));
  }
}

export default {
  id: 'system',
  mount(ctx) {
    c = ctx;
    n = { wait: {} };
    build();
    loadState();
    for (const u of ['nmbd.service', 'nmb-netd.service', 'nmb-bot.service', 'nmb-adblock.service', 'nmb-ookla.service', 'nmb-wg.service']) {
      n.w.logUnit.append(Object.assign(c.el('option', '', u), { value: u }));
    }
    for (const k of Object.keys(FILL)) load(k);
  },
  update() {
    if (n) poll();
  },
  unmount() {
    c = null;
    n = null;
  },
};
