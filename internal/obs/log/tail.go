package log

import (
	"bytes"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/statefile"
)

// Persistent tail (F-04c 3.6.5; brief 3.5.4, O-F04-326): warn and above (info for the components
// of B7) plus component_start, buffered in RAM and written to PERSIST/log/<comp>/<comp>.jsonl in
// two generations by append, every 15 minutes when new lines are buffered, at a clean stop (at
// most 6 an hour, then RUN/<comp>/tail.pending) and at a crash (at most once per 10 minutes, then
// tail.pending), which the next start takes in.
const (
	TailBufMax    = 64 << 10
	TailEvery     = 15 * time.Minute
	CleanFlushes  = 6
	CrashEvery    = 10 * time.Minute
	flushFile     = "flush.json"
	pendingFile   = "tail.pending"
	flushFormat   = "nmb-flush/1"
	hour          = time.Hour
	eventTailDrop = "tail_dropped"
)

// flushRecord is RUN/<comp>/flush.json: the clean-stop flushes of the last hour and the last
// persistent flush, as boot stamps of one boot (last_flush_mono is this part's addition, needed to
// bound the crash flush across a crash loop; notes 4).
type flushRecord struct {
	Format         string  `json:"format"`
	Boot           string  `json:"boot"`
	CleanFlushMono []int64 `json:"clean_flush_mono"`
	LastFlushMono  *int64  `json:"last_flush_mono,omitempty"`
}

// tailSink is one component's persistent tail.
type tailSink struct {
	st       *compState
	dir      Folder // PERSIST/log/<comp>/
	run      Folder // RUN/<comp>/; nil: no counters and no pending file are kept
	rule     statefile.FileRule
	runRule  statefile.FileRule
	name     string
	half     int64 // each generation's limit: half the cap
	mu       sync.Mutex
	buf      []byte
	dropped  int64
	ioMu     sync.Mutex
	cur      AppendFile
	stop     func() bool
	closed   bool
	ops      atomic.Int64 // writes to PERSIST (appends, renames)
	written  atomic.Int64 // bytes written to PERSIST
	pendings atomic.Int64 // flushes that went to tail.pending instead
	ticks    atomic.Int64 // timer rounds done (a test's sync point)
}

func newTailSink(st *compState, dir, run Folder, rule, runRule statefile.FileRule, capBytes int64) *tailSink {
	t := &tailSink{st: st, dir: dir, run: run, rule: rule, runRule: runRule, name: st.comp.code + ".jsonl",
		half: capBytes / 2}
	t.rule.MaxBytes = t.half
	t.takePending()
	t.arm()
	return t
}

// add buffers one line; when the buffer is full the newest lines are kept.
func (t *tailSink) add(line []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, line...)
	if len(t.buf) <= TailBufMax {
		return
	}
	cut := 0
	for len(t.buf)-cut > TailBufMax {
		i := bytes.IndexByte(t.buf[cut:], '\n')
		if i < 0 {
			cut = len(t.buf)
			break
		}
		cut += i + 1
		t.dropped++
	}
	t.buf = append([]byte(nil), t.buf[cut:]...)
}

// take empties the buffer, after the tail_dropped line was added for lines dropped since the last
// take.
func (t *tailSink) take() []byte {
	t.mu.Lock()
	dropped := t.dropped
	t.dropped = 0
	t.mu.Unlock()
	if dropped > 0 {
		t.st.logger().Warn(eventTailDrop, "the persistent tail buffer was full", Int("count", dropped))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.buf
	t.buf = nil
	return b
}

// putBack returns lines a failed flush could not write (the newest kept).
func (t *tailSink) putBack(b []byte) {
	t.mu.Lock()
	rest := t.buf
	t.buf = nil
	t.mu.Unlock()
	t.add(append(b, rest...))
}

func (t *tailSink) arm() {
	t.stop = t.st.core.clk.AfterFunc(TailEvery, t.tick)
}

// tick is the 15-minute flush, on the process's own timer from its start.
func (t *tailSink) tick() {
	t.ioMu.Lock()
	if t.closed {
		t.ioMu.Unlock()
		return
	}
	t.flushLocked()
	t.arm()
	t.ioMu.Unlock()
	t.ticks.Add(1)
}

// flushLocked writes the buffered lines to PERSIST; nothing is written when nothing is buffered.
func (t *tailSink) flushLocked() bool {
	data := t.take()
	if len(data) == 0 {
		return false
	}
	kept := newestLines(data, t.half)
	if lost := bytes.Count(data, []byte{'\n'}) - bytes.Count(kept, []byte{'\n'}); lost > 0 {
		t.mu.Lock()
		t.dropped += int64(lost) // the next flush says so with its tail_dropped line
		t.mu.Unlock()
	}
	data = kept
	if err := t.appendLocked(data); err != nil {
		t.putBack(data)
		t.st.core.sinkFailed(sinkTail, t.st, err, false)
		return false
	}
	t.noteFlush(false)
	return true
}

// newestLines keeps the newest whole lines that fit limit bytes.
func newestLines(b []byte, limit int64) []byte {
	for int64(len(b)) > limit {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return nil
		}
		b = b[i+1:]
	}
	return b
}

// appendLocked appends to the active generation; when the append would take it over half the
// cap, the active file replaces .1 and a new one is started (O-F04-326 point 2).
func (t *tailSink) appendLocked(data []byte) error {
	if t.cur == nil {
		a, err := t.dir.OpenAppend(t.name, t.rule)
		if err != nil {
			return err
		}
		t.cur = a
	}
	if t.cur.Size()+int64(len(data)) > t.half && t.cur.Size() > 0 {
		_ = t.cur.Close()
		t.cur = nil
		if err := t.dir.Rename(t.name, t.name+".1", t.rule); err != nil {
			return err
		}
		t.ops.Add(1)
		return t.appendLocked(data)
	}
	if err := t.cur.WriteLines(data); err != nil {
		_ = t.cur.Close()
		t.cur = nil
		return err
	}
	if err := t.cur.Sync(); err != nil {
		return err
	}
	t.ops.Add(1)
	t.written.Add(int64(len(data)))
	return nil
}

// Stop kinds of the bounded flushes.
const (
	stopClean = iota
	stopCrash
)

// flushAtStop is the flush of a clean stop or of the crash path, bounded per hour (clean, 6) or
// per 10 minutes (crash); beyond the bound the lines go to RUN/<comp>/tail.pending.
func (t *tailSink) flushAtStop(kind int) {
	t.ioMu.Lock()
	defer t.ioMu.Unlock()
	t.closed = true
	if t.stop != nil {
		t.stop()
	}
	rec, ok := t.readFlush()
	if !t.allowed(kind, rec, ok) {
		if data := t.take(); len(data) > 0 {
			t.toPending(data)
		}
	} else if t.flushLocked() && kind == stopClean {
		t.noteFlush(true)
	}
	if t.cur != nil {
		_ = t.cur.Close()
		t.cur = nil
	}
}
