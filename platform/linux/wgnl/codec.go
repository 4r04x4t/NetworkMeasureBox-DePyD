//go:build !router

package wgnl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"

	"golang.org/x/sys/unix"

	"nmb/internal/wg/wgkey"
	"nmb/platform/linux/nl"
)

// ErrMalformed is the error of a dump that does not decode.
var ErrMalformed = errors.New("wgnl: malformed device dump")

// encodeConfig is the WG_CMD_SET_DEVICE payload.
func encodeConfig(order binary.ByteOrder, index int32, cfg Config) ([]byte, error) {
	b := nl.NewBuilder(order).Raw(nl.GenlHeader(cmdSetDevice, genlVersion)).Uint32(devIfindex, uint32(index)) // #nosec G115 -- checked > 0 by the caller
	if cfg.PrivateKey != nil {
		b.Bytes(devPrivateKey, cfg.PrivateKey[:])
	}
	if cfg.ListenPort != nil {
		b.Uint16(devListenPort, *cfg.ListenPort)
	}
	if cfg.ReplacePeers {
		b.Uint32(devFlags, devFReplace)
	}
	for _, p := range cfg.Peers {
		if p.PublicKey.IsZero() {
			return nil, errors.New("peer without public key")
		}
	}
	if len(cfg.Peers) > 0 || cfg.ReplacePeers {
		b.Nest(devPeers, func(pb *nl.Builder) { encodePeers(pb, cfg.Peers) })
	}
	return b.Done()
}

func encodePeers(pb *nl.Builder, peers []PeerConfig) {
	for i, p := range peers {
		pb.Nest(uint16(i), func(x *nl.Builder) { encodePeer(x, p) }) // #nosec G115 -- at most 250 peers
	}
}

func encodeAllowedList(ab *nl.Builder, ips []netip.Prefix) {
	for i, pfx := range ips {
		ab.Nest(uint16(i), func(a *nl.Builder) { encodeAllowed(a, pfx) }) // #nosec G115 -- a few prefixes
	}
}

func encodePeer(x *nl.Builder, p PeerConfig) {
	x.Bytes(peerPublicKey, p.PublicKey[:])
	var f uint32
	if p.Remove {
		f |= peerFRemove
	}
	if p.ReplaceIPs {
		f |= peerFReplaceIP
	}
	if p.UpdateOnly {
		f |= peerFUpdate
	}
	if f != 0 {
		x.Uint32(peerFlags, f)
	}
	if p.Remove {
		return
	}
	if p.PSK != nil {
		x.Bytes(peerPSK, p.PSK[:])
	}
	if p.Keepalive != nil {
		x.Uint16(peerKeepalive, *p.Keepalive)
	}
	if p.Endpoint.IsValid() {
		x.Bytes(peerEndpoint, sockaddr(p.Endpoint))
	}
	if len(p.AllowedIPs) > 0 {
		x.Nest(peerAllowedIPs, func(ab *nl.Builder) { encodeAllowedList(ab, p.AllowedIPs) })
	}
}

func encodeAllowed(a *nl.Builder, p netip.Prefix) {
	addr := p.Addr().Unmap()
	if addr.Is4() {
		v := addr.As4()
		a.Uint16(aipFamily, unix.AF_INET).Bytes(aipAddr, v[:])
	} else {
		v := addr.As16()
		a.Uint16(aipFamily, unix.AF_INET6).Bytes(aipAddr, v[:])
	}
	a.Uint8(aipCIDR, uint8(p.Bits())) // #nosec G115 -- 0..128
}

// sockaddr is struct sockaddr_in or sockaddr_in6 (port and address in network order).
func sockaddr(ap netip.AddrPort) []byte {
	a := ap.Addr().Unmap()
	if a.Is4() {
		b := make([]byte, 16)
		binary.NativeEndian.PutUint16(b[0:], unix.AF_INET)
		binary.BigEndian.PutUint16(b[2:], ap.Port())
		v := a.As4()
		copy(b[4:], v[:])
		return b
	}
	b := make([]byte, 28)
	binary.NativeEndian.PutUint16(b[0:], unix.AF_INET6)
	binary.BigEndian.PutUint16(b[2:], ap.Port())
	v := a.As16()
	copy(b[8:], v[:])
	return b
}

func parseSockaddr(b []byte) (netip.AddrPort, error) {
	if len(b) < 2 {
		return netip.AddrPort{}, ErrMalformed
	}
	switch binary.NativeEndian.Uint16(b) {
	case unix.AF_INET:
		if len(b) < 8 {
			return netip.AddrPort{}, ErrMalformed
		}
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[4:8])), binary.BigEndian.Uint16(b[2:])), nil
	case unix.AF_INET6:
		if len(b) < 24 {
			return netip.AddrPort{}, ErrMalformed
		}
		return netip.AddrPortFrom(netip.AddrFrom16([16]byte(b[8:24])), binary.BigEndian.Uint16(b[2:])), nil
	}
	return netip.AddrPort{}, nil // AF_UNSPEC: no endpoint
}

// decodeDump merges the messages of one dump; a peer split over two messages continues with
// the same public key (the kernel repeats it with the rest of its allowed IPs).
func decodeDump(msgs []nl.Message, family uint16) (Device, error) {
	var d Device
	for _, m := range msgs {
		if m.Type != family {
			continue
		}
		if len(m.Data) < nl.GenlHeaderLen {
			return d, ErrMalformed
		}
		attrs, err := nl.ParseAttrs(binary.NativeEndian, m.Data[nl.GenlHeaderLen:])
		if err != nil {
			return d, fmt.Errorf("%w: %v", ErrMalformed, err)
		}
		if err := d.merge(attrs); err != nil {
			return d, err
		}
	}
	if d.Index == 0 {
		return d, fmt.Errorf("%w: no device", ErrMalformed)
	}
	return d, nil
}

func (d *Device) merge(attrs []nl.Attr) error {
	for _, a := range attrs {
		var err error
		switch a.Type {
		case devIfindex:
			var v uint32
			v, err = a.Uint32()
			d.Index = int32(v) // #nosec G115 -- the kernel's int ifindex
		case devIfname:
			d.Name = a.String()
		case devPublicKey:
			d.PublicKey, err = key(a)
		case devListenPort:
			d.ListenPort, err = a.Uint16()
		case devPeers:
			err = d.mergePeers(a)
		}
		if err != nil {
			return fmt.Errorf("%w: device attribute %d: %v", ErrMalformed, a.Type, err)
		}
	}
	return nil
}

func (d *Device) mergePeers(list nl.Attr) error {
	items, err := list.Attrs()
	if err != nil {
		return err
	}
	for _, it := range items {
		fields, err := it.Attrs()
		if err != nil {
			return err
		}
		p, err := decodePeer(fields)
		if err != nil {
			return err
		}
		if n := len(d.Peers); n > 0 && d.Peers[n-1].PublicKey == p.PublicKey {
			d.Peers[n-1].AllowedIPs = append(d.Peers[n-1].AllowedIPs, p.AllowedIPs...)
			continue
		}
		d.Peers = append(d.Peers, p)
	}
	return nil
}

func key(a nl.Attr) (wgkey.Key, error) {
	var k wgkey.Key
	if len(a.Data) != wgkey.Len {
		return k, ErrMalformed
	}
	copy(k[:], a.Data)
	return k, nil
}

func decodePeer(fields []nl.Attr) (Peer, error) {
	var p Peer
	for _, a := range fields {
		var err error
		switch a.Type {
		case peerPublicKey:
			p.PublicKey, err = key(a)
		case peerPSK:
			p.HasPSK = len(a.Data) == wgkey.Len && [wgkey.Len]byte(a.Data) != [wgkey.Len]byte{}
		case peerEndpoint:
			p.Endpoint, err = parseSockaddr(a.Data)
		case peerKeepalive:
			p.Keepalive, err = a.Uint16()
		case peerHandshake:
			p.Handshake, err = timespecMS(a.Data)
		case peerRxBytes:
			p.RxBytes, err = a.Uint64()
		case peerTxBytes:
			p.TxBytes, err = a.Uint64()
		case peerAllowedIPs:
			p.AllowedIPs, err = decodeAllowed(a)
		}
		if err != nil {
			return p, err
		}
	}
	if p.PublicKey.IsZero() {
		return p, fmt.Errorf("%w: peer without key", ErrMalformed)
	}
	return p, nil
}

// timespecMS reads struct __kernel_timespec (16 bytes) or a 32-bit timespec (8 bytes) by its
// length, never through a cast; 0 seconds and 0 nanoseconds is "never".
func timespecMS(b []byte) (int64, error) {
	var sec, nsec int64
	switch len(b) {
	case 16:
		sec, nsec = int64(binary.NativeEndian.Uint64(b)), int64(binary.NativeEndian.Uint64(b[8:])) // #nosec G115 -- the kernel's signed fields
	case 8:
		sec, nsec = int64(int32(binary.NativeEndian.Uint32(b))), int64(int32(binary.NativeEndian.Uint32(b[4:]))) // #nosec G115 -- the kernel's signed fields
	default:
		return 0, ErrMalformed
	}
	if sec < 0 || nsec < 0 || nsec >= 1e9 {
		return 0, ErrMalformed
	}
	return sec*1000 + nsec/1e6, nil
}

func decodeAllowed(list nl.Attr) ([]netip.Prefix, error) {
	items, err := list.Attrs()
	if err != nil {
		return nil, err
	}
	out := make([]netip.Prefix, 0, len(items))
	for _, it := range items {
		fields, err := it.Attrs()
		if err != nil {
			return nil, err
		}
		p, err := allowedOf(fields)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func allowedOf(fields []nl.Attr) (netip.Prefix, error) {
	addr, okA := nl.Find(fields, aipAddr)
	cidr, okC := nl.Find(fields, aipCIDR)
	if !okA || !okC {
		return netip.Prefix{}, ErrMalformed
	}
	bits, err := cidr.Uint8()
	if err != nil {
		return netip.Prefix{}, err
	}
	a, ok := netip.AddrFromSlice(addr.Data)
	if !ok {
		return netip.Prefix{}, ErrMalformed
	}
	p, err := a.Prefix(int(bits))
	if err != nil {
		return netip.Prefix{}, ErrMalformed
	}
	return p, nil
}
