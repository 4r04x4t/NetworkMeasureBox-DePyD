package nl

import (
	"context"
	"errors"
	"strconv"
	"syscall"

	"nmb/platform"
)

// MaxBatch bounds the messages of one batch (a firewall model of a few hundred rules fits).
const MaxBatch = 4096

// Batch sends msgs as one nfnetlink transaction: begin and end carry the resource id res
// (struct nfgenmsg, NFNL_SUBSYS_*), every message in between asks for an acknowledgement, and
// the call returns when the kernel acknowledged each one. The kernel applies the batch as a
// whole or not at all; the first refusal is the error, naming its message's index in Reason.
// Seq and Pid of the messages are set here.
func (c *Conn) Batch(ctx context.Context, op string, begin, end uint16, res []byte, msgs []Message) error {
	if len(msgs) == 0 || len(msgs) > MaxBatch {
		return &platform.Error{Op: op, Object: c.proto, Code: "invalid", Reason: "batch of " + strconv.Itoa(len(msgs)) + " messages"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.s.setTimeout(waitSlice); err != nil {
		return sysError(op, c.proto, err)
	}
	c.seq++
	buf := AppendMessage(c.order, nil, Message{Type: begin, Flags: FlagRequest, Seq: c.seq, Pid: c.pid, Data: res})
	first := c.seq + 1
	for _, m := range msgs {
		c.seq++
		m.Flags |= FlagRequest | FlagAck
		m.Seq, m.Pid = c.seq, c.pid
		buf = AppendMessage(c.order, buf, m)
	}
	last := c.seq
	c.seq++
	buf = AppendMessage(c.order, buf, Message{Type: end, Flags: FlagRequest, Seq: c.seq, Pid: c.pid, Data: res})
	if len(buf) > MaxDatagram {
		return &platform.Error{Op: op, Object: c.proto, Code: "invalid", Reason: "batch larger than one datagram"}
	}
	if err := c.s.send(buf); err != nil {
		return sysError(op, c.proto, err)
	}
	return c.batchAcks(ctx, op, first, last)
}

// batchAcks reads until every message of seq first..last has its acknowledgement.
func (c *Conn) batchAcks(ctx context.Context, op string, first, last uint32) error {
	_, bounded := ctx.Deadline()
	want := int(last - first + 1)
	var firstErr error
	for idle := 0; want > 0; {
		if err := ctx.Err(); err != nil {
			return &platform.Error{Op: op, Object: c.proto, Code: CodeTimeout, Reason: err.Error()}
		}
		msgs, err := c.datagram(op)
		var pe *platform.Error
		if errors.As(err, &pe) && pe.Code == CodeTimeout {
			if idle++; !bounded && idle >= idleSlices {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if !c.ack(op, m, first, last, &firstErr) {
				c.stray.Add(1)
				continue
			}
			want--
		}
	}
	return firstErr
}

// ack files one acknowledgement of the batch; it reports false for a message that is not one.
func (c *Conn) ack(op string, m Message, first, last uint32, firstErr *error) bool {
	if m.Pid != c.pid || m.Seq < first || m.Seq > last || m.Type != TypeError {
		return false
	}
	e, text, perr := parseAck(c.order, m.Flags, m.Data)
	if *firstErr == nil && (perr != nil || e != 0) {
		*firstErr = c.wrap(op, batchErr(e, text, perr, m.Seq-first))
	}
	return true
}

func batchErr(e syscall.Errno, text string, perr error, index uint32) error {
	if perr != nil {
		return perr
	}
	return &kernelError{errno: e, text: "message " + strconv.FormatUint(uint64(index), 10) + ": " + text}
}

// datagram reads one datagram and parses its messages.
func (c *Conn) datagram(op string) ([]Message, error) {
	b, err := c.r.next()
	switch {
	case errors.Is(err, errTimedOut):
		return nil, &platform.Error{Op: op, Object: c.proto, Code: CodeTimeout, Reason: err.Error()}
	case errors.Is(err, errTruncated), errors.Is(err, errTooLarge):
		return nil, &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: err.Error()}
	case err != nil:
		return nil, sysError(op, c.proto, err)
	}
	msgs, err := ParseMessages(c.order, b)
	if err != nil {
		return nil, &platform.Error{Op: op, Object: c.proto, Code: CodeLost, Reason: clip(err.Error())}
	}
	return msgs, nil
}
