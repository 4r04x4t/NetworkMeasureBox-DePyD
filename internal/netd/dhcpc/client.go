package dhcpc

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Lease is a bound lease as the client applies it.
type Lease struct {
	Addr   netip.Prefix // a missing mask gives /32
	Router netip.Addr   // inside Addr's subnet; invalid: no default route
	DNS    []netip.Addr
	Server netip.Addr
	Time   time.Duration // 0: infinite
	// T1 and T2 are the renewing and rebinding times (the server's when 0 < T1 < T2 < Time).
	T1, T2 time.Duration
	// Captive is the captive portal API URI of option 114 (RFC 8910), "" when none was sent.
	Captive string
}

// Conn is the client's socket: broadcast (to the limited broadcast) or unicast sends, blocking
// receives; Close ends a pending Recv.
type Conn interface {
	Send(b []byte, to netip.Addr) error
	Recv() ([]byte, error)
	Close() error
}

// Host applies a lease to the link: the address with the remaining time as its lifetime and the
// default route; Drop removes both (never a DHCPRELEASE: N-05 4.2.5).
type Host interface {
	Bind(ctx context.Context, l Lease, remaining time.Duration) error
	Drop(ctx context.Context, l Lease)
}

// Times of the client (RFC 2131 4.1 and 4.4.5).
const (
	firstWait   = 4 * time.Second
	mostWait    = 64 * time.Second
	requestTry  = 3
	minResend   = 60 * time.Second
	declineWait = 10 * time.Second
)

// Store keeps the bound lease across a restart (INIT-REBOOT, RFC 2131 3.2; brief N-05 4.2.2
// and B12): Save after every bind, Clear when the lease is lost. Load gives the saved lease and
// when it ends (wall time); a store of another link or MAC gives nothing.
type Store interface {
	Load() (Lease, time.Time, bool)
	Save(l Lease, ends time.Time)
	Clear()
}

// Prober checks that no other host uses addr before it is used (RFC 5227 2.1.1); true: in
// use. An error is "not known": the lease is used (a probe that cannot run never blocks the WAN).
type Prober func(ctx context.Context, addr netip.Addr) (bool, error)

// Status is what the page and the log show.
type Status struct {
	State  string // init, requesting, bound, renewing, rebinding, stopped
	Lease  *Lease
	Bounds int // how many times a lease was bound
}

// Client runs on one link until its context ends.
type Client struct {
	MAC   [6]byte
	Host  string // option 12 (a checked label) or ""
	Clock clock.Clock
	Conn  Conn
	Apply Host
	Logf  func(code string)
	// Store and Probe are optional (nil: no stored lease, no probe).
	Store Store
	Probe Prober

	mu     sync.Mutex
	status Status
	in     chan []byte
}

// Status reads the client's state.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	if s.Lease != nil {
		l := *s.Lease
		l.DNS = slices.Clone(l.DNS)
		s.Lease = &l
	}
	return s
}

func (c *Client) set(state string, l *Lease) {
	c.mu.Lock()
	c.status.State, c.status.Lease = state, l
	if state == "bound" {
		c.status.Bounds++
	}
	c.mu.Unlock()
	c.log("dhcpc_" + state)
}

func (c *Client) log(code string) {
	if c.Logf != nil {
		c.Logf(code)
	}
}

// Run acquires and keeps a lease until ctx ends, then removes it.
func (c *Client) Run(ctx context.Context) {
	c.in = make(chan []byte, 16)
	stop := context.AfterFunc(ctx, func() { _ = c.Conn.Close() })
	defer stop()
	go c.read()
	l, rem, ok := c.reboot(ctx)
	for ctx.Err() == nil {
		if !ok {
			if l, ok = c.acquire(ctx); !ok {
				break
			}
			rem = l.Time
		}
		c.hold(ctx, l, rem)
		ok = false
	}
	c.set("stopped", nil)
}

func (c *Client) read() {
	for {
		b, err := c.Conn.Recv()
		if err != nil {
			return
		}
		select { // after ctx ends, reads go on until Close makes Recv fail (the socket is freed)
		case c.in <- b:
		default: // a flood is dropped, never queued without bound
		}
	}
}

// wait is the next reply of the transaction that keep accepts, or false when d passed or
// ctx ended.
func (c *Client) wait(ctx context.Context, d time.Duration, xid uint32, keep func(answer) bool) (answer, bool) {
	t := c.Clock.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return answer{}, false
		case <-t.C():
			return answer{}, false
		case b := <-c.in:
			if a, err := parse(b); err == nil && a.xid == xid && a.chaddr == c.MAC && keep(a) {
				return a, true
			}
		}
	}
}

// acquire is INIT, SELECTING and REQUESTING: DISCOVER with backoff, the first good OFFER, then
// REQUEST for it; a NAK or silence starts over.
func (c *Client) acquire(ctx context.Context) (Lease, bool) {
	c.set("init", nil)
	start := c.Clock.Mono()
	backoff := firstWait
	for ctx.Err() == nil {
		xid := newXID()
		c.send(ask{typ: discover, xid: xid, mac: c.MAC, secs: c.secs(start), bcast: true, host: c.Host}, netip.Addr{})
		off, ok := c.wait(ctx, backoff, xid, func(a answer) bool { return a.typ == offer && a.yiaddr.IsValid() && a.serverID.IsValid() })
		backoff = min(backoff*2, mostWait)
		if !ok {
			continue
		}
		c.set("requesting", nil)
		l, ok := c.request(ctx, xid, off, start)
		if ok && c.inUse(ctx, l) {
			c.send(ask{typ: decline, xid: xid, mac: c.MAC, reqIP: l.Addr.Addr(), serverID: l.Server, bcast: true}, netip.Addr{})
			c.decline(ctx)
			ok = false
		}
		if ok {
			return l, true
		}
		c.set("init", nil)
	}
	return Lease{}, false
}

func (c *Client) request(ctx context.Context, xid uint32, off answer, start clock.Mono) (Lease, bool) {
	d := firstWait
	for range requestTry {
		c.send(ask{typ: request, xid: xid, mac: c.MAC, secs: c.secs(start), reqIP: off.yiaddr, serverID: off.serverID, bcast: true, host: c.Host}, netip.Addr{})
		a, ok := c.wait(ctx, d, xid, func(a answer) bool {
			return a.serverID == off.serverID && (a.typ == nak || a.typ == ack && a.yiaddr == off.yiaddr)
		})
		d *= 2
		switch {
		case ok && a.typ == ack:
			return leaseOf(a), true
		case ok:
			c.log("dhcpc_nak")
			return Lease{}, false
		case ctx.Err() != nil:
			return Lease{}, false
		}
	}
	return Lease{}, false
}

// inUse probes the leased address; a probe error counts as free (logged).
func (c *Client) inUse(ctx context.Context, l Lease) bool {
	if c.Probe == nil {
		return false
	}
	used, err := c.Probe(ctx, l.Addr.Addr())
	switch {
	case err != nil:
		c.log("dhcpc_probe_failed")
	case used:
		c.log("dhcpc_address_in_use")
	}
	return used && err == nil
}

// reboot is INIT-REBOOT with the stored lease: a broadcast REQUEST for its address (option 50,
// no server id) at 4, 8 and 16 s. An ACK binds the answer; a NAK clears the store and starts
// INIT; silence keeps the stored lease for the time it has left (RFC 2131 3.2 step 4).
func (c *Client) reboot(ctx context.Context) (Lease, time.Duration, bool) {
	l, ends, ok := c.stored()
	if !ok {
		return Lease{}, 0, false
	}
	c.set("rebooting", nil)
	xid, start, d := newXID(), c.Clock.Mono(), firstWait
	for range requestTry {
		c.send(ask{typ: request, xid: xid, mac: c.MAC, secs: c.secs(start), reqIP: l.Addr.Addr(), bcast: true, host: c.Host}, netip.Addr{})
		a, got := c.wait(ctx, d, xid, func(a answer) bool { return a.typ == nak || a.typ == ack && a.yiaddr == l.Addr.Addr() })
		d *= 2
		switch {
		case got && a.typ == ack:
			n := leaseOf(a)
			return n, n.Time, true
		case got:
			c.log("dhcpc_nak")
			c.Store.Clear()
			return Lease{}, 0, false
		case ctx.Err() != nil:
			return Lease{}, 0, false
		}
	}
	return c.leftOf(l, ends)
}

// stored is the saved lease when there is one that has not ended and does not end after its
// own time from now (a clock that moved back); else the store is cleared.
func (c *Client) stored() (Lease, time.Time, bool) {
	if c.Store == nil {
		return Lease{}, time.Time{}, false
	}
	l, ends, ok := c.Store.Load()
	left := ends.Sub(c.Clock.Wall())
	if !ok || l.Time > 0 && (left <= 0 || left > l.Time) {
		c.Store.Clear()
		return Lease{}, time.Time{}, false
	}
	return l, ends, true
}

// leftOf keeps a stored lease that no server answered for the time it has left (0: infinite).
func (c *Client) leftOf(l Lease, ends time.Time) (Lease, time.Duration, bool) {
	if l.Time == 0 {
		return l, 0, true
	}
	left := ends.Sub(c.Clock.Wall())
	if left <= 0 {
		c.Store.Clear()
		return Lease{}, 0, false
	}
	return l, left, true
}

// leaseOf takes the lease's values: a missing or odd mask is /32; a router outside the subnet
// is not used.
func leaseOf(a answer) Lease {
	bits := a.mask
	if bits < 1 || bits > 32 {
		bits = 32
	}
	l := Lease{Addr: netip.PrefixFrom(a.yiaddr, bits), DNS: a.dns, Server: a.serverID, Time: a.lease, T1: a.t1, T2: a.t2, Captive: a.captive}
	for _, r := range a.routers {
		if r != a.yiaddr && l.Addr.Masked().Contains(r) {
			l.Router = r
			break
		}
	}
	return l
}

// hold is BOUND, RENEWING and REBINDING; it returns when the lease is lost (NAK, end, or a
// failed bind) or ctx ends, with the lease dropped. A renewed lease is bound again in place
// (a new address replaces the old one after it is set).
func (c *Client) hold(ctx context.Context, l Lease, rem time.Duration) {
	for {
		bound := c.Clock.Mono().Add(-(l.Time - rem)) // a stored lease began before now
		if err := c.Apply.Bind(ctx, l, rem); err != nil {
			c.log("dhcpc_bind_failed")
			c.Apply.Drop(context.WithoutCancel(ctx), l)
			c.decline(ctx)
			return
		}
		if c.Store != nil {
			c.Store.Save(l, c.Clock.Wall().Add(rem))
		}
		c.set("bound", &l)
		if l.Time == 0 {
			<-ctx.Done()
			c.Apply.Drop(context.WithoutCancel(ctx), l)
			return
		}
		a, ok := c.renew(ctx, l, bound, l.T1, l.T2, l.Time)
		if !ok {
			c.Apply.Drop(context.WithoutCancel(ctx), l)
			if ctx.Err() == nil && c.Store != nil {
				c.Store.Clear() // lost; a stop keeps it for the next start
			}
			return
		}
		next := leaseOf(a)
		if next.Addr != l.Addr {
			if err := c.Apply.Bind(ctx, next, next.Time); err == nil {
				c.Apply.Drop(ctx, l)
			}
		}
		l, rem = next, next.Time
	}
}

// renew waits for T1, then sends REQUESTs (unicast to the server, then broadcast after T2) at
// half the time left, at least minResend apart, until an ACK, a NAK or the lease's end.
func (c *Client) renew(ctx context.Context, l Lease, bound clock.Mono, t1, t2, end time.Duration) (answer, bool) {
	if c.sleep(ctx, t1) != nil {
		return answer{}, false
	}
	xid := newXID()
	for ctx.Err() == nil {
		since := c.Clock.Mono().Sub(bound)
		if since >= end {
			c.log("dhcpc_expired")
			return answer{}, false
		}
		to, state, limit := l.Server, "renewing", t2
		if since >= t2 {
			to, state, limit = netip.Addr{}, "rebinding", end
		}
		c.set(state, &l)
		c.send(ask{typ: request, xid: xid, mac: c.MAC, ciaddr: l.Addr.Addr(), host: c.Host}, to)
		wait := max((limit-since)/2, minResend)
		wait = min(wait, limit-since) // never past T2 or the end
		a, ok := c.wait(ctx, wait, xid, func(a answer) bool { return a.typ == nak || a.typ == ack && a.yiaddr.IsValid() })
		if ok && a.typ == ack {
			return a, true
		}
		if ok {
			c.log("dhcpc_nak")
			return answer{}, false
		}
	}
	return answer{}, false
}

// decline waits before a new DISCOVER after a lease that could not be applied.
func (c *Client) decline(ctx context.Context) { _ = c.sleep(ctx, declineWait) }

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	t := c.Clock.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C():
			return nil
		case <-c.in: // answers of no transaction are dropped
		}
	}
}

func (c *Client) send(a ask, to netip.Addr) {
	if !to.IsValid() {
		to = netip.AddrFrom4([4]byte{255, 255, 255, 255})
	}
	if c.Conn.Send(a.build(), to) != nil {
		c.log("dhcpc_send_failed")
	}
}

func (c *Client) secs(start clock.Mono) uint16 {
	return uint16(min(c.Clock.Mono().Sub(start)/time.Second, 0xffff)) // #nosec G115 -- bounded
}
