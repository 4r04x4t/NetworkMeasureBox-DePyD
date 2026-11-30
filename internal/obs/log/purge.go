package log

import "errors"

// Purge scopes of log.purge (F-04c 3.6.9, 3.10.2; brief 3.7).
const (
	ScopeAll       = "all"       // the ring, the file, its copies, the tail and tail.pending
	ScopeRotated   = "rotated"   // the rotated copies, oldest first (the storage guard)
	ScopeOversized = "oversized" // the active file when it is over 1 MiB (the storage guard)
)

// Items of the code list log_item (F-04c 3.10.2).
const (
	ItemRing    = "ring"
	ItemFile    = "file"
	ItemRotated = "rotated"
	ItemTail    = "tail"
)

// Cleared is one item a purge cleared (KF-0143: item by item).
type Cleared struct {
	Item  string `json:"item"`
	Bytes int64  `json:"bytes"`
	Count int    `json:"count"`
}

// ErrScope is the answer to an unknown scope.
var ErrScope = errors.New("log: unknown purge scope")

// Purge clears this component's own items only (brief 3.7): never a file the library did not
// register, never another component's files, events, own-action windows, crash records, the audit
// log, the journal or the kernel buffer. The ring is the process's: scope all clears the lines
// of every component of the process, because the ring is one structure; C-08 asks each component
// anyway.
func (l *Logger) Purge(scope string) ([]Cleared, error) {
	st := l.st
	switch scope {
	case ScopeAll, ScopeRotated, ScopeOversized:
	default:
		return nil, ErrScope
	}
	var out []Cleared
	if scope == ScopeAll {
		st.core.mu.Lock()
		lines, bytes := st.core.ring.clear()
		st.core.mu.Unlock()
		out = append(out, Cleared{Item: ItemRing, Bytes: int64(bytes), Count: lines})
	}
	if st.file != nil {
		out = append(out, st.file.ask(fileCmd{purge: scope})...)
	}
	if scope == ScopeAll && st.tail != nil {
		out = append(out, st.tail.purge())
	}
	return out, nil
}

// purge runs on the file sink's goroutine.
func (f *fileSink) purge(scope string) []Cleared {
	var out []Cleared
	if scope == ScopeAll || scope == ScopeRotated {
		c := Cleared{Item: ItemRotated}
		for i := maxBackupName; i >= 1; i-- { // the oldest copy first
			if n, ok := f.purgeCopy(i); ok {
				c.Bytes += n
				c.Count++
			}
		}
		out = append(out, c)
	}
	if scope == ScopeAll || scope == ScopeOversized && f.sizes[0] > OversizedBytes {
		c := Cleared{Item: ItemFile}
		if f.sizes[0] > 0 || f.cur != nil {
			c.Bytes, c.Count = f.removeActive(), 1
		}
		out = append(out, c)
	}
	return out
}

func (f *fileSink) purgeCopy(i int) (int64, bool) {
	if _, err := f.dir.Lstat(f.copyName(i)); err != nil {
		return 0, false
	}
	n := f.sizes[i]
	if err := f.dir.Remove(f.copyName(i)); err != nil {
		return 0, false
	}
	f.sizes[i] = 0
	return n, true
}

// purge clears the tail: the buffer, both generations and RUN/<comp>/tail.pending.
func (t *tailSink) purge() Cleared {
	t.ioMu.Lock()
	defer t.ioMu.Unlock()
	t.mu.Lock()
	c := Cleared{Item: ItemTail, Bytes: int64(len(t.buf))}
	t.buf, t.dropped = nil, 0
	t.mu.Unlock()
	if t.cur != nil {
		_ = t.cur.Close()
		t.cur = nil
	}
	for _, name := range []string{t.name, t.name + ".1"} {
		n := fileSize(t.dir, name, t.rule)
		if _, err := t.dir.Lstat(name); err == nil && t.dir.Remove(name) == nil {
			c.Bytes += n
			c.Count++
		}
	}
	if t.run != nil && t.run.Remove(pendingFile) == nil {
		c.Count++
	}
	return c
}
