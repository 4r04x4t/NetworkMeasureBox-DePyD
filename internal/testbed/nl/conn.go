package nl

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// Message types and flags of the netlink core (linux/netlink.h).
const (
	msgError = 0x2 // NLMSG_ERROR
	msgDone  = 0x3 // NLMSG_DONE

	FlagRequest  = 0x1   // NLM_F_REQUEST
	FlagMulti    = 0x2   // NLM_F_MULTI
	FlagAck      = 0x4   // NLM_F_ACK
	flagDumpIntr = 0x10  // NLM_F_DUMP_INTR: the dump changed while it was read
	FlagDump     = 0x300 // NLM_F_ROOT | NLM_F_MATCH
	FlagReplace  = 0x100 // NLM_F_REPLACE
	FlagExcl     = 0x200 // NLM_F_EXCL
	FlagCreate   = 0x400 // NLM_F_CREATE
)

// recvBuf is the size of one receive: a dump answer comes in datagrams of at most a page or
// 32 KiB, so 64 KiB holds any of them.
const recvBuf = 64 * 1024

// Conn is a netlink socket of one protocol. It belongs to the network namespace of the thread
// that opened it, for its whole life. A Conn may be shared: one request and its answer at a time.
type Conn struct {
	mu    sync.Mutex
	fd    int
	seq   uint32
	order binary.ByteOrder
}

// Dial opens a netlink socket of the protocol (unix.NETLINK_ROUTE, unix.NETLINK_NETFILTER) in
// the calling thread's network namespace, connected to the kernel (port id 0).
func Dial(proto int) (*Conn, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return nil, fmt.Errorf("nl: netlink socket: %w", err)
	}
	kernel := &unix.SockaddrNetlink{Family: unix.AF_NETLINK}
	if err := unix.Bind(fd, kernel); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("nl: binding the netlink socket: %w", err)
	}
	if err := unix.Connect(fd, kernel); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("nl: connecting the netlink socket to the kernel: %w", err)
	}
	// Extended acknowledgements give the kernel's error text; a kernel without them ignores it.
	_ = unix.SetsockoptInt(fd, unix.SOL_NETLINK, unix.NETLINK_EXT_ACK, 1)
	return newConn(fd), nil
}

// newConn wraps a socket that is connected to its peer (the kernel; a test's socket pair).
func newConn(fd int) *Conn { return &Conn{fd: fd, order: binary.NativeEndian} }

// Close closes the socket.
func (c *Conn) Close() error { return unix.Close(c.fd) }

// Order is the byte order of the socket's messages (the host's).
func (c *Conn) Order() binary.ByteOrder { return c.order }

func (c *Conn) next() uint32 {
	c.seq++
	return c.seq
}

// Errno is a kernel refusal of one request, with the kernel's message when it gave one.
type Errno struct {
	Errno syscall.Errno
	Text  string
}

func (e *Errno) Error() string {
	if e.Text != "" {
		return e.Errno.Error() + ": " + e.Text
	}
	return e.Errno.Error()
}

// Unwrap lets errors.Is match the errno (unix.EEXIST, unix.EPERM, ...).
func (e *Errno) Unwrap() error { return e.Errno }

// send writes one datagram to the connected peer.
func (c *Conn) send(b []byte, what string) error {
	if _, err := unix.Write(c.fd, b); err != nil {
		return fmt.Errorf("nl: sending %s: %w", what, err)
	}
	return nil
}

// Do sends one request with an acknowledgement and returns the reply messages before it.
func (c *Conn) Do(typ, flags uint16, body []byte) ([]Message, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seq := c.next()
	m := Encode(c.order, Message{Type: typ, Flags: flags | FlagRequest | FlagAck, Seq: seq, Data: body})
	if err := c.send(m, "the request"); err != nil {
		return nil, err
	}
	return c.collect(map[uint32]bool{seq: true}, seq)
}

// Dump sends a dump request and returns every message of the answer.
func (c *Conn) Dump(typ uint16, body []byte) ([]Message, error) {
	return c.Do(typ, FlagDump, body)
}

// SendBatch sends several messages in one datagram, then a sentinel request; it returns the
// first error of any of them. Used for nf_tables transactions, whose begin and end messages
// get no acknowledgement of their own; but a failed commit is reported on the first message
// of the batch (nfnetlink_rcv_batch acks the batch's first header with the commit's error,
// net/netfilter/nfnetlink.c, Linux 6.18), so the first message's sequence is always read.
func (c *Conn) SendBatch(msgs []Message, sentinel Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var buf []byte
	want := map[uint32]bool{}
	for i, m := range msgs {
		m.Seq = c.next()
		m.Flags |= FlagRequest
		if i == 0 || m.Flags&FlagAck != 0 {
			want[m.Seq] = true
		}
		buf = append(buf, Encode(c.order, m)...)
	}
	if err := c.send(buf, "the batch"); err != nil {
		return err
	}
	sentinel.Seq = c.next()
	sentinel.Flags |= FlagRequest | FlagAck
	if err := c.send(Encode(c.order, sentinel), "the sentinel"); err != nil {
		return err
	}
	want[sentinel.Seq] = true
	_, err := c.collect(want, sentinel.Seq)
	return err
}

// collect reads until the acknowledgement of last; an error for any sequence of want is
// returned after the reading ends, so no answer is left in the socket.
func (c *Conn) collect(want map[uint32]bool, last uint32) ([]Message, error) {
	var out []Message
	var first error
	buf := make([]byte, recvBuf)
	for {
		n, from, err := unix.Recvfrom(c.fd, buf, 0)
		if err != nil {
			return nil, fmt.Errorf("nl: receiving: %w", err)
		}
		if sa, ok := from.(*unix.SockaddrNetlink); ok && sa.Pid != 0 {
			continue // only the kernel (port id 0) answers a request
		}
		// Each datagram gets its own copy: the messages point into it, and the next receive
		// would overwrite a shared buffer.
		msgs, err := ParseMessages(c.order, bytes.Clone(buf[:n]))
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			done, err := c.handle(m, want, last, &out)
			if err != nil && first == nil {
				first = err
			}
			if done {
				return out, first
			}
		}
	}
}

// handle files one reply message; it reports whether the answer to last is complete.
func (c *Conn) handle(m Message, want map[uint32]bool, last uint32, out *[]Message) (bool, error) {
	if !want[m.Seq] {
		return false, nil // a stray message of an earlier request
	}
	if m.Flags&flagDumpIntr != 0 {
		return false, fmt.Errorf("nl: the dump changed while it was read (NLM_F_DUMP_INTR): %w", unix.EINTR)
	}
	switch m.Type {
	case msgError:
		err := parseError(c.order, m.Flags, m.Data)
		return m.Seq == last, err
	case msgDone:
		return m.Seq == last, parseDone(c.order, m.Data)
	default:
		*out = append(*out, m)
		return false, nil
	}
}

// parseDone reads the int a NLMSG_DONE carries: 0, or the negative errno of a dump that failed
// part way (netlink_dump_done, net/netlink/af_netlink.c). An old kernel sends no int.
func parseDone(order binary.ByteOrder, b []byte) error {
	if len(b) < 4 {
		return nil
	}
	code := int32(order.Uint32(b)) // #nosec G115 -- the kernel writes a signed int here
	if code == 0 {
		return nil
	}
	if code > 0 || code < -maxErrno {
		return fmt.Errorf("%w: dump end code %d", errMalformed, code)
	}
	return &Errno{Errno: syscall.Errno(uint32(-code)), Text: "the dump ended with an error"} // #nosec G115 -- 1..maxErrno, checked above
}

// Extended acknowledgement attributes (linux/netlink.h, enum nlmsgerr_attrs).
const (
	extAckMsg     = 1      // NLMSGERR_ATTR_MSG
	flagCapped    = 0x100  // NLM_F_CAPPED: the request was not echoed in full
	flagAckTLVs   = 0x200  // NLM_F_ACK_TLVS: attributes follow
	nlmsgerrFixed = 4 + 16 // int error + struct nlmsghdr
)

// maxErrno is the largest errno a kernel returns (MAX_ERRNO, include/linux/err.h).
const maxErrno = 4095

// parseError reads struct nlmsgerr: 0 is an acknowledgement, a negative value an errno. flags
// are those of the error message itself (NLM_F_CAPPED, NLM_F_ACK_TLVS).
func parseError(order binary.ByteOrder, flags uint16, b []byte) error {
	if len(b) < 4 {
		return fmt.Errorf("%w: error message of %d bytes", errMalformed, len(b))
	}
	code := int32(order.Uint32(b)) // #nosec G115 -- the kernel writes a signed int here
	if code == 0 {
		return nil
	}
	if code > 0 || code < -maxErrno {
		return fmt.Errorf("%w: error code %d", errMalformed, code)
	}
	e := &Errno{Errno: syscall.Errno(uint32(-code))} // #nosec G115 -- 1..maxErrno, checked above
	if flags&flagAckTLVs != 0 {
		e.Text = extAckText(order, flags, b)
	}
	return e
}

// extAckText reads the kernel's message from an extended acknowledgement: the attributes
// follow the echoed request, which is only its header when the kernel capped it.
func extAckText(order binary.ByteOrder, flags uint16, b []byte) string {
	if len(b) < nlmsgerrFixed {
		return ""
	}
	start := nlmsgerrFixed
	if flags&flagCapped == 0 {
		// The echoed length is compared as a 64-bit number before it becomes an index: on a
		// 32-bit CPU a length near 2 GiB would overflow int when aligned (REQ-RM-1017).
		echoed := int64(order.Uint32(b[4:]))
		if echoed < headerLen || echoed > int64(len(b)-4) {
			return ""
		}
		start = 4 + align(int(echoed)) // #nosec G115 -- at most len(b), checked above
	}
	if start > len(b) {
		return ""
	}
	attrs, err := ParseAttrs(order, b[start:])
	if err != nil {
		return ""
	}
	if a, ok := Find(attrs, extAckMsg); ok {
		return a.String()
	}
	return ""
}

// IsErrno reports whether err is a kernel refusal with that errno.
func IsErrno(err error, errno syscall.Errno) bool { return errors.Is(err, errno) }
