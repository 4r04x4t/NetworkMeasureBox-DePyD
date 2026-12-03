package nl

import (
	"context"
	"encoding/binary"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"nmb/platform"
)

// DefaultTimeout is how long a request whose context has no deadline waits in silence for its
// answer (F-04d 4.0.1).
const DefaultTimeout = 5 * time.Second

// waitSlice is one receive timeout; idleSlices of them make DefaultTimeout.
const (
	waitSlice  = 250 * time.Millisecond
	idleSlices = int(DefaultTimeout / waitSlice)
)

// dumpTries is how often a dump the kernel marks NLM_F_DUMP_INTR is read before the request
// fails as busy (brief N-01 5.2).
const dumpTries = 3

// Conn is a request socket: one request and its answer at a time, in the network namespace of
// the thread that opened it, for its whole life.
type Conn struct {
	mu     sync.Mutex
	s      socket
	r      reader
	pid    uint32
	seq    uint32
	order  binary.ByteOrder
	strict bool
	proto  string

	forged atomic.Uint64
	stray  atomic.Uint64
}

// Dial opens a request socket of the protocol (unix.NETLINK_ROUTE, unix.NETLINK_GENERIC, ...)
// with extended acknowledgements and, where the kernel has it, strict checking of dump
// requests (NETLINK_GET_STRICT_CHK: the kernel filters a dump by the request's header fields).
func Dial(proto int) (*Conn, error) {
	s, pid, err := openSocket(proto)
	if err != nil {
		return nil, err
	}
	c := newConn(s, pid, binary.NativeEndian, protoName(proto))
	c.strict = unix.SetsockoptInt(s.fd, unix.SOL_NETLINK, unix.NETLINK_GET_STRICT_CHK, 1) == nil
	return c, nil
}

func newConn(s socket, pid uint32, order binary.ByteOrder, proto string) *Conn {
	c := &Conn{s: s, pid: pid, order: order, proto: proto}
	c.r = reader{s: s, forged: func() { c.forged.Add(1) }}
	return c
}

// Close closes the socket.
func (c *Conn) Close() error { return c.s.close() }

// Pid is the socket's port id, which the kernel assigned.
func (c *Conn) Pid() uint32 { return c.pid }

// Strict reports whether the kernel filters dumps by the request (NETLINK_GET_STRICT_CHK).
func (c *Conn) Strict() bool { return c.strict }

// Stats are the counters of datagrams and messages the socket dropped.
type Stats struct {
	Forged uint64 // datagrams whose sender was not the kernel
	Stray  uint64 // messages of another sequence or port id (late answers of timed-out requests)
}

// Stats reads the counters.
func (c *Conn) Stats() Stats { return Stats{Forged: c.forged.Load(), Stray: c.stray.Load()} }

// Execute sends one request and returns the messages of its answer. A dump (FlagDump in
// m.Flags) ends at NLMSG_DONE and is read again when the kernel marks it interrupted; any
// other request asks for an acknowledgement and ends at it, so success is only what the kernel
// confirmed (F04d-R06). op names the operation in the error ("link dump"); the error is a
// *platform.Error. Seq and Pid of m are set here.
func (c *Conn) Execute(ctx context.Context, op string, m Message) ([]Message, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m.Flags |= FlagRequest
	if m.Flags&FlagDump != FlagDump {
		m.Flags |= FlagAck
	}
	for try := 0; ; try++ {
		out, intr, err := c.once(ctx, op, m)
		if err != nil || !intr {
			return out, err
		}
		if try+1 >= dumpTries {
			return nil, &platform.Error{Op: op, Object: c.proto, Code: CodeBusy,
				Reason: "the dump changed while it was read " + strconv.Itoa(dumpTries) + " times"}
		}
	}
}

// once sends the request once and reads its answer; intr reports NLM_F_DUMP_INTR. The wait is
// cut into slices of the kernel's receive timeout, so no clock is read here: the request ends
// when ctx ends, or, for a context without a deadline, after DefaultTimeout of silence.
func (c *Conn) once(ctx context.Context, op string, m Message) ([]Message, bool, error) {
	c.seq++
	m.Seq, m.Pid = c.seq, c.pid
	if err := c.s.setTimeout(waitSlice); err != nil {
		return nil, false, sysError(op, c.proto, err)
	}
	if err := c.s.send(AppendMessage(c.order, nil, m)); err != nil {
		return nil, false, sysError(op, c.proto, err)
	}
	_, bounded := ctx.Deadline()
	a := answer{seq: m.Seq, pid: c.pid}
	for idle := 0; !a.done; {
		if err := ctx.Err(); err != nil {
			return nil, false, &platform.Error{Op: op, Object: c.proto, Code: CodeTimeout, Reason: err.Error()}
		}
		err := c.read(op, &a)
		var pe *platform.Error
		if errors.As(err, &pe) && pe.Code == CodeTimeout {
			if idle++; !bounded && idle >= idleSlices {
				return nil, false, err
			}
			continue
		}
		if err != nil {
			return nil, false, err
		}
	}
	return a.out, a.intr, a.err
}

// read reads one datagram of the answer into a.
func (c *Conn) read(op string, a *answer) error {
	b, err := c.r.next()
	switch {
	case errors.Is(err, errTimedOut):
		return &platform.Error{Op: op, Object: c.proto, Code: CodeTimeout, Reason: err.Error()}
	case errors.Is(err, errTruncated), errors.Is(err, errTooLarge):
		return &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: err.Error()}
	case err != nil:
		return sysError(op, c.proto, err)
	}
	msgs, err := ParseMessages(c.order, b)
	if err != nil {
		return &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: clip(err.Error())}
	}
	for _, m := range msgs {
		if !a.take(c.order, m) {
			c.stray.Add(1)
		}
		if a.done {
			break
		}
	}
	if a.err != nil {
		a.err = c.wrap(op, a.err)
	}
	return nil
}

// wrap turns a kernel refusal into the platform error.
func (c *Conn) wrap(op string, err error) error {
	var k *kernelError
	if errors.As(err, &k) {
		return errnoError(op, c.proto, k.errno, k.text)
	}
	var pe *platform.Error
	if errors.As(err, &pe) {
		return pe
	}
	return &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: clip(err.Error())}
}
