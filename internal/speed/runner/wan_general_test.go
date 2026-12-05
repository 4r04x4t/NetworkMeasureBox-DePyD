//go:build !router

package runner

import "testing"

// GAPS-4 item 5: a gateway counter that went back wrapped at 32 bits; a larger one reset.
func TestWANDelta(t *testing.T) {
	for _, c := range []struct {
		w    wanRead
		want uint64
	}{
		{wanRead{before: 10, after: 30, ok0: true, ok1: true}, 20},
		{wanRead{before: 1<<32 - 10, after: 5, ok0: true, ok1: true}, 15},
		{wanRead{before: 1 << 40, after: 5, ok0: true, ok1: true}, 0},
	} {
		if got := c.w.delta(); got != c.want || !c.w.known() {
			t.Errorf("%+v: %d, want %d", c.w, got, c.want)
		}
	}
	if (wanRead{ok0: true}).known() {
		t.Error("one read taken as known")
	}
}
