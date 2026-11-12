package goldenfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCanonicalNumbers(t *testing.T) {
	cases := map[string]string{
		"1.0": "1", "-0": "0", "-0.0": "0", "912.35": "912.35", "0.30000000000000004": "0.30000000000000004",
		"1e21": "1e+21", "1e-7": "1e-07", "0.000001": "0.000001", "9007199254740992": "9007199254740992",
		"2.5e2": "250", "1798761600000": "1798761600000",
	}
	for in, want := range cases {
		tree, err := ParseTree([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		got, _ := CanonicalLine(tree)
		if string(got) != want {
			t.Errorf("%s: canonical %s, want %s", in, got, want)
		}
		again, err := ParseTree(got)
		if line, _ := CanonicalLine(again); err != nil || string(line) != want {
			t.Errorf("%s: the canonical form %s does not read back to itself: %v", in, got, err)
		}
	}
	// 1e16 and 9.007199254740994e15 are integer values above 2^53 in float form: their plain form
	// would read back as an integer above 2^53, so the form would not be canonical twice.
	for _, bad := range []string{"9007199254740993", "-9007199254740993", "1e400", "1e16", "-1e16", "9.007199254740994e15", "1e20"} {
		if _, err := ParseTree([]byte(bad)); err == nil {
			t.Errorf("%s: accepted, want refused (above 2^53 or not binary64)", bad)
		}
	}
}

func TestParseTreeIsStrict(t *testing.T) {
	for name, in := range map[string]string{
		"duplicate key": `{"a":1,"a":2}`, "trailing data": `{} {}`, "not UTF-8": "\"\xff\"",
		"deep": strings.Repeat("[", 70) + strings.Repeat("]", 70), "empty": ``,
	} {
		if _, err := ParseTree([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseTree(bytes.Repeat([]byte(" "), MaxFileBytes+1)); err != ErrTooLarge {
		t.Errorf("file above 1 MiB: %v, want ErrTooLarge", err)
	}
}

// Only '"', '\' and control characters are escaped (brief 5.5): not '<', '&' or U+2028 as
// encoding/json does.
func TestCanonicalStringEscapes(t *testing.T) {
	got, err := CanonicalLine(map[string]any{"k": "a\"b\\c\n\t\x01<&> é"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"k":"a\"b\\c\n\t\u0001<&>` + " é" + `"}`
	if string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// briefExample is the case of brief 5.1 with its placeholders filled in, in canonical form.
func briefExample(t *testing.T) []byte {
	t.Helper()
	raw, err := readTestFile("testdata/brief-example.json")
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte("planted"))
	sum := hex.EncodeToString(h[:])
	text := strings.NewReplacer(
		"<sha256 of the python field as reviewed>", sum, "<sha256>", sum,
		"<commit read, information only>", "e99eb7d", "<commit>", "0000000",
	).Replace(string(raw))
	tree, err := ParseTree([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	canon, err := Canonical(tree)
	if err != nil {
		t.Fatal(err)
	}
	return canon
}

// T-CASE-2: the brief's own example, re-serialised, equals its canonical file byte for byte, and a
// file that is not canonical is refused.
func TestCanonicalFormBriefExample(t *testing.T) {
	canon := briefExample(t)
	c, err := ParseCase(canon)
	if err != nil {
		t.Fatalf("brief example: %v", err)
	}
	again, err := EncodeCase(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, canon) {
		t.Errorf("re-serialised case differs from the file:\n%s\n---\n%s", again, canon)
	}
	for name, bad := range map[string][]byte{
		"no final newline":  bytes.TrimSuffix(canon, []byte("\n")),
		"four-space indent": bytes.ReplaceAll(canon, []byte("\n  "), []byte("\n    ")),
		"compact":           mustLine(t, canon),
	} {
		if _, err := ParseCase(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func mustLine(t *testing.T, canon []byte) []byte {
	t.Helper()
	tree, _ := ParseTree(canon)
	line, _ := CanonicalLine(tree)
	return append(line, '\n')
}

// A key in another letter case, an unknown key, an empty optional field and a missing required
// field are refused even though encoding/json would accept them.
func TestCaseSchemaIsStrict(t *testing.T) {
	canon := string(briefExample(t))
	edits := map[string][2]string{
		"key in upper case": {`"verdict": "same"`, `"Verdict": "same"`},
		"unknown key":       {`"note": ""`, `"note": "",` + "\n    \"zzz\": 1"},
		"time in an input":  {`"kind": "call"`, `"kind": "call",` + "\n    \"time_ms\": 5"},
		"missing required":  {`"python_sha256": `, `"python_sha257": `},
	}
	for name, e := range edits {
		text := strings.Replace(canon, e[0], e[1], 1)
		if text == canon {
			t.Fatalf("%s: edit did not apply", name)
		}
		if _, err := ParseCase(recanon(t, text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func recanon(t *testing.T, text string) []byte {
	t.Helper()
	tree, err := ParseTree([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := Canonical(tree)
	return out
}
