package sqlite

import (
	"testing"
	"time"
)

// SETWEB: the owner's keep_days sets the raw samples' days; auto_cleanup off deletes nothing by
// age; without the owner's settings the spec's 3 days hold.
func TestOwnerRetention(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  OwnerRetention
		left int64
	}{
		{"spec", OwnerRetention{}, 10},
		{"keep 7 days", OwnerRetention{KeepDays: 7}, 20},
		{"no cleanup", OwnerRetention{NoCleanup: true}, 20},
		{"out of range is the spec", OwnerRetention{KeepDays: 99999}, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBed(t)
			o := b.opts()
			o.Owner = func() OwnerRetention { return tc.own }
			s, err := Open(o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			addN(t, s, t0.Add(-4*24*time.Hour), 10, time.Second) // older than 3 days, younger than 7
			addN(t, s, t0, 10, time.Second)
			b.synced.Store(true)
			_, _ = s.Prune(t.Context(), t0, true)
			b.clk.Advance(PruneEvery)
			_, _ = s.Prune(t.Context(), t0.Add(PruneEvery), true) // the maintainer may have pruned already
			if n := queryCount(t, b.raw(t), "ping_sample"); n != tc.left {
				t.Fatalf("%d samples left, want %d", n, tc.left)
			}
		})
	}
}

// SETWEB: min_free_mb shrinks the cap by the room kept free.
func TestOwnerMinFree(t *testing.T) {
	b := newBed(t)
	o := b.opts()
	free := int64(0)
	o.Owner = func() OwnerRetention { return OwnerRetention{MinFreeBytes: free} }
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	before, _ := s.effectiveCap()
	free = 1 << 62
	if after, src := s.effectiveCap(); after >= before || after != 0 || src != "run_size" {
		t.Fatalf("cap %d (%s), before %d", after, src, before)
	}
}

// HEAL-STORE: the owner's cleanup now deletes by age even with auto_cleanup off, and nothing by
// age while the clock is not synchronised.
func TestCleanupNow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		synced bool
		left   int64
	}{{"synced", true, 10}, {"clock not synced", false, 20}} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBed(t)
			o := b.opts()
			o.Owner = func() OwnerRetention { return OwnerRetention{NoCleanup: true} }
			s, err := Open(o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			addN(t, s, t0.Add(-4*24*time.Hour), 10, time.Second)
			addN(t, s, t0, 10, time.Second)
			_, _ = s.CleanupNow(t.Context(), t0, tc.synced)
			b.clk.Advance(PruneEvery)
			if _, err := s.CleanupNow(t.Context(), t0.Add(PruneEvery), tc.synced); err != nil {
				t.Fatal(err)
			}
			if n := queryCount(t, b.raw(t), "ping_sample"); n != tc.left {
				t.Fatalf("%d samples left, want %d", n, tc.left)
			}
		})
	}
}
