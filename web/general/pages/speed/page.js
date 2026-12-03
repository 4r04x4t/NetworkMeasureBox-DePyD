// The speed results page: the box's speed test rows, newest first, one page of them at a time
// (paged on the box; "older" is a real address with ?before=<id>). Where the box allows it
// (package RT-WEB-2) the page can start one test and stop the test it started; the test's state
// (queued, running, done) comes through the live stream, the page keeps no timer. General build
// (U-01-1): the actions are the F-04e routes speed.run and speed.stop, sent as JSON with the CSRF
// token by ctx.post; the settings are a sub-page, /speed/settings.

let c = null;
let n = null;
let seen = '';

function build() {
  const head = c.el('tr');
  [c.t('speed.time'), c.t('speed.result'), c.t('speed.down'), c.t('speed.up'), c.t('speed.ping'), c.t('speed.server'), c.t('speed.trigger')].forEach((h, i) => {
    head.appendChild(c.el('th', i >= 2 && i <= 4 ? 'num' : '', h));
  });
  n = { body: c.el('tbody'), empty: c.el('p', 'muted', c.t('speed.none')), now: c.el('p', 'muted'), older: c.el('a', '', c.t('speed.older')), newest: c.el('a', '', c.t('speed.newest')),
    start: c.el('button', '', c.t('speed.start')), stop: c.el('button', '', c.t('speed.stop')) };
  n.newest.setAttribute('href', '/speed');
  n.settings = c.el('a', '', c.t('speed.settings'));
  n.settings.setAttribute('href', '/speed/settings');
  for (const [b, path] of [[n.start, '/api/speedtest'], [n.stop, '/api/speedtest/stop']]) {
    b.type = 'button';
    c.show(b, false);
    b.addEventListener('click', () => act(b, path));
  }
  const tb = c.add(c.el('table'), c.add(c.el('thead'), head), n.body);
  c.show(n.empty, false);
  c.show(n.older, false);
  c.show(n.newest, c.param('before') !== null);
  c.add(c.root, c.el('h1', '', c.t('page.speed.title')), n.now, c.add(c.el('p'), n.start, n.stop), c.add(c.el('p'), n.settings),
    c.add(c.el('section', 'card'), c.add(c.el('div', 'scroll'), tb), n.empty, c.add(c.el('p'), n.newest, c.el('span', '', ' '), n.older)));
}

function makeRow() {
  const tr = c.el('tr');
  for (let i = 0; i < 7; i++) tr.appendChild(c.el('td', i >= 2 && i <= 4 ? 'num' : ''));
  return tr;
}

function fillRow(tr, r) {
  const cells = tr.children;
  c.bind(cells[0], c.fmt.time(r.ts) || c.t('common.not_known'));
  c.bind(cells[1], c.code('speed', r.status) + (typeof r.reason === 'string' ? ' (' + r.reason + ')' : ''));
  c.state(cells[1], r.status === 'ok' ? 'ok' : 'failed');
  c.bind(cells[2], c.fmt.mbit(r.down_bps));
  c.bind(cells[3], c.fmt.mbit(r.up_bps));
  c.bind(cells[4], c.fmt.ms(r.ping_us));
  c.bind(cells[5], r.server);
  c.bind(cells[6], typeof r.trigger === 'string' ? c.code('trigger', r.trigger) : '');
}

// act(button, path): one action of the box; its outcome comes through the stream.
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

async function load() {
  const mine = c;
  const before = c.param('before');
  const query = /^[0-9]{1,15}$/.test(before || '') ? '&before=' + before : '';
  try {
    const page = await c.api('/api/speed/results?limit=20' + query);
    if (c !== mine || !n) return;
    const list = Array.isArray(page.rows) ? page.rows : [];
    c.rows(n.body, list, (r) => r.id, makeRow, fillRow);
    c.show(n.empty, list.length === 0);
    c.show(n.older, page.more === true && list.length > 0);
    if (list.length) n.older.setAttribute('href', '/speed?before=' + list[list.length - 1].id);
  } catch (e) {
    if (c === mine) c.notice(e.key || 'error.unreachable');
  }
}

export default {
  id: 'speed',
  mount(ctx) {
    c = ctx;
    seen = '';
    build();
    load();
  },
  update(topic, v) {
    if (topic !== 'speed' || !n || !v) return;
    const web = v.web_job && typeof v.web_job.state === 'string' ? v.web_job : null;
    const open = web !== null && web.state !== 'done';
    const can = v.actions === 'test' || v.actions === 'all';
    c.show(n.start, can && !open);
    c.show(n.stop, can && open);
    c.bind(n.now, open ? c.code('speedstate', web.state) : v.state === 'running' ? c.code('speedstate', 'running') : c.fmt.time(v.next_ts) ? c.t('speed.next', { time: c.fmt.time(v.next_ts) }) : '');
    const mark = (v.last ? String(v.last.ts) + v.last.status : '') + (web ? web.id + web.state : '');
    if (seen && mark !== seen && c.param('before') === null) load();
    seen = mark || seen;
  },
  unmount() {
    c = null;
    n = null;
  },
};
