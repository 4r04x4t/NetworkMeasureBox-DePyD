//go:build linux

package trace

import (
	"encoding/binary"
	"net/netip"
	"syscall"
)

// extErr is the part of a struct sock_extended_err the trace uses.
type extErr struct {
	typ, code byte
	offender  netip.Addr
}

// parseExtErr reads an IP_RECVERR / IPV6_RECVERR control message: only errors of ICMP origin
// count. The offender's address follows the struct as a sockaddr whose family is in the host's
// byte order (binary.NativeEndian: the MIPS router is big-endian).
func parseExtErr(b []byte) (extErr, bool) {
	if len(b) < eeLen || (b[eeOriginOff] != originICMP && b[eeOriginOff] != originICMP6) {
		return extErr{}, false
	}
	e := extErr{typ: b[eeTypeOff], code: b[eeCodeOff]}
	sa := b[eeLen:]
	if len(sa) < saFamilyLen {
		return e, true
	}
	switch binary.NativeEndian.Uint16(sa) {
	case syscall.AF_INET:
		if len(sa) >= sa4AddrOff+4 {
			e.offender = netip.AddrFrom4([4]byte(sa[sa4AddrOff : sa4AddrOff+4]))
		}
	case syscall.AF_INET6:
		if len(sa) >= sa6AddrOff+16 {
			e.offender = netip.AddrFrom16([16]byte(sa[sa6AddrOff : sa6AddrOff+16]))
		}
	}
	return e, true
}

// kindOf is the reply kind of an ICMP error.
func kindOf(v6 bool, typ, code byte) Kind {
	timeExc, unreach, portUnr := byte(icmp4TimeExc), byte(icmp4Unreach), byte(icmp4PortUnr)
	if v6 {
		timeExc, unreach, portUnr = icmp6TimeExc, icmp6Unreach, icmp6PortUnr
	}
	switch {
	case typ == timeExc:
		return KindTimeExceeded
	case typ == unreach && code == portUnr:
		return KindReached
	case typ == unreach:
		return KindUnreachable
	}
	return KindNone
}

// probeSeq is the sequence of the probe an error-queue message is about (-1: none of ours): the
// UDP destination port, or the quoted echo request's sequence.
func probeSeq(udp, v6 bool, quoted []byte, port int) int {
	if udp {
		if port <= basePort || port > basePort+MaxHops*ProbesPerHop {
			return -1
		}
		return port - basePort
	}
	want := byte(icmp4Echo)
	if v6 {
		want = icmp6Echo
	}
	if len(quoted) < echoHeadLen || quoted[0] != want {
		return -1
	}
	return int(echoSeq(quoted))
}

func echoSeq(b []byte) uint16 { return binary.BigEndian.Uint16(b[echoSeqOffset:]) }
