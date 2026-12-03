// Package nl is the native build's own netlink codec and socket layer (brief N-01 5.2, part
// N-01a; F-04d 4.16, proposal of section 12): message framing, the attribute codec with its
// byte-order rules, request and reply with sequence and port-id matching, dumps with the
// NLM_F_DUMP_INTR retry, multicast subscriptions that report a lost stream, and the generic
// netlink family lookup. It knows no rtnetlink, ethtool or nf_tables object: the backends
// (platform/linux/rtnl, tune, and N-02's, N-07's, N-13's) decode their own messages with it.
//
// It is kept apart from the test bed's writer internal/testbed/nl on purpose (brief F-06,
// decision Q6): the conformance tests compare the two, so one fault cannot hide another.
//
// Every input is the kernel's or a forger's datagram: lengths are checked before any slice,
// the sender must be the kernel (port id 0), a truncated datagram is an error, and nothing is
// allocated beyond the datagram that was read (O-F04-457, N01-R10).
package nl

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Message types and flags of the netlink core (linux/netlink.h, Linux 6.12).
const (
	TypeNoop  = 0x1 // NLMSG_NOOP
	TypeError = 0x2 // NLMSG_ERROR
	TypeDone  = 0x3 // NLMSG_DONE
	// TypeMinData is the first type that carries data of a protocol (NLMSG_MIN_TYPE).
	TypeMinData = 0x10

	FlagRequest  = 0x1   // NLM_F_REQUEST
	FlagMulti    = 0x2   // NLM_F_MULTI
	FlagAck      = 0x4   // NLM_F_ACK
	FlagEcho     = 0x8   // NLM_F_ECHO
	FlagDumpIntr = 0x10  // NLM_F_DUMP_INTR: the dump changed while it was read
	FlagRoot     = 0x100 // NLM_F_ROOT (get requests); NLM_F_REPLACE (new requests)
	FlagMatch    = 0x200 // NLM_F_MATCH; NLM_F_EXCL
	FlagDump     = FlagRoot | FlagMatch
	FlagReplace  = 0x100 // NLM_F_REPLACE
	FlagExcl     = 0x200 // NLM_F_EXCL
	FlagCreate   = 0x400 // NLM_F_CREATE
	FlagAppend   = 0x800 // NLM_F_APPEND

	// Flags of an NLMSG_ERROR message (acknowledgement flags).
	flagCapped  = 0x100 // NLM_F_CAPPED: the request was not echoed in full
	flagAckTLVs = 0x200 // NLM_F_ACK_TLVS: extended-acknowledgement attributes follow
)

// HeaderLen is the size of struct nlmsghdr.
const HeaderLen = 16

// alignTo is NLMSG_ALIGNTO and NLA_ALIGNTO.
const alignTo = 4

// align rounds n up to the netlink alignment. n is at most a datagram's length (MaxDatagram),
// so the sum cannot overflow int on a 32-bit CPU.
func align(n int) int { return (n + alignTo - 1) &^ (alignTo - 1) }

// Header is struct nlmsghdr.
type Header struct {
	Len   uint32
	Type  uint16
	Flags uint16
	Seq   uint32
	Pid   uint32
}

// Message is one netlink message: its header and the payload after it (without padding). Data
// points into the datagram it was parsed from.
type Message struct {
	Header
	Data []byte
}

// ErrMalformed is the cause of every decode error: the bytes do not follow the netlink format.
var ErrMalformed = errors.New("nl: malformed netlink data")

// AppendMessage appends m, with its length filled in and its payload padded, to dst in the
// host's byte order (order is binary.NativeEndian on a real socket; tests pass both orders).
func AppendMessage(order binary.ByteOrder, dst []byte, m Message) []byte {
	n := HeaderLen + len(m.Data)
	var h [HeaderLen]byte
	order.PutUint32(h[0:], uint32(n)) // #nosec G115 -- a request is far below 4 GiB
	order.PutUint16(h[4:], m.Type)
	order.PutUint16(h[6:], m.Flags)
	order.PutUint32(h[8:], m.Seq)
	order.PutUint32(h[12:], m.Pid)
	dst = append(dst, h[:]...)
	dst = append(dst, m.Data...)
	return append(dst, make([]byte, align(n)-n)...)
}

// ParseMessages splits one datagram into its messages. Every length is checked against what
// is left: a header that claims more than the datagram holds, or less than a header, is
// ErrMalformed. The last message may lack its padding (the kernel never sends that, but a
// forger may); nothing is copied.
func ParseMessages(order binary.ByteOrder, b []byte) ([]Message, error) {
	var out []Message
	for len(b) > 0 {
		if len(b) < HeaderLen {
			return nil, fmt.Errorf("%w: %d bytes left, less than a header", ErrMalformed, len(b))
		}
		h := parseHeader(order, b)
		// The length is compared as a 64-bit number before it becomes an index (32-bit CPUs).
		if int64(h.Len) < HeaderLen || int64(h.Len) > int64(len(b)) {
			return nil, fmt.Errorf("%w: message length %d with %d bytes left", ErrMalformed, h.Len, len(b))
		}
		n := int(h.Len)
		out = append(out, Message{Header: h, Data: b[HeaderLen:n:n]})
		next := align(n)
		if next >= len(b) {
			break
		}
		b = b[next:]
	}
	return out, nil
}

func parseHeader(order binary.ByteOrder, b []byte) Header {
	return Header{
		Len:   order.Uint32(b[0:]),
		Type:  order.Uint16(b[4:]),
		Flags: order.Uint16(b[6:]),
		Seq:   order.Uint32(b[8:]),
		Pid:   order.Uint32(b[12:]),
	}
}
