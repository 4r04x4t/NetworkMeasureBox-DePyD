package engine

import (
	"fmt"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"nmb/internal/probe/minute"
	"nmb/internal/probe/sock"
	fakeicmp "nmb/internal/testbed/fakes/icmp"
)

const interval = 500 * time.Millisecond

// T-M01-12, T-M01-13 (500 ms), T-M01-14: two targets at 500 ms, every reply after 20 ms: each
// full minute has 120 requests per target, none lost, min = avg = max = p95 = 20 ms (the
// kernel stamp: no reader delay in the fake), jitter 0; the first minute is finished at its
// end + 1.6 s and not before.
func TestFullMinutes(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA, targetB}, interval, always(20*time.Millisecond))
	b.run(time.Minute + 1500*time.Millisecond)
	if len(b.out) != 0 {
		t.Fatalf("a minute finished before its end + 1.6 s: %+v", b.out)
	}
	b.run(3 * time.Minute)
	for i := 0; i < 2; i++ {
		ms := b.minutesOf(i)
		if len(ms) != 3 {
			t.Fatalf("target %d: %d minutes", i, len(ms))
		}
		for k, s := range ms {
			want := minute.Summary{Minute: start.Unix()/60 + int64(k), Target: i, Sent: 120, HasRTT: true, Min: 20000, Avg: 20000,
				Max: 20000, P95: 20000, HasJitter: true, HasRFC3550: true}
			if s != want {
				t.Errorf("target %d minute %d: %+v, want %+v", i, k, s, want)
			}
		}
	}
	snap := b.e.Stats().Snapshot()
	if snap.RTTKernel == 0 || snap.RTTMono != 0 || snap.Foreign+snap.Late+snap.Duplicate+snap.TicksSkipped != 0 {
		t.Fatalf("counters %+v", snap)
	}
}

// T-M01-12 (KF-0361): a request sent at :59.5 whose reply takes 1.2 s is in the minute of its
// send, with its round trip; the minute of the reply does not get it.
func TestSampleStampedWithSendTime(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, func(n int, _ netip.Addr) fakeicmp.Behaviour {
		if n == 119 { // sent at 12:00:59.5
			return fakeicmp.Behaviour{Delay: 1200 * time.Millisecond}
		}
		return fakeicmp.Behaviour{Delay: 10 * time.Millisecond}
	})
	b.run(2*time.Minute + 2*time.Second)
	ms := b.minutesOf(0)
	if len(ms) != 2 || ms[0].Sent != 120 || ms[0].Lost != 0 || ms[0].Max != 1200000 || ms[1].Sent != 120 || ms[1].Max != 10000 {
		t.Fatalf("%+v", ms)
	}
}

// T-M01-28 (KF-0222): a duplicate reply gives one sample and is counted; a reply after the
// 1.5 s timeout leaves the request lost and is counted late; replies with a wrong sequence,
// a wrong token, from another source, cut (MSG_TRUNC), and ICMP errors instead of a reply are
// foreign and the requests lost.
func TestRepliesThatDoNotCount(t *testing.T) {
	hop := netip.MustParseAddr("203.0.113.9")
	cases := []struct {
		name  string
		beh   fakeicmp.Behaviour
		lost  int
		count func(s statsView) uint64
	}{
		{"duplicate", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, Duplicate: 2}, 0, func(s statsView) uint64 { return s.Duplicate }},
		{"late", fakeicmp.Behaviour{Delay: 1600 * time.Millisecond}, 1, func(s statsView) uint64 { return s.Late }},
		{"wrong-seq", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, WrongSeq: true}, 1, foreign},
		{"wrong-token", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, WrongToken: true}, 1, foreign},
		{"wrong-source", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, WrongSource: true}, 1, foreign},
		{"truncated", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, Truncate: true}, 1, foreign},
		{"unreachable", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, Unreachable: true}, 1, foreign},
		{"ttl-exceeded", fakeicmp.Behaviour{Delay: 5 * time.Millisecond, TTLExceeded: true, Hop: hop}, 1, foreign},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newBed(t, []netip.Addr{targetA}, interval, onlyAt(10, c.beh, fakeicmp.Behaviour{Delay: 5 * time.Millisecond}))
			b.run(time.Minute + 2*time.Second)
			ms := b.minutesOf(0)
			if len(ms) != 1 || ms[0].Sent != 120 || ms[0].Lost != c.lost {
				t.Fatalf("%+v, want 120 sent, %d lost", ms, c.lost)
			}
			if got := c.count(statsView(b.e.Stats().Snapshot())); got == 0 {
				t.Fatalf("not counted: %+v", b.e.Stats().Snapshot())
			}
		})
	}
}

type statsView Snapshot

func foreign(s statsView) uint64 { return s.Foreign }

// T-M01-28 (KF-0052, KF-0253): the wall clock steps 1 h back, or 3 h forward, between a send
// and its reply: the round trip is the fake delay from the monotonic clock, never the step.
func TestWallStepBetweenSendAndReply(t *testing.T) {
	for _, step := range []time.Duration{-time.Hour, 3 * time.Hour} {
		t.Run(fmt.Sprint(step), func(t *testing.T) {
			b := newBed(t, []netip.Addr{targetA}, interval, always(30*time.Millisecond))
			b.run(10 * time.Second)
			before := b.e.Stats().Snapshot().RTTMono
			b.run(10 * time.Millisecond) // the request of the tick at 10 s is out, its reply due at 10.03 s
			b.clk.StepWall(step)
			b.run(25 * time.Millisecond)
			snap := b.e.Stats().Snapshot()
			if snap.RTTMono != before+1 || snap.Targets[0].LastRTTUs != 30000 {
				t.Fatalf("after a step of %v: mono %d -> %d, last %d µs", step, before, snap.RTTMono, snap.Targets[0].LastRTTUs)
			}
		})
	}
}

// T-M01-05 (REQ-RM-1144, REQ-CL-0223, KF-0025) and T-M01-23 (REQ-TS-0075): a send the network
// refuses is a lost sample of that tick at once, counted as lost_unsendable, with its errno code
// in the reading; a send the probe or the box fails is no sample, counted as not measured.
func TestSendErrors(t *testing.T) {
	for _, c := range []struct {
		err  syscall.Errno
		lost bool
	}{{syscall.ENETUNREACH, true}, {syscall.EHOSTUNREACH, true}, {syscall.ENETDOWN, true}, {syscall.EHOSTDOWN, true},
		{syscall.ENODEV, true}, {syscall.EADDRNOTAVAIL, true}, {syscall.EPERM, false}, {syscall.EACCES, false},
		{syscall.EINVAL, false}, {syscall.EMSGSIZE, false}, {syscall.ENOBUFS, false}, {syscall.EAGAIN, false}, {syscall.ENOMEM, false}} {
		t.Run(c.err.Error(), func(t *testing.T) {
			b := newBed(t, []netip.Addr{targetA}, interval, everyOther(fakeicmp.Behaviour{SendErr: c.err}, fakeicmp.Behaviour{Delay: time.Millisecond}))
			b.run(time.Minute + 2*time.Second)
			ms := b.minutesOf(0)
			snap := b.e.Stats().Snapshot()
			tr := snap.Targets[0]
			switch {
			case len(ms) != 1 || snap.SendError != errnoCode(c.err):
				t.Fatalf("minutes %+v, send error %q", ms, snap.SendError)
			case c.lost && (ms[0].Sent != 120 || ms[0].Lost != 60 || ms[0].LostUnsendable != 60 || ms[0].LostTimeout != 0 || tr.LostUnsendable < 60):
				t.Fatalf("unsendable: %+v %+v", ms[0], tr)
			case !c.lost && (ms[0].Sent != 60 || ms[0].Lost != 0 || ms[0].NotMeasured != 60 || tr.NotMeasured < 60):
				t.Fatalf("not measured: %+v %+v", ms[0], tr)
			}
		})
	}
}

// Device test 6 (the TP-Link without a WAN route): every send fails with ENETUNREACH. The minute
// is 120 sent, 120 lost (KF-0025), and every loss unsendable: it reads as "nothing left the box".
func TestMinuteOfOnlyUnsendable(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, func(int, netip.Addr) fakeicmp.Behaviour {
		return fakeicmp.Behaviour{SendErr: syscall.ENETUNREACH}
	})
	b.run(time.Minute + 2*time.Second)
	ms := b.minutesOf(0)
	if len(ms) != 1 || ms[0].Sent != 120 || ms[0].Lost != 120 || ms[0].LostUnsendable != 120 || ms[0].LostTimeout != 0 || ms[0].HasRTT {
		t.Fatalf("%+v", ms)
	}
	if got := string(minute.AppendLine(nil, ms[0], targetA)); got != "1762862400 192.0.2.1 120 120 0 120 0 0 - - - - - -\n" {
		t.Fatalf("line %q", got)
	}
}

// T-M01-23, T-M01-02 (REQ-TS-0075, O-F04-378): no socket (the group range refuses it) means no
// samples at all, never lost ones, the reason in the reading, and a new try ReopenEvery later.
func TestNoSocketNoSamples(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(time.Millisecond))
	// the bed opened at start; make that a refusal and start again
	b.openErr = fmt.Errorf("x: %w", sock.ErrNotPermitted)
	b.e.fams[0].conn, b.e.fams[0].packets = nil, nil
	b.e.start()
	b.run(3*time.Minute + 2*time.Second)
	snap := b.e.Stats().Snapshot()
	if len(b.out) != 0 || snap.Targets[0].Sent != 0 || snap.Targets[0].NotMeasured == 0 || snap.Sockets[0].Reason != ReasonNotPermitted {
		t.Fatalf("minutes %+v, reading %+v", b.out, snap)
	}
	if b.opens != 5 { // the bed's first open, the refused start, then one try a minute
		t.Fatalf("%d opens", b.opens)
	}
	b.openErr = nil
	b.run(time.Minute + 2*time.Second)
	if s := b.e.Stats().Snapshot(); !s.Sockets[0].Open || s.Targets[0].Sent == 0 {
		t.Fatalf("not open again: %+v", s.Sockets[0])
	}
}

// T-M01-01 (NF-M01-7): ticks are fixed-rate on the monotonic clock (each send at t0 + k x
// interval, whatever the replies do); a tick more than one interval late is skipped and
// counted, never sent in a burst.
func TestFixedRateAndSkippedTicks(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(7*time.Millisecond))
	t0 := b.clk.Mono()
	b.run(10 * time.Second)
	for k, s := range b.r.Sent {
		if got := s.Mono.Sub(t0); got != time.Duration(k)*interval {
			t.Fatalf("send %d at %v, want %v", k, got, time.Duration(k)*interval)
		}
	}
	n := len(b.r.Sent)
	b.clk.Advance(5 * time.Second) // the process was stopped
	b.run(time.Millisecond)
	if got := len(b.r.Sent) - n; got != 1 {
		t.Fatalf("%d requests after the pause, want 1", got)
	}
	if s := b.e.Stats().Snapshot(); s.TicksSkipped != 9 {
		t.Fatalf("ticks skipped %d, want 9", s.TicksSkipped)
	}
}

// T-M01-13 (brief 3.3.1 †): refused target classes never reach the engine.
func TestRefusedTargetClasses(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, always(0))
	d := b.e.deps
	// built from their bytes: these are the classes, not addresses anything is sent to
	refused := []netip.Addr{netip.IPv4Unspecified(), netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.AddrFrom4([4]byte{224, 0, 0, 1}),
		netip.AddrFrom4([4]byte{255, 255, 255, 255}), netip.AddrFrom4([4]byte{169, 254, 1, 1}), netip.IPv6Unspecified(),
		netip.IPv6Loopback(), netip.IPv6LinkLocalAllNodes(), netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}),
		netip.AddrFrom16([16]byte{10: 0xff, 11: 0xff, 12: 127, 15: 1})}
	for _, a := range refused {
		if _, err := New(Config{Targets: []netip.Addr{a}, Interval: interval}, d); err == nil {
			t.Errorf("%s accepted", a)
		}
	}
	if _, err := New(Config{Targets: []netip.Addr{targetA, netip.MustParseAddr("2001:db8::1")}, Interval: interval}, d); err != nil {
		t.Errorf("a documentation IPv4 and IPv6 target refused: %v", err)
	}
	if _, err := New(Config{Targets: []netip.Addr{targetA}, Interval: interval}, Deps{Clock: b.clk}); err == nil {
		t.Error("missing dependencies accepted")
	}
	for _, c := range []Config{{Targets: []netip.Addr{targetA}, Interval: 9 * time.Millisecond},
		{Targets: []netip.Addr{targetA}, Interval: 61 * time.Second}, {Interval: interval},
		{Targets: make([]netip.Addr, MaxTargets+1), Interval: interval}, {Targets: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, Interval: interval}} {
		if _, err := New(c, d); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}

// Loss by a pattern (every fifth request) and reorder by alternating delays: the minute counts
// what was lost and its jitter follows the send order, not the arrival order.
func TestLossPatternAndReorder(t *testing.T) {
	b := newBed(t, []netip.Addr{targetA}, interval, func(n int, _ netip.Addr) fakeicmp.Behaviour {
		if n%5 == 4 {
			return fakeicmp.Behaviour{Lose: true}
		}
		d := 10 * time.Millisecond
		if n%2 == 0 {
			d = 600 * time.Millisecond // arrives after the next request's reply
		}
		return fakeicmp.Behaviour{Delay: d}
	})
	b.run(time.Minute + 2*time.Second)
	ms := b.minutesOf(0)
	if len(ms) != 1 || ms[0].Sent != 120 || ms[0].Lost != 24 || ms[0].Min != 10000 || ms[0].Max != 600000 {
		t.Fatalf("%+v", ms)
	}
	// in send order the answered round trips alternate 600, 10 ms except around each loss
	if !ms[0].HasJitter || ms[0].Jitter < 400000 {
		t.Fatalf("jitter %d µs: not computed in send order", ms[0].Jitter)
	}
}

// onlyAt behaves as beh for request n and as other for every other request.
func onlyAt(n int, beh, other fakeicmp.Behaviour) fakeicmp.Script {
	return func(k int, _ netip.Addr) fakeicmp.Behaviour {
		if k == n {
			return beh
		}
		return other
	}
}

// everyOther behaves as odd for the odd requests and as even for the others.
func everyOther(odd, even fakeicmp.Behaviour) fakeicmp.Script {
	return func(k int, _ netip.Addr) fakeicmp.Behaviour {
		if k%2 == 1 {
			return odd
		}
		return even
	}
}
