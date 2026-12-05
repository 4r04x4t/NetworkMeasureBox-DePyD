package routerd

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/outage"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
	"nmb/internal/testbed/tier"
)

// The outage engine in the daemon (package M-02a): the probe bed with a line that can be
// switched between "no route" (every send ENETUNREACH), "lost" and "answers".

const (
	lineAnswers int32 = iota
	lineNoRoute
	lineLost
	// lineSlowAnswer (the verifier's script of round 2): timeouts until 14.0 s after the start,
	// the request of 14.5 s answered after 1.2 s, no route from 15.0 to 17.5 s, then answers.
	lineSlowAnswer
	// lineRefusedLocally: every send is refused by the router itself (EPERM, a local nft output
	// drop; owner decision 2026-11-28, KF-0510): line loss like no route.
	lineRefusedLocally
)

// lostReply is a reply that comes after the echo timeout: the request is lost by timeout, and
// the probe bed's wait (which counts replies still to come) does not hang as it does on a
// request that never gets one.
const lostReply = 1700 * time.Millisecond

type outageBed struct {
	*probeBed
	line atomic.Int32
	// began is the clock at the start of the running daemon's engine.
	began clock.Mono
	// extraTimers: the timers on the clock beside the loop's and the engine's (the schedule's).
	extraTimers int
	// loose: the clock moves without the wait for exactly those timers (a speed test in flight
	// has timers of its own); a round of the probe may then be a little late.
	loose bool
}

// newOutageBed starts with the given line; stick says whether the data stick is mounted.
func newOutageBed(t *testing.T, line int32, stick bool) *outageBed {
	t.Helper()
	b := &outageBed{}
	b.line.Store(line)
	b.probeBed = newProbeBed(t, b.script)
	if stick {
		if err := os.Mkdir(b.data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	b.cfg.Outage = OutageConfig{StickRule: statefile.FileRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o600},
		Stick: func() (*statefile.Dir, error) {
			if _, err := os.Stat(b.data); err != nil {
				return nil, speedstore.ErrNotMounted
			}
			return statefile.OpenRoot("DATA", b.data, statefile.DirRule{UID: b.uid, GID: statefile.AnyGroup, Mode: 0o700})
		}}
	return b
}

func (b *outageBed) script(int, netip.Addr) fakeicmp.Behaviour {
	switch b.line.Load() {
	case lineNoRoute:
		return fakeicmp.Behaviour{SendErr: syscall.ENETUNREACH}
	case lineRefusedLocally:
		return fakeicmp.Behaviour{SendErr: syscall.EPERM}
	case lineLost:
		return fakeicmp.Behaviour{Delay: lostReply}
	case lineSlowAnswer:
		switch at := b.clk.Mono().Sub(b.began); {
		case at < 14250*time.Millisecond:
			return fakeicmp.Behaviour{Delay: lostReply}
		case at < 14750*time.Millisecond:
			return fakeicmp.Behaviour{Delay: 1200 * time.Millisecond}
		case at < 18*time.Second:
			return fakeicmp.Behaviour{SendErr: syscall.ENETUNREACH}
		}
	}
	return fakeicmp.Behaviour{Delay: 10 * time.Millisecond}
}

// begin starts the daemon and waits for the engine's first round, sent at the present time.
func (b *outageBed) begin() <-chan int {
	b.t.Helper()
	b.began = b.clk.Mono()
	done := b.startProbe()
	b.ticked()
	return done
}

// again starts the daemon once more on the same folders (a restart of nmbd in the same boot).
func (b *outageBed) again() <-chan int {
	b.t.Helper()
	b.out.reset()
	b.r = fakeicmp.New(b.clk, echo.V4, 256, b.script)
	return b.begin()
}

// ticked waits until the engine has sent every round that is due. The probe bed's own wait
// counts the clock's timers, which a status call's timers satisfy too; an engine that falls a
// round behind skips ticks, and the outage engine takes that for a gap.
func (b *outageBed) ticked() {
	b.t.Helper()
	need := uint64(len(b.cfg.Targets)) * uint64(b.clk.Mono().Sub(b.began)/b.cfg.Interval+1) // #nosec G115 -- a count of rounds
	for b.sent() < need {
		select {
		case <-b.deadline():
			b.t.Fatalf("the engine sent %d of %d requests (stdout %s)", b.sent(), need, b.out.String())
		default:
		}
		// The engine's timer is armed and the round is not sent: it armed the timer late (it was
		// handling a reply when the clock moved, which the timer count cannot show). The clock
		// goes on by a millisecond until that timer fires; the round is then that much late.
		// (the schedule's timer, when the bed has one, is not the engine's: it is counted off)
		if b.clk.Pending() >= 2+b.extraTimers && b.sent() < need {
			b.clk.Advance(time.Millisecond)
		}
		runtime.Gosched()
	}
}

// run moves the clock by d in steps of 250 ms (half the probe's interval: every round is sent at
// its own instant, and the emulated runs stay short), waiting for the engine after each.
func (b *outageBed) run(d time.Duration) { b.t.Helper(); b.steps(d, 250*time.Millisecond) }

func (b *outageBed) steps(d, step time.Duration) {
	b.t.Helper()
	// A status call leaves its connection's timers on the clock until the server has closed it.
	// While they are there the probe bed's wait for "two timers" (the loop's ticker and the
	// engine's) does not see whether the engine has armed its own; a clock moved before that
	// makes the engine's next round late. So: only those two, before the clock moves.
	for !b.loose && b.clk.Pending() != 2+b.extraTimers {
		select {
		case <-b.deadline():
			b.t.Fatalf("%d timers on the clock, want the loop's and the engine's", b.clk.Pending())
		default:
			runtime.Gosched()
		}
	}
	for done := time.Duration(0); done < d; done += step {
		b.clk.Advance(step)
		b.ticked()
		b.settle()
		b.r.Deliver()
		b.settle()
	}
}

// sent is the due requests the engine has handled at their send.
func (b *outageBed) sent() uint64 {
	var n uint64
	for _, t := range b.e.Stats().Snapshot().Targets {
		n += t.Sent + t.NotMeasured
	}
	return n
}

// event waits for the n-th log line of the event and returns its values.
func (b *outageBed) event(name string, n int) map[string]any {
	b.t.Helper()
	b.waitCount(`"event":"`+name+`"`, n)
	var found map[string]any
	seen := 0
	for _, line := range b.lines() {
		if line["event"] == name {
			if seen++; seen == n {
				found = line
			}
		}
	}
	if found == nil {
		b.t.Fatalf("no line %s #%d", name, n)
	}
	return found
}

// outages runs "nmbd --outages" against the bed.
func (b *outageBed) outages() (code int, rows []map[string]any, errOut string) {
	b.t.Helper()
	var o bytes.Buffer
	e := &syncBuf{}
	done := make(chan int, 1)
	go func() {
		done <- resultsBody(ResultsDeps{Clock: b.clk, Folder: b.folder(), Out: &o, Stderr: e, Outages: true})
	}()
	select {
	case code = <-done:
	case <-tier.RealDeadline(b.t, waitLimit).Done():
		b.t.Fatal("the outages client did not return")
	}
	for _, line := range strings.Split(strings.TrimSuffix(o.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			b.t.Fatalf("line %q: %v", line, err)
		}
		rows = append(rows, row)
	}
	return code, rows, e.String()
}

// state reads the state file on the stick.
func (b *outageBed) state() outage.State {
	b.t.Helper()
	s, err := outage.ParseState(readFile(b.t, filepath.Join(b.data, outage.StateName)))
	if err != nil {
		b.t.Fatal(err)
	}
	return s
}

func num(v any) int64 { f, _ := v.(float64); return int64(f) }

// wantValues fails the test for every key of want that got does not hold with that value: a
// whole number for a number, nil for a key that must be absent.
func wantValues(t *testing.T, what string, got, want map[string]any) {
	t.Helper()
	for k, w := range want {
		g := got[k]
		if f, ok := g.(float64); ok {
			g = int64(f)
		}
		if n, ok := w.(int); ok {
			w = int64(n)
		}
		if g != w {
			t.Errorf("%s: %s is %v, want %v (all of it: %v)", what, k, got[k], w, got)
		}
	}
}

// details waits until the record's line state is line and gives the record's details.
func (b *outageBed) details(line string) map[string]any {
	b.t.Helper()
	var d map[string]any
	b.eventually("the record shows the line "+line, func() bool {
		d = b.record().details()
		return d["line"] == line
	})
	return d
}

// listFile waits until the stick's list file of 2026-11 holds every one of parts.
func (b *outageBed) listFile(parts ...string) string {
	b.t.Helper()
	var text string
	b.eventually("the list file holds "+strings.Join(parts, " and "), func() bool {
		data, _ := os.ReadFile(filepath.Join(b.data, "outages-202611.txt")) // #nosec G304 -- the test's folder
		text = string(data)
		for _, p := range parts {
			if !strings.Contains(text, p) {
				return false
			}
		}
		return true
	})
	return text
}

// stopOK stops the daemon and wants a clean exit.
func (b *outageBed) stopOK(done <-chan int) {
	b.t.Helper()
	if code := b.stopProbe(done); code != ExitOK {
		b.t.Fatalf("exit %d", code)
	}
}
