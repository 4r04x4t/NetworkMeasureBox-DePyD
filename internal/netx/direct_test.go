//go:build linux

package netx

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
)

// M-04a section 6: the direct dialer connects like DialContext, gives a *net.TCPConn (for
// TCP_INFO), binds when pinned and only then, and its errors are net's (never a DNS error).
func TestDialDirect(t *testing.T) {
	addr := tcpServer(t)
	rec := &recorder{}
	for _, d := range []Dialer{{bind: rec.bind}, {Link: "lo", bind: rec.bind}} {
		c, err := d.DialDirect(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatalf("link %q: %v", d.Link, err)
		}
		if _, ok := c.(*net.TCPConn); !ok {
			t.Errorf("a %T", c)
		}
		buf := make([]byte, 2)
		if _, err := c.Read(buf); err != nil || string(buf) != "hi" {
			t.Errorf("read %q %v", buf, err)
		}
		_ = c.Close()
	}
	if got := rec.seen(); len(got) != 1 || got[0] != "lo" {
		t.Errorf("binds %v", got)
	}
	rec.fail = errors.New("refused")
	if _, err := (Dialer{Link: "lo", bind: rec.bind}).DialDirect(t.Context(), "tcp", addr); err == nil {
		t.Error("a failed bind dialled")
	}
}

func TestDialDirectRefusals(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	_, err = Dialer{}.DialDirect(t.Context(), "tcp4", closed)
	var op *net.OpError
	var dns *net.DNSError
	if !errors.As(err, &op) || errors.As(err, &dns) || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("closed port: %v", err)
	}
	for _, bad := range [][2]string{{"tcp", "localhost:80"}, {"udp", "127.0.0.1:80"}, {"tcp6", "127.0.0.1:80"}, {"tcp", "127.0.0.1:0"}} {
		if _, err := (Dialer{}).DialDirect(t.Context(), bad[0], bad[1]); err == nil {
			t.Errorf("%v dialled", bad)
		}
	}
	if _, err := (Dialer{Link: "a/b"}).DialDirect(t.Context(), "tcp", tcpServer(t)); !errors.Is(err, ErrBadLink) {
		t.Errorf("bad link: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Dialer{}).DialDirect(ctx, "tcp", tcpServer(t)); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// The direct dialer arms the poller before connect: a connection that completes before the
// poller is armed would never be seen (found in M-04a: about one dial in thirty on loopback).
func TestDialDirectManyConnects(t *testing.T) {
	addr := tcpServer(t)
	for i := range 300 {
		c, err := Dialer{}.DialDirect(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		_ = c.Close()
	}
}
