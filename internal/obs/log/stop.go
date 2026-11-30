package log

// Close is the clean stop of the process's log (brief 3.1.5 point 2, 3.5.4 (b)): the pending
// repeat counts are written, each component's tail is flushed under its bound (else kept in
// RUN/<comp>/tail.pending), the file sinks and the stream write what they hold and stop, and the
// level timers stop (a raised level stays in level.json for the next start in this boot). A
// second Close does nothing.
func (c *Core) Close() { c.closeOnce.Do(c.close) }

func (c *Core) close() {
	c.repeat.flushPending()
	c.mu.Lock()
	states := append([]*compState(nil), c.order...)
	c.mu.Unlock()
	for _, st := range states {
		st.stop(stopClean)
	}
	if c.stream != nil {
		c.stream.close()
	}
}

// CrashFlush is the log's part of the crash path (C-03c calls it): the pending repeat counts are
// written and each tail is flushed at most once per component per 10 minutes, else kept in
// RUN/<comp>/tail.pending for the next start (F-04c 3.6.5, review round 2 finding 2).
func (c *Core) CrashFlush() {
	c.repeat.flushPending()
	c.mu.Lock()
	states := append([]*compState(nil), c.order...)
	c.mu.Unlock()
	for _, st := range states {
		if st.tail != nil {
			st.tail.flushAtStop(stopCrash)
		}
	}
}

func (st *compState) stop(kind int) {
	st.level.close()
	if st.tail != nil {
		st.tail.flushAtStop(kind)
	}
	if st.file != nil {
		st.file.close()
	}
}
