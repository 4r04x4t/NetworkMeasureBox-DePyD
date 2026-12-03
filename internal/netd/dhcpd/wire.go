// Package dhcpd is router mode's DHCPv4 server for the LAN, inside nmb-netd (package N-03 part
// 5, from brief N-05 4.1, 4.4 and 4.5). It runs no program: the orchestrator keeps every part of
// router mode inside nmb-netd, so the brief's dnsmasq is replaced by this small authoritative
// server (KF-0206) on a UDP socket bound to the LAN link. Replies to a client without an address
// are broadcast (RFC 2131 4.1), which needs neither a raw socket nor an ARP entry: the only
// capability it adds is CAP_NET_BIND_SERVICE for ports 67 and 68. Before it serves, a probe
// from port 68 asks whether another server answers on the link (N-05 Q1, its recommendation):
// then it does not serve and says so; a server that appears later is a warning only.
package dhcpd

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"time"
)

// Message types (RFC 2132 9.6).
const (
	Discover byte = 1
	Offer    byte = 2
	Request  byte = 3
	Decline  byte = 4
	Ack      byte = 5
	Nak      byte = 6
	Release  byte = 7
	Inform   byte = 8
)

const (
	fixedLen   = 236
	cookieLen  = 4
	minReply   = 300
	maxMessage = 1500
	flagBcast  = 0x8000
)

var cookie = [4]byte{99, 130, 83, 99}

// Msg is a checked BOOTP message with the options the server uses.
type Msg struct {
	Op       byte
	Type     byte
	XID      uint32
	Flags    uint16
	CIAddr   netip.Addr
	YIAddr   netip.Addr
	GIAddr   netip.Addr
	CHAddr   [6]byte
	ReqIP    netip.Addr // option 50
	ServerID netip.Addr // option 54
	Hostname string     // option 12, checked by cleanHost; "" when absent or not a host name
}

var errShort = errors.New("dhcp: short or malformed")

// Parse checks a message: length, htype 1, hlen 6, the cookie and every option's bounds; exactly
// one message type of length 1. Option overload (52) is not followed: a request needs none of
// the fields it would put there.
func Parse(b []byte) (Msg, error) {
	if len(b) < fixedLen+cookieLen || len(b) > maxMessage || b[1] != 1 || b[2] != 6 || [4]byte(b[236:240]) != cookie {
		return Msg{}, errShort
	}
	m := Msg{Op: b[0], XID: binary.BigEndian.Uint32(b[4:8]), Flags: binary.BigEndian.Uint16(b[10:12]),
		CIAddr: addr4(b[12:16]), YIAddr: addr4(b[16:20]), GIAddr: addr4(b[24:28])}
	copy(m.CHAddr[:], b[28:34])
	if err := m.options(b[240:]); err != nil {
		return Msg{}, err
	}
	if m.Type == 0 {
		return Msg{}, errors.New("dhcp: no message type")
	}
	return m, nil
}

func (m *Msg) options(o []byte) error {
	types := 0
	for i := 0; i < len(o); {
		code := o[i]
		if code == 0 {
			i++
			continue
		}
		if code == 255 {
			break
		}
		rest := o[i+1:]
		if len(rest) == 0 || int(rest[0]) >= len(rest) {
			return errShort
		}
		v := rest[1 : 1+int(rest[0])]
		i += 2 + len(v)
		switch {
		case code == 53 && len(v) == 1:
			m.Type, types = v[0], types+1
		case code == 53:
			return errShort
		case code == 50 && len(v) == 4:
			m.ReqIP = addr4(v)
		case code == 54 && len(v) == 4:
			m.ServerID = addr4(v)
		case code == 12:
			m.Hostname = cleanHost(v)
		}
	}
	if types > 1 {
		return errors.New("dhcp: two message types")
	}
	return nil
}

func addr4(b []byte) netip.Addr {
	a := netip.AddrFrom4([4]byte(b))
	if a.IsUnspecified() {
		return netip.Addr{}
	}
	return a
}

// Reply is what the server answers with.
type Reply struct {
	Type   byte
	To     Msg
	YIAddr netip.Addr
	Server netip.Addr
	Mask   netip.Prefix
	Lease  time.Duration // 0: infinite; ignored for Inform and Nak
	Router netip.Addr
	DNS    []netip.Addr
}

// Build encodes a reply (op 2), at least 300 bytes.
func Build(r Reply) []byte {
	b := make([]byte, fixedLen, minReply)
	b[0], b[1], b[2] = 2, 1, 6
	binary.BigEndian.PutUint32(b[4:8], r.To.XID)
	binary.BigEndian.PutUint16(b[10:12], r.To.Flags)
	if r.Type == Inform || r.Type == Ack && r.To.CIAddr.IsValid() {
		put4(b[12:16], r.To.CIAddr)
	}
	if r.Type != Nak && r.Type != Inform {
		put4(b[16:20], r.YIAddr)
	}
	copy(b[28:34], r.To.CHAddr[:])
	b = append(b, cookie[:]...)
	b = r.appendOptions(b)
	for len(b) < minReply {
		b = append(b, 0)
	}
	return b
}

func (r Reply) appendOptions(b []byte) []byte {
	typ := r.Type
	if typ == Inform {
		typ = Ack
	}
	b = append(b, 53, 1, typ)
	b = opt4(b, 54, r.Server)
	if r.Type == Nak {
		return append(b, 255)
	}
	if r.Type != Inform {
		b = optSecs(b, 51, r.Lease, 1)
		b = optSecs(b, 58, r.Lease, 2)
		b = optSecs(b, 59, r.Lease*7, 8)
	}
	if r.Mask.IsValid() {
		b = opt4(b, 1, maskAddr(r.Mask.Bits()))
	}
	b = opt4(b, 3, r.Router)
	if n := min(len(r.DNS), 3); n > 0 {
		b = append(b, 6, byte(4*n))
		for _, d := range r.DNS[:n] {
			a := d.As4()
			b = append(b, a[:]...)
		}
	}
	return append(b, 255)
}

func opt4(b []byte, code byte, a netip.Addr) []byte {
	if !a.Is4() {
		return b
	}
	v := a.As4()
	return append(append(b, code, 4), v[:]...)
}

// optSecs is a time option of d·num/den seconds; 0 (infinite) is 0xffffffff.
func optSecs(b []byte, code byte, d time.Duration, den int64) []byte {
	v := uint32(0xffffffff)
	if d > 0 {
		v = uint32(min(int64(d/time.Second)/den, 0xfffffffe)) // #nosec G115 -- bounded above
	}
	b = append(b, code, 4)
	return binary.BigEndian.AppendUint32(b, v)
}

func put4(b []byte, a netip.Addr) {
	if a.Is4() {
		v := a.As4()
		copy(b, v[:])
	}
}

func maskAddr(bits int) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], ^uint32(0)<<(32-bits))
	return netip.AddrFrom4(b)
}

// cleanHost keeps a client's host name only when it is a plain DNS label sequence (letters,
// digits, "-", "_" and "."; at most 63 bytes): it is shown on the owner's page as text.
func cleanHost(v []byte) string {
	if len(v) == 0 || len(v) > 63 {
		return ""
	}
	for _, c := range v {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
		if !ok {
			return ""
		}
	}
	return string(v)
}
