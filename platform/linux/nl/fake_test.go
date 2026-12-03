package nl

import (
	"encoding/binary"
	"time"

	"golang.org/x/sys/unix"
)

// datagram is one scripted datagram of the fake socket.
type datagram struct {
	data        []byte
	sender      uint32 // the sender's port id; 0 is the kernel
	notNetlink  bool   // the source address is not a netlink one
	cut         bool   // the kernel truncated it (MSG_TRUNC on the real read)
	err         error  // returned instead of a datagram (unix.ENOBUFS)
	fullLenPeek int    // the length a MSG_PEEK|MSG_TRUNC read reports; 0: len(data)
}

// fakeSocket plays datagrams in order and records what was sent. An empty queue reads as the
// receive timeout (EAGAIN).
type fakeSocket struct {
	queue []datagram
	sent  [][]byte
}

func (f *fakeSocket) send(b []byte) error {
	f.sent = append(f.sent, append([]byte(nil), b...))
	return nil
}

func (f *fakeSocket) recv(b []byte, flags int) (int, int, uint32, bool, error) {
	if len(f.queue) == 0 {
		return 0, 0, 0, false, unix.EAGAIN
	}
	d := f.queue[0]
	if d.err != nil {
		f.queue = f.queue[1:]
		return 0, 0, 0, false, d.err
	}
	full := len(d.data)
	if d.fullLenPeek != 0 {
		full = d.fullLenPeek
	}
	n := copy(b, d.data)
	if flags&unix.MSG_PEEK != 0 {
		return full, 0, d.sender, !d.notNetlink, nil
	}
	f.queue = f.queue[1:]
	rflags := 0
	if d.cut || full > len(b) {
		rflags |= unix.MSG_TRUNC
	}
	if flags&unix.MSG_TRUNC != 0 {
		n = full
	}
	return n, rflags, d.sender, !d.notNetlink, nil
}

func (f *fakeSocket) setTimeout(time.Duration) error { return nil }
func (f *fakeSocket) close() error                   { return nil }

// testPid is the port id of the fake socket.
const testPid = 0x1092

func fakeConn(order binary.ByteOrder, q ...datagram) (*Conn, *fakeSocket) {
	f := &fakeSocket{queue: q}
	return newConn(f, testPid, order, "fake"), f
}

// msg encodes one message in the order.
func msg(order binary.ByteOrder, typ, flags uint16, seq, pid uint32, data []byte) []byte {
	return AppendMessage(order, nil, Message{Header: Header{Type: typ, Flags: flags, Seq: seq, Pid: pid}, Data: data})
}

// ack is an NLMSG_ERROR with the code and a capped echo of the request header.
func ack(order binary.ByteOrder, code int32, seq uint32, tlvs []byte) []byte {
	b := make([]byte, 4+HeaderLen)
	order.PutUint32(b, uint32(code)) // #nosec G115 -- test data
	flags := uint16(flagCapped)
	if tlvs != nil {
		flags |= flagAckTLVs
		b = append(b, tlvs...)
	}
	return msg(order, TypeError, flags, seq, testPid, b)
}
