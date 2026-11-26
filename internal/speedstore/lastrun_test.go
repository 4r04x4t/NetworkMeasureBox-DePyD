package speedstore

import "testing"

func skipRow(ts int64) Row {
	return Row{TS: ts, Trigger: "schedule", Status: "skipped_busy", Engine: "iperf3", ReasonCode: str("line_down")}
}

// M04B-R11: the newest row that is not skipped, in memory and from the stick of a run before; a
// skipped row is no run; an empty store knows none.
func TestLastRun(t *testing.T) {
	st := newStick(t, true)
	s := openStore(t, st, fakeClock(at()))
	if ts, ok := s.LastRun(); ok || ts != 0 {
		t.Fatalf("an empty store: %d %v", ts, ok)
	}
	for _, row := range []Row{skipRow(50), okRow(100), okRow(90), skipRow(200)} {
		if _, err := s.Append(row); err != nil {
			t.Fatal(err)
		}
	}
	if ts, ok := s.LastRun(); !ok || ts != 100 {
		t.Fatalf("this run: %d %v", ts, ok)
	}
	s.Close()
	again := openStore(t, st, fakeClock(at())) // the next run of the daemon: memory is empty
	if ts, ok := again.LastRun(); !ok || ts != 100 {
		t.Fatalf("from the stick: %d %v", ts, ok)
	}
	if none := openStore(t, nil, fakeClock(at())); func() bool { _, ok := none.LastRun(); return ok }() {
		t.Fatal("no stick, nothing appended: a run is known")
	}
}

// M04B-R11: a failed row is a run (it used the server); only skipped rows are not. The search on
// the stick reads at most the two newest slot files.
func TestLastRunOnStickBounds(t *testing.T) {
	st := newStick(t, true)
	s := openStore(t, st, fakeClock(at()))
	failed := Row{TS: 70, Trigger: "manual", Status: "error", Engine: "iperf3", ReasonCode: str("server_refused")}
	if _, err := s.Append(failed); err != nil {
		t.Fatal(err)
	}
	if ts, ok := s.LastRun(); !ok || ts != 70 {
		t.Fatalf("an error row: %d %v", ts, ok)
	}
	for i := range 600 { // far more than two slots of skipped rows after it
		if _, err := s.Append(skipRow(int64(1000 + i))); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	again := openStore(t, st, fakeClock(at()))
	if ts, ok := again.LastRun(); ok {
		t.Fatalf("a run buried under more than two slots of skips is found: %d", ts)
	}
}
