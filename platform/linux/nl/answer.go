package nl

import (
	"encoding/binary"
	"syscall"
)

// kernelError is a refusal by the kernel (NLMSG_ERROR with a negative errno, or a dump that
// ended with one), before it becomes the platform error.
type kernelError struct {
	errno syscall.Errno
	text  string
}

func (e *kernelError) Error() string { return e.errno.Error() + ": " + e.text }

// answer collects the answer to one request: only messages of its sequence number sent to the
// socket's own port id count (anything else is a late answer to an earlier request, or not
// meant for this socket).
type answer struct {
	seq, pid uint32
	out      []Message
	intr     bool
	done     bool
	err      error
}

// take files one message; it reports false for a message that is not part of this answer.
func (a *answer) take(order binary.ByteOrder, m Message) bool {
	if m.Seq != a.seq || m.Pid != a.pid {
		return false
	}
	if m.Flags&FlagDumpIntr != 0 {
		a.intr = true
	}
	switch m.Type {
	case TypeError:
		a.done = true
		e, text, err := parseAck(order, m.Flags, m.Data)
		a.setErr(e, text, err)
	case TypeDone:
		a.done = true
		e, err := parseDone(order, m.Data)
		a.setErr(e, "the dump ended with an error", err)
	case TypeNoop:
	default:
		a.out = append(a.out, m)
	}
	return true
}

func (a *answer) setErr(e syscall.Errno, text string, err error) {
	switch {
	case err != nil:
		a.err = err
	case e != 0:
		a.err = &kernelError{errno: e, text: text}
	}
}
