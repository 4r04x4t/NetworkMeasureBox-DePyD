//go:build !router

package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/pwhash"
	"nmb/internal/testbed/host"
	"nmb/internal/testbed/reserved"
)

func TestMain(m *testing.M) { host.Main(m) }

func TestTargetPolicy(t *testing.T) {
	own := []netip.Addr{netip.AddrFrom4([4]byte{9, 9, 9, 10})}
	for _, s := range []string{"127.0.0.1", "::1", "169.254.1.1", "fe80::1", "10.1.2.3", "192.168.1.1", "172.16.0.1", "100.64.0.1",
		"fd00::1", "192.0.2.1", "198.51.100.7", "203.0.113.9", "2001:db8::1", "::ffff:10.0.0.1", "::ffff:127.0.0.1", "0.0.0.1",
		"224.0.0.1", "255.255.255.255", "ff02::1", "::", "2002:a00:1::1", "198.18.0.1", "240.0.0.1"} {
		if Allowed(netip.MustParseAddr(s), own) {
			t.Errorf("allowed: %s", s)
		}
	}
	if Allowed(own[0], own) {
		t.Error("the box's own address")
	}
	g := netip.AddrFrom4([4]byte{9, 9, 9, 9}) // a global address (as bytes: no literal of a real host)
	if !Allowed(g, own) || !Allowed(netip.AddrFrom16(g.As16()), own) {
		t.Error("a global address refused")
	}
}

func TestParseHead(t *testing.T) {
	cred := base64.StdEncoding.EncodeToString([]byte("owner:pw:with:colons"))
	r, err := ParseHead([]byte("CONNECT Example.COM.:443 HTTP/1.1\r\nHost: x\r\nProxy-Authorization: Basic " + cred + "\r\n\r\n"))
	if err != nil || r.Host != "example.com" || r.Port != 443 || r.User != "owner" || r.Pass != "pw:with:colons" || !r.Auth {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := ParseHead([]byte("CONNECT [2001:db8::1]:443 HTTP/1.1\r\n\r\n")); err != nil || r.Host != "2001:db8::1" {
		t.Fatalf("%+v %v", r, err)
	}
	for in, want := range map[string]error{
		"GET http://x/ HTTP/1.1\r\n\r\n":              ErrMethod,
		"CONNECT x HTTP/1.1\r\n\r\n":                  ErrBadTarget,
		"CONNECT x:0 HTTP/1.1\r\n\r\n":                ErrBadTarget,
		"CONNECT x:65536 HTTP/1.1\r\n\r\n":            ErrBadTarget,
		"CONNECT x:+443 HTTP/1.1\r\n\r\n":             ErrBadTarget,
		"CONNECT [fe80::1%eth0]:443 HTTP/1.1\r\n\r\n": ErrBadTarget,
		"CONNECT a b:443 HTTP/1.1\r\n\r\n":            ErrBadHead,
		"CONNECT bad..name:443 HTTP/1.1\r\n\r\n":      ErrBadTarget,
		"CONNECT x:443 HTTP/2\r\n\r\n":                ErrBadHead,
		"CONNECT x:443 HTTP/1.1\r\nno colon\r\n\r\n":  ErrBadHead,
		"CONNECT x:443 HTTP/1.1\r\nProxy-Authorization: Basic a\r\nProxy-Authorization: Basic b\r\n\r\n": ErrBadHead,
	} {
		if _, err := ParseHead([]byte(in)); !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", in, err, want)
		}
	}
}

func FuzzConnectLine(f *testing.F) {
	f.Add([]byte("CONNECT example.com:443 HTTP/1.1\r\n\r\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseHead(b)
		if err == nil && (r.Port == 0 || r.Host == "") {
			t.Fatalf("%+v", r)
		}
	})
}

// A head split over many writes is read; one over 8 KiB is refused.
func TestReadHead(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		for _, p := range []string{"CONN", "ECT x:443 HT", "TP/1.1\r", "\nA: b\r\n", "\r\n"} {
			_, _ = pw.Write([]byte(p))
		}
	}()
	h, err := ReadHead(bufio.NewReaderSize(pr, 16))
	if err != nil || !strings.HasSuffix(string(h), "\r\n\r\n") {
		t.Fatalf("%q %v", h, err)
	}
	big := "CONNECT x:443 HTTP/1.1\r\nA: " + strings.Repeat("a", HeaderMax) + "\r\n\r\n"
	if _, err := ReadHead(bufio.NewReader(strings.NewReader(big))); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

var hashes = map[string]string{}

func hashOf(t *testing.T, pw string) string {
	t.Helper()
	if h, ok := hashes[pw]; ok {
		return h
	}
	h, err := pwhash.HashWith(pw, []byte("0123456789abcdef"), pwhash.MinIterations)
	hashes[pw] = h
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAuthAndLockout(t *testing.T) {
	c := Credentials{User: "owner", Hash: hashOf(t, "secret pw")}
	if !c.Check("owner", "secret pw") || c.Check("owner", "x") || c.Check("other", "secret pw") || (Credentials{}).Check("", "") {
		t.Fatal("check")
	}
	var l lockout
	now := time.Unix(1000, 0)
	a := reserved.IPv4(reserved.BlockBoxWAN, 7)
	for range FailMax - 1 {
		l.fail(a, now)
	}
	if l.locked(a, now) {
		t.Fatal("locked early")
	}
	l.fail(a, now)
	if !l.locked(a, now) || l.locked(a, now.Add(LockFor)) {
		t.Fatal("lock window")
	}
}

// Happy Eyeballs: a dead IPv6 address does not hold up IPv4 longer than the stagger.
func TestHappyEyeballs(t *testing.T) {
	v6, v4 := reserved.IPv6(1, 1), reserved.IPv4(reserved.BlockInternet, 2)
	ticks := make(chan time.Time, 4)
	after := func(time.Duration) <-chan time.Time { return ticks }
	if order := interleave([]netip.Addr{v4, v6}); !order[0].Is6() {
		t.Fatalf("order %v", order)
	}
	var tried atomic.Int32
	dial := func(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
		tried.Add(1)
		if ap.Addr().Is6() {
			<-ctx.Done() // hangs until the winner cancels it
			return nil, ctx.Err()
		}
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}
	ticks <- time.Time{} // the stagger passes
	c, err := happy(context.Background(), dial, []netip.Addr{v4, v6}, 443, after)
	if err != nil || c == nil {
		t.Fatal(err)
	}
	_ = c.Close()
	for i := 0; tried.Load() != 2; i++ { // the losing attempt's goroutine may start late
		if i > 1e7 {
			t.Fatalf("tried %d", tried.Load())
		}
		runtime.Gosched()
	}
	if _, err := happy(context.Background(), dial, nil, 443, after); !errors.Is(err, ErrNoTarget) {
		t.Fatal(err)
	}
}

type bed struct {
	s      *Server
	addr   string
	dialed atomic.Int32
}

// newBed runs the proxy on the loopback; the "internet" is an echo server behind every dial.
func newBed(t *testing.T) *bed {
	t.Helper()
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	b := &bed{}
	h := hashOf(t, "pw")
	internet := reserved.Internet()
	b.s = &Server{Creds: func() Credentials { return Credentials{User: "owner", Hash: h} },
		Ports: func() []uint16 { return DefaultPorts }, Now: time.Now, After: time.After,
		Own: func() []netip.Addr { return []netip.Addr{reserved.IPv4(reserved.BlockInternet, 1)} },
		Allow: func(a netip.Addr, own []netip.Addr) bool {
			return internet.Contains(a) && a != own[0] || Allowed(a, own)
		},
		Resolve: func(_ context.Context, h string) ([]netip.Addr, error) {
			switch h {
			case "site.test":
				return []netip.Addr{reserved.IPv4(reserved.BlockInternet, 9)}, nil
			case "inside.test":
				return []netip.Addr{netip.AddrFrom4([4]byte{10, 0, 0, 9})}, nil
			}
			return nil, errors.New("nx")
		},
		Dial: func(ctx context.Context, _ netip.AddrPort) (net.Conn, error) {
			b.dialed.Add(1)
			var d net.Dialer
			return d.DialContext(ctx, "tcp", echo.Addr().String())
		}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = b.s.Serve(ctx, ln) }()
	b.addr = ln.Addr().String()
	return b
}

func (b *bed) ask(t *testing.T, head string) (string, net.Conn) {
	l, c, _ := b.askR(t, head)
	return l, c
}

func (b *bed) askR(t *testing.T, head string) (string, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", b.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_, _ = io.WriteString(c, head)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReader(c)
	line, _ := r.ReadString('\n')
	return strings.TrimSpace(line), c, r
}

func auth(u, p string) string {
	return "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(u+":"+p)) + "\r\n"
}

func TestServerFlow(t *testing.T) {
	b := newBed(t)
	ok := auth("owner", "pw")
	if l, _ := b.ask(t, "CONNECT site.test:443 HTTP/1.1\r\n\r\n"); !strings.HasPrefix(l, "HTTP/1.1 407") {
		t.Fatalf("no credentials: %s", l)
	}
	if l, _ := b.ask(t, "GET http://site.test/ HTTP/1.1\r\n"+ok+"\r\n"); !strings.HasPrefix(l, "HTTP/1.1 405") {
		t.Fatalf("plain HTTP: %s", l)
	}
	for _, target := range []string{"inside.test:443", "127.0.0.1:443", "[::ffff:10.0.0.1]:443", "site.test:22"} {
		if l, _ := b.ask(t, "CONNECT "+target+" HTTP/1.1\r\n"+ok+"\r\n"); !strings.HasPrefix(l, "HTTP/1.1 403") {
			t.Fatalf("%s: %s", target, l)
		}
	}
	if b.dialed.Load() != 0 {
		t.Fatal("a refused target was dialled")
	}
	l, c, r := b.askR(t, "CONNECT site.test:443 HTTP/1.1\r\n"+ok+"\r\n")
	if !strings.HasPrefix(l, "HTTP/1.1 200") {
		t.Fatalf("tunnel: %s", l)
	}
	_, _ = r.ReadString('\n') // the empty line
	_, _ = io.WriteString(c, "ping\n")
	if got, _ := r.ReadString('\n'); got != "ping\n" {
		t.Fatalf("echo %q", got)
	}
}

// The plain-HTTP request with credentials is refused before anything is dialled: the password
// never reaches a site.
func TestNoCredentialLeak(t *testing.T) {
	b := newBed(t)
	b.ask(t, "GET http://site.test/ HTTP/1.1\r\n"+auth("owner", "pw")+"\r\n")
	if b.dialed.Load() != 0 {
		t.Fatal("plain HTTP was forwarded")
	}
}

func TestLockoutOverTheWire(t *testing.T) {
	b := newBed(t)
	for range FailMax {
		b.ask(t, "CONNECT site.test:443 HTTP/1.1\r\n"+auth("owner", "bad")+"\r\n")
	}
	if l, _ := b.ask(t, "CONNECT site.test:443 HTTP/1.1\r\n"+auth("owner", "pw")+"\r\n"); !strings.HasPrefix(l, "HTTP/1.1 407") {
		t.Fatalf("the right password inside the lock: %s", l)
	}
	if st := b.s.Stats(); st.Locked != 1 || st.AuthFailed != FailMax {
		t.Fatalf("%+v", st)
	}
}

func TestLimits(t *testing.T) {
	b := newBed(t)
	var conns []net.Conn
	for range MaxPerClient {
		c, err := net.Dial("tcp", b.addr)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for b.s.Stats().Active < MaxPerClient {
		time.Sleep(time.Millisecond)
	}
	if l, _ := b.ask(t, "CONNECT site.test:443 HTTP/1.1\r\n\r\n"); !strings.HasPrefix(l, "HTTP/1.1 503") {
		t.Fatalf("over the per-client cap: %s", l)
	}
}

// Stopping frees the port (KF-0203).
func TestStopFreesPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = (&Server{}).Serve(ctx, ln); close(done) }()
	cancel()
	<-done
	ln2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("port still held: %v", err)
	}
	_ = ln2.Close()
}

// The cache takes a pair the slow check accepted, and only for the hash it was checked against.
func TestCheckerCache(t *testing.T) {
	var k checker
	c := Credentials{User: "owner", Hash: hashOf(t, "pw")}
	rnd := func(p []byte) error { p[0] = 1; return nil }
	if k.check(c, "owner", "nope", rnd) || !k.check(c, "owner", "pw", rnd) || !k.check(c, "owner", "pw", rnd) || k.check(c, "owner", "pw2", rnd) {
		t.Fatal("cache")
	}
	c2 := Credentials{User: "owner", Hash: hashOf(t, "other")}
	if k.check(c2, "owner", "pw", rnd) {
		t.Fatal("a cached pair outlived its hash")
	}
}
