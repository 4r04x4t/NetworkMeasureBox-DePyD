// The forward proxy page of the general build (brief N-11p), at /proxy. GET /api/proxy gives the
// state and counters (never a target, never the password); POST /api/proxy/settings {enabled,
// username, password, port, ports, current_password} changes it (an empty password keeps the
// stored one). CONNECT only, on the owner's networks only. Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const num = (v) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);
const list = (v) => (Array.isArray(v) ? v : []);

function input(name, max, type) {
  const i = c.el('input');
  i.name = name;
  i.maxLength = max;
  i.autocomplete = type === 'password' ? 'new-password' : 'off';
  if (type) i.type = type;
  return i;
}

function build() {
  const w = { state: c.el('p'), facts: c.el('p', 'muted'), counts: c.el('p', 'muted'), warn: c.el('p', 'notice', c.t('proxy.tls_warning')),
    msg: c.el('p', 'notice'), enabled: c.el('input'), user: input('username', 64), pw: input('password', 128, 'password'),
    port: input('port', 5), ports: input('ports', 48), cur: input('current_password', 128, 'password'),
    save: c.el('button', '', c.t('proxy.save')) };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.enabled.type = 'checkbox';
  w.enabled.name = 'enabled';
  w.cur.autocomplete = 'current-password';
  w.save.type = 'button';
  w.save.addEventListener('click', () => save());
  const form = c.add(c.el('div', 'login'),
    c.add(c.el('label', ''), w.enabled, c.el('span', '', c.t('proxy.enabled'))),
    c.add(c.el('label', '', c.t('proxy.username')), w.user), c.add(c.el('label', '', c.t('proxy.password')), w.pw),
    c.el('p', 'muted', c.t('proxy.password_hint')),
    c.add(c.el('label', '', c.t('proxy.port')), w.port), c.add(c.el('label', '', c.t('proxy.ports')), w.ports),
    c.add(c.el('label', '', c.t('proxy.current_password')), w.cur), w.save);
  c.add(c.root, c.el('h1', '', c.t('page.proxy.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('proxy.title')), c.el('p', 'muted', c.t('proxy.what')), w.state, w.facts, w.counts,
    w.warn, form, w.msg));
}

function fill(v) {
  const w = n.w;
  c.bind(w.state, v.enabled === true ? (num(v.listening) > 0 ? c.t('proxy.on') : c.t('proxy.on_no_network')) : c.t('proxy.off'));
  c.bind(w.facts, c.t('proxy.where') + ' ' + String(num(v.port)) + ' · ' + c.t('proxy.ports') + ' ' + list(v.ports).map(String).join(', '));
  c.bind(w.counts, c.t('proxy.counts') + ' ' + String(num(v.active)) + ' / ' + String(num(v.total)) + ' · ' +
    c.t('proxy.refused') + ' ' + String(num(v.refused) + num(v.auth_failed) + num(v.locked)));
  c.show(w.warn, v.enabled === true && v.tls !== true);
  w.enabled.checked = v.enabled === true;
  w.user.value = str(v.user);
  w.port.value = String(num(v.port) || 8443);
  w.ports.value = list(v.ports).map(String).join(', ') || '443';
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/proxy'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.bind(n.w.state, c.t('proxy.unreachable'));
  }
}

function errKey(e) {
  switch (e.reason) {
    case 'required': return e.field === 'username' ? 'proxy.user_required' : 'proxy.password_required';
    case 'too_short': return 'proxy.password_short';
    case 'invalid': return 'proxy.invalid';
    default: return e.code === 'unavailable' ? 'proxy.unreachable' : e.key || 'error.unreachable';
  }
}

async function save() {
  const mine = c;
  const w = n.w;
  const ports = w.ports.value.split(',').map((x) => x.trim()).filter(Boolean);
  const body = { enabled: w.enabled.checked, username: w.user.value.trim(), password: w.pw.value, port: Number(w.port.value.trim()) || 0,
    ports, current_password: w.cur.value };
  w.pw.value = '';
  w.cur.value = '';
  c.say(w.msg, '');
  try {
    const v = obj(await c.post('/api/proxy/settings', body));
    if (c === mine && n) {
      fill(v);
      c.say(w.msg, 'proxy.saved');
    }
  } catch (e) {
    if (c === mine && n) c.say(w.msg, errKey(e));
  }
}

export default {
  id: 'proxy',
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
