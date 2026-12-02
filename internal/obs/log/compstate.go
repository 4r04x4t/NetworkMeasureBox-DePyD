package log

import (
	"fmt"
	"sync"
	"time"

	"nmb/internal/clock"
	"nmb/internal/statefile"
)

// ComponentOptions are the folders and facts of one component, given by P-10's wiring from the
// path table (F-04d 4.9.6) and the unit list. A nil folder means the path table has no such root
// on this target: no file is opened there, and nothing is written anywhere else (KF-0290).
type ComponentOptions struct {
	Run     Folder       // RUN/<comp>/: level.json, flush.json, tail.pending
	Log     Folder       // LOG/<comp>/: the log file
	Persist Folder       // PERSIST/log/<comp>/: the persistent tail
	LogFS   func() LogFS // the facts of the LOG file system
	// Writers is the number of components with file_sink on this target (B7); TailKeepers the
	// number that keep a persistent tail (P-10's unit list).
	Writers     int
	TailKeepers int
	UID         uint32 // the component's service user: the owner of its files
	GID         int64  // the group its files get; statefile.AnyGroup keeps the folder's
	// Purges is C-08's purge marker verb: a purge asked while the component was not running is
	// done at its next start (F-04c 3.6.9: read through C-08's verb, never a file another
	// component writes). nil: none.
	Purges PurgeMarker
}

// PurgeMarker is C-08's purge marker as the log asks it at start.
type PurgeMarker interface {
	PendingPurge(comp Component) (scope string, ok bool)
	PurgeDone(comp Component, cleared []Cleared)
}

// File modes (the register rows of brief 3.11.7; the log file and the tail are read only through
// the component's own log.tail).
const fileMode = 0o600

// compState is the log state of one component inside its process.
type compState struct {
	core         *Core
	comp         Component
	level        *levelCtl
	persistLevel Level
	file         *fileSink
	fileOff      string
	tail         *tailSink
	tailOff      string
	once         *onceTable
	opts         ComponentOptions
	logMu        sync.Mutex
	lg           *Logger
}

func (st *compState) logger() *Logger {
	st.logMu.Lock()
	defer st.logMu.Unlock()
	if st.lg == nil {
		st.lg = &Logger{st: st}
	}
	return st.lg
}

func (st *compState) rule(maxBytes int64) statefile.FileRule {
	return statefile.FileRule{UID: st.opts.UID, GID: st.opts.GID, Mode: fileMode, MaxBytes: maxBytes}
}

func (st *compState) fileConf(s Settings) fileConf {
	return fileConf{enabled: s.FileEnabled, maxBytes: s.MaxBytes, backups: s.BackupCount, writers: st.opts.Writers}
}

func (c *Core) newState(comp Component, o ComponentOptions) *compState {
	s := c.settings.Load()
	lvl, _ := ParseConfigLevel(s.Level)
	st := &compState{core: c, comp: comp, persistLevel: comp.PersistLevel(), opts: o, once: newOnceTable(c.clk)}
	st.level = newLevelCtl(c.clk, lvl, o.Run, st.rule(runFileMax))
	st.level.note = st.levelChanged
	return st
}

// Register sets up a component's log in this process and returns its Logger: the level (and a
// raised level of an earlier start in this boot), the file sink with its lock and budget, the
// persistent tail with the lines a stop or crash left in RUN, and the start line log_started
// (C03-R07). A second writer of the same component's file fails here, naming the folder
// (KF-0254).
func (c *Core) Register(comp Component, o ComponentOptions) (*Logger, error) {
	if _, ok := rowOf(comp); !ok || comp == CompLog() {
		return nil, fmt.Errorf("log: %q cannot be registered", comp.code)
	}
	c.mu.Lock()
	if _, dup := c.comps[comp]; dup {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	c.mu.Unlock()
	st := c.newState(comp, o)
	if err := st.openSinks(); err != nil {
		return nil, err
	}
	st.level.resume()
	c.mu.Lock()
	c.comps[comp] = st
	c.order = append(c.order, st)
	c.mu.Unlock()
	st.started()
	st.pendingPurge()
	return st.logger(), nil
}

// pendingPurge does a purge C-08 marked while the component was not running.
func (st *compState) pendingPurge() {
	if st.opts.Purges == nil {
		return
	}
	scope, ok := st.opts.Purges.PendingPurge(st.comp)
	if !ok {
		return
	}
	cleared, err := st.logger().Purge(scope)
	if err == nil {
		st.opts.Purges.PurgeDone(st.comp, cleared)
	}
}

func (st *compState) openSinks() error {
	o, s := st.opts, st.core.settings.Load()
	switch {
	case o.Log == nil:
		st.fileOff = OffNoRoot
	case !st.comp.FileSink():
		st.fileOff = OffDisabled
	default:
		fs := o.LogFS
		if fs == nil {
			fs = func() LogFS { return LogFS{} }
		}
		f, err := openFileSink(st, o.Log, st.rule(0), fs, st.fileConf(*s))
		if err != nil {
			return err
		}
		st.file = f
	}
	capBytes, ok := TailCap(o.TailKeepers)
	switch {
	case o.Persist == nil:
		st.tailOff = OffNoRoot
	case !ok:
		return fmt.Errorf("log: %d components keep a persistent tail on this target, at most 32", o.TailKeepers)
	default:
		st.tail = newTailSink(st, o.Persist, o.Run, st.rule(capBytes/2), st.rule(runFileMax), capBytes)
	}
	return nil
}

// started writes log_started at info: the level in force and its end, the sinks and why one is
// off, the file budget and the ring limits.
func (st *compState) started() {
	ls := st.level.state()
	fs := []Field{Code("level", ls.Level.String()), Maybe(Int("until_ts", ls.UntilTS), ls.HasUntil),
		Group("ring", Int("lines", RingLines), Int("bytes", RingBytes))}
	if st.file != nil {
		b, share := st.file.state()
		fs = append(fs, Group("file", Bool("on", b.Enabled), Maybe(Code("off", b.OffReason), !b.Enabled),
			Int("bytes", b.FileBytes), Int("backups", int64(b.Backups)), Int("share_pct", int64(share))))
	} else {
		fs = append(fs, Group("file", Bool("on", false), Code("off", st.fileOff)))
	}
	fs = append(fs, Group("tail", Bool("on", st.tail != nil), Maybe(Code("off", st.tailOff), st.tail == nil)),
		Bool("stream", st.core.stream != nil), Bool("remote", st.core.remoteSink() != nil))
	st.logger().Info("log_started", "the log of this component started", fs...)
}

// levelChanged writes the event and the line of a level change (C03-R08): log_level_changed with
// the actor, or log_level_restored when a raised level ends by itself.
func (st *compState) levelChanged(old, now LevelState, restored bool) {
	l := st.logger()
	until := Maybe(Int("until_ts", now.UntilTS), now.HasUntil)
	if restored {
		st.event("log_level_restored", Code("component", st.comp.code), Code("level", now.Level.String()))
		l.Info("log_level_restored", "the run-time log level ended",
			Code("old", old.Level.String()), Code("level", now.Level.String()))
		return
	}
	st.event("log_level_changed", Code("component", st.comp.code), Code("level", now.Level.String()), until,
		Code("by", now.By))
	l.Info("log_level_changed", "the log level was changed at run time",
		Code("old", old.Level.String()), Code("level", now.Level.String()), until, Code("by", now.By))
}

func (st *compState) event(kind string, fs ...Field) {
	if st.core.events != nil {
		st.core.events.AddEvent(kind, fs...)
	}
}

// onceTable is the "once per period" helper of brief 3.1.5, bounded to 256 keys per component.
type onceTable struct {
	clk  clock.Clock
	mu   sync.Mutex
	last map[string]clock.Mono
}

const onceKeys = 256

func newOnceTable(clk clock.Clock) *onceTable {
	return &onceTable{clk: clk, last: make(map[string]clock.Mono)}
}

func (o *onceTable) due(key string, period time.Duration) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.clk.Mono()
	if t, ok := o.last[key]; ok && now.Sub(t) < period {
		return false
	}
	if _, ok := o.last[key]; !ok && len(o.last) >= onceKeys {
		o.evictOldest()
	}
	o.last[key] = now
	return true
}

func (o *onceTable) evictOldest() {
	var oldest string
	var at clock.Mono
	for k, t := range o.last {
		if oldest == "" || t.Before(at) {
			oldest, at = k, t
		}
	}
	delete(o.last, oldest)
}
