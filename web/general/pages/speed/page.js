// The speed tests page of the general build (U-01-1): the tests F-04e status.get lists
// (speed_tests, newest first), whether a test runs (is_measuring, and the state of the running job
// on the speed topic), the next scheduled run (scheduler_status.next_run_ts). Start and stop are
// the routes speed.run and speed.stop, sent by ctx.post with the CSRF token; their outcome comes
// back through the stream. The settings are a sub-page, /speed/settings. No timer.

let c = null;
let n = null;
let job = '';

const str = (v) => (typeof v === 'string' ? v : '');

function build() {
  const head = c.el('tr');
  [c.t('speed.time'), c.t('speed.result'), c.t('speed.down'), c.t('speed.up'), c.t('speed.ping'), c.t('speed.server'), c.t('speed.trigger')].forEach((h, i) => {
    head.appendChild(c.el('th', i >= 2 && i <= 4 ? 'num' : '', h));
  });
  n = { body: c.el('tbody'), empty: c.el('p', 'muted', c.t('speed.none')), now: c.el('p', 'muted'),
    start: c.el('button', '', c.t('speed.start')), stop: c.el('button', '', c.t('speed.stop')), settings: c.el('a', '', c.t('speed.settings')) };
  n.settings.setAttribute('href', '/speed/settings');
  for (const [b, path] of [[n.start, '/api/speedtest'], [n.stop, '/api/speedtest/stop']]) {
    b.type = 'button';
    b.addEventListener('click', () => act(b, path));
  }
  c.show(n.stop, false);
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), n.body);
  c.add(c.root, c.el('h1', '', c.t('page.speed.title')), n.now, c.add(c.el('p'), n.start, n.stop), c.add(c.el('p'), n.settings),
    c.add(c.el('section', 'card'), c.add(c.el('div', 'scroll'), tb), n.empty));
}

function makeRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 7; i++) tr.appendChild(c.el('td', i >= 2 && i <= 4 ? 'num' : ''));
  return tr;
}

function fillRow(tr, r) {
  const cells = tr.children;
  c.bind(cells[0], c.fmt.time(r.ts) || c.t('common.not_known'));
  c.bind(cells[1], str(r.status) ? c.code('speed', r.status) : '');
  c.state(cells[1], r.status === 'ok' ? 'ok' : 'failed');
  c.bind(cells[2], c.fmt.mbit(r.down_bps));
  c.bind(cells[3], c.fmt.mbit(r.up_bps));
  c.bind(cells[4], c.fmt.ms(r.ping_us));
  c.bind(cells[5], str(r.server_name));
  c.bind(cells[6], str(r.trigger) ? c.code('trigger', r.trigger) : '');
}

async function act(button, path) {
  const mine = c;
  button.disabled = true;
  try {
    await c.post(path, {});
    if (c === mine) c.notice('');
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
  button.disabled = false;
}

function status(v) {
  const list = Array.isArray(v.speed_tests) ? v.speed_tests.filter((r) => r && typeof r === 'object') : [];
  c.rows(n.body, list, (r) => String(r.ts) + '/' + str(r.engine), makeRow, fillRow);
  c.show(n.empty, list.length === 0);
  const running = v.is_measuring === true;
  c.show(n.start, !running);
  c.show(n.stop, running);
  const sched = v.scheduler_status && typeof v.scheduler_status === 'object' ? v.scheduler_status : {};
  const next = c.fmt.time(sched.next_run_ts);
  c.bind(n.now, job || (running ? c.code('speedstate', 'running') : next ? c.t('speed.next', { time: next }) : ''));
}

export default {
  id: 'speed',
  mount(ctx) {
    c = ctx;
    job = '';
    build();
  },
  update(topic, v) {
    if (!n || !v || typeof v !== 'object') return;
    if (topic === 'status') status(v);
    if (topic === 'speed') {
      job = /^[a-z_]{1,32}$/.test(str(v.state)) && v.state !== 'done' ? c.code('speedstate', v.state) : '';
      if (job) c.bind(n.now, job);
    }
  },
  unmount() {
    c = null;
    n = null;
  },
};
