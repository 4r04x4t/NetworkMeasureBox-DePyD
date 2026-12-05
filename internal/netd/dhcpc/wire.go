// Package dhcpc is the built-in DHCPv4 client of nmb-netd for router mode's WAN (package N-03
// WAN, from brief N-05 4.1 and 4.2). It runs no program and uses no raw socket: it sends and
// receives on a UDP socket on port 68 bound to the WAN link (dhcpd.Listen), asking servers to
// broadcast their answers (flag 0x8000), so a link without an address works with only
// CAP_NET_BIND_SERVICE, which nmb-netd already has. RENEWING is a unicast REQUEST from the
// leased address, REBINDING a broadcast one (RFC 2131 4.4.5).
//
// Not built here (said in the manual): the RFC 5227 address probe before BOUND, the stored
// lease for INIT-REBOOT after a restart, options 121, 114, 26 and 119, and DHCPv6.
package dhcpc

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
	"time"
)

// Message types (RFC 2132 9.6).
const (
	discover byte = 1
	offer    byte = 2
	request  byte = 3
	decline  byte = 4
	ack      byte = 5
	nak      byte = 6
)

const (
	fixedLen   = 236
	minLen     = 300
	maxMessage = 1500
	maxRouters = 8
	maxDNS     = 8
)

var cookie = [4]byte{99, 130, 83, 99}

// ask is a request the client sends.
type ask struct {
	typ      byte
	xid      uint32
	mac      [6]byte
	secs     uint16
	ciaddr   netip.Addr // RENEWING, REBINDING
	reqIP    netip.Addr // option 50: SELECTING
	serverID netip.Addr // option 54: SELECTING
	bcast    bool
	host     string // option 12, a checked label; "" none
}

// build encodes a request: BOOTP op 1 with the options of N-05 4.2.3, padded to 300 bytes.
func (a ask) build() []byte {
	b := make([]byte, fixedLen, minLen)
	b[0], b[1], b[2] = 1, 1, 6
	binary.BigEndian.PutUint32(b[4:], a.xid)
	binary.BigEndian.PutUint16(b[8:], a.secs)
	if a.bcast {
		binary.BigEndian.PutUint16(b[10:], 0x8000)
	}
	if a.ciaddr.Is4() {
		v := a.ciaddr.As4()
		copy(b[12:16], v[:])
	}
	copy(b[28:34], a.mac[:])
	b = append(b, cookie[:]...)
	b = append(b, 53, 1, a.typ)
	b = append(b, 61, 7, 1)
	b = append(b, a.mac[:]...)
	b = opt4(b, 50, a.reqIP)
	b = opt4(b, 54, a.serverID)
	if a.host != "" && len(a.host) <= 63 {
		b = append(append(b, 12, byte(len(a.host))), a.host...) // #nosec G115 -- at most 63
	}
	b = append(b, 55, 8, 1, 3, 6, 28, 51, 58, 59, 114) // 114: captive portal URI (RFC 8910)
	b = append(b, 255)
	for len(b) < minLen {
		b = append(b, 0)
	}
	return b
}

func opt4(b []byte, code byte, a netip.Addr) []byte {
	if !a.Is4() {
		return b
	}
	v := a.As4()
	return append(append(b, code, 4), v[:]...)
}

// answer is a server's checked reply.
type answer struct {
	typ      byte
	xid      uint32
	chaddr   [6]byte
	yiaddr   netip.Addr
	serverID netip.Addr
	mask     int // -1: none
	routers  []netip.Addr
	dns      []netip.Addr
	lease    time.Duration // 0: infinite
	t1, t2   time.Duration
	captive  string // option 114, already checked by captiveURI
}

var errBad = errors.New("dhcpc: malformed")

// parse checks a reply (N-05 4.1.2 and 4.1.3): op 2, htype 1, hlen 6, the cookie, every
// option's bounds, exactly one message type; yiaddr a unicast host address; values outside
// their rules are dropped, never guessed.
func parse(b []byte) (answer, error) {
	if len(b) < fixedLen+4 || len(b) > maxMessage || b[0] != 2 || b[1] != 1 || b[2] != 6 || [4]byte(b[236:240]) != cookie {
		return answer{}, errBad
	}
	a := answer{xid: binary.BigEndian.Uint32(b[4:8]), mask: -1, yiaddr: unicast(b[16:20])}
	copy(a.chaddr[:], b[28:34])
	var r reading
	o := b[240:]
	for i := 0; i < len(o) && o[i] != 255; {
		if o[i] == 0 {
			i++
			continue
		}
		if i+1 >= len(o) || i+2+int(o[i+1]) > len(o) {
			return answer{}, errBad
		}
		v := o[i+2 : i+2+int(o[i+1])]
		if !r.take(&a, o[i], v) {
			return answer{}, errBad
		}
		i += 2 + len(v)
	}
	if r.types != 1 {
		return answer{}, errBad
	}
	a.lease, a.t1, a.t2 = times(r.lease, r.t1, r.t2)
	return a, nil
}

// reading is what parse collects besides the answer: the message types seen and the times.
type reading struct {
	types         int
	lease, t1, t2 uint32
}

// take reads one option into a; false: a message type of the wrong length.
func (r *reading) take(a *answer, code byte, v []byte) bool {
	switch code {
	case 53:
		if len(v) != 1 {
			return false
		}
		a.typ, r.types = v[0], r.types+1
	case 54:
		a.serverID = four(v)
	case 1:
		a.mask = maskOf(v)
	case 3:
		a.routers = list(v, maxRouters)
	case 6:
		a.dns = list(v, maxDNS)
	case 51:
		r.lease = u32(v)
	case 58:
		r.t1 = u32(v)
	case 59:
		r.t2 = u32(v)
	case 114:
		a.captive = captiveURI(v)
	}
	return true
}

// times: lease 0xffffffff is infinite (0); T1 and T2 only when 0 < T1 < T2 < lease, else the
// RFC's 0.5 and 0.875 of the lease.
func times(lease, t1, t2 uint32) (time.Duration, time.Duration, time.Duration) {
	if lease == 0xffffffff || lease == 0 {
		return 0, 0, 0
	}
	l := time.Duration(lease) * time.Second
	if 0 < t1 && t1 < t2 && t2 < lease {
		return l, time.Duration(t1) * time.Second, time.Duration(t2) * time.Second
	}
	return l, l / 2, l * 7 / 8
}

func u32(v []byte) uint32 {
	if len(v) != 4 {
		return 0
	}
	return binary.BigEndian.Uint32(v)
}

func four(v []byte) netip.Addr {
	if len(v) != 4 {
		return netip.Addr{}
	}
	return unicast(v)
}

// unicast is a host address: not 0/8, 127/8, 224/4 or above, not the limited broadcast.
func unicast(v []byte) netip.Addr {
	a := netip.AddrFrom4([4]byte(v))
	if v[0] == 0 || v[0] == 127 || v[0] >= 224 {
		return netip.Addr{}
	}
	return a
}

func list(v []byte, most int) []netip.Addr {
	var out []netip.Addr
	for i := 0; i+4 <= len(v) && len(out) < most; i += 4 {
		if a := unicast(v[i : i+4]); a.IsValid() {
			out = append(out, a)
		}
	}
	return out
}

// maskOf is a contiguous mask's prefix length, -1 otherwise.
func maskOf(v []byte) int {
	if len(v) != 4 {
		return -1
	}
	n := binary.BigEndian.Uint32(v)
	bits := 0
	for n&(1<<31) != 0 {
		bits++
		n <<= 1
	}
	if n != 0 {
		return -1
	}
	return bits
}

func newXID() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

// captiveURI is option 114 (RFC 8910 2.1): an https URI of printable ASCII, else nothing. The
// value is a hint only: the portal check still decides (internal/netd/portal).
func captiveURI(v []byte) string {
	if len(v) < len("https://x") || len(v) > 255 || string(v[:8]) != "https://" {
		return ""
	}
	for _, c := range v {
		if c <= ' ' || c > '~' {
			return ""
		}
	}
	return string(v)
}
