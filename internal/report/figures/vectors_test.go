package figures

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/ownaction/spans"
	"nmb/internal/probe/outage"
	"nmb/internal/speedstore"
)

// KF-0408, KF-0414: the statistics vectors of spec/vectors/report/stats.json (Phase 0
// comparison: provenance python same / python_wrong as F-05 records them).
func TestKF0408_StatsVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "vectors", "report", "stats.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vf struct {
		Area, Op string
		Vectors  []struct {
			ID    string
			Input struct {
				Values []uint64 `json:"values_us"`
			}
			Expect struct {
				Output map[string]any
			}
		}
	}
	if err := json.Unmarshal(raw, &vf); err != nil || vf.Area != "report" || vf.Op != "stats" || len(vf.Vectors) < 10 {
		t.Fatalf("vector file: %v", err)
	}
	for _, v := range vf.Vectors {
		var s sample
		for _, x := range v.Input.Values {
			s.add(x)
		}
		st := s.stats(usPerMs, shiftMs)
		got := map[string]any{"n": float64(st.N), "mean_ms": fx(st.Mean), "median_ms": fx(st.Median),
			"p95_ms": fx(st.P95), "min_ms": fx(st.Min), "max_ms": fx(st.Max)}
		if st.Stddev.OK {
			got["stddev_ms"] = fx(st.Stddev)
		}
		for k, want := range v.Expect.Output {
			if got[k] != want {
				t.Errorf("%s %s: got %v want %v", v.ID, k, got[k], want)
			}
		}
		if len(got) != len(v.Expect.Output) {
			t.Errorf("%s: got %v want %v", v.ID, got, v.Expect.Output)
		}
	}
}

// BenchmarkCompute30Days: the budget of brief 4.2 (30 days x 5 targets, 3,000 speed rows).
func BenchmarkCompute30Days(b *testing.B) {
	const days = 30
	in := Inputs{Window: Window{Start: t0, End: t0 + days*24*hourMs}}
	for id := int64(1); id <= 5; id++ {
		in.Targets = append(in.Targets, Target{ID: id, Enabled: true, Gateway: id == 1})
		in.Minutes = append(in.Minutes, minutes(id, in.Start, in.End, 1)...)
	}
	for i := range int64(3000) {
		in.Speed = append(in.Speed, speedRow(in.Start+i*14*minuteMs, "ok", ip(90*mbit+i), ip(40*mbit)))
	}
	in.OfferedDown = 100 * mbit
	b.ReportAllocs()
	for b.Loop() {
		_ = Compute(in)
	}
}

// FuzzCompute: random rows never panic; availability within [0, 100]; counts consistent;
// an unknown value is never shown.
func FuzzCompute(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24})
	f.Add([]byte{9, 0, 0, 0, 0, 0, 0, 1, 9, 0, 0, 0, 0, 0, 0, 1, 9, 1, 2, 0, 0, 0, 0, 2})
	f.Add([]byte{1, 0, 0, 0, 0, 0, 0, 0, 0x80, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 1, 2, 3, 4, 5, 6, 7, 8})
	f.Fuzz(func(t *testing.T, b []byte) {
		in := fuzzInputs(b)
		r := Compute(in)
		a := r.Availability
		if a.Pct.OK && (a.Pct.V.Units > 10000 || a.CountedMs <= 0) {
			t.Fatalf("availability %+v", a)
		}
		if a.OutageMs > a.CountedMs || a.CountedMs+a.OwnMs+a.UnmeasuredMs > r.End-r.Start || r.End-r.Start > MaxWindowMs {
			t.Fatalf("time %+v window %+v", a, r.Window)
		}
		if r.Ping.Lost > r.Ping.Sent || r.Ping.LossKnown() != r.Ping.LossPct.OK || r.Ping.Sent < 0 {
			t.Fatalf("ping %+v", r.Ping)
		}
		s := r.Speed
		if s.Met > s.Judged || s.Judged > s.Successful || (s.Judged > 0) != s.CompliancePct.OK || !r.Verdict.Known() {
			t.Fatalf("speed %+v verdict %s", s, r.Verdict)
		}
	})
}

// fuzzInputs turns bytes into rows: each 8-byte group makes one minute, outage, own window and
// speed row within a small window.
func fuzzInputs(b []byte) Inputs {
	in := Inputs{Window: Window{Start: t0, End: t0 + hourMs}, Targets: targets()}
	in.IsLocal = func(string) bool { return false }
	if len(b) >= 17 && b[0]&1 == 1 { // extreme window ends (brief 6: never panic)
		in.Start = int64(binary.LittleEndian.Uint64(b[1:9])) // #nosec G115 -- wraparound wanted: any int64 end
		in.End = int64(binary.LittleEndian.Uint64(b[9:17]))  // #nosec G115 -- wraparound wanted: any int64 end
		b = b[17:]
	}
	for len(b) >= 8 {
		x := binary.LittleEndian.Uint64(b[:8])
		b = b[8:]
		ts := t0 - hourMs/2 + int64(x%uint64(2*hourMs))
		small := int64(x>>40) % 70
		sent, lost := small-5, int64(x>>48)%70
		if x&8 == 8 { // large values: sums near and past int64 (checked adds)
			sent = math.MaxInt64 - int64(x>>40)
			lost = sent - int64(x>>56)
		}
		in.Minutes = append(in.Minutes, Minute{Target: int64(x>>8) % 4, TS: ts - ts%minuteMs,
			Sent: sent, Lost: lost, RTTAvg: Opt[int64]{V: small * 1000, OK: x&1 == 1}})
		o := outage.Row{StartTS: ts}
		if x&2 == 2 {
			o.EndTS = ts + int64(x>>20)%hourMs - 1000
		}
		in.Outages = append(in.Outages, o)
		if x&4 == 4 {
			in.Own = append(in.Own, spans.Span{Start: ts, End: ts + int64(x>>30)%(10*minuteMs)})
		}
		statuses := []string{"ok", "skipped_busy", "error", "?"}
		down := int64(x>>16)%(200*mbit) - mbit
		in.Speed = append(in.Speed, speedstore.Row{TS: ts, Status: statuses[x>>60%4], DownBps: &down, Engine: "iperf3"})
		in.OfferedDown = int64(x>>56) * mbit
	}
	in.Own = spans.Merge(in.Own)
	return in
}
