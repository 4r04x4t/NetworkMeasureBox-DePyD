package uplink

import (
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
)

// G5b: 3 failed checks move to the backup, 3 good ones move back; a good check in between
// starts the count again; a backup that is not usable is never chosen.
func TestMachineHysteresis(t *testing.T) {
	clk := fake.New(time.Unix(0, 0).UTC(), time.UTC)
	var m Machine
	iv := Interval(15 * time.Second)
	if iv != 5*time.Second {
		t.Fatalf("interval %v", iv)
	}
	step := func(ok, usable bool) Event {
		t.Helper()
		if !m.Due(clk.Mono()) {
			t.Fatal("check not due")
		}
		ev := m.Observe(clk.Mono(), iv, ok, usable)
		if m.Due(clk.Mono()) {
			t.Fatal("due again at once")
		}
		clk.Advance(iv)
		return ev
	}
	for i, c := range []struct {
		ok, usable bool
		want       Event
		health     string
	}{
		{false, true, EventNone, HealthFailing},
		{false, true, EventNone, HealthFailing},
		{true, true, EventNone, HealthOK}, // a good check breaks the run
		{false, false, EventNone, HealthFailing},
		{false, false, EventNone, HealthFailing},
		{false, false, EventNone, HealthFailing}, // 3 failed, but the backup is not usable
		{false, true, EventFailover, HealthFailing},
		{false, true, EventNone, HealthFailing},
		{true, true, EventNone, HealthOK},
		{true, true, EventNone, HealthOK},
		{false, true, EventNone, HealthFailing}, // the way back starts again
		{true, true, EventNone, HealthOK},
		{true, true, EventNone, HealthOK},
		{true, true, EventRestore, HealthOK},
		{true, true, EventNone, HealthOK},
	} {
		if got := step(c.ok, c.usable); got != c.want || m.Health() != c.health {
			t.Errorf("check %d: event %v health %s, want %v %s", i, got, m.Health(), c.want, c.health)
		}
		if i == 6 && (!m.OnBackup() || m.Since().IsZero()) {
			t.Errorf("after the failover: on backup %v", m.OnBackup())
		}
	}
	if m.OnBackup() {
		t.Error("still on the backup")
	}
}

func TestMachineResumeAndReset(t *testing.T) {
	clk := fake.New(time.Unix(0, 0).UTC(), time.UTC)
	var m Machine
	m.Resume(clk.Mono())
	if !m.OnBackup() || m.Health() != HealthUnknown {
		t.Fatalf("resume: %v %s", m.OnBackup(), m.Health())
	}
	m.Reset()
	if m.OnBackup() || !m.Due(clk.Mono()) {
		t.Error("reset kept the state")
	}
	if Interval(time.Second) != MinInterval {
		t.Error("interval below the minimum")
	}
}
