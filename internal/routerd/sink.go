package routerd

import (
	"io"
	"sync/atomic"
	"time"
)

// The writer of the log lines. stdout is a pipe procd reads (brief 3.2); when procd or logd
// stall, a write(2) to it blocks for as long as they do. The daemon's loop therefore never
// writes: it offers each finished line to a bounded queue and goes on, and one goroutine does
// the writes. A line the queue cannot take is dropped and counted by the logger. Nothing here
// needs a system call the blocking write did not need: no fcntl, no poll, no O_NONBLOCK (the
// descriptor is shared with whoever started the daemon and stays as it was given).

const (
	// queueLines is the room of the queue: at most queueLines lines of MaxLineBytes each wait
	// in memory (16 KiB), more than the line-rate cap lets through in one window.
	queueLines = 32
	// flushBound is how long a stop or a panic waits for the last lines to leave. With the
	// markers written before (a few writes in a RAM folder) the stop stays well inside
	// StopBound whatever stdout does; after it the process exits and the lines are lost.
	flushBound = 500 * time.Millisecond
)

// entry is one line of the queue; ack, when set, is closed once the line (and so every line
// before it) was handed to stdout.
type entry struct {
	line []byte
	ack  chan<- struct{}
}

// sink owns stdout: only its goroutine writes there (KF-0254: one writer).
type sink struct {
	out   io.Writer
	queue chan entry
	// writeErrors counts lines stdout did not take (a closed pipe); the daemon goes on.
	writeErrors atomic.Int64
	// broken is closed when the writer goroutine ended in a panic.
	broken chan struct{}
}

// newSink starts the writer goroutine.
func newSink(out io.Writer) *sink {
	s := &sink{out: out, queue: make(chan entry, queueLines), broken: make(chan struct{})}
	spawn(s.write, func() { close(s.broken) })
	return s
}

// spawn is the one place of this package that starts a goroutine: a panic in fn is recovered
// and reported through onPanic (which must not panic itself), so that no panic value ever
// reaches the runtime's own printer (F-04c 3.7.2; brief 3.1 point 7).
func spawn(fn, onPanic func()) {
	go func() {
		defer func() {
			if recover() != nil {
				onPanic()
			}
		}()
		fn()
	}()
}

// write is the writer goroutine: it ends when the queue is closed and empty.
func (s *sink) write() {
	for e := range s.queue {
		if e.line != nil {
			s.put(e.line)
		}
		if e.ack != nil {
			close(e.ack)
		}
	}
}

// put is the one write to stdout of this package.
func (s *sink) put(line []byte) {
	if n, err := s.out.Write(line); err != nil || n != len(line) {
		s.writeErrors.Add(1)
	}
}

// room reports whether the queue takes another line now. Only the daemon's loop offers lines,
// so room is still there when offer is called right after.
func (s *sink) room() bool { return len(s.queue) < cap(s.queue) }

// offer hands a line to the writer without waiting; false: the queue is full, the line is lost.
func (s *sink) offer(line []byte) bool {
	select {
	case s.queue <- entry{line: line}:
		return true
	default:
		return false
	}
}

// finish hands over the last line and waits until it was written or the deadline passed,
// whichever is first; then the queue is closed. It reports whether the line was written.
func (s *sink) finish(line []byte, deadline <-chan time.Time) bool {
	defer close(s.queue)
	return s.through(line, deadline)
}

// through queues a line, waiting for room if it must, and waits until the writer has written it.
func (s *sink) through(line []byte, deadline <-chan time.Time) bool {
	ack := make(chan struct{})
	select {
	case s.queue <- entry{line: line, ack: ack}:
	case <-s.broken:
		return false
	case <-deadline:
		return false
	}
	select {
	case <-ack:
		return true
	case <-s.broken:
		return false
	case <-deadline:
		return false
	}
}
