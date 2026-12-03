// The network mode page of the general build (package N-03 part 3), at /network. GET
// /api/network/mode shows nmb-netd's running mode, a change waiting for its confirm and the
// firewall's state. "Try router mode" sends POST /api/network/mode {mode: router, lan, wan, dmz?,
// current_password}; the box applies it and undoes it after its confirm time unless "Keep" sends
// POST /api/network/mode/confirm {change_id}. "Back to standalone" is the same switch the other way.
// A refusal names nmb-netd's code as the first issue's code.

let c = null;
let n = null;

const POLL_MS = 2000;
const CODES = {
  link_missing: 'network.code_link_missing', guard_unverified: 'network.code_guard_unverified', unsupported: 'network.code_unsupported',
  invalid_plan: 'network.code_invalid_plan', confirm_pending: 'network.code_confirm_pending', rules_failed: 'network.code_rules_failed',
  rollback_failed: 'network.code_rollback_failed', unknown_change: 'network.code_unknown_change',
};
const pick = (key) => (typeof key === 'string' && Object.hasOwn(CODES, key) ? CODES[key] : '');
const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const pause = (ms) => new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done));

function field(name, text) {
  const i = c.el('input');
  i.name = name;
  i.maxLength = 15;
  i.autocomplete = 'off';
  return { i, label: c.add(c.el('label', '', text), i) };
}

function build() {
  const pw = c.el('input');
  pw.type = 'password';
  pw.name = 'current_password';
  pw.autocomplete = 'current-password';
  n = { state: c.el('p'), fw: c.el('p', 'muted'), pending: c.el('p', 'notice'), msg: c.el('p', 'notice'), pw,
    lan: field('lan', c.t('network.lan')), wan: field('wan', c.t('network.wan')), dmz: field('dmz', c.t('network.dmz')),
    router: c.el('button', '', c.t('network.try_router')), back: c.el('button', '', c.t('network.back_standalone')),
    keep: c.el('button', '', c.t('network.keep')), change: '', polling: false };
  n.msg.setAttribute('role', 'alert');
  for (const b of [n.router, n.back, n.keep]) b.type = 'button';
  c.show(n.keep, false);
  c.show(n.pending, false);
  n.router.addEventListener('click', () => send({ mode: 'router', lan: n.lan.i.value.trim(), wan: n.wan.i.value.trim(), dmz: n.dmz.i.value.trim() }));
  n.back.addEventListener('click', () => send({ mode: 'standalone' }));
  n.keep.addEventListener('click', () => keep());
  const form = c.add(c.el('div', 'login'), n.lan.label, n.wan.label, n.dmz.label,
    c.add(c.el('label', '', c.t('network.password')), n.pw), n.router, n.back);
  c.add(c.root, c.el('h1', '', c.t('page.network.title')), c.el('p', 'muted', c.t('network.intro')), n.state, n.fw, n.pending, n.keep, form, n.msg);
}

function modeName(m) {
  if (m === 'router') return c.t('network.mode_router');
  if (m === 'bridge') return c.t('network.mode_bridge');
  return c.t('network.mode_standalone');
}

function fill(body) {
  const m = obj(body.mode);
  const fw = obj(body.firewall);
  c.bind(n.state, c.t('network.active', { mode: modeName(str(m.active)) }));
  c.bind(n.fw, c.t('network.firewall', { state: str(fw.state) || '-' }) + (fw.forwarding === true ? ' · ' + c.t('network.forwarding_on') : ''));
  const p = obj(m.pending_confirm);
  const left = typeof p.left_ms === 'number' && p.left_ms > 0 ? Math.ceil(p.left_ms / 1000) : 0;
  const waiting = str(p.change_id) !== '' && left > 0;
  if (waiting) n.change = str(p.change_id);
  c.show(n.pending, waiting);
  c.show(n.keep, waiting);
  if (waiting) c.bind(n.pending, c.t('network.pending', { s: left }));
  return waiting;
}

function refused(e) {
  if (e.code === 'invalid' && e.field === 'mode' && pick(e.reason)) return c.say(n.msg, pick(e.reason));
  if (e.code === 'invalid' || e.code === 'missing_field' || e.code === 'pattern') return c.say(n.msg, 'network.bad_links');
  if (e.code === 'bad_credentials') return c.say(n.msg, 'network.bad_password');
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(n.msg, 'shell.retry_after', { n: e.retry });
  return c.say(n.msg, e.key || 'error.unreachable');
}

async function send(body) {
  const mine = c;
  if (!body.dmz) delete body.dmz;
  body.current_password = n.pw.value;
  n.pw.value = '';
  c.say(n.msg, '');
  try {
    const a = obj(await c.post('/api/network/mode', body));
    body.current_password = '';
    if (c !== mine || !n) return;
    n.change = str(a.change_id);
    c.say(n.msg, 'network.done');
    poll(mine);
  } catch (e) {
    body.current_password = '';
    if (c === mine && n) refused(e);
  }
}

async function keep() {
  const mine = c;
  try {
    await c.post('/api/network/mode/confirm', { change_id: n.change });
    if (c === mine && n) c.say(n.msg, 'network.kept');
  } catch (e) {
    if (c === mine && n) refused(e);
  }
  if (c === mine && n) await load();
}

// poll: the state again while a change waits for its confirm, so the time left shows.
async function poll(mine) {
  if (n.polling) return;
  n.polling = true;
  try {
    while (c === mine && n && (await load())) await pause(POLL_MS);
  } finally {
    if (n) n.polling = false;
  }
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/network/mode');
    return c === mine && n ? fill(obj(body)) : false;
  } catch (e) {
    if (c === mine && n) c.say(n.msg, 'network.unreachable');
    return false;
  }
}

export default {
  id: 'network',
  mount(ctx) {
    c = ctx;
    build();
    load().then((waiting) => { if (waiting) poll(ctx); });
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
