package nl

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.Join(strings.Fields(s), ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sample builds RTM_NEWADDR-shaped bytes: a 4-byte fixed header, a u32, a network-order u32 and
// a nested attribute holding a string.
func sample(t *testing.T, order binary.ByteOrder) []byte {
	t.Helper()
	body, err := NewBuilder(order).Raw([]byte{2, 24, 0, 0}).Uint32(1, 0x01020304).BigEndian32(2, 0xc0000201).
		Nest(3, func(b *Builder) { b.String(1, "lo") }).Done()
	if err != nil {
		t.Fatal(err)
	}
	return AppendMessage(order, nil, Message{Header: Header{Type: 20, Flags: FlagRequest | FlagAck, Seq: 1, Pid: 7}, Data: body})
}

// F04d-R17, T-N01-05 (big-endian variants): the codec writes and reads the order it is given;
// attributes flagged NLA_F_NET_BYTEORDER are network order on both. Golden bytes from
// linux/netlink.h by hand.
func TestNlCodecBothOrders(t *testing.T) {
	cases := []struct {
		name  string
		order binary.ByteOrder
		want  string
	}{
		{"little", binary.LittleEndian, `30000000 1400 0500 01000000 07000000 02180000
			08000100 04030201  08000240 c0000201  0c000380 07000100 6c6f0000`},
		{"big", binary.BigEndian, `00000030 0014 0005 00000001 00000007 02180000
			00080001 01020304  00084002 c0000201  000c8003 00070001 6c6f0000`},
	}
	for _, c := range cases {
		got := sample(t, c.order)
		if want := unhex(t, c.want); !bytes.Equal(got, want) {
			t.Errorf("%s:\n got %x\nwant %x", c.name, got, want)
		}
		msgs, err := ParseMessages(c.order, got)
		if err != nil || len(msgs) != 1 || msgs[0].Seq != 1 || msgs[0].Pid != 7 || msgs[0].Type != 20 {
			t.Fatalf("%s: %+v %v", c.name, msgs, err)
		}
		checkSampleAttrs(t, c.name, c.order, msgs[0].Data[4:])
	}
}

func checkSampleAttrs(t *testing.T, name string, order binary.ByteOrder, b []byte) {
	t.Helper()
	attrs, err := ParseAttrs(order, b)
	if err != nil || len(attrs) != 3 {
		t.Fatalf("%s: %+v %v", name, attrs, err)
	}
	if v, err := attrs[0].Uint32(); err != nil || v != 0x01020304 {
		t.Errorf("%s: u32 %x %v", name, v, err)
	}
	if v, err := attrs[1].Uint32(); err != nil || v != 0xc0000201 || !attrs[1].NetOrder {
		t.Errorf("%s: network-order u32 %x %v", name, v, err)
	}
	inner, err := attrs[2].Attrs()
	if err != nil || !attrs[2].Nested || len(inner) != 1 || inner[0].String() != "lo" {
		t.Errorf("%s: nested %+v %v", name, inner, err)
	}
}

// N01-R10: every fixed-size payload is checked for its size before it is decoded.
func TestNlAttrSizeChecked(t *testing.T) {
	a := Attr{Type: 1, Data: []byte{1, 2, 3}}
	if _, err := a.Uint32(); !errors.Is(err, ErrMalformed) {
		t.Errorf("3-byte u32: %v", err)
	}
	if _, err := a.Uint16(); !errors.Is(err, ErrMalformed) {
		t.Errorf("3-byte u16: %v", err)
	}
	if _, err := a.Uint64(); !errors.Is(err, ErrMalformed) {
		t.Errorf("3-byte u64: %v", err)
	}
	if _, err := a.Uint8(); !errors.Is(err, ErrMalformed) {
		t.Errorf("3-byte u8: %v", err)
	}
	// An 8-byte counter near 2^64 decodes whole on any word size (KF-0497).
	big := Attr{Type: 1, Data: binary.LittleEndian.AppendUint64(nil, 1<<64-2), host: binary.LittleEndian}
	if v, err := big.Uint64(); err != nil || v != 1<<64-2 {
		t.Errorf("u64 near the wrap: %d %v", v, err)
	}
}

// N01-R10: lengths are checked against what is left; nothing past the datagram is read.
func TestNlLengthsChecked(t *testing.T) {
	bad := map[string][]byte{
		"short header":     {1, 2, 3},
		"length below 16":  unhex(t, "08000000 0300 0000 00000000 00000000"),
		"length past data": unhex(t, "40000000 0300 0000 00000000 00000000"),
	}
	for name, b := range bad {
		if _, err := ParseMessages(binary.LittleEndian, b); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	attrs := map[string][]byte{
		"attr header cut": {4, 0},
		"attr below 4":    {2, 0, 1, 0},
		"attr past data":  {9, 0, 1, 0, 1, 2, 3, 4},
	}
	for name, b := range attrs {
		if _, err := ParseAttrs(binary.LittleEndian, b); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The last attribute may lack its padding; unknown types are kept for the caller to skip.
	got, err := ParseAttrs(binary.LittleEndian, []byte{5, 0, 0x99, 0x3f, 7})
	if err != nil || len(got) != 1 || got[0].Type != 0x3f99 || len(got[0].Data) != 1 {
		t.Errorf("unpadded last attribute: %+v %v", got, err)
	}
}

// The builder refuses a payload its 16-bit length cannot hold.
func TestNlBuilderRefusesLargePayload(t *testing.T) {
	if _, err := NewBuilder(binary.LittleEndian).Bytes(1, make([]byte, 0x10000)).Done(); err == nil {
		t.Error("a 64 KiB attribute was written")
	}
	if _, err := NewBuilder(binary.LittleEndian).Nest(1, func(b *Builder) { b.Bytes(2, make([]byte, 0x10000)) }).Done(); err == nil {
		t.Error("a nested 64 KiB attribute was written")
	}
}

// F04d-R08, REQ-RM-0177: an overflowed receive buffer (ENOBUFS), a cut datagram and an
// unreadable one are ErrResync; the events after them still arrive; a forged datagram is
// dropped and counted.
func TestNlSubResync(t *testing.T) {
	ev := msg(binary.NativeEndian, unix.RTM_NEWLINK, 0, 0, 0, make([]byte, 16))
	f := &fakeSocket{queue: []datagram{
		{err: unix.ENOBUFS}, {data: ev, cut: true}, {data: []byte{1, 2, 3}},
		{data: ev, sender: 4321}, {data: ev},
	}}
	sub := &Sub{s: f, order: binary.NativeEndian, proto: "fake"}
	sub.r = reader{s: f, forged: func() { sub.forged.Add(1) }}
	for i := range 3 {
		if _, err := sub.Receive(time.Second); !errors.Is(err, ErrResync) {
			t.Fatalf("event %d: %v, want ErrResync", i, err)
		}
	}
	msgs, err := sub.Receive(time.Second)
	if err != nil || len(msgs) != 1 || msgs[0].Type != unix.RTM_NEWLINK || sub.Forged() != 1 {
		t.Fatalf("after the losses: %+v %v forged %d", msgs, err, sub.Forged())
	}
	if _, err := sub.Receive(time.Second); !errors.Is(err, ErrNoEvent) {
		t.Fatalf("empty: %v", err)
	}
}

// The request sent carries the request flag, the acknowledgement flag for a non-dump, the next
// sequence number and the socket's port id.
func TestNlRequestHeader(t *testing.T) {
	c, f := fakeConn(binary.LittleEndian, datagram{data: ack(binary.LittleEndian, 0, 1, nil)})
	if _, err := c.Execute(t.Context(), "test", Message{Header: Header{Type: unix.RTM_NEWLINK, Seq: 99, Pid: 5}}); err != nil {
		t.Fatal(err)
	}
	h := parseHeader(binary.LittleEndian, f.sent[0])
	if h.Flags != FlagRequest|FlagAck || h.Seq != 1 || h.Pid != testPid || h.Len != HeaderLen {
		t.Errorf("request header %+v", h)
	}
}
