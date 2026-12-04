// The appearance page of the general build, at /appearance (package P-09s; brief P-09 5.3-5.5,
// addendum P-09s 5; theme packages P-09t: the box's own packages, a preview of an offer before
// it is installed, and a quick way back to the default look): the built-in look first, then the installed theme add-ons, each with its
// colours, name, id, version, licence, signature state and state; Choose and Remove. "Add a
// theme" reads one file (a colour theme or a theme package, at most 26,634 bytes) and, if wanted, its detached signature (.sig, 64
// bytes), sends both in base64 to POST /api/theme/offer, shows the offer and installs it after a
// confirmation (a second tick when it is not signed). A theme changes colours only: it can never
// change a figure, a unit or a state word. Every value of the box is shown with textContent; a
// colour is used only when it is exactly #rrggbb.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');
const list = (v) => (Array.isArray(v) ? v : []);
const hex = (v) => (typeof v === 'string' && /^#[0-9a-f]{6}$/.test(v) ? v : '');
const word = (v) => (typeof v === 'string' && /^[a-z_]{1,40}$/.test(v) ? v : '');
const MAX_FILE = 26634;
const SIG_BYTES = 64;
const SWATCH = ['bg', 'surface_alt', 'text', 'text_muted', 'accent', 'ok', 'warn', 'fail', 'info', 'field_border'];
// The texts of the closed code lists, each named once (the build checks every key is used).
const STATES = {
  ok: () => c.t('appearance.state.ok'),
  in_use: () => c.t('appearance.state.in_use'),
  broken: () => c.t('appearance.state.broken'),
  unchecked: () => c.t('appearance.state.unchecked'),
  offered: () => c.t('appearance.state.offered'),
};
const CODES = {
  empty: () => c.t('appearance.code.empty'),
  too_large: () => c.t('appearance.code.too_large'),
  backslash: () => c.t('appearance.code.backslash'),
  not_ascii: () => c.t('appearance.code.not_ascii'),
  control_char: () => c.t('appearance.code.control_char'),
  syntax: () => c.t('appearance.code.syntax'),
  string_length: () => c.t('appearance.code.string_length'),
  depth: () => c.t('appearance.code.depth'),
  duplicate_member: () => c.t('appearance.code.duplicate_member'),
  missing_member: () => c.t('appearance.code.missing_member'),
  type: () => c.t('appearance.code.type'),
  format: () => c.t('appearance.code.format'),
  kind_mismatch: () => c.t('appearance.code.kind_mismatch'),
  id_grammar: () => c.t('appearance.code.id_grammar'),
  id_reserved: () => c.t('appearance.code.id_reserved'),
  name: () => c.t('appearance.code.name'),
  version: () => c.t('appearance.code.version'),
  licence_id: () => c.t('appearance.code.licence_id'),
  other_version: () => c.t('appearance.code.other_version'),
  color: () => c.t('appearance.code.color'),
  unknown_member: () => c.t('appearance.code.unknown_member'),
  contrast: () => c.t('appearance.code.contrast'),
  css_char: () => c.t('appearance.code.css_char'),
  css_word: () => c.t('appearance.code.css_word'),
  css_at_rule: () => c.t('appearance.code.css_at_rule'),
  css_function: () => c.t('appearance.code.css_function'),
  css_url: () => c.t('appearance.code.css_url'),
  layout: () => c.t('appearance.code.layout'),
  check_failed: () => c.t('appearance.code.check_failed'),
  signature_invalid: () => c.t('appearance.code.signature_invalid'),
  signed_not_canonical: () => c.t('appearance.code.signed_not_canonical'),
  pattern: () => c.t('appearance.code.pattern'),
};
const ERRS = {
  exists: () => c.t('appearance.err.exists'),
  full: () => c.t('appearance.err.full'),
  no_key: () => c.t('appearance.err.no_key'),
};

function button(label, run) {
  const b = c.el('button', '', label);
  b.type = 'button';
  b.addEventListener('click', run);
  return b;
}

function check(label) {
  const i = c.el('input');
  i.type = 'checkbox';
  return { box: i, label: c.add(c.el('label', 'check'), i, c.el('span', '', label)) };
}

function build() {
  n = { list: c.el('div', 'themes'), msg: c.el('p', 'notice'), file: c.el('input'), sig: c.el('input'), offer: c.el('div'),
    broken: c.el('p', 'muted'), omsg: c.el('p', 'notice') };
  for (const m of [n.msg, n.omsg]) m.setAttribute('role', 'alert');
  [n.file.type, n.file.accept, n.file.name] = ['file', '.json,.nmbtheme,application/json', 'theme_file'];
  [n.sig.type, n.sig.accept, n.sig.name] = ['file', '.sig', 'theme_sig'];
  n.dropBroken = button(c.t('appearance.remove_broken'), () => removeBroken());
  n.revert = button(c.t('appearance.revert'), () => select('amoled'));
  n.stop = button(c.t('appearance.preview_stop'), () => stopPreview());
  n.previewing = c.el('p', 'notice', c.t('appearance.previewing'));
  c.show(n.stop, false);
  c.show(n.previewing, false);
  c.add(c.root, c.el('h1', '', c.t('page.appearance.title')), c.el('p', 'muted', c.t('appearance.intro')),
    c.add(c.el('div', 'actions'), n.revert, n.stop), n.previewing,
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('appearance.list_title')), n.list, n.broken, n.dropBroken, n.msg),
    c.add(c.el('section', 'card'), c.el('h2', '', c.t('appearance.add_title')), c.el('p', 'hint', c.t('appearance.add_hint')),
      c.add(c.el('label', '', c.t('appearance.file')), n.file), c.add(c.el('label', '', c.t('appearance.sig')), n.sig),
      button(c.t('appearance.check'), () => offer()), n.omsg, n.offer));
}

// The colours are shown as disabled colour fields whose value is a checked #rrggbb: the build
// allows no style writes, and a field's value is no style.
function swatch(colors) {
  const box = c.el('div', 'swatches');
  for (const k of SWATCH) {
    const v = hex(colors[k]);
    if (!v) continue;
    const i = c.el('input', 'swatch');
    [i.type, i.value, i.disabled, i.tabIndex] = ['color', v, true, -1];
    i.setAttribute('aria-label', v);
    box.appendChild(i);
  }
  return box;
}

function stateText(s) {
  return Object.hasOwn(STATES, s) ? STATES[s]() : '';
}

function facts(x) {
  const t = obj(x);
  const parts = [str(t.id), str(t.version) && 'v' + str(t.version), str(t.licence) || c.t('appearance.no_licence'),
    t.signed === true ? c.t('appearance.signed') : c.t('appearance.unsigned'), stateText(word(t.state))];
  return parts.filter(Boolean).join(' · ');
}

// The box's own theme packages (P-09t): their names and hints are texts of the page, never the
// name in the file; an unknown built-in id is not shown.
const OWN = {
  'classic-router': { name: () => c.t('appearance.theme.classic_router'), hint: () => c.t('appearance.theme.classic_router_hint') },
  'gaming-router': { name: () => c.t('appearance.theme.gaming_router'), hint: () => c.t('appearance.theme.gaming_router_hint') },
};

function ownRow(t, effective) {
  const id = str(t.id);
  if (!Object.hasOwn(OWN, id)) return null;
  const acts = c.el('div', 'actions');
  if (id === effective) acts.appendChild(c.el('span', 'pill', c.t('appearance.in_use')));
  else acts.appendChild(button(c.t('appearance.choose'), () => select(id)));
  return c.add(c.el('div', 'theme-row'), swatch(obj(t.colors)),
    c.add(c.el('div'), c.el('strong', '', OWN[id].name()), c.el('p', 'muted', OWN[id].hint())), acts);
}

function themeRow(t, effective) {
  if (t.state === 'builtin') return ownRow(t, effective);
  const row = c.el('div', 'theme-row');
  const head = c.add(c.el('div'), c.el('strong', '', str(t.name)), c.el('p', 'muted', facts(t)));
  const acts = c.el('div', 'actions');
  if (t.state === 'ok') acts.appendChild(button(c.t('appearance.choose'), () => select(str(t.id))));
  if (str(t.id) === effective) acts.appendChild(c.el('span', 'pill', c.t('appearance.in_use')));
  acts.appendChild(button(c.t('appearance.remove'), () => remove(str(t.id), str(t.name))));
  return c.add(row, swatch(obj(t.colors)), head, acts);
}

function builtInRow(effective) {
  const row = c.el('div', 'theme-row');
  const acts = c.el('div', 'actions');
  if (effective === 'amoled') acts.appendChild(c.el('span', 'pill', c.t('appearance.in_use')));
  else acts.appendChild(button(c.t('appearance.choose'), () => select('amoled')));
  return c.add(row, c.add(c.el('div'), c.el('strong', '', c.t('appearance.builtin')), c.el('p', 'muted', c.t('appearance.builtin_hint'))), acts);
}

function show(d) {
  const eff = str(d.effective);
  n.list.replaceChildren(builtInRow(eff));
  for (const t of list(d.themes).map(obj)) { const row = themeRow(t, eff); if (row) n.list.appendChild(row); }
  const broken = typeof d.broken === 'number' && d.broken > 0 ? d.broken : 0;
  c.bind(n.broken, broken ? c.t('appearance.broken', { n: broken }) : '');
  c.show(n.dropBroken, broken > 0);
  showOffers(list(d.offers).map(obj));
}

function showOffers(offers) {
  n.offer.replaceChildren();
  for (const o of offers) {
    if (!/^[0-9a-f]{32}$/.test(str(o.offer))) continue;
    const trust = check(c.t('appearance.trust'));
    const replace = check(c.t('appearance.replace', { version: str(o.installed) }));
    const install = button(c.t('appearance.install'), () => installOffer(str(o.offer), trust.box.checked, replace.box.checked));
    const look = button(c.t('appearance.preview'), () => startPreview(str(o.offer), o));
    const box = c.add(c.el('div', 'theme-row'), swatch(obj(o.colors)), c.add(c.el('div'), c.el('strong', '', str(o.name)),
      c.el('p', 'muted', facts(o))));
    if (o.signed !== true) c.add(box, c.el('p', 'hint', c.t('appearance.unsigned_warn')), trust.label);
    if (str(o.installed)) box.appendChild(replace.label);
    n.offer.appendChild(c.add(box, c.add(c.el('div', 'actions'), look, install)));
  }
}

function codeText(code) {
  const w = word(code);
  return Object.hasOwn(CODES, w) ? CODES[w]() : '';
}

function errText(e) {
  if (Object.hasOwn(ERRS, e.code)) return ERRS[e.code]();
  if (e.reason === 'unsigned_needs_trust') return c.t('appearance.need_trust');
  if (e.reason) {
    const at = /^file\[(\d+)\]$/.exec(e.field || '');
    const words = e.issues.map((i) => {
      const m = /^file\[(\d+)\]$/.exec(i.field || '');
      return codeText(i.code) + (m ? ' ' + c.t('appearance.at', { at: m[1] }) : '');
    }).filter(Boolean);
    if (words.length) return words.join('; ');
    if (at) return '';
  }
  return '';
}

// report(node, e): the page's own words for a refusal, else the shell's text of its error key.
function report(node, e) {
  const own = errText(e);
  if (own) {
    c.show(node, true);
    c.bind(node, own);
  } else c.say(node, e.key || 'error.unreachable');
}

async function load() {
  const mine = c;
  try {
    const d = obj(await c.api('/api/theme'));
    if (c === mine && n) show(d);
  } catch (e) {
    if (c === mine && n) report(n.msg, e);
  }
}

async function readFile(input, most) {
  const f = input.files && input.files[0];
  if (!f) return null;
  if (f.size > most) throw new Error('size');
  const b = new Uint8Array(await f.arrayBuffer());
  let s = '';
  for (const x of b) s += String.fromCharCode(x);
  return btoa(s);
}

async function offer() {
  const mine = c;
  c.say(n.omsg, '');
  let file;
  let sig;
  try {
    file = await readFile(n.file, MAX_FILE);
    sig = await readFile(n.sig, SIG_BYTES);
  } catch (e) {
    return c.say(n.omsg, 'appearance.too_large');
  }
  if (!file) return c.say(n.omsg, 'appearance.pick_file');
  try {
    await c.post('/api/theme/offer', sig ? { file, sig } : { file });
    if (c === mine && n) load();
  } catch (e) {
    if (c === mine && n) report(n.omsg, e);
  }
  return undefined;
}

async function act(path, body) {
  const mine = c;
  try {
    const d = obj(await c.post(path, body));
    if (c !== mine || !n) return;
    if (d.unchosen === true) c.toast('appearance.unchosen', 'ok');
    previewing = false;
    c.show(n.stop, false);
    c.show(n.previewing, false);
    await c.theme();
    load();
  } catch (e) {
    if (c === mine && n) report(n.msg, e);
  }
}

// A preview shows a checked offer on this tab only; it ends with Stop preview, a choice, an
// install or leaving the page. Nothing is stored.
let previewing = false;
function startPreview(handle, o) {
  previewing = true;
  c.preview(handle, { layout: str(o.layout), density: str(o.density), icons: str(o.icons) });
  c.show(n.stop, true);
  c.show(n.previewing, true);
}
function stopPreview() {
  if (!previewing) return undefined;
  previewing = false;
  if (n) { c.show(n.stop, false); c.show(n.previewing, false); }
  return c.theme();
}

function installOffer(handle, trust, replace) { return act('/api/theme/install', { offer: handle, confirm: 'YES', trust, replace }); }
function select(id) { return act('/api/theme/select', { id }); }
function remove(id, name) {
  if (!window.confirm(c.t('appearance.remove_confirm', { name, id }))) return undefined;
  return act('/api/theme/remove', { id, confirm: 'YES' });
}
function removeBroken() {
  if (!window.confirm(c.t('appearance.remove_broken_confirm'))) return undefined;
  return act('/api/theme/remove_broken', { confirm: 'YES' });
}

export default {
  id: 'appearance',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() { stopPreview(); c = null; n = null; },
};
