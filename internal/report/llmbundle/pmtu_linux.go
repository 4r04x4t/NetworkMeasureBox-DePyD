//go:build linux && !router

package llmbundle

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

// The path MTU probe (Python's DF pings, "ping -M do -s 1472"): echo requests of 1500, 1492 and
// 84 bytes on an ICMP "ping" socket (no raw socket, no capability, no outside tool) with
// IP_RECVERR, so that a router's "fragmentation needed" comes to the error queue with the MTU it
// names. The kernel's own path MTU for the route (IP_MTU) is read first: when it already knows a
// smaller one, a large echo would be cut into fragments and prove nothing.

const (
	ipHeader     = 20
	icmpHeader   = 8
	fullMTU      = 1500
	smallPayload = 56
	pmtuWait     = time.Second
	pmtuBuf      = 2048
	pmtuOOB      = 256
	// struct sock_extended_err (linux/errqueue.h): ee_errno u32, ee_origin, ee_type, ee_code,
	// ee_pad, ee_info u32 (the MTU of EMSGSIZE), ee_data u32.
	extErrLen   = 16
	extOrigin   = 4
	extInfo     = 8
	originLocal = 1
	originICMP4 = 2
	icmpEcho    = 8
	icmpReply   = 0
	seqOffset   = 6
)

var errNotV4 = errors.New("path MTU: only IPv4")

// pmtuSock is one ICMP echo socket connected to the destination.
type pmtuSock struct {
	clk clock.Clock
	f   *os.File
	rc  syscall.RawConn
	buf []byte
	oob []byte
}

// PMTU finds the path MTU towards dst.
func PMTU(ctx context.Context, clk clock.Clock, dst netip.Addr) (PMTUResult, error) {
	if !dst.Is4() {
		return PMTUResult{}, errNotV4
	}
	s, err := openPMTU(clk, dst)
	if err != nil {
		return PMTUResult{}, err
	}
	defer func() { _ = s.f.Close() }()
	if m := s.kernelMTU(); m > 0 && m < fullMTU {
		return PMTUResult{PMTU: m, Evidence: PMTUFragNeed}, nil
	}
	for i, size := range []int{fullMTU, pppoeMTU} {
		ok, mtu, err := s.echo(ctx, uint16(i+1), size-ipHeader-icmpHeader)
		switch {
		case err != nil:
			return PMTUResult{}, err
		case mtu > 0:
			return PMTUResult{PMTU: mtu, Evidence: PMTUFragNeed}, nil
		case ok:
			return PMTUResult{PMTU: size, Evidence: PMTUPassed}, nil
		}
	}
	if ok, _, err := s.echo(ctx, 3, smallPayload); err != nil || !ok {
		return PMTUResult{Evidence: PMTUNoAnswer}, err
	}
	return PMTUResult{Evidence: PMTUNoEvidenc}, nil
}

func openPMTU(clk clock.Clock, dst netip.Addr) (*pmtuSock, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, syscall.IPPROTO_ICMP)
	if err != nil {
		return nil, err
	}
	if err := syscall.SetsockoptInt(fd, syscall.IPPROTO_IP, syscall.IP_RECVERR, 1); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	if err := syscall.Connect(fd, &syscall.SockaddrInet4{Addr: dst.As4()}); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	s := &pmtuSock{clk: clk, f: os.NewFile(uintptr(fd), "pmtu"), buf: make([]byte, pmtuBuf), oob: make([]byte, pmtuOOB)}
	if s.rc, err = s.f.SyscallConn(); err != nil {
		_ = s.f.Close()
		return nil, err
	}
	return s, nil
}

// kernelMTU is the route's path MTU as the kernel knows it; 0 unknown.
func (s *pmtuSock) kernelMTU() int {
	var v int
	var gerr error
	if err := s.rc.Control(func(fd uintptr) { v, gerr = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_MTU) }); err != nil || gerr != nil {
		return 0
	}
	return v
}

// echo sends one request with payload bytes and waits pmtuWait: answered, or the MTU a router or
// the kernel named.
func (s *pmtuSock) echo(ctx context.Context, seq uint16, payload int) (bool, int, error) {
	pkt := make([]byte, icmpHeader+payload)
	pkt[0] = icmpEcho
	binary.BigEndian.PutUint16(pkt[seqOffset:], seq)
	var serr error
	err := s.rc.Write(func(fd uintptr) bool {
		_, serr = syscall.Write(int(fd), pkt)
		return !errors.Is(serr, syscall.EAGAIN)
	})
	if errors.Is(serr, syscall.EMSGSIZE) {
		return false, s.kernelMTU(), nil
	}
	if err = errors.Join(err, serr); err != nil {
		return false, 0, err
	}
	if err := s.f.SetReadDeadline(s.clk.Wall().Add(pmtuWait)); err != nil {
		return false, 0, err
	}
	stop := context.AfterFunc(ctx, func() { _ = s.f.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	return s.await(ctx, seq)
}

func (s *pmtuSock) await(ctx context.Context, seq uint16) (bool, int, error) {
	for {
		ok, mtu, err := s.readOne(seq)
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			return false, 0, ctx.Err()
		case err != nil:
			return false, 0, err
		case ok || mtu > 0:
			return ok, mtu, nil
		}
	}
}

// readOne reads the error queue, then the data.
func (s *pmtuSock) readOne(seq uint16) (ok bool, mtu int, err error) {
	err = s.rc.Read(func(fd uintptr) bool {
		_, oobn, _, _, e := syscall.Recvmsg(int(fd), s.buf, s.oob, syscall.MSG_ERRQUEUE)
		if e == nil {
			mtu = mtuOfControl(s.oob[:oobn])
			return true
		}
		n, _, e := syscall.Recvfrom(int(fd), s.buf, 0)
		if errors.Is(e, syscall.EAGAIN) {
			return false
		}
		ok = e == nil && n >= icmpHeader && s.buf[0] == icmpReply && binary.BigEndian.Uint16(s.buf[seqOffset:]) == seq
		return true
	})
	return ok, mtu, err
}

// mtuOfControl is the MTU of an EMSGSIZE in an IP_RECVERR control message; 0 none.
func mtuOfControl(oob []byte) int {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return 0
	}
	for _, m := range msgs {
		if m.Header.Level == syscall.IPPROTO_IP && m.Header.Type == syscall.IP_RECVERR {
			return mtuOfExtErr(m.Data)
		}
	}
	return 0
}

// mtuOfExtErr reads a struct sock_extended_err: an EMSGSIZE of ICMP or local origin names the
// MTU in ee_info (native byte order); anything else is 0.
func mtuOfExtErr(b []byte) int {
	if len(b) < extErrLen || binary.NativeEndian.Uint32(b) != uint32(syscall.EMSGSIZE) {
		return 0
	}
	if o := b[extOrigin]; o != originICMP4 && o != originLocal {
		return 0
	}
	mtu := binary.NativeEndian.Uint32(b[extInfo:])
	if mtu < smallPayload+ipHeader+icmpHeader || mtu > fullMTU*64 {
		return 0
	}
	return int(mtu)
}
