package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/netx"
)

// The --net workload (package SPD-1, brief SPD-1 D3): the calls the speed engines make, through
// internal/netx pinned to lo, so that router:seccomp-trace sees each of them after the first
// seccomp call: socket in its TCP and UDP forms (and Go's IPv6 probe), setsockopt
// SO_BINDTODEVICE, TCP_NODELAY and the keep-alive options, SO_BROADCAST, connect, sendto,
// recvfrom and recvmsg. The TCP listener is made with plain system calls (Go's Listen would set
// SO_REUSEADDR, which the filter refuses and no engine needs).

// netBound bounds the whole workload.
const netBound = 10 * time.Second

const probeLink = "lo"

// errNoDeadline: the clock's context carries no deadline, so the sockets would wait for ever.
var errNoDeadline = errors.New("jailprobe: the workload's context has no deadline")

func netWorkload(parent context.Context, clk clock.Clock) error {
	ctx, cancel := clk.WithTimeout(parent, netBound)
	defer cancel()
	d, err := netx.Pinned(probeLink)
	if err != nil {
		return err
	}
	// The sockets' deadline is the context's: a time.Time with Go's monotonic reading. One made
	// from clk.Wall() has none (UTC() strips it), so a step of the wall clock between the reading
	// and SetDeadline moved it: forward by netBound or more, and every read timed out at once
	// (FIX-netxdl).
	deadline, ok := ctx.Deadline()
	if !ok {
		return errNoDeadline
	}
	return errors.Join(tcpRound(ctx, d, deadline, inet4()), tcpRound(ctx, d, deadline, inet6()), udpRound(ctx, d, deadline))
}

// family is one address family of the TCP round: its listener's socket address and network.
type family struct {
	domain  int
	sa      syscall.Sockaddr
	network string
}

// The two families of the TCP round (SPD-1 round 2, F8: an AF_INET6 dial is in the trace too).
func inet4() family {
	return family{syscall.AF_INET, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}, "tcp4"}
}

func inet6() family {
	return family{syscall.AF_INET6, &syscall.SockaddrInet6{Addr: [16]byte{15: 1}}, "tcp6"}
}

// tcpRound: a connection to a loopback listener, one byte each way.
func tcpRound(ctx context.Context, d netx.Dialer, deadline time.Time, fam family) error {
	ln, err := rawListener(fam)
	if err != nil {
		return fmt.Errorf("listener: %w", err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _ = c.Write([]byte{'t'})
			_ = c.Close()
		}
	}()
	c, err := d.DialContext(ctx, fam.network, ln.Addr().String())
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(deadline)
	buf := make([]byte, 1)
	if _, err := c.Read(buf); err != nil || buf[0] != 't' {
		return fmt.Errorf("tcp read %q: %w", buf, err)
	}
	return nil
}

// rawListener is a TCP listener on the family's loopback address made with socket, bind and
// listen only.
func rawListener(fam family) (net.Listener, error) {
	fd, err := syscall.Socket(fam.domain, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "probe-listener") // #nosec G115 -- a descriptor fits uintptr
	defer func() { _ = f.Close() }()
	if err := syscall.Bind(fd, fam.sa); err != nil {
		return nil, err
	}
	if err := syscall.Listen(fd, 1); err != nil {
		return nil, err
	}
	return net.FileListener(f)
}

// udpRound: a connected socket (write, read) against an unconnected one (recvfrom, sendto,
// recvmsg).
func udpRound(ctx context.Context, d netx.Dialer, deadline time.Time) error {
	srv, err := d.ListenUDP(ctx, "udp4")
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	_ = srv.SetDeadline(deadline)
	port := srv.LocalAddr().(*net.UDPAddr).Port
	cl, err := d.DialUDP(ctx, "udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer func() { _ = cl.Close() }()
	_ = cl.SetDeadline(deadline)
	buf := make([]byte, 8)
	if _, err := cl.Write([]byte("a")); err != nil {
		return err
	}
	_, from, err := srv.ReadFrom(buf)
	if err != nil {
		return fmt.Errorf("recvfrom: %w", err)
	}
	if _, err := srv.WriteTo([]byte("b"), from); err != nil {
		return fmt.Errorf("sendto: %w", err)
	}
	if _, err := cl.Read(buf); err != nil {
		return err
	}
	if _, err := cl.Write([]byte("c")); err != nil {
		return err
	}
	if _, _, _, _, err := srv.ReadMsgUDP(buf, make([]byte, 64)); err != nil {
		return fmt.Errorf("recvmsg: %w", err)
	}
	return nil
}
