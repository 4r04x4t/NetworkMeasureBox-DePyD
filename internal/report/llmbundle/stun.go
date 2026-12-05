//go:build !router

package llmbundle

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"time"
)

// The STUN probe (RFC 5389 Binding request; Python's _get_nat_and_stun_telemetry): one UDP
// socket asks two servers. The public address it is seen from goes into the NAT verdict (and
// is masked with the other public addresses); the same port towards both servers means
// endpoint-independent mapping, different ports a symmetric NAT.

const (
	stunHeader      = 20
	stunMagic       = 0x2112A442
	stunBindReq     = 0x0001
	stunBindOK      = 0x0101
	attrMapped      = 0x0001
	attrXorMapped   = 0x0020
	familyIPv4      = 0x01
	stunWait        = 1500 * time.Millisecond
	stunMaxResponse = 2048
	txIDLen         = 12
)

var errSTUN = errors.New("no STUN server answered")

// stunServers are the servers asked, in order.
func stunServers() []string {
	return []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"}
}

// stunRequest is a Binding request with the transaction id.
func stunRequest(tx [txIDLen]byte) []byte {
	b := make([]byte, stunHeader)
	binary.BigEndian.PutUint16(b[0:], stunBindReq)
	binary.BigEndian.PutUint32(b[4:], stunMagic)
	copy(b[8:], tx[:])
	return b
}

// parseSTUN reads a Binding success answer to tx: its (XOR-)MAPPED-ADDRESS (IPv4).
func parseSTUN(b []byte, tx [txIDLen]byte) (netip.AddrPort, bool) {
	if len(b) < stunHeader || binary.BigEndian.Uint16(b) != stunBindOK || binary.BigEndian.Uint32(b[4:]) != stunMagic ||
		[txIDLen]byte(b[8:stunHeader]) != tx {
		return netip.AddrPort{}, false
	}
	end := min(len(b), stunHeader+int(binary.BigEndian.Uint16(b[2:])))
	var fallback netip.AddrPort
	for i := stunHeader; i+4 <= end; {
		typ, n := binary.BigEndian.Uint16(b[i:]), int(binary.BigEndian.Uint16(b[i+2:]))
		if i+4+n > end {
			break
		}
		if ap, ok := mappedOf(typ, b[i+4:i+4+n]); ok {
			if typ == attrXorMapped {
				return ap, true
			}
			fallback = ap
		}
		i += 4 + (n+3)&^3 // attributes are padded to 4 bytes
	}
	return fallback, fallback.IsValid()
}

// mappedOf reads one address attribute (family IPv4 only).
func mappedOf(typ uint16, v []byte) (netip.AddrPort, bool) {
	if (typ != attrMapped && typ != attrXorMapped) || len(v) < 8 || v[1] != familyIPv4 {
		return netip.AddrPort{}, false
	}
	port := binary.BigEndian.Uint16(v[2:])
	a := binary.BigEndian.Uint32(v[4:])
	if typ == attrXorMapped {
		port ^= stunMagic >> 16
		a ^= stunMagic
	}
	var ip [4]byte
	binary.BigEndian.PutUint32(ip[:], a)
	return netip.AddrPortFrom(netip.AddrFrom4(ip), port), true
}

// STUN asks both servers from one socket and compares the mapped ports.
func STUN(ctx context.Context, now func() time.Time) (STUNResult, error) {
	var lc net.ListenConfig
	pc, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return STUNResult{}, err
	}
	defer func() { _ = pc.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = pc.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	var res STUNResult
	var ports []uint16
	for _, server := range stunServers() {
		ap, err := askSTUN(ctx, pc, server, now)
		if err != nil {
			continue
		}
		if !res.Mapped.IsValid() {
			res.Mapped, res.Server = ap, server
		}
		ports = append(ports, ap.Port())
	}
	if !res.Mapped.IsValid() {
		return res, errSTUN
	}
	res.Mapping = "unknown"
	if len(ports) == 2 {
		res.Mapping = map[bool]string{true: "endpoint-independent", false: "endpoint-dependent (symmetric)"}[ports[0] == ports[1]]
	}
	return res, nil
}

// askSTUN sends one request to server and waits stunWait for its answer.
func askSTUN(ctx context.Context, pc net.PacketConn, server string, now func() time.Time) (netip.AddrPort, error) {
	ua, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", hostOnly(server))
	if err != nil || len(ua) == 0 {
		return netip.AddrPort{}, errors.Join(errSTUN, err)
	}
	port := portOnly(server)
	var tx [txIDLen]byte
	if _, err := rand.Read(tx[:]); err != nil {
		return netip.AddrPort{}, err
	}
	if _, err := pc.WriteTo(stunRequest(tx), net.UDPAddrFromAddrPort(netip.AddrPortFrom(ua[0], port))); err != nil {
		return netip.AddrPort{}, err
	}
	if err := pc.SetReadDeadline(now().Add(stunWait)); err != nil {
		return netip.AddrPort{}, err
	}
	buf := make([]byte, stunMaxResponse)
	for {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			return netip.AddrPort{}, err
		}
		if ap, ok := parseSTUN(buf[:n], tx); ok {
			return ap, nil
		}
	}
}

func hostOnly(hp string) string {
	h, _, _ := net.SplitHostPort(hp)
	return h
}

func portOnly(hp string) uint16 {
	_, p, _ := net.SplitHostPort(hp)
	ap, err := netip.ParseAddrPort("0.0.0.0:" + p)
	if err != nil {
		return 0
	}
	return ap.Port()
}
