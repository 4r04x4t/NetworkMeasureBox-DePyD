package routerd

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"

	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/reserved"
)

// The tests of the second check of RT-1043b1, finding 3 (B-R07): the text of a panic value is
// bounded before it is scrubbed, the memory of the panic path does not grow with the value,
// and no cut leaves half a secret in the line.

const (
	// scanBound is panicScanBytes as a number: what is read of a panic text at most.
	scanBound = 4096
	// panicAllocBound is the stated bound of what the panic path allocates itself, whatever
	// the value (measured: about 80 KiB on amd64 and on mips; the scrubber's working memory
	// for scanBound bytes is most of it).
	panicAllocBound = 256 << 10
)

// textErr is an error whose text exists already: Error allocates nothing.
type textErr struct{ text string }

func (e textErr) Error() string { return e.text }

// textStringer is the same as a Stringer.
type textStringer struct{ text string }

func (s textStringer) String() string { return s.text }

// secretLine is one line of secrets of several kinds, about 80 bytes.
func secretLine() string {
	return "password=hunter2hunter2 token=" + tokenShape() + " " + reserved.IPv4(reserved.BlockBoxWAN, 7).String() + " " + reserved.MAC(1, 2, 3) + " "
}

// allocated is how many bytes fn allocated, as the runtime counts them.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Finding 3: a panic value of 1 MiB and of 4 MiB, as a string, an error and a Stringer, of
// plain text and of secrets: the panic path allocates less than panicAllocBound (before the
// fix: 16.9 MB for 1 MiB, 66 MB for 4 MiB), the line is one valid line within the line bound,
// names the length of the text, and holds no secret.
func TestPanicPathMemoryIsBounded(t *testing.T) {
	for _, size := range []int{1 << 20, 4 << 20} {
		plain := strings.Repeat("A", size)
		secrets := strings.Repeat(secretLine(), size/len(secretLine()))
		lines := strings.Repeat(secretLine()+"\n", size/(len(secretLine())+1))
		values := map[string]any{
			"string of plain text":     plain,
			"string of secrets":        secrets,
			"string of secret lines":   lines,
			"error of secrets":         textErr{secrets},
			"stringer of secret lines": textStringer{lines},
		}
		for name, v := range values {
			hugePanicValue(t, strconv.Itoa(size>>20)+" MiB "+name, v, len(rawPanicText(v)))
		}
	}
}

// hugePanicValue writes the panic line of one value of textBytes bytes of text and checks the
// memory the path took, the line and that no secret is in it.
func hugePanicValue(t *testing.T, name string, v any, textBytes int) {
	t.Helper()
	l, out := testLogger(t, tclock.New(testStart(), nil), nil)
	// One scrub before the measurement: the scrubber keeps its working memory.
	l.scrubText("warm up")
	var written bool
	got := allocated(func() { written = l.panicLine(v) })
	text := out.String()
	t.Logf("%-34s %6d bytes allocated, line of %d bytes", name, got, len(text))
	if got > panicAllocBound {
		t.Errorf("%s: the panic path allocated %d bytes, the bound is %d", name, got, panicAllocBound)
	}
	line := lineOf(t, decodeLines(t, text), "panic")
	if !written || values3(t, line)["text_bytes"] != float64(textBytes) {
		t.Errorf("%s: written %v, line %v, want text_bytes %d", name, written, line, textBytes)
	}
	// (The log profile masks no address of the documentation ranges and no MAC.)
	for _, secret := range []string{"hunter2", "ghp_", "a1B2"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s: %q is in the line: %s", name, secret, text)
		}
	}
}

// values3 is values for a line that may have none.
func values3(t *testing.T, line map[string]any) map[string]any {
	t.Helper()
	v, _ := line["values"].(map[string]any)
	return v
}

// Finding 3: a secret placed across the cut, at every position near the bound, in a text of
// one line and in the last line of a text of several. Whatever the cut leaves of it, none of
// it is in the line. Planted: the cut text scrubbed and kept whole, without throwing away the
// line the cut ended in.
func TestNoHalfSecretAtAnyCut(t *testing.T) {
	secrets := map[string]string{
		"token":    tokenShape(),
		"pair":     "password=hunter2hunter2hunter2",
		"userinfo": "https://" + reserved.Host("user") + ":hunter2hunter2@" + reserved.Host("box") + "/x", // #nosec G101 -- a made-up value the scrubber must mask
		"email":    "someone.private@" + reserved.Host("mail"),
	}
	for name, secret := range secrets {
		for start := scanBound - len(secret) - 2; start <= scanBound+1; start++ {
			secretAtCut(t, name, secret, start, false)
			secretAtCut(t, name, secret, start, true)
		}
	}
}

// secretAtCut writes the panic line of a text with the secret at byte start, in a text of one
// line or in the last line of a text of two, and fails when a part of any secret is in it.
func secretAtCut(t *testing.T, name, secret string, start int, twoLines bool) {
	t.Helper()
	filler, wantErr := strings.Repeat("x", start-1)+" ", panicTextWithheld
	if twoLines {
		filler, wantErr = "first line of the panic\n"+strings.Repeat("y", start-25)+" ", "first line of the panic"
	}
	text := filler + secret + " and more text after the secret " + strings.Repeat("z", 200)
	l, out := testLogger(t, tclock.New(testStart(), nil), nil)
	l.panicLine(text)
	got := out.String()
	line := lineOf(t, decodeLines(t, got), "panic")
	// What must never be in the output: a part of each secret long enough to be one.
	for _, part := range []string{"ghp_", "a1B2", "hunter2", "someone.priv"} {
		if strings.Contains(got, part) {
			t.Fatalf("%s at byte %d (two lines: %v): %q is in the line: %s", name, start, twoLines, part, got)
		}
	}
	if line["err"] != wantErr || values(t, line)["text_bytes"] != float64(len(text)) {
		t.Fatalf("%s at byte %d (two lines: %v): err %q, values %v", name, start, twoLines, line["err"], line["values"])
	}
}

// The property the cut rests on (panictext.go): the scrubber finds a secret within one line.
// A token broken by a line feed is two halves to it, so nothing before a line feed depends on
// what follows it. If internal/redact ever matches across lines, this fails and the cut of
// the panic text must be thought over.
func TestScrubberWorksLineByLine(t *testing.T) {
	l, _ := testLogger(t, tclock.New(testStart(), nil), nil)
	for _, secret := range []string{tokenShape(), "password=hunter2hunter2", "someone.private@" + reserved.Host("mail")} {
		for cut := 1; cut < len(secret); cut++ {
			head, tail := "see "+secret[:cut], secret[cut:]+" end"
			whole := l.scrubText(head + "\n" + tail)
			if parts := l.scrubText(head+"\n") + l.scrubText(tail); whole != parts {
				t.Fatalf("%q cut at %d: scrubbed as one text %q, line by line %q", secret, cut, whole, parts)
			}
		}
	}
}

// A text within the bound is scrubbed whole and cut to the line as before; a longer one keeps
// its complete lines; the texts of other kinds of value.
func TestPanicTextOfValues(t *testing.T) {
	long := strings.Repeat("w", scanBound+1)
	cases := []struct {
		name  string
		value any
		want  string
		total int
	}{
		{"short string", "index out of range", "index out of range", 18},
		{"string at the bound", strings.Repeat("k", scanBound), strings.Repeat("k", 160), scanBound},
		{"one line over the bound", long, panicTextWithheld, scanBound + 1},
		{"lines over the bound", "one\ntwo\n" + long, "one\ntwo", scanBound + 9},
		{"line feed first", "\n" + long, panicTextWithheld, scanBound + 2},
		{"error", errors.New("broken"), "broken", 6},
		{"wrapped error", fmt.Errorf("x: %w", errors.New("y")), "x: y", 4},
		{"runtime error", runtimeError(), "runtime error: integer divide by zero", 37},
		{"stringer", textStringer{"as text"}, "as text", 7},
		{"nil", nil, "nil", 3},
		{"int", 42, "42", 2},
		{"bool", true, "true", 4},
		{"struct", struct{ secret string }{tokenShape()}, "panic value of type struct { secret string }", 44},
		{"slice", []string{tokenShape()}, "panic value of type []string", 28},
		{"stringer that panics", badText{}, panicTextBroken, len(panicTextBroken)},
		{"error that panics", badErr{}, panicTextBroken, len(panicTextBroken)},
	}
	for _, c := range cases {
		l, out := testLogger(t, tclock.New(testStart(), nil), nil)
		text, total := l.panicText(c.value)
		if want := c.want; text != want && !(c.name == "string at the bound" && text == strings.Repeat("k", scanBound)) || total != c.total {
			t.Errorf("%s: text %.80q (%d bytes), total %d; want %.80q, %d", c.name, text, len(text), total, want, c.total)
		}
		l.panicLine(c.value)
		line := lineOf(t, decodeLines(t, out.String()), "panic")
		if line["err"] != c.want {
			t.Errorf("%s: err of the line %.80q, want %.80q", c.name, line["err"], c.want)
		}
		if _, has := values3(t, line)["text_bytes"]; has != (c.total > scanBound) {
			t.Errorf("%s: text_bytes in the line: %v", c.name, has)
		}
		if strings.Contains(out.String(), "ghp_") {
			t.Errorf("%s: a secret is in the line: %s", c.name, out.String())
		}
	}
}

// runtimeError is a real error of the Go runtime, recovered.
func runtimeError() (v any) {
	defer func() { v = recover() }()
	zero := 0
	return 1 / zero
}

type badText struct{}

func (badText) String() string { panic("inner token=" + tokenShape()) }

type badErr struct{}

func (badErr) Error() string { panic("inner token=" + tokenShape()) }

// The whole daemon with a 4 MiB panic value: one panic line, exit code 70, and the run's
// memory within the bound (the measurement of the finding, through Run's own path).
func TestDaemonPanicWithAHugeValue(t *testing.T) {
	value := strings.Repeat(secretLine(), (4<<20)/len(secretLine()))
	b := newBed(t)
	b.runOnce() // the folder, the scrubber and the runtime are warm
	b.out.reset()
	b.clock = panicClock{Clock: b.clk, value: value}
	var code int
	got := allocated(func() { code = b.wait(b.launch(b.deps())) })
	line := lineOf(t, b.lines(), "panic")
	t.Logf("a start and a panic with a 4 MiB value: %d bytes allocated", got)
	// The start itself (markers, lines) allocates too; half a megabyte is far below one copy
	// of the value.
	if code != ExitPanic || line["err"] != panicTextWithheld || got > 2*panicAllocBound {
		t.Fatalf("exit %d, %d bytes allocated, line %v", code, got, line)
	}
	if out := b.out.String() + b.errOut.String(); strings.Contains(out, "hunter2") || strings.Contains(out, "ghp_") {
		t.Fatalf("a secret is in the output")
	}
}
