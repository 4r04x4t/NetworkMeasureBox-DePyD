// The settings page (package RT-WEB-2): the speed test settings the box lets this page change;
// RTUI2 adds one switch each for the Cloudflare and fast.com engines of a person's test (the key
// speedtest.mixed_engines: the other engines of the list stay as they are; fast.com only when
// switched on). Each field shows where its value comes from (the file on the box, this page, or the
// default) and its range. A change needs the password again and is sent as a form body; the
// box checks every value and refuses, never corrects. Only changed fields are sent.

let c = null;
let n = null;
let loaded = null;

function words() {
  return {
    label: {
      server: c.t('settings.server'), port: c.t('settings.port'), duration: c.t('settings.duration'), streams: c.t('settings.streams'),
      direction: c.t('settings.direction'), schedule: c.t('settings.schedule'), interval: c.t('settings.interval'), daily_cap: c.t('settings.daily_cap'),
      mixed_engines: c.t('settings.mixed_engines'),
    },
    engine: { cloudflare: c.t('settings.engine_cloudflare'), fastcom: c.t('settings.engine_fastcom') },
    option: {
      both: c.t('settings.opt_both'), download: c.t('settings.opt_download'), upload: c.t('settings.opt_upload'),
      true: c.t('settings.opt_true'), false: c.t('settings.opt_false'),
    },
    source: { file: c.t('settings.source_file'), web: c.t('settings.source_web'), default: c.t('settings.source_default') },
    reason: {
      range: c.t('settings.bad_range'), type: c.t('settings.bad_type'), enum: c.t('settings.bad_type'),
      name_not_resolved: c.t('settings.bad_name'), address_refused: c.t('settings.bad_address'), locked_by_file: c.t('settings.locked'),
    },
    state: { refused: c.t('settings.state_refused'), no_stick: c.t('settings.state_no_stick') },
  };
}

function build() {
  n = { w: words(), rows: c.el('div'), form: c.el('form', 'login'), msg: c.el('p', 'notice'), state: c.el('p', 'muted'), inputs: new Map() };
  n.msg.setAttribute('role', 'alert');
  n.pw = c.el('input');
  n.pw.type = 'password';
  n.pw.name = 'password';
  n.pw.autocomplete = 'current-password';
  n.pw.required = true;
  n.save = c.el('button', '', c.t('settings.save'));
  n.save.type = 'submit';
  n.reset = c.el('button', '', c.t('settings.reset'));
  n.reset.type = 'button';
  c.show(n.msg, false);
  c.show(n.form, false);
  c.add(n.form, n.rows, c.add(c.el('label', '', c.t('settings.password')), n.pw), n.save, n.reset, n.msg, c.el('p', 'hint', c.t('login.hint_plain_http')));
  n.form.addEventListener('submit', (e) => {
    e.preventDefault();
    send('/api/settings/save', changed());
  });
  n.reset.addEventListener('click', () => send('/api/settings/reset', {}));
  c.add(c.root, c.el('h1', '', c.t('page.settings.title')), c.el('p', 'muted', c.t('settings.intro')), n.state, n.form);
}

function control(v) {
  if (!Array.isArray(v.options) || !v.options.length) return c.el('input');
  const sel = c.el('select');
  for (const o of v.options) {
    const opt = c.el('option', '', n.w.option[o] || o);
    opt.value = o;
    sel.appendChild(opt);
  }
  return sel;
}

// switches(v): the engine switches of mixed_engines; get() is the list with the switched words
// set or taken out and every other word kept in its place.
function switches() {
  const box = c.el('span');
  const on = new Map();
  for (const w of SWITCHED) {
    const cb = c.el('input');
    cb.type = 'checkbox';
    on.set(w, cb);
    c.add(box, c.add(c.el('label', '', n.w.engine[w]), cb));
  }
  let words = [];
  return {
    node: box,
    set(text) {
      words = String(text).split(',').filter(Boolean);
      for (const [w, cb] of on) cb.checked = words.includes(w);
    },
    get() {
      const out = words.filter((w) => !on.has(w) || on.get(w).checked);
      for (const [w, cb] of on) if (cb.checked && !out.includes(w)) out.push(w);
      return out.join(',');
    },
    disable(off) {
      for (const cb of on.values()) cb.disabled = off;
    },
  };
}

const SWITCHED = ['cloudflare', 'fastcom'];

// plain(v): a field of one input or select.
function plain(v) {
  const input = control(v);
  input.name = v.field;
  return {
    node: input,
    set(text) {
      input.value = String(text);
    },
    get() {
      return input.value;
    },
    disable(off) {
      input.disabled = off;
    },
  };
}

function hint(v) {
  const parts = [n.w.source[v.source] || ''];
  if (typeof v.max === 'number') parts.push(c.t('settings.range', { min: typeof v.min === 'number' ? v.min : 0, max: v.max }));
  if (v.locked === true) parts.push(n.w.reason.locked_by_file);
  return parts.filter(Boolean).join(' · ');
}

// fill(body): the fields of an answer, made once and updated in place.
function fill(body) {
  const list = Array.isArray(body.values) ? body.values : [];
  loaded = new Map();
  for (const v of list) {
    if (typeof v.field !== 'string' || typeof n.w.label[v.field] !== 'string') continue;
    let row = n.inputs.get(v.field);
    if (!row) {
      row = v.field === 'mixed_engines' ? switches() : plain(v);
      row.hint = c.el('span', 'hint');
      n.inputs.set(v.field, row);
      c.add(n.rows, c.add(c.el('label', '', n.w.label[v.field]), row.node, row.hint));
    }
    row.set(v.value);
    row.locked = v.locked === true;
    row.disable(row.locked);
    c.bind(row.hint, hint(v));
    loaded.set(v.field, row.get());
  }
  c.bind(n.state, n.w.state[body.web_settings] || '');
  c.show(n.form, true);
}

function changed() {
  const out = {};
  for (const [name, row] of n.inputs) {
    if (!row.locked && row.get() !== loaded.get(name)) out[name] = row.get();
  }
  return out;
}

function say(text) {
  c.show(n.msg, Boolean(text));
  c.bind(n.msg, text);
}

async function send(path, fields) {
  const mine = c;
  n.save.disabled = true;
  n.reset.disabled = true;
  fields.password = n.pw.value;
  n.pw.value = '';
  let text = c.t('settings.saved');
  try {
    const body = await c.post(path, fields);
    if (c !== mine || !n) return;
    fill(body);
  } catch (e) {
    if (c !== mine || !n) return;
    const label = e.code === 'invalid' ? n.w.label[e.field] : '';
    let why = n.w.reason[e.reason];
    if (typeof why !== 'string') why = c.t('settings.bad_other');
    text = typeof label === 'string' && label ? c.t('settings.bad_value', { field: label, reason: why }) : '';
    if (!text) c.notice(e.key || 'error.unreachable');
  }
  say(text);
  n.save.disabled = false;
  n.reset.disabled = false;
}

async function load() {
  const mine = c;
  try {
    const body = await c.api('/api/settings');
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
