package sqlite

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"nmb/internal/store"
)

// T-BATCH-2 and T-SAMPLE-1: 1,000 samples with 3 keys already stored give (997, 3), no error,
// and the stored samples keep their values.
func TestAddSamplesDuplicatesSkipped(t *testing.T) {
	s := newBed(t).open(t)
	first := []store.Sample{
		{TargetID: 1, TS: t0, RTTus: store.Some[int64](111)},
		{TargetID: 1, TS: t0.Add(time.Second), RTTus: store.None[int64]()},
		{TargetID: 2, TS: t0, RTTus: store.Some[int64](222)},
	}
	if a, d, err := s.AddSamples(t.Context(), first); err != nil || a != 3 || d != 0 {
		t.Fatalf("first batch %d %d %v", a, d, err)
	}
	batch := append([]store.Sample{}, first...)
	for i := range batch {
		batch[i].RTTus = store.Some[int64](999)
	}
	for i := range 997 {
		batch = append(batch, store.Sample{TargetID: 3, TS: t0.Add(time.Duration(i) * 500 * time.Millisecond), RTTus: store.Some[int64](5)})
	}
	a, d, err := s.AddSamples(t.Context(), batch)
	if err != nil || a != 997 || d != 3 {
		t.Fatalf("second batch: added %d duplicates %d err %v", a, d, err)
	}
	p, err := s.Samples(t.Context(), store.Some[int64](1), t0, t0.Add(time.Hour), "", 10)
	if err != nil || len(p.Rows) != 2 {
		t.Fatalf("samples %v %v", p, err)
	}
	if v, _ := p.Rows[0].RTTus.Get(); v != 111 || p.Rows[1].RTTus.Set() {
		t.Errorf("stored samples changed: %+v", p.Rows)
	}
	if h, _ := s.Health(t.Context()); h.Duplicates != 3 {
		t.Errorf("health duplicates %d", h.Duplicates)
	}
}

// A sample of an unknown target or with an invented RTT of 0 is ErrInvalid.
func TestAddSamplesInvalid(t *testing.T) {
	s := newBed(t).open(t)
	if _, _, err := s.AddSamples(t.Context(), []store.Sample{{TargetID: 99, TS: t0}}); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("unknown target: %v", err)
	}
	if _, _, err := s.AddSamples(t.Context(), []store.Sample{{TargetID: 1, TS: t0, RTTus: store.Some[int64](0)}}); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("rtt 0: %v", err)
	}
	if _, err := s.Samples(t.Context(), store.None[int64](), t0, t0.Add(73*time.Hour), "", 10); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("range over 3 days: %v", err)
	}
}

// T-BATCH-1: requests committed together fail alone; the others commit.
func TestFailingRequestFailsAlone(t *testing.T) {
	s := newBed(t).open(t)
	var wg sync.WaitGroup
	errs := make([]error, 40)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			target := int64(1)
			if i%10 == 3 {
				target = 77 // foreign key fails
			}
			_, _, errs[i] = s.AddSamples(t.Context(), []store.Sample{{TargetID: target, TS: t0.Add(time.Duration(i) * time.Second)}})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if (i%10 == 3) != (err != nil) {
			t.Errorf("request %d: %v", i, err)
		}
	}
	p, err := s.Samples(t.Context(), store.Some[int64](1), t0, t0.Add(time.Hour), "", 100)
	if err != nil || len(p.Rows) != 36 {
		t.Fatalf("stored %d, want 36 (%v)", len(p.Rows), err)
	}
}

// T-ID-1 and T-ID-2: ids never come back after every row is deleted (purge), and id_hw holds
// the highest id given.
func TestIDsNeverReused(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	var last int64
	for range 3 {
		id, err := s.AddSpeedtest(t.Context(), minimalSpeed())
		if err != nil {
			t.Fatal(err)
		}
		last = id
	}
	c := b.raw(t)
	if err := c.Exec("DELETE FROM speedtest"); err != nil {
		t.Fatal(err)
	}
	id, err := s.AddSpeedtest(t.Context(), minimalSpeed())
	if err != nil || id != last+1 {
		t.Fatalf("id after purge %d (%v), want %d", id, err, last+1)
	}
	if v := queryText(t, c, "SELECT v FROM kv WHERE k = 'id_hw:speedtest'"); v != "4" {
		t.Errorf("id_hw %q", v)
	}
}

func minimalSpeed() store.Speedtest {
	return store.Speedtest{TS: t0, Trigger: "schedule", Status: "skipped_busy", Engine: "cloudflare",
		ReasonCode: store.Some("busy")}
}

// T-NULL-1, T-NULL-2: a row with no measured value reads back with every value unset; engine
// is written explicitly, never the Python DEFAULT.
func TestUnknownStaysNull(t *testing.T) {
	b := newBed(t)
	s := b.open(t)
	id, err := s.AddSpeedtest(t.Context(), minimalSpeed())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.SpeedtestsSince(t.Context(), 0, 10)
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("%v %v", rows, err)
	}
	r := rows[0]
	if r.DownBps.Set() || r.UpBps.Set() || r.PingUs.Set() || r.LossPct.Set() || r.RawJSON != nil || r.GateVisible.Set() || r.Setup.BoxMode.Set() {
		t.Errorf("unset value read back as set: %+v", r)
	}
	if r.Engine != "cloudflare" {
		t.Errorf("engine %q", r.Engine)
	}
	if n := selInt(t, b.raw(t), "SELECT count(*) FROM speedtest WHERE down_bps IS NULL AND ping_us IS NULL AND engine = 'cloudflare'"); n != 1 {
		t.Errorf("NULL columns: %d", n)
	}
}

// A full row reads back equal, raw_json bytes untouched (T-RAW-1: 2^53+1 kept as written).
func TestSpeedtestRoundTrip(t *testing.T) {
	s := newBed(t).open(t)
	in := store.Speedtest{TS: t0, Trigger: "manual", Status: "ok", Engine: "librespeed",
		DownBps: store.Some[int64](94_000_000), UpBps: store.Some[int64](0), PingUs: store.Some[int64](12_345),
		LossPct: store.Some(0.0), RawJSON: []byte(`{"bytes": 9007199254740993, "x":1.50}`),
		ClientIP: store.Some("203.0.113.7"), ClientIPv6: store.Some("2001:db8::7"), BoundIface: store.Some("eth1"),
		CycleTS: store.Some(t0.Add(-time.Second)), GateVisible: store.Some(false), IPVersion: store.Some[int64](4),
		Setup:      store.Setup{BoxMode: store.Some("standalone"), SetupSource: store.Some("recorded")},
		NMBVersion: store.Some("dev+0123456789ab"), ConnectionType: store.Some("fiber"), ConnectionTypeSource: store.Some("declared"),
	}
	id, err := s.AddSpeedtest(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Speedtests(t.Context(), t0, t0.Add(time.Minute), "", 10)
	if err != nil || len(p.Rows) != 1 {
		t.Fatal(p, err)
	}
	in.ID = id
	got := p.Rows[0]
	if string(got.RawJSON) != string(in.RawJSON) {
		t.Errorf("raw_json %s", got.RawJSON)
	}
	got.RawJSON, in.RawJSON = nil, nil
	if !reflect.DeepEqual(got, in) {
		t.Errorf("round trip\n got %+v\nwant %+v", got, in)
	}
}

// Values that are not facts of their column are refused before any write.
func TestSpeedtestRefusesBadValues(t *testing.T) {
	s := newBed(t).open(t)
	for name, f := range map[string]func(*store.Speedtest){
		"ipv6 in client_ip": func(x *store.Speedtest) { x.ClientIP = store.Some("2001:db8::1") },
		"trigger":           func(x *store.Speedtest) { x.Trigger = "cron" },
		"negative bps":      func(x *store.Speedtest) { x.DownBps = store.Some[int64](-1) },
		"raw_json array":    func(x *store.Speedtest) { x.RawJSON = []byte(`[1]`) },
		"connection type":   func(x *store.Speedtest) { x.ConnectionType = store.Some("") },
		"setup code":        func(x *store.Speedtest) { x.Setup.BoxMode = store.Some("Active") },
	} {
		x := minimalSpeed()
		f(&x)
		if _, err := s.AddSpeedtest(t.Context(), x); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// T-SEV-1: a severity outside the list is refused, never lost to the CHECK (KF-0123).
func TestEventSeverityTyped(t *testing.T) {
	s := newBed(t).open(t)
	if _, err := s.AddEvent(t.Context(), store.Event{TS: t0, Severity: "warning", Source: "guard", Kind: "storage"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("warning: %v", err)
	}
	if _, err := s.AddEvent(t.Context(), store.Event{TS: t0, Severity: "warn", Source: "guard", Kind: "storage",
		Detail: store.Some("a\x00b"), Params: []byte(`{"n":1}`)}); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.EventsSince(t.Context(), 0, 5)
	if d, _ := rows[0].Detail.Get(); d != "a�b" || string(rows[0].Params) != `{"n":1}` {
		t.Errorf("event %+v", rows[0])
	}
}
