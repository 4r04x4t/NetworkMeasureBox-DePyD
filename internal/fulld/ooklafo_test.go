//go:build !router

package fulld

import (
	"testing"
	"time"

	"nmb/internal/speed/ookla"
)

// OOKLA-FAILOVER: the setting's check, the health per id, the gone series and the debt.
func TestOoklaFailoverState(t *testing.T) {
	p := boxPlaces(t)
	f := newFailover(p.stateOpener(), nil)
	checkFoConf(t, f)
	gone := ookla.Report{Tries: []ookla.Try{{ID: 111, Class: ookla.ClassServerNotFound}, {ID: 222, Class: ookla.ClassOK}}, Measured: true}
	for i := 0; i < 3; i++ {
		f.Report(111, gone)
	}
	if f.Gone() != 111 || f.Debt() != 1 || f.interval(time.Hour) != 2*time.Hour {
		t.Fatalf("gone %d debt %d", f.Gone(), f.Debt())
	}
	states := map[uint32]string{}
	for _, h := range f.Health() {
		states[h.ID] = h.State()
	}
	if states[111] != "failing" || states[222] != "ok" {
		t.Fatalf("health %v", states)
	}
	f.Report(111, ookla.Report{Tries: []ookla.Try{{ID: 111, Class: ookla.ClassOK}}, Measured: true})
	if f.Gone() != 0 || f.Debt() != 0 {
		t.Fatalf("back: gone %d debt %d", f.Gone(), f.Debt())
	}
	g := newFailover(p.stateOpener(), nil) // read again from the state folder
	if len(g.Health()) != 2 {
		t.Fatalf("not kept: %+v", g.Health())
	}
	for i := uint32(1); i <= healthMax+5; i++ {
		f.Report(0, ookla.Report{Tries: []ookla.Try{{ID: 1000 + i, Class: ookla.ClassOK}}, Measured: true})
	}
	if len(f.Health()) != healthMax {
		t.Fatalf("bound: %d", len(f.Health()))
	}
}

// checkFoConf: the default, the setting's check and a setting read back.
func checkFoConf(t *testing.T, f *ooklaFO) {
	t.Helper()
	if c := f.Conf(); !c.Auto || len(c.IDs) != 0 {
		t.Fatalf("default %+v", c)
	}
	for _, bad := range []FoConf{{IDs: []uint32{1, 1}}, {IDs: []uint32{0}}, {IDs: []uint32{1, 2, 3, 4, 5, 6}}, {IDs: []uint32{1 << 31}}} {
		if ValidFoConf(bad) {
			t.Errorf("took %+v", bad)
		}
	}
	if err := f.SetConf(FoConf{IDs: []uint32{222, 333}, Auto: false}); err != nil {
		t.Fatal(err)
	}
	if c := f.Conf(); c.Auto || len(c.IDs) != 2 {
		t.Fatalf("read back %+v", c)
	}
}
