// The settings backup page of the general build, at /backup. POST /api/backup/export {secrets,
// current_password} answers the file as JSON: the page saves it as a download and keeps it
// nowhere. A restore reads a chosen file, sends it compact to POST /api/backup/check (a dry run:
// the diff) and, after the owner's password, to POST /api/backup/restore, which answers the same
// diff with each change's result. Every value is text.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const list = (v) => (Array.isArray(v) ? v : []);
const MAX_FILE = 512 * 1024;

function input(name, type) {
  const i = c.el('input');
  i.name = name;
  if (type) i.type = type;
  if (type === 'password') {
    i.autocomplete = 'current-password';
    i.maxLength = 128;
  }
  return i;
}

function button(label, run) {
  const b = c.el('button', '', label);
  b.type = 'button';
  b.addEventListener('click', run);
  return b;
}

function card(title, ...parts) {
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', title), ...parts));
}

function build() {
  n = { secrets: input('secrets', 'checkbox'), pw: input('current_password', 'password'), msg: c.el('p', 'notice'),
    file: input('archive', 'file'), rpw: input('restore_password', 'password'), rmsg: c.el('p', 'notice'),
    summary: c.el('p', 'muted'), body: c.el('tbody'), text: '' };
  n.file.accept = '.json,application/json';
  for (const m of [n.msg, n.rmsg]) m.setAttribute('role', 'alert');
  n.pwLabel = c.add(c.el('label', '', c.t('backup.your_pw')), n.pw);
  c.show(n.pwLabel, false);
  n.secrets.addEventListener('change', () => c.show(n.pwLabel, n.secrets.checked));
  n.file.addEventListener('change', () => check());
  n.restore = button(c.t('backup.restore'), () => restore());
  c.show(n.restore, false);
  const head = c.el('tr');
  for (const k of [c.t('backup.col_part'), c.t('backup.col_item'), c.t('backup.col_was'), c.t('backup.col_will'), c.t('backup.col_what')]) {
    head.appendChild(c.el('th', '', k));
  }
  n.table = c.add(c.el('div', 'scroll'), c.add(c.el('table'), c.add(c.el('thead'), head), n.body));
  c.show(n.table, false);
  c.add(c.root, c.el('h1', '', c.t('page.backup.title')), c.el('p', 'muted', c.t('backup.intro')));
  card(c.t('backup.export_title'), c.el('p', 'hint', c.t('backup.export_hint')),
    c.add(c.el('label'), n.secrets, c.el('span', '', c.t('backup.include_hidden'))), c.el('p', 'hint', c.t('backup.hidden_hint')),
    n.pwLabel, button(c.t('backup.download'), () => download()), n.msg);
  card(c.t('backup.restore_title'), c.el('p', 'hint', c.t('backup.restore_hint')), c.el('p', 'hint', c.t('backup.after_restore')),
    c.add(c.el('label', '', c.t('backup.file')), n.file), n.summary, n.table,
    c.add(c.el('label', '', c.t('backup.your_pw')), n.rpw), n.restore, n.rmsg);
}

function errKey(e) {
  switch (e.code) {
    case 'bad_credentials': return 'backup.wrong_pw';
    case 'invalid': return 'backup.bad_file';
    case 'unavailable': return 'backup.unreachable';
    default: return e.key || 'error.unreachable';
  }
}

function fileName() {
  const d = new Date();
  const two = (x) => String(x).padStart(2, '0');
  return 'nmb-settings_' + d.getFullYear() + two(d.getMonth() + 1) + two(d.getDate()) + '.json';
}

async function download() {
  const mine = c;
  const secrets = n.secrets.checked;
  const body = { secrets };
  if (secrets) body.current_password = n.pw.value;
  n.pw.value = '';
  c.say(n.msg, '');
  try {
    const out = await c.post('/api/backup/export', body);
    if (c !== mine || !n) return;
    const a = c.el('a');
    const url = URL.createObjectURL(new Blob([JSON.stringify(out, null, 1)], { type: 'application/json' }));
    a.href = url;
    a.download = fileName();
    a.click();
    URL.revokeObjectURL(url);
    c.say(n.msg, secrets ? 'backup.saved_hidden' : 'backup.saved');
  } catch (e) {
    if (c === mine && n) c.say(n.msg, errKey(e));
  }
}

async function check() {
  const mine = c;
  const f = n.file.files && n.file.files[0];
  n.text = '';
  c.show(n.restore, false);
  c.show(n.table, false);
  c.bind(n.summary, '');
  c.say(n.rmsg, '');
  if (!f) return;
  if (f.size > MAX_FILE) return c.say(n.rmsg, 'backup.bad_file');
  try {
    const text = JSON.stringify(JSON.parse(await f.text()));
    const d = obj(await c.post('/api/backup/check', { archive: text }));
    if (c !== mine || !n) return;
    n.text = text;
    fill(d);
    c.show(n.restore, list(d.changes).some((x) => obj(x).apply === true));
  } catch (e) {
    if (c === mine && n) c.say(n.rmsg, e instanceof SyntaxError ? 'backup.bad_file' : errKey(e));
  }
}

function partName(p) {
  const names = { config: c.t('backup.part_config'), overrides: c.t('backup.part_overrides'),
    adblock: c.t('backup.part_adblock'), wireguard: c.t('backup.part_wireguard') };
  return names[p] || p;
}

function what(x) {
  if (x.result === 'done') return c.t('backup.result_done');
  if (str(x.result)) return c.t('backup.result_failed', { code: str(x.result) });
  if (x.apply === true) return c.t('backup.will_apply');
  const why = { root_file: c.t('backup.why_root_file'), never_stopped: c.t('backup.why_never_stopped'),
    name_taken: c.t('backup.why_name_taken'), kept: c.t('backup.why_kept') };
  return why[str(x.why)] || '';
}

function fill(d) {
  const changes = list(d.changes).map(obj);
  const made = c.fmt.time(d.made_ts * 1000) || '';
  let s = c.t('backup.summary', { made, n: changes.length });
  if (list(d.missing).length) s += ' ' + c.t('backup.missing', { parts: list(d.missing).map((p) => partName(str(p))).join(', ') });
  c.bind(n.summary, s);
  n.body.replaceChildren();
  for (const x of changes) {
    const tr = c.el('tr');
    for (const v of [partName(str(x.part)), str(x.item), str(x.was), str(x.will), what(x)]) tr.appendChild(c.el('td', '', v));
    n.body.appendChild(tr);
  }
  c.show(n.table, changes.length > 0);
  if (!changes.length) c.say(n.rmsg, 'backup.no_changes');
}

async function restore() {
  const mine = c;
  const body = { archive: n.text, current_password: n.rpw.value };
  n.rpw.value = '';
  c.say(n.rmsg, '');
  try {
    const d = obj(await c.post('/api/backup/restore', body));
    if (c !== mine || !n) return;
    fill(d);
    c.show(n.restore, false);
    const failed = list(d.changes).some((x) => str(obj(x).result) && obj(x).result !== 'done');
    c.say(n.rmsg, failed ? 'backup.restored_partly' : 'backup.restored');
  } catch (e) {
    if (c === mine && n) c.say(n.rmsg, errKey(e));
  }
}

export default {
  id: 'backup',
  mount(ctx) {
    c = ctx;
    build();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
