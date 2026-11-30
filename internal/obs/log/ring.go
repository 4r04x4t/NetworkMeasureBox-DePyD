package log

import "sort"

// Ring limits (F-04c 3.6.4, 3.12): the newest lines of the process, at most 5,000 lines or 2 MiB,
// with a reserved share of 1,000 lines and a quarter of the bytes for info and above.
const (
	RingLines     = 5000
	RingBytes     = 2 << 20
	ringHighLines = 1000
	ringHighBytes = RingBytes / 4
)

// span is a value's place inside a line (start, end), for the q filter.
type span [2]int32

// The spans a line records: the event, msg, values and err values (F-04c 3.6.4: q searches
// these, never the key names or the stamp).
const (
	spanEvent = iota
	spanMsg
	spanValues
	spanErr
	spanCount
)

// ringEntry is one line of the ring.
type ringEntry struct {
	seq     int64
	level   Level
	comp    string
	sub     string
	line    []byte
	spans   [spanCount]span
	written bool // the line reached the sinks at the component's level in force (B21 (d) copy bit)
}

// queue is a bounded first-in first-out list of entries in seq order (a growing circular
// buffer).
type queue struct {
	buf   []ringEntry
	head  int
	n     int
	bytes int
}

func (q *queue) at(i int) *ringEntry { return &q.buf[(q.head+i)%len(q.buf)] }

func (q *queue) push(e ringEntry) {
	if q.n == len(q.buf) {
		q.grow()
	}
	q.buf[(q.head+q.n)%len(q.buf)] = e
	q.n++
	q.bytes += len(e.line)
}

func (q *queue) grow() {
	size := max(2*len(q.buf), 64)
	nb := make([]ringEntry, size)
	for i := range q.n {
		nb[i] = *q.at(i)
	}
	q.buf, q.head = nb, 0
}

// pop drops the oldest entry and returns its seq.
func (q *queue) pop() int64 {
	e := q.at(0)
	seq := e.seq
	q.bytes -= len(e.line)
	*e = ringEntry{}
	q.head = (q.head + 1) % len(q.buf)
	q.n--
	return seq
}

// firstAfter is the index of the first entry with seq > s.
func (q *queue) firstAfter(s int64) int {
	return sort.Search(q.n, func(i int) bool { return q.at(i).seq > s })
}

func (q *queue) clear() { *q = queue{} }

// ring is the RAM ring of one process: two queues in one structure, low (debug and trace) and
// high (info and above). It is guarded by the Core's lock.
type ring struct {
	low, high queue
	newest    int64 // the newest seq that entered the ring
	wake      chan struct{}
}

// add appends a line and drops the oldest lines while the ring is over its limits: the oldest of
// low first; a line of high only when high itself is over its share, or low is empty.
func (r *ring) add(e ringEntry) {
	r.newest = e.seq
	if e.level >= LevelInfo {
		r.high.push(e)
	} else {
		r.low.push(e)
	}
	for r.low.n+r.high.n > RingLines || r.low.bytes+r.high.bytes > RingBytes {
		if r.high.n > ringHighLines || r.high.bytes > ringHighBytes || r.low.n == 0 {
			r.high.pop()
		} else {
			r.low.pop()
		}
	}
	if r.wake != nil {
		close(r.wake)
		r.wake = nil
	}
}

// waitCh returns a channel that is closed by the next add.
func (r *ring) waitCh() <-chan struct{} {
	if r.wake == nil {
		r.wake = make(chan struct{})
	}
	return r.wake
}

// heldAfter counts the lines the ring still holds with seq > s.
func (r *ring) heldAfter(s int64) int64 {
	return int64(r.low.n - r.low.firstAfter(s) + r.high.n - r.high.firstAfter(s))
}

// lostAfter is the number of lines after seq s that fell out of the ring (O-F04-320): seq is
// contiguous over the lines that entered the ring, so every seq after s up to the newest is
// either held or lost, whichever queue it fell out of. Lines held but left out by a filter are
// not lost.
func (r *ring) lostAfter(s int64) int64 {
	if s >= r.newest {
		return 0
	}
	return r.newest - s - r.heldAfter(s)
}

// clear empties the ring (log.purge scope all); seq goes on, so a cursor reader counts the
// purged lines as lost.
func (r *ring) clear() (lines, bytes int) {
	lines, bytes = r.low.n+r.high.n, r.low.bytes+r.high.bytes
	r.low.clear()
	r.high.clear()
	return lines, bytes
}

// merged walks both queues in seq order from the first entry after seq s; fn returns false to
// stop.
func (r *ring) forward(s int64, fn func(*ringEntry) bool) {
	i, j := r.low.firstAfter(s), r.high.firstAfter(s)
	for i < r.low.n || j < r.high.n {
		var e *ringEntry
		if j >= r.high.n || i < r.low.n && r.low.at(i).seq < r.high.at(j).seq {
			e, i = r.low.at(i), i+1
		} else {
			e, j = r.high.at(j), j+1
		}
		if !fn(e) {
			return
		}
	}
}

// backward walks both queues from the newest entry down.
func (r *ring) backward(fn func(*ringEntry) bool) {
	i, j := r.low.n-1, r.high.n-1
	for i >= 0 || j >= 0 {
		var e *ringEntry
		if j < 0 || i >= 0 && r.low.at(i).seq > r.high.at(j).seq {
			e, i = r.low.at(i), i-1
		} else {
			e, j = r.high.at(j), j-1
		}
		if !fn(e) {
			return
		}
	}
}
