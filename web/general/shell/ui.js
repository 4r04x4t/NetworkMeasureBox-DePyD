// NetworkMeasureBox Web UI shell, part 1 of 2 (package UX): the DOM helpers and the feedback of the shell: the grouped menu and its toggle, the progress bar, busy buttons, toasts, field errors, unsaved changes. The build puts this file before shell/shell.js in one module (tools/webbuild), so both share one scope; nothing here runs at load.
const [TOAST_MS, TOAST_FAIL_MS, MAX_TOASTS] = [5000, 9000, 4];
// GROUPS: the menu in four groups by page id (UX); a page of no group stays after them.
const GROUPS = [['nav.overview', ['dashboard']], ['nav.measure', ['speed', 'automation', 'engines', 'iperf', 'outages']],
  ['nav.network', ['network', 'lanwan', 'protect', 'adblock', 'tailscale', 'vpn', 'openvpn', 'remote', 'devices', 'traceroute', 'ports', 'proxy']], ['nav.system', ['system', 'components', 'settings', 'appearance', 'devlog', 'backup', 'update', 'maint', 'storage', 'shellsw', 'account']]];
function el(tag, cls, text) {
  const e = doc.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined && text !== null) e.textContent = String(text);
  return e;
}
function add(parent, ...children) {
  for (const c of children) if (c) parent.appendChild(c);
  return parent;
}
function bind(node, value) {
  const s = value === null || value === undefined ? '' : String(value);
  if (node.textContent !== s) node.textContent = s;
}
function state(node, value) { if (node.dataset.state !== String(value || '')) node.dataset.state = String(value || ''); }
function show(node, on) { if (node.hidden === on) node.hidden = !on; }
function say(msg, key, params) { show(msg, Boolean(key)); bind(msg, key ? t(key, params) : ''); }
// rows(tbody, items, key, make, update): a keyed list patched in place (insert, move, remove).
function rows(body, items, key, make, update) {
  const have = new Map();
  for (const tr of Array.from(body.children)) have.set(tr.dataset.key, tr);
  let at = body.firstChild;
  for (const item of items) {
    const k = String(key(item));
    let tr = have.get(k);
    if (tr) have.delete(k);
    else {
      tr = make(item);
      tr.dataset.key = k;
      labelCells(body, tr);
    }
    update(tr, item);
    if (tr !== at) body.insertBefore(tr, at);
    else at = at.nextSibling;
  }
  for (const tr of have.values()) body.removeChild(tr);
}
// table(heads): a table in its scroll box with a heading row and an empty body: { body, el }.
function table(heads) {
  const head = el('tr');
  for (const h of heads) head.appendChild(el('th', '', h));
  const body = el('tbody');
  return { body, el: add(el('div', 'scroll'), add(el('table'), add(el('thead'), head), body)) };
}
// refill(body, items, make): every row made anew by make(item) through rows, so each cell is
// labelled with its column (stacked rows under 30rem); the body's generation keeps keys unique.
function refill(body, items, make) {
  const gen = String(Number(body.dataset.gen || 0) + 1);
  body.dataset.gen = gen;
  rows(body, items.map((x, i) => [i, x]), ([i]) => gen + ':' + i, ([, x]) => make(x), () => {});
}
// busy(d): the progress bar at the top while any request of the tab runs.
function busy(d) { inflight = Math.max(0, inflight + d); if (byId('busy')) show(byId('busy'), inflight > 0); }
// toast(key, kind, params): a short message at the bottom; it goes by itself or on a click.
function toast(key, kind, params) {
  const box = byId('toasts');
  if (!box || !key) return;
  const [m, fail] = [el('p', 'toast', t(key, params)), kind === 'fail'];
  const drop = () => m.parentNode && m.parentNode.removeChild(m);
  [m.dataset.state, m.tabIndex] = [fail ? 'failed' : 'ok', 0];
  m.setAttribute('role', fail ? 'alert' : 'status');
  m.addEventListener('click', drop);
  while (box.children.length >= MAX_TOASTS) box.removeChild(box.firstChild);
  box.appendChild(m);
  wait(fail ? TOAST_FAIL_MS : TOAST_MS).then(drop);
}
// arm(e): the button a click or a submit starts; valid until the end of the task (capture phase, so the page's own handler that posts at once still finds it).
function arm(e) {
  const tg = e.target instanceof Element ? e.target : null;
  const b = e.submitter || (tg && tg.closest ? tg.closest('button') : null);
  if (!b || b.tagName !== 'BUTTON' || b.id === 'logout' || b.id === 'navtoggle') return;
  trigger = b;
  wait(0).then(() => { if (trigger === b) trigger = null; });
}
// copyAddress(e): true for a click on the copy button of a donation address (package SUPPORT; the build's {{donate}}). The clipboard where the browser allows it (https or localhost); otherwise, or when it refuses, the address is selected for the owner's own copy.
function copyAddress(e) {
  const b = e.target instanceof Element ? e.target.closest('button[data-copy]') : null;
  if (!b) return false;
  const pick = () => {
    const code = b.parentNode && b.parentNode.querySelector('code');
    const sel = window.getSelection ? window.getSelection() : null;
    if (!code || !sel || !doc.createRange) return;
    const r = doc.createRange();
    r.selectNodeContents(code);
    sel.removeAllRanges();
    sel.addRange(r);
  };
  const clip = navigator.clipboard;
  if (!clip || !window.isSecureContext) pick();
  else clip.writeText(b.dataset.copy).then(() => toast('donate.copied'), pick);
  return true;
}
// onInput: a changed field of a page form is unsaved until a post started by a button succeeds.
function onInput(e) {
  const x = e.target;
  if (x && x.getAttribute && x.getAttribute('aria-invalid') === 'true') unmark(x);
  if (x && current && x.type !== 'password' && !(x.dataset && x.dataset.nodirty) && x.closest && x.closest('form')) dirty = true;
}
// leaving(): true when the open page may be left (no unsaved change, or the owner agrees).
function leaving() { return !dirty || window.confirm(t('shell.unsaved')) ? !(dirty = false) : false; }
// wait(ms): resolves after ms; a timer that cannot run code from a string.
function wait(ms) { return new Promise((done) => AbortSignal.timeout(ms).addEventListener('abort', done)); }
// groupMenu: the flat menu of the build put in its groups, each with a heading.
function groupMenu() {
  const nav = byId('menu');
  if (!nav || nav.dataset.grouped) return;
  nav.dataset.grouped = '1'; if (byId('navtoggle')) byId('navtoggle').setAttribute('aria-expanded', String(wide()));
  const links = new Map(Array.from(doc.querySelectorAll('.menu a')).map((a) => [a.getAttribute('href'), a]));
  for (const [key, ids] of GROUPS) {
    const list = ids.map((id) => man.pages.find((p) => p.id === id)).filter(Boolean).map((p) => links.get(p.path)).filter(Boolean);
    if (list.length) add(nav, add(el('div', 'group'), el('p', 'group-title', t(key)), ...list));
  }
}
const wide = () => Boolean(window.matchMedia && window.matchMedia('(min-width: 60rem)').matches);
// navOpen(on): the menu's state; on a narrow screen it is a panel over the page, on a wide one a side column that can be folded away.
function navOpen(on) {
  const b = byId('navtoggle');
  const w = wide();
  if (!b || !doc.body || (on === false && w)) return;
  const want = on === undefined ? !(w ? doc.body.dataset.nav !== 'folded' : doc.body.dataset.nav === 'open') : on;
  doc.body.dataset.nav = want ? 'open' : w ? 'folded' : '';
  b.setAttribute('aria-expanded', String(want));
}
function onKey(e) { if (e.key === 'Escape' && doc.body.dataset.nav === 'open' && !wide()) navOpen(false); }
// labelCells(body, tr): each cell of a new row carries its column's heading, so that under 30rem the
// table becomes stacked rows (app.css: table[data-stack]); the heading is the page's own text.
function labelCells(body, tr) {
  const table = body.parentNode;
  const head = table && table.firstChild && table.firstChild.tagName === 'THEAD' ? table.firstChild.firstChild : null;
  if (!head) return;
  table.dataset.stack = '1';
  Array.from(tr.children).forEach((td, i) => { if (head.children[i]) td.dataset.label = head.children[i].textContent; });
}
function walk(node, fn) { for (const x of Array.from(node.children || [])) { fn(x); walk(x, fn); } }
// clearErrors(form): the field errors of an earlier refusal go.
function clearErrors(form) {
  walk(form, (x) => { if (x.getAttribute('aria-invalid') === 'true') unmark(x); });
}
function unmark(x) {
  x.removeAttribute('aria-invalid');
  const e = x.nextSibling;
  if (e && e.className === 'field-error' && e.parentNode) e.parentNode.removeChild(e);
}
// fieldErrors(form, issues): each issue whose field names a control of the form marks that control
// (aria-invalid) and says the issue's text under it; the number of issues placed.
function fieldErrors(form, issues) {
  let placed = 0;
  walk(form, (x) => {
    const i = x.name && /^(INPUT|SELECT|TEXTAREA)$/.test(x.tagName) ? issues.find((v) => v.field === x.name) : null;
    if (!i || x.getAttribute('aria-invalid') === 'true') return;
    const e = el('p', 'field-error', code('issue', i.code));
    x.setAttribute('aria-invalid', 'true');
    x.parentNode.insertBefore(e, x.nextSibling);
    placed++;
  });
  return placed;
}
// said(before): whether the page showed the refusal itself: a visible notice in the page, or the
// shell's notice changed.
function said(before) {
  const n = byId('notice');
  if (n && !n.hidden && n.textContent && n.textContent !== before) return true;
  let found = false;
  walk(byId('main'), (x) => { if (/(^| )notice( |$)/.test(x.className) && !x.hidden && x.textContent) found = true; });
  return found;
}
// failed(b, err): one message for a refusal: field errors where the issues name fields, else the
// page's own text, else a toast.
function failed(b, err) {
  const form = b.closest ? b.closest('form') : null;
  const placed = form ? fieldErrors(form, err.issues) : 0;
  const n = byId('notice');
  const before = n && !n.hidden ? n.textContent : '';
  wait(0).then(() => { if (!placed && !said(before)) toast(err.key, 'fail', { n: err.retry === null ? '' : err.retry }); });
}
