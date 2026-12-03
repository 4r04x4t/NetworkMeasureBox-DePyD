package store

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// MaxRawJSON is the limit of speedtest.raw_json (F-04b 3.5.5): 1 MiB.
const MaxRawJSON = 1 << 20

// MaxParamsJSON is the limit of event.params (F-04b 3.5.8).
const MaxParamsJSON = 2000

// FreeText cuts s to at most limit bytes at a rune boundary after replacing invalid UTF-8 and
// every control character (C0, DEL and C1) other than TAB and LF with U+FFFD (F-04b 3.3 point 6).
func FreeText(s string, limit int) string {
	var b strings.Builder
	b.Grow(min(len(s), limit))
	for _, r := range strings.ToValidUTF8(s, "�") {
		if r < 0x20 && r != '\t' && r != '\n' || r >= 0x7f && r <= 0x9f {
			r = utf8.RuneError
		}
		if b.Len()+utf8.RuneLen(r) > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Token checks a short code-like text (labels of no free text: source, kind, rule, iface):
// valid UTF-8, no control character, 1..limit bytes. It refuses rather than cuts, because a cut
// code would be another code.
func Token(s string, limit int) error {
	if s == "" || len(s) > limit || !utf8.ValidString(s) {
		return Invalid("text")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return Invalid("text")
		}
	}
	return nil
}

// Printable checks printable ASCII of at most limit bytes (tcp_window, engine_version).
func Printable(s string, limit int) error {
	if len(s) > limit {
		return Invalid("text")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return Invalid("text")
		}
	}
	return nil
}

// JSONObject checks that b is one JSON object of at most limit bytes. The bytes are stored as
// they are, never re-encoded (brief 4.4, T-RAW-1).
func JSONObject(b []byte, limit int) error {
	if len(b) == 0 || len(b) > limit || !json.Valid(b) {
		return Invalid("json")
	}
	if t := bytes.TrimLeft(b, " \t\r\n"); len(t) == 0 || t[0] != '{' {
		return Invalid("json")
	}
	return nil
}
