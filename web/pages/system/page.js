// The system page of the router (package RTUI2): the firmware update and the factory reset,
// both done by the box's root helper. An update: the image file and its signature file are
// chosen, the box is asked to make room (password), the image is sent as it is, and the box
// checks it (size, signature with the NMB image key, sysupgrade -T) and shows its version and
// SHA-256; only then can it be flashed (password again), keeping the settings. The page keeps
// no timer: the helper's state is asked again at each live status line while a step is open.
// The factory reset needs a first click, the typed word and the password.

let c = null;
let n = null;
let open = false; // a step of the page is in work: the state is asked at each status line

const STEPS = ['ready', 'verifying', 'asked'];

function field(label, input) {
  return c.add(c.el('label', '', label), input);
}

function input(type, name) {
  const i = c.el('input');
  i.type = type;
  i.name = name;
  return i;
}

function button(text, on) {
  const b = c.el('button', '', text);
  b.type = 'button';
  b.addEventListener('click', on);
  return b;
}

function build() {
  n = { state: c.el('p'), detail: c.el('p', 'muted'), msg: c.el('p', 'notice'),
    image: input('file', 'image'), sig: input('file', 'sig'), pw: input('password', 'password'),
    pw2: input('password', 'password'), word: input('text', 'word'), pw3: input('password', 'password'),
    resetForm: c.el('div') };
  n.msg.setAttribute('role', 'alert');
  n.image.accept = '.bin';
  n.sig.accept = '.sig';
  for (const p of [n.pw, n.pw2, n.pw3]) p.autocomplete = 'current-password';
  n.word.autocomplete = 'off';
  n.send = button(c.t('system.fw_send'), prepare);
  n.flash = button(c.t('system.fw_flash'), flash);
  n.cancel = button(c.t('system.fw_cancel'), cancel);
  n.resetOpen = button(c.t('system.reset_open'), () => c.show(n.resetForm, true));
  n.reset = button(c.t('system.reset_do'), reset);
  n.flashForm = c.add(c.el('div'), field(c.t('system.password'), n.pw2), n.flash);
  c.add(n.resetForm, c.el('p', 'notice', c.t('system.reset_warn')), c.el('p', '', c.t('system.reset_type', { word: 'RESET' })),
    field(c.t('system.reset_word'), n.word), field(c.t('system.password'), n.pw3), n.reset);
  c.show(n.msg, false);
  c.show(n.flashForm, false);
  c.show(n.resetForm, false);
  c.add(c.root, c.el('h1', '', c.t('page.system.label')),
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('system.fw_title')), c.el('p', 'muted', c.t('system.fw_intro')), n.state, n.detail,
      field(c.t('system.fw_image'), n.image), field(c.t('system.fw_sig'), n.sig), field(c.t('system.password'), n.pw), n.send, n.flashForm, n.cancel),
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('system.reset_title')), n.resetOpen, n.resetForm),
    n.msg, c.el('p', 'hint', c.t('login.hint_plain_http')));
}

function say(text) {
  c.show(n.msg, Boolean(text));
  c.bind(n.msg, text);
}

// fault(e): a refusal of the box, shown by the shell's notice line.
function fault(e) {
  say('');
  c.notice(e.key || 'error.unreachable');
}

// stateText(st), whyText(code): the helper's state and refusal code in the page's own texts (an
// unknown one is shown as it is).
function stateText(st) {
  switch (st) {
    case 'asked': return c.t('system.st_asked');
    case 'failed': return c.t('system.st_failed');
    case 'flashing': return c.t('system.st_flashing');
    case 'idle': return c.t('system.st_idle');
    case 'ready': return c.t('system.st_ready');
    case 'resetting': return c.t('system.st_resetting');
    case 'verified': return c.t('system.st_verified');
    case 'verifying': return c.t('system.st_verifying');
    default: return st;
  }
}

function whyText(code) {
  switch (code) {
    case 'bad_sig': return c.t('system.why_bad_sig');
    case 'bad_size': return c.t('system.why_bad_size');
    case 'canceled': return c.t('system.why_canceled');
    case 'flash_failed': return c.t('system.why_flash_failed');
    case 'memory_low': return c.t('system.why_memory_low');
    case 'no_signature': return c.t('system.why_no_signature');
    case 'refused': return c.t('system.why_refused');
    case 'short': return c.t('system.why_short');
    case 'test_failed': return c.t('system.why_test_failed');
    case 'timeout': return c.t('system.why_timeout');
    default: return code;
  }
}

// show(body): the helper's answer.
function show(body) {
  const st = typeof body.state === 'string' ? body.state : '';
  c.bind(n.state, stateText(st));
  const parts = [];
  if (typeof body.code === 'string' && body.code && body.code !== 'ok') parts.push(whyText(body.code));
  if (typeof body.version === 'string' && body.version) parts.push(body.version);
  if (typeof body.sha256 === 'string' && body.sha256) parts.push('SHA-256 ' + body.sha256);
  if (typeof body.mem_kb === 'number') parts.push(body.mem_kb + ' kB');
  c.bind(n.detail, parts.join(' · '));
  c.show(n.flashForm, st === 'verified' && body.mine === true);
  open = STEPS.includes(st) || (st === 'verified' && body.mine === true);
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/system');
    if (c !== mine || !n) return;
    show(body);
    if (body.state === 'ready' && body.mine === true && n.pending) {
      const file = n.pending;
      n.pending = null;
      await send(file);
    }
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

// signature(file): the second line of a usign signature file ('' when it has none).
async function signature(file) {
  const lines = (await file.text()).split('\n');
  return lines.length >= 2 ? lines[1].trim() : '';
}

async function act(path, fields, okText) {
  const mine = c;
  try {
    const body = await c.post(path, fields);
    if (c !== mine || !n) return false;
    show(body);
    say(okText);
    return true;
  } catch (e) {
    if (c !== mine || !n) return false;
    fault(e);
    return false;
  }
}

async function prepare() {
  const file = n.image.files && n.image.files[0];
  const sigFile = n.sig.files && n.sig.files[0];
  if (!file || !sigFile) {
    c.notice('error.bad_request');
    return;
  }
  const fields = { size: String(file.size), sig: await signature(sigFile), password: n.pw.value };
  n.pw.value = '';
  n.pending = file;
  if (!(await act('/api/system/firmware/prepare', fields, ''))) n.pending = null;
  open = true;
}

async function send(file) {
  say('');
  const mine = c;
  try {
    const body = await c.upload('/api/system/firmware/upload', file);
    if (c !== mine || !n) return;
    show(body);
  } catch (e) {
    if (c === mine && n) fault(e);
  }
}

async function flash() {
  const pw = n.pw2.value;
  n.pw2.value = '';
  if (await act('/api/system/firmware/flash', { password: pw }, c.t('system.fw_flashing'))) open = false;
}

async function cancel() {
  n.pending = null;
  await act('/api/system/firmware/cancel', null, '');
}

async function reset() {
  const fields = { word: n.word.value, password: n.pw3.value };
  n.pw3.value = '';
  if (await act('/api/system/factory-reset', fields, c.t('system.reset_done'))) c.show(n.resetForm, false);
}

export default {
  id: 'system',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {
    if (open) load();
  },
  unmount() {
    c = null;
    n = null;
    open = false;
  },
};
