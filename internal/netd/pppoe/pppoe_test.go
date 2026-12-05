package pppoe

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"nmb/internal/testbed/tier"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tclock "nmb/internal/testbed/clock"
	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

var (
	acMAC  = [6]byte{2, 0xac, 0, 0, 0, 1}
	boxMAC = [6]byte{2, 0xb0, 0, 0, 0, 1}
)

// mem is the box's side of an in-memory line to a fakeAC: discovery and session frames.
type mem struct {
	ac   *fakeAC
	clk  *tclock.FakeClock
	disc chan []byte
	ppp  chan []byte
	mu   sync.Mutex
	sent []string
}

func newMem(auth uint16, pass string) *mem {
	m := &mem{clk: tclock.New(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), nil), disc: make(chan []byte, 64), ppp: make(chan []byte, 256)}
	m.ac = &fakeAC{mac: acMAC, sid: 0x1234, auth: auth, user: "user@isp", pass: pass,
		local: netip.MustParseAddr("198.51.100.2"), peer: netip.MustParseAddr("198.51.100.1"),
		dns:    [2]netip.Addr{netip.MustParseAddr("198.51.100.53"), netip.MustParseAddr("198.51.100.54")},
		toDisc: func(_ [6]byte, b []byte) { m.disc <- b }, toPPP: func(p uint16, b []byte) { m.ppp <- frame(p, b) }}
	return m
}

func (m *mem) Send(dst [6]byte, b []byte) error {
	m.ac.onDisc(append([]byte(nil), b...), boxMAC)
	return nil
}

func (m *mem) Recv() ([]byte, [6]byte, error) {
	select {
	case b := <-m.disc:
		return b, acMAC, nil
	default:
		m.clk.Advance(100 * time.Millisecond)
		return nil, [6]byte{}, ErrAgain
	}
}

func (m *mem) Close() error { return nil }

type memSession struct{ m *mem }

func (s memSession) Send(proto uint16, b []byte) error {
	s.m.mu.Lock()
	s.m.sent = append(s.m.sent, fmt.Sprintf("%04x", proto))
	s.m.mu.Unlock()
	s.m.ac.onPPP(proto, append([]byte(nil), b...))
	return nil
}

func (s memSession) Recv() ([]byte, error) {
	select {
	case b := <-s.m.ppp:
		return b, nil
	default:
		s.m.clk.Advance(100 * time.Millisecond)
		return nil, ErrAgain
	}
}

func (s memSession) Name() string { return "ppp0" }
func (s memSession) Close()       {}

func session(t *testing.T, auth uint16, pass string) (Up, *mem, error) {
	t.Helper()
	m := newMem(auth, "secret")
	p, err := discover(context.Background(), m, m.clk, "")
	if err != nil || p.SID != 0x1234 || p.MAC != acMAC {
		t.Fatalf("discovery: %+v %v", p, err)
	}
	up, err := newLink(memSession{m}, m.clk, "user@isp", []byte(pass)).negotiate(context.Background())
	return up, m, err
}

// PAP, CHAP-MD5 and no authentication bring the session up with the concentrator's addresses.
func TestNegotiate(t *testing.T) {
	for _, auth := range []uint16{protoPAP, protoCHAP, 0} {
		up, m, err := session(t, auth, "secret")
		if err != nil || up.Local.String() != "198.51.100.2" || up.Peer.String() != "198.51.100.1" || fmt.Sprint(up.DNS) != "[198.51.100.53 198.51.100.54]" || up.MRU != 1492 {
			t.Fatalf("%04x: %+v %v %v", auth, up, err, m.ac.seen())
		}
	}
}

// A wrong password ends with auth_failed; the password is in no event nor error.
func TestWrongPassword(t *testing.T) {
	for _, auth := range []uint16{protoPAP, protoCHAP} {
		_, m, err := session(t, auth, "wrong")
		if err == nil || err.Error() != "auth_failed" || strings.Contains(fmt.Sprint(m.ac.seen()), "wrong") {
			t.Fatalf("%04x: %v", auth, err)
		}
	}
}

// A silent concentrator: no offer after the resends.
func TestNoOffer(t *testing.T) {
	m := newMem(protoPAP, "secret")
	m.ac.silent = true
	if _, err := discover(context.Background(), m, m.clk, ""); err == nil || err.Error() != "pppoe_no_offer" {
		t.Fatal(err)
	}
	m.ac.silent = false
	if _, err := discover(context.Background(), m, m.clk, "other-service"); err == nil {
		t.Fatal("an offer of another service was taken")
	}
}

// Answers: a PADO is enough and no session is asked for; a silent concentrator and another
// service are no answer.
func TestAnswers(t *testing.T) {
	m := newMem(protoPAP, "secret")
	if !Answers(context.Background(), m, m.clk, "") {
		t.Fatal("no answer")
	}
	if ev := fmt.Sprint(m.ac.seen()); ev != "[padi]" {
		t.Fatalf("events %s", ev)
	}
	if Answers(context.Background(), m, m.clk, "other-service") {
		t.Fatal("another service answered")
	}
	m.ac.silent = true
	if Answers(context.Background(), m, m.clk, "") {
		t.Fatal("a silent concentrator answered")
	}
}

// An unknown protocol is rejected with LCP Protocol-Reject once LCP is open; echoes are
// answered; a missing echo reply ends the session; the concentrator's terminate ends it.
func TestKeep(t *testing.T) {
	_, m, err := session(t, protoPAP, "secret")
	if err != nil {
		t.Fatal(err)
	}
	l := newLink(memSession{m}, m.clk, "user@isp", []byte("secret"))
	l.phase = phUp
	m.ppp <- frame(0x8057, ctl{confReq, 1, nil}.build())
	m.ac.terminate()
	if err := l.keep(context.Background()); err == nil || err.Error() != "terminated" {
		t.Fatal(err)
	}
	if ev := fmt.Sprint(m.ac.seen()); !strings.Contains(ev, "protocol reject") {
		t.Fatal(ev)
	}
	m.ac.noEcho = true
	l = newLink(memSession{m}, m.clk, "user@isp", []byte("secret"))
	l.phase = phUp
	if err := l.keep(context.Background()); err == nil || err.Error() != "echo_timeout" {
		t.Fatal(err)
	}
}

type fakeHost struct {
	mu   sync.Mutex
	ups  []string
	down int
}

func (h *fakeHost) Up(_ context.Context, link string, u Up) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ups = append(h.ups, link+" "+u.Local.String()+" "+u.Peer.String())
	return nil
}

func (h *fakeHost) Down(context.Context, string, Up) {
	h.mu.Lock()
	h.down++
	h.mu.Unlock()
}

// The client comes up, goes down when the concentrator ends the session, sends PADT, waits and
// comes up again; a stop takes the address away.
func TestClientRun(t *testing.T) {
	m := newMem(protoCHAP, "secret")
	h := &fakeHost{}
	var codes []string
	var cmu sync.Mutex
	c := &Client{Link: "wan0", User: "user@isp", Password: []byte("secret"), Clock: m.clk, Host: h,
		Disc: func(string) (DiscConn, error) { return m, nil },
		Open: func(string, Peer, int) (Session, error) { return memSession{m}, nil },
		Logf: func(s string) { cmu.Lock(); codes = append(codes, s); cmu.Unlock() }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	wait(t, m, c, 1)
	m.ac.mu.Lock()
	m.ac.asked = false
	m.ac.mu.Unlock()
	m.ac.terminate()
	wait(t, m, c, 2)
	cancel()
	<-done
	cmu.Lock()
	defer cmu.Unlock()
	if s := c.Status(); s.State != "stopped" || len(h.ups) != 2 || h.down != 2 || h.ups[0] != "ppp0 198.51.100.2 198.51.100.1" ||
		!strings.Contains(fmt.Sprint(codes), "pppoe_terminated") || !strings.Contains(fmt.Sprint(m.ac.seen()), "padt") {
		t.Fatalf("%+v %v %d %v %v", s, h.ups, h.down, codes, m.ac.seen())
	}
}

func wait(t *testing.T, m *mem, c *Client, ups int) {
	t.Helper()
	hung := tier.RealDeadline(t, 20*time.Second) // only fails a hung test; decides nothing
	for hung.Err() == nil {
		if s := c.Status(); s.State == "up" && s.Ups >= ups {
			return
		}
		if s := c.Status(); s.State == "waiting" && m.clk.BlockUntilPending(1, 0) == nil {
			m.clk.Advance(time.Second) // the retry wait; the session itself moves the clock when idle
		}
		runtime.Gosched()
	}
	t.Fatalf("not up %d: %+v %v", ups, c.Status(), m.ac.seen())
}

// Malformed packets are refused.
func TestParse(t *testing.T) {
	for _, b := range [][]byte{nil, {0x11, 9, 0, 0, 0xff, 0xff}, {0x12, 9, 0, 0, 0, 0}, {0x11, 9, 0, 0, 0, 4, 1, 1, 0, 9}} {
		if _, err := parseDisc(b); err == nil {
			t.Errorf("disc %x taken", b)
		}
	}
	for _, b := range [][]byte{nil, {1, 1, 0, 3}, {1, 1, 0, 9, 0}} {
		if _, err := parseCtl(b); err == nil {
			t.Errorf("ctl %x taken", b)
		}
	}
	for _, b := range [][]byte{{1}, {1, 1}, {1, 9, 0}} {
		if _, err := parseOpts(b); err == nil {
			t.Errorf("opts %x taken", b)
		}
	}
	if _, err := parseCtl(ctl{confReq, 1, []byte{1, 4, 5, 0xd4}}.build()); err != nil {
		t.Fatal(err)
	}
	_ = errors.New
}

func FuzzParse(f *testing.F) {
	f.Add(disc{code: codePADO, tags: []tag{{tagACName, []byte("x")}}}.build())
	f.Fuzz(func(_ *testing.T, b []byte) {
		_, _ = parseDisc(b)
		if c, err := parseCtl(b); err == nil {
			_, _ = parseOpts(c.data)
		}
	})
}
