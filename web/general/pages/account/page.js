// The account page of the general build (package SETWEB), at /account: the owner changes the
// web password, as the shell's change view does, with POST /api/system/credentials
// {current_password, username: admin, password}. The box checks the current password through the
// login's limiter, ends every other session and gives this tab a new session; the page then reads
// the session again for its new CSRF token. The user name stays admin: the box has one owner
// login. No password is kept: every field is emptied before the answer comes.

let c = null;
let n = null;

const OWNER = 'admin';
const MIN_PASSWORD = 10;

const pick = (table, key) => (typeof key === 'string' && Object.hasOwn(table, key) ? table[key] : undefined);

function password(name, auto) {
  const pw = c.el('input');
  pw.type = 'password';
  pw.name = name;
  pw.autocomplete = auto;
  pw.maxLength = 128;
  pw.required = true;
  return pw;
}

function build() {
  const p = { box: c.el('section'), form: c.el('form', 'login'), msg: c.el('p', 'notice'), cur: password('pw_current', 'current-password'),
    next: password('pw_new', 'new-password'), again: password('pw_repeat', 'new-password'), go: c.el('button', '', c.t('password.submit')) };
  p.msg.setAttribute('role', 'alert');
  p.go.type = 'submit';
  p.next.minLength = MIN_PASSWORD;
  c.show(p.msg, false);
  c.add(p.form, c.add(c.el('label', '', c.t('password.current')), p.cur), c.add(c.el('label', '', c.t('password.new')), p.next),
    c.add(c.el('label', '', c.t('password.repeat')), p.again), c.el('p', 'hint', c.t('password.rule', { n: MIN_PASSWORD })), p.go, p.msg);
  p.form.addEventListener('submit', (e) => {
    e.preventDefault();
    send();
  });
  c.add(c.root, c.el('h1', '', c.t('page.account.title')), c.el('p', 'muted', c.t('account.intro')), p.form);
  return p;
}

// KEYS: the text of a refused change by its code or by the new password's issue code.
const KEYS = { bad_credentials: 'password.bad_current', weak: 'password.weak', same: 'password.same', length: 'password.too_short',
  control_char: 'password.control_char', credentials_managed: 'account.managed', not_found: 'password.not_ready' };
const WAITS = ['login_locked', 'rate_limited'];

function fault(cur, next, again) {
  if (next.length < MIN_PASSWORD) return 'password.too_short';
  if (next !== again) return 'password.mismatch';
  if (next === cur) return 'password.same';
  return '';
}

function refused(p, e) {
  const key = pick(KEYS, e.code === 'invalid' ? e.reason : e.code);
  if (key) return c.say(p.msg, key, { n: MIN_PASSWORD });
  if (WAITS.includes(e.code) && e.retry !== null) return c.say(p.msg, 'shell.retry_after', { n: e.retry });
  return c.say(p.msg, e.key || 'error.unreachable');
}

async function send() {
  const mine = c;
  const p = n;
  const body = { current_password: p.cur.value, username: OWNER, password: p.next.value };
  const why = fault(body.current_password, body.password, p.again.value);
  p.cur.value = '';
  p.next.value = '';
  p.again.value = '';
  if (why) return c.say(p.msg, why, { n: MIN_PASSWORD });
  p.go.disabled = true;
  try {
    await c.post('/api/system/credentials', body);
    if (c !== mine || !n) return;
    try { await c.refresh(); } catch (e) { return; } // the shell shows the login when the session is gone
    if (c === mine && n) c.say(p.msg, 'password.changed');
  } catch (e) {
    if (c === mine && n) refused(p, e);
  } finally {
    body.current_password = '';
    body.password = '';
    if (c === mine && n) p.go.disabled = false;
  }
}

export default {
  id: 'account',
  mount(ctx) {
    c = ctx;
    n = build();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
