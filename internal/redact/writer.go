package redact

import "io"

// Writer scrubs a stream (5.3 point 3): Write keeps back at most the current line (or the window
// of a long line) so a needle or token split across writes is still found, and the line a block
// in discard mode starts on until the block ends (the text after its END line joins that line;
// never more than one segment: a longer line ends in the block's marker); EndRecord ends a
// record (a block without END cannot swallow the next one); Close flushes. MAC numbers are per
// Writer (one bundle). A Writer is used by one goroutine.
//
// Rule for a caller that writes records (a log path): after every record call EndRecord AND
// write a line feed, as part of the record or right after EndRecord. EndRecord alone ends the
// block and the held line, but two records without a line feed between them stand on one output
// line, and each is a fixed point only for itself: a later pass reads the joined line and can
// mask more. A line feed alone does not end a block, so a BEGIN line without its END line
// would withhold the records after it.
type Writer struct {
	dst  io.Writer
	e    stream
	held []byte // an incomplete UTF-8 sequence at the end of the last write
	in   []byte // sanitized input; in[:pos] is written context
	pos  int
	out  []byte
	macs macTable
	err  error
}

// NewWriter returns a Writer that writes the scrubbed text to dst.
func NewWriter(dst io.Writer, s *Scrubber) *Writer {
	w := &Writer{dst: dst}
	w.e = stream{s: s, profile: s.profile, macs: &w.macs}
	return w
}

// Write scrubs p; the returned count is len(p) unless writing to dst failed.
func (w *Writer) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	src := p
	if len(w.held) > 0 {
		w.held = append(w.held, p...)
		src = w.held
	}
	var n int
	w.in, n = sanitize(w.in, src, false)
	w.held = append(w.held[:0], src[n:]...)
	if err := w.flush(false); err != nil {
		return 0, err
	}
	return len(p), nil
}

// EndRecord ends a record: the pending text is written and a block in discard mode ends.
func (w *Writer) EndRecord() error {
	if w.err != nil {
		return w.err
	}
	w.in, _ = sanitize(w.in, w.held, true)
	w.held = w.held[:0]
	err := w.flush(true)
	w.e.discard, w.e.tail, w.e.dropLine, w.e.dropped, w.e.mute = nil, false, false, false, untilToken
	return err
}

// Close flushes the rest; later writes fail with code closed.
func (w *Writer) Close() error {
	err := w.EndRecord()
	if w.err == nil {
		w.err = newError(CodeClosed, "")
	}
	return err
}

func (w *Writer) flush(final bool) error {
	w.out, w.pos = w.e.process(w.out[:0], w.in, w.pos, final)
	if len(w.out) > 0 {
		if _, err := w.dst.Write(w.out); err != nil {
			w.err = err
			return err
		}
	}
	w.compact()
	return nil
}

// compact drops written input that is no longer needed as context.
func (w *Writer) compact() {
	keep := w.e.window()
	if w.pos <= 2*keep {
		return
	}
	drop := w.pos - keep
	w.e.midLine = w.in[drop-1] != '\n'
	n := copy(w.in, w.in[drop:])
	w.in = w.in[:n]
	w.pos -= drop
}
