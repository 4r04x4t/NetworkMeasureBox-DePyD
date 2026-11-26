package routerd

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"time"
	"unicode/utf8"

	"nmb/internal/clock"
	"nmb/internal/redact"
)

// The stdout sink of the log line of F-04c 3.6.1 (brief 3.6): one JSON object per line, the
// contract's keys in its order, UTC, every variable text scrubbed, repeats counted. It stands in
// for C-03b's logger (brief 13, B-4): no RAM ring, no file, no run-time level.
//
// Scrubbing is done per text (msg, err, each value with its key) with the scrubber of profile
// log, before the text is escaped and encoded. The encoded line is not sent through a
// redact.Writer as the brief words it: the scrubber reads free text, and on an encoded line
// the mask of a "key=value" pair that ends a string takes the closing quote with it, which
// leaves a line that is no JSON (seen with a panic text ending in a token). Scrubbing the raw
// text also sees what escaping would hide.

// Levels used here (F-04c 3.3).
const (
	levelInfo = "info"
	levelWarn = "warn"
	levelCrit = "crit"
)

const (
	// MaxLineBytes is the longest line a router build writes until the guest shows that procd
	// and logd pass more (brief 3.2, U-B4).
	MaxLineBytes = 512
	// repeatWindow: the same event and values within it are counted, not written (F-04c 3.6.1).
	repeatWindow = 60 * time.Second
	// maxLinesPerMinute caps all lines together, whatever their values: no span of rateWindow,
	// wherever it begins, holds more lines than this (a sliding bound: the times of the last
	// maxLinesPerMinute lines are kept, and a line is written only when the oldest of them is
	// more than rateWindow ago). The rest is counted and named in one log_dropped line when
	// lines flow again. 30 lines of MaxLineBytes are 15 KiB a minute at the very most; the
	// size of the system log's ring on the router was not read (guest step system:log,
	// sub-package b3).
	maxLinesPerMinute = 30
	rateWindow        = time.Minute
	// maxRepeatKeys bounds the memory of the repeat counting. It is above the line cap, so
	// that every line written within the repeat window is still remembered (the cap lets
	// maxLinesPerMinute lines through in such a span, and the oldest entries go first): a
	// repeat of any of them is folded, never taken for a new line.
	maxRepeatKeys = maxLinesPerMinute + 2
	// Bounds of the texts of a line that had to be cut.
	cutMsgBytes = 96
	cutErrBytes = 96
	// maxPanicBytes bounds the text of a recovered panic value in the line.
	maxPanicBytes = 160
	// panicScanBytes bounds how much of a panic value's text is read at all: a longer text
	// is cut there before it is scrubbed, so that the memory the panic path takes does not
	// grow with the value (panictext.go).
	panicScanBytes = 4 << 10
	timeLayout     = "2006-01-02T15:04:05.000Z"
	maxKeyBytes    = 32
	maxEventBytes  = 64
	withheldMsg    = "line withheld: it did not fit the line bound"
)

// kv is one member of values, in the order given. v is a string, an int64 or a bool.
type kv struct {
	k string
	v any
}

// record is one line before it is encoded.
type record struct {
	level, event, msg string
	values            []kv
	err               string
}

// repeat is the memory of one event-and-values key: when a line of it was last written, and how
// many were counted since.
type repeat struct {
	last  clock.Mono
	count int64
}

// logger makes the lines and hands them to the sink. It is used by the daemon's one loop only
// and never waits for stdout, except for the last line of a run and then for flushBound at most.
type logger struct {
	sink    *sink
	clock   clock.Clock
	scrub   *redact.Scrubber
	pid     int
	seq     int64
	synced  func() (synced, known bool)
	repeats map[string]*repeat
	// The line-rate cap: the times of the last rateCount lines handed to the sink, as a
	// ring; rateNext is the place of the next one.
	rateTimes [maxLinesPerMinute]clock.Mono
	rateNext  int
	rateCount int
	// dropped counts the lines the rate cap or a full queue refused since the last report.
	dropped int64
	closed  bool
}

func newLogger(out io.Writer, c clock.Clock, scrub *redact.Scrubber, pid int, synced func() (bool, bool)) *logger {
	return &logger{sink: newSink(out), clock: c, scrub: scrub, pid: pid, synced: synced, repeats: map[string]*repeat{}}
}

// emit queues one line, counts it when the same event and values were written within the
// repeat window, or drops and counts it when the rate cap is reached or stdout is stalled. It
// never blocks. A repeat is folded before room is asked for: it needs none, so it is never
// counted as dropped and its count is not lost while the cap is reached (second check of
// RT-1043b1, finding 5).
func (l *logger) emit(r record) {
	if l.closed {
		return
	}
	now := l.clock.Mono()
	key := repeatKey(r)
	if l.foldRepeat(key, now) {
		return
	}
	// A line needs one place, and a second one for the report of dropped lines before it.
	// Without both nothing is written and nothing is noted as written: the line is dropped.
	need := 1
	if l.dropped > 0 {
		need = 2
	}
	if l.free(now) < need {
		l.dropped++
		return
	}
	// Only a line that is written is scrubbed: a flood of lines costs a map lookup each.
	r = l.scrubbed(r)
	if repeated := l.noteWritten(key, now); repeated > 0 {
		r.values = append(r.values, kv{"repeated", repeated})
	}
	if l.dropped > 0 {
		lost := l.dropped
		l.dropped = 0
		l.put(record{level: levelWarn, event: "log_dropped", msg: "log lines dropped", values: []kv{{"lines", lost}}}, now)
	}
	l.put(r, now)
}

// free is how many lines may be written now: what the cap of maxLinesPerMinute lines in any
// span of rateWindow leaves (so that lines with ever new values cannot flood logd's ring),
// and what the queue takes. It reads the clock value it is given and nothing else: with a
// clock that stands still the cap is simply reached and stays reached.
func (l *logger) free(now clock.Mono) int {
	n := maxLinesPerMinute - l.rateCount
	// The times of the lines rise from the oldest on, which is rateCount places behind the
	// next one (the places beyond hold no line yet); each line that is more than a window
	// ago frees a place.
	oldest := (l.rateNext - l.rateCount + maxLinesPerMinute) % maxLinesPerMinute
	for i := 0; i < l.rateCount; i++ {
		if now.Sub(l.rateTimes[(oldest+i)%maxLinesPerMinute]) <= rateWindow {
			break
		}
		n++
	}
	return min(n, l.sink.free())
}

// noteLine records the time of a line handed to the sink, over the oldest one when the ring
// is full.
func (l *logger) noteLine(now clock.Mono) {
	l.rateTimes[l.rateNext] = now
	l.rateNext = (l.rateNext + 1) % maxLinesPerMinute
	if l.rateCount < maxLinesPerMinute {
		l.rateCount++
	}
}

// put numbers, encodes and queues a scrubbed record; the caller has asked free.
func (l *logger) put(r record, now clock.Mono) {
	l.seq++
	l.noteLine(now)
	if !l.sink.offer(l.bounded(r)) {
		l.dropped++
	}
}

// close writes the last line of a run past the rate cap and waits until it left or bound has
// passed (on the monotonic clock), whichever is first; it reports whether the line was written.
// Lines dropped and not yet reported are named in it. After close the logger writes nothing.
func (l *logger) close(r record, bound time.Duration) bool {
	if l.closed {
		return false
	}
	l.closed = true
	r = l.scrubbed(r)
	if l.dropped > 0 {
		r.values = append(r.values, kv{"log_dropped", l.dropped})
	}
	l.seq++
	timer := l.clock.NewTimer(bound)
	defer timer.Stop()
	return l.sink.finish(l.bounded(r), timer.C())
}

// writeErrors is the number of lines stdout did not take.
func (l *logger) writeErrors() int64 { return l.sink.writeErrors.Load() }

// panicLine is the one, last line of a recovered panic (F-04c 3.7.2). The value's text is
// bounded, scrubbed and only then cut to the line (panictext.go). No stack: it does not fit
// the router's line bound. It reports whether the line was written.
func (l *logger) panicLine(v any) bool {
	text, total := l.panicText(v)
	r := record{level: levelCrit, event: "panic", msg: "panic recovered; the process exits", err: clip(text, maxPanicBytes)}
	if total > panicScanBytes {
		r.values = []kv{{"text_bytes", int64(total)}}
	}
	return l.close(r, flushBound)
}

// scrubbed returns the record with every text passed through the scrubber, each value together
// with its key so that the pair rules see the key ("password" = ...).
func (l *logger) scrubbed(r record) record {
	out := record{level: r.level, event: r.event, msg: l.scrubText(r.msg), err: l.scrubText(r.err)}
	if !validEvent(r.event) {
		out.event = "invalid_event" // the events of this package are constants; never raw text
	}
	for _, p := range r.values {
		if !validKey(p.k) {
			continue
		}
		if s, ok := p.v.(string); ok {
			p.v = l.scrubPair(p.k, s)
		}
		out.values = append(out.values, p)
	}
	return out
}

func (l *logger) scrubText(s string) string {
	if s == "" {
		return ""
	}
	return string(l.scrub.Scrub(nil, []byte(s)))
}

// scrubPair scrubs "key=value" as one text and gives the value part back.
func (l *logger) scrubPair(key, value string) string { return scrubPair(l.scrub, key, value) }

// scrubPair scrubs "key=value" as one text, so that the pair rules see the key, and gives the
// value part back.
func scrubPair(scrub *redact.Scrubber, key, value string) string {
	prefix := key + "="
	out := scrub.Scrub(nil, []byte(prefix+value))
	if rest, ok := bytes.CutPrefix(out, []byte(prefix)); ok {
		return string(rest)
	}
	return string(scrub.Scrub(nil, []byte(value)))
}

// validEvent: an event code of F-04c 3.6.1, [a-z][a-z0-9_.]{1,63}.
func validEvent(e string) bool {
	if len(e) < 2 || len(e) > maxEventBytes || e[0] < 'a' || e[0] > 'z' {
		return false
	}
	for i := 1; i < len(e); i++ {
		c := e[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// validKey: a values key of F-04c 3.6.1, [a-z][a-z0-9_]{0,31}.
func validKey(k string) bool {
	if k == "" || len(k) > maxKeyBytes || k[0] < 'a' || k[0] > 'z' {
		return false
	}
	for i := 1; i < len(k); i++ {
		c := k[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// repeatKey is the event and the values of a record as they were given: what makes two lines
// the same. It is made before scrubbing, so that a repeat and a dropped line cost no scrub;
// the key stays in memory and is never written. (Two lines that differ only in a value the
// scrubber masks are two lines, each written masked.)
func repeatKey(r record) string {
	return string(appendValues(append([]byte(r.event), 0), r.values))
}

// foldRepeat counts the line when a line of the same key was written within the repeat
// window, and says so; such a line is not written and needs no room.
func (l *logger) foldRepeat(key string, now clock.Mono) bool {
	e, ok := l.repeats[key]
	if !ok || now.Sub(e.last) >= repeatWindow {
		return false
	}
	e.count++
	return true
}

// noteWritten notes that a line of this key is written now and returns how many equal lines
// were counted since the last written one. It is called only for a line that has its room.
func (l *logger) noteWritten(key string, now clock.Mono) (repeated int64) {
	if e, ok := l.repeats[key]; ok {
		repeated, e.last, e.count = e.count, now, 0
		return repeated
	}
	l.forget(now)
	l.repeats[key] = &repeat{last: now}
	return 0
}

// forget keeps the repeat memory bounded: entries past the window with nothing counted go, then
// the oldest.
func (l *logger) forget(now clock.Mono) {
	for k, e := range l.repeats {
		if e.count == 0 && now.Sub(e.last) >= repeatWindow {
			delete(l.repeats, k)
		}
	}
	for len(l.repeats) >= maxRepeatKeys {
		oldest := ""
		for k, e := range l.repeats {
			if oldest == "" || e.last.Before(l.repeats[oldest].last) {
				oldest = k
			}
		}
		delete(l.repeats, oldest)
	}
}

// bounded gives the bytes of the line. A line that would be longer than the bound is cut in
// values, then err and msg, with "cut" (F-04c 3.6.1); a line that is still too long is withheld
// (level and event stay).
func (l *logger) bounded(r record) []byte {
	full := l.encode(r, 0)
	if len(full) <= MaxLineBytes {
		return full
	}
	short := record{level: r.level, event: r.event, msg: clip(r.msg, cutMsgBytes), err: clip(r.err, cutErrBytes)}
	if line := l.encode(short, max(len(full)-len(l.encode(short, 0)), 1)); len(line) <= MaxLineBytes {
		return line
	}
	withheld := record{level: levelWarn, event: "log_line_withheld", msg: withheldMsg}
	return l.encode(withheld, max(len(full)-len(l.encode(withheld, 0)), 1))
}

// clip cuts s to at most n bytes without splitting a UTF-8 sequence.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// encode writes the keys of F-04c 3.6.1 in the contract's order. boot and mono are absent while
// the boot stamp is unknown (never a made-up value); cut is added when bytes were removed.
func (l *logger) encode(r record, cut int) []byte {
	b := make([]byte, 0, MaxLineBytes)
	b = appendMember(b, '{', "time", l.clock.Wall().UTC().Format(timeLayout))
	b = appendMember(b, ',', "level", r.level)
	b = appendMember(b, ',', "comp", Component)
	b = appendMember(b, ',', "event", r.event)
	b = appendMember(b, ',', "msg", r.msg)
	if len(r.values) > 0 {
		b = appendValues(append(b, `,"values":`...), r.values)
	}
	if r.err != "" {
		b = appendMember(b, ',', "err", r.err)
	}
	if stamp, ok := l.clock.Boot(); ok {
		b = appendMember(b, ',', "boot", stamp.Boot)
		b = appendMember(b, ',', "mono", stamp.Ms)
	}
	b = appendMember(b, ',', "pid", int64(l.pid))
	b = appendMember(b, ',', "seq", l.seq)
	if l.unsynced() {
		b = appendMember(b, ',', "clock", "unsynced")
	}
	if cut > 0 {
		b = appendMember(b, ',', "cut", int64(cut))
	}
	return append(b, '}', '\n')
}

// unsynced: the wall clock is not known to be synchronised (also when the state cannot be read).
func (l *logger) unsynced() bool {
	if l.synced == nil {
		return true
	}
	synced, known := l.synced()
	return !known || !synced
}

// appendValues appends the flat values object.
func appendValues(b []byte, values []kv) []byte {
	sep := byte('{')
	for _, p := range values {
		b = appendMember(b, sep, p.k, p.v)
		sep = ','
	}
	if sep == '{' {
		b = append(b, '{')
	}
	return append(b, '}')
}

// appendMember appends sep, the key and the value (a string, an int64 or a bool; anything else
// is written as null).
func appendMember(b []byte, sep byte, key string, v any) []byte {
	b = append(b, sep)
	b = appendString(b, key)
	b = append(b, ':')
	switch x := v.(type) {
	case string:
		return appendString(b, x)
	case int64:
		return strconv.AppendInt(b, x, 10)
	case bool:
		return strconv.AppendBool(b, x)
	}
	return append(b, "null"...)
}

// appendString appends s as a JSON string: encoding/json's escaping (invalid UTF-8 replaced,
// U+0000 to U+001F escaped), and DEL and the C1 control characters (U+007F to U+009F) escaped
// too, which encoding/json passes raw: no control character reaches the system log or a
// terminal that shows it.
func appendString(b []byte, s string) []byte {
	q, err := json.Marshal(s)
	if err != nil {
		return append(b, `""`...)
	}
	for _, r := range string(q) {
		if r >= firstRawControl && r <= lastRawControl {
			b = append(b, `\u00`...)
			b = append(b, hexDigits[r>>4], hexDigits[r&0xf])
			continue
		}
		b = utf8.AppendRune(b, r)
	}
	return b
}

// The control characters encoding/json does not escape.
const (
	firstRawControl = 0x7f
	lastRawControl  = 0x9f
	hexDigits       = "0123456789abcdef"
)
