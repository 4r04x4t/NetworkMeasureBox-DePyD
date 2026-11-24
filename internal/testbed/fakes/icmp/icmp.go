// Package icmp is the ICMP echo fake of the test bed in its datagram-socket form (brief F-06
// 5.5.5; brief M-01 8.3): an in-memory responder that stands where the probe's echo socket
// stands (it implements the probe engine's Conn) and answers each echo request by a script, on
// the FakeClock: loss (a pattern), delay, duplicate, reorder (by different delays), wrong
// identifier token or sequence, a reply from another source, a truncated reply (MSG_TRUNC), TTL
// exceeded from a hop, destination unreachable, a send error per errno, and the kernel receive
// timestamp from the fake's wall clock (or none).
//
// It runs no goroutine: the test moves the clock and calls Deliver, which puts every reply that
// is due into the packet channel in the order of its due time, so a run is the same every time.
package icmp

import (
	"encoding/binary"
	"net/netip"
	"sort"
	"sync"
	"time"

	fakeclock "nmb/internal/testbed/clock"

	nmbclock "nmb/internal/clock"
	"nmb/internal/probe/echo"
	"nmb/internal/probe/sock"
)

// Behaviour is what the responder does with one request.
type Behaviour struct {
	Lose      bool
	Delay     time.Duration
	Duplicate int // extra copies of the reply, each Delay after the one before
	// The reply is changed so that it does not answer the request.
	WrongSeq, WrongToken, WrongSource, Truncate bool
	// WrongCounter changes only the request counter of the token (sequence, nonce and
	// generation stay right).
	WrongCounter bool
	// An ICMP error instead of the reply (from Hop when it is valid, else from the target).
	Unreachable, TTLExceeded bool
	Hop                      netip.Addr
	// NoKernelStamp: the reply comes without a receive timestamp.
	NoKernelStamp bool
	// SendErr is returned by Send; nothing is answered.
	SendErr error
}

// Script decides the behaviour of request n (0, 1, ...: every call of Send, failed ones too) to dst.
type Script func(n int, dst netip.Addr) Behaviour

// Sent is one request the responder saw.
type Sent struct {
	Dst    netip.Addr
	Seq    uint16
	Token  echo.Token
	Mono   nmbclock.Mono
	WallNs int64
}

type scheduled struct {
	due  nmbclock.Mono
	n    int // order of scheduling, to keep equal due times stable
	p    sock.Packet
	wall bool // stamp the kernel time at delivery
}

// Responder is the fake socket. Its methods may be called from several goroutines (the engine's
// Run sends while the test delivers).
type Responder struct {
	mu     sync.Mutex
	clk    *fakeclock.FakeClock
	script Script
	fam    echo.Family
	ident  uint16
	ch     chan sock.Packet
	queue  []scheduled
	order  int
	tries  int
	Sent   []Sent
	closed bool
}

// New makes a responder for fam with a packet channel of room packets.
func New(clk *fakeclock.FakeClock, fam echo.Family, room int, script Script) *Responder {
	return &Responder{clk: clk, script: script, fam: fam, ident: 0x4e4d, ch: make(chan sock.Packet, room)}
}

// Send takes one request.
func (r *Responder) Send(b []byte, dst netip.Addr) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.tries
	r.tries++
	beh := r.script(n, dst)
	if beh.SendErr != nil {
		return beh.SendErr
	}
	req, err := echo.Parse(asReply(b, r.fam), r.fam)
	if err != nil {
		return err
	}
	r.Sent = append(r.Sent, Sent{Dst: dst, Seq: req.Seq, Token: req.Token, Mono: r.clk.Mono(), WallNs: r.clk.Wall().UnixNano()})
	if beh.Lose {
		return nil
	}
	reply := r.reply(b, dst, beh)
	due := r.clk.Mono().Add(beh.Delay - r.lag(b))
	for i := 0; i <= beh.Duplicate; i++ {
		r.queue = append(r.queue, scheduled{due: due, n: r.order, p: reply, wall: !beh.NoKernelStamp})
		r.order++
		due = due.Add(beh.Delay)
	}
	return nil
}

// lag is how long ago the request says it was sent (its payload's send wall time, brief M-01
// 3.4.2): a sender that read the clock, was held up while the test moved the clock, and sent
// later gets its reply Delay after the time it read, as on a real link. 0 for a request without
// that time or one stamped in the future.
func (r *Responder) lag(b []byte) time.Duration {
	if len(b) < echo.HeaderLen+24 {
		return 0
	}
	sent := int64(binary.BigEndian.Uint64(b[echo.HeaderLen+16:])) // #nosec G115 -- the bit pattern of the stamp
	d := time.Duration(r.clk.Wall().UnixNano() - sent)
	if sent == 0 || d < 0 {
		return 0
	}
	return d
}

// asReply is b as the kernel would deliver its reply: type reply, identifier set.
func asReply(b []byte, fam echo.Family) []byte {
	out := append([]byte(nil), b...)
	if len(out) > 0 {
		out[0] = echo.TypeEchoReply4
		if fam == echo.V6 {
			out[0] = echo.TypeEchoReply6
		}
	}
	return out
}

func (r *Responder) reply(b []byte, dst netip.Addr, beh Behaviour) sock.Packet {
	data := asReply(b, r.fam)
	binary.BigEndian.PutUint16(data[4:], r.ident)
	from := dst
	switch {
	case beh.WrongSeq:
		binary.BigEndian.PutUint16(data[6:], binary.BigEndian.Uint16(data[6:])+1)
	case beh.WrongToken:
		data[echo.HeaderLen] ^= 0xff
	case beh.WrongCounter:
		data[echo.HeaderLen+15] ^= 0x01
	case beh.WrongSource:
		from = dst.Next()
	case beh.Unreachable, beh.TTLExceeded:
		data = icmpError(beh, b)
		if beh.Hop.IsValid() {
			from = beh.Hop
		}
	}
	p := sock.Packet{N: len(data), From: from, Trunc: beh.Truncate}
	copy(p.Head[:], data)
	return p
}

// icmpError is a destination unreachable (type 3) or time exceeded (type 11) that quotes the
// request, as RFC 792 lays it out.
func icmpError(beh Behaviour, req []byte) []byte {
	typ := byte(3)
	if beh.TTLExceeded {
		typ = 11
	}
	return append([]byte{typ, 0, 0, 0, 0, 0, 0, 0}, req...)
}

// Deliver puts every reply that is due by now into the channel, in due order, with the
// reader's clock readings of now. A full channel drops the rest (counted by Dropped).
func (r *Responder) Deliver() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clk.Mono()
	sort.SliceStable(r.queue, func(i, j int) bool {
		if r.queue[i].due == r.queue[j].due {
			return r.queue[i].n < r.queue[j].n
		}
		return r.queue[i].due.Before(r.queue[j].due)
	})
	n := 0
	for len(r.queue) > 0 && !now.Before(r.queue[0].due) {
		s := r.queue[0]
		r.queue = r.queue[1:]
		p := s.p
		p.Mono, p.WallNs = now, r.clk.Wall().UnixNano()
		if s.wall {
			p.KernelNs, p.KernelOK = p.WallNs, true
		}
		select {
		case r.ch <- p:
			n++
		default:
		}
	}
	return n
}

// NextDue is the due time of the earliest reply not delivered yet.
func (r *Responder) NextDue() (nmbclock.Mono, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		return nmbclock.Mono{}, false
	}
	best := r.queue[0].due
	for _, s := range r.queue[1:] {
		if s.due.Before(best) {
			best = s.due
		}
	}
	return best, true
}

// Packets is the channel of the replies Deliver put in.
func (r *Responder) Packets() <-chan sock.Packet { return r.ch }

// Stamps is sock.StampsNew: the fake gives the new receive timestamp (unless a behaviour says none).
func (r *Responder) Stamps() sock.Stamps { return sock.StampsNew }

// RcvBuf is a fixed figure.
func (r *Responder) RcvBuf() int { return 4096 }

// Dropped is 0: a full channel is the test's own fault.
func (r *Responder) Dropped() uint64 { return 0 }

// ReadErrors is 0: the fake has no reads that fail.
func (r *Responder) ReadErrors() uint64 { return 0 }

// Close closes the channel once.
func (r *Responder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.closed = true
		close(r.ch)
	}
	return nil
}

// Closed says whether Close was called.
func (r *Responder) Closed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// Requests is a copy of the requests seen so far.
func (r *Responder) Requests() []Sent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Sent(nil), r.Sent...)
}
