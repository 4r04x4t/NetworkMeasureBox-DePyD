package nl

import (
	"encoding/binary"
	"testing"
)

// maxFuzzDepth bounds how deep the fuzz targets follow nested attributes.
const maxFuzzDepth = 8

// walk reads every attribute down to maxFuzzDepth with every decoder.
func walk(attrs []Attr, depth int) {
	for _, a := range attrs {
		_, _ = a.Uint8()
		_, _ = a.Uint16()
		_, _ = a.Uint32()
		_, _ = a.Uint64()
		_ = a.String()
		if depth < maxFuzzDepth {
			if inner, err := a.Attrs(); err == nil {
				walk(inner, depth+1)
			}
		}
	}
}

// FuzzNlMessage (brief N-01 6.3): any datagram, in either byte order, splits into messages or
// fails; no panic, and no message reaches past the datagram.
func FuzzNlMessage(f *testing.F) {
	f.Add(sampleBytes(binary.LittleEndian))
	f.Add(sampleBytes(binary.BigEndian))
	f.Add(ack(binary.LittleEndian, -17, 1, []byte{8, 0, 1, 0, 'x', 0, 0, 0}))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			msgs, err := ParseMessages(order, b)
			if err != nil {
				continue
			}
			for _, m := range msgs {
				readMessage(t, order, m, len(b))
			}
		}
	})
}

// readMessage checks one parsed message's bounds and runs every decoder on it.
func readMessage(t *testing.T, order binary.ByteOrder, m Message, total int) {
	if int(m.Len) > total || len(m.Data) != int(m.Len)-HeaderLen {
		t.Fatalf("message %+v from %d bytes", m.Header, total)
	}
	_, _, _ = parseAck(order, m.Flags, m.Data)
	_, _ = parseDone(order, m.Data)
	if attrs, err := ParseAttrs(order, m.Data); err == nil {
		walk(attrs, 0)
	}
}

// FuzzNlAttrs (brief N-01 6.3): nested attributes of any shape decode or fail, without panic.
func FuzzNlAttrs(f *testing.F) {
	f.Add(sampleBytes(binary.LittleEndian)[HeaderLen+4:])
	f.Add([]byte{8, 0, 7, 0x80, 4, 0, 1, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		attrs, err := ParseAttrs(binary.NativeEndian, b)
		if err != nil {
			return
		}
		for _, a := range attrs {
			if len(a.Data) > len(b) {
				t.Fatalf("attribute of %d bytes from %d", len(a.Data), len(b))
			}
		}
		walk(attrs, 0)
		c := newConn(&fakeSocket{}, 0, binary.NativeEndian, "fuzz")
		_, _ = parseFamily(c, append([]byte{1, 2, 0, 0}, b...))
	})
}

func sampleBytes(order binary.ByteOrder) []byte {
	body, _ := NewBuilder(order).Raw([]byte{2, 24, 0, 0}).Uint32(1, 7).Nest(3, func(b *Builder) { b.String(1, "lo") }).Done()
	return AppendMessage(order, nil, Message{Header: Header{Type: 20, Seq: 1}, Data: body})
}
