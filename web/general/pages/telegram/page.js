// Settings → Telegram bot (package BOT-WEB), /system/telegram, owner only. GET /api/telegram is the
// root helper's last status and result; POST /api/telegram/{save,pair,test,service,refresh} asks it.
// The token is never shown back, only whether one is set. States are words.
// Pairing (package BOT-LIVE): Pair shows a one-time code; the helper takes only the chat that
// sent it, as pending; the owner confirms it with the password. Chats show their last 4 digits
// only, each with Remove.

let c = null;
let n = null;

const LANGS = ['en', 'hu', 'de', 'fr', 'uk', 'es', 'it', 'pt', 'pt_br', 'ro', 'zh'];
const REASON = { too_old: 'telegram.r_too_old', no_token: 'telegram.r_no_token', bad_token: 'telegram.r_bad_token',
  no_message: 'telegram.r_no_message', chats_full: 'telegram.r_chats_full', no_chats: 'telegram.r_no_chats',
  not_installed: 'common.svc_missing', no_pending: 'telegram.r_no_pending', last_chat: 'telegram.r_last_chat',
  no_such_chat: 'telegram.r_no_such_chat' };
const SVC = { active: 'running', inactive: 'stopped', failed: 'stopped' };

// field: a labelled input or a select of [value, text] options.
function field(text, e, opts) {
  for (const [v, x] of opts || []) c.option(e, v, x);
  c.add(n.f, c.add(c.el('label', '', text), e));
  return e;
}

// own: a language's name in that language.
function own(l) {
  const tag = l.replace('_', '-');
  return new Intl.DisplayNames([tag], { type: 'language' }).of(tag);
}

function build() {
  const sel = () => c.el('select');
  const act = (text, what, body) => c.button(text, () => send(what, body || {}));
  n.msg = c.el('p', 'notice');
  n.facts = c.el('div');
  n.f = c.el('section', 'card');
  c.add(c.root, c.el('h1', '', c.t('page.telegram.title')), c.el('p', 'muted', c.t('telegram.hint')), n.msg,
    c.add(c.el('section', 'card'), n.facts, act(c.t('telegram.refresh'), 'refresh'), act(c.t('telegram.start'), 'service', { state: 'start' }),
      act(c.t('telegram.stop'), 'service', { state: 'stop' })), n.f,
    c.add(c.el('section', 'card'), c.el('p', '', c.t('telegram.pair_hint')), act(c.t('telegram.pair'), 'pair'), act(c.t('telegram.test'), 'test'),
      n.code = c.el('p', 'notice'), n.pend = pendBox(), c.el('h3', '', c.t('telegram.paired')), n.paired = c.el('ul')));
  c.show(n.code, false);
  n.token = field(c.t('telegram.token'), c.fieldInput('token', 128, 'password'));
  n.token.autocomplete = 'off';
  n.lang = field(c.t('telegram.language'), sel(), LANGS.map((l) => [l, own(l)]));
  n.name = field(c.t('telegram.name'), c.fieldInput('name', 24));
  n.notify = field(c.t('telegram.notify'), sel(), [['all', c.t('telegram.n_all')], ['failed', c.t('telegram.n_failed')], ['none', c.t('telegram.n_none')]]);
  n.pw = field(c.t('common.password'), c.passwordInput());
  n.f.append(c.button(c.t('telegram.save'), save));
}

// pendBox: the chat that sent the code, with the password and Confirm (hidden until there is one).
function pendBox() {
  const box = c.el('div');
  n.pendText = c.el('p');
  n.pendPw = c.passwordInput();
  c.add(box, n.pendText, c.add(c.el('label', '', c.t('common.password')), n.pendPw), c.button(c.t('telegram.confirm'), confirm));
  c.show(box, false);
  return box;
}

function confirm() {
  if (!n.pendPw.value) return c.say(n.msg, 'telegram.r_password');
  const pw = n.pendPw.value;
  n.pendPw.value = '';
  send('confirm', { current_password: pw });
}

// chats: the allowed chats, each "…1234" with Remove (by place and last digits).
function chats(s) {
  const list = Array.isArray(s.paired) ? s.paired.filter((p) => p && Number.isInteger(p.slot) && /^[0-9]{4}$/.test(p.tail)) : [];
  n.paired.replaceChildren(...list.map((p) => c.add(c.el('li', '', '…' + p.tail + ' '),
    c.button(c.t('telegram.remove'), () => send('remove', { slot: p.slot, tail: p.tail })))));
  const pend = s.pending && /^[0-9]{4}$/.test(s.pending.tail) ? s.pending : null;
  c.bind(n.pendText, pend ? c.t('telegram.pending', { tail: pend.tail }) : '');
  c.show(n.pend, Boolean(pend));
}

function fill(v) {
  const s = c.obj(v.status);
  if (!n) return {};
  if (v.helper === 'missing') c.say(n.msg, 'telegram.r_helper');
  if (v.status) {
    const rows = [[c.t('common.service'), s.installed ? c.code('svc', SVC[s.active] || c.str(s.active)) : c.t('common.svc_missing')],
      [c.t('telegram.token'), s.token_set ? c.t('telegram.set') : c.t('telegram.unset')], [c.t('telegram.chats'), String(c.num(s.chats))]];
    if (s.last_error) rows.push([c.t('telegram.last_error'), c.str(s.last_error)]);
    n.facts.replaceChildren(...rows.map(([k, x]) => c.kvRow(k, x)));
    chats(s);
    if (!n.done && s.language) [n.done, n.lang.value, n.name.value, n.notify.value] = [1, s.language, c.str(s.name), s.notify_speed];
  }
  return c.obj(v.last);
}

const load = () => c.api('/api/telegram').then((v) => fill(c.obj(v)), () => ({}));

async function send(what, body) {
  const mine = c;
  try {
    const a = c.obj(await c.post('/api/telegram/' + what, body));
    const id = a.id;
    if (c === mine && n && what === 'pair' && /^[A-Z2-9]{8}$/.test(c.str(a.code))) {
      c.bind(n.code, c.t('telegram.code', { code: a.code, time: c.fmt.time(c.num(a.until) * 1000) }));
      c.show(n.code, true);
    }
    if (c === mine && n && id) {
      n.wait = { id, left: 60 };
      c.say(n.msg, what === 'refresh' ? '' : 'telegram.working');
    }
  } catch (e) {
    // the shell's toast says why
  }
}

function save() {
  if (!n.pw.value) return c.say(n.msg, 'telegram.r_password');
  const body = { language: n.lang.value, name: n.name.value, notify_speed: n.notify.value, current_password: n.pw.value };
  if (n.token.value) body.token = n.token.value;
  n.token.value = n.pw.value = '';
  send('save', body);
}

async function poll() {
  const p = n.wait;
  const r = await load();
  if (!n || n.wait !== p) return;
  if (r.id === p.id) {
    n.wait = null;
    if (r.action === 'status') c.say(n.msg, '');
    else if (r.outcome !== 'ok') c.say(n.msg, REASON[r.reason] || 'telegram.r_failed');
    else c.say(n.msg, r.action === 'test' ? 'telegram.sent' : r.pending ? 'telegram.found' : 'telegram.done', { n: r.sent || 0, m: r.of || 0 });
    if (r.action === 'pair' || r.action === 'confirm') c.show(n.code, false);
  } else if (--p.left <= 0) {
    n.wait = null;
    c.say(n.msg, 'common.no_answer');
  }
}

export default {
  id: 'telegram',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
    send('refresh');
  },
  update() {
    if (n && n.wait) poll();
  },
  unmount() {
    c = null;
    n = null;
  },
};
