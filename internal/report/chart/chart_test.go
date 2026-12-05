package chart

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/ownaction/spans"
	"nmb/internal/report/figures"
)

const t0 = int64(1_796_000_000_000) // a whole hour

func some(v int64) figures.Opt[int64] { return figures.Opt[int64]{V: v, OK: true} }

var lineTargets = []figures.Target{{ID: 1, Enabled: true}, {ID: 2, Enabled: true}, {ID: 3, Enabled: true}, {ID: 9, Enabled: true, Gateway: true}}

func oneCol(t *testing.T, ms []figures.Minute) Column {
	t.Helper()
	w := figures.Window{Start: t0, End: t0 + 2*minuteMs}
	cols := Columns(w, lineTargets, ms, nil)
	if len(cols) != 2 {
		t.Fatalf("%d columns", len(cols))
	}
	return cols[0]
}

// The column vectors of brief 4.7.2.
func TestColumnVectors(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(*testing.T)
	}{{"V1", columnV1}, {"V2", columnV2}, {"V3", columnV3}, {"V4", columnV4}, {"gaps", columnGaps}} {
		t.Run(c.name, c.run)
	}
}

// columnV1: all lost.
func columnV1(t *testing.T) {
	var v1 []figures.Minute
	for id := int64(1); id <= 3; id++ {
		v1 = append(v1, figures.Minute{Target: id, TS: t0, Sent: 60, Lost: 60})
	}
	c := oneCol(t, v1)
	if c.Gap || c.LossPm != (Opt{1000, true}) || c.RTT.OK || c.Min.OK || c.Jitter.OK {
		t.Fatalf("V1 %+v", c)
	}
}

// columnV2: one answer per minute.
func columnV2(t *testing.T) {
	c := oneCol(t, []figures.Minute{{Target: 1, TS: t0, Sent: 60, Lost: 59, RTTMin: some(20000), RTTAvg: some(20000), RTTMax: some(20000)}})
	if c.LossPm.V != 983 || c.RTT != (Opt{20000, true}) || c.Min.V != 20000 || c.Max.V != 20000 || c.Jitter.OK {
		t.Fatalf("V2 %+v", c)
	}
}

// columnV3: mixed, in one column of two minutes.
func columnV3(t *testing.T) {
	w := figures.Window{Start: t0, End: t0 + 1000*minuteMs} // 2 minutes per column
	cols := Columns(w, lineTargets, []figures.Minute{
		{Target: 1, TS: t0, Sent: 60, RTTAvg: some(10000), RTTMin: some(8000), RTTMax: some(15000), Jitter: some(500)},
		{Target: 1, TS: t0 + minuteMs, Sent: 60, Lost: 60}}, nil)
	c := cols[0]
	if len(cols) != 500 || c.LossPm.V != 500 || c.RTT.V != 10000 || c.Min.V != 8000 || c.Max.V != 15000 || c.Jitter.V != 500 {
		t.Fatalf("V3 %d %+v", len(cols), c)
	}
}

// columnV4: inconsistent; a NULL rtt_avg with answers counts for loss only.
func columnV4(t *testing.T) {
	c := oneCol(t, []figures.Minute{{Target: 1, TS: t0, Sent: 60, Lost: 10}})
	if c.LossPm.V != 166 || c.RTT.OK {
		t.Fatalf("V4 %+v", c)
	}
}

// columnGaps: the gateway is out, a minute in an own window is out, a column without rows is a gap.
func columnGaps(t *testing.T) {
	cols := Columns(figures.Window{Start: t0, End: t0 + 2*minuteMs}, lineTargets, []figures.Minute{
		{Target: 9, TS: t0, Sent: 60}, {Target: 1, TS: t0 + minuteMs, Sent: 60}}, spans.Spans{{Start: t0 + minuteMs, End: t0 + 2*minuteMs}})
	if !cols[0].Gap || !cols[1].Gap || !cols[1].Own || cols[0].Own {
		t.Fatalf("gaps %+v", cols)
	}
}

func TestColumnsBound(t *testing.T) {
	w := figures.Window{Start: t0, End: t0 + 120*86_400_000}
	cols := Columns(w, lineTargets, nil, nil)
	if len(cols) > MaxColumns || len(cols) < MaxColumns*9/10 {
		t.Fatalf("%d columns", len(cols))
	}
}

func TestNice(t *testing.T) {
	for _, c := range [][3]int64{{0, 1000, 1000}, {1001, 1000, 2000}, {2001, 1000, 2500}, {2600, 1000, 5000}, {5001, 1000, 10000},
		{94_000_000, 1_000_000, 100_000_000}, {1000, 10, 1000}, {7, 10, 10}, {11, 10, 20}} {
		if got := nice(c[0], c[1]); got != c[2] {
			t.Errorf("nice(%d, %d) = %d, want %d", c[0], c[1], got, c[2])
		}
	}
}

var testFormat = Format{
	Text:  func(k string) string { return k },
	Value: func(v int64, unit string) string { return strconv.FormatInt(v, 10) + " " + unit },
	Time:  func(ms int64, long bool) string { return strconv.FormatInt(ms, 10) },
}

func wellFormed(t *testing.T, b []byte) {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		if _, err := d.Token(); err == io.EOF {
			return
		} else if err != nil {
			t.Fatalf("not XML: %v\n%s", err, b)
		}
	}
}

// A gap ends the line (R03-R02): two runs give two paths; a lone point is a dot; Bézier control
// points stay in the segment's range.
func TestLatencyBreaksAtGaps(t *testing.T) {
	w := figures.Window{Start: t0, End: t0 + 6*minuteMs}
	m := func(i int64, rtt int64) figures.Minute {
		return figures.Minute{Target: 1, TS: t0 + i*minuteMs, Sent: 60, RTTAvg: some(rtt), RTTMin: some(rtt / 2), RTTMax: some(rtt * 2)}
	}
	cols := Columns(w, lineTargets, []figures.Minute{m(0, 10000), m(1, 30000), m(2, 5000), m(4, 9000)}, nil)
	var b bytes.Buffer
	if err := Latency(&b, w, testFormat, cols, []Band{{Start: t0 + 3*minuteMs, End: t0 + 4*minuteMs, Kind: BandOutage}}); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	wellFormed(t, b.Bytes())
	if n := strings.Count(s, `<path class="series"`); n != 1 {
		t.Fatalf("%d paths\n%s", n, s)
	}
	if strings.Count(s, `class="series dot"`) != 1 || strings.Count(s, `class="gap"`) != 2 || !strings.Contains(s, `class="band-outage"`) {
		t.Fatalf("dots or gaps\n%s", s)
	}
	if strings.Contains(s, "NaN") || strings.Contains(s, "Inf") {
		t.Fatal("non-number")
	}
}

func TestEmptyAndEscaping(t *testing.T) {
	w := figures.Window{Start: t0, End: t0 + 3_600_000}
	f := testFormat
	f.Text = func(k string) string { return `<x & "y">` + k }
	for name, draw := range map[string]func(io.Writer) error{
		"latency":    func(o io.Writer) error { return Latency(o, w, f, nil, nil) },
		"loss":       func(o io.Writer) error { return Loss(o, w, f, nil, nil) },
		"jitter":     func(o io.Writer) error { return Jitter(o, w, f, nil, nil) },
		"speed":      func(o io.Writer) error { return Speed(o, w, f, nil, Contract{}, nil) },
		"compliance": func(o io.Writer) error { return Compliance(o, w, f, nil, 800, nil) },
	} {
		var b bytes.Buffer
		if err := draw(&b); err != nil {
			t.Fatal(err)
		}
		wellFormed(t, b.Bytes())
		if !strings.Contains(b.String(), `xmlns="http://www.w3.org/2000/svg"`) || !strings.Contains(b.String(), ".empty</text>") ||
			strings.Contains(b.String(), "<x ") {
			t.Fatalf("%s: %s", name, b.String())
		}
	}
}

// Speed and compliance: shapes per direction, contract lines only when set, a share above the
// top drawn as an arrow at the top, classes from the judgement only.
func TestSpeedAndCompliance(t *testing.T) {
	w := figures.Window{Start: t0, End: t0 + 86_400_000}
	var b bytes.Buffer
	pts := []SpeedPoint{{TS: t0 + 3_600_000, Down: Opt{94_000_000, true}, Up: Opt{40_000_000, true}, Ping: Opt{12000, true}},
		{TS: t0 + 7_200_000, Up: Opt{39_000_000, true}}}
	if err := Speed(&b, w, testFormat, pts, Contract{OfferedDown: 100_000_000, GuaranteedDown: 60_000_000}, nil); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	wellFormed(t, b.Bytes())
	if strings.Count(s, `<circle class="down"`) != 1 || strings.Count(s, `<rect class="up"`) != 2 ||
		strings.Count(s, `class="contract`) != 2 || strings.Count(s, `class="ping"`) != 1 {
		t.Fatalf("speed\n%s", s)
	}
	b.Reset()
	if err := Compliance(&b, w, testFormat, []SharePoint{{TS: t0 + 3_600_000, SharePm: 1700, Judgement: Met},
		{TS: t0 + 7_200_000, SharePm: 500, Up: true, Judgement: NotMet}, {TS: t0 + 9_000_000, SharePm: 900, Judgement: "x"}}, 600, nil); err != nil {
		t.Fatal(err)
	}
	s = b.String()
	wellFormed(t, b.Bytes())
	if !strings.Contains(s, `class="share met above"`) || !strings.Contains(s, `<rect class="share not_met"`) ||
		!strings.Contains(s, `class="share not_judged"`) || !strings.Contains(s, `class="level required"`) {
		t.Fatalf("compliance\n%s", s)
	}
}

func FuzzChart(f *testing.F) {
	f.Add(int64(3), int64(60), int64(60), int64(-1), int64(-1))
	f.Add(int64(500), int64(60), int64(59), int64(20000), int64(-1))
	f.Fuzz(func(t *testing.T, mins, sent, lost, rtt, jit int64) {
		mins = min(max(mins, 1), 3000)
		w := figures.Window{Start: t0, End: t0 + mins*minuteMs}
		var ms []figures.Minute
		for i := int64(0); i < mins; i += 3 {
			m := figures.Minute{Target: 1 + i%3, TS: t0 + i*minuteMs, Sent: sent, Lost: lost}
			if rtt >= 0 {
				m.RTTAvg, m.RTTMin, m.RTTMax = some(rtt%1e9), some(rtt%1e9), some(rtt%1e9)
			}
			if jit >= 0 {
				m.Jitter = some(jit % 1e9)
			}
			ms = append(ms, m)
		}
		cols := Columns(w, lineTargets, ms, nil)
		for _, draw := range []func(io.Writer, figures.Window, Format, []Column, []Band) error{Latency, Loss, Jitter} {
			var b bytes.Buffer
			if err := draw(&b, w, testFormat, cols, nil); err != nil {
				t.Fatal(err)
			}
			wellFormed(t, b.Bytes())
		}
	})
}
