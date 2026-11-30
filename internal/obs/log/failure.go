package log

import (
	"errors"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/statefile"
)

// The sinks (F-04c 3.6.5) as status and sink_failed name them.
type sinkID uint8

const (
	sinkStream sinkID = iota
	sinkFile
	sinkTail
	sinkRemote
	sinkCount
)

func (s sinkID) String() string {
	return [...]string{"stream", "file", "tail", "remote"}[s]
}

// sinkSet is a set of sinks a line skips (a sink_failed line skips the sink that failed).
type sinkSet uint8

func (s sinkSet) has(id sinkID) bool { return s&(1<<id) != 0 }

func skipOf(id sinkID) sinkSet { return 1 << id }

// failureEvery is the rate of sink_failed lines per sink and component (F-04c 3.1 point 8).
const failureEvery = time.Minute

const eventSinkFailed = "sink_failed"

// sinkStats is one sink's failure record for the status (brief 3.5.6:
// details.sinks.<sink>.{failed, last_code, since_ts}).
type sinkStats struct {
	Failed   int64
	LastCode string
	SinceTS  int64
}

// failures rate-limits the sink_failed lines and keeps the per-sink record.
type failures struct {
	clk   clock.Clock
	mu    sync.Mutex
	last  map[failKey]clock.Mono
	stats [sinkCount]sinkStats
}

type failKey struct {
	sink sinkID
	comp *compState
}

func newFailures(clk clock.Clock) *failures {
	return &failures{clk: clk, last: make(map[failKey]clock.Mono)}
}

// record counts a failure and reports whether a sink_failed line is due for it. The failure of a
// sink_failed line itself (internal) is counted but never takes the minute's slot: it would hide
// the sink's next regular failure for a minute.
func (f *failures) record(sink sinkID, st *compState, code string, internal bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &f.stats[sink]
	if s.Failed == 0 || s.LastCode != code {
		s.SinceTS = f.clk.Wall().UnixMilli()
	}
	s.Failed++
	s.LastCode = code
	if internal {
		return false
	}
	k := failKey{sink: sink, comp: st}
	now := f.clk.Mono()
	if last, ok := f.last[k]; ok && now.Sub(last) < failureEvery {
		return false
	}
	f.last[k] = now
	return true
}

func (f *failures) snapshot() [sinkCount]sinkStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

// codeError is a failure that arrives as a code (the remote sink's hook).
type codeError string

func (e codeError) Error() string { return string(e) }

// RemoteFailed is the remote sink's failure hook (remote.Options.Failed): one sink_failed a
// minute goes to the other sinks.
func (c *Core) RemoteFailed(code string) { c.sinkFailed(sinkRemote, nil, codeError(code), false) }

// errCode is the code of a sink error: never its text.
func errCode(err error) string {
	var ce codeError
	if errors.As(err, &ce) && codeOK(string(ce)) {
		return string(ce)
	}
	switch {
	case errors.Is(err, syscall.EAGAIN):
		return "queue_full"
	case errors.Is(err, syscall.ENOSPC):
		return "no_space"
	case errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.EBADF):
		return "closed"
	case errors.Is(err, syscall.EIO):
		return "io"
	}
	if r := statefile.ReasonOf(err); r != "" {
		return string(r)
	}
	return "io"
}

// sinkFailed reports a failed write of a sink. The line, at most one per minute per sink and
// component, goes to the other sinks and always to the ring; a failure while writing such a line
// is counted but never reported again (internal: no loop).
func (c *Core) sinkFailed(sink sinkID, st *compState, err error, internal bool) {
	code := errCode(err)
	due := c.failures.record(sink, st, code, internal)
	c.count.failed[sink].Add(1)
	if !due {
		return
	}
	// The caller may hold the Core's lock (a full queue is found while a line is dispatched), so
	// the line is written by its own goroutine; at most one a minute per sink and component.
	go c.emitFailure(sink, st, code)
}

func (c *Core) emitFailure(sink sinkID, st *compState, code string) {
	comp := ""
	if st == nil {
		st = c.logState
	} else {
		comp = st.comp.code
	}
	fs := []Field{Code("sink", sink.String()), Code("code", code), Maybe(Code("comp", comp), comp != "")}
	p := st.prepare(LevelWarn, "", eventSinkFailed, "a log sink failed to write", nil, false, fs, 2)
	p.comp = CompLog().code
	p.internal = true
	c.emit(p, true, skipOf(sink))
}

// counters are the figures of the log status details (T-C03-42, REQ-TS-0276).
type counters struct {
	lines     atomic.Int64
	badEvents atomic.Int64
	dropped   [sinkCount]atomic.Int64
	failed    [sinkCount]atomic.Int64
	rotations atomic.Int64
}
