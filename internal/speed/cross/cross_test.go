package cross

import (
	"encoding/json"
	"testing"
	"time"
)

const mb = 1_000_000

func TestOfQuietLine(t *testing.T) {
	// 100 MB payload, 5 % overhead on the wire, 10 s: not disturbed.
	f, ok := Of(Input{CounterBytes: 105 * mb, CounterKnown: true, EngineBytes: 100 * mb, EngineRan: true, Elapsed: 10 * time.Second})
	if !ok || f.OtherBytes != 5*mb || f.OtherBps != 4*mb || f.Disturbed {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestOfDisturbed(t *testing.T) {
	// 100 MB payload, 30 MB more on the counter in 10 s: 20 MB above the allowance = 16 Mbit/s.
	f, ok := Of(Input{CounterBytes: 130 * mb, CounterKnown: true, EngineBytes: 100 * mb, EngineRan: true, Elapsed: 10 * time.Second})
	if !ok || f.OtherBytes != 30*mb || !f.Disturbed {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestOfLimitEdge(t *testing.T) {
	// allowance 1 MB; just below and at 1 Mbit/s above it over 8 s (1 MB = 8 Mbit).
	base := Input{CounterKnown: true, EngineBytes: 10 * mb, EngineRan: true, Elapsed: 8 * time.Second}
	below, at := base, base
	below.CounterBytes = 11*mb + mb - 1
	at.CounterBytes = 12 * mb
	if f, _ := Of(below); f.Disturbed {
		t.Fatalf("below the limit flagged: %+v", f)
	}
	if f, _ := Of(at); !f.Disturbed {
		t.Fatalf("at the limit not flagged: %+v", f)
	}
}

func TestOfCounterBelowEngine(t *testing.T) {
	f, ok := Of(Input{CounterBytes: 90, CounterKnown: true, EngineBytes: 100, EngineRan: true, Elapsed: time.Second})
	if !ok || f.OtherBytes != 0 || f.Disturbed {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestOfNotMeasuredIsAbsent(t *testing.T) {
	good := Input{CounterBytes: 1, CounterKnown: true, EngineRan: true, Elapsed: time.Second}
	for name, in := range map[string]Input{
		"counter unreadable": {CounterBytes: 1, EngineRan: true, Elapsed: time.Second},
		"engine failed":      {CounterBytes: 1, CounterKnown: true, Elapsed: time.Second},
		"too short":          {CounterBytes: 1, CounterKnown: true, EngineRan: true, Elapsed: minElapsed - 1},
	} {
		if _, ok := Of(in); ok {
			t.Errorf("%s: a figure was given", name)
		}
	}
	if _, ok := Of(good); !ok {
		t.Fatal("the good input gave no figure")
	}
}

func TestOfHugeCounters(t *testing.T) {
	f, ok := Of(Input{CounterBytes: ^uint64(0), CounterKnown: true, EngineRan: true, Elapsed: minElapsed})
	if !ok || f.OtherBps <= 0 || !f.Disturbed {
		t.Fatalf("got %+v %v", f, ok)
	}
}

func TestFromRawRoundTrip(t *testing.T) {
	f := Figure{OtherBytes: 7, OtherBps: 56, Disturbed: true}
	b, _ := json.Marshal(map[string]any{"runner": map[string]any{"class": "person"}, Member: f})
	got, ok := FromRaw(b)
	if !ok || got != f {
		t.Fatalf("got %+v %v", got, ok)
	}
}

func TestFromRawRefuses(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", `{}`, `{"runner":{"cross_traffic":{"other_bytes":1,"other_bps":8,"disturbed":false}}}`,
		`{"cross_traffic":{"other_bytes":1,"other_bps":-1,"disturbed":false}}`,
		`{"cross_traffic":{"other_bytes":1,"disturbed":false}}`,
		`{"cross_traffic":"x"}`} {
		if f, ok := FromRaw([]byte(raw)); ok {
			t.Errorf("%q: accepted %+v", raw, f)
		}
	}
}

func FuzzFromRaw(f *testing.F) {
	f.Add([]byte(`{"cross_traffic":{"other_bytes":1,"other_bps":8,"disturbed":false}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if fig, ok := FromRaw(raw); ok && fig.OtherBps < 0 {
			t.Fatalf("negative rate accepted: %+v", fig)
		}
	})
}

// GAPS-4 item 5: the gateway's WAN counters show other devices' traffic the box's link does not
// see; not read, the member is absent.
func TestWANOther(t *testing.T) {
	in := Input{CounterBytes: 1000, CounterKnown: true, EngineBytes: 1000, EngineRan: true, Elapsed: 10 * time.Second}
	f, ok := Of(in)
	if !ok || f.WANOtherBytes != nil || f.Disturbed {
		t.Fatalf("no WAN read: %+v", f)
	}
	in.WANKnown, in.WANBytes = true, 1000+50_000_000 // 40 Mbit/s of others over 10 s
	f, ok = Of(in)
	if !ok || f.WANOtherBytes == nil || *f.WANOtherBytes != 50_000_000 || !f.Disturbed {
		t.Fatalf("WAN other traffic: %+v", f)
	}
	raw, _ := json.Marshal(map[string]Figure{Member: f})
	if back, ok := FromRaw(raw); !ok || back.WANOtherBytes == nil || *back.WANOtherBytes != 50_000_000 {
		t.Fatalf("read back %+v", back)
	}
}
