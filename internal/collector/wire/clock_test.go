package wire

import (
	"math"
	"strconv"
	"testing"
	"unsafe"
)

// V-01: a decoder called without the server's clock refuses, and the "more than 24 hours
// ahead" rule holds at every clock value, the largest included.

const clockBody = `{"box_uid": "` + testUID + `", "speedtests": [{"id": 1, "ts": 1700000000000}],
 "ping_hours": [{"hour": 1699999200000, "target": "t"}], "events": [{"id": 1, "ts": 1700000000000}],
 "diagnostics": {"ts": 1700000000000, "markdown": "m"}}`

func TestNoClockIsRefused(t *testing.T) {
	for _, now := range []int64{0, -1, math.MinInt64} {
		opt := Options{Limits: IngestLimits(), NowMs: now}
		if in, r := ParseIngest([]byte(clockBody), opt); r != RefInternal || in != nil {
			t.Errorf("ingest with NowMs %d: %s", now, r.Code())
		}
		in := new(Ingest)
		if r := in.Parse([]byte(clockBody), opt); r != RefInternal || in.BoxUID != "" || in.b.sc.b != nil {
			t.Errorf("Ingest.Parse with NowMs %d: %s, box id %q", now, r.Code(), in.BoxUID)
		}
		popt := Options{Limits: PollLimits(), NowMs: now}
		if p, r := ParsePoll([]byte(`{"box_uid": "`+testUID+`"}`), popt); r != RefInternal || p != nil {
			t.Errorf("poll with NowMs %d: %s", now, r.Code())
		}
		for _, empty := range [][]byte{nil, {}} {
			if _, r := ParseIngest(empty, opt); r != RefInternal {
				t.Errorf("an empty body with NowMs %d: %s; the missing clock must be named first", now, r.Code())
			}
		}
	}
	if RefInternal.Status() != 500 {
		t.Errorf("the refusal for a missing clock has status %d", RefInternal.Status())
	}
}

// stored reports which of the four times of clockBody the decoder trusts at a clock.
func stored(t *testing.T, now int64) (speedTS, pingHour, eventTS, report bool) {
	t.Helper()
	in, r := ParseIngest([]byte(clockBody), Options{Limits: IngestLimits(), NowMs: now})
	if r != RefNone {
		t.Fatalf("NowMs %d: %s", now, r.Code())
	}
	si, sr := in.Speedtests(), SpeedRow{}
	si.Next(&sr)
	ei, er := in.Events(), Event{}
	ei.Next(&er)
	pi, pr := in.PingHours(), PingHour{}
	return sr.Vals[SpTS].Kind == Int, pi.Next(&pr), er.Vals[EvTS].Kind == Int, in.Diagnostics == DiagOK
}

func TestFutureRuleAtEveryClock(t *testing.T) {
	const ts, hour = 1700000000000, 1699999200000
	for _, c := range []struct {
		now  int64
		want bool // the times of clockBody are trusted
	}{
		{math.MaxInt64, true}, {math.MaxInt64 - FutureMs, true}, {math.MaxInt64 - FutureMs + 1, true},
		{ts, true}, {ts - FutureMs, true}, {ts - FutureMs - 1, false}, {1, false},
	} {
		speedTS, _, eventTS, report := stored(t, c.now)
		if speedTS != c.want || eventTS != c.want || report != c.want {
			t.Errorf("NowMs %d: speed ts %v, event ts %v, report %v; want %v", c.now, speedTS, eventTS, report, c.want)
		}
	}
	for _, c := range []struct {
		now  int64
		want bool
	}{{math.MaxInt64, true}, {hour - FutureMs, true}, {hour - FutureMs - 1, false}, {1, false}} {
		if _, ping, _, _ := stored(t, c.now); ping != c.want {
			t.Errorf("NowMs %d: ping hour stored %v, want %v", c.now, ping, c.want)
		}
	}
}

// V-08: the size of a decoder, per pointer size. The figures are the ones doc.go states; a
// change of a table, a limit or the state changes them and is then made on purpose.
func TestDecoderSizes(t *testing.T) {
	ingest, poll := unsafe.Sizeof(Ingest{}), unsafe.Sizeof(Poll{})
	want := map[int][2]uintptr{64: {sizeIngest64, sizePoll64}, 32: {sizeIngest32, sizePoll32}}[strconv.IntSize]
	if ingest != want[0] || poll != want[1] {
		t.Errorf("on %d-bit: Ingest %d bytes, Poll %d bytes; doc.go states %d and %d", strconv.IntSize, ingest, poll, want[0], want[1])
	}
	if ingest > fixedAlloc || poll > fixedAlloc {
		t.Errorf("a decoder is over the %d bytes the bound tests allow", fixedAlloc)
	}
}

// The sizes doc.go states.
const (
	sizeIngest64 = 39200
	sizePoll64   = 38760
	sizeIngest32 = 35772
	sizePoll32   = 35476
)
