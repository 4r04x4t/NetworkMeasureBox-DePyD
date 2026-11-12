package clock

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// Review round 3: the clock's counts are int64 nanoseconds. An Advance or Suspend that would wrap
// them panics at the call that asks for it, and the readings stay valid; a timer, ticker or
// deadline further away than the range is never due (Go's own timers saturate the same way).
func TestAdvanceAndSuspendRefuseOverflow(t *testing.T) {
	for name, step := range map[string]func(*FakeClock, time.Duration){
		"Advance": (*FakeClock).Advance, "Suspend": (*FakeClock).Suspend,
	} {
		c := New(start(), nil)
		step(c, 1<<62)
		msg := panicked(func() { step(c, 1<<62) })
		if !strings.Contains(msg, "range") {
			t.Fatalf("%s: second step: panic %q, want the range refusal", name, msg)
		}
		if m, ok := c.Monotonic(); !ok || m < 0 {
			t.Fatalf("%s: Monotonic %v after the refused step", name, m)
		}
		if b, ok := c.Boottime(); !ok || b < 0 {
			t.Fatalf("%s: Boottime %v after the refused step", name, b)
		}
		if msg := panicked(func() { c.Mono() }); msg != "" {
			t.Fatalf("%s: Mono panicked: %s", name, msg)
		}
	}
}

func TestFarTimersNeverWrap(t *testing.T) {
	c := New(start(), nil)
	c.Advance(time.Second)
	tm := c.NewTimer(math.MaxInt64)
	tk := c.NewTicker(1 << 62)
	c.Advance(time.Hour)
	if _, ok := received(tm.C()); ok {
		t.Fatal("a timer of the largest duration fired after an hour")
	}
	c.Advance(1 << 62)
	if _, ok := received(tk.C()); !ok {
		t.Fatal("the ticker did not fire at its period")
	}
	c.Advance(time.Second)
	if _, ok := received(tk.C()); ok {
		t.Fatal("the ticker's next tick wrapped and fired at once")
	}
	if m, _ := c.Monotonic(); m != DefaultUptime+2*time.Second+time.Hour+1<<62 {
		t.Fatalf("Monotonic %v: time moved backwards", m)
	}
}

func panicked(f func()) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			msg = fmt.Sprint(r)
		}
	}()
	f()
	return ""
}
