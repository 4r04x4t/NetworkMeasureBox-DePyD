// The owner's remote shell switch of the general build (brief P-16), at /remote-shell. GET
// /api/system/remote-shell gives the state the root helper publishes (running, keys only, the
// number of accounts with a key, a pending change); POST /api/system/remote-shell {enabled,
// keys_only, current_password} asks for a change; POST /api/system/remote-shell/confirm {id}
// keeps a change that removed a way in (otherwise it goes back by itself). Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : null);

function check(name) {
  const i = c.el('input');
  i.type = 'checkbox';
  i.name = name;
  return i;
}

function build() {
  const w = { state: c.el('p'), keys: c.el('p'), accts: c.el('p', 'muted'), nets: c.el('p', 'muted', c.t('shellsw.networks')),
    helper: c.el('p', 'notice'), warn: c.el('p', 'notice'), msg: c.el('p', 'notice'), pending: c.el('div'), left: c.el('p', 'notice'),
    enabled: check('enabled'), keysOnly: check('keys_only'), pw: c.el('input'),
    apply: c.el('button', '', c.t('shellsw.apply')), confirm: c.el('button', '', c.t('shellsw.confirm')), v: {} };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.pw.type = 'password';
  w.pw.name = 'current_password';
  w.pw.maxLength = 128;
  w.pw.autocomplete = 'current-password';
  for (const b of [w.apply, w.confirm]) b.type = 'button';
  w.apply.addEventListener('click', () => apply());
  w.confirm.addEventListener('click', () => confirm());
  c.add(w.pending, w.left, w.confirm);
  c.show(w.pending, false);
  const form = c.add(c.el('div', 'login'),
    c.add(c.el('label', ''), w.enabled, c.el('span', '', c.t('shellsw.enabled'))),
    c.add(c.el('label', ''), w.keysOnly, c.el('span', '', c.t('shellsw.keys_only'))),
    c.add(c.el('label', '', c.t('shellsw.password')), w.pw), w.apply);
  c.add(c.root, c.el('h1', '', c.t('page.shellsw.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('shellsw.title')), w.helper, w.state, w.keys, w.accts, w.nets, w.warn,
    w.pending, form, w.msg));
}

function fill(v) {
  const w = n.w;
  w.v = v;
  const helper = str(v.helper);
  c.bind(w.helper, helper === 'missing' ? c.t('shellsw.helper_missing') : helper === 'stale' ? c.t('shellsw.helper_stale') : '');
  c.bind(w.state, v.running === true ? c.t('shellsw.running') : c.t('shellsw.stopped'));
  c.bind(w.keys, v.keys_only === true ? c.t('shellsw.keys_only_on') : c.t('shellsw.keys_only_off'));
  c.bind(w.accts, c.t('shellsw.accounts') + ' ' + String(num(v.accounts_with_keys) || 0));
  c.bind(w.warn, v.running === true && v.keys_only !== true ? c.t('shellsw.passwords_warning') : '');
  w.enabled.checked = v.running === true;
  w.keysOnly.checked = v.keys_only === true;
  w.keysOnly.disabled = !(num(v.accounts_with_keys) > 0);
  tickPending();
  const last = str(v.last_result);
  if (last === 'refused' || last === 'sshd_rejected' || last === 'failed' || last === 'reverted') c.say(w.msg, resultKey(last, str(v.reason)));
}

function resultKey(last, reason) {
  if (last === 'sshd_rejected') return 'shellsw.rejected';
  if (last === 'reverted') return 'shellsw.reverted';
  if (reason === 'no_key') return 'shellsw.no_key';
  if (reason === 'no_unit') return 'shellsw.no_unit';
  return 'shellsw.failed';
}

function tickPending() {
  const w = n.w;
  const until = num(w.v.pending_until);
  const left = until ? Math.max(0, Math.round(until - Date.now() / 1000)) : 0;
  c.show(w.pending, Boolean(str(w.v.pending_id)) && left > 0);
  c.bind(w.left, c.t('shellsw.pending') + ' ' + String(left) + ' s');
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/system/remote-shell'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'shellsw.unreachable');
  }
}

function errKey(e) {
  switch (e.reason) {
    case 'over_ssh': return 'shellsw.over_ssh';
    case 'no_key': return 'shellsw.no_key';
    case 'no_pending': return 'shellsw.no_pending';
    default: return e.code === 'unavailable' ? 'shellsw.helper_missing' : e.key || 'error.unreachable';
  }
}

async function post(path, body) {
  const mine = c;
  c.say(n.w.msg, '');
  try {
    await c.post(path, body);
    if (c === mine && n) {
      c.say(n.w.msg, 'shellsw.sent');
      load();
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, errKey(e));
  }
}

function apply() {
  const w = n.w;
  const body = { enabled: w.enabled.checked, keys_only: w.keysOnly.checked, current_password: w.pw.value };
  w.pw.value = '';
  return post('/api/system/remote-shell', body);
}

const confirm = () => post('/api/system/remote-shell/confirm', { id: str(n.w.v.pending_id) });

export default {
  id: 'shellsw',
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
