package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. Strings: escapes, surrogates, invalid UTF-8, what is no JSON.

import (
	"testing"
)

// stringEdge is one raw string body (in the spelling of ue) and what box_name must hold.
type stringEdge struct{ raw, want, code string }

// boxNameOf reads a body whose box_name is the raw string and returns the text or the refusal.
func boxNameOf(raw string) (text string, ok bool, code string) {
	out, code := vIngest(`{"box_uid": "` + vUID + `", "box_name": "` + raw + `"}`)
	if code != "" {
		return "", false, code
	}
	h, _ := out["head"].(map[string]any)
	text, ok = h["box_name"].(string)
	return text, ok, ""
}

func checkStringEdges(t *testing.T, cases []stringEdge) {
	t.Helper()
	for _, c := range cases {
		raw, want := ue(c.raw), ue(c.want)
		got, ok, code := boxNameOf(raw)
		if code != c.code || (code == "" && (!ok || got != want)) {
			t.Errorf("%q: %q present=%v refusal=%q, want %q refusal=%q", raw, got, ok, code, want, c.code)
		}
	}
}

func TestVerifyStringEdges(t *testing.T) {
	checkStringEdges(t, []stringEdge{
		{`~ud800`, "~FFFD", ""},
		{`~udc00`, "~FFFD", ""},
		{`~ud800~ud800`, "~FFFD~FFFD", ""},
		{`~ud800~udc00`, "~xf0~x90~x80~x80", ""},
		{`~udbff~udfff`, "~xf4~x8f~xbf~xbf", ""},
		{`~udc00~ud800`, "~FFFD~FFFD", ""},
		{`~ud800A`, "~FFFDA", ""},
		{`~ud800~n`, "~FFFD\n", ""},
		{`~ud800~u0041`, "~FFFDA", ""},
		{`~ud800~ud83d~ude00`, "~FFFD~xf0~x9f~x98~x80", ""},
		{`~uD83D~uDE00`, "~xf0~x9f~x98~x80", ""},
		{`~ud83d~uDe00`, "~xf0~x9f~x98~x80", ""},
		{`~ud800~u`, "", "invalid_json"},
		{`~ud800~u12`, "", "invalid_json"},
		{`~ud800~udc0`, "", "invalid_json"},
		{`~ud800~`, "", "invalid_json"},
		{`~ud800~x`, "", "invalid_json"},
		{`~u12G4`, "", "invalid_json"},
		{`~U0041`, "", "invalid_json"},
		{`~a`, "", "invalid_json"},
		{`~'`, "", "invalid_json"},
		{`~u0000`, "~FFFD", ""},
		{`~ufffe`, "~xef~xbf~xbe", ""},
		{`~ufeff`, "~xef~xbb~xbf", ""},
		{`~uFFFD`, "~FFFD", ""},
		{"~xef~xbb~xbf", "~xef~xbb~xbf", ""},
		{"~xed~xa0~x80", "~FFFD~FFFD~FFFD", ""}, // a surrogate in UTF-8: three invalid bytes
		{"~xc0~x80", "~FFFD~FFFD", ""},          // overlong NUL
		{"~xe2~x82", "~FFFD~FFFD", ""},          // truncated
		{"~xf4~x90~x80~x80", "~FFFD~FFFD~FFFD~FFFD", ""},
		{"~xf8~x88~x80~x80~x80", "~FFFD~FFFD~FFFD~FFFD~FFFD", ""},
		{"a~x00b", "", "invalid_json"},
		{"a~x1fb", "", "invalid_json"},
		{"a~x09b", "", "invalid_json"},
		{"a~x7fb", "a~FFFDb", ""},
		{`a~u0080b`, "a~FFFDb", ""},
		{"a~xc2~x80b", "a~FFFDb", ""},
		{`a~u2028b`, "a~xe2~x80~xa8b", ""},
	})
}

// NUL, a byte order mark, other encodings and stray bytes outside strings; broken structure.
func TestVerifyNotJSON(t *testing.T) {
	for _, b := range []string{
		"\x00" + vBody(""), vBody("") + "\x00", "\xef\xbb\xbf" + vBody(""), vBody("") + "\xef\xbb\xbf",
		"\xff\xfe{\x00}\x00", " " + vBody(""), "\f" + vBody(""), "\v" + vBody(""), vBody("") + " ",
		`{"box_uid": "` + vUID + `",}`, `{"box_uid": "` + vUID + `" "a": 1}`, `{"box_uid" "` + vUID + `"}`,
		`{"box_uid": "` + vUID + `"}}`, `{"box_uid": "` + vUID + `"}{}`, `{"box_uid": "` + vUID + `"} 1`,
		`{box_uid: "` + vUID + `"}`, `{'box_uid': '` + vUID + `'}`, `{"box_uid": "` + vUID + `" /* c */}`,
		`{"box_uid": "` + vUID + `", "a": [1,]}`, `{"box_uid": "` + vUID + `", "a": [,1]}`, `{"box_uid": "` + vUID + `", "a": TRUE}`,
		`{"box_uid": "` + vUID + `", "a": nul}`, `{"box_uid": "` + vUID + `", "a": truee}`, `{"box_uid": "` + vUID + `", "a": 1 2}`,
		`{"box_uid": "` + vUID + `", "a"}`, `{"box_uid": "` + vUID + `", "a":}`, `{"box_uid": "` + vUID + `", 1: 2}`,
		`{"box_uid": "` + vUID + `", "a": "\ud800`, `{`, `{"`, `{"a`, `{"a"`, `{"a":`, `{"a":1`, `{"a":1,`, " ", "\n",
	} {
		if _, code := vIngest(b); code != "invalid_json" {
			t.Errorf("%q: %q, want invalid_json", b, code)
		}
	}
}

// The ends of the surrogate ranges and of the control ranges, one by one. (An empty text is
// wanted as "present and empty"; boxNameOf gives that for the case of the plain space only.)
func TestVerifyEscapeRangeEnds(t *testing.T) {
	checkStringEdges(t, []stringEdge{
		{`~ud7ff`, "~xed~x9f~xbf", ""},
		{`~ue000`, "~xee~x80~x80", ""},
		{`~udbff`, "~FFFD", ""},
		{`~udfff`, "~FFFD", ""},
		{`~ud800~ue000`, "~FFFD~xee~x80~x80", ""},
		{`~ud800~udbff`, "~FFFD~FFFD", ""},
		{`~ud800~ud7ff`, "~FFFD~xed~x9f~xbf", ""},
		{`~udbff~udc00`, "~xf4~x8f~xb0~x80", ""},
		{`~ud800~udfff`, "~xf0~x90~x8f~xbf", ""},
		{`~udc00~udc00`, "~FFFD~FFFD", ""},
		{`~udc00~udfff`, "~FFFD~FFFD", ""},
		{`~udfff~udc00`, "~FFFD~FFFD", ""},
		{`~u001f`, "~FFFD", ""},
		{`~u0020`, " ", ""},
		{`~u007e`, "~x7e", ""},
		{`~u007f`, "~FFFD", ""},
		{`~u009f`, "~FFFD", ""},
		{`~u00a0`, "~xc2~xa0", ""},
		{`~u0009~u000a~u000b~u000d`, "~x09~x0a~FFFD~FFFD", ""},
		{"~x1f", "", "invalid_json"},
		{"~x1e", "", "invalid_json"},
		{"~x01", "", "invalid_json"},
		{"~x0a", "", "invalid_json"},
		{"~x20", " ", ""},
		{`~u00e`, "", "invalid_json"},
		{`~u00`, "", "invalid_json"},
		{`~u0`, "", "invalid_json"},
		{`~u`, "", "invalid_json"},
	})
}

// A body that ends inside an escape, in a buffer that goes on: the bytes behind the body are
// never read and the body is never accepted (V-02: hex digits one byte behind the body).
func TestVerifyEscapeAtTheEndOfTheBody(t *testing.T) {
	whole := []byte(ue(`{"box_uid": "` + vUID + `", "box_name": "~u00e9"}XXXXXXXX`))
	for cut := len(whole) - 20; cut < len(whole)-8; cut++ {
		if _, r := ParseIngest(whole[:cut], vOpt()); r != RefInvalidJSON {
			t.Errorf("body cut at %d (%q): %s", cut, whole[:cut], r.Code())
		}
	}
	short := []byte(ue(`{"box_uid": "`+vUID+`", "x": "~u004`) + `1"}`)
	if _, r := ParseIngest(short[:len(short)-3], vOpt()); r != RefInvalidJSON {
		t.Errorf("a body that ends after three hex digits, with the fourth behind it in the buffer: %s", r.Code())
	}
}
