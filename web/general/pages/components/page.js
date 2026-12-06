// The optional parts of the general build (package COMP), at /system/components, owner only.
// GET /api/system/components reads the fixed catalog and the root helper's last states; POST
// /api/system/components {component, action, current_password} asks for install, remove (both
// with the password again), enable or disable; POST /api/system/components/refresh asks for the
// states. Ookla is installed on the terms page (/speed/engines), never here. States are words.

let c = null;
let n = null;

const WAIT_UPDATES = 120; // an install may download packages for minutes
const STATE = { not_installed: 'common.svc_missing', installed: 'components.st_installed',
  running: 'code.svc.running', needs_restart: 'components.st_needs_restart' };
const REASON = { needs_program: 'components.r_needs_program', no_package_manager: 'components.r_no_manager',
  kit_missing: 'components.r_kit_missing', unsafe_target: 'components.r_unsafe', backup_failed: 'components.r_backup',
  not_installed: 'components.r_not_installed', no_service: 'components.r_no_service', too_old: 'components.r_stale',
  needs_secret: 'components.r_needs_secret', action_failed: 'components.r_failed' };

const NAME = {
  'iperf3-client': ['components.c_iperf3_client', 'components.d_iperf3_client'],
  'iperf3-server': ['components.c_iperf3_server', 'components.d_iperf3_server'],
  'bot': ['components.c_bot', 'components.d_bot'],
  'adblock': ['components.c_adblock', 'components.d_adblock'],
  'wireguard': ['components.c_wireguard', 'components.d_wireguard'],
  'openvpn': ['page.openvpn.title', 'components.d_openvpn'],
  'proxy': ['page.proxy.label', 'components.d_proxy'],
  'tailscale': ['components.c_tailscale', 'components.d_tailscale'],
  'capture': ['page.capture.title', 'components.d_capture'],
  'collector': ['components.c_collector', 'components.d_collector'],
  'cli': ['components.c_cli', 'components.d_cli'],
  'ookla': ['common.ookla_title', 'components.d_ookla'],
};

// said is an element showing a text chosen at run time (a key of the maps above).
function said(tag, cls, key) {
  const e = c.el(tag, cls);
  c.say(e, key);
  return e;
}

// fact is one line: a fixed label, then a chosen text or a value.
function fact(label, key, value) {
  const p = c.el('p', '', label + ' ');
  p.append(key ? said('span', '', key) : c.el('span', '', value));
  return p;
}

function build() {
  const w = { helper: c.el('p', 'notice'), msg: c.el('p', 'notice'), pw: c.el('input'), list: c.el('div'), last: c.el('div', 'muted') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.pw.type = 'password';
  w.pw.maxLength = 128;
  w.pw.autocomplete = 'current-password';
  c.add(c.root, c.el('h1', '', c.t('page.components.title')), w.helper);
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('components.hint')),
    c.add(c.el('label', '', c.t('common.password')), w.pw),
    c.button(c.t('components.refresh'), refresh), w.msg, w.last));
  c.add(c.root, w.list);
}

function row(e) {
  const id = c.str(e.id);
  const it = c.obj(e.item);
  const st = c.str(it.state);
  const name = NAME[id];
  if (!name) return c.el('div');
  const card = c.add(c.el('section', 'card'), said('h2', '', name[0]), said('p', 'muted', name[1]));
  if (e.recommended === true) card.append(c.el('p', '', c.t('components.recommended')));
  card.append(fact(c.t('components.state'), STATE[st] || 'components.st_unknown'));
  if (st !== 'not_installed' && st) card.append(said('p', '', it.enabled === true ? 'components.enabled' : 'components.disabled'));
  if (c.arr(e.packages).length) card.append(fact(c.t('components.packages'), '', c.arr(e.packages).map(c.str).join(', ')));
  if (c.str(e.program) && it.program === false) card.append(fact(c.t('components.program_missing'), '', c.str(e.program)));
  if (c.str(e.delegated)) {
    const a = c.el('a', '', c.t('components.go_terms'));
    a.setAttribute('href', c.str(e.delegated));
    c.add(card, a);
    return card;
  }
  const bar = c.el('div', 'login');
  if (st === 'not_installed' || !st) bar.append(c.button(c.t('common.install'), () => act(id, 'install')));
  else {
    const on = it.enabled === true;
    bar.append(on ? c.button(c.t('components.disable'), () => act(id, 'disable')) : c.button(c.t('components.enable'), () => act(id, 'enable')));
    bar.append(c.button(c.t('components.remove'), () => act(id, 'remove')));
  }
  return c.add(card, bar);
}

function fill(v) {
  c.bind(n.w.helper, c.str(v.helper) === 'missing' ? c.t('components.helper_missing') : '');
  const last = c.obj(v.last);
  const parts = [];
  if (c.str(last.action)) {
    parts.push(fact(c.t('components.last'), '', [c.str(last.component), c.str(last.action), c.str(last.outcome)].filter(Boolean).join(' · ')));
    if (REASON[c.str(last.reason)]) parts.push(said('p', '', REASON[c.str(last.reason)]));
    if (c.str(last.backup)) parts.push(fact(c.t('components.backup'), '', c.str(last.backup)));
  }
  n.w.last.replaceChildren(...parts);
  n.w.list.replaceChildren(...arr(v.components).map((e) => row(c.obj(e))));
}

async function load() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/system/components'));
    if (c === mine && n) fill(v);
    return v;
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, 'components.unreachable');
    return {};
  }
}

function errKey(e) {
  if (e.code === 'unavailable') return 'components.helper_missing';
  return e.key || 'error.unreachable';
}

async function send(path, body) {
  const mine = c;
  c.say(n.w.msg, '');
  try {
    const id = c.str(c.obj(await c.post(path, body)).id);
    if (c === mine && n && id) {
      n.wait = { id, left: WAIT_UPDATES };
      c.say(n.w.msg, 'components.working');
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, errKey(e));
  }
}

function refresh() { send('/api/system/components/refresh', {}); }

function act(id, action) {
  const body = { component: id, action };
  if (action === 'install' || action === 'remove') {
    if (!n.w.pw.value) {
      c.say(n.w.msg, 'components.password_first');
      return;
    }
    body.current_password = n.w.pw.value;
    n.w.pw.value = '';
  }
  send('/api/system/components', body);
}

async function poll() {
  const p = n.wait;
  if (!p) return;
  const got = c.str(c.obj((await load()).last).id) === p.id;
  if (!n) return;
  if (got) {
    n.wait = null;
    c.say(n.w.msg, '');
  } else if (--p.left <= 0) {
    n.wait = null;
    c.say(n.w.msg, 'common.no_answer');
  }
}

export default {
  id: 'components',
  mount(ctx) {
    c = ctx;
    n = { wait: null };
    build();
    load();
  },
  update() {
    if (n) poll();
  },
  unmount() {
    c = null;
    n = null;
  },
};
