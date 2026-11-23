package speedstore

import (
	"strings"
	"syscall"
	"testing"

	"nmb/internal/statefile"
)

// The round-2 tests adopted from the independent check of 65f7616 (F1).

// failOps fails every write-open of a results slot while fail is set (a full stick: ENOSPC).
type failOps struct {
	statefile.Ops
	fail bool
}

func (f *failOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	if f.fail && strings.HasPrefix(name, "results.") && flags&(syscall.O_WRONLY|syscall.O_RDWR) != 0 {
		return -1, syscall.ENOSPC
	}
	return f.Ops.Openat(dirfd, name, flags, mode)
}

// SPD1-R16 (F1): a failed open of the next slot after a rotation (a full stick) never gives an id
// twice: ids keep growing, and what is served is in id order.
func TestVerifyIDReuseAfterFailedRotation(t *testing.T) {
	ops := &failOps{Ops: statefile.SystemOps()}
	st := newStick(t, true)
	st.ops = ops
	s := openStore(t, st, fakeClock(at()))
	var last int64
	for i := 1; i <= 120; i++ { // slot 0 full, slot 1 active
		id, err := s.Append(okRow(int64(i)))
		if err != nil {
			t.Fatal(err)
		}
		last = id
	}
	ops.fail = true
	for range 20 {
		id, err := s.Append(okRow(1000))
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		if id <= last {
			t.Fatalf("ID REUSE: id %d after id %d", id, last)
		}
		last = id
		s.Check() // the stick comes back after its write failed
	}
	ops.fail = false
	id, err := s.Append(okRow(2000))
	if err != nil || id <= last {
		t.Fatalf("next id after the failure: %d (last %d), err %v", id, last, err)
	}
	prev := int64(0)
	for _, r := range allRows(t, s) {
		if r.ID <= prev {
			t.Fatalf("ids served out of order: %d after %d", r.ID, prev)
		}
		prev = r.ID
	}
}

// SPD1-R18: Rows clamps a limit outside 1..MaxPageRows to MaxPageRows.
func TestRowsLimitClamp(t *testing.T) {
	s := openStore(t, nil, fakeClock(at()))
	for i := 1; i <= MaxPageRows+5; i++ {
		if _, err := s.Append(okRow(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	for _, limit := range []int{0, -1, MaxPageRows + 1, 1 << 30} {
		p, err := s.Rows(0, limit)
		if err != nil || len(p.Rows) != MaxPageRows || !p.More {
			t.Errorf("limit %d: %d rows, more %v, %v", limit, len(p.Rows), p.More, err)
		}
	}
	if p, _ := s.Rows(0, 3); len(p.Rows) != 3 {
		t.Errorf("limit 3: %d rows", len(p.Rows))
	}
}
