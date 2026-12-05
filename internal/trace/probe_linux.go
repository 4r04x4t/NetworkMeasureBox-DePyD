//go:build linux

package trace

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"syscall"
	"time"

	"nmb/internal/clock"
)

// The prober over datagram sockets (least privilege): a UDP socket, or an ICMP "ping" socket
// (needs only a group inside net.ipv4.ping_group_range, as the probe's socket), with IP_RECVERR
// so that the ICMP errors routers send back (time exceeded, unreachable) come to the socket's
// error queue with the router's address. No raw socket, no capability, no outside tool.
const (
	basePort    = 33434 // the traditional first UDP traceroute port
	payloadLen  = 16
	echoHeadLen = 8
	readBufLen  = 512
	oobLen      = 128
	recvErrOn   = 1
	// The sixteen bytes of struct sock_extended_err (linux/errqueue.h) before the offender's
	// address: ee_errno (4), ee_origin, ee_type, ee_code, ee_pad, ee_info (4), ee_data (4).
	eeLen       = 16
	eeOriginOff = 4
	eeTypeOff   = 5
	eeCodeOff   = 6
	// The origins of an ICMP error.
	originICMP  = 2
	originICMP6 = 3
	// The offender's sockaddr: family (native order), then the address at its offset.
	saFamilyLen   = 2
	sa4AddrOff    = 4
	sa6AddrOff    = 8
	icmp4Echo     = 8
	icmp4Reply    = 0
	icmp4Unreach  = 3
	icmp4PortUnr  = 3
	icmp4TimeExc  = 11
	icmp6Echo     = 128
	icmp6Reply    = 129
	icmp6Unreach  = 1
	icmp6PortUnr  = 4
	icmp6TimeExc  = 3
	echoSeqOffset = 6
)

type sockProber struct {
	clk  clock.Clock
	f    *os.File
	rc   syscall.RawConn
	udp  bool
	v6   bool
	dst  netip.Addr
	buf  []byte
	oob  []byte
	send []byte
}

// LinuxOpener opens datagram probers.
func LinuxOpener(clk clock.Clock) Opener {
	return func(method string, dst netip.Addr) (Prober, error) { return openSock(clk, method, dst) }
}

func openSock(clk clock.Clock, method string, dst netip.Addr) (*sockProber, error) {
	p := &sockProber{clk: clk, udp: method == MethodUDP, v6: !dst.Is4(), dst: dst,
		buf: make([]byte, readBufLen), oob: make([]byte, oobLen), send: make([]byte, payloadLen)}
	domain, proto, level, opt := syscall.AF_INET, syscall.IPPROTO_ICMP, syscall.IPPROTO_IP, syscall.IP_RECVERR
	if p.v6 {
		domain, proto, level, opt = syscall.AF_INET6, syscall.IPPROTO_ICMPV6, syscall.IPPROTO_IPV6, syscall.IPV6_RECVERR
	}
	if p.udp {
		proto = 0
	}
	fd, err := syscall.Socket(domain, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, proto)
	if err != nil {
		return nil, err
	}
	if err := syscall.SetsockoptInt(fd, level, opt, recvErrOn); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	p.f = os.NewFile(uintptr(fd), "trace")
	if p.rc, err = p.f.SyscallConn(); err != nil {
		_ = p.f.Close()
		return nil, err
	}
	return p, nil
}

func (p *sockProber) Close() error { return p.f.Close() }

// Probe sends one probe with hop limit ttl and waits for its answer.
func (p *sockProber) Probe(ctx context.Context, ttl int, seq uint16) (Reply, error) {
	if err := p.sendProbe(ttl, seq); err != nil {
		return Reply{}, err
	}
	t0 := p.clk.Mono()
	if err := p.f.SetReadDeadline(p.clk.Wall().Add(ProbeWait)); err != nil {
		return Reply{}, err
	}
	// a deadline in the past wakes the waiting read at once
	stop := context.AfterFunc(ctx, func() { _ = p.f.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	for {
		r, match, err := p.readOne(seq)
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			return Reply{}, ctx.Err()
		case err != nil:
			return Reply{}, err
		case match:
			r.RTT = p.clk.Mono().Sub(t0)
			return r, nil
		}
	}
}

func (p *sockProber) sendProbe(ttl int, seq uint16) error {
	level, opt := syscall.IPPROTO_IP, syscall.IP_TTL
	if p.v6 {
		level, opt = syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS
	}
	var serr error
	err := p.rc.Control(func(fd uintptr) { serr = syscall.SetsockoptInt(int(fd), level, opt, ttl) })
	if err == nil && serr == nil {
		err = p.rc.Write(func(fd uintptr) bool {
			serr = syscall.Sendto(int(fd), p.packet(seq), 0, p.sockaddr(seq))
			return !errors.Is(serr, syscall.EAGAIN)
		})
	}
	return errors.Join(err, serr)
}

// packet is the probe's bytes: an echo request (the kernel sets identifier and checksum) or
// the UDP payload; the sequence is in the echo header or in the UDP destination port.
func (p *sockProber) packet(seq uint16) []byte {
	clear(p.send)
	if !p.udp {
		p.send[0] = icmp4Echo
		if p.v6 {
			p.send[0] = icmp6Echo
		}
		binary.BigEndian.PutUint16(p.send[echoSeqOffset:], seq)
	}
	return p.send
}

func (p *sockProber) sockaddr(seq uint16) syscall.Sockaddr {
	port := 0
	if p.udp {
		port = basePort + int(seq)
	}
	if p.v6 {
		return &syscall.SockaddrInet6{Port: port, Addr: p.dst.As16()}
	}
	return &syscall.SockaddrInet4{Port: port, Addr: p.dst.As4()}
}

// readOne reads the error queue, then the data; match says the read was seq's answer.
func (p *sockProber) readOne(seq uint16) (Reply, bool, error) {
	var r Reply
	var match bool
	err := p.rc.Read(func(fd uintptr) bool {
		n, oobn, _, from, err := syscall.Recvmsg(int(fd), p.buf, p.oob, syscall.MSG_ERRQUEUE)
		if err == nil {
			r, match = p.fromErrQueue(p.buf[:n], p.oob[:oobn], from, seq)
			return true
		}
		n, from, err = syscall.Recvfrom(int(fd), p.buf, 0)
		if errors.Is(err, syscall.EAGAIN) {
			return false
		}
		if err == nil {
			r, match = p.fromData(p.buf[:n], from, seq)
		}
		return true // an error the kernel reported is in the queue: read again
	})
	return r, match, err
}

func (p *sockProber) fromErrQueue(data, oob []byte, from syscall.Sockaddr, seq uint16) (Reply, bool) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return Reply{}, false
	}
	for _, m := range msgs {
		if !isRecvErr(m.Header.Level, m.Header.Type) {
			continue
		}
		e, ok := parseExtErr(m.Data)
		if !ok || probeSeq(p.udp, p.v6, data, portOf(from)) != int(seq) {
			return Reply{}, false
		}
		k := kindOf(p.v6, e.typ, e.code)
		if k == KindReached && (!p.udp || e.offender != p.dst) {
			k = KindUnreachable
		}
		return Reply{Kind: k, From: e.offender}, k != KindNone
	}
	return Reply{}, false
}

func (p *sockProber) fromData(data []byte, from syscall.Sockaddr, seq uint16) (Reply, bool) {
	want := byte(icmp4Reply)
	if p.v6 {
		want = icmp6Reply
	}
	if p.udp || len(data) < echoHeadLen || data[0] != want || echoSeq(data) != seq {
		return Reply{}, false
	}
	return Reply{Kind: KindReached, From: addrOf(from)}, true
}

func isRecvErr(level, typ int32) bool {
	return (level == syscall.IPPROTO_IP && typ == syscall.IP_RECVERR) ||
		(level == syscall.IPPROTO_IPV6 && typ == syscall.IPV6_RECVERR)
}

func portOf(sa syscall.Sockaddr) int {
	switch a := sa.(type) {
	case *syscall.SockaddrInet4:
		return a.Port
	case *syscall.SockaddrInet6:
		return a.Port
	}
	return -1
}

func addrOf(sa syscall.Sockaddr) netip.Addr {
	switch a := sa.(type) {
	case *syscall.SockaddrInet4:
		return netip.AddrFrom4(a.Addr)
	case *syscall.SockaddrInet6:
		return netip.AddrFrom16(a.Addr).Unmap()
	}
	return netip.Addr{}
}
