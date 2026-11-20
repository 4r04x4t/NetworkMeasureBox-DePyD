package routerd

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/redact"
	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/reserved"
)

// lineBuf is the stdout of a logger under test. Its readers first wait until the writer
// goroutine has written every line made so far.
type lineBuf struct {
	l *logger
	b bytes.Buffer
}

func (o *lineBuf) Write(p []byte) (int, error) { return o.b.Write(p) }

// settle waits for the writer: an empty entry goes through the queue behind every line. After
// close the logger has waited itself.
func settle(l *logger) {
	if !l.closed {
		l.sink.through(nil, nil)
	}
}

func (o *lineBuf) String() string {
	settle(o.l)
	return o.b.String()
}

func (o *lineBuf) Reset() {
	settle(o.l)
	o.b.Reset()
}

// testLogger is a logger on a fake clock that writes into a buffer.
func testLogger(t *testing.T, c clock.Clock, scrub *redact.Scrubber) (*logger, *lineBuf) {
	t.Helper()
	out := &lineBuf{}
	if scrub == nil {
		scrub = sharedScrubber()
	}
	out.l = newLogger(out, c, scrub, testPid, nil)
	t.Cleanup(func() {
		if !out.l.closed {
			out.l.closed = true
			close(out.l.sink.queue)
		}
	})
	return out.l, out
}

// keyOrder returns the top-level keys of one encoded line in the order they are written.
func keyOrder(t *testing.T, line string) []string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(line))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not an object: %q", line)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

// B-R06: every key of a line is one of F-04c 3.6.1, in the contract's order, also with err
// and cut present.
func TestLineKeysAndOrder(t *testing.T) {
	l, out := testLogger(t, tclock.New(testStart(), nil), nil)
	l.emit(record{level: levelWarn, event: "run_write_failed", msg: "m", values: []kv{{"file", "run"}, {"n", int64(3)}, {"ok", true}},
		err: strings.Repeat("e", 2*MaxLineBytes)})
	want := []string{"time", "level", "comp", "event", "msg", "err", "boot", "mono", "pid", "seq", "clock", "cut"}
	if got := keyOrder(t, out.String()); !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
	out.Reset()
	l.emit(record{level: levelInfo, event: "component_stop", msg: "m", values: []kv{{"a", "b"}}, err: "x"})
	want = []string{"time", "level", "comp", "event", "msg", "values", "err", "boot", "mono", "pid", "seq", "clock"}
	if got := keyOrder(t, out.String()); !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
}

// zoneClock is a clock whose wall reading carries a zone that is not UTC.
type zoneClock struct {
	clock.Clock
	zone *time.Location
}

func (z zoneClock) Wall() time.Time { return z.Clock.Wall().In(z.zone) }

// B-R06 (KF-0035): the time of a line is RFC 3339 UTC with ms and "Z", whatever zone the clock's
// reading carries.
func TestLineTimeIsUTC(t *testing.T) {
	c := zoneClock{Clock: tclock.New(testStart(), nil), zone: time.FixedZone("east", 5*3600+1800)}
	l, out := testLogger(t, c, nil)
	l.emit(record{level: levelInfo, event: "component_stop", msg: "m"})
	line := decodeLines(t, out.String())[0]
	if line["time"] != "2026-11-20T10:00:00.123Z" {
		t.Fatalf("time %v", line["time"])
	}
}

// B-R06: a planted secret never reaches the output: a registered needle and a token shape, in
// msg, in a value, under a telling key, and in err.
func TestPlantedSecretNeverWritten(t *testing.T) {
	needle := reserved.Token(7)
	shape := "ghp_" + strings.Repeat("a1B2", 9)
	scrub, err := redact.BuildScrubber(redact.ProfileLog, redact.Needles{{Key: "run", Value: needle, Kind: redact.KindSecret}})
	if err != nil {
		t.Fatal(err)
	}
	l, out := testLogger(t, tclock.New(testStart(), nil), scrub)
	l.emit(record{level: levelWarn, event: "run_write_failed", msg: "failed with " + needle,
		values: []kv{{"detail", "x " + needle + " y"}, {"token", shape}, {"password", "correct-horse-battery"}, {"note", "auth " + shape}},
		err:    "open: key=" + needle + " and " + shape})
	l.panicLine("boom " + needle + " " + shape)
	text := out.String()
	for _, secret := range []string{needle, shape, "a1B2a1B2", "correct-horse-battery"} {
		if strings.Contains(text, secret) {
			t.Errorf("the planted secret %d bytes long is in the output", len(secret))
		}
	}
	lines := decodeLines(t, text)
	if len(lines) != 2 || lines[0]["event"] != "run_write_failed" || lines[1]["event"] != "panic" {
		t.Fatalf("lines %v", lines)
	}
	if !strings.Contains(text, "REDACTED") {
		t.Fatalf("no mask in the output: %s", text)
	}
}

// B-R06: no line is longer than MaxLineBytes: a long record is cut in values, then err and
// msg, and says how much was cut; control characters never reach the line raw.
func TestLineBound(t *testing.T) {
	l, out := testLogger(t, tclock.New(testStart(), nil), nil)
	long := strings.Repeat("word ", 400)
	l.emit(record{level: levelInfo, event: "signal_ignored", msg: long, values: []kv{{"a", long}, {"b", long}}, err: long})
	l.emit(record{level: levelInfo, event: "sandbox_state", msg: "m\x1b[31m\nsecond line\r", values: []kv{{"state", "a\nb"}}})
	text := out.String()
	lines := decodeLines(t, text)
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2: %q", len(lines), text)
	}
	cut, _ := lines[0]["cut"].(float64)
	if cut < float64(len(long)) || lines[0]["values"] != nil || lines[0]["event"] != "signal_ignored" {
		t.Errorf("cut line: %v", lines[0])
	}
	if strings.ContainsAny(strings.TrimSuffix(text, "\n"), "\x1b\r") || strings.Count(text, "\n") != 2 {
		t.Errorf("control characters in the output: %q", text)
	}
	// The bound is 512 bytes (brief 3.2, U-B4), as a number: a record of about 700 bytes does
	// not fit and is cut; one of about 450 bytes is written whole. With another bound one of
	// the two fails.
	if MaxLineBytes != 512 {
		t.Fatalf("MaxLineBytes is %d, the brief says 512", MaxLineBytes)
	}
	out.Reset()
	l.emit(record{level: levelInfo, event: "run_write_failed", msg: strings.Repeat("a", 500)})
	l.emit(record{level: levelInfo, event: "component_stop", msg: strings.Repeat("b", 250)})
	raw := strings.SplitAfter(out.String(), "\n")
	if len(raw) != 3 || len(raw[0]) > 512 || !strings.Contains(raw[0], `"cut":`) {
		t.Fatalf("a record of about 700 bytes: line of %d bytes, want it cut to 512 at most: %q", len(raw[0]), raw[0])
	}
	if len(raw[1]) < 400 || len(raw[1]) > 512 || strings.Contains(raw[1], `"cut":`) {
		t.Fatalf("a record of about 450 bytes: line of %d bytes, want it whole: %q", len(raw[1]), raw[1])
	}
}

// B-R06: a values key outside [a-z][a-z0-9_]{0,31} is left out, never written.
func TestBadValuesKeyLeftOut(t *testing.T) {
	l, out := testLogger(t, tclock.New(testStart(), nil), nil)
	l.emit(record{level: levelInfo, event: "sandbox_state", msg: "m",
		values: []kv{{"Good", "x"}, {"", "x"}, {"a b", "x"}, {strings.Repeat("k", 33), "x"}, {"ok_1", "kept"}}})
	got := values(t, decodeLines(t, out.String())[0])
	if !reflect.DeepEqual(got, map[string]any{"ok_1": "kept"}) {
		t.Fatalf("values %v", got)
	}
}

// B-R06 (F-04c 3.6.1, KF-0151): the same event and values within 60 s are counted, not
// written; the next written line of them carries values.repeated; other values are their own
// line; the memory of the counting is bounded.
func TestRepeatsCounted(t *testing.T) {
	c := tclock.New(testStart(), nil)
	l, out := testLogger(t, c, nil)
	same := record{level: levelInfo, event: "signal_ignored", msg: "signal ignored", values: []kv{{"signal", "hup"}}}
	for i := 0; i < 5; i++ {
		l.emit(same)
		c.Advance(10 * time.Second)
	}
	l.emit(record{level: levelInfo, event: "signal_ignored", msg: "signal ignored", values: []kv{{"signal", "other"}}})
	if lines := decodeLines(t, out.String()); len(lines) != 2 || lines[0]["seq"] != float64(1) || lines[1]["seq"] != float64(2) {
		t.Fatalf("five equal lines in 50 s and one other: %v", lines)
	}
	c.Advance(10 * time.Second) // 60 s after the written one
	out.Reset()
	l.emit(same)
	l.emit(same)
	lines := decodeLines(t, out.String())
	if len(lines) != 1 || !reflect.DeepEqual(values(t, lines[0]), map[string]any{"signal": "hup", "repeated": float64(4)}) {
		t.Fatalf("the line after the window: %v", lines)
	}
	for i := 0; i < 10*maxRepeatKeys; i++ {
		l.emit(record{level: levelInfo, event: "signal_ignored", msg: "m", values: []kv{{"n", int64(i)}}})
	}
	if len(l.repeats) > maxRepeatKeys {
		t.Fatalf("%d repeat keys kept, want at most %d", len(l.repeats), maxRepeatKeys)
	}
}

// B-R05, B-R06: a line stdout does not take is counted and not written again.
func TestWriteErrorsCounted(t *testing.T) {
	pipe := &brokenPipe{}
	l := newLogger(pipe, tclock.New(testStart(), nil), sharedScrubber(), testPid, nil)
	for i := 0; i < 3; i++ {
		l.emit(record{level: levelInfo, event: "sandbox_state", msg: "m", values: []kv{{"n", int64(i)}}})
	}
	settle(l)
	if l.writeErrors() != 3 || pipe.writes != 3 || l.seq != 3 {
		t.Fatalf("write errors %d, writes %d, seq %d", l.writeErrors(), pipe.writes, l.seq)
	}
}

var eventCode = regexp.MustCompile(`^[a-z][a-z0-9_.]{1,63}$`)

// B-R06: every line of a whole run with every kind of event has an event code and a level of
// the contract, the component nmbd, and seq counting from 1 without a gap.
func TestRunLinesAreWellFormed(t *testing.T) {
	b := newBed(t)
	rec := newRecOps()
	rec.fail["fsync"] = syscall.EIO
	b.ops = rec
	done := b.start()
	b.sig <- syscall.SIGHUP
	b.waitCount(`"event":"signal_ignored"`, 1)
	b.stop(done, syscall.SIGTERM)
	lines := b.lines()
	if len(lines) < 6 {
		t.Fatalf("%d lines: %v", len(lines), events(lines))
	}
	for i, l := range lines {
		ev, _ := l["event"].(string)
		level, _ := l["level"].(string)
		if !eventCode.MatchString(ev) || !strings.Contains(" info warn crit ", " "+level+" ") || l["comp"] != "nmbd" ||
			l["seq"] != float64(i+1) || l["pid"] != float64(testPid) || l["msg"] == "" {
			t.Errorf("line %d: %v", i, l)
		}
	}
}
