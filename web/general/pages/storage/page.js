// The box's storage (package HEAL-STORE), at /system/storage, owner only. GET /api/system/storage
// gives the disk of nmbd's state folder, the size of its stores and the stored [storage]
// settings (null: the default holds; they are changed on the settings page). POST …/cleanup
// {confirm} deletes old rows of the history database now; it removes no file. States are data.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const arr = (v) => (Array.isArray(v) ? v : []);
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);

const STORE = { history: 'storage.store_history', state: 'storage.store_state' };
const RESULT = { done: 'storage.cleanup_done', clock_not_synced: 'storage.cleanup_not_synced' };

function card(titleKey, ...kids) {
  const h = c.el('h2');
  c.say(h, titleKey);
  return c.add(c.el('section', 'card'), h, ...kids);
}

function build() {
  const w = { disk: c.el('div'), stores: c.el('div'), settings: c.el('div'), msg: c.el('p', 'notice'), btn: c.el('button') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.btn.type = 'button';
  c.say(w.btn, 'storage.cleanup');
  w.btn.addEventListener('click', cleanup);
  const link = c.el('a', '', c.t('storage.settings_link'));
  link.href = '/speed/settings';
  c.add(c.root, c.el('h1', '', c.t('page.storage.title')));
  c.add(c.root, card('storage.disk_title', w.disk));
  c.add(c.root, card('storage.stores_title', w.stores));
  c.add(c.root, card('storage.settings_title', w.settings, c.add(c.el('p', 'muted'), link)));
  c.add(c.root, card('storage.cleanup_title', c.el('p', 'muted', c.t('storage.cleanup_hint')), w.btn, w.msg));
}

function clear(el) {
  while (el.firstChild) el.removeChild(el.firstChild);
}

function mib(b) {
  const v = num(b);
  return v === null ? c.t('common.not_known') : (v / 1048576).toFixed(1) + ' MiB';
}

function row(label, value) {
  return c.add(c.el('div', 'kv'), c.el('span', 'muted', label), c.el('span', '', value));
}

// rowKey is a row whose label is a text key of the data.
function rowKey(key, value) {
  const l = c.el('span', 'muted');
  c.say(l, key);
  return c.add(c.el('div', 'kv'), l, c.el('span', '', value));
}

function setting(label, v, unit) {
  if (v === null || v === undefined) return row(label, c.t('storage.default'));
  if (v === true || v === false) return row(label, v ? c.t('storage.on') : c.t('storage.off'));
  return row(label, String(num(v) ?? '') + unit);
}

function fill(v) {
  const w = n.w;
  const d = v.disk ? obj(v.disk) : null;
  clear(w.disk);
  if (!d) c.add(w.disk, c.el('p', 'muted', c.t('common.not_known')));
  else c.add(w.disk, row(c.t('storage.total'), mib(d.total_bytes)), row(c.t('storage.used'), mib(d.used_bytes)),
    row(c.t('storage.free'), mib(d.free_bytes)));
  clear(w.stores);
  for (const s of arr(v.stores).map(obj)) c.add(w.stores, rowKey(STORE[str(s.name)] || 'common.not_known', mib(s.bytes)));
  const s = obj(v.settings);
  clear(w.settings);
  c.add(w.settings, setting(c.t('storage.auto_cleanup'), s.auto_cleanup, ''), setting(c.t('storage.keep_days'), s.keep_days, ''),
    setting(c.t('storage.min_free_mb'), s.min_free_mb, ' MB'));
  w.btn.disabled = v.cleanup !== true;
  if (v.cleanup !== true) c.say(w.msg, 'storage.cleanup_none');
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/system/storage'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'storage.unreachable');
  }
}

async function cleanup() {
  if (!window.confirm(c.t('storage.cleanup_confirm'))) return;
  const mine = c;
  c.say(n.w.msg, '');
  n.w.btn.disabled = true;
  try {
    const a = obj(await c.post('/api/system/storage/cleanup', { confirm: 'YES' }));
    if (c !== mine || !n) return;
    const rows = Object.values(obj(a.deleted)).map(num).reduce((s, x) => s + (x || 0), 0);
    c.say(n.w.msg, RESULT[str(a.result)] || 'storage.cleanup_failed', { n: rows });
    fill(obj(a.view));
  } catch (e) {
    if (c === mine && n) {
      c.say(n.w.msg, e.code === 'unavailable' ? 'storage.cleanup_failed' : e.key || 'error.unreachable');
      n.w.btn.disabled = false;
    }
  }
}

export default {
  id: 'storage',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
