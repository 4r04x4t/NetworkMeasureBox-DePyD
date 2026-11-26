package redact_test

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
)

// T-19, T-20: the bot API URL with a token in the path, and a DynDNS URL with token= in the
// query, masked without any needle (rules 3 and 4).
func TestURLTokens(t *testing.T) {
	sec := host.Secrets(t)
	tok, dd := botToken(sec), sec.New()
	planted := redact.Needles{{Key: "telegram.token", Value: tok, Kind: redact.KindChat},
		{Key: "duckdns.token", Value: dd, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLog, nil)
	cases := map[string]string{
		"https://api.telegram.example/bot" + tok + "/sendMessage":              "https://api.telegram.example/bot[REDACTED_CHAT_ID]/sendMessage",
		"GET https://www.duckdns.example/update?domains=x&token=" + dd + " ok": "GET https://www.duckdns.example/update?domains=x&token=[REDACTED_SECRET] ok",
		"https://h.example.test/x?key=" + dd + "&sig=" + dd + "#f":             "https://h.example.test/x?key=[REDACTED_SECRET]&sig=[REDACTED_SECRET]#f",
		schemeURL("https", "user:"+dd+"@h.example.test/"):                      "https://[REDACTED_SECRET]@h.example.test/",
	}
	for in, want := range cases {
		out := scrub(s, in)
		if out != want {
			t.Errorf("got %q, want %q", out, want)
		}
		redacttest.NoLeak(t, []byte(out), planted, redacttest.MinPart)
	}
}

// T-20, FZ-05 (C-04b-1): a query parameter's name may hold bytes outside the name characters
// (net/url reads "token!" and "user[token]" as names); a secret name inside it masks the value,
// a plain name keeps it.
func TestQueryNameWithOtherBytes(t *testing.T) {
	dd := host.Secrets(t).New()
	planted := redact.Needles{{Key: "q", Value: dd, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLog, nil)
	base := "https://h.example.test/x?"
	for _, q := range []string{"token!=", "a=1&user[token]=", "a=1&~api_key~="} { // the first: FuzzURL 34e0f9a0a5aea165
		out := scrub(s, base+q+dd+"&b=2")
		if want := base + q + "[REDACTED_SECRET]&b=2"; out != want {
			t.Errorf("got %q, want %q", out, want)
		}
		redacttest.NoLeak(t, []byte(out), planted, redacttest.MinPart)
	}
	if in := base + "page!=1234&sort[by]=name"; scrub(s, in) != in {
		t.Errorf("plain names: got %q", scrub(s, in))
	}
}

// T-20, FZ-05 (C-04b-1 fix round): where a parameter's name starts and ends. It starts after the
// first '?' or after '&' and runs to the '=', through '/' and a further '?' as net/url reads it;
// white space, a quote, '#', '<' and '>' end it; a name over the matcher's limit is secret.
func TestQueryNameBounds(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	masked := []string{
		"x?a?token=", "x?a=1&b?key=", "path/a?b/c/token/d=", "why?(token)=", "x?t=1#a?token=",
		"x?" + strings.Repeat("a", 200) + "=", "x?a=1&" + strings.Repeat("a", 150) + "token!=",
		"x?" + strings.Repeat("?", 300) + "sig=",
	}
	for _, q := range masked {
		// the pairs rule masks to the end of the line after a name over the limit, so only the start is compared
		if got, want := scrub(s, q+"value77&b=2"), q+"[REDACTED_SECRET]"; !strings.HasPrefix(got, want) {
			t.Errorf("got %q, want %q...", got, want)
		}
	}
	kept := []string{
		"x?a=1&token#frag=value77", "x?token frag=value77", "see? the token is/not,here=value77",
		`x?token"=value77`, "x?token<=value77", "x?key!=value77", "x?[key]=value77", "x?token&b=value77",
		strings.Repeat("?", 300) + " " + strings.Repeat("&", 300),
	}
	for _, in := range kept {
		if got := scrub(s, in); got != in {
			t.Errorf("changed: %q -> %q", in, got)
		}
	}
}

// T-19, FZ-05 (C-04b-1 fix round): userinfo after a scheme that ends in '+', '-' or '.'
// (RFC 3986 3.1), as in git+ssh.
func TestUserinfoSchemeCharacters(t *testing.T) {
	dd := host.Secrets(t).New()
	planted := redact.Needles{{Key: "q", Value: dd, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLog, nil)
	for _, scheme := range []string{"git+ssh", "A+", "x-", "coap.", "svn+ssh2"} {
		out := scrub(s, schemeURL(scheme, "usr:"+dd+"@h.example.test/p"))
		if want := scheme + "://[REDACTED_SECRET]@h.example.test/p"; out != want {
			t.Errorf("got %q, want %q", out, want)
		}
		redacttest.NoLeak(t, []byte(out), planted, redacttest.MinPart)
	}
}

// T-35: NMB's own records keep their short-named members; query and header contexts mask them.
func TestShortNames(t *testing.T) {
	sec := host.Secrets(t)
	tok := sec.New()
	s := build(t, redact.ProfileSupport, nil)
	kept := []string{
		`{"ok":false,"error":{"code":"invalid","key":"ipc.error.invalid","detail":"bad"}}`,
		`{"error":{"code":"refused","key":"api.error.refused"}}`,
		`{"change":{"key":"telegram.token","by":"api"}}`,
		`{"check":"wifi","pass":true}`,
	}
	for _, k := range kept {
		if got := scrub(s, k); got != k {
			t.Errorf("record changed: %q", got)
		}
	}
	if got := scrub(s, "Authorization: Bearer "+tok+"\n"); got != "Authorization: [REDACTED_SECRET]\n" {
		t.Errorf("header: %q", got)
	}
	if got := scrub(s, "Cookie: a="+tok+"; b="+tok+"\n"); got != "Cookie: [REDACTED_SECRET]\n" {
		t.Errorf("cookie header: %q", got)
	}
	if redact.RefusedName("key") || redact.RefusedName("pass") || redact.RefusedName("session") {
		t.Errorf("a short name is refused as a field name")
	}
}

// T-16 (the vectors per key) and T-43 (RefusedName): the two match forms and the exemption,
// through the pairs rule and the name refusal.
func TestNameMatcherVectors(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	cases := []struct {
		name    string
		masked  bool
		refused bool
	}{
		{"user_agent", false, false}, {"user_agent_mode", false, false},
		{"pppoe_user", true, true}, {"admin_username", true, true}, {"wifi_ssid", true, true},
		{"share_wifi_password", false, false}, {"share_wifi_password_hint", true, true},
		{"wifi_password", true, true}, {"share_wireguard_qr", false, false},
		{"share_wireguard_conf", false, false}, {"share_openvpn", false, false},
		{"Public-Endpoint", true, true}, {"API_KEY", true, true}, {"preshared-key", true, true},
		{"superuser", false, false}, {"subdomain", false, false},
	}
	for _, c := range cases {
		out := scrub(s, c.name+"=xvalue1")
		if masked := !strings.Contains(out, "xvalue1"); masked != c.masked {
			t.Errorf("%s=: masked %v, want %v", c.name, masked, c.masked)
		}
		if got := redact.RefusedName(c.name); got != c.refused || s.RefusedName(c.name) != c.refused {
			t.Errorf("RefusedName(%s) = %v, want %v", c.name, got, c.refused)
		}
	}
	for _, name := range []string{"password", "passwd", "passphrase", "psk", "token", "authkey", "apikey",
		"secret", "privatekey", "presharedkey", "credential", "authorization", "cookie", "bearer",
		"user", "login", "account_id", "circuit_id", "case_id", "customer", "email", "chat_id",
		"allowed_chat_ids", "domain", "fqdn", "endpoint", "hostname", "host_name", "from_addr", "to_addrs", "ssid"} {
		if !redact.RefusedName("x_" + name) {
			t.Errorf("x_%s accepted", name)
		}
	}
}

// The personal names of Python's PERSONAL_KEY_RE (nmb/common/redact.py:16-18), written out here
// so the test does not mirror the code's own list; public_endpoint is covered by "endpoint".
func TestPersonalNamesMatchPython(t *testing.T) {
	s := build(t, redact.ProfileSupport, redact.Needles{})
	for _, name := range []string{"user", "username", "login", "account_id", "circuit_id", "case_id",
		"customer", "from_addr", "to_addrs", "email", "allowed_chat_ids", "chat_id", "chat_ids", "domain",
		"fqdn", "public_endpoint", "endpoint", "host_name", "hostname"} {
		if !redact.RefusedName(name) || !redact.RefusedName("telegram_"+name) {
			t.Errorf("%s accepted", name)
		}
		if out := scrub(s, name+"=123456789,987654321"); strings.Contains(out, "123456789") {
			t.Errorf("%s value left: %q", name, out)
		}
	}
}

// T-36: one vector per shape; a PEM block larger than the window masked with one marker and
// the text after END kept; a block without END withholds the rest of its record and the next
// record is kept; the JSON-escaped block; an OpenVPN static key; bare WireGuard keys.
func TestTokenShapes(t *testing.T) {
	sec := host.Secrets(t)
	r := sec.New()[len("test-token-"):] // 16 random characters
	s := build(t, redact.ProfileLog, nil)
	secret := map[string]string{
		"age":    "AGE-SECRET-KEY-1" + strings.Repeat("Q", 40) + strings.ToUpper(r),
		"gh":     "gh" + "p_" + strings.Repeat("a", 20) + r,
		"ghpat":  "github" + "_pat_" + strings.Repeat("b", 10) + r,
		"glpat":  "gl" + "pat-" + strings.Repeat("c", 8) + r,
		"slack":  "xo" + "xb-" + r,
		"aws":    "AK" + "IA" + strings.ToUpper(r),
		"google": "AI" + "za" + strings.Repeat("d", 19) + r,
		"sk":     "sk" + "-proj" + r,
		"ts":     "tskey" + "-auth-" + r,
		"jwt":    "ey" + "J" + r + ".eyJ" + r + "." + r,
		"wg":     "PrivateKey = " + wgKey(sec),
	}
	for name, v := range secret {
		out := scrub(s, "x "+v+" y")
		if strings.Contains(out, r) || !strings.Contains(out, "[REDACTED_SECRET]") {
			t.Errorf("shape %s not masked: %q", name, out)
		}
	}
	ssh := "ssh" + "-ed25519 AAAA" + strings.Repeat("C", 30) + r + " owner"
	if out := scrub(s, ssh); out != "ssh-ed25519 [REDACTED_PERSONAL] owner" {
		t.Errorf("ssh key: %q", out)
	}
	pub := "PublicKey = " + wgKey(sec)
	if out := scrub(s, pub); out != "PublicKey = [REDACTED_PERSONAL]" {
		t.Errorf("public key: %q", out)
	}
	dump := "wg0\t" + wgKey(sec) + "\t" + wgKey(sec) + "\t51820\toff\n"
	if out := scrub(s, dump); out != "wg0\t[REDACTED_SECRET]\t[REDACTED_SECRET]\t51820\toff\n" {
		t.Errorf("wg dump: %q", out)
	}
	notKey := strings.Repeat("Q", 42) + "B="
	if out := scrub(s, "x "+notKey+" y"); !strings.Contains(out, notKey) {
		t.Errorf("a 44-character token with a wrong last character was masked")
	}
}

func TestBlocksDiscardMode(t *testing.T) {
	sec := host.Secrets(t)
	body := strings.Repeat(sec.New()+"\n", 8<<10/27)
	label := "RSA " + "PRIVATE KEY"
	s := build(t, redact.ProfileLog, nil)
	key := pemBlock(label, body)
	out := scrub(s, "before\n"+key+"\nafter\n")
	if out != "before\n[REDACTED_SECRET]\nafter\n" {
		t.Errorf("8 KiB block: %q", trimmed(out))
	}
	escaped := strings.ReplaceAll(key, "\n", `\n`)
	if out := scrub(s, `{"key":"`+escaped+`","x":1}`); out != `{"key":"[REDACTED_SECRET]","x":1}` {
		t.Errorf("JSON-escaped block: %q", trimmed(out))
	}
	static := pemBlock("OpenVPN Static "+"key V1", strings.Repeat("0f1e2d3c4b5a6978", 8))
	if out := scrub(s, "a\n"+static+"\nb"); out != "a\n[REDACTED_SECRET]\nb" {
		t.Errorf("static key: %q", trimmed(out))
	}
	var buf bytes.Buffer
	w := redact.NewWriter(&buf, s)
	open := "-----BEGIN " + label + "-----\n" + body
	if _, err := w.Write([]byte("rec1 " + open)); err != nil {
		t.Fatal(err)
	}
	mustEnd(t, w)
	if _, err := w.Write([]byte("rec2 kept\n")); err != nil {
		t.Fatal(err)
	}
	mustClose(t, w)
	if buf.String() != "rec1 [REDACTED_SECRET]rec2 kept\n" {
		t.Errorf("record without END: %q", trimmed(buf.String()))
	}
	if out := scrub(s, "x "+open+"more\nlines\n"); out != "x [REDACTED_SECRET]" {
		t.Errorf("stream without END: %q", trimmed(out))
	}
}

func trimmed(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

func mustEnd(t *testing.T, w *redact.Writer) {
	t.Helper()
	if err := w.EndRecord(); err != nil {
		t.Fatal(err)
	}
}

func mustClose(t *testing.T, w *redact.Writer) {
	t.Helper()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// T-48: daemon output with the passphrase in named pairs is masked with the needle and, by
// rule 5, without it.
func TestDaemonLines(t *testing.T) {
	sec := host.Secrets(t)
	psk := sec.New()
	planted := redact.Needles{{Key: "network.wifi_psk", Value: psk, Kind: redact.KindSecret}}
	lines := "hostapd: wpa_passphrase=" + psk + "\n" +
		"wpa_supplicant: sae_password=" + psk + "\n" +
		"wpa_supplicant: psk=\"" + psk + "\"\n" +
		"ctrl: SET_NETWORK 0 psk \"x\" passphrase: " + psk + "\n"
	for _, n := range []redact.Needles{planted, nil} {
		out := build(t, redact.ProfileLog, n).Scrub(nil, []byte(lines))
		redacttest.NoLeak(t, out, planted, redacttest.MinPart)
	}
}

// 4.4 point 7, point 8: e-mail addresses and control characters.
func TestEmailAndControls(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	if out := scrub(s, "mail owner.q7@example.com, ok"); out != "mail [REDACTED_EMAIL], ok" {
		t.Errorf("email: %q", out)
	}
	sec := host.Secrets(t)
	v := sec.New()
	n := redact.Needles{{Key: "s", Value: v, Kind: redact.KindSecret}}
	split := v[:8] + "\x1b[0m" + v[8:]
	out := scrub(build(t, redact.ProfileLog, n), "a\x00b\rc "+split)
	if strings.ContainsAny(out, "\x00\r\x1b") {
		t.Errorf("control characters left: %q", out)
	}
	if !strings.HasPrefix(out, "a�b�c ") {
		t.Errorf("replacement: %q", out)
	}
}

// Review round 2: a bracket that only starts like a marker is outside text, so a registered
// secret inside it is masked; real markers and MAC pseudonyms stay as they are (T-33, FZ-01).
func TestMarkerLookalikes(t *testing.T) {
	const psk = "Zq7xVt9pLm3kRw"
	n := redact.Needles{{Key: "s", Value: psk, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileSupport, n)
	for _, in := range []string{"[REDACTED_ " + psk + "]", "[MAC-" + psk + "]",
		"ssid=[REDACTED_x:" + psk + "] ok", "[MAC-LOCAL-" + psk + "]", "[00:1a:2b:MAC-" + psk + "]"} {
		out := scrub(s, in)
		redacttest.NoLeak(t, []byte(out), n, redacttest.MinPart)
	}
	for _, keep := range []string{"[REDACTED_SECRET]", "[MAC-07]", "[MAC-LOCAL-12]", "[MAC-OVERFLOW]",
		"00:1a:2b:[MAC-03]", "[00:1a:2b:MAC-03]"} {
		if out := scrub(s, keep); out != keep {
			t.Errorf("marker changed: %q -> %q", keep, out)
		}
	}
}

// Review round 2: rule 4 alone masks a bot-path token that has no rule-6 shape; DEL and C1
// controls become U+FFFD (4.4 point 8); '=' padding stays inside a secret query value (T-20).
func TestBotPathControlsPadding(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	cases := map[string]string{
		"https://api.telegram.example/bot1234567:AAzzQQxxWWccEE/getMe": "https://api.telegram.example/bot[REDACTED_CHAT_ID]/getMe",
		"a\u009b31mb\x7fc\u0085d":                                      "a�31mb�c�d",
		"https://h.example.test/u?x=1&sig=QUJD=xy&b=2":                 "https://h.example.test/u?x=1&sig=[REDACTED_SECRET]&b=2",
	}
	for in, want := range cases {
		if out := scrub(s, in); out != want {
			t.Errorf("got %q, want %q", out, want)
		}
	}
}
