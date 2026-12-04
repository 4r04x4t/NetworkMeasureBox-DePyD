// The remote access page of the general build, at /remote (brief GAPS 2). Dynamic DNS: GET
// /api/dyndns answers {settings, status}; the token is never answered, only token_set. POST
// /api/dyndns/save takes the changed members (an empty token keeps the stored one, clear_token
// removes it); POST /api/dyndns/update sends one update now. Owner only, like the routes.

let c = null;
let n = null;

const obj = (v) => (v && typeof v === 'object' && !Array.isArray(v) ? v : {});
const str = (v) => (typeof v === 'string' ? v : '');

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

function button(label, run) {
  const b = c.el('button', '', label);
  b.type = 'button';
  b.addEventListener('click', run);
  return b;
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
  c.add(c.root, c.add(c.el('section', 'card'), c.el('h2', '', c.t('remote.dd_title')), c.el('p', 'hint', c.t('remote.dd_hint')),
    c.add(c.el('label'), n.on, c.el('span', '', c.t('remote.dd_enabled'))),
    labelled(c.t('remote.dd_provider'), n.provider), labelled(c.t('remote.dd_domain'), n.domain),
    labelled(c.t('remote.dd_token'), n.token), n.tokenState, c.add(c.el('label'), n.clear, c.el('span', '', c.t('remote.dd_clear_token'))),
    labelled(c.t('remote.dd_interval'), n.interval), labelled(c.t('remote.dd_ip'), n.ip), c.el('p', 'hint', c.t('remote.dd_ip_hint')),
    labelled(c.t('remote.dd_v6'), n.mode), labelled(c.t('remote.dd_ip6'), n.ip6), n.state,
    c.add(c.el('p'), button(c.t('remote.dd_save'), () => save()), button(c.t('remote.dd_update'), () => update())), n.msg));
}

function resultText(r) {
  const texts = { ok: c.t('remote.dd_r_ok'), nochange: c.t('remote.dd_r_nochange'), refused: c.t('remote.dd_r_refused'),
    unreachable: c.t('remote.dd_r_unreachable'), bad_answer: c.t('remote.dd_r_bad_answer'),
    not_configured: c.t('remote.dd_r_not_configured'), off: c.t('remote.dd_r_off') };
  return texts[r] || '';
}

function fill(d) {
  const s = obj(obj(d).settings);
  const st = obj(obj(d).status);
  n.on.checked = s.enabled === true;
  n.provider.value = str(s.provider) || 'duckdns';
  n.domain.value = str(s.domain);
  n.token.value = '';
  n.clear.checked = false;
  n.interval.value = Number.isInteger(s.update_interval_min) ? String(s.update_interval_min) : '';
  n.ip.value = str(s.custom_ip);
  n.ip6.value = str(s.custom_ipv6);
  n.mode.value = str(s.ipv6_mode) || 'auto';
  c.bind(n.tokenState, s.token_set === true ? c.t('remote.dd_token_set') : c.t('remote.dd_token_none'));
  let line = resultText(str(st.result));
  if (Number.isInteger(st.last_ts) && st.last_ts > 0) line += ' ' + c.t('remote.dd_last', { when: c.fmt.time(st.last_ts * 1000) || '' });
  if (str(s.fqdn)) line += ' ' + c.t('remote.dd_name', { name: str(s.fqdn) });
  if (str(st.ip)) line += ' ' + c.t('remote.dd_seen_ip', { ip: str(st.ip) });
  c.bind(n.state, line.trim());
}

function errKey(e) {
  switch (e.code) {
    case 'invalid': return 'remote.dd_invalid';
    case 'not_configured': return 'remote.dd_r_not_configured';
    default: return e.key || 'error.unreachable';
  }
}

async function load() {
  const mine = c;
  try {
    const d = await c.api('/api/dyndns');
    if (c === mine && n) fill(d);
  } catch (e) {
    if (c === mine && n) c.say(n.msg, errKey(e));
  }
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
    c.say(n.msg, 'remote.dd_saved');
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

export default {
  id: 'remote',
  mount(ctx) {
    c = ctx;
    build();
    load();
  },
  update() {},
  unmount() {
    c = null;
    n = null;
  },
};
