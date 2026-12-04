// Packet capture (package G7b/G7c), at /network/capture, owner only. GET /api/capture gives the
// newest capture with its live counts per protocol, the box's links, the limits and whether its
// file can be fetched; POST /api/capture/start {iface, secs, host?, port?, proto?} and /stop ask
// the capture helper; POST /api/capture/download {current_password} hands the .pcap out once.
// States, ends and classes are data; the page translates them.

let c = null;
let n = null;

const STATE = { running: 'capture.st_running', done: 'capture.st_done', failed: 'capture.st_failed', refused: 'capture.st_failed' };
const END = { time_limit: 'capture.end_time', size_limit: 'capture.end_size', stopped: 'capture.end_stopped' };
const REFUSED = { busy: 'capture.busy', no_link: 'capture.no_link', bad_credentials: 'common.wrong_pw' };

function labelled(text, input) {
  return c.add(c.el('label', '', text + ' '), input);
}

function build() {
  const w = { msg: c.el('p', 'notice'), state: c.el('p'), body: c.el('tbody'), iface: c.el('select'),
    secs: c.typedInput('number', 'secs'), host: c.fieldInput('host', 45), port: c.typedInput('number', 'port'),
    proto: c.el('select'), pw: c.passwordInput(), dl: c.el('div') };
  n.w = w;
  w.msg.setAttribute('role', 'alert');
  w.secs.value = '30';
  for (const p of ['', 'tcp', 'udp', 'icmp']) c.option(w.proto, p, p ? p.toUpperCase() : c.t('capture.any'));
  c.add(c.root, c.el('h1', '', c.t('page.capture.title')));
  n.hint = c.el('p', 'muted');
  c.add(c.root, c.add(c.el('section', 'card'), n.hint,
    c.add(c.el('div', 'login'), labelled(c.t('common.link_name'), w.iface), labelled(c.t('capture.secs'), w.secs),
      labelled(c.t('capture.host'), w.host), labelled(c.t('iperfsrv.col_port'), w.port), labelled(c.t('ovpn.proto'), w.proto)),
    c.add(c.el('div', 'login'), c.button(c.t('capture.start'), start), c.button(c.t('trace.stop'), () => send('/stop', {}))),
    w.msg, w.state, c.add(c.el('table'), w.body),
    c.add(w.dl, labelled(c.t('common.password'), w.pw), c.button(c.t('capture.download'), download))));
}

function fill(v) {
  const w = n.w;
  c.bind(n.hint, c.t('capture.hint', { s: c.num(v.max_secs) ?? '', mb: c.num(v.max_mb) ?? '' }));
  const links = c.words(v.links);
  if (w.iface.dataset.links !== links.join()) {
    c.clear(w.iface);
    for (const l of links) c.option(w.iface, l, l);
    w.iface.dataset.links = links.join();
  }
  const k = v.capture ? c.obj(v.capture) : null;
  c.clear(w.state);
  c.clear(w.body);
  n.running = v.running === true;
  c.show(w.dl, v.file === true);
  if (!k) return;
  c.add(w.state, c.said('span', n.running ? 'capture.st_running' : STATE[c.str(k.state)] || 'capture.st_failed'),
    c.el('span', '', ' · ' + c.str(k.iface) + ' '), c.said('span', n.running ? '' : END[c.str(k.end)] || ''));
  const classes = c.obj(k.classes);
  for (const name of Object.keys(classes).sort()) {
    const x = c.obj(classes[name]);
    c.add(w.body, c.textRow([name === 'other' ? c.t('capture.other') : name.toUpperCase(),
      c.t('capture.count', { p: c.num(x.packets) ?? 0, b: c.fmt.kb(Math.ceil((c.num(x.bytes) ?? 0) / 1000)) })]));
  }
}

async function load() {
  const mine = c;
  try {
    const v = c.obj(await c.api('/api/capture'));
    if (c !== mine || !n) return;
    fill(v);
    if (n.running) {
      await c.pause(1000);
      if (c === mine && n) load();
    }
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, e.key);
  }
}

async function send(path, body) {
  const mine = c;
  try {
    const r = await c.post('/api/capture' + path, body);
    if (c === mine && n) c.say(n.w.msg, '');
    return r;
  } catch (e) {
    if (c === mine && n) c.say(n.w.msg, REFUSED[e.reason] || REFUSED[e.code] || e.key);
  } finally {
    if (c === mine && n) c.pause(300).then(() => c === mine && n && load());
  }
  return null;
}

function start() {
  const w = n.w;
  const body = { iface: w.iface.value, secs: Number(w.secs.value) };
  if (w.host.value.trim()) body.host = w.host.value.trim();
  if (w.port.value) body.port = Number(w.port.value);
  if (w.proto.value) body.proto = w.proto.value;
  send('/start', body);
}

async function download() {
  const pw = n.w.pw.value;
  n.w.pw.value = '';
  const r = await send('/download', { current_password: pw });
  if (!r || !r.file) return;
  const a = c.el('a');
  a.href = URL.createObjectURL(r.file);
  a.download = 'nmb-capture.pcap';
  a.click();
  c.pause(1000).then(() => URL.revokeObjectURL(a.href));
}

export default {
  id: 'capture',
  mount(ctx) {
    c = ctx;
    n = {};
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
