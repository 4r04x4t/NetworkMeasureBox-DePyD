package redact_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
)

// T-02: every secret key of the brief's list with a fake value → [REDACTED_SECRET]; no number
// equal to the value's length next to a marker (KF-0005). keys.json is not on main yet, so the
// keys are the brief's named ones (notes, difference 3).
func TestSecretKeysMasked(t *testing.T) {
	sec := host.Secrets(t)
	keys := []string{"backup.backup_passphrase", "network.wifi_psk", "wifi_uplink.password",
		"network.pppoe_password", "tailscale.auth_key", "collector.token", "duckdns.token", "proxy.password"}
	var n redact.Needles
	var text strings.Builder
	for _, k := range keys {
		n = append(n, redact.Needle{Key: k, Value: sec.New(), Kind: redact.KindSecret})
		text.WriteString("got " + n[len(n)-1].Value + " from the store\n")
	}
	out := scrub(build(t, redact.ProfileSupport, n), text.String())
	redacttest.NoLeak(t, []byte(out), n, redacttest.MinPart)
	if c := strings.Count(out, "[REDACTED_SECRET]"); c != len(keys) {
		t.Errorf("%d secret markers, want %d", c, len(keys))
	}
	length := strconv.Itoa(len(n[0].Value))
	if strings.Contains(out, length) {
		t.Errorf("the output holds the value's length %s (KF-0005)", length)
	}
}

// T-03: chat ids, the bot token (needle and shape) and the bot URL path → [REDACTED_CHAT_ID].
func TestChatMarker(t *testing.T) {
	sec := host.Secrets(t)
	tok := botToken(sec)
	n := redact.Needles{{Key: "telegram.allowed_chat_ids", Value: "48151623", Kind: redact.KindChat},
		{Key: "telegram.token", Value: tok, Kind: redact.KindChat}}
	text := "chat 48151623 token " + tok + " url https://api.telegram.example/bot" + tok + "/getMe"
	for _, s := range []*redact.Scrubber{build(t, redact.ProfileLog, n), build(t, redact.ProfileLog, nil)} {
		out := scrub(s, "url https://api.telegram.example/bot"+tok+"/getMe token "+tok)
		if strings.Contains(out, tok) || strings.Count(out, "[REDACTED_CHAT_ID]") != 2 {
			t.Errorf("bot token not masked as chat: %d markers", strings.Count(out, "[REDACTED_CHAT_ID]"))
		}
	}
	out := scrub(build(t, redact.ProfileLog, n), text)
	redacttest.NoLeak(t, []byte(out), n[1:], redacttest.MinPart)
	if strings.Contains(out, "48151623") || !strings.Contains(out, "/bot[REDACTED_CHAT_ID]/getMe") {
		t.Errorf("chat id or bot path wrong")
	}
}

// T-04, T-05: account and circuit ids → [REDACTED_CIRCUIT_ID]; the DuckDNS domain alone and
// as <name>.duckdns.org → [REDACTED_DDNS].
func TestCircuitAndDDNSMarkers(t *testing.T) {
	n := redact.Needles{{Key: "isp.account_id", Value: "ACC-4711-Q", Kind: redact.KindCircuit},
		{Key: "isp.circuit_id", Value: "DEU.LINE.0815", Kind: redact.KindCircuit},
		{Key: "duckdns.domain", Value: "myhome-q7", Kind: redact.KindDDNS}}
	out := scrub(build(t, redact.ProfileSupport, n),
		"account ACC-4711-Q line DEU.LINE.0815 name myhome-q7 host MYHOME-Q7.duckdns.example")
	want := "account [REDACTED_CIRCUIT_ID] line [REDACTED_CIRCUIT_ID] name [REDACTED_DDNS] host [REDACTED_DDNS].duckdns.example"
	if out != want {
		t.Errorf("got  %q\nwant %q", out, want)
	}
}

// T-14: one text with a bot token, chat ids, a Wi-Fi key, an account number and a circuit id:
// each gets its marker in support and llm.
func TestMixedTextEachMarker(t *testing.T) {
	sec := host.Secrets(t)
	tok, psk := botToken(sec), sec.New()
	n := redact.Needles{{Key: "telegram.token", Value: tok, Kind: redact.KindChat},
		{Key: "telegram.allowed_chat_ids", Value: "48151623", Kind: redact.KindChat},
		{Key: "network.wifi_psk", Value: psk, Kind: redact.KindSecret},
		{Key: "isp.account_id", Value: "ACC-4711-Q", Kind: redact.KindCircuit},
		{Key: "isp.circuit_id", Value: "DEU.LINE.0815", Kind: redact.KindCircuit}}
	text := tok + " | 48151623 | " + psk + " | ACC-4711-Q | DEU.LINE.0815"
	want := "[REDACTED_CHAT_ID] | [REDACTED_CHAT_ID] | [REDACTED_SECRET] | [REDACTED_CIRCUIT_ID] | [REDACTED_CIRCUIT_ID]"
	for _, p := range []redact.Profile{redact.ProfileSupport, redact.ProfileLLM} {
		if out := scrub(build(t, p, n), text); out != want {
			t.Errorf("profile %s: got %q", p, out)
		}
	}
}

// percentAllRef escapes every byte outside RFC 3986's unreserved set (independent of the code).
func percentAllRef(v string, lower bool) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		f := "%%%02X"
		if lower {
			f = "%%%02x"
		}
		fmt.Fprintf(&b, f, c)
	}
	return b.String()
}

// T-37 vectors must differ from each other, or one variant can hide behind another.
func TestNeedleVariantsDistinct(t *testing.T) {
	v := "Zq7x" + "\"\\<>&' \x01ü\t\r:=+/"
	seen := map[string]string{}
	for name, form := range variantForms(t, v) {
		if other, ok := seen[form]; ok {
			t.Errorf("variants %s and %s give the same vector", name, other)
		}
		seen[form] = name
	}
}

// T-37, newline half: a value with a line feed, in every form that escapes it (a raw line feed
// ends the record, so raw and html forms are out of scope here).
func TestNeedleVariantsNewline(t *testing.T) {
	sec := host.Secrets(t)
	v := sec.New() + "\n" + sec.New()
	n := redact.Needles{{Key: "proxy.password", Value: v, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLog, n)
	for name, form := range variantForms(t, v) {
		if strings.Contains(form, "\n") {
			continue
		}
		out := scrub(s, "before "+form+" after")
		if out != "before [REDACTED_SECRET] after" {
			t.Errorf("variant %s not masked whole: %q", name, out)
		}
	}
}

// T-37: a planted secret with ", \, <, >, &, ', a space, a control character and a non-ASCII
// letter, written in each variant by the Go function named, is masked in each.
func TestNeedleVariants(t *testing.T) {
	sec := host.Secrets(t)
	v := sec.New() + "\"\\<>&' \x01ü\t\r:=+/"
	n := redact.Needles{{Key: "proxy.password", Value: v, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLog, n)
	for name, form := range variantForms(t, v) {
		out := scrub(s, "before "+form+" after")
		if !strings.HasPrefix(out, "before [REDACTED_SECRET]") || !strings.HasSuffix(out, " after") {
			t.Errorf("variant %s not masked whole", name)
		}
		redacttest.NoLeak(t, []byte(out), n, redacttest.MinPart)
	}
}

func variantForms(t *testing.T, v string) map[string]string {
	t.Helper()
	var minimal bytes.Buffer
	enc := json.NewEncoder(&minimal)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	htmlJSON, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var x bytes.Buffer
	if err := xml.EscapeText(&x, []byte(v)); err != nil {
		t.Fatal(err)
	}
	inner := func(q string) string { return q[1 : len(q)-1] }
	path := url.PathEscape(v)
	return map[string]string{
		"raw": v, "json-minimal": inner(strings.TrimSpace(minimal.String())),
		"json-html": inner(string(htmlJSON)), "quote": inner(strconv.Quote(v)),
		"quote-ascii": inner(strconv.QuoteToASCII(v)), "html": html.EscapeString(v),
		"xml": x.String(), "path-upper": path, "path-lower": lowerEscapes(path),
		"query": url.QueryEscape(v), "query-lower": lowerEscapes(url.QueryEscape(v)),
		"percent-all-upper": percentAllRef(v, false), "percent-all-lower": percentAllRef(v, true),
	}
}

func lowerEscapes(s string) string {
	return regexp.MustCompile(`%[0-9A-F]{2}`).ReplaceAllStringFunc(s, strings.ToLower)
}

// T-38: needle lengths and folding: a 3-byte secret is no needle; a 3-byte personal needle
// matches at token boundaries only; simple folding for personal, none for secret; ß against SS
// is not folded (the documented limit).
func TestNeedleLengthsAndFolding(t *testing.T) {
	sec := host.Secrets(t)
	secret := sec.New()
	n := redact.Needles{{Key: "a", Value: "q7x", Kind: redact.KindSecret},
		{Key: "geo.city", Value: "Ulm", Kind: redact.KindPersonal},
		{Key: "geo.city2", Value: "München", Kind: redact.KindPersonal},
		{Key: "geo.street", Value: "Straße", Kind: redact.KindPersonal},
		{Key: "s", Value: secret, Kind: redact.KindSecret}}
	s := build(t, redact.ProfileLLM, n)
	cases := []struct{ in, want string }{
		{"code q7x here", "code q7x here"},
		{"in Ulm.", "in [REDACTED_PERSONAL]."},
		{"Ulmer Str, ulm-x, gap=3", "Ulmer Str, ulm-x, gap=3"},
		{"München MÜNCHEN münchen", "[REDACTED_PERSONAL] [REDACTED_PERSONAL] [REDACTED_PERSONAL]"},
		{"STRASSE", "STRASSE"},
		{strings.ToUpper(secret), strings.ToUpper(secret)},
		{secret, "[REDACTED_SECRET]"},
	}
	for _, c := range cases {
		if got := scrub(s, c.in); got != c.want {
			t.Errorf("case %q: got %q", c.want, got)
		}
	}
}

// T-18: a run-time needle added with With is masked in the holder's own log text; the base
// scrubber is unchanged.
func TestRunTimeNeedles(t *testing.T) {
	sec := host.Secrets(t)
	base := build(t, redact.ProfileLog, nil)
	voucher := redact.Needles{{Key: "run", Value: sec.New(), Kind: redact.KindSecret}}
	s, err := base.With(voucher)
	if err != nil {
		t.Fatal(err)
	}
	line := "portal login with voucher " + voucher[0].Value
	redacttest.NoLeak(t, s.Scrub(nil, []byte(line)), voucher, redacttest.MinPart)
	if !strings.Contains(scrub(base, line), voucher[0].Value) {
		t.Errorf("With changed the base scrubber")
	}
}

// 4.11: over the needle limits the build fails closed with too_many_needles, every variant
// counted.
func TestNeedleLimits(t *testing.T) {
	var n redact.Needles
	for i := 0; i < redact.MaxNeedles/2+1; i++ {
		n = append(n, redact.Needle{Key: "k", Value: "value-" + strconv.Itoa(i) + "/x y", Kind: redact.KindSecret})
	}
	_, err := redact.BuildScrubber(redact.ProfileLog, n)
	var e *redact.Error
	if !asError(err, &e) || e.Code != redact.CodeTooManyNeedles {
		t.Fatalf("err %v, want too_many_needles", err)
	}
	big := redact.Needles{{Key: "k", Value: strings.Repeat("Z", redact.MaxNeedleBytes+1), Kind: redact.KindSecret}}
	if _, err := redact.BuildScrubber(redact.ProfileLog, big); !asError(err, &e) || e.Code != redact.CodeTooManyNeedles {
		t.Fatalf("err %v, want too_many_needles for the byte limit", err)
	}
	if strings.Contains(err.Error(), "value-") {
		t.Errorf("the error names a value")
	}
}
