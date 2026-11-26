package redact_test

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// C-04b-1, second round: the line a block stands on, when it cannot be held whole (longer than
// the segment of 64 KiB), and the line start of a region.

const (
	segSize  = 64 << 10
	ecLabel  = "EC " + "PRIVATE KEY"
	ecBegin  = "-----BEGIN " + ecLabel + "-----"
	ecEnd    = "-----END " + ecLabel + "-----"
	ecBlock  = ecBegin + "\nBODYLINE7\n" + ecEnd
	ecInline = ecBegin + "BODYLINE7" + ecEnd
)

// longChecked scrubs a long input: no clear text of the list is in the first output, a second
// pass changes nothing (when idem is set), and a Writer gives the same for chunks of 4096 and 7
// (on a slow target 7 and 4093 in turn: smallChunks).
func longChecked(t *testing.T, s *redact.Scrubber, name, in string, idem bool, clear ...string) string {
	t.Helper()
	once := s.Scrub(nil, []byte(in))
	for _, c := range clear {
		if bytes.Contains(once, []byte(c)) {
			t.Errorf("%s: %q is clear after the first pass", name, c)
		}
	}
	if twice := s.Scrub(nil, once); idem && !bytes.Equal(once, twice) {
		t.Errorf("%s: not idempotent", name)
	}
	for _, chunk := range []int{4096, smallChunks()} {
		if got := writeAll(t, s, []byte(in), chunk, nil); !bytes.Equal(got, once) {
			t.Errorf("%s: a Writer with chunks of %d differs from Scrub", name, chunk)
		}
	}
	return string(once)
}

// 4.4 point 6, T-33: a block on a line that cannot be held (the BEGIN line stands after a cut,
// or the held text would pass the segment): the block's marker stands for everything from the
// BEGIN line to the end of the output line, so the value after the END line is never clear.
func TestBlockOnLongLineTakesTheLineTail(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	for _, n := range []int{segSize - 60, segSize - 24, segSize - 23, segSize - 22, segSize - 6, segSize, segSize + 4500} {
		in := strings.Repeat("h", n-6) + "token=" + ecBlock + "value77 x\nnext\n"
		got := longChecked(t, s, "block start at "+strconv.Itoa(n), in, true, "value77", "BODYLINE7")
		if !strings.HasSuffix(got, "token="+mSecret+"\nnext\n") {
			t.Errorf("block start at %d: the output ends in %q", n, got[max(0, len(got)-60):])
		}
	}
	words := strings.Repeat("lorem ipsum ", 6000)
	for name, in := range map[string]string{
		"held line passes the segment": "a " + strings.Repeat("token="+ecBlock+"value77 "+strings.Repeat("f", 400)+" ", 200) + "\nnext\n",
		"text after END, 70 KB":        "token=" + ecBlock + "value77 " + words + " password=hunter7x\nnext\n",
		"header value, block, 70 KB":   "sig: abcd1234 " + ecBlock + " value77 " + words + " hunter7x\nnext\n",
		"quoted value, block, 70 KB":   "x token=\"abc " + ecBlock + " value77 " + words + " hunter7x\" y\nnext\n",
		"one-line block, 70 KB token":  "token=" + ecInline + "value77" + strings.Repeat("g", 70000) + " x\nnext\n",
		"one-line block after a cut":   strings.Repeat("h", segSize+4500) + " token=" + ecInline + "value77" + strings.Repeat("g", 70000) + " x\nnext\n",
	} {
		got := longChecked(t, s, name, in, true, "value77", "BODYLINE7", "hunter7x")
		if !strings.HasSuffix(got, "\nnext\n") {
			t.Errorf("%s: the next line is gone: %q", name, got[max(0, len(got)-60):])
		}
	}
}

// A block that begins in the dropped tail of such a line is still a block: its body on the
// following lines is not written, and the lines after its END line are.
func TestBlockInDroppedTail(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	head := strings.Repeat("h", segSize+4500) + " token=" + ecBlock + "value77 "
	for name, in := range map[string]string{
		"open block in the tail":     head + ecBegin + "\nBODYLINE8\n" + ecEnd + " tail8\nnext\n",
		"closed and open block":      head + ecInline + " mid8 " + ecBegin + "\nBODYLINE8\n" + ecEnd + " tail8\nnext\n",
		"another label ends nothing": head + ecBegin + "\nBODYLINE8\n-----END RSA PRIVATE KEY-----\nBODYLINE8\n" + ecEnd + " tail8\nnext\n",
	} {
		got := longChecked(t, s, name, in, true, "value77", "BODYLINE", "tail8", "mid8")
		if !strings.HasSuffix(got, "token="+mSecret+"\nnext\n") {
			t.Errorf("%s: the output ends in %q", name, got[max(0, len(got)-60):])
		}
	}
}

// 4.1 point 2: the held line keeps its line start: a header-like line whose value a block
// stands in is masked to its end, the text after the END line included.
func TestHeldLineKeepsItsLineStart(t *testing.T) {
	s := build(t, redact.ProfileLog, nil)
	in := "sig: abcd1234 " + ecBlock + " tail7\nnext\n"
	if got, want := fixedPoint(t, s, in), "sig: "+mSecret+"\nnext\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	mid := "x\nsig: abcd1234 " + ecBlock + " tail7 " + ecBlock + " tail8\nnext\n"
	if got, want := fixedPoint(t, s, mid), "x\nsig: "+mSecret+"\nnext\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// 4.11: a line that is masked whole (the chain bound of settle) and ends in an open block still
// opens the block: its body is not written.
func TestMaskedLineKeepsItsOpenBlock(t *testing.T) {
	s := build(t, redact.ProfileLog, fpNeedles())
	in := "head " + strings.Repeat(fpBot(), 12) + " " + ecBlock + " tail7\nnext\n"
	got := fixedPoint(t, s, in)
	if strings.Contains(got, "BODYLINE7") || strings.Contains(got, strings.Repeat("a", 6)) {
		t.Errorf("clear text in %q", got)
	}
	if !strings.HasSuffix(got, "\nnext\n") {
		t.Errorf("the next line is gone: %q", got)
	}
}

// 5.3 point 3: a Writer reads a region of a long line with the same line start as Scrub, also
// after it dropped the text before the region's context: a header name that starts exactly one
// window before a cut is not at a line start.
func TestWriterLineStartOnLongLine(t *testing.T) {
	const text = "Authorization: Bearer abc7.def7"
	base := strings.Repeat("lorem ipsum dolor sit amet ", 76000/27+1)[:76000]
	profiles := []redact.Profile{redact.ProfileLog, redact.ProfileLLM}
	if slowTarget {
		profiles = longProfiles()
	}
	for _, p := range profiles {
		s := build(t, p, fpNeedles())
		at := segSize - 2*(redact.ScanWindow+len(fpNeedle))
		for o := at - 24; o <= at+24; o += stride(1, 12) {
			in := []byte(base[:o] + " " + text + " " + base[o:] + "\nnext " + text + " line\n")
			want := s.Scrub(nil, in)
			if got := writeAll(t, s, in, 4096, nil); !bytes.Equal(got, want) {
				t.Errorf("profile %s, offset %d: the Writer differs from Scrub", p, o)
			}
		}
	}
}
