package log

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"nmb/internal/clock"
)

// EventSink is C-07's event store as the log writes into it (brief section 4: an injected sink,
// no import cycle): the kinds log_level_changed and log_level_restored with typed parameters.
// P-10 wires it to AddEvent in the store's process and to the event.add verb elsewhere.
type EventSink interface {
	AddEvent(kind string, params ...Field)
}

// RemoteLine is one line handed to the process's remote sink (brief 3.5.5): the line as written
// and what the RFC 5424 header needs.
type RemoteLine struct {
	Line  []byte // the JSON line, "\n" included
	Level Level
	Comp  string
	Event string
	Time  []byte // the line's time text (RFC 3339 UTC, ms, Z)
	PID   int
}

// RemoteSink is the remote sink of internal/obs/remote: Offer never blocks; Details are the
// members of details.remote.
type RemoteSink interface {
	Offer(l RemoteLine)
	MinLevel() Level
	Details() any
}

// Options is what P-10's wiring gives the Core of one process.
type Options struct {
	Clock clock.Clock
	PID   int
	// Scrubber is C-04's redact.Live; nil: every free-text field is withheld (fail closed).
	Scrubber Scrubber
	// Synced is the platform's ClockSync().Synced; nil counts as not synchronised.
	Synced func() bool
	Events EventSink
	// Stdout is the supervisor stream (the service's standard output); nil: no stream.
	Stdout io.Writer
	// Journal says that Stdout is the journal (JournalMatches): lines get the priority prefix.
	Journal bool
	// Remote is the process's one remote sink; nil: none.
	Remote RemoteSink
	// Settings are the [logging] keys at start.
	Settings Settings
}

// Core is the log of one process: the seq counter, the ring, the process sinks (stream, remote),
// the repeat table and the components it hosts. Its lock guards the seq, the ring and the order
// in which lines are handed to the sinks, which is therefore the seq order in every sink.
type Core struct {
	clk    clock.Clock
	pid    int
	synced func() bool
	events EventSink
	scrub  scrubSlot

	mu     sync.Mutex
	seq    int64
	ring   ring
	stream *streamSink
	remote atomic.Pointer[remoteBox]
	comps  map[Component]*compState
	order  []*compState

	repeat    *repeats
	failures  *failures
	settings  atomic.Pointer[Settings]
	count     counters
	logState  *compState // the component log: sink_failed and the core's own lines
	closeOnce sync.Once
}

type remoteBox struct{ r RemoteSink }

// ErrClosed is the answer for a component registered twice or after Close.
var ErrClosed = errors.New("log: component already registered or core closed")

// NewCore builds the log of one process.
func NewCore(o Options) (*Core, error) {
	if o.Clock == nil {
		return nil, errors.New("log: a Core needs a Clock")
	}
	c := &Core{clk: o.Clock, pid: o.PID, synced: o.Synced, events: o.Events,
		comps: make(map[Component]*compState)}
	c.scrub.set(o.Scrubber)
	c.repeat = newRepeats(c.clk, c.flushRepeat)
	c.failures = newFailures(c.clk)
	s := o.Settings.normalised()
	c.settings.Store(&s)
	if o.Stdout != nil {
		c.stream = newStreamSink(o.Stdout, o.Journal, c)
	}
	c.SetRemote(o.Remote)
	c.logState = c.newState(CompLog(), ComponentOptions{})
	lvl, note := ParseConfigLevel(s.Level)
	c.noteLevel(s.Level, lvl, note)
	return c, nil
}

// SetScrubber replaces the scrubber (C-04 rebuilds redact.Live after a configuration change);
// nil withholds every free-text field from then on.
func (c *Core) SetScrubber(s Scrubber) { c.scrub.set(s) }

// SetRemote replaces the process's remote sink (live apply of remote_target); nil: none.
func (c *Core) SetRemote(r RemoteSink) {
	if r == nil {
		c.remote.Store(nil)
		return
	}
	c.remote.Store(&remoteBox{r: r})
}

func (c *Core) remoteSink() RemoteSink {
	if b := c.remote.Load(); b != nil {
		return b.r
	}
	return nil
}

// dispatch puts one prepared line into the ring and hands it to the sinks, under the lock, so
// every sink sees the lines in seq order. It returns the seq.
func (c *Core) dispatch(st *compState, p *parts, e encoded, toSinks bool, skip sinkSet) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	line := e.withSeq(c.seq)
	c.ring.add(ringEntry{seq: c.seq, level: p.level, comp: p.comp, sub: p.sub, line: line,
		spans: e.spans, written: toSinks})
	c.count.lines.Add(1)
	if st.tail != nil && !skip.has(sinkTail) && (p.level >= st.persistLevel || p.event == eventComponentStart) {
		st.tail.add(line)
	}
	if !toSinks {
		return c.seq
	}
	if c.stream != nil && !skip.has(sinkStream) && c.settings.Load().ConsoleEnabled {
		c.stream.offer(line, p.level, p.internal)
	}
	if st.file != nil && !skip.has(sinkFile) {
		st.file.offer(line, p.internal)
	}
	if r := c.remoteSink(); r != nil && !skip.has(sinkRemote) && p.level >= r.MinLevel() {
		r.Offer(RemoteLine{Line: line, Level: p.level, Comp: p.comp, Event: p.event,
			Time: line[len(`{"time":"`) : len(`{"time":"`)+len(timeLayout)], PID: c.pid})
	}
	return c.seq
}

// marshalCompact encodes a small state file (no HTML escaping is needed: codes and numbers only).
func marshalCompact(v any) ([]byte, error) { return json.Marshal(v) }
