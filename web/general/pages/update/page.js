// The software update page of the general build, at /update (package P-02). GET /api/update is
// the last step's status; "Check" is POST /api/update/check (the box fetches and verifies the
// signed release manifest; nothing is fetched without this button or "Install"); "Install" is
// POST /api/update/apply with the owner's password: the box fetches and verifies the binary and
// stages it, and the root helper installs it, keeping the previous version, and rolls back when
// the new one is not healthy within 90 s. Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const word = (v) => (typeof v === 'string' && /^[a-z_]{1,40}$/.test(v) ? v : '');
const hex = (v) => (typeof v === 'string' && /^[0-9a-f]{7,40}$/.test(v) ? v.slice(0, 12) : '');

function button(label, run) {
  const b = c.el('button', '', label);
  b.type = 'button';
  b.addEventListener('click', run);
  return b;
}

function build() {
  n = { state: c.el('p', ''), installed: c.el('p', 'muted'), msg: c.el('p', 'notice'), pw: c.el('input') };
  n.msg.setAttribute('role', 'alert');
  n.pw.type = 'password';
  n.pw.name = 'current_password';
  n.pw.autocomplete = 'current-password';
  n.pw.maxLength = 128;
  n.install = button(c.t('update.install'), () => act('/api/update/apply', true));
  n.pwLabel = c.add(c.el('label', '', c.t('update.your_pw')), n.pw);
  c.show(n.install, false);
  c.show(n.pwLabel, false);
  c.add(c.root, c.el('h1', '', c.t('page.update.title')), c.el('p', 'muted', c.t('update.intro')),
    c.add(c.el('section', 'card'), n.installed, n.state, button(c.t('update.check'), () => act('/api/update/check', false)),
      n.pwLabel, n.install, n.msg));
}

function stateText(s, p) {
  switch (s) {
    case 'available': return c.t('update.state.available', p);
    case 'uptodate': return c.t('update.state.uptodate', p);
    case 'staged': return c.t('update.state.staged', p);
    case 'done': return c.t('update.state.done', p);
    case 'rolled_back': return c.t('update.state.rolled_back', p);
    case 'failed': return c.t('update.state.failed', p);
    default: return c.t('update.state.idle', p);
  }
}

function errorText(e) {
  switch (e) {
    case 'no_release_key': return c.t('update.error.no_release_key');
    case 'bad_signature': return c.t('update.error.bad_signature');
    case 'bad_manifest': return c.t('update.error.bad_manifest');
    case 'no_arch': return c.t('update.error.no_arch');
    case 'not_newer': return c.t('update.error.not_newer');
    case 'unknown_installed': return c.t('update.error.unknown_installed');
    case 'bad_file': return c.t('update.error.bad_file');
    case 'bad_redirect': return c.t('update.error.bad_redirect');
    case 'fetch_failed': return c.t('update.error.fetch_failed');
    case 'rolled_back': return c.t('update.error.rolled_back');
    case 'failed': return c.t('update.error.failed');
    default: return '';
  }
}

function show(d) {
  const s = word(d.state);
  let text = stateText(s, { version: str(d.version).slice(0, 64), commit: hex(d.commit) });
  const e = errorText(word(d.error));
  if (e) text += ' ' + e;
  c.bind(n.state, text);
  c.bind(n.installed, hex(d.installed) ? c.t('update.installed', { commit: hex(d.installed) }) : '');
  const offer = s === 'available' && d.available === true;
  c.show(n.install, offer);
  c.show(n.pwLabel, offer);
}

async function act(path, withPw) {
  const mine = c;
  const body = withPw ? { current_password: n.pw.value } : {};
  n.pw.value = '';
  c.say(n.msg, '');
  try {
    const d = obj(await c.post(path, body));
    if (c === mine && n) show(d);
  } catch (e) {
    if (c === mine && n) c.say(n.msg, e.code === 'bad_credentials' ? 'update.wrong_pw' : e.key || 'error.unreachable');
  }
}

async function load() {
  const mine = c;
  try {
    const d = obj(await c.api('/api/update'));
    if (c === mine && n) show(d);
  } catch (e) {
    if (c === mine && n) c.say(n.msg, e.key || 'error.unreachable');
  }
}

export default {
  id: 'update',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
