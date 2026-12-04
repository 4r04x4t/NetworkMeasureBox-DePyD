// The speed test services' terms (package TERMS), at /speed/engines, owner only. GET
// /api/speed/terms gives each service's state (a word: not_accepted, accepted, installed,
// running), its version, when it was accepted and its links. Ookla: "Read terms" shows NMB's
// summary and Ookla's links; POST …/ookla/accept {personal_use, licence, privacy (each ticked by
// the owner), current_password} records the acceptance; …/ookla/install {current_password} asks
// the root helper for the pinned, SHA-256 checked install; …/ookla/withdraw {confirm, current_password}
// removes the acceptance, stops the service and removes the program. RTR: the stored consent
// (the record of nmbd --rtr-accept); "Read terms" asks GET …/rtr/terms for RTR's current version
// and link; POST …/rtr/accept {terms_version (the one shown), current_password} and …/rtr/withdraw
// {confirm, current_password}. Nothing is ticked for the owner; states are data, never shown text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
// secure: a link of the box's answer, only when it is an https address of a named host.
function secure(v) {
  if (typeof v !== 'string' || v.length > 300) return '';
  try {
    const u = new URL(v);
    return u.protocol === 'https' + ':' && /^[a-z0-9.-]{1,100}$/.test(u.hostname) && !u.username ? u.href : '';
  } catch (e) {
    return '';
  }
}
// A request to the helper waits for its result; each status update looks again, at most this often.
const WAIT_UPDATES = 40;

const STATE = { not_accepted: 'engines.state_not_accepted', accepted: 'engines.state_accepted', installed: 'engines.state_installed',
  running: 'engines.state_running' };
const OUTCOME = { ok: 'engines.done_ok', failed: 'engines.done_failed', stale: 'engines.done_stale', refused: 'engines.done_failed' };

function button(text, fn) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

function password() {
  const i = c.el('input');
  i.type = 'password';
  i.maxLength = 128;
  i.autocomplete = 'current-password';
  return i;
}

function tick(text) {
  const box = c.el('input');
  box.type = 'checkbox';
  box.checked = false;
  return { box, label: c.add(c.el('label'), box, c.el('span', '', text)) };
}

function link(text, href) {
  const a = c.el('a', '', text);
  a.setAttribute('href', href);
  a.setAttribute('rel', 'noreferrer'); // implies noopener
  a.setAttribute('target', '_blank');
  return a;
}

// ooklaCard: the state, the terms (hidden until asked), accept, install and withdraw.
function ooklaCard() {
  const o = { state: c.el('p', ''), meta: c.el('p', 'muted'), last: c.el('p', 'muted'), msg: c.el('p', 'notice'),
    terms: c.el('div', 'terms'), links: c.el('ul'), pw: password(), sure: tick(c.t('engines.withdraw_sure')),
    ticks: [c.t('engines.ok_personal'), c.t('engines.ok_licence'), c.t('engines.ok_privacy')].map(tick), acceptBox: c.el('div', 'login'),
    installBox: c.el('div', 'login'), withdrawBox: c.el('div', 'login') };
  o.msg.setAttribute('role', 'alert');
  const sum = c.el('ul');
  for (const text of [c.t('engines.ookla_sum_personal'), c.t('engines.ookla_sum_device'), c.t('engines.ookla_sum_data'), c.t('engines.ookla_sum_lan')]) {
    sum.appendChild(c.el('li', '', text));
  }
  c.add(o.terms, c.el('p', '', c.t('engines.ookla_sum_intro')), o.links, sum);
  c.show(o.terms, false);
  c.add(o.acceptBox, ...o.ticks.map((x) => x.label), button(c.t('engines.accept'), () => accept(o)));
  c.add(o.installBox, c.el('p', 'hint', c.t('engines.install_hint')), button(c.t('engines.install'), () => install(o)));
  c.add(o.withdrawBox, c.el('p', 'hint', c.t('engines.withdraw_hint')), o.sure.label, button(c.t('engines.withdraw'), () => withdraw(o)));
  const read = button(c.t('engines.read_terms'), () => c.show(o.terms, true));
  o.card = c.add(c.el('section', 'card'), c.el('h2', '', c.t('engines.ookla_title')), o.state, o.meta, read, o.terms,
    c.add(c.el('label', '', c.t('engines.password')), o.pw), o.acceptBox, o.installBox, o.withdrawBox, o.last, o.msg);
  return o;
}

// rtrCard: the stored consent; the terms are read from RTR when asked, and only the version
// read can be accepted.
function rtrCard() {
  const o = { state: c.el('p', ''), meta: c.el('p', 'muted'), msg: c.el('p', 'notice'), terms: c.el('div'), shown: 0,
    pw: password(), sure: tick(c.t('engines.withdraw_sure')), ok: tick(c.t('engines.rtr_ok')), acceptBox: c.el('div', 'login'),
    withdrawBox: c.el('div', 'login') };
  o.msg.setAttribute('role', 'alert');
  c.add(o.acceptBox, o.ok.label, button(c.t('engines.accept'), () => rtrAccept(o)));
  c.add(o.withdrawBox, c.el('p', 'hint', c.t('engines.rtr_withdraw_hint')), o.sure.label, button(c.t('engines.withdraw'), () => rtrWithdraw(o)));
  c.show(o.acceptBox, false);
  o.card = c.add(c.el('section', 'card'), c.el('h2', '', c.t('engines.rtr_title')), c.el('p', 'muted', c.t('engines.rtr_intro')), o.state, o.meta,
    button(c.t('engines.read_terms'), () => rtrRead(o)), o.terms, c.add(c.el('label', '', c.t('engines.password')), o.pw), o.acceptBox, o.withdrawBox, o.msg);
  return o;
}

function build() {
  n.helper = c.el('p', 'notice');
  n.ookla = ooklaCard();
  n.rtr = rtrCard();
  c.show(n.rtr.card, false);
  c.add(c.root, c.el('h1', '', c.t('page.engines.title')), c.el('p', 'muted', c.t('engines.intro')), n.helper, n.ookla.card, n.rtr.card);
}

const stamp = (iso) => {
  const t = Date.parse(iso);
  return Number.isFinite(t) ? new Date(t).toLocaleString() : '';
};

function fillLinks(o, l) {
  o.links.replaceChildren();
  for (const [k, text] of [['eula', c.t('engines.link_eula')], ['terms', c.t('engines.link_terms')], ['privacy', c.t('engines.link_privacy')]]) {
    const href = secure(l[k]);
    if (href) o.links.appendChild(c.add(c.el('li'), link(text, href)));
  }
}

function fillOokla(v) {
  const o = n.ookla;
  const state = Object.hasOwn(STATE, v.state) ? v.state : 'not_accepted';
  o.card.dataset.state = state;
  c.say(o.state, STATE[state]);
  const at = stamp(str(v.accepted_at));
  c.bind(o.meta, [c.t('engines.version', { version: str(v.version) }), at ? c.t('engines.accepted_at', { time: at }) : ''].filter(Boolean).join(' · '));
  fillLinks(o, obj(v.links));
  c.show(o.acceptBox, state === 'not_accepted');
  c.show(o.installBox, state === 'accepted' || state === 'installed');
  c.show(o.withdrawBox, state !== 'not_accepted');
  const r = obj(v.install);
  const w = obj(v.withdraw);
  const last = (w.done || 0) > (r.done || 0) ? w : r;
  c.say(o.last, Object.hasOwn(OUTCOME, last.outcome) ? OUTCOME[last.outcome] : '');
  c.say(n.helper, v.helper === 'missing' ? 'engines.helper_missing' : '');
}

function fillRTR(v) {
  const o = n.rtr;
  const accepted = v.state === 'accepted';
  o.card.dataset.state = accepted ? 'accepted' : 'not_accepted';
  c.say(o.state, accepted ? 'engines.rtr_accepted' : 'engines.state_not_accepted');
  const at = stamp(str(v.accepted_at));
  const parts = [str(v.service)];
  if (accepted && Number.isInteger(v.version)) parts.push(c.t('engines.version', { version: String(v.version) }));
  if (accepted && at) parts.push(c.t('engines.accepted_at', { time: at }));
  c.bind(o.meta, parts.filter(Boolean).join(' · '));
  c.show(o.acceptBox, !accepted && o.shown > 0);
  c.show(o.withdrawBox, accepted);
}

function fill(v) {
  fillOokla(obj(v.ookla));
  const r = v.rtr && typeof v.rtr === 'object' ? v.rtr : null;
  c.show(n.rtr.card, r !== null);
  if (r) fillRTR(r);
}

async function load() {
  const mine = c;
  try {
    const v = obj(await c.api('/api/speed/terms'));
    if (c === mine && n) fill(v);
  } catch (e) {
    if (c === mine && n) c.say(n.ookla.msg, 'engines.unreachable');
  }
}

function refused(e, msg) {
  if (e.code === 'bad_credentials') return c.say(msg, 'engines.bad_password');
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(msg, 'shell.retry_after', { n: e.retry });
  if (e.code === 'conflict') return c.say(msg, 'engines.rtr_changed');
  if (e.code === 'unavailable') return c.say(msg, msg === n.rtr.msg ? 'engines.rtr_unreachable' : 'engines.helper_missing');
  return c.say(msg, e.key || 'error.unreachable');
}

async function send(o, path, body, doneKey) {
  const mine = c;
  c.say(o.msg, '');
  body.current_password = o.pw.value;
  o.pw.value = '';
  try {
    const ans = obj(await c.post('/api/speed/terms' + path, body));
    body.current_password = '';
    if (c !== mine || !n) return;
    c.say(o.msg, ans.id ? 'engines.sent' : doneKey);
    if (ans.id) n.wait = WAIT_UPDATES;
    load();
  } catch (e) {
    body.current_password = '';
    if (c === mine && n) refused(e, o.msg);
  }
}

function accept(o) {
  if (!o.ticks.every((x) => x.box.checked === true)) return c.say(o.msg, 'engines.need_all');
  const [personal, licence, privacy] = o.ticks.map((x) => x.box.checked === true);
  return send(o, '/ookla/accept', { personal_use: personal, licence, privacy }, 'engines.accepted');
}

function install(o) { return send(o, '/ookla/install', {}, 'engines.sent'); }

function withdraw(o) {
  if (o.sure.box.checked !== true) return c.say(o.msg, 'engines.need_sure');
  o.sure.box.checked = false;
  return send(o, '/ookla/withdraw', { confirm: 'withdraw' }, 'engines.withdrawn');
}

async function rtrRead(o) {
  const mine = c;
  c.say(o.msg, '');
  try {
    const t = obj(await c.api('/api/speed/terms/rtr/terms'));
    if (c !== mine || !n) return;
    const href = secure(t.url);
    o.terms.replaceChildren();
    if (!Number.isInteger(t.version) || t.version < 1 || !href) return c.say(o.msg, 'engines.unreachable');
    o.shown = t.version;
    c.add(o.terms, c.el('p', '', c.t('engines.rtr_terms', { version: String(t.version) })), link(c.t('engines.link_terms'), href));
    c.show(o.acceptBox, o.card.dataset.state !== 'accepted');
  } catch (e) {
    if (c === mine && n) refused(e, o.msg);
  }
}

function rtrAccept(o) {
  if (o.ok.box.checked !== true || o.shown < 1) return c.say(o.msg, 'engines.need_all');
  o.ok.box.checked = false;
  return send(o, '/rtr/accept', { terms_version: o.shown }, 'engines.accepted');
}

function rtrWithdraw(o) {
  if (o.sure.box.checked !== true) return c.say(o.msg, 'engines.need_sure');
  o.sure.box.checked = false;
  o.shown = 0;
  o.terms.replaceChildren();
  return send(o, '/rtr/withdraw', { confirm: 'withdraw' }, 'engines.withdrawn');
}

export default {
  id: 'engines',
  mount(ctx) {
    c = ctx;
    n = { wait: 0 };
    build();
    load();
  },
  update() {
    if (n && n.wait > 0) {
      n.wait -= 1;
      load();
    }
  },
  unmount() {
    c = null;
    n = null;
  },
};
