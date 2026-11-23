package netx

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"syscall"
	"testing"
)

// recorder counts the binds a dialer makes and can fail them.
type recorder struct {
	mu    sync.Mutex
	links []string
	fail  error
}

func (r *recorder) bind(fd int, link string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if fd < 0 {
		return errors.New("bad descriptor")
	}
	r.links = append(r.links, link)
	return r.fail
}

func (r *recorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.links...)
}

func tcpServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("hi"))
			_ = c.Close()
		}
	}()
	return ln.Addr().String()
}

// SPD1-R8: a pinned dialer binds every socket once to its link before connect; an unbound one
// never binds; a failed bind fails the dial.
func TestDialBindsWhenPinned(t *testing.T) {
	addr := tcpServer(t)
	rec := &recorder{}
	d := Dialer{Link: "lo", bind: rec.bind}
	c, err := d.DialContext(t.Context(), "tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := c.Read(buf); err != nil || string(buf) != "hi" {
		t.Fatalf("read %q %v", buf, err)
	}
	_ = c.Close()
	if got := rec.seen(); len(got) != 1 || got[0] != "lo" {
		t.Fatalf("binds %v, want [lo]", got)
	}
	plain := &recorder{}
	c, err = Dialer{bind: plain.bind}.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if got := plain.seen(); len(got) != 0 {
		t.Fatalf("an unbound dialer bound: %v", got)
	}
	rec.fail = syscall.ENODEV
	if _, err := d.DialContext(t.Context(), "tcp4", addr); !errors.Is(err, syscall.ENODEV) {
		t.Fatalf("failed bind: %v", err)
	}
}

// SPD1-R8: only IP literals with a port, of the network's family; no zone, no port 0, no
// unspecified, multicast or mapped address; only the networks of the dialer.
func TestCheckAddr(t *testing.T) {
	good := [][2]string{{"tcp", "192.0.2.1:5201"}, {"tcp4", "192.0.2.1:80"}, {"tcp6", "[2001:db8::1]:5201"},
		{"udp", "[2001:db8::1]:53"}, {"udp4", "198.51.100.7:53"}, {"tcp", "[2001:db8::2]:1"}}
	for _, g := range good {
		if _, err := checkAddr(g[0], g[1], g[0][:3]); err != nil {
			t.Errorf("%s %s: %v", g[0], g[1], err)
		}
	}
	multicast := netip.AddrPortFrom(netip.AddrFrom4([4]byte{224, 0, 0, 1}), 53).String()
	zoned := netip.AddrPortFrom(netip.AddrFrom16([16]byte{0: 0xfe, 1: 0x80, 15: 1}).WithZone("eth0"), 80).String()
	mapped := netip.AddrPortFrom(netip.AddrFrom16(netip.MustParseAddr("192.0.2.1").As16()), 80).String()
	bad := [][2]string{{"tcp", "speed.test:5201"}, {"tcp", "192.0.2.1"}, {"tcp", "192.0.2.1:0"}, {"tcp", "0.0.0.0:80"},
		{"tcp", "[::]:80"}, {"udp", multicast}, {"tcp", zoned}, {"tcp4", "[2001:db8::1]:80"},
		{"tcp6", "192.0.2.1:80"}, {"tcp", mapped}, {"tcp", "192.0.2.1:65536"}, {"tcp", " 192.0.2.1:80"}}
	for _, b := range bad {
		if _, err := checkAddr(b[0], b[1], b[0][:3]); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%s %s: %v, want a refusal", b[0], b[1], err)
		}
	}
	for _, n := range []string{"ip", "unix", "tcp5", "udp", ""} {
		if _, err := checkAddr(n, "192.0.2.1:80", "tcp"); !errors.Is(err, ErrBadNetwork) {
			t.Errorf("network %q: %v", n, err)
		}
	}
	if _, err := (Dialer{}).ListenUDP(t.Context(), "udp"); !errors.Is(err, ErrBadNetwork) {
		t.Errorf("ListenUDP udp: %v", err)
	}
}

// SPD1-R3, R8: a connected UDP socket (read/write) and an unconnected one (sendto, recvfrom,
// recvmsg), both pinned to lo with the real SO_BINDTODEVICE.
func TestUDPRoundTrip(t *testing.T) {
	d, err := Pinned("lo")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	srv, err := d.ListenUDP(ctx, "udp4")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	port := srv.LocalAddr().(*net.UDPAddr).Port
	cl, err := d.DialUDP(ctx, "udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cl.Close() }()
	if _, err := cl.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, from, err := srv.ReadFrom(buf)
	if err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("ReadFrom %q %v", buf[:n], err)
	}
	if _, err := srv.WriteTo([]byte("pong"), from); err != nil {
		t.Fatal(err)
	}
	if n, err = cl.Read(buf); err != nil || string(buf[:n]) != "pong" {
		t.Fatalf("Read %q %v", buf[:n], err)
	}
	if _, err := cl.Write([]byte("again")); err != nil {
		t.Fatal(err)
	}
	oob := make([]byte, 64)
	n, _, _, _, err = srv.ReadMsgUDP(buf, oob)
	if err != nil || string(buf[:n]) != "again" {
		t.Fatalf("ReadMsgUDP %q %v", buf[:n], err)
	}
}

// SPD1-R12: an unprivileged process binds a fresh socket to a link (kernel 5.7 and later: the
// capability is asked only when the socket is bound already). Re-binding it is what needs
// CAP_NET_RAW, which NET-min never does: checked when the test runs without it.
func TestBindToDeviceUnprivileged(t *testing.T) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Close(fd) }()
	if err := bindToDevice(fd, "lo"); err != nil {
		t.Fatalf("first bind as uid %d: %v", os.Getuid(), err)
	}
	err = bindToDevice(fd, "lo")
	if os.Getuid() != 0 && !errors.Is(err, syscall.EPERM) {
		t.Fatalf("re-bind without CAP_NET_RAW: %v, want EPERM", err)
	}
	t.Logf("uid %d: first bind ok, re-bind %v", os.Getuid(), err)
}

// The dial is bounded by its context.
func TestDialCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	addr := tcpServer(t)
	if _, err := (Dialer{}).DialContext(ctx, "tcp4", addr); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled dial: %v", err)
	}
}
