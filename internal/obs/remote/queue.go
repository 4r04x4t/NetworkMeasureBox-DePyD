package remote

import (
	"nmb/internal/clock"
	obslog "nmb/internal/obs/log"
)

// Queue bounds (brief 3.5.5, 3.5.7; spec/log/limits.json).
const (
	LogQueueLines   = 1024
	LogQueueBytes   = 1 << 20
	AuditQueueLines = 1000
	AuditQueueBytes = 1 << 20
	AuditLineMax    = 16 << 10
)

// logItem is one queued log line, already framed for the transport.
type logItem struct {
	frame []byte
	level obslog.Level
}

// logQueue is the log path's bounded queue: when full, debug and info lines go first (the oldest
// of them), then the new line if it is debug or info, else the oldest line; each drop is counted.
// Best effort: a line lost in a broken connection is not resent.
type logQueue struct {
	items   []logItem
	bytes   int
	dropped int64
}

func (q *logQueue) push(it logItem) {
	for len(q.items) >= LogQueueLines || q.bytes+len(it.frame) > LogQueueBytes {
		if !q.dropOne(it) {
			q.dropped++
			return
		}
	}
	q.items = append(q.items, it)
	q.bytes += len(it.frame)
}

// dropOne makes room: the oldest debug or info line, else (the new line is warn or above) the
// oldest line. It reports false when the new line itself is dropped.
func (q *logQueue) dropOne(it logItem) bool {
	for i, x := range q.items {
		if x.level <= obslog.LevelInfo {
			q.remove(i)
			return true
		}
	}
	if it.level <= obslog.LevelInfo || len(q.items) == 0 {
		return false
	}
	q.remove(0)
	return true
}

func (q *logQueue) remove(i int) {
	q.bytes -= len(q.items[i].frame)
	q.items = append(q.items[:i], q.items[i+1:]...)
	q.dropped++
}

func (q *logQueue) pop() (logItem, bool) {
	if len(q.items) == 0 {
		return logItem{}, false
	}
	it := q.items[0]
	q.items[0] = logItem{}
	q.items = q.items[1:]
	q.bytes -= len(it.frame)
	return it, true
}

// auditItem is one audit record waiting for its confirmation.
type auditItem struct {
	seq     int64
	chain   string          // the collector target: the record's audit chain id
	frame   []byte          // the octet-counted RFC 5424 message; the record itself for the collector
	queued  clock.BootStamp // when it was handed over: undelivered_since
	written bool            // written on the current connection
	end     int64           // wire bytes of the connection at the end of its frame
}

// auditQueue keeps every record until it is confirmed; nothing is ever dropped (brief 3.5.7).
type auditQueue struct {
	items     []auditItem
	bytes     int
	lastTaken int64
	hasTaken  bool
	final     bool // the closing record of this mode was taken: refuse until the queue is empty
}
