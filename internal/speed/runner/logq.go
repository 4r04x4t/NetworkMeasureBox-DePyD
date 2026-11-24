package runner

import "sync"

// The runner's log lines (brief M-04a D17): the daemon's logger belongs to its loop, so the runner
// queues its lines, codes and numbers only, and the loop writes them (TakeLog).

// maxQueued bounds the queue; lines past it are counted, not kept.
const maxQueued = 32

// Levels of a line.
const (
	levelInfo = "info"
	levelWarn = "warn"
)

// kv is one value of a line.
type kv = KV

// logLine is one queued line.
type logLine struct {
	level, event string
	values       []kv
}

// LogLine is a line as the daemon takes it.
type LogLine struct {
	Level, Event string
	Values       []KV
}

// KV is one value of a LogLine: a code, a whole number or a truth value.
type KV struct {
	Key   string
	Value any
}

type logQueue struct {
	mu      sync.Mutex
	lines   []logLine
	dropped int64
}

func (q *logQueue) add(l logLine) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.lines) >= maxQueued {
		q.dropped++
		return
	}
	q.lines = append(q.lines, l)
}

// TakeLog gives the queued lines and how many were dropped since the last call, and empties the
// queue.
func (r *Runner) TakeLog() ([]LogLine, int64) {
	q := &r.logq
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]LogLine, 0, len(q.lines))
	for _, l := range q.lines {
		out = append(out, LogLine{Level: l.level, Event: l.event, Values: l.values})
	}
	dropped := q.dropped
	q.lines, q.dropped = nil, 0
	return out, dropped
}
