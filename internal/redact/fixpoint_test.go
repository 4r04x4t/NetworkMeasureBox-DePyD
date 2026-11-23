package redact_test

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// Needles of the fixed-point tests: none of them holds a name of the matcher, so a name beside
// one is judged by its own text.
const (
	fpNeedle = "qj7Wm2xVbnQ9"
	fpSpaced = "zq xw"
	fpWord   = "ACTED" // stands inside "[REDACTED_SECRET]"
)

func fpNeedles() redact.Needles {
	return redact.Needles{
		{Key: "s", Value: fpNeedle, Kind: redact.KindSecret},
		{Key: "sp", Value: fpSpaced, Kind: redact.KindSecret},
		{Key: "w", Value: fpWord, Kind: redact.KindSecret},
		{Key: "c", Value: "9900112233", Kind: redact.KindChat},
		{Key: "p", Value: "München", Kind: redact.KindPersonal},
		{Key: "ip4", Value: "192.0.2.0/24", Kind: redact.KindPublicIP},
		{Key: "ip6", Value: "2001:db8::/32", Kind: redact.KindPublicIP},
		{Key: "site", Value: "site-alpha", Kind: redact.KindSite},
	}
}

func fpShape() string { return "AK" + "IA" + strings.Repeat("0", 16) }

func fpBot() string { return "12345678:" + strings.Repeat("a", 35) }

const (
	mSecret = "[REDACTED_SECRET]"
	mIP     = "[REDACTED_PUBLIC_IP]"
	mEmail  = "[REDACTED_EMAIL]"
)

// fixedPoint checks T-33 on one input: a second pass changes nothing, and any split of the input
// gives the same output. It returns the first output.
func fixedPoint(t *testing.T, s *redact.Scrubber, in string) string {
	t.Helper()
	once := s.Scrub(nil, []byte(in))
	if twice := s.Scrub(nil, once); !bytes.Equal(once, twice) {
		t.Errorf("profile %s: not idempotent\n   in   =%q\n   once =%q\n   twice=%q", s.Profile(), in, once, twice)
	}
	checkSplits(t, s, []byte(in))
	return string(once)
}

type fpCase struct {
	name, in string
	llm      string // the whole first output in profile llm
}

// fpCases are the inputs of the independent check of C-04b-1 (notes 11.4), by finding.
func fpCases() []fpCase {
	mac, shape := docMAC(1), fpShape()
	return []fpCase{
		// 1: a marker in a query parameter's name is not part of the name's text; a name that is
		// nothing but a marker is no name, so the value stays.
		{"query name is a needle", "?" + fpWord + "=0000", "?" + mSecret + "=0000"},
		{"query name is a token shape", "?" + shape + "=0000", "?" + mSecret + "=0000"},
		{"query name holds userinfo", schemeURL("&a", "b@c=d"), "&a://" + mSecret + "@c=d"},
		{"query name is a needle, in a URL", "https://h.example.test/x?" + fpNeedle + "=value77", "https://h.example.test/x?" + mSecret + "=value77"},
		{"query name with a needle after a secret name", "?token(" + fpSpaced + ")=value77", "?token(" + mSecret + ")=" + mSecret}, // the name's own text holds "token"
		// 2: the MAC and address rules look past a single ':'.
		{"registered address, ':', token shape", "2001:db8::1:" + shape, mIP + ":" + mSecret},
		{"MAC, ':', e-mail address", "02:00:00:00:00:01:a@example.com", "[MAC-LOCAL-01]:" + mEmail},
		{"MAC, ':', token shape", mac + ":" + shape, "00:00:5e:[MAC-01]:" + mSecret},
		// 3: a pair, Bearer or query value runs through separators and '='.
		{"pair value with a needle, then ')'", "(user=x password=" + fpSpaced + ")", "(user=[REDACTED_PERSONAL] password=" + mSecret},
		{"pair value with a needle, ')' and a tail", "password=" + fpSpaced + ")tail", "password=" + mSecret},
		{"Bearer value with a needle, ')' and a tail", "Bearer " + fpSpaced + ")tail", "Bearer " + mSecret},
		{"pair value that holds a quoted pair", `token=a"token":"b c"d`, "token=" + mSecret},
		// 5: a marker is not a secret name. The vendor prefix of a pseudonym is text like any
		// other: after a secret name and ':' it is a value, and the line settles on the masked form.
		{"quoted name is a needle", `"` + fpWord + `":"0000"`, `"` + mSecret + `":"0000"`},
		{"quoted name is a needle, JSON", `{"` + fpNeedle + `": "plainvalue"}`, `{"` + mSecret + `": "plainvalue"}`},
		{"dashed MAC after a secret name and '.'", "token.02-00-00-00-00-01", "token.[MAC-LOCAL-01]"},
		{"dashed universal MAC after a secret name and '.'", "token." + docMACDash(1), "token." + mSecret},
		{"dotted MAC after a secret name and '-'", "token-" + docMACDotted(1), "token-" + mSecret},
		// 6: a chain of matches, each uncovered by the one after it.
		{"six bot tokens in a row", strings.Repeat(fpBot(), 6), strings.Repeat("[REDACTED_CHAT_ID]", 6)},
		{"six bot tokens and a needle", strings.Repeat(fpBot(), 6) + fpNeedle, strings.Repeat("[REDACTED_CHAT_ID]", 6) + mSecret},
		// 7: the text beside a MAC is read as it is written, not as a stand-in.
		{"SSH key text before a MAC", "ssh-rsa AAAA" + strings.Repeat("B", 24) + "/" + mac, "ssh-rsa AAAA" + strings.Repeat("B", 24) + "/00:00:5e:[MAC-01]"},
		{"SSH key text, a MAC, a needle", "ssh-rsa AAAA" + strings.Repeat("B", 24) + "/" + mac + fpNeedle, "ssh-rsa AAAA" + strings.Repeat("B", 24) + "/00:00:5e:[MAC-01]" + mSecret},
	}
}

// T-33 (C-04b-1 fix round): every input of the independent check is a fixed point after one
// pass in every profile, for any split, and has the stated output in profile llm.
func TestFixedPointFindings(t *testing.T) {
	for _, c := range fpCases() {
		t.Run(c.name, func(t *testing.T) {
			for _, p := range []redact.Profile{redact.ProfileLog, redact.ProfileSupport, redact.ProfileSelftest} {
				fixedPoint(t, build(t, p, fpNeedles()), c.in)
			}
			if once := fixedPoint(t, build(t, redact.ProfileLLM, fpNeedles()), c.in); once != c.llm {
				t.Errorf("got  %q\n   want %q", once, c.llm)
			}
		})
	}
}

// T-33: markers and MAC pseudonyms in the input are opaque to every rule: they are no name, no
// part of a name's text and no delimiter, they are kept, and a value still runs through them.
// Opacity never hides the text around a marker: a name is judged on its own text (kept only
// where the marker alone carries the secret word), and the vendor prefix before "[MAC-n]" is
// read by every rule.
func TestMarkersAreOpaque(t *testing.T) {
	s := build(t, redact.ProfileLLM, fpNeedles())
	kept := []string{
		`"` + mSecret + `":"0000"`,
		`{"note ` + mSecret + `": "plainvalue"}`,
		`"1` + mSecret + `": "0000"`,
		"?" + mSecret + "=0000",
		"x?a=1&" + mSecret + "=0000",
		"x?a=1&to" + mEmail + "=0000",
		"dev 00:00:5e:[MAC-01] up",
		"token.[MAC-LOCAL-01] up",
		"addr=" + linkLocal() + "[00:00:5e:MAC-01] up",
		"https://" + mSecret + "@h.example.test/p",
		mSecret + mEmail + "[REDACTED_CHAT_ID]",
	}
	for _, in := range kept {
		if got := fixedPoint(t, s, in); got != in {
			t.Errorf("changed: %q -> %q", in, got)
		}
	}
	masked := map[string]string{
		`{"note ` + mSecret + ` token": "plainvalue"}`: `{"note ` + mSecret + ` token": "` + mSecret + `"}`,
		"x?a=1&token" + mSecret + "=0000":              "x?a=1&token" + mSecret + "=" + mSecret,
		"x token.00:00:5e:[MAC-01] up":                 "x token.00:" + mSecret + " up",
		"password_[MAC-OVERFLOW]=0000":                 "password_[MAC-OVERFLOW]=" + mSecret,
		"token=abc" + mSecret + "def tail":             "token=" + mSecret + " tail",
		"password=00:00:5e:[MAC-01] tail":              "password=" + mSecret + " tail",
		mSecret + "user=bob-q7":                        mSecret + "user=[REDACTED_PERSONAL]",
		"00:00:5e:[MAC-01]:" + fpShape():               "00:00:5e:[MAC-01]:" + mSecret,
		`"[REDAKTED_SECRET]":"0000"`:                   `"[REDAKTED_SECRET]":"` + mSecret + `"`, // not a marker: plain text
	}
	for in, want := range masked {
		if got := fixedPoint(t, s, in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// T-33: a registered value that the written form of a pseudonym creates is masked with the whole
// address (the dashed MAC holds no "00:00:5e", its pseudonym does).
func TestNeedleInsidePseudonym(t *testing.T) {
	n := redact.Needles{{Key: "site", Value: "00:00:5e", Kind: redact.KindSite}}
	s := build(t, redact.ProfileLLM, n)
	if got := fixedPoint(t, s, "dev "+docMACDash(1)+" up"); got != "dev [REDACTED_SITE] up" {
		t.Errorf("got %q", got)
	}
}

// 4.11 (C-04b-1 fix round, finding 6): a chain longer than the bound of settle is not followed;
// the line is masked whole, so no bot token is left that a later pass would mask.
func TestChainOverTheBound(t *testing.T) {
	s := build(t, redact.ProfileLog, fpNeedles())
	in := "head " + strings.Repeat(fpBot(), 12) + " tail\nnext line\n"
	got := fixedPoint(t, s, in)
	if want := mSecret + "\nnext line\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	seven := "head " + strings.Repeat(fpBot(), 7) + " tail\n"
	if got, want := fixedPoint(t, s, seven), "head "+strings.Repeat("[REDACTED_CHAT_ID]", 7)+" tail\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// T-10, 4.11: MAC numbers follow the order in the text also when a MAC is found in a later
// round, and a pseudonym that a later round masks uses no number.
func TestMACNumbersAfterSettle(t *testing.T) {
	s := build(t, redact.ProfileLLM, fpNeedles())
	in := docMAC(1) + fpNeedle + " " + docMAC(2) + " " + fpNeedle + "user=" + docMAC(3) + " " + docMAC(4) + "\n"
	want := "00:00:5e:[MAC-01]" + mSecret + " 00:00:5e:[MAC-02] " + mSecret + "user=[REDACTED_PERSONAL] 00:00:5e:[MAC-03]\n"
	if got := fixedPoint(t, s, in); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A block whose label is found only after a needle in it is masked (the label was too long
// before): the END line of the input still ends it.
func TestBlockLabelAfterSettle(t *testing.T) {
	long := strings.Repeat("Lq7", 20)
	s := build(t, redact.ProfileLog, redact.Needles{{Key: "s", Value: long, Kind: redact.KindSecret}})
	in := pemBlock(long+" PRIVATE KEY", "BODYLINE7") + "\nafter\n"
	if got := fixedPoint(t, s, in); got != mSecret+"\nafter\n" {
		t.Errorf("got %q", got)
	}
}

func matrixAtoms() []string {
	z := strings.Repeat
	return []string{
		fpNeedle, fpSpaced, "pa/ss&w,d", "9900112233", "München", fpWord,
		docMAC(1), "02:00:00:00:00:01", docMACDash(2), docMACDotted(3), docMACUpper(4), docEUI(linkLocal(), 5),
		"192.0.2.10", "192.0.2.11:8080", "2001:db8::1", "[2001:db8::2]:443", "198.51.100.7",
		"a.b@example.com", "site-alpha",
		fpShape(), "gh" + "p_" + z("a", 36), "s" + "k-" + z("b", 10) + "7" + z("c", 10),
		"ey" + "J" + z("a", 12) + ".ey" + "J" + z("b", 12) + "." + z("c", 12),
		fpBot(), z("Q", 42) + "w=", "ssh-rsa AAAA" + z("B", 44),
		"password=hunter7x", "user=bob-q7", "token: abc7defg",
		`"api_key": "k7k7k7"`, "Authorization: Bearer abc7.def7", "Bearer tok7tok7",
		schemeURL("https", "usr:pw7pw7@h.example.test/p"),
		schemeURL("https", "h.example.test/x?token=q7q7q7&a=1"), "?sig=abcd1234",
		"/bot12345678:" + z("A", 20),
		"word", "12345", "ab",
	}
}

func matrixSeparators() []string {
	return []string{"", " ", "\t", ",", ";", "\"", "'", "(", ")", "[", "]", "{", "}", "<", ">", "=", ":", "::",
		".", "-", "_", "/", "@", "&", "?", "#", "%", "+", "|", "\\", "!", "~", "*", "$"}
}

// T-33 (C-04b-1 fix round): the pair matrix of the independent check, every match kind beside
// every other with every separator between them: the first output is a fixed point. The whole
// matrix runs in profile llm (every rule is on there); every third separator in the others, and
// the split check on every seventh input (the full matrix with the comparison against the old
// code is the check's harness, notes 11.4).
func TestFixedPointMatrix(t *testing.T) {
	seps := matrixSeparators()
	profiles, llmStep := allProfiles(), 1
	if testing.Short() || slowTarget {
		seps = seps[:17]
	}
	if slowTarget { // mips (slowTarget): profiles log and llm, every third separator in both
		profiles, llmStep = []redact.Profile{redact.ProfileLog, redact.ProfileLLM}, 3
	}
	for _, p := range profiles {
		s := build(t, p, fpNeedles())
		step := 3
		if p == redact.ProfileLLM {
			step = llmStep
		}
		n, bad := 0, 0
		for k := 0; k < len(seps); k += step {
			m, b := matrixRun(t, s, seps[k])
			n, bad = n+m, bad+b
		}
		if bad > 0 {
			t.Errorf("profile %s: %d of %d inputs are not idempotent", p, bad, n)
		}
	}
}

// matrixRun checks every pair of atoms around one separator; it returns the count and the faults.
func matrixRun(t *testing.T, s *redact.Scrubber, sep string) (int, int) {
	n, bad := 0, 0
	for _, in := range matrixInputs(sep) {
		if n++; !matrixCheck(t, s, in, n%7 == 0) {
			bad++
		}
	}
	return n, bad
}

// matrixInputs: every atom, the separator, every atom.
func matrixInputs(sep string) []string {
	atoms := matrixAtoms()
	out := make([]string, 0, len(atoms)*len(atoms))
	for _, a := range atoms {
		for _, b := range atoms {
			out = append(out, a+sep+b)
		}
	}
	return out
}

func matrixCheck(t *testing.T, s *redact.Scrubber, in string, splits bool) bool {
	once := s.Scrub(nil, []byte(in))
	twice := s.Scrub(nil, once)
	if splits {
		checkSplits(t, s, []byte(in))
	}
	if !bytes.Equal(once, twice) {
		t.Logf("profile %s: not idempotent\n   in   =%q\n   once =%q\n   twice=%q", s.Profile(), in, once, twice)
	}
	return bytes.Equal(once, twice)
}

// T-36, T-33 (C-04b-1 fix round): the text after a block's END line stands on the output line of
// the BEGIN line. It is kept, and the joined line is a fixed point: a value that starts before
// the block runs on after it, as a second pass would read it.
func TestTextAfterBlockIsSettled(t *testing.T) {
	label := "EC " + "PRIVATE KEY"
	block, open := pemBlock(label, "BODYLINE7"), "-----BEGIN "+label+"-----\nBODYLINE7\n"
	s := build(t, redact.ProfileLLM, fpNeedles())
	cases := map[string]string{
		"x " + block + " y\nnext\n":                               "x " + mSecret + " y\nnext\n",
		"token=" + block + "value77 tail\nnext\n":                 "token=" + mSecret + " tail\nnext\n",
		"password=abc " + block + ")user=bob-q7\n":                "password=" + mSecret + " " + mSecret + ")user=[REDACTED_PERSONAL]\n",
		"x " + docMAC(1) + block + docMAC(2) + " y\n":             "x 00:00:5e:[MAC-01]" + mSecret + "00:00:5e:[MAC-02] y\n",
		"a " + block + " b " + block + " c\n":                     "a " + mSecret + " b " + mSecret + " c\n",
		"a " + block + "\n":                                       "a " + mSecret + "\n",
		"a " + block:                                              "a " + mSecret,
		"a " + open + "no end\n":                                  "a " + mSecret,
		"2001:db8::1:" + block + ":" + fpShape() + " z\n":         mIP + ":" + mSecret + ":" + mSecret + " z\n",
		"Authorization: Bearer abc7.def7," + block + "+\"(tail\n": "Authorization: " + mSecret + "\n",
	}
	for in, want := range cases {
		if got := fixedPoint(t, s, in); got != want {
			t.Errorf("%q:\n   got  %q\n   want %q", in, got, want)
		}
	}
}

// T-36: a record that ends inside a block writes the held line at EndRecord; the next record is
// kept and starts with no held text.
func TestHeldLineEndsWithTheRecord(t *testing.T) {
	s := build(t, redact.ProfileLog, fpNeedles())
	var buf bytes.Buffer
	w := redact.NewWriter(&buf, s)
	writeChunks(t, w, []byte("rec1 token=-----BEGIN "+"EC "+"PRIVATE KEY"+"-----\nBODYLINE7\n"), 5)
	if buf.Len() != 0 {
		t.Errorf("written before the block ended: %q", buf.Bytes())
	}
	if err := w.EndRecord(); err != nil {
		t.Fatal(err)
	}
	writeChunks(t, w, []byte("value77 rec2\n"), 5)
	mustClose(t, w)
	if got, want := buf.String(), "rec1 token="+mSecret+"value77 rec2\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
