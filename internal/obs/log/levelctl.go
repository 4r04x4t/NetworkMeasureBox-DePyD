package log

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"nmb/internal/clock"
	"nmb/internal/statefile"
)

// Run-time level limits (F-04c 3.6.3, 3.10.2; brief 3.3, O-F04-364): ttl_s is 0 or 60..86400;
// 0 only for info and above ("until the process restarts", not stored).
const (
	TTLMin      = 60 * time.Second
	TTLMax      = 24 * time.Hour
	levelFile   = "level.json"
	levelFormat = "nmb-level/1"
	runFileMax  = 4 << 10
)

// Errors of SetLevel. They name the member, never the refused value.
var (
	ErrRange = errors.New("log: ttl_s out of range")
	ErrBy    = errors.New("log: by is not an actor of the event form")
)

// byOK is the actor of F-04c 3.8.1 in its event form (O-F04-037): owner, cli, bot, collector,
// box or maint:<the first 16 lower-case hex digits of the key's SHA-256>. A user or key name
// never passes.
func byOK(by string) bool {
	switch by {
	case "owner", "cli", "bot", "collector", "box":
		return true
	}
	const prefix = "maint:"
	if len(by) != len(prefix)+16 || by[:len(prefix)] != prefix {
		return false
	}
	for i := len(prefix); i < len(by); i++ {
		c := by[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// CheckTTL validates a run-time level's ttl (T-C03-88): 0 only with info and above, else 60 s to
// 24 h in whole seconds.
func CheckTTL(level Level, ttlS int64) error {
	if ttlS == 0 {
		if level < LevelInfo {
			return ErrRange
		}
		return nil
	}
	if ttlS < int64(TTLMin/time.Second) || ttlS > int64(TTLMax/time.Second) {
		return ErrRange
	}
	return nil
}

// levelRecord is RUN/<comp>/level.json (brief 3.3): one boot member and until_mono in ms of
// that boot (F-04c 3.1 point 2).
type levelRecord struct {
	Format    string `json:"format"`
	Boot      string `json:"boot"`
	Level     string `json:"level"`
	UntilMono int64  `json:"until_mono"`
	By        string `json:"by"`
}

// LevelState is a component's level in force.
type LevelState struct {
	Level     Level
	UntilTS   int64 // display only: Wall() plus the rest; valid when HasUntil
	HasUntil  bool
	Raised    bool
	By        string
	untilMono clock.Mono
}

// levelCtl is one component's level: the configured level, a raised level with its end, and the
// effective level read before a line is encoded (one atomic load).
type levelCtl struct {
	clk  clock.Clock
	eff  atomic.Int32
	mu   sync.Mutex
	conf Level
	cur  LevelState
	gen  uint64
	stop func() bool
	run  Folder // RUN/<comp>/: level.json; nil: nothing kept
	rule statefile.FileRule
	note func(old, now LevelState, restored bool)
}

func newLevelCtl(clk clock.Clock, conf Level, run Folder, rule statefile.FileRule) *levelCtl {
	c := &levelCtl{clk: clk, conf: conf, run: run, rule: rule}
	c.cur = LevelState{Level: conf}
	c.eff.Store(int32(conf))
	return c
}

func (c *levelCtl) effective() Level {
	return Level(c.eff.Load()) // #nosec G115 -- only Level values (int8) are ever stored
}

// configured is the configured level ([logging] level).
func (c *levelCtl) configured() Level {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conf
}

// state returns the level in force with its end as wall time for display.
func (c *levelCtl) state() LevelState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.displayLocked()
}

func (c *levelCtl) displayLocked() LevelState {
	s := c.cur
	if s.HasUntil {
		rest := s.untilMono.Sub(c.clk.Mono())
		s.UntilTS = c.clk.Wall().Add(max(rest, 0)).UnixMilli()
	}
	return s
}

// configure sets the configured level (start, live apply of [logging] level); a raised level
// stays until its end.
func (c *levelCtl) configure(l Level) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conf = l
	if !c.cur.Raised {
		c.cur.Level = l
		c.eff.Store(int32(l))
	}
}

// set raises or lowers the level for ttl (0: until the process restarts). by is checked first and
// a refused value changes nothing.
func (c *levelCtl) set(l Level, ttl time.Duration, by string) (LevelState, error) {
	if !byOK(by) {
		return LevelState{}, ErrBy
	}
	if !l.Valid() {
		return LevelState{}, ErrRange
	}
	if err := CheckTTL(l, int64(ttl/time.Second)); err != nil || ttl%time.Second != 0 {
		return LevelState{}, ErrRange
	}
	c.mu.Lock()
	old := c.displayLocked()
	c.applyLocked(l, ttl, by)
	now := c.displayLocked()
	c.mu.Unlock()
	c.persist(now, ttl)
	if c.note != nil {
		c.note(old, now, false)
	}
	return now, nil
}

func (c *levelCtl) applyLocked(l Level, ttl time.Duration, by string) {
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
	c.gen++
	c.cur = LevelState{Level: l, Raised: true, By: by}
	if ttl > 0 {
		c.cur.HasUntil, c.cur.untilMono = true, c.clk.Mono().Add(ttl)
		gen := c.gen
		c.stop = c.clk.AfterFunc(ttl, func() { c.restore(gen) })
	}
	c.eff.Store(int32(l))
}

// restore ends a raised level at its end time.
func (c *levelCtl) restore(gen uint64) {
	c.mu.Lock()
	if gen != c.gen || !c.cur.Raised {
		c.mu.Unlock()
		return
	}
	old := c.displayLocked()
	c.gen++
	c.stop = nil
	c.cur = LevelState{Level: c.conf}
	c.eff.Store(int32(c.conf))
	now := c.cur
	c.mu.Unlock()
	c.removeFile()
	if c.note != nil {
		c.note(old, now, true)
	}
}

// persist keeps a timed level in RUN/<comp>/level.json, so a restart within the window keeps the
// level until the same moment; a level without end (ttl 0) is never stored.
func (c *levelCtl) persist(s LevelState, ttl time.Duration) {
	if c.run == nil {
		return
	}
	bs, ok := c.clk.Boot()
	if ttl == 0 || !ok {
		c.removeFile()
		return
	}
	rec := levelRecord{Format: levelFormat, Boot: bs.Boot, Level: s.Level.String(),
		UntilMono: bs.Ms + ttl.Milliseconds(), By: s.By}
	data, err := marshalCompact(rec)
	if err == nil {
		_ = c.run.WriteAtomic(levelFile, data, c.rule)
	}
}

func (c *levelCtl) removeFile() {
	if c.run != nil {
		if err := c.run.Remove(levelFile); err != nil && !missing(err) {
			return
		}
	}
}

// resume takes a raised level of an earlier start of this component in the same boot: the rest
// of the window is until_mono minus Boot().Ms. Another boot id, an unknown boot or a window that
// is over ends it, and the file is removed.
func (c *levelCtl) resume() bool {
	if c.run == nil {
		return false
	}
	var rec levelRecord
	if err := c.run.ReadJSON(levelFile, c.rule, &rec); err != nil {
		if !missing(err) {
			c.removeFile()
		}
		return false
	}
	bs, ok := c.clk.Boot()
	l, lok := ParseLevel(rec.Level)
	rest, rok := remaining(rec.UntilMono, bs.Ms)
	if !ok || rec.Format != levelFormat || rec.Boot != bs.Boot || !lok || !rok || !byOK(rec.By) {
		c.removeFile()
		return false
	}
	c.mu.Lock()
	c.applyLocked(l, rest, rec.By)
	c.mu.Unlock()
	return true
}

// remaining is the rest of a stored window: until_mono after now and at most TTLMax ahead, as
// persist writes it. The file is read back as untrusted input: an end further ahead is not a
// file of this library (and would overflow the duration), so it ends the level.
func remaining(untilMono, nowMs int64) (time.Duration, bool) {
	if nowMs < 0 || untilMono <= nowMs || untilMono-nowMs > TTLMax.Milliseconds() {
		return 0, false
	}
	return time.Duration(untilMono-nowMs) * time.Millisecond, true
}

// close stops the end timer (the process stops; level.json stays for the next start).
func (c *levelCtl) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
}
