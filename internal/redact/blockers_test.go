package redact_test

import (
	"strconv"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// C-04b-1, fourth round: the three blockers of the third independent check and their classes.
// In each the output left clear what the code before the package (f8d9099) masks.

// clearNowhere scrubs in with every profile: none of the clear texts is in the first output,
// which is a fixed point and equal for every split. It returns the output of profile llm.
func clearNowhere(t *testing.T, name, in string, clear ...string) string {
	t.Helper()
	var llm string
	for _, p := range allProfiles() {
		got := fixedPoint(t, build(t, p, fpNeedles()), in)
		for _, c := range clear {
			if strings.Contains(got, c) {
				t.Errorf("%s, profile %s: %q is clear in %q", name, p, c, got)
			}
		}
		if p == redact.ProfileLLM {
			llm = got
		}
	}
	return llm
}

// B1 (4.4 points 2 and 5): a name that is read back through a marker up to "://" is still the
// name of a pair. The pairs rule leaves "scheme://user:password@" to the userinfo rule only
// where that rule masks it: the name stands right after "://" with no marker in it, and a
// scheme character stands before "://".
func TestPairBehindMarkerAfterScheme(t *testing.T) {
	const pw = "hunter7x"
	for name, in := range map[string]string{
		"the check's input":         "x " + schemeURL("", "[MAC-01]password:"+pw+"@h7/path7 y"),
		"with a scheme":             "x " + schemeURL("ftp", "[MAC-01]password:"+pw+"@h7/path7 y"),
		"marker in the name":        "x " + schemeURL("", "pass[MAC-LOCAL-02]word:"+pw+"@h7 y"),
		"marker of 4.2":             schemeURL("", "[REDACTED_EMAIL]token:"+pw+"@h7"),
		"two markers":               schemeURL(" ", "[MAC-01][MAC-OVERFLOW]psk:"+pw+"@h7"),
		"a real MAC before a name":  "x " + schemeURL("", docMAC(1)+"password:"+pw+"@h7/path7 y"),
		"no scheme and no marker":   "x " + schemeURL("", "password:"+pw+"@h7 y"),
		"no scheme at a line start": schemeURL("", "token:"+pw+"@h7"),
	} {
		clearNowhere(t, name, in, pw)
	}
	// With a scheme the userinfo rule masks the userinfo, and the pair still masks its value to
	// the end of the token, host and path included, as f8d9099 does.
	marked := "x " + schemeURL("ftp", "[MAC-01]password:"+pw+"@h7/path7 y")
	if got, want := clearNowhere(t, "pair and userinfo", marked, pw, "path7"), "x ftp://"+mSecret+" y"; got != want {
		t.Errorf("pair and userinfo: got %q, want %q", got, want)
	}
	// The userinfo rule alone still masks a URL's userinfo and keeps the host.
	got := clearNowhere(t, "userinfo", schemeURL("ftp", "password:"+pw+"@h7.example.test/p"), pw)
	if want := "ftp://" + mSecret + "@h7.example.test/p"; got != want {
		t.Errorf("userinfo: got %q, want %q", got, want)
	}
}

// B2 (4.4 point 6): spans that join a closed block with the open block after it are one open
// block: the body on the next lines is never written.
func TestOpenBlockSurvivesMerge(t *testing.T) {
	const rsaLabel = "RSA " + "PRIVATE KEY"
	rsaInline := "-----BEGIN " + rsaLabel + "-----abc-----END " + rsaLabel + "-----"
	body := "\nBODYLINE7\nmore88\n"
	for name, in := range map[string]string{
		"pair value over both":       "token=" + rsaInline + ecBegin + body,
		"same label":                 "token=" + ecInline + ecBegin + body,
		"quoted value over both":     `x "password": "` + ecInline + " " + ecBegin + body,
		"header line":                "sig: " + ecInline + " mid " + ecBegin + body,
		"Bearer":                     "Bearer " + ecInline + ecBegin + body,
		"three blocks":               "token=" + ecInline + rsaInline + ecBegin + body,
		"needle joins them":          "x " + ecInline + fpNeedle + ecBegin + body,
		"the block ends and goes on": "token=" + rsaInline + ecBegin + body + ecEnd + " tail\nnext\n",
	} {
		got := clearNowhere(t, name, in, "BODYLINE7", "more88", "abc")
		if name == "the block ends and goes on" && !strings.HasSuffix(got, "\nnext\n") {
			t.Errorf("%s: the line after the block is gone: %q", name, got)
		}
	}
}

// B3 (4.4 points 5 and 6): the text after an END line is masked as the END line's own context
// masks it (f8d9099 read it so) and as the output line it stands on masks it: both.
func TestEndLineContextMasksTheTail(t *testing.T) {
	head := "x " + ecBegin + "\nBODYLINE7\n"
	for name, in := range map[string]string{
		"header name on the END line":                  head + "password: " + ecEnd + " value77 more88\nnext\n",
		"short header name":                            head + "sig: " + ecEnd + " value77 more88\nnext\n",
		"quoted value on the END line":                 head + `"token": "` + ecEnd + " value77 more88\nnext\n",
		"cookie pair on the END line":                  head + "x cookie=a " + ecEnd + " value77 more88\nnext\n",
		"closed block over the END line":               head + "-----BEGIN RSA " + "PRIVATE KEY----- " + ecEnd + " value77 more88 -----END RSA " + "PRIVATE KEY----- tail\nnext\n",
		"closed block over the END line, then a block": head + "-----BEGIN RSA " + "PRIVATE KEY----- " + ecEnd + " value77 more88 -----END RSA " + "PRIVATE KEY----- tail " + ecBlock + " end\nnext\n",
		// The line is held again for the next block: what the END line's context masked stays masked.
		"quoted value on the END line, then a block": head + `"token": "` + ecEnd + ` value77 more88" tail ` + ecBlock + " end\nnext\n",
	} {
		got := clearNowhere(t, name, in, "BODYLINE7", "value77", "more88")
		if !strings.HasSuffix(got, "\nnext\n") {
			t.Errorf("%s: the next line is gone: %q", name, got)
		}
	}
	// A BEGIN line before the END line on its line opens the next block, as on f8d9099: the
	// lines up to that block's END line are not written.
	open := head + "-----BEGIN RSA " + "PRIVATE KEY----- " + ecEnd + "value77 more88\nline99\nend -----END RSA " + "PRIVATE KEY----- tail\nnext\n"
	if got, want := clearNowhere(t, "open block over the END line", open, "value77", "more88", "line99"), "x "+mSecret+" tail\nnext\n"; got != want {
		t.Errorf("open block over the END line: got %q, want %q", got, want)
	}
	// A header value on the END line that runs into the next BEGIN line: that block is open from
	// the value's start, and the text after its END line has only that END line before it.
	again := head + "password: " + ecEnd + " value77 " + ecBegin + "\nBODYLINE7\n" + ecEnd + " more88\nnext\n"
	if got, want := clearNowhere(t, "header value into a block", again, "value77", "BODYLINE7"), "x "+mSecret+" more88\nnext\n"; got != want {
		t.Errorf("header value into a block: got %q, want %q", got, want)
	}
	// The text after the END line is kept where neither reading masks it.
	if got, want := clearNowhere(t, "plain tail", head+"note "+ecEnd+" value77\nnext\n"), "x "+mSecret+" value77\nnext\n"; got != want {
		t.Errorf("plain tail: got %q, want %q", got, want)
	}
}

// 4.11: block after block on one output line. The line is held and read again for at most
// maxHolds blocks; after that the last marker stands for the rest of the line, so the cost per
// byte is bounded and the output is a fixed point.
func TestBlockAfterBlockIsBounded(t *testing.T) {
	const blocks = 300
	in := "x " + strings.Repeat(ecBegin+"\nBODYLINE7\n"+ecEnd, blocks) + " value77\nnext\n"
	got := clearNowhere(t, "chain", in, "BODYLINE7", "value77")
	if n := strings.Count(got, mSecret); n < 2 || n > 8 {
		t.Errorf("chain: %d markers for %d blocks on one line", n, blocks)
	}
	if !strings.HasPrefix(got, "x "+mSecret) || !strings.HasSuffix(got, mSecret+"\nnext\n") {
		t.Errorf("chain: got %q", got)
	}
	// A few blocks on one line keep the text between and after them.
	few := "a " + ecBlock + " b " + ecBlock + " c " + ecBlock + " d\nnext\n"
	if got, want := clearNowhere(t, "three blocks", few, "BODYLINE7"), "a "+mSecret+" b "+mSecret+" c "+mSecret+" d\nnext\n"; got != want {
		t.Errorf("three blocks: got %q, want %q", got, want)
	}
}

// 4.11, T-33: on a line longer than a segment a value that reaches a cut takes with it what its
// rule would mask with the whole line in view, so a later pass over the shorter output finds no
// more: the rest of the line for a value that runs to the line's end (a header-like line, a
// cookie pair, a quoted value without its closing quote).
func TestValueToTheLineEndOnLongLine(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	words := strings.Repeat("lorem ipsum ", 6000)
	for name, in := range map[string]string{
		"header line":            "sig: abcd1234 " + words + " hunter7x tail\nnext\n",
		"cookie pair":            "x cookie=abc " + words + " hunter7x tail\nnext\n",
		"quoted, never closed":   `x "token": "abc ` + words + " hunter7x tail\nnext\n",
		"header after 70 KB":     strings.Repeat("h", 70000) + "\nsig: abcd1234 " + words + " hunter7x tail\nnext\n",
		"cookie pair past a cut": words + " cookie=abc " + words + " hunter7x tail\nnext\n",
	} {
		got := longChecked(t, s, name, in, true, "hunter7x", "tail")
		if !strings.HasSuffix(got, mSecret+"\nnext\n") {
			t.Errorf("%s: the output ends in %q", name, got[max(0, len(got)-60):])
		}
	}
	// A value that reaches a cut ends at white space, as its rule ends it, not at a separator
	// before that: the rest of the line is kept.
	for name, in := range map[string]string{
		"token":                  "token=" + strings.Repeat("g", 70000) + " tail7 x\nnext\n",
		"pair value with ')'":    "token=" + strings.Repeat("ab)cd(", 12000) + "hunter7x tail7 x\nnext\n",
		"query value with ';'":   "x ?key=" + strings.Repeat("ab,cd;", 12000) + "hunter7x tail7 x\nnext\n",
		"Bearer value with '\"'": "Bearer " + strings.Repeat(`ab"cd'`, 12000) + "hunter7x tail7 x\nnext\n",
	} {
		got := longChecked(t, s, name, in, true, "hunter7x", "ab")
		if !strings.HasSuffix(got, mSecret+" tail7 x\nnext\n") {
			t.Errorf("%s: the output ends in %q", name, got[max(0, len(got)-60):])
		}
	}
}

// 4.4 point 5, T-33: a backslash at the end of a line inside a quoted value escapes no line
// feed. The value ends with its line, and the next line stays a line of its own (it stood on
// the value's output line before, where a later pass masked it).
func TestQuotedValueKeepsItsLineFeed(t *testing.T) {
	for in, want := range map[string]string{
		"x \"token\": \"abc\\\nnext value77\n": "x \"token\": \"" + mSecret + "\nnext value77\n",
		"x \"token\": \"\\\nnext value77\n":    "x \"token\": \"" + mSecret + "\nnext value77\n",
		"password='\\\nnext value77\n":         "password='" + mSecret + "\nnext value77\n",
		"x \"token\": \"a\\\"b\\\\\" tail7\n":  "x \"token\": \"" + mSecret + "\" tail7\n",
	} {
		if got := clearNowhere(t, in, in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// 4.4 point 6: a BEGIN line that stands before an END line on its line opens the next block
// also where the rest of that line is not read: on a line that cannot be held (after a cut) and
// on a held line that the text after the END line makes longer than a segment.
func TestBlockBeforeEndLineOnDroppedLine(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	const rsaBegin = "-----BEGIN RSA " + "PRIVATE KEY-----"
	rest := "\nBODYLINE7\n" + rsaBegin + " " + ecEnd + " value77\nBODYLINE8\nmore88\n"
	for name, in := range map[string]string{
		"BEGIN line after a cut": strings.Repeat("h", segSize+4500) + " token=" + ecBegin + rest,
		// The first block stands in the dropped rest of a line; the second begins inside it, more
		// than a window after the first one's BEGIN line (nearer, it is that block's body) and
		// more than a window before the line's end.
		"in the dropped text":      strings.Repeat("h", segSize+4500) + " token=" + ecBlock + "value77 " + ecBegin + strings.Repeat("k", 6000) + " " + rsaBegin + " " + ecEnd + " mid " + strings.Repeat("k", 6000) + "\nBODYLINE8\nmore88\n",
		"held line grows too long": "a " + strings.Repeat("h", segSize-5000) + " " + ecBegin + "\nBODYLINE7\n" + rsaBegin + " " + ecEnd + ">" + strings.Repeat("k", 9000) + " value77\nBODYLINE8\nmore88\n",
	} {
		got := longChecked(t, s, name, in, true, "BODYLINE", "value77", "more88")
		if !strings.HasSuffix(got, mSecret) {
			t.Errorf("%s: the output ends in %q", name, got[max(0, len(got)-60):])
		}
	}
}

// 4.11, T-33: a match that begins in the dropped rest of a value (after a cut) and reaches into
// the next region writes no marker of its own beside the value's: the two side by side were one
// value for a later pass.
func TestNoSecondMarkerAfterDroppedValue(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	for name, c := range map[string][2]string{
		"query value into a block": {"x ?key=" + strings.Repeat("g", 99000) + ecBlock + "{ tail7\nnext\n", "x ?key=" + mSecret + "\nnext\n"},
		"pair value into a block":  {"password=" + ecInline + strings.Repeat("g", 66000) + ecBegin + "\nBODYLINE7\n", "password=" + mSecret},
	} {
		if got := longChecked(t, s, name, c[0], true, "BODYLINE7", "tail7"); got != c[1] {
			t.Errorf("%s: got %q", name, got[max(0, len(got)-80):])
		}
	}
}

// 4.4 point 6, 4.11: a BEGIN line that a cut divides, in a value that takes the rest of its
// line, still opens its block: the line is read on while nothing is written, and the body lines
// are not written. (Limit, as on f8d9099: when the cut stands after "-----BEGIN " and the line
// goes on for more than a window, the next region no longer sees the BEGIN line.)
func TestBeginLineAcrossACutInDroppedValue(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	befores := []int{1, 5, 10, 11, 12, 20, 26, 28, len(ecBegin) - 1}
	if slowTarget {
		befores = []int{1, 11, 28, len(ecBegin) - 1}
	}
	for _, before := range befores {
		head, rest := "sig: ", 6000
		if before > 10 {
			rest = 2000
		}
		in := head + strings.Repeat("g", segSize-len(head)-before) + ecBegin + strings.Repeat("k", rest) + "\nBODYLINE7\nmore88\n" + ecEnd + "\nnext\n"
		got := longChecked(t, s, "cut after "+strconv.Itoa(before)+" bytes of the BEGIN line", in, true, "BODYLINE7", "more88")
		if want := head + mSecret + "\nnext\n"; got != want {
			t.Errorf("cut after %d bytes of the BEGIN line: got %q", before, got[max(0, len(got)-80):])
		}
	}
}

// 4.4 point 5, 4.11: after a value that reached a cut the line is read on from the end of the
// value's token, as always, while nothing is written up to the value's end. A name or an open
// quote in that unwritten text still masks what follows it, however far before the value's end
// it stands.
func TestValueAfterDroppedValueKeepsItsContext(t *testing.T) {
	s := build(t, redact.ProfileLog, fpNeedles())
	long, far := strings.Repeat("g", 70000), strings.Repeat("k", 5000)
	for name, c := range map[string][2]string{
		"cookie pair in the unwritten text":  {"x ?key=" + long + ",cookie=" + far + " hunter7x tail7\nnext\n", "x ?key=" + mSecret + "\nnext\n"},
		"open quote in the unwritten text":   {"token=" + long + `,"password":"` + far + ` hunter7x" tail7` + "\nnext\n", "token=" + mSecret + " tail7\nnext\n"},
		"needle over the value's end":        {"password=sk-" + long + fpSpaced + " tail7\nnext\n", "password=" + mSecret + " tail7\nnext\n"},
		"needle over a token's end":          {"x sk-7" + long + fpSpaced + " tail7\nnext\n", "x " + mSecret + " tail7\nnext\n"},
		"pair in the unwritten text, closed": {"x ?key=" + long + ",user=" + far + " tail7\nnext\n", "x ?key=" + mSecret + " tail7\nnext\n"},
	} {
		if got := longChecked(t, s, name, c[0], true, "hunter7x"); got != c[1] {
			t.Errorf("%s: got %q", name, got[max(0, len(got)-80):])
		}
	}
}

// 4.4 points 2 and 7 (found by FuzzScrub in this round, the class of B1): the e-mail rule leaves
// "user@host" to the userinfo rule only where that rule masks it, in the authority after
// "scheme://". After "://" without a scheme, and in the path or the query of a URL, an e-mail
// address is an e-mail address.
func TestEmailBesideUserinfo(t *testing.T) {
	const addr = "bob.q7@h7.example.test"
	for in, want := range map[string]string{
		schemeURL("", addr):                            "://" + mEmail,
		"x " + schemeURL("", addr) + " y":              "x ://" + mEmail + " y",
		schemeURL("ftp", "h7.example.test/"+addr):      "ftp://h7.example.test/" + mEmail,
		schemeURL("ftp", "h7.example.test/p?to="+addr): "ftp://h7.example.test/p?to=" + mEmail,
		schemeURL("ftp", "u:pw@h7.example.test/"+addr): "ftp://" + mSecret + "@h7.example.test/" + mEmail,
		// The userinfo of a URL is userinfo: masked as a secret, the host stays.
		schemeURL("ftp", addr+"/p"): "ftp://" + mSecret + "@h7.example.test/p",
	} {
		if got := clearNowhere(t, in, in, "bob.q7"); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
