package export

// Independent verifier tests of R-02a (branch verify/R-02-behaviour, round 1), second part:
// ranges, setup minutes and the paging contract. Taken in by fix round 1 as passing checks.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"testing"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// REQ-RE-0297 against the Python reference (csv_export.py parse_export_range run by the verifier
// on 2026-12-02 with now 1794300000000): the forms both accept give the same range.
func TestVerify_RangeAgreesWithPython(t *testing.T) {
	const now = 1_794_300_000_000
	for _, c := range []struct {
		q          Query
		def        int64
		start, end int64
	}{
		{Query{From: "2026-11-01", To: "2026-11-01"}, DefaultDay, 1793491200000, 1793577599999},
		{Query{Days: "0.01"}, DefaultDay, 1794299136000, now},
		{Query{From: "20261101"}, DefaultDay, 20261101, now},
		{Query{From: "5", To: "9"}, DefaultEverything, 5, 9},
		{Query{Days: "7"}, DefaultDay, now - 7*86_400_000, now},
		{Query{}, DefaultDay, now - 86_400_000, now},
		{Query{}, DefaultEverything, 0, now},
	} {
		r, err := ParseRange(c.q, now, c.def)
		if err != nil || r.Start != c.start || r.End != c.end {
			t.Errorf("%+v: %+v, %v; Python gives %d..%d", c.q, r, err, c.start, c.end)
		}
	}
}

// REQ-RE-0297, RFC 3339 5.6: forms the vectors do not hold.
func TestVerify_RangeFormsBeyondTheVectors(t *testing.T) {
	const now = 1_794_300_000_000
	ok := map[string]int64{
		"2026-11-01T08:00:00-02:00":      1793527200000, // a negative offset is later in UTC
		"2026-11-01T10:00:00-00:00":      1793527200000,
		"2026-11-01T10:00:00+00:00":      1793527200000,
		"2026-11-01T15:30:00.5+05:30":    1793527200500,
		"1970-01-01T00:00:00Z":           0,
		"1970-01-01":                     0,
		"2024-02-29":                     1709164800000,
		"2026-11-01T23:59:59.999Z":       1793577599999,
		"2026-11-01T10:00:00.000000001Z": 1793527200000,
	}
	for from, want := range ok {
		r, err := ParseRange(Query{From: from}, now, DefaultDay)
		if err != nil || r.Start != want {
			t.Errorf("from %q: %+v, %v; want start %d", from, r, err, want)
		}
	}
	if r, err := ParseRange(Query{From: "5", To: "9999-12-31"}, now, DefaultDay); err != nil || r.End != maxISOMs {
		t.Errorf("to 9999-12-31: %+v, %v", r, err)
	}
	for _, bad := range []string{"2026-11-01T24:00:00Z", "2026-11-01T10:60:00Z", "2026-11-01T10:00:00+24:00", "2026-11-01T10:00:00+00:60",
		"2026-11-01T10:00:00+0000", "2026-11-01T10:00:00 +00:00", "2026-11-01T10:00:00Z ", "2026-11-01T10:00Z", "2026-11-01T10Z",
		"2026-1-01", "2026-11-1", "2026/11/01", "2026-13-01", "2026-00-10", "2026-11-00", "2026-11-31", "2025-02-29",
		"0000-01-01", "+026-11-01", "2026-11-01T10:00:00.5", "2026-11-01T10:00:00,5Z", "2026-11-01T10:00:00.-5Z",
		"1969-12-31T23:59:59Z", "1970-01-01T00:00:00+00:01", "-5", "+5", "5.0", "0x10", "1_000", "5e3", " ", "T", "Z",
		"2026-11-01T10:00:00ZZ", "2026-11-01T10-00-00Z", "2026-11-01T10.00:00Z", "2026-11-01T10:00.00Z", "2026-11-01T10:00:00z+00:00", "2026-W45-1", "20261101T100000Z", "9999999999999999"} {
		for _, q := range []Query{{From: bad}, {To: bad}} {
			if r, err := ParseRange(q, now, DefaultDay); !errors.Is(err, ErrRange) || r != (Range{}) {
				t.Errorf("%+v accepted as %+v", q, r)
			}
		}
	}
}

// REQ-RE-0297, KF-0406: days and hours forms, the 64-byte bound and both forms at once, beyond
// the vectors.
func TestVerify_RangeAmountsBeyondTheVectors(t *testing.T) {
	const now = 1_794_300_000_000
	for _, bad := range []string{"0", "0.0", "0.00", "00", ".5", "5.", "1.234", "1,5", "1e1", "0x1", "-0.5", "+1", "NaN", "Inf",
		"infinity", "1 ", " 1", "1\n", "١", "１", "1.5.5", "..", "87600.01", "99999999999999999999"} {
		if r, err := ParseRange(Query{Days: bad}, now, DefaultDay); !errors.Is(err, ErrRange) {
			t.Errorf("days %q accepted as %+v", bad, r)
		}
		if r, err := ParseRange(Query{Hours: bad}, now, DefaultDay); !errors.Is(err, ErrRange) {
			t.Errorf("hours %q accepted as %+v", bad, r)
		}
	}
	// exactly 64 bytes is inside the bound, 65 is outside
	long := "2026-11-01T10:00:00." + strings.Repeat("1", 64-len("2026-11-01T10:00:00.Z")) + "Z"
	if r, err := ParseRange(Query{From: long}, now, DefaultDay); len(long) != 64 || err != nil || r.Start != 1793527200111 {
		t.Errorf("a 64-byte time: %+v, %v", r, err)
	}
	if _, err := ParseRange(Query{From: long[:63] + "1Z"}, now, DefaultDay); !errors.Is(err, ErrRange) {
		t.Error("a 65-byte time accepted")
	}
	// every form with both kinds of parameter
	for _, q := range []Query{{From: "5", Days: "1"}, {From: "5", Hours: "1"}, {To: "9", Days: "1"}, {To: "9", Hours: "1"},
		{Days: "1", Hours: "1"}, {From: "5", To: "9", Days: "1", Hours: "1"}} {
		if _, err := ParseRange(q, now, DefaultDay); !errors.Is(err, ErrRange) || !strings.HasSuffix(err.Error(), ReasonBoth) {
			t.Errorf("%+v: %v, want both_forms", q, err)
		}
	}
}

// REQ-CL-0143, REQ-CL-0017: the cut range is what the name and the header carry.
func TestVerify_CapThenNameAndHeader(t *testing.T) {
	const now = 1_794_300_000_000
	r, err := ParseRange(Query{Days: "365"}, now, DefaultDay)
	if err != nil {
		t.Fatal(err)
	}
	pub, ses := r.Cap(PingCapDays(false)), r.Cap(PingCapDays(true))
	if pub.End != now || pub.End-pub.Start != 31*86_400_000 || ses.End-ses.Start != 120*86_400_000 || !pub.Asked {
		t.Errorf("caps: %+v %+v", pub, ses)
	}
	name, ok := FileName(KindPing, pub, now)
	if !ok || name != "ping_telemetry_20261010-0840_20261110-0840.csv" {
		t.Errorf("name %q", name)
	}
	if got := RangeHeader(pub); got != "1791621600000-1794300000000" {
		t.Errorf("header %q", got)
	}
	// a default range (nothing asked) has the plain name, as Python's default download
	d, _ := ParseRange(Query{}, now, DefaultDay)
	if name, _ := FileName(KindPing, d, now); name != "ping_telemetry.csv" {
		t.Errorf("default name %q", name)
	}
	if name, _ := FileName(KindSpeedDetailed, d, now); name != "nmb_speedtests_detailed_2026-11-10.csv" {
		t.Errorf("detailed name %q", name)
	}
}

// REQ-RM-0199, KF-0355 beyond the vectors.
func TestVerify_SetupMinuteCases(t *testing.T) {
	a := SetupCodes{"mode_a", "ethernet", "direct_public", "recorded"}
	b := SetupCodes{"mode_b", "ethernet", "direct_public", "recorded"}
	junk := SetupCodes{"router", "ethernet", "direct_public", "recorded"} // not a code of the list
	s := func(p ...SetupPoint) *Setup { return &Setup{Known: pythonSetupCodes, History: p} }
	const m = 600_000
	for name, c := range map[string]struct {
		s    *Setup
		want SetupCodes
	}{
		"same setup written again in the minute":  {s(SetupPoint{0, a}, SetupPoint{m + 5, a}), a},
		"change at the first ms is the setup":     {s(SetupPoint{0, a}, SetupPoint{m, b}), b},
		"two rows at the minute start, last wins": {s(SetupPoint{m, a}, SetupPoint{m, b}), b},
		"change one ms before":                    {s(SetupPoint{0, a}, SetupPoint{m - 1, b}), b},
		"three changes back to the first":         {s(SetupPoint{0, a}, SetupPoint{m + 1, b}, SetupPoint{m + 2, a}, SetupPoint{m + 59_999, a}), SetupCodes{"mode_a", "ethernet", "direct_public", "changed"}},
		"change to a code that is not known":      {s(SetupPoint{0, a}, SetupPoint{m + 1, junk}), SetupCodes{"mode_a", "ethernet", "direct_public", "changed"}},
		"only the source differs: no change":      {s(SetupPoint{0, a}, SetupPoint{m + 1, SetupCodes{"mode_a", "ethernet", "direct_public", "derived"}}), a},
		"first row has no source: never changed":  {s(SetupPoint{0, SetupCodes{Mode: "mode_a"}}, SetupPoint{m + 1, b}), SetupCodes{Mode: "mode_a"}},
	} {
		if got := c.s.minute(m); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// keyCycle breaks the contract in a way the brief's notes say cannot make an endless export:
// its key moves, but back and forth.
type keyCycle struct{ calls int }

var errGaveUp = errors.New("the test stopped an export that would not end")

func (k *keyCycle) Next(context.Context, Key, int) ([]Event, Key, error) {
	k.calls++
	if k.calls > 500 {
		return nil, Key{}, errGaveUp
	}
	return []Event{{ID: int64(k.calls % 2)}}, Key{TS: 1, ID: int64(k.calls % 2), Valid: true}, nil
}

// Finding: brief 13.1 says a source whose key does not move ends the export "(no endless or
// growing export)". A source whose key moves in a circle (the same two rows again and again)
// is written without end.
func TestVerify_PagerKeyCycleIsEndless(t *testing.T) {
	k := &keyCycle{}
	err := WriteEvents(context.Background(), io.Discard, k)
	if errors.Is(err, errGaveUp) {
		t.Errorf("after %d pages the export was still running; want ErrPager when a key goes back", k.calls-1)
	} else if !errors.Is(err, ErrPager) {
		t.Errorf("err = %v", err)
	}
}

// Finding: servers_all is "from stored data" as Python reads it (csv_export.py _servers_all:
// the members "servers" and "host", exact names). encoding/json matches member names without
// regard to case, so other members are read as the server list.
func TestVerify_ServersAllMemberNamesAreExact(t *testing.T) {
	for _, raw := range []string{`{"SERVERS":[{"host":"a.example"}]}`, `{"servers":[{"HOST":"a.example"}]}`,
		`{"Servers":[{"Host":"a.example"}]}`} {
		if got := serversAll(&speedstore.Row{Engine: "fastcom", RawJSON: &raw}); got != "" {
			t.Errorf("raw %s: servers_all %q, Python gives empty", raw, got)
		}
	}
}

// REQ-CL-0008: what servers_all does with hosts that are not plain host names.
func TestVerify_ServersAllHostileHosts(t *testing.T) {
	raw := `{"servers":[{"host":"=cmd|x"},{"host":"a b"},{"host":"c\nd"},{"host":"e.example"}],"servers":[{"host":"last.example"}]}`
	var out bytes.Buffer
	if err := WriteSpeed(context.Background(), &out, pagerOf(speedstore.Row{ID: 1, TS: 1, Status: "ok", Engine: "fastcom", RawJSON: &raw}), Options{}); err != nil {
		t.Fatal(err)
	}
	cols := SpeedColumns()
	cell := readAll(t, out.String(), len(cols))[1][slices.Index(cols, "servers_all")]
	if startsFormulaCell(cell) || strings.IndexFunc(cell, isControl) >= 0 {
		t.Errorf("servers_all = %q", cell)
	}
	t.Logf("servers_all of a doubled member and odd hosts: %q", cell)
}

// REQ-CL-0142: the header reaches the client before the first page is read, and a request
// cancelled between two pages reads no further page.
func TestVerify_HeaderFirstAndCancelBetweenPages(t *testing.T) {
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	p := &minutePager{total: 10 * PageRows}
	reads := 0
	p.before = func(int) {
		reads++
		if reads == 1 && out.String() != strings.Join(PingColumns(), ",")+"\r\n" {
			t.Errorf("first read began with %q at the client", out.String())
		}
		if reads == 2 {
			cancel()
		}
	}
	err := WritePing(ctx, &out, p, Options{})
	if !errors.Is(err, context.Canceled) || reads != 2 {
		t.Errorf("err %v after %d reads", err, reads)
	}
	if n := strings.Count(out.String(), "\r\n"); n != 2*PageRows+1 {
		t.Errorf("%d lines written, want the header and the two pages read", n)
	}
}

// T-MEM with the setup history in use (the brief's T-MEM and benchmark run without one): 120
// days, a setup change every hour, heap flat and no allocation per row.
func TestVerify_MemoryFlatWithSetupHistory(t *testing.T) {
	var hist []SetupPoint
	modes := []string{"mode_a", "mode_b", "standalone"}
	for h := range 120 * 24 {
		hist = append(hist, SetupPoint{TS: int64(h) * 3_600_000, SetupCodes: SetupCodes{modes[h%3], "ethernet", "direct_public", "recorded"}})
	}
	o := Options{Setup: &Setup{Known: plainKnown, History: hist}}
	p := &minutePager{total: PageRows, page: make([]PingMinute, 0, PageRows)}
	allocs := testing.AllocsPerRun(5, func() {
		p.served = 0
		if err := WritePing(context.Background(), io.Discard, p, o); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > PageRows/10 {
		t.Errorf("%v allocations for a page of %d rows with a setup history", allocs, PageRows)
	}
	sink := &lineSink{}
	big := &minutePager{total: 120 * 24 * 60 * fakeTargets, page: make([]PingMinute, 0, PageRows)}
	if err := WritePing(context.Background(), sink, big, o); err != nil || sink.lines != big.total+1 {
		t.Fatalf("err %v, %d lines", err, sink.lines)
	}
}

// BenchmarkVerifyPingPageWithSetup: one page of 2,000 ping minutes with a 120 day setup history.
func BenchmarkVerifyPingPageWithSetup(b *testing.B) {
	var hist []SetupPoint
	for h := range 120 * 24 {
		hist = append(hist, SetupPoint{TS: int64(h) * 3_600_000, SetupCodes: SetupCodes{"mode_a", "ethernet", "direct_public", "recorded"}})
	}
	o := Options{Setup: &Setup{Known: plainKnown, History: hist}}
	p := &minutePager{total: PageRows, page: make([]PingMinute, 0, PageRows)}
	b.ReportAllocs()
	for range b.N {
		p.served = 0
		if err := WritePing(context.Background(), io.Discard, p, o); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkVerifySpeedPage: one page of 2,000 full speed rows (Fast.com raw data of 3 servers).
func BenchmarkVerifySpeedPage(b *testing.B) {
	raw := `{"servers":[{"host":"a.example"},{"host":"b.example"},{"host":"c.example"}],"pad":"` + strings.Repeat("x", 2000) + `"}`
	rows := make([]speedstore.Row, PageRows)
	for i := range rows {
		rows[i] = speedstore.Row{ID: int64(i), TS: 1_794_222_960_000 + int64(i), Trigger: "schedule", Status: "ok", Engine: "fastcom",
			DownBps: ptr(int64(123_456_789)), UpBps: ptr(int64(23_456_789)), PingUs: ptr(int64(8123)), JitterUs: ptr(int64(456)),
			LossPct: ptr(0.5), ServerName: ptr("Example Server"), ServerHost: ptr("speed.example:8080"), RawJSON: &raw,
			ClientIP: ptr("198.51.100.7"), DurationMs: ptr(int64(31_450)), BoundIface: ptr("eth0")}
	}
	o := Options{ISPName: "Example ISP", Contract: statuscode.Contract{OfferedDown: 1_000_000_000, OfferedUp: 300_000_000}}
	b.ReportAllocs()
	for range b.N {
		if err := WriteSpeed(context.Background(), io.Discard, pagerOf(rows...), o); err != nil {
			b.Fatal(err)
		}
	}
}

// REQ-RM-0199, KF-0355: a change of one code alone (mode, uplink or path) inside the minute is
// "changed". The package's own vectors change several codes at once, so dropping any one of the
// three comparisons passed them (verifier's mutation run).
func TestVerify_SetupChangeOfOneCodeAlone(t *testing.T) {
	a := SetupCodes{"mode_a", "ethernet", "direct_public", "recorded"}
	for name, b := range map[string]SetupCodes{
		"mode":   {"mode_b", "ethernet", "direct_public", "recorded"},
		"uplink": {"mode_a", "pppoe", "direct_public", "recorded"},
		"path":   {"mode_a", "ethernet", "direct_cgnat", "recorded"},
	} {
		s := &Setup{Known: pythonSetupCodes, History: []SetupPoint{{0, a}, {600_030, b}}}
		if got := s.minute(600_000); got.Source != SourceChanged || got.Mode != "mode_a" || got.Uplink != "ethernet" || got.ISPPath != "direct_public" {
			t.Errorf("only the %s changes: %+v", name, got)
		}
	}
}

// stepPager serves one row per page with a moving key, and breaks one rule on its second page.
type stepPager struct {
	calls   int
	tooMany bool
	invalid bool
}

func (p *stepPager) Next(context.Context, Key, int) ([]Event, Key, error) {
	p.calls++
	switch {
	case p.calls > 20:
		return nil, Key{}, errGaveUp
	case p.calls == 2 && p.tooMany:
		return make([]Event, PageRows+1), Key{TS: -2, ID: 2, Valid: true}, nil
	case p.calls == 2 && p.invalid:
		return make([]Event, 1), Key{TS: -2, ID: 2}, nil
	}
	return make([]Event, 1), Key{TS: -int64(p.calls), ID: int64(p.calls), Valid: true}, nil
}

// REQ-CL-0142, KF-0111: each rule of the paging contract on its own, with a key that moves (in
// the package's TestREQCL0142_PagerContract the key of "too many" and of "key not valid" also
// does not move, so removing either check passed it: verifier's mutation run).
func TestVerify_PagerRulesOneByOne(t *testing.T) {
	for name, p := range map[string]*stepPager{"too many rows": {tooMany: true}, "key not valid": {invalid: true}} {
		sink := &lineSink{}
		err := WriteEvents(context.Background(), sink, p)
		if !errors.Is(err, ErrPager) || p.calls != 2 {
			t.Errorf("%s: err %v after %d reads, want ErrPager at the second", name, err, p.calls)
		}
		if sink.lines != 2 {
			t.Errorf("%s: %d lines reached the client, want the header and the first page only", name, sink.lines)
		}
	}
}

// REQ-RM-1153: a negative stored speed is no measurement, so it has no share of the offered
// speed either; a file name needs a clock inside the calendar for every kind.
func TestVerify_NegativeSpeedHasNoShareAndNameNeedsAClock(t *testing.T) {
	cols := SpeedColumns()
	r := speedstore.Row{ID: 1, TS: 1, Status: "ok", Engine: "ookla", DownBps: ptr(int64(-5_000_000)), UpBps: ptr(int64(math.MinInt64))}
	var out bytes.Buffer
	o := Options{Contract: statuscode.Contract{OfferedDown: 100_000_000, OfferedUp: 100_000_000}}
	if err := WriteSpeed(context.Background(), &out, pagerOf(r), o); err != nil {
		t.Fatal(err)
	}
	rec := readAll(t, out.String(), len(cols))[1]
	for _, name := range []string{"down_mbps", "up_mbps", "down_pct_of_offered", "up_pct_of_offered"} {
		if c := rec[slices.Index(cols, name)]; c != "" {
			t.Errorf("%s = %q, want empty", name, c)
		}
	}
	for _, now := range []int64{-1, maxISOMs + 1, math.MinInt64, math.MaxInt64} {
		for _, k := range []Kind{KindPing, KindSpeed, KindSpeedDetailed, KindOutages, KindEvents} {
			if name, ok := FileName(k, Range{}, now); ok {
				t.Errorf("kind %d at clock %d: name %q", k, now, name)
			}
		}
	}
}

// plainKnown is a code list check that allocates nothing (the package's fake builds a map per
// call, which would be counted as the export's allocations).
func plainKnown(col SetupColumn, code string) bool {
	switch col {
	case SetupMode:
		return code == "standalone" || code == "mode_a" || code == "mode_b"
	case SetupUplink:
		return code == "ethernet" || code == "pppoe"
	case SetupISPPath:
		return code == "direct_public" || code == "direct_cgnat"
	case SetupSource:
		return code == "recorded" || code == "changed"
	}
	return false
}
