package icmp

import (
	"net/netip"
	"syscall"
	"testing"
	"time"

	"nmb/internal/probe/echo"
	fakeclock "nmb/internal/testbed/clock"
)

var dst = netip.MustParseAddr("192.0.2.1")

func request(t *testing.T, seq uint16) []byte {
	t.Helper()
	b, err := echo.Build(make([]byte, echo.MsgLen), echo.V4, seq, echo.Token{Nonce: 1, Gen: 2, Counter: uint32(seq)}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func drain(r *Responder) []echo.Reply {
	var out []echo.Reply
	for {
		select {
		case p := <-r.Packets():
			if rep, err := echo.Parse(p.Head[:min(p.N, len(p.Head))], echo.V4); err == nil && !p.Trunc && p.From == dst {
				out = append(out, rep)
			}
		default:
			return out
		}
	}
}

// F-06 5.5.5: loss by an exact pattern, delay on the fake clock (nothing before it is due, the
// reply at it with the fake's wall time as kernel stamp), duplicates, and a send error.
func TestEchoLossPatternDelayDuplicate(t *testing.T) {
	clk := fakeclock.New(time.Date(2025, 11, 11, 12, 0, 0, 0, time.UTC), time.UTC)
	r := New(clk, echo.V4, 16, func(n int, _ netip.Addr) Behaviour {
		switch n {
		case 1:
			return Behaviour{Lose: true}
		case 2:
			return Behaviour{Delay: 10 * time.Millisecond, Duplicate: 1}
		case 3:
			return Behaviour{SendErr: syscall.ENETUNREACH}
		}
		return Behaviour{Delay: 20 * time.Millisecond}
	})
	for seq := uint16(0); seq < 4; seq++ {
		err := r.Send(request(t, seq), dst)
		if (seq == 3) != (err != nil) {
			t.Fatalf("send %d: %v", seq, err)
		}
	}
	clk.Advance(9 * time.Millisecond)
	if r.Deliver() != 0 {
		t.Fatal("a reply before its delay")
	}
	clk.Advance(11 * time.Millisecond) // 20 ms: request 0 and both copies of request 2
	r.Deliver()
	if got := drain(r); len(got) != 3 || got[0].Seq != 2 || got[1].Seq != 0 || got[2].Seq != 2 {
		t.Fatalf("replies %+v", got)
	}
	if len(r.Requests()) != 3 {
		t.Fatalf("%d requests recorded, want 3 (the refused one is not)", len(r.Requests()))
	}
}

// F-06 5.5.5: the replies that must not count: wrong sequence, wrong token, another source,
// cut, and ICMP errors (TTL exceeded from a hop) are delivered but are no reply to the request.
func TestEchoWrongIdentifierAndErrors(t *testing.T) {
	clk := fakeclock.New(time.Date(2025, 11, 11, 12, 0, 0, 0, time.UTC), time.UTC)
	hop := netip.MustParseAddr("203.0.113.9")
	behs := []Behaviour{{WrongSeq: true}, {WrongToken: true}, {WrongSource: true}, {Truncate: true}, {TTLExceeded: true, Hop: hop},
		{Unreachable: true}}
	r := New(clk, echo.V4, 16, func(n int, _ netip.Addr) Behaviour { return behs[n] })
	for seq := range behs {
		if err := r.Send(request(t, uint16(seq)), dst); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.Deliver(); n != len(behs) {
		t.Fatalf("%d delivered", n)
	}
	for {
		select {
		case p := <-r.Packets():
			rep, err := echo.Parse(p.Head[:min(p.N, len(p.Head))], echo.V4)
			wrongSeq := err == nil && rep.Seq != uint16(rep.Token.Counter) // #nosec G115 -- the counter of a test request below 6
			if err == nil && !p.Trunc && p.From == dst && !wrongSeq && rep.Token.Nonce == 1 {
				t.Fatalf("a reply that answers its request: %+v from %v", rep, p.From)
			}
		default:
			return
		}
	}
}
