package nl

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// Attribute header flags (linux/netlink.h).
const (
	attrNested   = 0x8000 // NLA_F_NESTED
	attrNetOrder = 0x4000 // NLA_F_NET_BYTEORDER
	attrTypeMask = 0x3fff // NLA_TYPE_MASK
	attrHdrLen   = 4      // struct nlattr
)

// Attr is one attribute: its type without the flags, the two flags, and its payload (without
// padding), pointing into the message it was parsed from.
type Attr struct {
	Type     uint16
	Nested   bool // NLA_F_NESTED: the payload is attributes
	NetOrder bool // NLA_F_NET_BYTEORDER: an integer payload is big-endian
	Data     []byte
	host     binary.ByteOrder // the byte order of the message the attribute came in
}

// ParseAttrs reads one level of attributes. Each length is checked against what is left; an
// attribute shorter than its header or longer than the rest is ErrMalformed. Nested payloads
// are parsed only when the caller asks (Attrs), so the depth is the caller's. order is the
// byte order of the message (binary.NativeEndian on a real socket).
func ParseAttrs(order binary.ByteOrder, b []byte) ([]Attr, error) {
	var out []Attr
	for len(b) > 0 {
		if len(b) < attrHdrLen {
			return nil, fmt.Errorf("%w: %d bytes left, less than an attribute header", ErrMalformed, len(b))
		}
		n := int(order.Uint16(b[0:]))
		t := order.Uint16(b[2:])
		if n < attrHdrLen || n > len(b) {
			return nil, fmt.Errorf("%w: attribute length %d with %d bytes left", ErrMalformed, n, len(b))
		}
		out = append(out, Attr{
			Type: t & attrTypeMask, Nested: t&attrNested != 0, NetOrder: t&attrNetOrder != 0,
			Data: b[attrHdrLen:n:n], host: order,
		})
		next := align(n)
		if next >= len(b) {
			break
		}
		b = b[next:]
	}
	return out, nil
}

// Find returns the first attribute of the type.
func Find(attrs []Attr, typ uint16) (Attr, bool) {
	for _, a := range attrs {
		if a.Type == typ {
			return a, true
		}
	}
	return Attr{}, false
}

// Attrs parses the payload as nested attributes (whether or not the sender set NLA_F_NESTED:
// many kernel attributes are nested without the flag).
func (a Attr) Attrs() ([]Attr, error) { return ParseAttrs(a.hostOrder(), a.Data) }

func (a Attr) hostOrder() binary.ByteOrder {
	if a.host == nil {
		return binary.NativeEndian
	}
	return a.host
}

// order is the byte order of the attribute's integer payload.
func (a Attr) order() binary.ByteOrder {
	if a.NetOrder {
		return binary.BigEndian
	}
	return a.hostOrder()
}

// size checks that the payload has exactly want bytes.
func (a Attr) size(want int) error {
	if len(a.Data) != want {
		return fmt.Errorf("%w: attribute %d has %d bytes, want %d", ErrMalformed, a.Type, len(a.Data), want)
	}
	return nil
}

// Uint8 reads a one-byte payload.
func (a Attr) Uint8() (uint8, error) {
	if err := a.size(1); err != nil {
		return 0, err
	}
	return a.Data[0], nil
}

// Uint16 reads a two-byte payload in the attribute's byte order.
func (a Attr) Uint16() (uint16, error) {
	if err := a.size(2); err != nil {
		return 0, err
	}
	return a.order().Uint16(a.Data), nil
}

// Uint32 reads a four-byte payload in the attribute's byte order.
func (a Attr) Uint32() (uint32, error) {
	if err := a.size(4); err != nil {
		return 0, err
	}
	return a.order().Uint32(a.Data), nil
}

// Uint64 reads an eight-byte payload in the attribute's byte order, from bytes (payloads are
// only 4-byte aligned: no cast).
func (a Attr) Uint64() (uint64, error) {
	if err := a.size(8); err != nil {
		return 0, err
	}
	return a.order().Uint64(a.Data), nil
}

// String reads a string payload: up to the first NUL, or all of it without one. The bytes are
// the sender's: callers that show them escape them.
func (a Attr) String() string {
	if i := bytes.IndexByte(a.Data, 0); i >= 0 {
		return string(a.Data[:i])
	}
	return string(a.Data)
}

// Builder writes attributes in a byte order (binary.NativeEndian for a real socket).
type Builder struct {
	order binary.ByteOrder
	buf   []byte
	err   error
}

// NewBuilder starts attributes in the byte order.
func NewBuilder(order binary.ByteOrder) *Builder { return &Builder{order: order} }

// maxAttrPayload is the largest payload one attribute can carry (its length is a uint16).
const maxAttrPayload = 0xffff - attrHdrLen

// Raw appends bytes without an attribute header (a fixed message header such as ifinfomsg).
func (b *Builder) Raw(p []byte) *Builder {
	b.buf = append(b.buf, p...)
	return b
}

// Bytes appends an attribute with the payload.
func (b *Builder) Bytes(typ uint16, p []byte) *Builder {
	return b.attr(typ, p)
}

// String appends a NUL-terminated string attribute.
func (b *Builder) String(typ uint16, s string) *Builder {
	return b.attr(typ, append([]byte(s), 0))
}

// Uint8 appends a one-byte attribute.
func (b *Builder) Uint8(typ uint16, v uint8) *Builder { return b.attr(typ, []byte{v}) }

// Uint16 appends a two-byte attribute in the builder's order.
func (b *Builder) Uint16(typ uint16, v uint16) *Builder {
	return b.attr(typ, b.put(2, func(p []byte) { b.order.PutUint16(p, v) }))
}

// Uint32 appends a four-byte attribute in host order.
func (b *Builder) Uint32(typ uint16, v uint32) *Builder {
	return b.attr(typ, b.put(4, func(p []byte) { b.order.PutUint32(p, v) }))
}

// Uint64 appends an eight-byte attribute in host order.
func (b *Builder) Uint64(typ uint16, v uint64) *Builder {
	return b.attr(typ, b.put(8, func(p []byte) { b.order.PutUint64(p, v) }))
}

// BigEndian32 appends a four-byte attribute in network order with NLA_F_NET_BYTEORDER.
func (b *Builder) BigEndian32(typ uint16, v uint32) *Builder {
	return b.attr(typ|attrNetOrder, binary.BigEndian.AppendUint32(nil, v))
}

// Nest appends an attribute with NLA_F_NESTED whose payload fn writes.
func (b *Builder) Nest(typ uint16, fn func(*Builder)) *Builder {
	inner := NewBuilder(b.order)
	fn(inner)
	if inner.err != nil && b.err == nil {
		b.err = inner.err
	}
	return b.attr(typ|attrNested, inner.buf)
}

func (b *Builder) attr(typ uint16, p []byte) *Builder {
	if len(p) > maxAttrPayload {
		if b.err == nil {
			b.err = fmt.Errorf("nl: attribute %d payload of %d bytes is over %d", typ&attrTypeMask, len(p), maxAttrPayload)
		}
		return b
	}
	n := attrHdrLen + len(p)
	var h [attrHdrLen]byte
	b.order.PutUint16(h[0:], uint16(n)) // #nosec G115 -- at most 0xffff, checked above
	b.order.PutUint16(h[2:], typ)
	b.buf = append(b.buf, h[:]...)
	b.buf = append(b.buf, p...)
	b.buf = append(b.buf, make([]byte, align(n)-n)...)
	return b
}

// put makes an n-byte integer payload.
func (b *Builder) put(n int, fn func([]byte)) []byte {
	p := make([]byte, n)
	fn(p)
	return p
}

// Done returns the bytes written, or the first error.
func (b *Builder) Done() ([]byte, error) { return b.buf, b.err }
