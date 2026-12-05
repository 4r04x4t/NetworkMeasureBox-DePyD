// The remote access page of the general build, at /remote (brief GAPS 2). Dynamic DNS: GET
// /api/dyndns answers {settings, status}; the token is never answered, only token_set. POST
// /api/dyndns/save takes the changed members (an empty token keeps the stored one, clear_token
// removes it); POST /api/dyndns/update sends one update now. Owner only, like the routes.
//
// Collector upload (package S-12a): GET /api/collector answers {settings, status} without the
// token; POST /api/collector/save takes the changed members; POST /api/collector/send asks for a
// round now (it runs in the box; the status shows the outcome on the next read). The answer's
// logs.state is the remote log sink's state (package AUDIT-2, rule R-LOG).
//
// Port forwarding (GAPS 4, router mode only): GET /api/portforward answers {rules, netd, router,
// active}; POST /api/portforward/save takes the whole list as "proto port address port" texts;
// nmb-netd refuses a rule as an issue "rules[i]". No UPnP: only this list opens a port.

let c = null;
let n = null;

function input(name, type) {
  const i = c.el('input');
  i.name = name;
  if (type) i.type = type;
  return i;
}

function select(name, options) {
  const s = c.el('select');
  s.name = name;
  for (const [v, text] of options) {
    const o = c.el('option', '', text);
    o.value = v;
    s.appendChild(o);
  }
  return s;
}

function labelled(text, el) {
  return c.add(c.el('label', '', text), el);
}

function build() {
  n = { on: input('enabled', 'checkbox'), provider: select('provider', [['duckdns', c.t('remote.dd_duckdns')], ['dynv6', c.t('remote.dd_dynv6')]]),
    domain: input('domain'), token: input('token', 'password'), clear: input('clear_token', 'checkbox'),
    interval: input('update_interval_min', 'number'), ip: input('custom_ip'), ip6: input('custom_ipv6'),
    mode: select('ipv6_mode', [['auto', c.t('remote.dd_v6_auto')], ['custom', c.t('remote.dd_v6_custom')], ['none', c.t('remote.dd_v6_none')]]),
    tokenState: c.el('p', 'muted'), state: c.el('p', 'muted'), msg: c.el('p', 'notice') };
  n.msg.setAttribute('role', 'alert');
  n.token.autocomplete = 'off';
  n.token.maxLength = 128;
  n.domain.maxLength = 253;
  n.interval.min = '1';
  n.interval.max = '1440';
  c.add(c.root, c.el('h1', '', c.t('page.remote.title')), c.el('p', 'muted', c.t('remote.intro')));
  c.rootCard(c.t('remote.dd_title'), c.el('p', 'hint', c.t('remote.dd_hint')),
    c.add(c.el('label'), n.on, c.el('span', '', c.t('remote.dd_enabled'))),
    labelled(c.t('remote.dd_provider'), n.provider), labelled(c.t('remote.dd_domain'), n.domain),
    labelled(c.t('remote.dd_token'), n.token), n.tokenState, c.add(c.el('label'), n.clear, c.el('span', '', c.t('common.dd_clear_token'))),
    labelled(c.t('remote.dd_interval'), n.interval), labelled(c.t('remote.dd_ip'), n.ip), c.el('p', 'hint', c.t('remote.dd_ip_hint')),
    labelled(c.t('trace.f_v6'), n.mode), labelled(c.t('remote.dd_ip6'), n.ip6), n.state,
    c.add(c.el('p'), c.button(c.t('common.dd_save'), () => save()), c.button(c.t('remote.dd_update'), () => update())), n.msg);
  buildCollector();
  buildForwards();
}

function buildCollector() {
  const k = { on: input('co_enabled', 'checkbox'), url: input('co_url'), token: input('co_token', 'password'),
    clear: input('co_clear_token', 'checkbox'), caseId: input('co_case_id'), pin: input('co_fingerprint'), interval: input('co_interval_min', 'number'),
    tokenState: c.el('p', 'muted'), state: c.el('p', 'muted'), logs: c.el('p', 'muted'), msg: c.el('p', 'notice') };
  k.msg.setAttribute('role', 'alert');
  k.url.maxLength = 300;
  k.token.maxLength = 200;
  k.token.autocomplete = 'off';
  k.caseId.maxLength = 80;
  k.pin.maxLength = 95;
  k.pin.autocomplete = 'off';
  k.interval.min = '5';
  k.interval.max = '1440';
  n.co = k;
  c.rootCard(c.t('remote.co_title'), c.el('p', 'hint', c.t('remote.co_hint')),
    c.add(c.el('label'), k.on, c.el('span', '', c.t('remote.co_enabled'))), labelled(c.t('remote.co_url'), k.url),
    labelled(c.t('remote.co_token'), k.token), k.tokenState, c.add(c.el('label'), k.clear, c.el('span', '', c.t('common.dd_clear_token'))),
    labelled(c.t('remote.co_case'), k.caseId), labelled(c.t('remote.co_pin'), k.pin),
    labelled(c.t('remote.co_interval'), k.interval),
    c.el('p', 'hint', c.t('remote.co_consents')), k.state, k.logs,
    c.add(c.el('p'), c.button(c.t('common.dd_save'), () => coSave()), c.button(c.t('remote.co_send'), () => coSend())), k.msg);
}

function coStateText(st) {
  const texts = { ok: c.t('remote.co_s_ok'), off: c.t('common.dd_r_off'), not_configured: c.t('remote.co_s_not_configured'),
    no_box_id: c.t('remote.co_s_no_box_id'), unreachable: c.t('remote.co_s_unreachable'), certificate_refused: c.t('remote.co_s_cert'),
    certificate_untrusted: c.t('remote.co_s_untrusted'), token_refused: c.t('remote.co_s_token_refused'),
    bound_to_other_token: c.t('remote.co_s_bound'), refused: c.t('remote.co_s_refused'), too_large: c.t('remote.co_s_too_large'),
    rate_limited: c.t('remote.co_s_rate_limited'), storage_refused: c.t('remote.co_s_storage_refused'),
    bad_answer: c.t('remote.co_s_bad_answer'), redirect_refused: c.t('remote.co_s_redirect_refused'),
    store_unavailable: c.t('remote.co_s_store_unavailable') };
  return texts[st] || '';
}

// The remote log sink's state (package AUDIT-2): off shows nothing.
function coLogsText(st) {
  if (!st || st === 'off') return '';
  const texts = { ok: c.t('remote.co_logs_ok'), collector_no_logs: c.t('remote.co_logs_no_logs'),
    remote_lost: c.t('remote.co_logs_lost'), connecting: c.t('remote.co_logs_wait') };
  return texts[st] || c.t('remote.co_logs_fail');
}

function coFill(d) {
  const k = n.co;
  const s = c.obj(c.obj(d).settings);
  const st = c.obj(c.obj(d).status);
  k.on.checked = s.enabled === true;
  k.url.value = c.str(s.url);
  k.token.value = '';
  k.clear.checked = false;
  k.caseId.value = c.str(s.case_id);
  k.pin.value = c.str(s.fingerprint);
  k.interval.value = Number.isInteger(s.interval_min) ? String(s.interval_min) : '';
  c.bind(k.tokenState, s.token_set === true ? c.t('remote.dd_token_set') : c.t('remote.dd_token_none'));
  let line = coStateText(c.str(st.state));
  if (Number.isInteger(st.last_ts) && st.last_ts > 0) line += ' ' + c.t('remote.dd_last', { when: c.fmt.time(st.last_ts * 1000) || '' });
  if (Number.isInteger(st.sent) && st.sent > 0) line += ' ' + c.t('remote.co_sent', { n: String(st.sent) });
  if (Array.isArray(s.ignored) && s.ignored.length) line += ' ' + c.t('remote.co_ignored');
  c.bind(k.state, line.trim());
  c.bind(k.logs, coLogsText(c.str(c.obj(c.obj(d).logs).state)));
}

function coErr(e) {
  const issue = c.obj((Array.isArray(e.issues) && e.issues[0]) || {});
  if (issue.code === 'not_available') return 'remote.co_not_available';
  switch (e.code) {
    case 'invalid': return 'remote.co_invalid';
    case 'not_configured': return 'remote.co_s_not_configured';
    default: return e.key || 'error.unreachable';
  }
}

function coLoad() {
  return c.load('/api/collector', coFill, (e) => c.say(n.co.msg, coErr(e)));
}

async function coSave() {
  const mine = c;
  const k = n.co;
  const body = { enabled: k.on.checked, url: k.url.value.trim(), case_id: k.caseId.value.trim(),
    fingerprint: k.pin.value.trim(), clear_token: k.clear.checked };
  const iv = Number(k.interval.value);
  if (Number.isInteger(iv)) body.interval_min = iv;
  if (k.token.value) body.token = k.token.value.trim();
  k.token.value = '';
  c.say(k.msg, '');
  try {
    const d = await c.post('/api/collector/save', body);
    if (c !== mine || !n) return;
    coFill(d);
    c.say(n.co.msg, 'common.dd_saved');
  } catch (e) {
    if (c === mine && n) c.say(n.co.msg, coErr(e));
  }
}

async function coSend() {
  const mine = c;
  c.say(n.co.msg, '');
  try {
    const d = await c.post('/api/collector/send', {});
    if (c !== mine || !n) return;
    coFill(d);
    c.say(n.co.msg, 'remote.co_sending');
  } catch (e) {
    if (c === mine && n) c.say(n.co.msg, coErr(e));
  }
}

function resultText(r) {
  const texts = { ok: c.t('remote.dd_r_ok'), nochange: c.t('remote.dd_r_nochange'), refused: c.t('remote.dd_r_refused'),
    unreachable: c.t('remote.dd_r_unreachable'), bad_answer: c.t('remote.dd_r_bad_answer'),
    not_configured: c.t('remote.dd_r_not_configured'), off: c.t('common.dd_r_off') };
  return texts[r] || '';
}

function fill(d) {
  const s = c.obj(c.obj(d).settings);
  const st = c.obj(c.obj(d).status);
  n.on.checked = s.enabled === true;
  n.provider.value = c.str(s.provider) || 'duckdns';
  n.domain.value = c.str(s.domain);
  n.token.value = '';
  n.clear.checked = false;
  n.interval.value = Number.isInteger(s.update_interval_min) ? String(s.update_interval_min) : '';
  n.ip.value = c.str(s.custom_ip);
  n.ip6.value = c.str(s.custom_ipv6);
  n.mode.value = c.str(s.ipv6_mode) || 'auto';
  c.bind(n.tokenState, s.token_set === true ? c.t('remote.dd_token_set') : c.t('remote.dd_token_none'));
  let line = resultText(c.str(st.result));
  if (Number.isInteger(st.last_ts) && st.last_ts > 0) line += ' ' + c.t('remote.dd_last', { when: c.fmt.time(st.last_ts * 1000) || '' });
  if (c.str(s.fqdn)) line += ' ' + c.t('remote.dd_name', { name: c.str(s.fqdn) });
  if (c.str(st.ip)) line += ' ' + c.t('remote.dd_seen_ip', { ip: c.str(st.ip) });
  c.bind(n.state, line.trim());
}

function errKey(e) {
  switch (e.code) {
    case 'invalid': return 'remote.dd_invalid';
    case 'not_configured': return 'remote.dd_r_not_configured';
    default: return e.key || 'error.unreachable';
  }
}

function load() {
  return c.load('/api/dyndns', fill, (e) => c.say(n.msg, errKey(e)));
}

async function save() {
  const mine = c;
  const body = { enabled: n.on.checked, provider: n.provider.value, domain: n.domain.value.trim(), custom_ip: n.ip.value.trim(),
    custom_ipv6: n.ip6.value.trim(), ipv6_mode: n.mode.value, clear_token: n.clear.checked };
  const iv = Number(n.interval.value);
  if (Number.isInteger(iv)) body.update_interval_min = iv;
  if (n.token.value) body.token = n.token.value.trim();
  n.token.value = '';
  c.say(n.msg, '');
  try {
    const d = await c.post('/api/dyndns/save', body);
    if (c !== mine || !n) return;
    fill(d);
    c.say(n.msg, 'common.dd_saved');
  } catch (e) {
    if (c === mine && n) c.say(n.msg, errKey(e));
  }
}

async function update() {
  const mine = c;
  c.say(n.msg, '');
  try {
    const d = await c.post('/api/dyndns/update', {});
    if (c === mine && n) fill(d);
  } catch (e) {
    if (c === mine && n) c.say(n.msg, errKey(e));
  }
}

function buildForwards() {
  const k = { rows: c.el('div'), state: c.el('p', 'muted'), msg: c.el('p', 'notice') };
  k.msg.setAttribute('role', 'alert');
  n.pf = k;
  c.rootCard(c.t('remote.pf_title'), c.el('p', 'hint', c.t('remote.pf_hint')),
    k.state, k.rows, c.add(c.el('p'), c.button(c.t('remote.pf_add'), () => pfRow({})), c.button(c.t('common.dd_save'), () => pfSave())), k.msg);
}

function pfRow(r) {
  const k = n.pf;
  if (k.rows.children.length >= 32) return;
  const row = c.el('p', 'pf-row');
  const proto = select('pf_proto', [['tcp', 'TCP'], ['udp', 'UDP']]);
  proto.value = r.proto === 'udp' ? 'udp' : 'tcp';
  const port = input('pf_port', 'number');
  const to = input('pf_to');
  const toPort = input('pf_to_port', 'number');
  for (const i of [port, toPort]) {
    i.min = '1';
    i.max = '65535';
  }
  to.maxLength = 15;
  port.value = Number.isInteger(r.port) ? String(r.port) : '';
  to.value = c.str(r.to);
  toPort.value = Number.isInteger(r.to_port) ? String(r.to_port) : '';
  row.pf = { proto, port, to, toPort };
  c.add(row, labelled(c.t('ovpn.proto'), proto), labelled(c.t('remote.pf_port'), port), labelled(c.t('remote.pf_to'), to),
    labelled(c.t('remote.pf_to_port'), toPort), c.button(c.t('remote.pf_remove'), () => row.remove()));
  k.rows.appendChild(row);
}

function pfFill(d) {
  const k = n.pf;
  k.rows.replaceChildren();
  for (const r of Array.isArray(d.rules) ? d.rules.slice(0, 32) : []) pfRow(c.obj(r));
  let line = c.t('remote.pf_netd_down');
  if (d.netd === true) line = d.router === true ? c.t('remote.pf_active', { n: String(Number.isInteger(d.active) ? d.active : 0) }) : c.t('remote.pf_not_router');
  c.bind(k.state, line);
}

function pfErr(e) {
  const issue = c.obj((Array.isArray(e.issues) && e.issues[0]) || {});
  const codes = { port_in_use: 'remote.pf_e_port_in_use', not_in_lan: 'remote.pf_e_not_in_lan', duplicate: 'remote.pf_e_duplicate',
    not_router: 'remote.pf_not_router', too_many: 'remote.pf_e_too_many', no_lan: 'remote.pf_not_router', invalid: 'remote.pf_e_invalid' };
  if (codes[issue.code]) return codes[issue.code];
  if (e.code === 'invalid') return 'remote.pf_e_invalid';
  return e.key || 'error.unreachable';
}

function pfMark(e) {
  const issue = c.obj((Array.isArray(e.issues) && e.issues[0]) || {});
  const m = /^rules\[(\d+)\]$/.exec(c.str(issue.field));
  const rows = n.pf.rows.children;
  for (let i = 0; i < rows.length; i++) rows[i].classList.toggle('error', !!m && Number(m[1]) === i);
}

function pfLoad() {
  return c.load('/api/portforward', (d) => pfFill(c.obj(d)), (e) => c.say(n.pf.msg, pfErr(e)));
}

async function pfSave() {
  const mine = c;
  const rules = [];
  for (const row of n.pf.rows.children) {
    const f = row.pf;
    rules.push([f.proto.value, f.port.value.trim(), f.to.value.trim(), f.toPort.value.trim()].join(' '));
  }
  c.say(n.pf.msg, '');
  try {
    const d = await c.post('/api/portforward/save', { rules });
    if (c !== mine || !n) return;
    pfFill(c.obj(d));
    c.say(n.pf.msg, 'common.dd_saved');
  } catch (e) {
    if (c !== mine || !n) return;
    pfMark(e);
    c.say(n.pf.msg, pfErr(e));
  }
}

export default {
  id: 'remote',
  mount(ctx) {
    c = ctx;
    build();
    load();
    coLoad();
    pfLoad();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
