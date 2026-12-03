package export

// Independent verifier tests (lens: security and robustness, branch verify/R-02-security), taken
// in by fix round 1 as passing checks. Made-up data only.

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// cyclePager breaks the contract by going round a ring of keys: every key differs from the one
// before it, and the export never ends.
type cyclePager struct {
	calls int
	ring  int
}

func (p *cyclePager) Next(context.Context, Key, int) ([]Event, Key, error) {
	p.calls++
	return []Event{{ID: 1}}, Key{ID: int64(p.calls % p.ring), TS: 5, Valid: true}, nil
}

// stopAfter ends a run-away export so the test itself terminates.
type stopAfter struct{ left int }

var errVerifierStop = errors.New("verifier: output closed")

func (s *stopAfter) Write(p []byte) (int, error) {
	if s.left -= len(p); s.left < 0 {
		return 0, errVerifierStop
	}
	return len(p), nil
}

// VS-1. Brief 13.1 claims "a key that does not move ends the export with ErrPager (no endless or
// growing export)". A source whose keys go round (A, B, A, B, ...) is endless.
func TestVS1_PagerKeyCycleIsEndless(t *testing.T) {
	for _, ring := range []int{2, 3} {
		p := &cyclePager{ring: ring}
		err := WriteEvents(context.Background(), &stopAfter{left: 1 << 20}, p)
		if !errors.Is(err, ErrPager) {
			t.Errorf("ring of %d keys: %v after %d page reads, want ErrPager", ring, err, p.calls)
		}
	}
}

// backPager serves a row again and again with a key that goes back in the export's order.
type backPager struct{ calls int }

func (p *backPager) Next(context.Context, Key, int) ([]PingMinute, Key, error) {
	p.calls++
	return []PingMinute{{TS: 60_000}}, Key{TS: int64(1_000_000 - p.calls), Valid: true}, nil
}

// VS-1b. The ping export is oldest first; a key that goes back in time is accepted.
func TestVS1_PingKeyGoingBackIsAccepted(t *testing.T) {
	p := &backPager{}
	err := WritePing(context.Background(), &stopAfter{left: 1 << 20}, p, Options{})
	if !errors.Is(err, ErrPager) {
		t.Errorf("%v after %d page reads, want ErrPager", err, p.calls)
	}
}

func allocBytes(run func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	run()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// VS-2. servers_all: raw data just under the 1 MiB bound that is a list of non-objects is
// decoded whole (every element a RawMessage) and walked to its end, for every such row.
func TestVS2_ServersAllAmplification(t *testing.T) {
	const limit = 4 << 20 // four times the input
	raw := `{"servers":[` + strings.Repeat("0,", (maxRawBytes-20)/2) + `0]}`
	if len(raw) > maxRawBytes {
		t.Fatalf("made %d bytes", len(raw))
	}
	r := &speedstore.Row{Engine: "fastcom", RawJSON: &raw}
	var got string
	n := allocBytes(func() { got = serversAll(r) })
	t.Logf("input %d bytes, allocated %d bytes for a cell of %d bytes", len(raw), n, len(got))
	if n > limit {
		t.Errorf("one row of %d bytes of raw data allocates %d bytes (limit %d)", len(raw), n, limit)
	}
}

// VS-2b. Deep nesting must not panic or overflow the stack.
func TestVS2_ServersAllDeepNesting(t *testing.T) {
	for _, raw := range []string{
		`{"servers":` + strings.Repeat("[", 500_000),
		`{"servers":[` + strings.Repeat(`{"host":`, 100_000),
		strings.Repeat(`{"servers":`, 100_000),
		`{"servers":[` + strings.Repeat("[", 9_000) + strings.Repeat("]", 9_000) + `]}`,
	} {
		raw := raw
		if got := serversAll(&speedstore.Row{Engine: "fastcom", RawJSON: &raw}); got != "" {
			t.Errorf("%.30q...: %q", raw, got)
		}
	}
}

func hostDoc(t *testing.T, host string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"servers": []any{map[string]string{"host": host}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// VS-3. servers_all is "space separated": one stored host that holds a space or a control reads
// back as more hosts than were stored. Fix round 1 drops such a host (the verifier's fix
// direction), so the check is exact: the bad host gives nothing, a good host beside it stays.
func TestVS3_ServersAllHostWithSeparator(t *testing.T) {
	for _, host := range []string{"a.example evil.example", "a.example\tevil.example", "a.example\nevil.example"} {
		raw := hostDoc(t, host)
		if got := cleanText(serversAll(&speedstore.Row{Engine: "fastcom", RawJSON: &raw})); got != "" {
			t.Errorf("one stored host %q is written as %q, want it dropped", host, got)
		}
		both, err := json.Marshal(map[string]any{"servers": []any{map[string]string{"host": host}, map[string]string{"host": "b.example"}}})
		if err != nil {
			t.Fatal(err)
		}
		raw = string(both)
		if got := cleanText(serversAll(&speedstore.Row{Engine: "fastcom", RawJSON: &raw})); got != "b.example" {
			t.Errorf("hosts %q and b.example are written as %q, want b.example", host, got)
		}
	}
}

var vsNumberCell = regexp.MustCompile(`^(-?[0-9]+(\.[0-9]+)?|[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{3})?\+00:00)?$`)

func readBack(t *testing.T, out []byte, cols int) [][]string {
	t.Helper()
	r := csv.NewReader(bytes.NewReader(out))
	r.FieldsPerRecord = cols
	rec, err := r.ReadAll()
	if err != nil {
		t.Fatalf("output does not read back: %v", err)
	}
	return rec
}

// vsExtremeRows makes rows of every kind from every pair of extreme numbers.
func vsExtremeRows() (pings []PingMinute, speeds []speedstore.Row, events []Event) {
	ints := []int64{math.MinInt64, math.MinInt64 + 1, -1, 0, 1, math.MaxInt32, math.MaxInt32 + 1, math.MaxInt64 - 1, math.MaxInt64}
	floats := []float64{math.MaxFloat64, -math.MaxFloat64, math.SmallestNonzeroFloat64, -math.SmallestNonzeroFloat64,
		math.NaN(), math.Inf(1), math.Inf(-1), math.Copysign(0, -1), 1e21, 1e-7}
	for _, a := range ints {
		for _, b := range ints {
			a, b := a, b
			pings = append(pings, PingMinute{TS: a, TargetID: &b, Sent: a, Lost: b, RTTMin: &a, RTTAvg: &b, RTTP95: &a, RTTMax: &b, Jitter: &a})
			events = append(events, Event{ID: a, TS: b})
			for _, st := range []string{"ok", "error", "skipped_busy", ""} {
				f := floats[len(speeds)%len(floats)]
				speeds = append(speeds, speedstore.Row{ID: a, TS: b, Status: st, Engine: "fastcom", DownBps: &a, UpBps: &b, PingUs: &a,
					JitterUs: &b, LossPct: &f, BufferbloatDeltaMs: &f, DownLoadedLatMs: &f, UpLoadedLatMs: &f, ServerID: &a,
					CycleTS: &b, DurationMs: &a, Retransmits: &b, ReasonCode: ptr("partial")})
			}
		}
	}
	return pings, speeds, events
}

// vsCheckSpeedNumbers checks the number cells of a speed export.
func vsCheckSpeedNumbers(t *testing.T, out []byte) {
	t.Helper()
	cols := SpeedColumns()
	for _, rec := range readBack(t, out, len(cols))[1:] {
		for _, i := range []int{0, 1, 10, 11, 12, 13, 14, 15, 16, 18, 19, 20, 21, 27, 29, 30, 33} {
			if !vsNumberCell.MatchString(rec[i]) {
				t.Errorf("speed %s = %q is not a plain number", cols[i], rec[i])
			}
		}
		for _, i := range []int{10, 11, 12, 13, 14, 15, 30} { // measurements that cannot be negative
			if strings.HasPrefix(rec[i], "-") {
				t.Errorf("speed %s = %q is negative", cols[i], rec[i])
			}
		}
	}
}

// vsCheckPingNumbers checks the number cells of a ping export.
func vsCheckPingNumbers(t *testing.T, out []byte) {
	t.Helper()
	cols := PingColumns()
	for _, rec := range readBack(t, out, len(cols))[1:] {
		for i := 0; i < 13; i++ {
			if i != 3 && i != 4 && !vsNumberCell.MatchString(rec[i]) {
				t.Errorf("ping %s = %q is not a plain number", cols[i], rec[i])
			}
		}
		if strings.HasPrefix(rec[7], "-") || len(rec[7]) > len("100.00") {
			t.Errorf("ping loss_pct = %q with sent %s lost %s", rec[7], rec[5], rec[6])
		}
	}
}

// VS-4. Extreme stored numbers: no panic, every row has every column, number cells are plain.
func TestVS4_ExtremeNumbers(t *testing.T) {
	pings, speeds, events := vsExtremeRows()
	setup := &Setup{Known: pythonSetupCodes, History: []SetupPoint{
		{TS: math.MinInt64, SetupCodes: SetupCodes{Mode: "standalone", Source: "recorded"}},
		{TS: math.MaxInt64, SetupCodes: SetupCodes{Mode: "mode_a", Source: "recorded"}},
	}}
	contracts := []statuscode.Contract{{}, {OfferedDown: 1, OfferedUp: 1}, {OfferedDown: math.MaxInt64, OfferedUp: math.MaxInt64},
		{OfferedDown: -1, OfferedUp: math.MinInt64}}
	for _, c := range contracts {
		var out bytes.Buffer
		if err := WriteSpeed(context.Background(), &out, pagerOf(speeds...), Options{Contract: c, Setup: setup}); err != nil {
			t.Fatal(err)
		}
		vsCheckSpeedNumbers(t, out.Bytes())
	}
	var out bytes.Buffer
	if err := WritePing(context.Background(), &out, pagerOf(pings...), Options{Setup: setup}); err != nil {
		t.Fatal(err)
	}
	vsCheckPingNumbers(t, out.Bytes())
	out.Reset()
	if err := WriteEvents(context.Background(), &out, pagerOf(events...)); err != nil {
		t.Fatal(err)
	}
	readBack(t, out.Bytes(), len(EventColumns()))
}

func vsHostileTexts() []string {
	return []string{"=cmd|' /C calc'!A0", "+1", "-1", "@SUM(A1)", "\t=1", "\r=1", "\n=1", "  ＝1", "＋1", "－1", "＠1",
		"a\r\nb", "a\nb", "\"", "\"\"", "a,b", "a;b", " ", "", "--", "-- ", " --", "\x00", "\x1b[2J", "\xff\xfe\xfd", "\xed\xa0\x80",
		" =1", " @x", "\u0085=1", "\x7f-1", "'=1", "\"=1", "=\"", strings.Repeat("\"", 1000), strings.Repeat("=", 1000),
		strings.Repeat("\xff", 1000), "x\r", "\rx", ",", ";", "\\", "\\\"", "a\"\r\n=evil,1", "\x00\x00=1", "\x1f\x1f@1"}
}

func vsCheckCells(t *testing.T, kind string, out []byte, cols int, rows int) {
	t.Helper()
	body := string(out)
	if strings.Count(body, "\r\n") != rows+1 || strings.ContainsAny(strings.ReplaceAll(body, "\r\n", ""), "\r\n") {
		t.Errorf("%s: %d CRLF for %d rows, or a bare CR/LF", kind, strings.Count(body, "\r\n"), rows)
	}
	for _, rec := range readBack(t, out, cols)[1:] {
		for i, cell := range rec {
			vsCheckCell(t, kind, i, cell)
		}
	}
}

func vsCheckCell(t *testing.T, kind string, i int, cell string) {
	t.Helper()
	trimmed := strings.TrimLeft(cell, " ")
	if cell != "--" && trimmed != "" && isTrigger([]rune(trimmed)[0]) && !vsNumberCell.MatchString(cell) {
		t.Errorf("%s: column %d cell %q starts a formula", kind, i, cell)
	}
	if strings.IndexFunc(cell, isControl) >= 0 {
		t.Errorf("%s: column %d cell %q holds a control character", kind, i, cell)
	}
}

// vsHostileRows puts every hostile text into every text field of every kind.
func vsHostileRows(t *testing.T, h []string) (pings []PingMinute, speeds []speedstore.Row, events []Event) {
	t.Helper()
	for _, s := range h {
		s := s
		pings = append(pings, PingMinute{Addr: s, Label: s, Role: s})
		events = append(events, Event{Severity: s, Source: s, Kind: s, Detail: s})
		raw := hostDoc(t, s)
		speeds = append(speeds, speedstore.Row{Trigger: s, Status: s, Engine: s, Colo: &s, ConnectionType: &s, ClientIP: &s, ClientIPv6: &s,
			BufferbloatGrade: &s, ServerName: &s, ServerHost: &s, ServerLocation: &s, ResultURL: &s, Error: &s, BoundIface: &s, BoundIP: &s,
			TCPWindow: &s, BoxUID: &s, NMBVersion: &s, BoxMode: &s, ClientIPSource: &s, ServerIP: &s, UplinkKind: &s, ISPPath: &s,
			SetupSource: &s, ISPName: &s, ReasonCode: &s},
			speedstore.Row{Status: "ok", Engine: "fastcom", RawJSON: &raw, BufferbloatGrade: &s})
	}
	return pings, speeds, events
}

// VS-5. Hostile text in every text field of every kind: the output is CRLF lines only, reads
// back with the right number of columns, no cell starts a formula or holds a control character.
func TestVS5_HostileTextInEveryTextCell(t *testing.T) {
	h := vsHostileTexts()
	pings, speeds, events := vsHostileRows(t, h)
	check := func(kind string, out []byte, cols int, rows int) { t.Helper(); vsCheckCells(t, kind, out, cols, rows) }
	anything := func(SetupColumn, string) bool { return true } // a code list that lets everything through
	for _, s := range h {
		hist := []SetupPoint{{TS: 0, SetupCodes: SetupCodes{Mode: s, Uplink: s, ISPPath: s, Source: s}}}
		o := Options{ISPName: s, BoxID: s, Setup: &Setup{Known: anything, History: hist}, IsLocal: func(string) bool { return true }}
		var out bytes.Buffer
		if err := WritePing(context.Background(), &out, pagerOf(pings...), o); err != nil {
			t.Fatal(err)
		}
		check("ping", out.Bytes(), len(PingColumns()), len(pings))
		out.Reset()
		if err := WriteSpeed(context.Background(), &out, pagerOf(speeds...), o); err != nil {
			t.Fatal(err)
		}
		check("speed", out.Bytes(), len(SpeedColumns()), len(speeds))
	}
	var out bytes.Buffer
	if err := WriteEvents(context.Background(), &out, pagerOf(events...)); err != nil {
		t.Fatal(err)
	}
	check("events", out.Bytes(), len(EventColumns()), len(events))
}
