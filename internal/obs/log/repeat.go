package log

import (
	"container/list"
	"crypto/sha256"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Repeat suppression (F-04c 3.6.1; brief 3.1.5, O-F04-321): the same comp, event and values
// (compared as encoded bytes, values.repeated excluded) within a fixed window of 60 s from the
// written line are counted, not written. When the window ends with a count, one line of that key
// with values.repeated = the count is written; at a clean stop and in the crash path the pending
// counts are written the same way. A suppressed line enters no sink.
const (
	RepeatWindow   = 60 * time.Second
	repeatKeys     = 512     // open windows, the oldest flushed first
	repeatKeptMax  = 1 << 20 // bytes of the lines kept for the flush lines
	repeatKeyBytes = sha256.Size
)

type repeatKey [repeatKeyBytes]byte

// window is one open repeat window.
type window struct {
	key   repeatKey
	start clock.Mono
	count int64
	last  *parts // the newest suppressed line: the flush line repeats it with the count
	stop  func() bool
	elem  *list.Element
}

// repeats is the table of open windows of one Core.
type repeats struct {
	mu    sync.Mutex
	clk   clock.Clock
	table map[repeatKey]*window
	order *list.List // oldest window first
	kept  int        // bytes of the kept lines
	flush func(p *parts, count int64)
}

func newRepeats(clk clock.Clock, flush func(*parts, int64)) *repeats {
	return &repeats{clk: clk, table: make(map[repeatKey]*window), order: list.New(), flush: flush}
}

// keyOf hashes comp, event and the caller's values.
func keyOf(p *parts) repeatKey {
	h := sha256.New()
	h.Write([]byte(p.comp))
	h.Write([]byte{0})
	h.Write([]byte(p.event))
	h.Write([]byte{0})
	for _, m := range p.members {
		h.Write(m.enc)
		h.Write([]byte{','})
	}
	var k repeatKey
	copy(k[:], h.Sum(nil))
	return k
}

// suppress reports whether the line is a repeat inside an open window. A line that is not
// opens the key's window. Windows pushed out of the table with a count are flushed here, outside
// the table's lock.
func (r *repeats) suppress(p *parts) bool {
	k := keyOf(p)
	var out []*window
	r.mu.Lock()
	now := r.clk.Mono()
	w := r.table[k]
	if w != nil && now.Sub(w.start) < RepeatWindow {
		r.count(w, p)
		r.mu.Unlock()
		return true
	}
	if w != nil {
		out = append(out, r.removeLocked(w))
	}
	r.openLocked(k, now)
	out = append(out, r.evictLocked()...)
	r.mu.Unlock()
	r.flushAll(out)
	return false
}

func (r *repeats) count(w *window, p *parts) {
	w.count++
	r.keep(w, p)
	if w.count == 1 {
		rest := RepeatWindow - r.clk.Mono().Sub(w.start)
		k := w.key
		w.stop = r.clk.AfterFunc(rest, func() { r.expire(k, w) })
	}
}

// keep stores the newest suppressed line for the flush line, without its stack.
func (r *repeats) keep(w *window, p *parts) {
	q := *p
	q.stack = textField{}
	if w.last != nil {
		r.kept -= partsBytes(w.last)
	}
	w.last = &q
	r.kept += partsBytes(&q)
}

func partsBytes(p *parts) int {
	n := len(p.msg.orig) + len(p.err.orig)
	for _, m := range p.members {
		n += len(m.enc)
	}
	return n
}

func (r *repeats) openLocked(k repeatKey, now clock.Mono) {
	w := &window{key: k, start: now}
	w.elem = r.order.PushBack(w)
	r.table[k] = w
}

// evictLocked pushes the oldest windows out while the table or the kept lines are over their
// bounds.
func (r *repeats) evictLocked() []*window {
	var out []*window
	for r.order.Len() > repeatKeys || r.kept > repeatKeptMax {
		front := r.order.Front()
		if front == nil {
			break
		}
		out = append(out, r.removeLocked(front.Value.(*window)))
	}
	return out
}

func (r *repeats) removeLocked(w *window) *window {
	if w.stop != nil {
		w.stop()
	}
	r.order.Remove(w.elem)
	delete(r.table, w.key)
	if w.last != nil {
		r.kept -= partsBytes(w.last)
	}
	return w
}

// expire ends a window at its end: the flush line when it counted repeats. The next line of the
// key opens a new window.
func (r *repeats) expire(k repeatKey, w *window) {
	r.mu.Lock()
	if r.table[k] != w {
		r.mu.Unlock()
		return
	}
	r.removeLocked(w)
	r.mu.Unlock()
	r.flushAll([]*window{w})
}

func (r *repeats) flushAll(ws []*window) {
	for _, w := range ws {
		if w.count > 0 && w.last != nil {
			r.flush(w.last, w.count)
		}
	}
}

// flushPending writes every pending count (clean stop, crash path).
func (r *repeats) flushPending() {
	r.mu.Lock()
	var out []*window
	for r.order.Len() > 0 {
		out = append(out, r.removeLocked(r.order.Front().Value.(*window)))
	}
	r.mu.Unlock()
	r.flushAll(out)
}
