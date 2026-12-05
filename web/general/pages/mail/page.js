// Settings → Report by mail (package GAPS-5), /system/mail, owner only: the mail server, a test
// mail and the ISP fault dossier of a chosen period sent by mail (GET /api/mail, POST
// /api/mail/{save,test,send}). The mail password is never shown; empty keeps it. A send runs on the
// box; its outcome is read back while it runs. States are words.

let c = null;
let n = null;

function reportLang() {
  return (document.documentElement.lang || 'en').toLowerCase().replace('-', '_');
}


const MAIL_REASON = { no_tls: 'mail.r_no_tls', connect: 'mail.r_connect', tls: 'mail.r_tls', auth: 'mail.r_auth',
  refused: 'mail.r_refused', too_large: 'mail.r_too_large' };

function mailField(f, text, e) {
  c.add(f, c.add(c.el('label', '', text), e));
  return e;
}

function build() {
  const m = { msg: c.el('p', 'notice'), f: c.el('div'), pick: c.el('select') };
  n.mail = m;
  for (const [w, k] of [['24h', c.t('mail.w24h')], ['7d', c.t('mail.w7d')], ['31d', c.t('mail.w31d')]]) c.option(m.pick, w, k);
  m.pick.value = '24h';
  m.host = mailField(m.f, c.t('mail.host'), c.fieldInput('host', 253));
  m.port = mailField(m.f, c.t('mail.port'), c.fieldInput('port', 5));
  m.from = mailField(m.f, c.t('mail.from'), c.fieldInput('from', 254));
  m.to = mailField(m.f, c.t('mail.to'), c.fieldInput('to', 2600));
  m.user = mailField(m.f, c.t('mail.user'), c.fieldInput('user', 256));
  m.secret = mailField(m.f, c.t('mail.password'), c.fieldInput('smtp_password', 256, 'password'));
  m.secret.autocomplete = 'off';
  m.pw = mailField(m.f, c.t('common.password'), c.passwordInput());
  m.port.value = '587';
  mailLoad();
  c.add(c.root, c.el('h1', '', c.t('page.mail.title')), c.el('p', 'muted', c.t('mail.hint')), m.msg,
    c.add(c.el('section', 'card'), m.f, c.add(c.el('p'), c.button(c.t('mail.save'), mailSave), c.button(c.t('mail.test'), () => mailStart('test', {})))),
    c.add(c.el('section', 'card'), c.add(c.el('p'), c.add(c.el('label', '', c.t('mail.window')), m.pick),
      c.button(c.t('mail.send'), () => mailStart('send', { window: m.pick.value, lang: reportLang() })))));
}

async function mailLoad() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/mail'));
    if (c !== mine || !n) return {};
    const k = c.obj(v.config);
    const m = n.mail;
    if (!m.filled && v.config) {
      m.filled = true;
      [m.host.value, m.port.value, m.from.value, m.user.value] = [c.str(k.host), String(c.num(k.port) || 587), c.str(k.from), c.str(k.user)];
      m.to.value = Array.isArray(k.to) ? k.to.map(c.str).join(', ') : '';
    }
    m.secret.placeholder = v.password_set ? c.t('mail.password_kept') : '';
    return c.obj(v.last);
  } catch (e) {
    return {};
  }
}

async function mailSave() {
  const m = n.mail;
  if (!m.pw.value) return c.say(m.msg, 'mail.r_password');
  const body = { host: m.host.value.trim(), port: Number(m.port.value), from: m.from.value.trim(), to: m.to.value.trim(),
    user: m.user.value, current_password: m.pw.value };
  if (m.secret.value) body.password = m.secret.value;
  m.secret.value = m.pw.value = '';
  try {
    await c.post('/api/mail/save', body);
    c.say(m.msg, 'mail.saved');
  } catch (e) {
    // the shell's toast says why
  }
}

async function mailStart(what, body) {
  const mine = c;
  try {
    const id = c.obj(await c.post('/api/mail/' + what, body)).id;
    if (c === mine && n && id) {
      n.mail.wait = { id, left: 60 };
      c.say(n.mail.msg, 'mail.working');
    }
  } catch (e) {
    // the shell's toast says why
  }
}

async function mailPoll() {
  const m = n.mail;
  const p = m.wait;
  const r = await mailLoad();
  if (!n || n.mail !== m || m.wait !== p) return;
  if (r.id === p.id && r.outcome !== 'running') {
    m.wait = null;
    if (r.outcome === 'ok') c.say(m.msg, 'mail.sent', { n: c.num(r.sent) });
    else c.say(m.msg, MAIL_REASON[r.reason] || 'mail.r_failed');
  } else if (--p.left <= 0) {
    m.wait = null;
    c.say(m.msg, 'common.no_answer');
  }
}

export default {
  id: 'mail',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
  },
  update() {
    if (n && n.mail && n.mail.wait) mailPoll();
  },
  unmount() {
    c = null;
    n = null;
  },
};
