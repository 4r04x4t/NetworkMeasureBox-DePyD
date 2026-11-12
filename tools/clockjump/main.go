// Command clockjump is the development PC's clock-jump check (brief F-06 5.1.5, REQ-DV-0008):
// it samples the wall clock and the monotonic clock every 10 ms for 30 s of monotonic time,
// measured from a start reading that never changes, counts the samples in which the two clocks
// moved apart by more than 0.5 s, prints "clock jumps in 30 s: N" and exits 1 when N > 0.
//
// The check documented for the Python version moves its end reference on every pass and never
// ends (the F-03 entry proposed in brief F-06 10.3); this one ends after 30 s.
//
// Reading the real clocks is the purpose of this tool: it is an allowed place of hermeticcheck.
package main

import (
	"fmt"
	"io"
	"os"
	"time"
)

// The check's parameters (5.1.5).
const (
	checkFor  = 30 * time.Second
	every     = 10 * time.Millisecond
	threshold = 500 * time.Millisecond
)

// clocks are the readings the check takes; the real ones read the machine, a test's are fake.
type clocks interface {
	Wall() time.Time
	Mono() time.Duration // monotonic time since the check started
	Sleep(time.Duration)
}

// realClocks reads the machine's clocks.
type realClocks struct{ start time.Time }

func (r realClocks) Wall() time.Time                           { return time.Now().Round(0) } // Round(0) drops the monotonic reading
func (r realClocks) Mono() time.Duration                       { return time.Since(r.start) }
func (r realClocks) Sleep(d time.Duration)                     { time.Sleep(d) }
func newRealClocks() realClocks                                { return realClocks{start: time.Now()} }
func abs(d time.Duration) time.Duration                        { return max(d, -d) }
func moved(w, pw time.Time, m, pm time.Duration) time.Duration { return abs(w.Sub(pw) - (m - pm)) }

// count runs the check: the end is fixed from the first reading and never moved.
func count(c clocks, total time.Duration) int {
	pw, pm := c.Wall(), c.Mono()
	end := pm + total
	jumps := 0
	for c.Mono() < end {
		c.Sleep(every)
		w, m := c.Wall(), c.Mono()
		if moved(w, pw, m, pm) > threshold {
			jumps++
		}
		pw, pm = w, m
	}
	return jumps
}

func run(c clocks, out io.Writer) int {
	n := count(c, checkFor)
	fmt.Fprintf(out, "clock jumps in 30 s: %d\n", n)
	if n > 0 {
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: clockjump (no arguments)")
		os.Exit(2)
	}
	os.Exit(run(newRealClocks(), os.Stdout))
}
