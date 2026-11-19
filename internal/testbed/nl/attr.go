// Package nl is the test bed's own minimal rtnetlink, tc and nf_tables writer (brief F-06 5.4.3,
// decision Q6): links (veth with its peer, bridge with or without VLAN filtering, dummy, 802.1Q
// VLAN and macvlan on a parent link), up and down, master, moving a link to
// another network namespace, addresses, routes, link counters (IFLA_STATS64), the netem qdisc,
// and a small nf_tables batch. It is test-only code: product netlink is N-01's, and neither
// imports the other, so a fault in one cannot hide the same fault in the other.
//
// Byte order: netlink headers and the rtnetlink attribute values are in the host's order and
// are written with an explicit binary.ByteOrder (binary.NativeEndian on a socket); addresses
// and the nfnetlink values are in network order (big-endian). Lengths are aligned to 4 bytes
// (NLMSG_ALIGN, NLA_ALIGN). Kernel UAPI used: linux/netlink.h, linux/rtnetlink.h,
// linux/if_link.h, linux/veth.h, linux/pkt_sched.h, linux/netfilter/nf_tables.h and
// linux/netfilter/nfnetlink.h of linux-libc-dev 6.8.0 (read 2026-11-12).
package nl

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Sizes and flags of the netlink wire format (linux/netlink.h).
const (
	headerLen   = 16     // struct nlmsghdr
	attrHdrLen  = 4      // struct nlattr
	alignTo     = 4      // NLMSG_ALIGNTO and NLA_ALIGNTO
	flagNested  = 0x8000 // NLA_F_NESTED
	typeMask    = 0x3fff // NLA_TYPE_MASK
	maxAttrData = 0xffff - attrHdrLen
)

// align rounds n up to the netlink alignment.
func align(n int) int { return (n + alignTo - 1) &^ (alignTo - 1) }

// Builder writes one message body: a fixed header struct followed by attributes. Every value
// that is not explicitly big-endian is written in the builder's byte order.
type Builder struct {
	order binary.ByteOrder
	buf   []byte
	err   error
}

// NewBuilder starts a body in the given byte order (binary.NativeEndian for a real socket).
func NewBuilder(order binary.ByteOrder) *Builder { return &Builder{order: order} }

// Raw appends bytes as they are (a fixed header struct).
func (b *Builder) Raw(p []byte) *Builder {
	b.buf = append(b.buf, p...)
	return b
}

// Bytes appends an attribute with the given value.
func (b *Builder) Bytes(typ uint16, v []byte) *Builder {
	if len(v) > maxAttrData {
		b.fail(fmt.Errorf("nl: attribute %d has %d bytes, more than one attribute holds", typ, len(v)))
		return b
	}
	start := len(b.buf)
	b.buf = append(b.buf, make([]byte, attrHdrLen)...)
	b.order.PutUint16(b.buf[start:], uint16(attrHdrLen+len(v))) // #nosec G115 -- bounded by maxAttrData above
	b.order.PutUint16(b.buf[start+2:], typ)
	b.buf = append(b.buf, v...)
	b.pad()
	return b
}

// String appends a NUL-terminated string attribute.
func (b *Builder) String(typ uint16, s string) *Builder {
	return b.Bytes(typ, append([]byte(s), 0))
}

// U8 appends a one-byte attribute.
func (b *Builder) U8(typ uint16, v uint8) *Builder { return b.Bytes(typ, []byte{v}) }

// U16 appends a 16-bit attribute in the builder's byte order.
func (b *Builder) U16(typ uint16, v uint16) *Builder {
	p := make([]byte, 2)
	b.order.PutUint16(p, v)
	return b.Bytes(typ, p)
}

// U32 appends a 32-bit attribute in the builder's byte order.
func (b *Builder) U32(typ uint16, v uint32) *Builder {
	p := make([]byte, 4)
	b.order.PutUint32(p, v)
	return b.Bytes(typ, p)
}

// U64 appends a 64-bit attribute in the builder's byte order.
func (b *Builder) U64(typ uint16, v uint64) *Builder {
	p := make([]byte, 8)
	b.order.PutUint64(p, v)
	return b.Bytes(typ, p)
}

// BE32 appends a 32-bit attribute in network order (nfnetlink values).
func (b *Builder) BE32(typ uint16, v uint32) *Builder {
	return b.Bytes(typ, binary.BigEndian.AppendUint32(nil, v))
}

// Nest appends an attribute whose value is what fn writes; flagged NLA_F_NESTED when nested
// is true (a plain list of attributes), unflagged for a value that starts with a struct.
func (b *Builder) Nest(typ uint16, nested bool, fn func(*Builder)) *Builder {
	start := len(b.buf)
	b.buf = append(b.buf, make([]byte, attrHdrLen)...)
	fn(b)
	n := len(b.buf) - start
	if n > 0xffff {
		b.fail(fmt.Errorf("nl: nested attribute %d has %d bytes", typ, n))
		return b
	}
	if nested {
		typ |= flagNested
	}
	b.order.PutUint16(b.buf[start:], uint16(n)) // #nosec G115 -- checked against 0xffff above
	b.order.PutUint16(b.buf[start+2:], typ)
	b.pad()
	return b
}

func (b *Builder) pad() {
	for len(b.buf)%alignTo != 0 {
		b.buf = append(b.buf, 0)
	}
}

func (b *Builder) fail(err error) {
	if b.err == nil {
		b.err = err
	}
}

// Done returns the body, or the first error.
func (b *Builder) Done() ([]byte, error) { return b.buf, b.err }

// Message is one netlink message.
type Message struct {
	Type  uint16
	Flags uint16
	Seq   uint32
	Pid   uint32
	Data  []byte // the body after the header
}

// Encode writes a message with its header in the given byte order.
func Encode(order binary.ByteOrder, m Message) []byte {
	n := headerLen + len(m.Data)
	out := make([]byte, headerLen, align(n))
	order.PutUint32(out[0:], uint32(n)) // #nosec G115 -- a message body is far below 4 GiB
	order.PutUint16(out[4:], m.Type)
	order.PutUint16(out[6:], m.Flags)
	order.PutUint32(out[8:], m.Seq)
	order.PutUint32(out[12:], m.Pid)
	out = append(out, m.Data...)
	for len(out)%alignTo != 0 {
		out = append(out, 0)
	}
	return out
}

// errMalformed is returned for a reply that does not follow the netlink format.
var errMalformed = errors.New("nl: malformed netlink data")

// ParseMessages splits a datagram into messages. A length that leaves the datagram or is
// shorter than the header is an error.
func ParseMessages(order binary.ByteOrder, b []byte) ([]Message, error) {
	var out []Message
	for len(b) > 0 {
		if len(b) < headerLen {
			return nil, fmt.Errorf("%w: %d bytes left, a header needs %d", errMalformed, len(b), headerLen)
		}
		n := int(order.Uint32(b[0:]))
		if n < headerLen || n > len(b) {
			return nil, fmt.Errorf("%w: message length %d with %d bytes left", errMalformed, n, len(b))
		}
		out = append(out, Message{
			Type: order.Uint16(b[4:]), Flags: order.Uint16(b[6:]),
			Seq: order.Uint32(b[8:]), Pid: order.Uint32(b[12:]),
			Data: b[headerLen:n],
		})
		if a := align(n); a < len(b) {
			b = b[a:]
		} else {
			b = nil
		}
	}
	return out, nil
}

// Attr is one parsed attribute.
type Attr struct {
	Type   uint16 // without the flags
	Nested bool
	Value  []byte
}

// ParseAttrs reads a list of attributes. A length that leaves the list is an error.
func ParseAttrs(order binary.ByteOrder, b []byte) ([]Attr, error) {
	var out []Attr
	for len(b) >= attrHdrLen {
		n := int(order.Uint16(b[0:]))
		if n < attrHdrLen || n > len(b) {
			return nil, fmt.Errorf("%w: attribute length %d with %d bytes left", errMalformed, n, len(b))
		}
		t := order.Uint16(b[2:])
		out = append(out, Attr{Type: t & typeMask, Nested: t&flagNested != 0, Value: b[attrHdrLen:n]})
		if a := align(n); a < len(b) {
			b = b[a:]
		} else {
			b = nil
		}
	}
	if len(b) != 0 {
		return nil, fmt.Errorf("%w: %d trailing bytes", errMalformed, len(b))
	}
	return out, nil
}

// Find returns the first attribute of a type.
func Find(attrs []Attr, typ uint16) (Attr, bool) {
	for _, a := range attrs {
		if a.Type == typ {
			return a, true
		}
	}
	return Attr{}, false
}

// String reads a NUL-terminated string value.
func (a Attr) String() string {
	v := a.Value
	for i, c := range v {
		if c == 0 {
			return string(v[:i])
		}
	}
	return string(v)
}

// Uint32 reads a 32-bit value in the given order; a value of another size is an error.
func (a Attr) Uint32(order binary.ByteOrder) (uint32, error) {
	if len(a.Value) != 4 {
		return 0, fmt.Errorf("%w: attribute %d has %d bytes, want 4", errMalformed, a.Type, len(a.Value))
	}
	return order.Uint32(a.Value), nil
}
