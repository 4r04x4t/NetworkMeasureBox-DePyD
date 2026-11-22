package redact_test

import (
	"strings"
	"testing"

	"nmb/internal/redact"
)

// C-04b-1, second round. The rule: on any input, also one that already holds text that looks
// like a marker or a pseudonym and that this package did not write, opacity may keep marker
// text from creating a match; it never hides other text from a rule.

// The vendor prefix before "[MAC-n]" is text for every rule: only the bracketed marker is
// opaque. An address, an e-mail address or a token shape that ends in the prefix of a forged
// pseudonym is masked as on any other line.
func TestVendorPrefixIsText(t *testing.T) {
	slack := "xo" + "xb-1234567890-ab"
	cases := []struct{ in, llm string }{
		{"client " + docMAC(1) + ":[MAC-01]", "client 00:00:5e:[MAC-01]:[MAC-01]"},
		{"client " + docMAC(1) + ":[MAC-07] " + docMAC(1), "client 00:00:5e:[MAC-01]:[MAC-07] 00:00:5e:[MAC-01]"},
		{"peer 192.0.2.10:00:5e:[MAC-01] up", "peer " + mIP + ":00:5e:[MAC-01] up"},
		{"from a.b@example.com:00:5e:[MAC-01] up", "from " + mEmail + ":00:5e:[MAC-01] up"},
		{"x 2001:db8::aa:bb:cc:[MAC-01] y", "x " + mIP + ":[MAC-01] y"},
		{"x " + slack + ":00:5e:[MAC-01]", "x " + mSecret + ":00:5e:[MAC-01]"},
		{"x password=00:00:5e:[MAC-01] y", "x password=" + mSecret + " y"},
		// A word character before the prefix changes nothing: there is no unit to bound.
		{"x9 a00:00:5e:[MAC-01] " + docMAC(2) + ":[MAC-01]", "x9 a00:00:5e:[MAC-01] 00:00:5e:[MAC-01]:[MAC-01]"},
	}
	s := build(t, redact.ProfileLLM, fpNeedles())
	for _, c := range cases {
		if got := fixedPoint(t, s, c.in); got != c.llm {
			t.Errorf("%q:\n   got  %q\n   want %q", c.in, got, c.llm)
		}
	}
	for _, p := range allProfiles() {
		got := fixedPoint(t, build(t, p, fpNeedles()), "from a.b@example.com:00:5e:[MAC-01] up")
		if strings.Contains(got, "example.com") {
			t.Errorf("profile %s: the e-mail address before a forged pseudonym is kept: %q", p, got)
		}
	}
}

// The pseudonym this package writes for a MAC after a secret name ("token.<MAC>" becomes
// "token.xx:xx:xx:[MAC-n]", a "name:" pair) settles on the masked form in the first pass.
func TestPseudonymAfterSecretNameSettles(t *testing.T) {
	s := build(t, redact.ProfileLLM, fpNeedles())
	for in, want := range map[string]string{
		"x token." + docMACDash(1) + " up":   "x token." + mSecret + " up",
		"x token-" + docMACDotted(1) + " up": "x token-" + mSecret + " up",
		"x port." + docMACDash(1) + " up":    "x port.00:00:5e:[MAC-01] up",
	} {
		if got := fixedPoint(t, s, in); got != want {
			t.Errorf("%q:\n   got  %q\n   want %q", in, got, want)
		}
	}
}

// A name is judged on its own text, the bytes of a marker in it left out: a secret or personal
// name with a marker before, after or inside it still masks its value, in a quoted name, a
// name=value pair and a query parameter. Only a name whose secret word stands in the marker
// alone keeps its value.
func TestNameWithMarker(t *testing.T) {
	const pw, pers = "hunter7x", "[REDACTED_PERSONAL]"
	masked := map[string]string{
		`{"password[MAC-01]":"` + pw + `"}`:            `{"password[MAC-01]":"` + mSecret + `"}`,
		`{"[MAC-01]password":"` + pw + `"}`:            `{"[MAC-01]password":"` + mSecret + `"}`,
		`{"pass[MAC-01]word":"` + pw + `"}`:            `{"pass[MAC-01]word":"` + mSecret + `"}`,
		`{"pass` + mSecret + `word": "` + pw + `"}`:    `{"pass` + mSecret + `word": "` + mSecret + `"}`,
		`{"share_wifi_password[MAC-01]":"` + pw + `"}`: `{"share_wifi_password[MAC-01]":"` + mSecret + `"}`,
		`{"user[MAC-LOCAL-01]": "bob-q7"}`:             `{"user[MAC-LOCAL-01]": "` + pers + `"}`,
		"x password[MAC-01]=" + pw + " y":              "x password[MAC-01]=" + mSecret + " y",
		"x pass[MAC-01]word=" + pw + " y":              "x pass[MAC-01]word=" + mSecret + " y",
		"x [MAC-01]password=" + pw + " y":              "x [MAC-01]password=" + mSecret + " y",
		"x a1[MAC-OVERFLOW]user=bob-q7 y":              "x a1[MAC-OVERFLOW]user=" + pers + " y",
		"x?pass[MAC-01]word=" + pw + "&a=1":            "x?pass[MAC-01]word=" + mSecret + "&a=1",
		"x?[MAC-01]token=" + pw + "&a=1":               "x?[MAC-01]token=" + mSecret + "&a=1",
		"x?a=1&" + mEmail + "sig=" + pw:                "x?a=1&" + mEmail + "sig=" + mSecret,
	}
	// The length of a name is that of its own text; a quoted name counts with its markers, as on
	// f8d9099. A name over 128 bytes is secret and its value runs to the line's end.
	chain := strings.Repeat("[REDACTED_CHAT_ID]", 9) // 162 bytes of markers
	long := "x a" + chain + strings.Repeat("b", 128)
	masked[`{"`+chain+`":"0000"}`] = `{"` + chain + `":"` + mSecret + `"}`
	masked[long+"=0000 y"] = long + "=" + mSecret
	kept := []string{
		"x " + chain + "=0000 y",
		"x " + chain + ": 0000 y",
		"x a" + chain + strings.Repeat("b", 127) + "=0000 y",
		"u?" + chain + "=0000&a=1",
		`{"` + mSecret + `":"0000"}`,
		`{"note1 ` + mSecret + `": "plainvalue"}`,
		`{"share_wifi_password":"on"}`,
		"x " + mSecret + "=0000 y",
		"x a" + mSecret + "b=0000 y",
		"x?" + mSecret + "=0000&a=1",
	}
	for _, p := range allProfiles() {
		s := build(t, p, nil)
		for in, want := range masked {
			if got := fixedPoint(t, s, in); got != want {
				t.Errorf("profile %s, %q:\n   got  %q\n   want %q", p, in, got, want)
			}
		}
		for _, in := range kept {
			if got := fixedPoint(t, s, in); got != in {
				t.Errorf("profile %s: changed: %q -> %q", p, in, got)
			}
		}
	}
}

// 4.4 point 3: the name of a query parameter starts at the first '?' and is not started again
// by a later one (net/url reads "token?x" as the name).
func TestQueryNameWithQuestionMark(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	for in, want := range map[string]string{
		"x?token?x=hunter7x":    "x?token?x=" + mSecret,
		"x?a=1&token?x=hunter7": "x?a=1&token?x=" + mSecret,
		"x?port?x=hunter7x":     "x?port?x=hunter7x",
	} {
		if got := fixedPoint(t, s, in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// 4.4 point 6: a block on one line ends at the END line of its own label, compared in the text
// as on a later line: two different markers in the labels are two labels.
func TestBlockLabelWithMarkerOnOneLine(t *testing.T) {
	begin := func(m string) string { return "-----BEGIN " + m + " PRIVATE KEY-----" }
	end := func(m string) string { return "-----END " + m + " PRIVATE KEY-----" }
	s := build(t, redact.ProfileLog, nil)
	same := "x " + begin("[REDACTED_DDNS]") + "BODYLINE7" + end("[REDACTED_DDNS]") + " after\nline2\n"
	if got, want := fixedPoint(t, s, same), "x "+mSecret+" after\nline2\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	other := "x " + begin("[REDACTED_DDNS]") + "BODYLINE7" + end("[REDACTED_SITE]") + " after\nBODYLINE8\n"
	if got, want := fixedPoint(t, s, other), "x "+mSecret; got != want {
		t.Errorf("another label ended the block: got %q, want %q", got, want)
	}
}
