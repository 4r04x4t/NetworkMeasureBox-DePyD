package sqlite

import (
	"errors"
	"testing"
	"time"

	"nmb/internal/store"
	"nmb/internal/testbed/reserved"
)

// T-TGT-1, T-TGT-2: a new address gets a new row; A -> B -> A reuses A's row and clears
// retired_ts; a referenced row keeps its role (role_kept); an unreferenced one changes role.
func TestEnsureTarget(t *testing.T) {
	s := newBed(t).open(t)
	a := ensureABA(t, s)
	roleRules(t, s, a)
}

func addrA() string { return reserved.IPv4(reserved.BlockBoxWAN, 1).String() }
func addrB() string { return reserved.IPv4(reserved.BlockBoxWAN, 2).String() }

// ensureABA: A, retire A, B, A again gives A's row back, active.
func ensureABA(t *testing.T, s *Store) store.EnsureResult {
	t.Helper()
	a, err := s.EnsureTarget(t.Context(), addrA(), "Gateway", "Local Gateway")
	if err != nil || !a.Created || a.ID != 5 {
		t.Fatalf("A: %+v %v", a, err)
	}
	if err := s.RetireTarget(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	bb, err := s.EnsureTarget(t.Context(), addrB(), "Gateway", "Local Gateway")
	if err != nil || bb.ID == a.ID {
		t.Fatalf("B: %+v %v", bb, err)
	}
	again, err := s.EnsureTarget(t.Context(), addrA(), "Gateway", "Local Gateway")
	if err != nil || again.ID != a.ID || again.Created {
		t.Fatalf("A again: %+v %v", again, err)
	}
	p, _ := s.Targets(t.Context(), true, "", 100)
	found := false
	for _, x := range p.Rows {
		if x.ID == a.ID {
			found = !x.Retired.Set() && x.Enabled
		}
	}
	if !found {
		t.Error("A not active again")
	}
	return a
}

// roleRules: a referenced row keeps its role; an unreferenced one changes it.
func roleRules(t *testing.T, s *Store, a store.EnsureResult) {
	t.Helper()
	if _, _, err := s.AddSamples(t.Context(), []store.Sample{{TargetID: a.ID, TS: t0, RTTus: store.Some[int64](900)}}); err != nil {
		t.Fatal(err)
	}
	kept, err := s.EnsureTarget(t.Context(), addrA(), "Hop", "ISP First Hop")
	if err != nil || !kept.RoleKept || kept.Role != "Local Gateway" {
		t.Fatalf("referenced row: %+v %v", kept, err)
	}
	moved, err := s.EnsureTarget(t.Context(), addrB(), "Hop", "ISP First Hop")
	if err != nil || moved.RoleKept || moved.Role != "ISP First Hop" {
		t.Fatalf("unreferenced row: %+v %v", moved, err)
	}
	if _, err := s.EnsureTarget(t.Context(), "192.0.2.001", "x", "Public DNS"); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("non-canonical address: %v", err)
	}
}

// T-NS-1: network_state written only on change; Timeline gives the row in force at from first;
// ZoneAt gives the newest zone at or before t, none before the first row.
func TestNetworkStateTimelineZone(t *testing.T) {
	s := newBed(t).open(t)
	st := store.NetworkState{TS: t0, BoxMode: store.Some("standalone"), Iface: store.Some("eth0"), Source: "recorded"}
	for i, want := range []bool{true, false} {
		st.TS = t0.Add(time.Duration(i) * time.Minute)
		if w, err := s.RecordNetworkState(t.Context(), st); err != nil || w != want {
			t.Fatalf("record %d: %v %v", i, w, err)
		}
	}
	st.TS, st.BoxMode = t0.Add(time.Hour), store.Some("mode_a")
	if w, err := s.RecordNetworkState(t.Context(), st); err != nil || !w {
		t.Fatal(w, err)
	}
	p, err := s.Timeline(t.Context(), t0.Add(30*time.Minute), t0.Add(2*time.Hour), "", 10)
	if err != nil || len(p.Rows) != 2 || !p.Rows[0].TS.Equal(t0) || !p.Rows[1].TS.Equal(t0.Add(time.Hour)) {
		t.Fatalf("timeline %+v %v", p, err)
	}
	if p, _ := s.Timeline(t.Context(), t0.Add(-time.Hour), t0.Add(-time.Minute), "", 10); len(p.Rows) != 0 {
		t.Errorf("before the first row: %+v", p.Rows)
	}
	zoneRows(t, s)
}

func zoneRows(t *testing.T, s *Store) {
	t.Helper()
	if _, ok, _ := s.ZoneAt(t.Context(), t0); ok {
		t.Error("zone before the first row")
	}
	if err := s.RecordTimeZone(t.Context(), store.Zone{TS: t0, Zone: "Europe/Budapest", Source: "setup"}); err != nil {
		t.Fatal(err)
	}
	if z, ok, err := s.ZoneAt(t.Context(), t0.Add(time.Second)); err != nil || !ok || z != "Europe/Budapest" {
		t.Errorf("zone %q %v %v", z, ok, err)
	}
}

// T-PAGE-1 (the calls of this part): keyset pages cover every row once; limits and cursors
// outside the rules are ErrInvalid.
func TestPaging(t *testing.T) {
	s := newBed(t).open(t)
	for i := range 12 {
		if _, err := s.AddEvent(t.Context(), store.Event{TS: t0.Add(time.Duration(i/2) * time.Second), Severity: "info", Source: "db", Kind: "k"}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[int64]bool{}
	var cur store.Cursor
	pages := 0
	for {
		p, err := s.Events(t.Context(), t0, t0.Add(time.Hour), cur, 5)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, e := range p.Rows {
			if seen[e.ID] {
				t.Fatalf("row %d twice", e.ID)
			}
			seen[e.ID] = true
		}
		if cur = p.Next; cur == "" {
			break
		}
	}
	if len(seen) != 12 || pages != 3 {
		t.Errorf("%d rows in %d pages", len(seen), pages)
	}
	for _, lim := range []int{0, store.MaxPage + 1} {
		if _, err := s.Events(t.Context(), t0, t0, "", lim); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("limit %d: %v", lim, err)
		}
	}
	for _, c := range []store.Cursor{"x", "1", "1.2.3", "01.2", "1.+2"} {
		if _, err := s.Events(t.Context(), t0, t0, c, 5); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("cursor %q: %v", c, err)
		}
	}
}

// Outage open and close with the ownership values; the Python cause text is written from the
// code; a second close or a wrong start is refused.
func TestOutageOpenClose(t *testing.T) {
	s := newBed(t).open(t)
	id, err := s.OpenOutage(t.Context(), t0, "all_targets_lost", store.Setup{BoxMode: store.Some("mode_b")})
	if err != nil {
		t.Fatal(err)
	}
	op, _ := s.OpenOutages(t.Context(), "", 10)
	if len(op.Rows) != 1 || op.Rows[0].Cause.Or("") != "all probe targets unreachable" {
		t.Fatalf("open outages %+v", op.Rows)
	}
	code := store.Some("all_targets_lost")
	if err := s.CloseOutage(t.Context(), id, t0.Add(time.Second), code, t0.Add(time.Minute), 60000, "mono"); !errors.Is(err, store.ErrRefused) {
		t.Errorf("wrong start: %v", err)
	}
	if err := s.CloseOutage(t.Context(), id, t0, code, t0.Add(time.Minute), 60000, "mono"); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseOutage(t.Context(), id, t0, code, t0.Add(time.Minute), 60000, "mono"); !errors.Is(err, store.ErrRefused) {
		t.Errorf("second close: %v", err)
	}
	p, _ := s.Outages(t.Context(), t0, t0.Add(time.Hour), "", 10)
	if d, _ := p.Rows[0].DurationMS.Get(); d != 60000 || p.Rows[0].DurationSource.Or("") != "mono" {
		t.Errorf("closed outage %+v", p.Rows[0])
	}
}

// Own actions: begin, end with the ownership values, stale ones closed at restart.
func TestOwnActions(t *testing.T) {
	s := newBed(t).open(t)
	a, err := s.BeginOwnAction(t.Context(), t0, "mode_change", "netd", store.None[string]())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EndOwnAction(t.Context(), a, "netd", t0, t0.Add(time.Second), "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginOwnAction(t.Context(), t0.Add(time.Minute), "update", "netd", store.None[string]()); err != nil {
		t.Fatal(err)
	}
	if n, err := s.CloseStaleOwnActions(t.Context(), "netd", t0.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("stale %d %v", n, err)
	}
	p, _ := s.OwnActions(t.Context(), t0, t0.Add(time.Hour), "", 10)
	if len(p.Rows) != 2 || p.Rows[1].EndReason.Or("") != "stale_restart" {
		t.Errorf("own actions %+v", p.Rows)
	}
}

// kv: only registered keys with their format; the store's own keys are not writable.
func TestKV(t *testing.T) {
	s := newBed(t).open(t)
	if err := s.PutKV(t.Context(), store.KeyActiveMode, "mode_a", t0); err != nil {
		t.Fatal(err)
	}
	if v, ts, ok, err := s.GetKV(t.Context(), store.KeyActiveMode); err != nil || !ok || v != "mode_a" || !ts.Equal(t0) {
		t.Errorf("active_mode %q %v %v %v", v, ts, ok, err)
	}
	if err := s.PutKV(t.Context(), store.KeyActiveMode, "Active", t0); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("bad mode: %v", err)
	}
	if err := s.PutKV(t.Context(), store.StoreKey("db_id"), "x", t0); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("db_id writable: %v", err)
	}
	if err := s.PutKV(t.Context(), store.KeyDataUsed, "2026-12-03|12.5", t0); err != nil {
		t.Error(err)
	}
	if err := s.PutKV(t.Context(), store.KeyDataUsed, "2026-13-03|12.5", t0); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("bad date: %v", err)
	}
}

// Port checks, interface readings and alerts store and page.
func TestOtherTables(t *testing.T) {
	s := newBed(t).open(t)
	if _, err := s.AddPortCheck(t.Context(), store.PortCheck{TS: t0, Proto: "tcp", Port: 443, Endpoint: reserved.Host("ports") + ":443",
		Bps: store.Some[int64](50), BaselineBps: store.Some[int64](100), Verdict: "throttled"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddIfaceStats(t.Context(), []store.IfaceStat{{TS: t0, Iface: "eth0", RxBps: 1, TxBps: 2}, {TS: t0, Iface: "wlan0", RxBps: 3, TxBps: 4}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAlert(t.Context(), store.Alert{TS: t0, Rule: "outage", State: "firing"}); err != nil {
		t.Fatal(err)
	}
	pc, _ := s.PortChecks(t.Context(), t0, t0.Add(time.Hour), "", 10)
	is1, _ := s.IfaceStats(t.Context(), t0, t0.Add(time.Hour), store.None[string](), "", 1)
	is2, err := s.IfaceStats(t.Context(), t0, t0.Add(time.Hour), store.None[string](), is1.Next, 1)
	al, _ := s.Alerts(t.Context(), t0, t0.Add(time.Hour), store.Some("outage"), "", 10)
	if len(pc.Rows) != 1 || len(is1.Rows) != 1 || err != nil || len(is2.Rows) != 1 || is2.Rows[0].Iface != "wlan0" || len(al.Rows) != 1 {
		t.Errorf("port %v iface %v/%v (%v) alerts %v", pc.Rows, is1, is2, err, al.Rows)
	}
}
