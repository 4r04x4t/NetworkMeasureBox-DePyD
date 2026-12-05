//go:build !router

package upstream

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"

	nmbclock "nmb/internal/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// fake is a resolver on loopback; reply gives the messages to send for one query (UDP and TCP).
type fake struct {
	addr  netip.AddrPort
	asked atomic.Int64
	tcp   atomic.Int64
}

func newFake(t *testing.T, reply func(q *dns.Msg, tcp bool) []*dns.Msg) *fake {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	tl, err := net.Listen("tcp4", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)).String()) // #nosec G115 -- a port
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close(); _ = tl.Close() })
	f := &fake{addr: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))} // #nosec G115 -- a port
	go f.udp(pc, reply)
	go f.stream(tl, reply)
	return f
}

func (f *fake) udp(pc net.PacketConn, reply func(q *dns.Msg, tcp bool) []*dns.Msg) {
	buf := make([]byte, 65535)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		q := new(dns.Msg)
		if q.Unpack(buf[:n]) != nil {
			continue
		}
		f.asked.Add(1)
		for _, r := range reply(q, false) {
			b, _ := r.Pack()
			_, _ = pc.WriteTo(b, from)
		}
	}
}

func (f *fake) stream(tl net.Listener, reply func(q *dns.Msg, tcp bool) []*dns.Msg) {
	for {
		c, err := tl.Accept()
		if err != nil {
			return
		}
		f.tcp.Add(1)
		dc := &dns.Conn{Conn: c}
		q, err := dc.ReadMsg()
		for _, r := range reply(q, true) {
			if err == nil {
				_ = dc.WriteMsg(r)
			}
		}
		_ = c.Close()
	}
}

func good(q *dns.Msg) *dns.Msg {
	r := new(dns.Msg)
	r.SetReply(q)
	r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: 1, Ttl: 60}, A: net.IPv4(192, 0, 2, 7)}}
	return r
}

var question = Question{Name: "www.Example.com.", Type: dns.TypeA, Class: dns.ClassINET, RD: true}

func wall(d time.Duration) time.Time { return nmbclock.New(nil, nil).Wall().Add(d) }

// T-N12-09: a wrong ID, a wrong question and an echoed query are ignored; the right one is used.
func TestExchangeMatches(t *testing.T) {
	f := newFake(t, func(q *dns.Msg, _ bool) []*dns.Msg {
		wrongID := good(q)
		wrongID.Id++
		wrongQ := good(q)
		wrongQ.Question[0].Name = "other.example.com."
		echo := q.Copy()
		return []*dns.Msg{wrongID, wrongQ, echo, good(q)}
	})
	a, err := Exchange(context.Background(), f.addr, question, wall)
	if err != nil || len(a.Answer) != 1 || a.Answer[0].(*dns.A).A.String() != "192.0.2.7" {
		t.Fatalf("%v %v", a, err)
	}
}

// TC=1 over UDP: asked again over TCP, and the TCP answer is used.
func TestExchangeTCP(t *testing.T) {
	f := newFake(t, func(q *dns.Msg, tcp bool) []*dns.Msg {
		r := good(q)
		if !tcp {
			r.Answer, r.Truncated = nil, true
		}
		return []*dns.Msg{r}
	})
	a, err := Exchange(context.Background(), f.addr, question, wall)
	if err != nil || a.Truncated || len(a.Answer) != 1 || f.tcp.Load() != 1 {
		t.Fatalf("%v %v tcp %d", a, err, f.tcp.Load())
	}
}

// T-N12-10: the upstream ID is fresh per query (never repeated in a row of 64).
func TestFreshIDs(t *testing.T) {
	seen := map[uint16]bool{}
	for range 64 {
		m, err := question.msg()
		if err != nil {
			t.Fatal(err)
		}
		seen[m.Id] = true
	}
	if len(seen) < 60 {
		t.Fatalf("only %d distinct ids", len(seen))
	}
}

// SERVFAIL from the first upstream: the second is asked; no upstream: ErrNone at once.
func TestPool(t *testing.T) {
	bad := newFake(t, func(q *dns.Msg, _ bool) []*dns.Msg {
		r := new(dns.Msg)
		r.SetRcode(q, dns.RcodeServerFailure)
		return []*dns.Msg{r}
	})
	ok := newFake(t, func(q *dns.Msg, _ bool) []*dns.Msg { return []*dns.Msg{good(q)} })
	p := &Pool{Clock: nmbclock.New(nil, nil), Exchange: Exchange}
	if _, err := p.Forward(context.Background(), question); err != ErrNone {
		t.Fatalf("empty pool: %v", err)
	}
	p.Set([]netip.AddrPort{bad.addr, ok.addr}, nil)
	a, err := p.Forward(context.Background(), question)
	if err != nil || a.Rcode != 0 || ok.asked.Load() != 1 {
		t.Fatalf("%v %v", a, err)
	}
	if st := p.States(); st[0].State != "failing" || st[1].State != "ok" {
		t.Fatalf("%+v", st)
	}
	if _, err := p.Forward(context.Background(), question); err != nil || bad.asked.Load() != 1 {
		t.Fatal("the failing upstream was asked first again")
	}
}

// N12-R14: the box's own addresses, loopback and link-local never become an upstream.
func TestUsable(t *testing.T) {
	own := []netip.Addr{netip.MustParseAddr("198.51.100.1")}
	use, skip := Usable([]netip.Addr{netip.MustParseAddr("198.51.100.1"), netip.MustParseAddr("127.0.0.53"),
		netip.MustParseAddr("fe80::1"), netip.MustParseAddr("203.0.113.53"), netip.MustParseAddr("0.0.0.0")}, own)
	if len(use) != 1 || use[0].String() != "203.0.113.53:53" || len(skip) != 3 || skip[0].Skipped != SkipSelf {
		t.Fatalf("%v %v", use, skip)
	}
}
