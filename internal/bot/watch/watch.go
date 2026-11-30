package watch

import (
	"slices"
	"strconv"
	"time"

	"nmb/internal/bot/secret"
)

// Kind is the kind of an event.
type Kind int

// The kinds. OutageMany is made by the queue from several ends (brief 5.5), never by Observe.
const (
	OutageStart Kind = iota + 1
	OutageEnd
	Speed
	OutageMany
)

// Event is one thing to tell the owner. Every text in it is a code or was parsed as a time or
// a number; a value that was not measured is absent (nil, zero with its flag false), never 0.
type Event struct {
	Kind Kind
	// Key names the event: an outage's start text, or the speed result's sequence or tuple.
	Key string
	// Start is the outage's start. TimesKnown is false when the clock was not synchronised
	// when it was taken, or when the bot cannot know that it was: the times are then left out
	// of the message and the duration stays (it is monotonic).
	Start      time.Time
	TimesKnown bool
	// Duration is the length of an ended outage (the sum, for OutageMany).
	Duration time.Duration
	// Cause is the outage's cause code; "" when nmbd gave none of a code's form.
	Cause string
	// The speed result: its status code, its reason code, and the rates in bit/s.
	Status string
	Reason string
	Down   *int64
	Up     *int64
	// Count and Last are of OutageMany: how many outages, and the start of the last one.
	Count int
	Last  time.Time
}

// End is the end of an ended outage: its start plus its length.
func (e Event) End() time.Time { return e.Start.Add(e.Duration) }

// keysKept is how many announced keys of each kind are remembered, so that an event is told
// once also when nmbd restarts and shows a member again.
const keysKept = 32

// Watcher holds what was seen so far.
type Watcher struct {
	notify string // secret.NotifyAll, NotifyFailed or NotifyNone
	based  bool   // a first record was seen
	pid    int64
	starts int64
	// synced: the record before this one called the clock synchronised.
	synced bool
	// startKnown is the key of the open outage whose start the bot saw with a set clock.
	startKnown string
	started    []string // keys of outage starts seen
	ended      []string // keys of outage ends seen
	speedKey   string
}

// New makes a watcher; notifySpeed is the secret file's notify_speed.
func New(notifySpeed string) *Watcher { return &Watcher{notify: notifySpeed} }

// Observe compares s with what was seen and returns the events, at most one of each kind.
// The first record is the baseline: nothing in it is told, except an outage that is open.
// After a restart of nmbd the speed members are a baseline again; outages are told by their
// key, once, whatever nmbd's instance.
func (w *Watcher) Observe(s Snapshot) []Event {
	first := !w.based
	restart := w.based && (s.Pid != w.pid || s.Starts != w.starts)
	// a time is known only when this record and the one before it had a set clock: the start
	// of an outage already open in the first record may have been taken before the clock was
	// set, and the record does not say
	known := s.ClockSynced && w.synced && !first
	var out []Event
	if ev, ok := w.start(s.Current, known); ok {
		out = append(out, ev)
	}
	if ev, ok := w.end(s.Last, known, first); ok {
		out = append(out, ev)
	}
	if ev, ok := w.speed(s.Speed, first || restart); ok {
		out = append(out, ev)
	}
	w.based, w.pid, w.starts, w.synced = true, s.Pid, s.Starts, s.ClockSynced
	return out
}

// start: outage_current is present with a start text not seen before.
func (w *Watcher) start(o *Outage, known bool) (Event, bool) {
	if o == nil || slices.Contains(w.started, o.Key) {
		return Event{}, false
	}
	w.started = remember(w.started, o.Key)
	if slices.Contains(w.ended, o.Key) {
		return Event{}, false // its end was told already
	}
	if known {
		w.startKnown = o.Key
	}
	return Event{Kind: OutageStart, Key: o.Key, Start: o.Start, TimesKnown: known, Cause: o.Cause}, true
}

// end: outage_last is present with a start text whose end was not seen before. In the first
// record it is history and is only noted.
func (w *Watcher) end(o *Outage, known, first bool) (Event, bool) {
	if o == nil || slices.Contains(w.ended, o.Key) {
		return Event{}, false
	}
	w.ended = remember(w.ended, o.Key)
	if first {
		return Event{}, false
	}
	if slices.Contains(w.started, o.Key) {
		// the bot saw this outage open: its start time is known only if it was then
		known = w.startKnown == o.Key
	}
	return Event{Kind: OutageEnd, Key: o.Key, Start: o.Start, TimesKnown: known, Duration: o.Duration, Cause: o.Cause}, true
}

// speed: the last result's key changed. baseline: only note the key (the first record, and
// the first after a restart of nmbd, whose speed members start anew).
func (w *Watcher) speed(r *SpeedResult, baseline bool) (Event, bool) {
	key := speedKey(r)
	changed := key != w.speedKey
	w.speedKey = key
	if r == nil || !changed || baseline || !w.wanted(r.Status) {
		return Event{}, false
	}
	return Event{Kind: Speed, Key: key, Status: r.Status, Reason: r.Reason, Down: r.Down, Up: r.Up}, true
}

// wanted: only a finished test is an event (ok or error; not_run and the skips never are),
// and notify_speed chooses among those.
func (w *Watcher) wanted(status string) bool {
	switch w.notify {
	case secret.NotifyAll:
		return status == StatusOK || status == StatusError
	case secret.NotifyFailed:
		return status == StatusError
	}
	return false
}

// speedKey names a result: the sequence number when nmbd has one, else the tuple of the
// result's members (two equal results in a row cannot be told apart then; brief section 9).
func speedKey(r *SpeedResult) string {
	if r == nil {
		return ""
	}
	if r.Seq != nil {
		return "seq " + strconv.FormatInt(*r.Seq, 10)
	}
	num := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return strconv.FormatInt(*p, 10)
	}
	return "tuple " + num(r.TS) + " " + r.Status + " " + r.Reason + " " + num(r.Down) + " " + num(r.Up)
}

// remember appends key and drops the oldest beyond keysKept.
func remember(keys []string, key string) []string {
	keys = append(keys, key)
	if len(keys) > keysKept {
		keys = keys[len(keys)-keysKept:]
	}
	return keys
}
