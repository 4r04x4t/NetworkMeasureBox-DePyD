// The developer log page of the general build (brief C-03c; the Python version's developer log),
// at /devlog, owner only. GET /api/dev/logs?level&component&q gives the newest lines of each
// service's in-memory ring, scrubbed when written; GET /api/dev/log-levels the level in force of
// each service; POST /api/dev/log-level {component, level, minutes} raises a level for a while
// (minutes 0 resets; never saved); GET /api/dev/diagnostics.md the Markdown diagnostics file the
// page downloads (package MISCGAPS c; masked on the box); GET /api/dev/llm.md?fresh=1 the summary
// for an AI helper (package LLMB; masked on the box). The
// level buttons count the lines shown; "clear view" hides the lines read so far; the live tail
// follows the status feed. Every value is text. GET /api/crashes lists the crashes nmbd found
// at its start (masked first lines of the trace); POST /api/crashes/clear deletes the list.

let c = null;
let n = null;

const LEVELS = ['all', 'trace', 'debug', 'info', 'warn', 'error'];
const SERVICES = ['all', 'nmbd', 'netd', 'adblock', 'wg', 'bot', 'ookla', 'update'];
const LIVE_MS = 2000;

function levelText(l) {
  switch (l) {
    case 'trace': return c.t('devlog.level_trace');
    case 'debug': return c.t('devlog.level_debug');
    case 'info': return c.t('devlog.level_info');
    case 'warn': return c.t('devlog.level_warn');
    case 'error': return c.t('devlog.level_error');
    default: return c.t('devlog.level_all');
  }
}

function build() {
  const w = { levels: {}, filter: 'all', lines: [], clearedAt: '', live: true, last: 0,
    svc: c.el('select'), q: c.el('input'), out: c.el('pre', 'log'), msg: c.el('p', 'notice'), missing: c.el('p', 'muted'),
    pause: c.el('button', '', c.t('devlog.pause')), dl: c.el('button', '', c.t('devlog.download')),
    clear: c.el('button', '', c.t('devlog.clear')), diag: c.el('button', '', c.t('devlog.diagnostics')),
    llm: c.el('button', '', c.t('devlog.llm')),
    lvTable: c.el('tbody'), lvMsg: c.el('p', 'notice') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.lvMsg.setAttribute('role', 'alert');
  w.q.maxLength = 64;
  w.q.placeholder = c.t('devlog.search');
  w.q.setAttribute('aria-label', c.t('devlog.search'));
  w.svc.setAttribute('aria-label', c.t('common.service'));
  for (const s of SERVICES) c.option(w.svc, s, s === 'all' ? c.t('devlog.all_services') : s);
  const pills = c.el('p');
  for (const l of LEVELS) {
    const b = c.button('', () => { w.filter = l; load(); });
    w.levels[l] = b;
    pills.appendChild(b);
  }
  for (const b of [w.pause, w.dl, w.clear, w.diag, w.llm]) b.type = 'button';
  w.svc.addEventListener('change', () => load());
  w.q.addEventListener('keyup', (e) => { if (e.key === 'Enter') load(); });
  w.pause.addEventListener('click', () => {
    w.live = !w.live;
    c.bind(w.pause, w.live ? c.t('devlog.pause') : c.t('devlog.resume'));
  });
  w.dl.addEventListener('click', () => download());
  w.clear.addEventListener('click', () => { w.clearedAt = lastTime(w.lines); render(); });
  w.diag.addEventListener('click', () => diagnostics());
  w.llm.addEventListener('click', () => summary());
  const head = c.el('tr');
  for (const h of [c.t('common.service'), c.t('devlog.level_now'), c.t('devlog.until'), c.t('devlog.change')]) head.appendChild(c.el('th', '', h));
  c.add(c.root, c.el('h1', '', c.t('page.devlog.title')));
  c.rootCard(c.t('devlog.levels_title'), c.el('p', 'muted', c.t('devlog.levels_hint')),
    c.add(c.el('div', 'scroll'), c.add(c.el('table'), c.add(c.el('thead'), head), w.lvTable)), w.lvMsg);
  c.rootCard(c.t('devlog.lines_title'), pills,
    c.add(c.el('p'), w.svc, w.q, w.pause, w.dl, w.clear, w.diag, w.llm), w.missing, w.msg, w.out);
  w.crash = c.el('pre', 'log');
  w.cmsg = c.el('p', 'notice');
  w.cmsg.setAttribute('role', 'alert');
  c.rootCard(c.t('devlog.crash_title'), c.el('p', 'muted', c.t('devlog.crash_hint')),
    c.add(c.el('p'), c.button(c.t('devlog.download'), () => save('nmb-crashes-' + stamp() + '.log', 'text/plain', w.crash.textContent)),
      c.button(c.t('devlog.crash_clear'), () => crashes('/api/crashes/clear'))), w.cmsg, w.crash);
  crashes('');
}

function crashText(x) {
  const e = c.obj(x);
  return [c.fmt.time(c.num(e.found_ts) * 1000) || '', c.str(e.program), c.str(e.version)].join(' ') + '\n' + c.str(e.head);
}

async function crashes(clear) {
  const mine = c;
  const w = n.w;
  try {
    const v = c.obj(clear ? await c.post(clear, { confirm: 'YES' }) : await c.api('/api/crashes'));
    if (c !== mine || !n) return;
    const l = c.arr(v.crashes);
    c.bind(w.crash, l.map(crashText).join('\n\n'));
    c.say(w.cmsg, l.length ? '' : 'devlog.crash_none');
  } catch {
    if (c === mine && n) c.say(w.cmsg, 'devlog.unreachable');
  }
}

const lastTime = (lines) => (lines.length ? c.str(c.obj(c.obj(lines[lines.length - 1]).record).time) : '');

function shown() {
  const w = n.w;
  return w.lines.filter((l) => !w.clearedAt || c.str(c.obj(c.obj(l).record).time) > w.clearedAt);
}

function lineText(l) {
  const r = c.obj(c.obj(l).record);
  return [c.str(r.time), c.str(r.level).toUpperCase().padEnd(5), c.str(c.obj(l).service).padEnd(7), c.str(r.event), c.str(r.msg)].join(' ');
}

function render() {
  const w = n.w;
  const rows = shown();
  const count = { all: rows.length };
  for (const r of rows) {
    const lv = c.str(c.obj(c.obj(r).record).level);
    count[lv] = (count[lv] || 0) + 1;
  }
  for (const l of LEVELS) {
    c.bind(w.levels[l], levelText(l) + ' (' + (count[l] || 0) + ')');
    w.levels[l].setAttribute('aria-pressed', String(w.filter === l));
  }
  c.bind(w.out, rows.map(lineText).join('\n'));
}

async function load() {
  const mine = c;
  const w = n.w;
  const qs = new URLSearchParams({ level: w.filter, component: w.svc.value });
  const q = w.q.value.trim();
  if (q) qs.set('q', q);
  try {
    const v = c.obj(await c.api('/api/dev/logs?' + qs.toString()));
    if (c !== mine || !n) return;
    w.lines = c.arr(v.lines);
    const miss = c.arr(v.unavailable).map(c.str).filter(Boolean);
    c.bind(w.missing, miss.length ? c.t('devlog.unavailable') + ' ' + miss.join(', ') : '');
    c.say(w.msg, '');
    render();
  } catch (e) {
    if (c === mine && n) c.say(w.msg, e.code === 'invalid' ? 'devlog.invalid' : 'devlog.unreachable');
  }
}

function untilText(ts) {
  const t = c.num(ts);
  return t && t > 0 ? new Date(t).toLocaleTimeString() : '';
}

function fillLevels(v) {
  const w = n.w;
  const max = c.num(v.max_minutes) || 60;
  w.lvTable.textContent = '';
  for (const it of c.arr(v.services)) {
    const s = c.obj(it);
    const name = c.str(s.name);
    const tr = c.el('tr');
    tr.appendChild(c.el('td', '', name));
    tr.appendChild(c.el('td', '', s.available ? c.str(s.level) : c.t('devlog.not_available')));
    tr.appendChild(c.el('td', '', untilText(s.until_ts)));
    const td = c.el('td');
    if (s.available) {
      const sel = c.el('select');
      sel.setAttribute('aria-label', c.t('devlog.level_now') + ' ' + name);
      for (const l of ['debug', 'trace', 'info', 'warn', 'error']) {
        if (l === 'trace' && s.trace_allowed !== true) continue;
        c.option(sel, l, levelText(l));
      }
      const min = c.el('input');
      min.type = 'number';
      min.min = '1';
      min.max = String(max);
      min.value = String(Math.min(30, max));
      min.setAttribute('aria-label', c.t('devlog.minutes'));
      const set = c.el('button', '', c.t('common.apply'));
      const reset = c.el('button', '', c.t('devlog.reset'));
      set.type = 'button';
      reset.type = 'button';
      set.addEventListener('click', () => setLevel(name, sel.value, Number(min.value)));
      reset.addEventListener('click', () => setLevel(name, c.str(s.configured) || 'info', 0));
      c.add(td, sel, min, c.el('span', 'muted', c.t('devlog.minutes')), set, reset);
    }
    tr.appendChild(td);
    w.lvTable.appendChild(tr);
  }
}

function loadLevels() {
  return c.load('/api/dev/log-levels', fillLevels, () => c.say(n.w.lvMsg, 'devlog.unreachable'));
}

async function setLevel(component, level, minutes) {
  const mine = c;
  c.say(n.w.lvMsg, '');
  try {
    await c.post('/api/dev/log-level', { component, level, minutes: Number.isInteger(minutes) ? minutes : 0 });
    if (c === mine && n) {
      c.say(n.w.lvMsg, 'devlog.applied');
      loadLevels();
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.lvMsg, e.code === 'invalid' ? 'devlog.invalid' : 'devlog.unreachable');
  }
}

function save(name, type, text) {
  const a = c.el('a');
  const url = URL.createObjectURL(new Blob([text], { type }));
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

const stamp = () => new Date().toISOString().replace(/[:.]/g, '-');

function download() {
  save('nmb-log-' + stamp() + '.log', 'text/plain', shown().map(lineText).join('\n') + '\n');
}

function diagnostics() {
  return c.load('/api/dev/diagnostics.md', (v) => save('nmb-diagnostics-' + stamp() + '.md', 'text/markdown', c.str(v.text)), () => c.say(n.w.msg, 'devlog.unreachable'));
}

// summary downloads a fresh AI summary (GET /api/dev/llm.md?fresh=1, package LLMB): the box runs
// its MTR, path MTU, STUN and DNS probes first, so the button waits for up to a minute.
async function summary() {
  const mine = c;
  n.w.llm.disabled = true;
  c.say(n.w.msg, 'devlog.llm_wait');
  try {
    const v = c.obj(await c.api('/api/dev/llm.md?fresh=1'));
    if (c === mine && n) {
      save('nmb-llm-summary-' + stamp() + '.md', 'text/markdown', c.str(v.text));
      c.say(n.w.msg, '');
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.code === 'overloaded' ? 'devlog.llm_busy' : 'devlog.llm_failed');
  } finally {
    if (c === mine && n) n.w.llm.disabled = false;
  }
}

// The live tail follows the status feed (update), at most once in LIVE_MS.
function tick() {
  if (!n || !n.w.live || document.hidden) return;
  const now = Date.now();
  if (now - n.w.last < LIVE_MS) return;
  n.w.last = now;
  load();
}

export default {
  id: 'devlog',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    render();
    loadLevels();
    load();
  },
  update() {
    tick();
  },
  unmount() {
    c = null;
    n = null;
  },
};
