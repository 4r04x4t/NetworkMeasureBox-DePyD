package dhcpc

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/netd/dhcpd"
	"nmb/internal/testbed/host"

	tclock "nmb/internal/testbed/clock"
)

func TestMain(m *testing.M) { host.Main(m) }

var (
	mac    = [6]byte{2, 0, 0, 0, 0, 7}
	server = netip.MustParseAddr("192.0.2.1")
	given  = netip.MustParseAddr("192.0.2.50")
	bcast  = netip.MustParseAddr("255.255.255.255")
)

// fakeNet is the link with a scripted server built on dhcpd's independent codec.
type fakeNet struct {
	mu     sync.Mutex
	in     chan []byte
	sent   []string // "type to"
	silent bool
	nak    bool
	lease  time.Duration
	closed bool
	inRecv atomic.Bool // the client's reader is blocked in Recv: it handed on every answer before
}

func (f *fakeNet) Send(b []byte, to netip.Addr) error {
	m, err := dhcpd.Parse(b)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed { // a send after Close is the socket's error, never a send on the closed channel
		return errors.New("closed")
	}
	f.sent = append(f.sent, map[byte]string{dhcpd.Discover: "discover", dhcpd.Request: "request", dhcpd.Decline: "decline"}[m.Type]+" "+to.String())
	if f.silent || m.Type == dhcpd.Decline {
		return nil
	}
	r := dhcpd.Reply{To: m, Server: server, YIAddr: given, Mask: netip.MustParsePrefix("192.0.2.0/24"), Lease: f.lease, Router: server,
		DNS: []netip.Addr{server}}
	switch {
	case m.Type == dhcpd.Discover:
		r.Type = dhcpd.Offer
	case f.nak:
		r.Type = dhcpd.Nak
	default:
		r.Type = dhcpd.Ack
	}
	select {
	case f.in <- dhcpd.Build(r):
	default: // a full link drops the answer, as a real one would; Send never blocks under the lock
	}
	return nil
}

func (f *fakeNet) Recv() ([]byte, error) {
	f.inRecv.Store(true)
	b, ok := <-f.in
	f.inRecv.Store(false)
	if !ok {
		return nil, errors.New("closed")
	}
	return b, nil
}

func (f *fakeNet) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.in)
	}
	return nil
}

func (f *fakeNet) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sent
	f.sent = nil
	return s
}

// fakeHost records binds and drops.
type fakeHost struct {
	mu    sync.Mutex
	bound []string
	drops int
}

func (h *fakeHost) Bind(_ context.Context, l Lease, rem time.Duration) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bound = append(h.bound, l.Addr.String()+" via "+l.Router.String()+" "+rem.String())
	return nil
}

func (h *fakeHost) Drop(context.Context, Lease) {
	h.mu.Lock()
	h.drops++
	h.mu.Unlock()
}

func start(t *testing.T, lease time.Duration, opts ...func(*Client, *fakeNet)) (*Client, *fakeNet, *fakeHost, *tclock.FakeClock, func()) {
	clk := tclock.New(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), nil)
	n := &fakeNet{in: make(chan []byte, 8), lease: lease}
	h := &fakeHost{}
	c := &Client{MAC: mac, Clock: clk, Conn: n, Apply: h}
	for _, o := range opts {
		o(c, n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	return c, n, h, clk, func() { cancel(); <-done }
}

// settle is the sync point before time moves: every queued answer has been taken by the
// client's loop, and the loop had the processor once more to act on the last one.
func settle(c *Client) {
	n, ok := c.Conn.(*fakeNet)
	for quiet := 0; ok && quiet < 8; {
		if len(n.in) == 0 && n.inRecv.Load() && len(c.in) == 0 {
			quiet++
		} else {
			quiet = 0
		}
		runtime.Gosched()
	}
}

func until(t *testing.T, clk *tclock.FakeClock, c *Client, state string, bounds int) {
	t.Helper()
	for range 1000 {
		if s := c.Status(); s.State == state && s.Bounds >= bounds {
			return
		}
		settle(c) // the client takes what came in before time moves
		if clk.BlockUntilPending(1, 20*time.Millisecond) == nil {
			clk.Advance(time.Second)
		}
	}
	t.Fatalf("not %s (%d): %+v", state, bounds, c.Status())
}

// DISCOVER, OFFER, REQUEST, ACK; the lease is bound with its time; at T1 a unicast REQUEST
// renews it; a silent server is asked by broadcast after T2; at the lease's end it is dropped.
func TestLeaseLife(t *testing.T) {
	c, n, h, clk, stop := start(t, 100*time.Second)
	defer stop()
	until(t, clk, c, "bound", 1)
	if got := fmt.Sprint(n.take()); got != "[discover 255.255.255.255 request 255.255.255.255]" {
		t.Fatalf("%v", got)
	}
	if l := c.Status().Lease; fmt.Sprint(l.Addr, l.Router, l.T1, l.T2) != "192.0.2.50/24 192.0.2.1 50s 1m27s" {
		t.Fatalf("%+v", l)
	}
	until(t, clk, c, "bound", 2)
	if got := fmt.Sprint(n.take()); got != "[request 192.0.2.1]" {
		t.Fatalf("renew: %v", got)
	}
	n.mu.Lock()
	n.silent = true
	n.mu.Unlock()
	until(t, clk, c, "init", 0)
	h.mu.Lock()
	defer h.mu.Unlock()
	if fmt.Sprintf("%d %s %d", len(h.bound), h.bound[0], h.drops) != "2 192.0.2.50/24 via 192.0.2.1 1m40s 1" {
		t.Fatalf("%v %d", h.bound, h.drops)
	}
	sent := n.take()
	if fmt.Sprint(sent[:min(3, len(sent))]) != "[request 192.0.2.1 request 255.255.255.255 discover 255.255.255.255]" {
		t.Fatalf("%v", sent)
	}
}

// A NAK to the REQUEST starts over; stopping drops the lease.
func TestNakAndStop(t *testing.T) {
	c, n, h, clk, stop := start(t, time.Hour, func(_ *Client, n *fakeNet) { n.nak = true })
	until(t, clk, c, "init", 0)
	n.mu.Lock()
	n.nak = false
	n.mu.Unlock()
	until(t, clk, c, "bound", 1)
	stop()
	if s := c.Status(); s.State != "stopped" || h.drops != 1 {
		t.Fatalf("%+v %d", s, h.drops)
	}
}

// Malformed or foreign answers are never taken.
func TestParse(t *testing.T) {
	good := dhcpd.Build(dhcpd.Reply{Type: dhcpd.Ack, To: dhcpd.Msg{XID: 7, CHAddr: mac}, Server: server, YIAddr: given,
		Mask: netip.MustParsePrefix("192.0.2.0/24"), Lease: time.Hour, Router: server})
	a, err := parse(good)
	if err != nil || a.typ != ack || a.yiaddr != given || a.mask != 24 || a.lease != time.Hour || a.t1 != 30*time.Minute {
		t.Fatalf("%+v %v", a, err)
	}
	for name, b := range map[string][]byte{"short": good[:200], "op": append([]byte{1}, good[1:]...),
		"cut option": append(append([]byte(nil), good[:240]...), 53, 5, 1), "no type": append(append([]byte(nil), good[:240]...), 255)} {
		if _, err := parse(b); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	bad := append([]byte(nil), good...)
	copy(bad[16:20], []byte{127, 0, 0, 1})
	if a, _ := parse(bad); a.yiaddr.IsValid() {
		t.Fatal("loopback yiaddr taken")
	}
	if l := leaseOf(answer{yiaddr: given, mask: -1, routers: []netip.Addr{netip.MustParseAddr("198.51.100.1")}}); l.Addr.Bits() != 32 || l.Router.IsValid() {
		t.Fatalf("%+v", l)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(dhcpd.Build(dhcpd.Reply{Type: dhcpd.Offer, Server: server, YIAddr: given}))
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = parse(b) })
}

// The broadcast frame's headers check out: an IPv4 header and a UDP checksum that sum to zero.
func TestFrame(t *testing.T) {
	p := ask{typ: discover, xid: 9, mac: mac, bcast: true}.build()
	b := frame(netip.IPv4Unspecified(), bcast, p)
	if checksum(b[:20], 0) != 0 {
		t.Fatal("IP header checksum")
	}
	got, ok := udpPayload(append([]byte(nil), swapPorts(b)...))
	if !ok || len(got) != len(p) {
		t.Fatal("udp payload")
	}
}

// swapPorts makes the client's frame look like a server's answer (67 to 68) for udpPayload.
func swapPorts(b []byte) []byte {
	b[20], b[21], b[22], b[23] = 0, 67, 0, 68
	return b
}
