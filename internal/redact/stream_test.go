package redact_test

import (
	"bytes"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
)

// T-01: a dossier-like text through Writer in chunks of 1, 7, 4096 and random sizes gives the
// output of one Scrub, planted needles absent. 5 MB for the large chunks in profile llm; the 1-
// and 7-byte runs use the first 256 KiB (notes, difference 7: time under QEMU); the other
// profiles are split-checked by FZ-02 and FZ-07.
func TestWriterEqualsScrub(t *testing.T) {
	sec := host.Secrets(t)
	n := redact.Needles{{Key: "s", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "city", Value: "München", Kind: redact.KindPersonal},
		{Key: "ip", Value: "192.0.2.10", Kind: redact.KindPublicIP}}
	text := []byte(bundleText(5<<20, n[0].Value) + longLine(n[0].Value))
	for _, p := range []redact.Profile{redact.ProfileLLM} {
		s := build(t, p, n)
		want := s.Scrub(nil, text)
		redacttest.NoLeak(t, want, n[:1], redacttest.MinPart)
		rnd := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- reproducible chunk sizes
		for _, chunk := range []int{1, 7, 4096, -1} {
			in := text
			if chunk < 4096 && chunk > 0 {
				in = text[:256<<10]
			}
			got := writeAll(t, s, in, chunk, rnd)
			ref := want
			if len(in) < len(text) {
				ref = s.Scrub(nil, in)
			}
			if !bytes.Equal(got, ref) {
				t.Errorf("profile %s, chunks of %d: output differs from Scrub", p, chunk)
			}
		}
	}
}

// longLine is a line longer than the segment size with a needle and a pair around the cuts.
func longLine(secret string) string {
	var b strings.Builder
	for b.Len() < 300<<10 {
		b.WriteString("k" + strconv.Itoa(b.Len()) + "=v,")
		if b.Len()%7 == 0 {
			b.WriteString("password=" + secret + ",")
		}
	}
	return b.String() + "\n"
}

func writeAll(t *testing.T, s *redact.Scrubber, in []byte, chunk int, rnd *rand.Rand) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := redact.NewWriter(&buf, s)
	for len(in) > 0 {
		n := chunk
		if n < 0 {
			n = 1 + rnd.IntN(70000)
		}
		n = min(n, len(in))
		if _, err := w.Write(in[:n]); err != nil {
			t.Fatal(err)
		}
		in = in[n:]
	}
	mustClose(t, w)
	return buf.Bytes()
}

// T-33: Scrub(Scrub(x)) == Scrub(x) in every profile; markers and the MAC forms are not matched
// again.
func TestIdempotent(t *testing.T) {
	sec := host.Secrets(t)
	n := redact.Needles{{Key: "s", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "w", Value: "SECRET", Kind: redact.KindSecret},
		{Key: "c", Value: "MAC", Kind: redact.KindPersonal},
		{Key: "r", Value: "REDACTED", Kind: redact.KindPersonal}}
	text := bundleText(4<<10, n[0].Value) + "alone " + n[0].Value + " mail a@example.com " + docEUI(linkLocal(), 5) +
		" token=" + n[0].Value + " " + docMAC(6) + " 02:00:00:00:00:09\n" +
		"000000000token." + docMAC(7) + "\n"
	for _, p := range allProfiles() {
		s := build(t, p, n)
		once := s.Scrub(nil, []byte(text))
		if twice := s.Scrub(nil, once); !bytes.Equal(once, twice) {
			t.Errorf("profile %s: not idempotent:\n%q\n%q", p, trimmed(string(once)), trimmed(string(twice)))
		}
	}
}

// besideCase is a match that stands right beside another match: its detector looks at the byte
// beside it, and that byte is replaced with the neighbour.
type besideCase struct {
	name string
	text string
	gone string // text the first pass must mask in profile llm ("" where no single value is named)
}

func besideCases(needle, spaced string) []besideCase {
	shape := "AK" + "IA" + strings.Repeat("0", 16)
	return []besideCase{
		{"MAC before a needle", docMAC(1) + needle, docMAC(1)[9:]}, // the gate's finding c7e711cbb4996de0
		{"local MAC before a needle", "02:00:00:00:00:01" + needle, "02:00:00:00:00:01"},
		{"dotted MAC before a needle", docMACDotted(2) + needle, docMACDotted(2)},
		{"EUI-64 address before a needle", docEUI(linkLocal(), 3) + needle, "fe00:5303"},
		{"MAC, ':', token shape", docMAC(4) + ":" + shape, docMAC(4)[9:]}, // the MAC rule looks past the ':'
		{"token shape after a needle", needle + shape, shape},
		{"personal pair after a needle", spaced + "user=bob-q7", "bob-q7"}, // "xwuser" is no personal name, "user" is
		{"pair value around a needle with a space", "password=aa" + spaced + "bb-q7 tail", "bb-q7"},
		{"bot token before a needle", "12345678:" + strings.Repeat("a", 35) + needle, strings.Repeat("a", 35)},
	}
}

// T-33, FZ-01 (C-04b-1): a match right beside another match is masked by the first pass, so a
// second pass changes nothing; any split gives the same output.
func TestIdempotentBesideSpan(t *testing.T) {
	needle, spaced := host.Secrets(t).New(), "zq xw"
	n := redact.Needles{{Key: "s", Value: needle, Kind: redact.KindSecret}, {Key: "p", Value: spaced, Kind: redact.KindSecret}}
	for _, c := range besideCases(needle, spaced) {
		t.Run(c.name, func(t *testing.T) {
			for _, p := range allProfiles() {
				checkBeside(t, build(t, p, n), c, n[:1])
			}
		})
	}
}

func checkBeside(t *testing.T, s *redact.Scrubber, c besideCase, planted redact.Needles) {
	once := s.Scrub(nil, []byte(c.text))
	if twice := s.Scrub(nil, once); !bytes.Equal(once, twice) {
		t.Errorf("profile %s: not idempotent:\n%q\n%q", s.Profile(), once, twice)
	}
	if s.Profile() == redact.ProfileLLM && c.gone != "" && bytes.Contains(once, []byte(c.gone)) {
		t.Errorf("the first pass left the neighbour: %q", once)
	}
	redacttest.NoLeak(t, once, planted, redacttest.MinPart)
	checkSplits(t, s, []byte(c.text))
}

// T-10: no allocation for Writer.Write and Scrub with room in dst, on text without and with
// matches; no regexp import outside the tests.
func TestNoAllocations(t *testing.T) {
	sec := host.Secrets(t)
	n := redact.Needles{{Key: "s", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "ip", Value: "192.0.2.10", Kind: redact.KindPublicIP}}
	s := build(t, redact.ProfileSupport, n)
	plain := []byte("2026-11-18 netd info: ping ok rtt 12 ms\n")
	hits := []byte("token=" + n[0].Value + " at 192.0.2.10 user=bob https://u:p@h.example.test/\n")
	dst := make([]byte, 0, 4096)
	for _, in := range [][]byte{plain, hits} {
		s.Scrub(dst[:0], in)
		if a := testing.AllocsPerRun(100, func() { s.Scrub(dst[:0], in) }); a != 0 && !raceEnabled {
			t.Errorf("Scrub: %.1f allocations per run", a)
		}
		w := redact.NewWriter(discard{}, s)
		for i := 0; i < 10; i++ {
			_, _ = w.Write(in)
		}
		if a := testing.AllocsPerRun(100, func() { _, _ = w.Write(in) }); a != 0 {
			t.Errorf("Writer.Write: %.1f allocations per run", a)
		}
	}
	checkNoRegexp(t)
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func checkNoRegexp(t *testing.T) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f) // #nosec G304 -- a source file of this package
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fset, f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			if imp.Path.Value == `"regexp"` {
				t.Errorf("%s imports regexp", f)
			}
		}
	}
}

var emailOracle = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)

func fuzzNeedles() redact.Needles {
	return redact.Needles{{Key: "s", Value: "test-token-bcdfghjkmnpqrstv", Kind: redact.KindSecret},
		{Key: "c", Value: "zqxw", Kind: redact.KindChat}, {Key: "p", Value: "Grüße", Kind: redact.KindPersonal},
		{Key: "m", Value: "ACTED", Kind: redact.KindSecret}}
}

func fuzzSeeds(f *testing.F) {
	f.Add([]byte(bundleText(600, "test-token-bcdfghjkmnpqrstv")))
	f.Add([]byte("a@example.com x test-token-bcdfghjkmnpqrstv zqxw GRÜSSE grüße\n" + pemBlock("EC PRIVATE KEY", "x")))
	f.Add([]byte("\xff\xfe test-tok\x00en-bcdfghjkmnpqrstv \xe2\x82"))
	f.Add([]byte("000000000token." + strings.Repeat("00:", 5) + "01"))        // gate round 2: a pair over a MAC pseudonym
	f.Add([]byte(strings.Repeat("00:", 5) + "01test-token-bcdfghjkmnpqrstv")) // C-04b-1: a MAC right before a needle
	for _, in := range fixRoundSeeds() {
		f.Add([]byte(in))
	}
}

// fixRoundSeeds are the inputs of the independent check of C-04b-1 that the fuzz needles reach
// (notes 11.4): a marker read as a name, a MAC pseudonym read as a pair, matches beside a ':' or
// a separator, a chain of bot tokens.
func fixRoundSeeds() []string {
	mac, bot := strings.Repeat("00:", 5)+"01", "12345678:"+strings.Repeat("a", 35)
	return []string{
		"?ACTED=0000", "?" + "AK" + "IA" + strings.Repeat("0", 16) + "=0000", schemeURL("&a", "b@c=d"),
		`"ACTED":"0000"`, "token." + strings.ReplaceAll(mac, ":", "-"), "token-" + strings.Repeat("0000.", 2) + "0001",
		mac + ":a@example.com", mac + ":" + "AK" + "IA" + strings.Repeat("0", 16),
		`token=a"token":"b c"d`, "(user=x password=zqxw ACTED)", "Bearer zq ACTED)tail",
		strings.Repeat(bot, 6) + "zqxw", strings.Repeat(bot, 12),
		"ssh-rsa AAAA" + strings.Repeat("B", 24) + "/" + mac,
	}
}

// scrubTwiceQuarantined switches off the idempotence check of FuzzScrub. Known fault: on some
// inputs Scrub(Scrub(x)) differs from Scrub(x) (the second pass masks more), which made the gate
// fail at random. The fix C-04b-1 failed its third independent check and is held; the owner
// decided on 2026-11-21 to quarantine this one check until log masking is redesigned (C-04b).
// The needle and e-mail checks of the target, and the idempotence check of the directed test
// above, stay in force. Set it to false to see the fault.
const scrubTwiceQuarantined = true

// FZ-01: no planted needle of 4 or more bytes in the output; no e-mail address; idempotent
// (quarantined, see scrubTwiceQuarantined).
func FuzzScrub(f *testing.F) {
	fuzzSeeds(f)
	s := build(&testing.T{}, redact.ProfileLLM, fuzzNeedles())
	f.Fuzz(func(t *testing.T, in []byte) {
		out := s.Scrub(nil, in)
		for _, n := range fuzzNeedles()[:2] {
			if bytes.Contains(out, []byte(n.Value)) {
				t.Errorf("needle %s in the output", n.Key)
			}
		}
		if emailOracle.Match(out) {
			t.Errorf("an e-mail address in the output")
		}
		if again := s.Scrub(nil, out); !bytes.Equal(again, out) && !scrubTwiceQuarantined {
			t.Errorf("not idempotent")
		}
	})
}

// FZ-02: any split of the input gives the output of one Scrub.
func FuzzWriterChunks(f *testing.F) {
	fuzzSeeds(f)
	s := build(&testing.T{}, redact.ProfileLLM, fuzzNeedles())
	f.Fuzz(func(t *testing.T, in []byte) {
		checkSplits(t, s, in)
	})
}

func checkSplits(t *testing.T, s *redact.Scrubber, in []byte) {
	want := s.Scrub(nil, in)
	for _, chunk := range []int{1, 2, 3, 5, 64} {
		var buf bytes.Buffer
		w := redact.NewWriter(&buf, s)
		writeChunks(t, w, in, chunk)
		mustClose(t, w)
		if !bytes.Equal(buf.Bytes(), want) {
			t.Fatalf("chunks of %d differ from Scrub", chunk)
		}
	}
}

// FZ-07: arbitrary bytes, invalid UTF-8 included: the output is valid UTF-8, holds no planted
// needle, and any split gives the same output.
func FuzzScrubBytes(f *testing.F) {
	fuzzSeeds(f)
	s := build(&testing.T{}, redact.ProfileSupport, fuzzNeedles())
	f.Fuzz(func(t *testing.T, in []byte) {
		out := s.Scrub(nil, in)
		if !utf8.Valid(out) {
			t.Errorf("output is not valid UTF-8")
		}
		if bytes.Contains(out, []byte(fuzzNeedles()[0].Value)) {
			t.Errorf("needle in the output")
		}
		checkSplits(t, s, in)
	})
}
