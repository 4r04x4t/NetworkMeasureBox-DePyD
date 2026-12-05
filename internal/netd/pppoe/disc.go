// Package pppoe is router mode's PPPoE WAN in nmb-netd (RFC 2516 discovery, RFC 1661 LCP,
// RFC 1334 PAP, RFC 1994 CHAP-MD5, RFC 1332 and 1877 IPCP), written in Go: no pppd. Discovery
// runs on a packet socket of the WAN link (CAP_NET_RAW); the session is the kernel's (an
// AF_PPPOX socket and a /dev/ppp channel and unit, opened only when wan_proto is pppoe), so IP
// traffic never passes through this process. The password is never logged nor shown.
package pppoe

import (
	"encoding/binary"
	"errors"
)

// Discovery codes and tags (RFC 2516 5, A).
const (
	codePADI = 0x09
	codePADO = 0x07
	codePADR = 0x19
	codePADS = 0x65
	codePADT = 0xa7

	tagEnd         = 0x0000
	tagServiceName = 0x0101
	tagACName      = 0x0102
	tagHostUniq    = 0x0103
	tagACCookie    = 0x0104
	tagRelayID     = 0x0110
	tagServiceErr  = 0x0201
	tagACErr       = 0x0202
	tagGenericErr  = 0x0203

	discHeader = 6
	maxPayload = 1484 // an Ethernet frame less the PPPoE header and some margin
)

// tag is one discovery tag.
type tag struct {
	typ uint16
	val []byte
}

// disc is one discovery packet: its code, session id and tags.
type disc struct {
	code byte
	sid  uint16
	tags []tag
}

func (d disc) build() []byte {
	b := make([]byte, discHeader, 64)
	b[0], b[1] = 0x11, d.code
	binary.BigEndian.PutUint16(b[2:], d.sid)
	for _, t := range d.tags {
		b = binary.BigEndian.AppendUint16(b, t.typ)
		b = binary.BigEndian.AppendUint16(b, uint16(len(t.val))) // #nosec G115 -- tags are short
		b = append(b, t.val...)
	}
	binary.BigEndian.PutUint16(b[4:], uint16(len(b)-discHeader)) // #nosec G115 -- < 1500
	return b
}

var errDisc = errors.New("pppoe: malformed discovery packet")

func parseDisc(b []byte) (disc, error) {
	if len(b) < discHeader || b[0] != 0x11 {
		return disc{}, errDisc
	}
	n := int(binary.BigEndian.Uint16(b[4:]))
	if n > len(b)-discHeader || n > maxPayload {
		return disc{}, errDisc
	}
	d := disc{code: b[1], sid: binary.BigEndian.Uint16(b[2:])}
	rest := b[discHeader : discHeader+n]
	for len(rest) >= 4 {
		typ, l := binary.BigEndian.Uint16(rest), int(binary.BigEndian.Uint16(rest[2:]))
		if l > len(rest)-4 {
			return disc{}, errDisc
		}
		if typ == tagEnd {
			break
		}
		d.tags = append(d.tags, tag{typ, rest[4 : 4+l]})
		rest = rest[4+l:]
	}
	return d, nil
}

func (d disc) get(typ uint16) ([]byte, bool) {
	for _, t := range d.tags {
		if t.typ == typ {
			return t.val, true
		}
	}
	return nil, false
}

// failed is the error tag's code when the packet carries one.
func (d disc) failed() string {
	for typ, code := range map[uint16]string{tagServiceErr: "service_name_error", tagACErr: "ac_system_error", tagGenericErr: "generic_error"} {
		if _, ok := d.get(typ); ok {
			return code
		}
	}
	return ""
}
