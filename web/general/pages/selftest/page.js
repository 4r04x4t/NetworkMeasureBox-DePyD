// Guided self test (GAPS6 item 4, brief P-17), at /maintenance/selftest, owner only. GET
// /api/selftest gives each scenario's dry run (steps, preflight now) and the run's state; POST
// /start {id, password} starts one; /answer {answer: done|failed|skip} answers the waiting step;
// /abort ends the run. Read again on each status update while a run goes on. The run lives in nmbd: closing this page changes nothing, and nmb-netd
// puts the old mode back within 45 minutes whatever happens. Keys and verdicts are data; the page
// translates them.

let c = null;
let n = null;

const SC = { router: 'selftest.sc_router', pppoe: 'selftest.sc_pppoe', auto: 'selftest.sc_auto' };
const DESC = { router: 'selftest.d_router', pppoe: 'selftest.d_pppoe', auto: 'selftest.d_auto' };
const SAY = { 'selftest.say_wifi': 'selftest.say_wifi', 'selftest.say_webui': 'selftest.say_webui',
  'selftest.say_router_up': 'selftest.say_router_up', 'selftest.say_unplug': 'selftest.say_unplug',
  'selftest.say_replug': 'selftest.say_replug', 'selftest.say_ont': 'selftest.say_ont', 'selftest.say_back': 'selftest.say_back',
  'selftest.say_auto_on': 'selftest.say_auto_on', 'selftest.say_restore': 'selftest.say_restore' };
const PF = { 'selftest.pf_idle': 'selftest.pf_idle', 'selftest.pf_standalone': 'selftest.pf_standalone',
  'selftest.pf_online': 'selftest.pf_online', 'selftest.pf_wifi_key': 'selftest.pf_wifi_key',
  'selftest.pf_ppp_user': 'selftest.pf_ppp_user' };
const STEP = { preflight: 'selftest.st_preflight', change: 'selftest.st_change', restore: 'selftest.st_restore',
  'router-up': 'selftest.st_router_up', 'wifi-client': 'selftest.st_wifi_client', 'web-ui': 'selftest.st_web_ui',
  'wan-loss': 'selftest.st_wan_loss', 'wan-back': 'selftest.st_wan_back', 'pppoe-up': 'selftest.st_pppoe_up',
  'pppoe-back': 'selftest.st_pppoe_back', 'auto-on': 'selftest.st_auto_on', 'auto-router': 'selftest.st_auto_router',
  'auto-back': 'selftest.st_auto_back' };
const VERDICT = { pass: 'selftest.v_pass', fail: 'selftest.v_fail', warn: 'selftest.v_warn', skip: 'selftest.v_skip' };
const PHASE = { idle: 'selftest.ph_idle', running: 'selftest.ph_running', waiting: 'selftest.ph_waiting',
  restoring: 'selftest.ph_restoring', done: 'selftest.ph_done' };
const REFUSED = { busy: 'selftest.busy', not_waiting: 'selftest.not_waiting', not_running: 'selftest.not_waiting' };

function clear(el) {
  while (el.firstChild) el.removeChild(el.firstChild);
}

function build() {
  const w = { msg: c.el('p', 'notice'), list: c.el('div'), phase: c.el('p', 'muted'), say: c.el('p', 'notice'),
    answers: c.el('div'), body: c.el('tbody'), pw: c.el('input') };
  w.msg.setAttribute('role', 'alert');
  w.say.setAttribute('aria-live', 'polite');
  w.pw.type = 'password';
  w.pw.autocomplete = 'current-password';
  c.add(w.answers, c.button(c.t('selftest.done'), () => answer('done')), c.button(c.t('selftest.failed'), () => answer('failed')),
    c.button(c.t('selftest.skip'), () => answer('skip')), c.button(c.t('selftest.abort'), abort));
  const head = c.add(c.el('tr'), c.el('th', '', c.t('selftest.col_step')), c.el('th', '', c.t('selftest.col_verdict')),
    c.el('th', '', c.t('selftest.col_detail')));
  n.w = w;
  c.add(c.root, c.el('h1', '', c.t('page.selftest.title')));
  c.add(c.root, c.add(c.el('section', 'card'), c.el('p', 'muted', c.t('selftest.hint')), c.el('p', 'muted', c.t('selftest.watchdog')),
    c.add(c.el('label', '', c.t('selftest.password')), w.pw), w.msg, w.list));
  c.add(c.root, c.add(c.el('section', 'card'), w.phase, w.say, w.answers,
    c.add(c.el('table'), c.add(c.el('thead'), head), w.body)));
}

function label(x) {
  return PF[c.str(x.key)] || STEP[c.str(x.step)] || 'selftest.st_change';
}

function fillList(scs, busy) {
  const w = n.w;
  clear(w.list);
  for (const s of scs.map(c.obj)) {
    const id = c.str(s.id);
    if (!SC[id]) continue;
    const pre = c.el('ul');
    for (const x of c.arr(s.preflight).map(c.obj)) {
      c.add(pre, c.add(c.el('li'), c.said('span', label(x)), c.el('span', '', ': '), c.said('span', VERDICT[c.str(x.verdict)] || 'selftest.v_fail')));
    }
    const b = c.button(c.t('selftest.start'), () => start(id));
    b.disabled = busy || s.ready !== true;
    c.add(w.list, c.add(c.el('div', 'card'), c.said('h2', SC[id]), c.said('p', DESC[id]), pre, b));
  }
}

function fillState(st) {
  const w = n.w;
  const phase = c.str(st.phase) || 'idle';
  n.running = phase === 'running' || phase === 'waiting' || phase === 'restoring';
  clear(w.phase);
  c.add(w.phase, c.said('span', PHASE[phase] || 'selftest.ph_idle'));
  if (SC[c.str(st.scenario)]) c.add(w.phase, c.el('span', '', ' · '), c.said('span', SC[c.str(st.scenario)]));
  c.say(w.say, n.running ? SAY[c.str(st.key)] || '' : '');
  w.answers.hidden = !n.running;
  for (const b of w.answers.querySelectorAll('button')) b.disabled = phase !== 'waiting';
  w.answers.lastChild.disabled = !n.running;
  clear(w.body);
  for (const x of c.arr(st.results).map(c.obj)) {
    c.add(w.body, c.add(c.el('tr'), c.said('td', label(x)), c.said('td', VERDICT[c.str(x.verdict)] || 'selftest.v_fail'),
      c.el('td', '', c.str(x.detail).slice(0, 120))));
  }
}

function fill(v) {
  const st = c.obj(v.state);
  fillState(st);
  fillList(c.arr(v.scenarios), n.running);
}

function load() {
  return c.load('/api/selftest', fill, (e) => c.say(n.w.msg, e.key || 'selftest.unreachable'));
}

async function send(path, body) {
  const mine = c;
  try {
    await c.post('/api/selftest' + path, body);
    if (c === mine && n) c.say(n.w.msg, '');
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, REFUSED[e.code] || e.key || 'selftest.unreachable');
  }
  if (c === mine && n) load();
}

function start(id) {
  const pw = n.w.pw.value;
  n.w.pw.value = '';
  send('/start', { id, password: pw });
}

function answer(a) {
  send('/answer', { answer: a });
}

function abort() {
  send('/abort', {});
}

export default {
  id: 'selftest',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {
    if (n && n.running) load();
  },
  unmount() {
    c = null;
    n = null;
  },
};
