package log

import (
	"io"
	"os"
	"strconv"
	"syscall"
)

// sinkQueue is the bounded channel of the stream and the file sink (brief 3.5.1, 3.5.2): when it
// is full the newest line is dropped and counted; the caller never waits.
const sinkQueue = 1024

// streamItem is one line for the supervisor stream.
type streamItem struct {
	line     []byte
	prio     int
	internal bool
}

// streamSink writes each line to the service's standard output from its own goroutine
// (O-F04-359): a stalled journald fills the channel, then lines are dropped and counted
// (stream_dropped) and one sink_failed per minute goes to the other sinks. A stuck write is not
// cancelled (a pipe write cannot be); it only stops the stream.
type streamSink struct {
	w       io.Writer
	journal bool
	ch      chan streamItem
	core    *Core
	quit    chan struct{}
	done    chan struct{}
}

func newStreamSink(w io.Writer, journal bool, c *Core) *streamSink {
	s := &streamSink{w: w, journal: journal, ch: make(chan streamItem, sinkQueue), core: c,
		quit: make(chan struct{}), done: make(chan struct{})}
	go s.run()
	return s
}

func (s *streamSink) offer(line []byte, lvl Level, internal bool) {
	select {
	case s.ch <- streamItem{line: line, prio: lvl.Priority(), internal: internal}:
	default:
		s.core.count.dropped[sinkStream].Add(1)
		s.core.sinkFailed(sinkStream, nil, syscall.EAGAIN, internal)
	}
}

func (s *streamSink) run() {
	defer close(s.done)
	buf := make([]byte, 0, 512)
	for {
		select {
		case it := <-s.ch:
			buf = s.write(buf, it)
		case <-s.quit:
			s.drain(buf)
			return
		}
	}
}

// drain writes the lines queued at a stop.
func (s *streamSink) drain(buf []byte) {
	for {
		select {
		case it := <-s.ch:
			buf = s.write(buf, it)
		default:
			return
		}
	}
}

// write writes one line with one Write call (F-04c 4.2).
func (s *streamSink) write(buf []byte, it streamItem) []byte {
	buf = buf[:0]
	if s.journal {
		buf = append(strconv.AppendInt(append(buf, '<'), int64(it.prio), 10), '>')
	}
	buf = append(buf, it.line...)
	if _, err := s.w.Write(buf); err != nil {
		s.core.sinkFailed(sinkStream, nil, err, it.internal)
	}
	return buf
}

// close ends the stream after the queued lines were written. The channel stays open, so a line
// offered later is queued or dropped, never a panic.
func (s *streamSink) close() {
	close(s.quit)
	<-s.done
}

// ParseJournalStream reads $JOURNAL_STREAM strictly (brief 3.5.1): exactly two decimal parts
// separated by one colon, each 1 to 20 digits that fit uint64 (no sign, no spaces, no other
// base). Anything else is false.
func ParseJournalStream(v string) (dev, ino uint64, ok bool) {
	colon := -1
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == ':' && colon < 0:
			colon = i
		case c < '0' || c > '9':
			return 0, 0, false
		}
	}
	if colon < 1 || colon > 20 || len(v)-colon-1 < 1 || len(v)-colon-1 > 20 {
		return 0, 0, false
	}
	d, err1 := strconv.ParseUint(v[:colon], 10, 64)
	i, err2 := strconv.ParseUint(v[colon+1:], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return d, i, true
}

// JournalMatches reports whether f (descriptor 1) is the journal stream that $JOURNAL_STREAM
// names: device and inode equal (systemd.exec). Stat_t.Dev and Ino have other Go types on other
// architectures and are widened to uint64. An fstat error means no prefix.
func JournalMatches(env string, f *os.File) bool {
	dev, ino, ok := ParseJournalStream(env)
	if !ok || f == nil {
		return false
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(int(f.Fd()), &st); err != nil { // #nosec G115 -- a descriptor number
		return false
	}
	return uint64(st.Dev) == dev && uint64(st.Ino) == ino
}
