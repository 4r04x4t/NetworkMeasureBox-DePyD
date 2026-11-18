package status

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
)

// Options is what a component gives its publisher; every member is required except Version.
type Options struct {
	Clock     clock.Clock
	Component string
	// MaxAge is the component's max_age_ms from its spec/status/<component>.schema.json: at
	// least three loop periods and at least 5 s (O-F04-355). The library refuses less.
	MaxAge time.Duration
	// Version is the version text (C-05), or "" when the build does not know it: then the record
	// has no version member (never a placeholder).
	Version     string
	LastRestart Restart
	// Level gives the component's log level in force and its end, read at every answer (the
	// logger of C-03b owns it).
	Level func() (level string, untilTs int64, hasUntil bool)
}

// Update is what the component publishes on a change.
type Update struct {
	State   State
	Errors  []ErrorItem
	Details []Member
}

// snapshot is one confirmed state: copied on write, read through the atomic pointer.
type snapshot struct {
	state    State
	errors   []ErrorItem
	members  []encodedMember
	seq      int64
	asOfTS   int64
	asOfMono int64
	boot     string
	stamped  bool // the clock knew the boot: boot and asOfMono are the stamp
}

// Publisher holds a component's current status record.
type Publisher struct {
	opt Options

	mu   sync.Mutex // one writer at a time; readers use cur
	cur  atomic.Pointer[snapshot]
	subs subscribers
}

// NewPublisher checks the options and starts with state "starting", seq 1.
func NewPublisher(opt Options) (*Publisher, error) {
	switch {
	case opt.Clock == nil || opt.Level == nil:
		return nil, errors.New("status: a publisher needs a Clock and a Level source")
	case !componentCode(opt.Component):
		return nil, errors.New("status: not a component code")
	case opt.MaxAge < MinMaxAge || opt.MaxAge.Milliseconds() > maxSafeInt:
		return nil, errors.New("status: max_age_ms must be at least 5 s (the component's schema states it)")
	case !versionText(opt.Version):
		return nil, errors.New("status: the version is not a version text")
	}
	if err := checkRestart(opt.LastRestart); err != nil {
		return nil, err
	}
	p := &Publisher{opt: opt}
	s := &snapshot{state: StateStarting, errors: []ErrorItem{}, seq: 1}
	p.stamp(s)
	p.cur.Store(s)
	return p, nil
}

// stamp sets as_of from the clock: the wall time and the boot stamp. While the boot is not
// known the snapshot has no stamp, and the record is not answered (ErrBootUnknown).
func (p *Publisher) stamp(s *snapshot) {
	s.asOfTS = p.opt.Clock.Wall().UnixMilli()
	b, ok := p.opt.Clock.Boot()
	s.stamped = ok && bootStamp(b.Boot) && b.Ms >= 0
	s.boot, s.asOfMono = "", 0
	if s.stamped {
		s.boot, s.asOfMono = b.Boot, b.Ms
	}
}

// Publish confirms a new state: seq goes up by one, as_of is now, and every subscriber gets the
// new record (a slow one loses records, counted, and never blocks the component).
func (p *Publisher) Publish(u Update) error {
	if !slices.Contains(States(), u.State) {
		return errors.New("status: not a state")
	}
	if err := checkErrors(u.Errors); err != nil {
		return err
	}
	members, err := encodeMembers(u.Details)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	prev := p.cur.Load()
	s := &snapshot{state: u.State, errors: append([]ErrorItem{}, u.Errors...), members: members, seq: prev.seq + 1}
	p.stamp(s)
	p.cur.Store(s)
	if b, err := p.encode(s); err == nil {
		p.subs.send(b)
	}
	return nil
}

// Touch confirms the current state without a change: as_of is now, seq stays. The component
// calls it from its main loop at least every max_age_ms / 2. Subscribers (status.watch) get the
// confirmed record too, so a watcher can tell a healthy idle component from a hung one by the
// reader's rule without asking status.get (review round 2, contract minor 2).
func (p *Publisher) Touch() {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := *p.cur.Load()
	p.stamp(&s)
	p.cur.Store(&s)
	if !p.subs.empty() {
		if b, err := p.encode(&s); err == nil {
			p.subs.send(b)
		}
	}
}

// Record returns the current record, encoded (at most 63 KiB), or ErrBootUnknown.
func (p *Publisher) Record() ([]byte, error) { return p.encode(p.cur.Load()) }

func (p *Publisher) encode(s *snapshot) ([]byte, error) {
	if !s.stamped {
		return nil, ErrBootUnknown
	}
	level, until, hasUntil := p.opt.Level()
	if !slices.Contains(Levels(), level) {
		return nil, errors.New("status: the level source gave no log level")
	}
	rec := Record{Format: Format, Component: p.opt.Component, State: s.state, Seq: s.seq, AsOfTS: s.asOfTS,
		AsOfMono: s.asOfMono, Boot: s.boot, MaxAgeMs: p.opt.MaxAge.Milliseconds(), Version: p.opt.Version,
		Level: level, LastRestart: p.opt.LastRestart, Errors: s.errors}
	if hasUntil {
		rec.LevelUntilTS = &until
	}
	return encodeRecord(rec, s.members)
}

// Subscribe returns a subscription that receives each published record (the in-process bus of
// F-04c 3.10.3 and the source of status.watch). buf records are kept for a slow reader; more
// are dropped and counted.
func (p *Publisher) Subscribe(buf int) *Subscription { return p.subs.add(buf) }
