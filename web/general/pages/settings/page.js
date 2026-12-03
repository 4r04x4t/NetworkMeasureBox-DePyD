// The speed test settings page of the general build (U-01-2 on S-02d config.get / config.set), at
// /speed/settings. GET /api/config gives the values flat by their API names, config_meta[name]
// {source, locked, min, max, allowed} and web_settings (the state of the page's settings: off,
// no_stick, none, applied, refused). A save sends only the changed members and current_password
// as POST /api/config; its answer {saved_keys, ...} is followed by a new GET. "Remove the
// settings of this page" sends {clear: [names set on this page], current_password}. A refusal 400
// invalid lists every issue {field, code} at once; the other codes are shown by their texts. The
// box checks every value and refuses, never corrects.

let c = null;
let n = null;
let loaded = null;

// pick: a word for a code the box sent; only the table's own keys (no prototype member).
const pick = (table, key) => (typeof key === 'string' && Object.hasOwn(table, key) ? table[key] : undefined);
const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const isNum = (v) => typeof v === 'number' && Number.isFinite(v);

function words() {
  return {
    label: {
      iperf_target_host: c.t('settings.server'), iperf_port: c.t('settings.port'), iperf_duration: c.t('settings.duration'),
      iperf_parallel: c.t('settings.streams'), 'iperf.auto_direction': c.t('settings.direction'), iperf_automated_enabled: c.t('settings.schedule'),
      'speedtest.iperf3_interval_min': c.t('settings.interval'), 'speedtest.daily_data_limit_mb': c.t('settings.daily_cap'),
    },
    option: {
      both: c.t('settings.opt_both'), download: c.t('settings.opt_download'), upload: c.t('settings.opt_upload'),
      true: c.t('settings.opt_true'), false: c.t('settings.opt_false'),
    },
    source: { file: c.t('settings.source_file'), web: c.t('settings.source_web'), default: c.t('settings.source_default') },
    state: { off: c.t('settings.state_off'), refused: c.t('settings.state_refused'), no_stick: c.t('settings.state_no_stick') },
  };
}

function build() {
  n = { w: words(), rows: c.el('div'), form: c.el('form', 'login'), msg: c.el('p', 'notice'), issues: c.el('ul', 'notice'), state: c.el('p', 'muted'), inputs: new Map() };
  n.msg.setAttribute('role', 'alert');
  n.pw = c.el('input');
  n.pw.type = 'password';
  n.pw.name = 'current_password';
  n.pw.autocomplete = 'current-password';
  n.pw.maxLength = 128;
  n.pw.required = true;
  n.save = c.el('button', '', c.t('settings.save'));
  n.save.type = 'submit';
  n.reset = c.el('button', '', c.t('settings.reset'));
  n.reset.type = 'button';
  c.show(n.msg, false);
  c.show(n.issues, false);
  c.show(n.form, false);
  c.add(n.form, n.rows, c.add(c.el('label', '', c.t('settings.password')), n.pw), n.save, n.reset, n.issues, n.msg, c.el('p', 'hint', c.t('login.hint_plain_http')));
  n.form.addEventListener('submit', (e) => {
    e.preventDefault();
    send(changed());
  });
  n.reset.addEventListener('click', () => send({ clear: fromWeb() }));
  c.add(c.root, c.el('h1', '', c.t('page.settings.title')), c.el('p', 'muted', c.t('settings.intro')), n.state, n.form);
}

function control(m) {
  const allowed = Array.isArray(m.allowed) ? m.allowed.filter((o) => typeof o === 'string') : [];
  if (!allowed.length) return c.el('input');
  const sel = c.el('select');
  for (const o of allowed) {
    const opt = c.el('option', '', pick(n.w.option, o) || o);
    opt.value = o;
    sel.appendChild(opt);
  }
  return sel;
}

function hint(m) {
  const parts = [pick(n.w.source, m.source) || ''];
  if (isNum(m.min) && isNum(m.max)) parts.push(c.t('settings.range', { min: m.min, max: m.max }));
  if (m.locked === true) parts.push(c.t('settings.locked'));
  return parts.filter(Boolean).join(' · ');
}

// text: a value of config.get as the field's text; null (not set) is empty.
function text(v) {
  if (v === null || v === undefined) return '';
  return typeof v === 'object' ? '' : String(v);
}

// fill(body): the fields of config.get, made once and updated in place.
function fill(body) {
  const metas = obj(body.config_meta);
  loaded = new Map();
  for (const name of Object.keys(n.w.label)) {
    if (!Object.hasOwn(body, name) || !Object.hasOwn(metas, name)) continue;
    const m = obj(metas[name]);
    let row = n.inputs.get(name);
    if (!row) {
      row = { input: control(m), hint: c.el('span', 'hint'), source: '' };
      row.input.name = name;
      n.inputs.set(name, row);
      c.add(n.rows, c.add(c.el('label', '', n.w.label[name]), row.input, row.hint));
    }
    row.input.value = text(body[name]);
    row.input.disabled = m.locked === true || body.web_settings === 'off';
    row.source = typeof m.source === 'string' ? m.source : '';
    c.bind(row.hint, hint(m));
    loaded.set(name, text(body[name]));
  }
  const off = body.web_settings === 'off';
  c.bind(n.state, pick(n.w.state, body.web_settings) || '');
  n.save.disabled = off;
  n.reset.disabled = off || fromWeb().length === 0;
  c.show(n.form, true);
}

function changed() {
  const out = {};
  for (const [name, row] of n.inputs) {
    if (!row.input.disabled && row.input.value !== loaded.get(name)) out[name] = row.input.value;
  }
  return out;
}

function fromWeb() { return Array.from(n.inputs).filter(([, row]) => row.source === 'web').map(([name]) => name); }

// showIssues: every refused member at once, by its label and the text of its code.
function showIssues(issues) {
  n.issues.replaceChildren();
  for (const i of issues) {
    const label = pick(n.w.label, i.field) || (i.field.startsWith('clear[') ? c.t('settings.reset') : i.field);
    n.issues.appendChild(c.el('li', '', c.t('settings.bad_value', { field: label, reason: c.code('issue', i.code) })));
  }
  c.show(n.issues, issues.length > 0);
}

function refused(e) {
  if (e.code === 'invalid' && e.issues.length) {
    showIssues(e.issues);
    return c.say(n.msg, 'settings.not_saved');
  }
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(n.msg, 'shell.retry_after', { n: e.retry });
  if (e.code === 'bad_credentials') return c.say(n.msg, 'settings.bad_password');
  return c.say(n.msg, e.key || 'error.unreachable');
}

async function send(fields) {
  const mine = c;
  n.save.disabled = true;
  n.reset.disabled = true;
  showIssues([]);
  c.say(n.msg, '');
  fields.current_password = n.pw.value;
  n.pw.value = '';
  try {
    const body = await c.post('/api/config', fields);
    fields.current_password = '';
    if (c !== mine || !n) return;
    const saved = Array.isArray(body.saved_keys) ? body.saved_keys.length : 0;
    await load();
    if (c === mine && n) c.say(n.msg, saved ? 'settings.saved' : 'settings.unchanged');
  } catch (e) {
    fields.current_password = '';
    if (c !== mine || !n) return;
    refused(e);
    n.save.disabled = false;
    n.reset.disabled = fromWeb().length === 0;
  }
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/config');
    if (c === mine && n) fill(body);
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

export default {
  id: 'settings',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
    loaded = null;
  },
};
