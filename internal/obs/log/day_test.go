package log

import (
	"os"
	"testing"
	"time"

	fake "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/tier"
)

// T-C03-41 (REQ-RM-1448, REQ-TS-0303, REQ-RE-0185, KF-0258, KF-0212, REQ-CL-0388; O-F04-363): a
// simulated day of a component at debug with warnings every round, six bursts of ten clean
// restarts and a crash loop: the writes to PERSIST stay within brief 5.6 (the timer at most 96 a
// day, clean stops at most 6 an hour, crashes at most one per 10 minutes) and nothing is written
// on the boot partition. The figures are in the notes.
// dayRound is one 15-minute round of a busy component: warnings and debug detail.
func dayRound(l *Logger, round int) {
	for i := range 3 {
		l.Warn("round", "a warning of the round", Int("round", int64(round)), Int("i", int64(i)))
	}
	for i := range 50 {
		l.Debug("detail", "debug detail", Int("i", int64(i)))
	}
}

// restartBurst is ten clean restarts a minute apart, each with a warning.
func restartBurst(clk *fake.FakeClock, proc func() (*Core, *Logger), done func(*Logger)) {
	for range 10 {
		c, l := proc()
		l.Warn("restart", "before a clean stop")
		c.Close()
		done(l)
		clk.Advance(time.Minute)
	}
}

func TestSimulatedDayFlashBudget(t *testing.T) {
	// One hang guard for the whole simulated day: its 96 rounds and 80 processes take over a
	// minute under QEMU user mode on the PC (the guard fails a hung test only, never a result).
	w := &bed{t: t, ctx: tier.RealDeadline(t, 5*time.Minute)}
	f := compFolders(t, "netd")
	clk := fake.New(testStart, nil)
	var ops, written int64
	proc := func() (*Core, *Logger) {
		c, l := tailProc(t, clk, f, CompNetd(), 12)
		if _, err := l.SetLevel(LevelDebug, TTLMax, "owner"); err != nil {
			t.Fatal(err)
		}
		return c, l
	}
	done := func(l *Logger) {
		ops += l.st.tail.ops.Load()
		written += l.st.tail.written.Load()
	}
	c, l := proc()
	var ticks int64 // timer rounds of the current process
	for round := range 96 {
		dayRound(l, round)
		clk.Advance(TailEvery)
		ticks++
		waitTail(w, l, ticks)
		if round%16 == 15 { // every 4 hours: ten clean restarts, a minute apart
			c.Close()
			done(l)
			restartBurst(clk, proc, done)
			c, l = proc()
			ticks = 0
		}
	}
	for range 20 { // a crash loop, one a minute
		c.CrashFlush()
		done(l)
		c.Close()
		c, l = proc()
		l.Crit("crash", "before a crash", nil)
		clk.Advance(time.Minute)
	}
	c.Close()
	done(l)
	checkDayBudget(t, f, ops, written)
}

// checkDayBudget checks the PERSIST write count of a simulated day and that nothing went to boot.
func checkDayBudget(t *testing.T, f folders, ops, written int64) {
	t.Helper()
	limit := int64(96 + 6*6 + 2 + 8) // timer, clean stops, crashes, generation changes
	if ops > limit {
		t.Errorf("%d writes to PERSIST in a simulated day, more than %d", ops, limit)
	}
	t.Logf("simulated day: %d writes, %d bytes to PERSIST", ops, written)
	boot, _ := f.paths.Dir(host.RootBoot)
	if ents, _ := os.ReadDir(boot); len(ents) != 0 {
		t.Errorf("the boot partition holds %d entries", len(ents))
	}
}
