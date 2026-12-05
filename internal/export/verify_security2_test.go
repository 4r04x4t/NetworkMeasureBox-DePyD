package export

// Independent verifier tests (lens: security and robustness, branch verify/R-02-security),
// second part: ranges, concurrency, cut output, huge cells and setup history. Taken in by fix
// round 1 as passing checks.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"regexp"
	"strings"
	"sync"
	"testing"

	"nmb/internal/speedstore"
)

// VS-6. Hostile range values: refused without a panic, and the error text holds no byte of the
// request (it may be logged).
func TestVS6_HostileRangeValues(t *testing.T) {
	hostile := []string{"-1", "+1", "1e3", "0x10", "١٢٣", "１２３", "1.", ".5", "1.234", "0.00", "00.001", "nan", "NaN", "inf", "-inf",
		"99999999999999999999", "9223372036854775808", "18446744073709551621", "1844674407370955161.6", "999999999999999", "2025-02-29", "2026-13-01", "2026-00-10", "0000-01-01",
		"2026-11-0١", "2026-1-01", "2026/11/01", "2026-11-01T", "2026-11-01T10:00:00", "2026-11-01T24:00:00Z", "2026-11-01T10:60:00Z",
		"2026-11-01T10:00:60Z", "2026-11-01T10:00:00.Z", "2026-11-01T10:00:00+24:00", "2026-11-01T10:00:00+00:60", "2026-11-01T10:00:00+0000",
		"2026-11-01T10:00:00 Z", "1970-01-01T00:00:00+00:01", "9999-12-31T23:59:59-00:01", "2026-11-01T10:00:00.1.2Z", "2026-11-01 10:00:00Z",
		"2026-11-01T10:00:00ZZ", "\x00\x00\x00\x00-\x00\x00-\x00\x00", "    -  -  ", strings.Repeat("9", 65), strings.Repeat("\xff", 64),
		"secret-marker-\r\n", "-026-11-01", "2026-11--1", "+026-11-01T10:00:00Z", "2026-11-01T-1:00:00Z", "2026-11-01T10:00:00+-1:00"}
	const now = 1_794_300_000_000
	for _, h := range hostile {
		for _, q := range []Query{{From: h}, {To: h}, {Days: h}, {Hours: h}, {From: h, To: h}} {
			r, err := ParseRange(q, now, DefaultDay)
			if err == nil {
				t.Errorf("%q in %+v accepted as %+v", h, q, r)
				continue
			}
			if !errors.Is(err, ErrRange) || strings.Contains(err.Error(), "secret-marker") || strings.ContainsAny(err.Error(), "\r\n\x00") || strings.Contains(err.Error(), "\xff") {
				t.Errorf("%q: error %q", h, err)
			}
		}
	}
	for _, v := range []string{"0", "0.0", "0.00", "3650.01", "3651", "100000000000000"} {
		if r, err := ParseRange(Query{Days: v}, now, DefaultDay); err == nil {
			t.Errorf("days %q accepted as %+v", v, r)
		}
	}
	for _, v := range []string{"0", "0.00", "87600.01", "87601", "100000000000000"} {
		if r, err := ParseRange(Query{Hours: v}, now, DefaultDay); err == nil {
			t.Errorf("hours %q accepted as %+v", v, r)
		}
	}
	// a long fraction is cut, not overflowed; 64 bytes are accepted
	long := "2026-11-01T10:00:00." + strings.Repeat("9", 64-len("2026-11-01T10:00:00.Z")) + "Z"
	r, err := ParseRange(Query{From: long}, now, DefaultDay)
	if len(long) != 64 || err != nil || r.Start%1000 != 999 {
		t.Errorf("64 byte time: %+v, %v", r, err)
	}
}

// vsCheckNames checks the file name of every kind and the header of one accepted range.
func vsCheckNames(t *testing.T, q Query, nowMs int64, r Range) {
	t.Helper()
	if r.Start < 0 || r.Start > r.End || r.End > maxISOMs {
		t.Errorf("%+v at %d: %+v", q, nowMs, r)
	}
	for k := Kind(0); k < 8; k++ {
		name, ok := FileName(k, r, nowMs)
		if ok != (k >= KindPing && k <= KindEvents) || (ok && !safeName.MatchString(name)) {
			t.Errorf("kind %d: %q, %v", k, name, ok)
		}
	}
	if !safeHeader.MatchString(RangeHeader(r)) {
		t.Errorf("header %q", RangeHeader(r))
	}
}

// VS-6b. Every accepted range gives a safe name and header for every kind; a Range made by hand
// (not by the parser) cannot put odd bytes into a header value either.
func TestVS6_NamesAndHeadersOfRanges(t *testing.T) {
	const now = 1_794_300_000_000
	for _, q := range []Query{{}, {From: "0"}, {From: "0", To: "9999-12-31"}, {To: "9999-12-31T23:59:59.999Z"}, {Days: "3650"}, {Hours: "87600"}, {Hours: "0.01"}} {
		for _, nowMs := range []int64{0, 1, now, maxISOMs} {
			if r, err := ParseRange(q, nowMs, DefaultDay); err == nil {
				vsCheckNames(t, q, nowMs, r)
			}
		}
	}
	// a Range made by hand (not by the parser) cannot put odd bytes into a header value either
	handMade := regexp.MustCompile(`^-?[0-9]+--?[0-9]+$`)
	for _, r := range []Range{{Start: math.MinInt64, End: math.MaxInt64, Asked: true}, {Start: -1, End: -1, Asked: true}} {
		if name, ok := FileName(KindPing, r, now); ok {
			t.Errorf("hand-made %+v gives the name %q", r, name)
		}
		if h := RangeHeader(r); !handMade.MatchString(h) {
			t.Errorf("header %q", h)
		}
		for _, d := range []int64{31, math.MaxInt64, math.MinInt64, 0, maxCapDays} {
			if c := r.Cap(d); c.End != r.End || c.Start < r.Start {
				t.Errorf("Cap(%d) of %+v = %+v", d, r, c)
			}
		}
	}
}

// VS-7. Shared options and setup, many exports at once (run with -race).
func TestVS7_ConcurrentExports(t *testing.T) {
	setup := &Setup{Known: pythonSetupCodes, History: []SetupPoint{{TS: 0, SetupCodes: SetupCodes{Mode: "standalone", Source: "recorded"}},
		{TS: 30_000, SetupCodes: SetupCodes{Mode: "mode_a", Source: "recorded"}}}}
	o := Options{ISPName: "Example Net", BoxID: "box-1", Setup: setup}
	rows := make([]PingMinute, 5000)
	for i := range rows {
		rows[i] = PingMinute{TS: int64(i) * 60_000, Sent: 60, Lost: int64(i % 60), Label: "=x"}
	}
	raw := `{"servers":[{"host":"a.example"}]}`
	speeds := make([]speedstore.Row, 3000)
	for i := range speeds {
		speeds[i] = speedstore.Row{ID: int64(i), Status: "ok", Engine: "fastcom", RawJSON: &raw, DownBps: ptr(int64(i))}
	}
	var want [2]string
	var wg sync.WaitGroup
	var mu sync.Mutex
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var a, b bytes.Buffer
			if err := WritePing(context.Background(), &a, pagerOf(rows...), o); err != nil {
				t.Error(err)
			}
			if err := WriteSpeed(context.Background(), &b, pagerOf(speeds...), o); err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if want[0] == "" {
				want[0], want[1] = a.String(), b.String()
			} else if want[0] != a.String() || want[1] != b.String() {
				t.Error("two exports of the same rows differ")
			}
		}()
	}
	wg.Wait()
}

// oneByte takes one byte per write (a client that is nearly gone).
type oneByte struct{}

func (oneByte) Write(p []byte) (int, error) { return min(len(p), 1), io.ErrShortWrite }

// shortLiar reports fewer bytes than given without an error (a broken writer).
type shortLiar struct{}

func (shortLiar) Write(p []byte) (int, error) { return len(p) / 2, nil }

// VS-8. Slow, cut and broken outputs end the export with an error and stop the reading.
func TestVS8_SlowAndCutOutput(t *testing.T) {
	rows := make([]Event, 3*PageRows)
	for _, w := range []io.Writer{oneByte{}, shortLiar{}, &stopAfter{left: 10}, &stopAfter{left: 200}} {
		p := pagerOf(rows...)
		if err := WriteEvents(context.Background(), w, p); err == nil {
			t.Errorf("%T: no error", w)
		}
		if p.calls > 1 {
			t.Errorf("%T: %d page reads after the output failed", w, p.calls)
		}
	}
	// cancelled during the first read: stops before the next one
	ctx, cancel := context.WithCancel(context.Background())
	p := pagerOf(rows...)
	p.before = func(int) { cancel() }
	if err := WriteEvents(ctx, io.Discard, p); !errors.Is(err, context.Canceled) || p.calls != 1 {
		t.Errorf("cancelled in the first read: %v after %d reads", err, p.calls)
	}
}

// VS-9. One huge stored text (no per-cell cap in the package; brief 13.1 leaves the bound to the
// stores): what one row costs. The store of events and of ping labels is not written yet.
func TestVS9_HugeCellCost(t *testing.T) {
	const size = 8 << 20
	const limit = 4 * size
	for name, text := range map[string]string{"clean": strings.Repeat("a", size), "dirty": strings.Repeat("\xff", size), "quotes": strings.Repeat("\"", size)} {
		ev := []Event{{Detail: text}}
		sink := &lineSink{}
		n := allocBytes(func() {
			if err := WriteEvents(context.Background(), sink, pagerOf(ev...)); err != nil {
				t.Error(err)
			}
		})
		t.Logf("%s: cell of %d bytes -> %d bytes written, %d bytes allocated (%.1fx)", name, size, sink.bytes, n, float64(n)/size)
		if n > limit {
			t.Errorf("%s: one cell of %d bytes allocates %d bytes", name, size, n)
		}
	}
}

// VS-10. A setup history with many rows inside one minute: cost per ping row (information).
func TestVS10_SetupHistoryInOneMinute(t *testing.T) {
	const points = 20_000
	hist := make([]SetupPoint, points)
	for i := range hist {
		hist[i] = SetupPoint{TS: int64(i) * 59_999 / points, SetupCodes: SetupCodes{Mode: "standalone", Source: "recorded"}}
	}
	calls := 0
	s := &Setup{Known: func(SetupColumn, string) bool { calls++; return true }, History: hist}
	rows := make([]PingMinute, 20)
	if err := WritePing(context.Background(), io.Discard, pagerOf(rows...), Options{Setup: s}); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d rows of one minute with %d history rows in it: %d code list lookups", len(rows), points, calls)
}

// VS-11. A setup history that is not sorted is refused before anything is written.
func TestVS11_UnsortedHistory(t *testing.T) {
	s := &Setup{Known: pythonSetupCodes, History: []SetupPoint{{TS: 5}, {TS: 1}}}
	var out bytes.Buffer
	if err := WritePing(context.Background(), &out, pagerOf(PingMinute{}), Options{Setup: s}); !errors.Is(err, ErrSetupOrder) || out.Len() != 0 {
		t.Errorf("%v, %d bytes written", err, out.Len())
	}
}
