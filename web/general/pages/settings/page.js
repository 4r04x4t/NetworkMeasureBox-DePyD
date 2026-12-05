// The settings page of the general build (U-01-2 on S-02d; package SETTINGS-ALL), at
// /speed/settings. GET /api/config/keys lists every active key of nmb.conf with its spec (type,
// range, allowed words, default, class, apply, confirm) and its state: editable (a key of the web
// table: an input here), read_only (the build reads it from root's nmb.conf only: its value is
// shown) or not_in_build (nothing of this build reads it: hidden behind a filter, no value).
// Every key has its label and help in the page language (config.<key>.label/.help, generated
// from keys.json). A secret is never sent: only set or not set. GET /api/config gives the
// editable values flat by their API names with config_meta[name] {source, locked, min, max,
// allowed} and web_settings (off, no_stick, none, applied, refused). A save sends only the
// changed members and current_password as POST /api/config, then reads both again; "Remove the
// settings of this page" sends {clear: [names set on this page], current_password}. A refusal 400
// invalid lists every issue {field, code} at once. The box checks every value, never corrects.
//
// Tailscale has its own page, /network/tailscale (TS-UI); this page links to it.

let c = null;
let n = null;
let loaded = null;

const keyName = (v) => (typeof v === 'string' && /^[a-z0-9_]{1,40}\.[a-z0-9_]{1,40}$/.test(v) ? v : '');

function vocabulary() {
  return {
    option: {
      both: c.t('settings.opt_both'), download: c.t('settings.opt_download'), upload: c.t('settings.opt_upload'),
      true: c.t('settings.opt_true'), false: c.t('settings.opt_false'),
      auto: c.t('common.opt_auto'), ethernet: c.t('settings.opt_ethernet'), wifi: c.t('common.wifi_title'), usb: c.t('settings.opt_usb'),
    },
    source: {
      file: c.t('settings.source_file'), web: c.t('settings.source_web'), default: c.t('settings.source_default'),
      invalid: c.t('settings.source_invalid'), unreadable: c.t('settings.source_unreadable'),
    },
    state: { off: c.t('settings.state_off'), refused: c.t('settings.state_refused'), no_stick: c.t('settings.state_no_stick') },
    kind: {
      editable: c.t('settings.state_editable'), read_only: c.t('settings.state_read_only'), not_in_build: c.t('settings.state_not_in_build'),
    },
  };
}

function build() {
  n = { w: vocabulary(), sections: c.el('div'), form: c.el('form', 'login'), msg: c.el('p', 'notice'), issues: c.el('ul', 'notice'),
    state: c.el('p', 'muted'), boot: c.el('p', 'muted'), inputs: new Map(), keys: [], byApi: new Map(), rows: new Map(), heads: new Map(), absent: false };
  n.msg.setAttribute('role', 'alert');
  n.pw = password('current_password');
  n.save = c.el('button', '', c.t('common.dd_save'));
  n.save.type = 'submit';
  n.reset = c.button(c.t('settings.reset'), () => send({ clear: fromWeb() }));
  n.filter = c.el('input');
  n.filter.type = 'checkbox';
  [n.filter.name, n.filter.dataset.nodirty] = ['show_absent', '1'];
  n.filter.addEventListener('change', () => {
    n.absent = n.filter.checked === true;
    draw();
  });
  c.show(n.msg, false);
  c.show(n.boot, false);
  c.show(n.issues, false);
  c.show(n.form, false);
  c.add(n.form, c.add(c.el('label'), n.filter, c.el('span', '', c.t('settings.filter_absent'))), n.sections,
    c.add(c.el('label', '', c.t('login.password')), n.pw), n.save, n.reset, n.issues, n.msg, c.el('p', 'hint', c.t('login.hint_plain_http')));
  n.form.addEventListener('submit', (e) => {
    e.preventDefault();
    send(changed());
  });
  const ts = c.el('a', '', c.t('settings.ts_moved'));
  ts.setAttribute('href', '/network/tailscale');
  c.add(c.root, c.el('h1', '', c.t('page.settings.title')), c.el('p', 'muted', c.t('settings.intro')), n.state, n.boot, n.form,
    c.add(c.el('section'), c.el('h2', '', c.t('code.addrrole.tailscale')), c.add(c.el('p'), ts)));
}

function password(name) {
  const pw = c.el('input');
  pw.type = 'password';
  pw.name = name;
  pw.autocomplete = 'current-password';
  pw.maxLength = 128;
  return pw;
}

function control(m, k) { // a choice of allowed words; a text field otherwise and for a list of words
  const allowed = c.words(m.allowed);
  if (!allowed.length || c.str(k && k.type).startsWith('list')) return c.el('input');
  const sel = c.el('select');
  for (const o of allowed) {
    const opt = c.el('option', '', c.pick(n.w.option, o) || o);
    opt.value = o;
    sel.appendChild(opt);
  }
  return sel;
}

// limits: the type, range, allowed words and length limits of a key, as one line.
function limits(k) {
  const parts = [c.t('settings.type', { type: c.str(k.type) })];
  if (c.isNum(k.min) && c.isNum(k.max)) parts.push(c.t('settings.range', { min: k.min, max: k.max }));
  else if (c.isNum(k.min)) parts.push(c.t('settings.at_least', { min: k.min }));
  else if (c.isNum(k.max)) parts.push(c.t('settings.at_most', { max: k.max }));
  const allowed = c.words(k.allowed);
  if (allowed.length) parts.push(c.t('settings.allowed', { list: allowed.map((o) => c.pick(n.w.option, o) || o).join(', ') }));
  if (c.isNum(k.maxlen) && k.maxlen > 0) parts.push(c.t('settings.max_len', { n: k.maxlen }));
  if (c.isNum(k.maxitems) && k.maxitems > 0) parts.push(c.t('settings.max_items', { n: k.maxitems }));
  return parts.join(' · ');
}

function defaultText(k) {
  if (k.default_rule === 'detect') return c.t('settings.default_detect');
  if (k.default_rule === 'generated') return c.t('settings.default_generated');
  if (typeof k.default !== 'string') return '';
  return c.t('settings.default', { value: k.default === '' ? c.t('settings.empty') : c.pick(n.w.option, k.default) || k.default });
}

function applyText(k) {
  const a = c.str(k.apply);
  const parts = [a.startsWith('restart:') ? c.t('settings.apply_restart', { component: a.slice(8) }) : c.t('settings.apply_live')];
  if (k.confirm === 'timed') parts.push(c.t('settings.confirm_timed'));
  return parts.join(' · ');
}

function valueText(k) {
  if (k.set === true) return c.t('settings.secret_set');
  if (k.set === false) return c.t('settings.secret_unset');
  const src = c.pick(n.w.source, k.source) || '';
  if (typeof k.value !== 'string') return src;
  const v = k.value === '' ? c.t('settings.empty') : c.pick(n.w.option, k.value) || k.value;
  return [c.t('settings.value', { value: v }), src].filter(Boolean).join(' · ');
}

// row: one key's block: its label, help, state, limits, default, apply and value.
function row(k) {
  const name = keyName(k.key);
  const r = { box: c.el('div', 'setting'), head: c.el('label', '', c.t('config.' + name + '.label')), help: c.el('p', 'hint', c.t('config.' + name + '.help')),
    meta: c.el('p', 'hint'), value: c.el('p', 'muted'), hint: c.el('span', 'hint') };
  r.box.dataset.key = name;
  c.add(r.box, r.head, r.help, r.meta, r.value);
  return r;
}

function fillRow(r, k) {
  r.box.dataset.state = c.str(k.state);
  c.bind(r.meta, [c.pick(n.w.kind, k.state) || '', limits(k), defaultText(k), applyText(k)].filter(Boolean).join(' · '));
  c.bind(r.value, k.state === 'editable' ? '' : valueText(k));
  c.show(r.box, k.state !== 'not_in_build' || n.absent);
}

// draw: the sections of the list, made once per key and updated in place.
function draw() {
  for (const k of n.keys) {
    const name = keyName(k.key);
    const sec = name.split('.')[0];
    if (!n.heads.has(sec)) {
      const h = c.el('h2', '', c.t('config.' + sec + '.label'));
      n.heads.set(sec, { h, keys: [] });
      c.add(n.sections, h);
    }
    let r = n.rows.get(name);
    if (!r) {
      r = row(k);
      n.rows.set(name, r);
      c.add(n.sections, r.box);
    }
    n.heads.get(sec).keys.push(k);
    fillRow(r, k);
  }
  for (const s of n.heads.values()) {
    c.show(s.h, n.absent || s.keys.some((k) => k.state !== 'not_in_build'));
    s.keys = [];
  }
}

// fillKeys(list): the list of config.keys; only well-formed entries, in section order.
function fillKeys(list) {
  const keys = (Array.isArray(list) ? list : []).filter((k) => k && typeof k === 'object' && keyName(k.key) && Object.hasOwn(n.w.kind, k.state)).slice(0, 512);
  n.keys = keys.sort((a, b) => (a.key < b.key ? -1 : 1));
  n.byApi = new Map(n.keys.filter((k) => k.state === 'editable' && typeof k.api === 'string').map((k) => [k.api, k]));
  draw();
}

function hint(m) {
  const parts = [c.pick(n.w.source, m.source) || ''];
  if (c.isNum(m.min) && c.isNum(m.max)) parts.push(c.t('settings.range', { min: m.min, max: m.max }));
  if (m.locked === true) parts.push(c.t('code.issue.locked_by_file'));
  return parts.filter(Boolean).join(' · ');
}

// text: a value of config.get as the field's text; null (not set) is empty.
function text(v) {
  if (v === null || v === undefined) return '';
  return typeof v === 'object' ? '' : String(v);
}

// fill(body): the inputs of config.get, put into the rows of their keys.
function fill(body) {
  const metas = c.obj(body.config_meta);
  loaded = new Map();
  for (const [api, k] of n.byApi) {
    const r = n.rows.get(keyName(k.key));
    if (!r || !Object.hasOwn(body, api) || !Object.hasOwn(metas, api)) continue;
    const m = c.obj(metas[api]);
    let f = n.inputs.get(api);
    if (!f) {
      f = { input: control(m, k), source: '' };
      f.input.name = api;
      n.inputs.set(api, f);
      c.add(r.head, f.input);
      c.add(r.box, r.hint);
    }
    f.input.value = text(body[api]);
    f.input.disabled = m.locked === true || body.web_settings === 'off';
    f.source = typeof m.source === 'string' ? m.source : '';
    c.bind(r.hint, hint(m));
    loaded.set(api, text(body[api]));
  }
  const off = body.web_settings === 'off';
  c.bind(n.state, c.pick(n.w.state, body.web_settings) || '');
  n.save.disabled = off || n.inputs.size === 0;
  n.reset.disabled = off || fromWeb().length === 0;
  c.show(n.form, true);
}

function changed() {
  const out = {};
  for (const [name, f] of n.inputs) {
    if (!f.input.disabled && f.input.value !== loaded.get(name)) out[name] = f.input.value;
  }
  return out;
}

function fromWeb() { return Array.from(n.inputs).filter(([, f]) => f.source === 'web').map(([name]) => name); }

function labelOf(field) {
  const k = n.byApi.get(field);
  if (k) return c.t('config.' + keyName(k.key) + '.label');
  return field.startsWith('clear[') ? c.t('settings.reset') : field;
}

// showIssues: every refused member at once, by its label and the text of its code.
function showIssues(issues) {
  n.issues.replaceChildren();
  for (const i of issues) {
    n.issues.appendChild(c.el('li', '', c.t('settings.bad_value', { field: labelOf(i.field), reason: c.code('issue', i.code) })));
  }
  c.show(n.issues, issues.length > 0);
}

function refused(e, msg) {
  if (e.code === 'invalid' && e.issues.length && msg === n.msg) {
    showIssues(e.issues);
    return c.say(msg, 'settings.not_saved');
  }
  if ((e.code === 'rate_limited' || e.code === 'login_locked') && e.retry !== null) return c.say(msg, 'shell.retry_after', { n: e.retry });
  if (e.code === 'bad_credentials') return c.say(msg, 'common.bad_password');
  return c.say(msg, e.key || 'error.unreachable');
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
    if (c === mine && n) c.say(n.msg, saved ? 'common.dd_saved' : 'common.unchanged');
  } catch (e) {
    fields.current_password = '';
    if (c !== mine || !n) return;
    refused(e, n.msg);
    n.save.disabled = false;
    n.reset.disabled = fromWeb().length === 0;
  }
}

// bootImport: the last import of the SD card's nmb.conf (the helper's status), read only; nothing
// when there was none.
function bootImport(body) {
  const b = body && body.boot;
  if (!b || !c.isNum(b.at)) return;
  const refused = c.words(b.refused);
  const line = c.t('settings.boot_import', { time: c.fmt.time(b.at * 1000) || '', keys: c.words(b.keys).length, refused: refused.length });
  n.boot.textContent = refused.length ? line + ' ' + refused.join(', ') : line;
  c.show(n.boot, true);
}

async function load() {
  const mine = c;
  c.api('/api/system/maintenance').then((body) => { if (c === mine && n) bootImport(body); }, () => {});
  try {
    const list = await c.api('/api/config/keys');
    if (c === mine && n) fillKeys(list.keys);
  } catch (e) {
    if (c === mine && n) c.notice('settings.keys_unavailable');
  }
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
