package storeguard

import (
	"context"
	"errors"
	"testing"
)

func TestFloor(t *testing.T) {
	for _, c := range []struct{ total, own, want int64 }{
		{1 * gb, 0, 200 * MB},                // 15 % = 153 MB, raised to 200 MB
		{2 * gb, 0, 2 * gb * 15 / 100},       // 15 % up to 2 GB
		{8 * gb, 0, 8 * gb / 10},             // 10 % up to 16 GB
		{16 * gb, 0, 16 * gb / 10},           // still 10 %
		{32 * gb, 0, 32 * gb / 20},           // 5 % above
		{128 * gb, 0, 2048 * MB},             // capped at 2 GB
		{128 * gb, 300, 300 * MB},            // the owner's
		{128 * gb, MaxOwnerMB + 1, maxFloor}, // out of range: scaled
		{128 * gb, -5, maxFloor},
	} {
		if got := Floor(c.total, c.own); got != c.want {
			t.Errorf("Floor(%d, %d) = %d, want %d", c.total, c.own, got, c.want)
		}
	}
	if Goal(400) != 500 {
		t.Fatal("goal is not 25 % over the floor")
	}
}

// disk is a fake disk whose steps free room.
type disk struct{ total, free int64 }

func (d *disk) usage() (Usage, error) { return Usage{d.total, d.free}, nil }

func (d *disk) step(name string, frees int64, calls *[]string) Step {
	return Step{Name: name, Run: func(_ context.Context, enough func() bool) (string, error) {
		*calls = append(*calls, name)
		for i := 0; i < 10 && !enough(); i++ {
			d.free += frees
		}
		return "freed", nil
	}}
}

// Below the floor the steps run oldest data first and stop at the goal; above it nothing runs.
func TestCheckStopsAtGoal(t *testing.T) {
	d := &disk{total: 8 * gb, free: 500 * MB} // floor 819 MB, goal 1024 MB
	var calls []string
	r := Check(context.Background(), d.usage, 0, []Step{d.step("files", 100*MB, &calls), d.step("rows", 100*MB, &calls)})
	if r.Status != StatusCleaned || len(calls) != 1 || d.free < Goal(Floor(d.total, 0)) || d.free > Goal(Floor(d.total, 0))+100*MB {
		t.Fatalf("%+v calls %v free %d", r, calls, d.free/MB)
	}
	calls = nil
	if r := Check(context.Background(), d.usage, 0, []Step{d.step("files", MB, &calls)}); r.Status != StatusOK || len(calls) != 0 {
		t.Fatalf("above the floor: %+v %v", r, calls)
	}
}

// A failing step is noted and the next runs; still under the floor is still_full; an unreadable
// disk deletes nothing.
func TestCheckRefusals(t *testing.T) {
	d := &disk{total: 8 * gb, free: 100 * MB}
	var calls []string
	bad := Step{Name: "bad", Run: func(context.Context, func() bool) (string, error) { return "", errors.New("x") }}
	r := Check(context.Background(), d.usage, 0, []Step{bad, d.step("rows", MB, &calls)})
	if r.Status != StatusStillFull || len(r.Done) != 2 || r.Done[0] != "bad: failed" || len(calls) != 1 {
		t.Fatalf("%+v", r)
	}
	ran := false
	r = Check(context.Background(), func() (Usage, error) { return Usage{}, errors.New("no") }, 0,
		[]Step{{Name: "x", Run: func(context.Context, func() bool) (string, error) { ran = true; return "", nil }}})
	if r.Status != StatusUnreadable || ran {
		t.Fatalf("unreadable disk: %+v ran %v", r, ran)
	}
}
