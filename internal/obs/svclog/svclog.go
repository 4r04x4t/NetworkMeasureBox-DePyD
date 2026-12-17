// Package svclog is a service's structured log (brief C-03c): one obs/log Core per process with
// the service's component, its lines on the supervisor stream (the journal), and the run-time
// level of REQ-PP-0152 kept in the service's run folder. The services' text messages go through
// Logf (info) and Debugf (debug); the level is changed only through Set, which every control
// socket offers as the verb log.level to nmbd.
package svclog

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/clock/bootfile"
	obslog "nmb/internal/obs/log"
	"nmb/internal/redact"
	"nmb/internal/statefile"
)

// Event codes of the services' text lines.
const (
	EventMessage = "message"
	EventDebug   = "debug_message"
)

// TTLMinMax limits a run-time level (brief C-03c 3.3): minutes 1..TTLMinMax, and never over the
// [logging] debug_ttl_min the caller passes.
const TTLMinMax = 1440

// Errors of Set: they name the member, never the value.
var (
	ErrLevel   = errors.New("svclog: level is not trace, debug, info, warn or error")
	ErrMinutes = errors.New("svclog: minutes out of range")
	ErrBy      = errors.New("svclog: by is not an actor")
	ErrTrace   = errors.New("svclog: trace is not allowed for this component")
)

// Svc is one service's log.
type Svc struct {
	core  *obslog.Core
	l     *obslog.Logger
	conf  obslog.Level
	trace bool
	run   *statefile.Dir
}

// Options of Open.
type Options struct {
	Clock clock.Clock
	// Out is the supervisor stream (stderr); Journal: it is the journal.
	Out     io.Writer
	Journal bool
	// RunDir is the service's own run folder (level.json survives a restart in the same boot);
	// "" keeps nothing.
	RunDir string
	// Level is the configured level ([logging] level); "" is INFO.
	Level string
	// Trace allows the trace level (brief C-03c Q2: nmbd and netd only).
	Trace bool
	// BootDir is where the unit binds the kernel's boot id and uptime files when its
	// ProcSubset=pid hides them (bootfile.Service); "": RunDir.
	BootDir string
}

// Open builds the log of one service. The scrubber has no needles of its own (a service never
// holds the owner's values); it masks the secret shapes and addresses of the log profile.
func Open(comp obslog.Component, o Options) (*Svc, error) {
	if o.Clock == nil {
		// without a boot source every line was "boot":"00000000","mono":0 (LOGFIX item 4)
		o.Clock = clock.New(bootfile.Service(o.bootDir()), nil)
	}
	live := redact.NewLive(redact.ProfileLog, nil)
	if err := live.Rebuild(nil); err != nil {
		return nil, err
	}
	s := obslog.DefaultSettings()
	if o.Level != "" {
		s.Level = o.Level
	}
	s.FileEnabled = false // the journal is the service's log; no second file on flash (REQ-PP-0153)
	core, err := obslog.NewCore(obslog.Options{Clock: o.Clock, PID: os.Getpid(), Scrubber: live,
		Synced: func() bool { return true }, Stdout: o.Out, Journal: o.Journal, Settings: s})
	if err != nil {
		return nil, err
	}
	var co obslog.ComponentOptions
	var run *statefile.Dir
	if o.RunDir != "" {
		// #nosec G115 -- a uid
		if d, err := statefile.OpenRoot("RUN", o.RunDir, statefile.DirRule{UID: uint32(os.Getuid()), GID: statefile.AnyGroup}); err == nil {
			run = d
			co.Run = obslog.DirFolder(d)
			co.UID = uint32(os.Getuid()) // #nosec G115 -- a uid
			co.GID = statefile.AnyGroup
		}
	}
	l, err := core.Register(comp, co)
	if err != nil {
		core.Close()
		if run != nil {
			_ = run.Close()
		}
		return nil, err
	}
	conf, _ := obslog.ParseConfigLevel(s.Level)
	return &Svc{core: core, l: l, conf: conf, trace: o.Trace, run: run}, nil
}

func (o Options) bootDir() string {
	if o.BootDir != "" {
		return o.BootDir
	}
	return o.RunDir
}

// SetRemote hands the process's remote sink to the core (nil: none; package AUDIT-2).
func (s *Svc) SetRemote(r obslog.RemoteSink) { s.core.SetRemote(r) }

// Logger is the component's logger.
func (s *Svc) Logger() *obslog.Logger { return s.l }

// Logf writes one info line from a text message.
// Equal texts within a minute are counted as one repeated line; different texts are not (the
// repeat key is comp, event and values, so the values carry a short sum of the text).
func (s *Svc) Logf(format string, a ...any) {
	t := scrubText(fmt.Sprintf(format, a...))
	s.l.Info(EventMessage, t, textSum(t))
}

// macRE is a hardware address (six hex pairs, ':' or '-'); the log profile keeps addresses for
// the box's own diagnostics, but the developer log and its bundle never hold a MAC (brief C-03c).
var macRE = regexp.MustCompile(`(?i)\b[0-9a-f]{2}([:-])[0-9a-f]{2}(?:[:-][0-9a-f]{2}){4}\b`)

func scrubText(t string) string { return macRE.ReplaceAllString(t, "[MAC]") }

func textSum(t string) obslog.Field {
	h := fnv.New32a()
	_, _ = h.Write([]byte(t))
	return obslog.Uint("text_sum", uint64(h.Sum32()))
}

// Debugf writes one debug line; it costs one level check when debug is off.
func (s *Svc) Debugf(format string, a ...any) {
	if s.l.Enabled(obslog.LevelDebug) {
		t := scrubText(fmt.Sprintf(format, a...))
		s.l.Debug(EventDebug, t, textSum(t))
	}
}

// Writer is an io.Writer for code that logs through the log package (one line, one info entry).
func (s *Svc) Writer() io.Writer { return s.l.StdWriter() }

// State is the level of the component for the web page.
type State struct {
	Component  string `json:"component"`
	Level      string `json:"level"`
	Configured string `json:"configured"`
	UntilTS    int64  `json:"until_ts,omitempty"`
	Trace      bool   `json:"trace_allowed"`
}

// State gives the level in force.
func (s *Svc) State() State {
	lvl, until, has := s.l.LevelInForce()
	st := State{Component: s.l.Component().String(), Level: lvl, Configured: s.conf.String(), Trace: s.trace}
	if has {
		st.UntilTS = until
	}
	return st
}

// Set raises or lowers the level for minutes (1..maxMinutes, the caller's [logging]
// debug_ttl_min); minutes 0 resets to the configured level. Nothing is saved in the settings.
func (s *Svc) Set(level string, minutes, maxMinutes int, by string) (State, error) {
	if maxMinutes < 1 || maxMinutes > TTLMinMax {
		maxMinutes = 60
	}
	if minutes == 0 {
		if _, err := s.l.SetLevel(s.conf, 0, byOr(by)); err != nil {
			return State{}, ErrBy
		}
		return s.State(), nil
	}
	lvl, ok := obslog.ParseLevel(level)
	if !ok || lvl < obslog.LevelTrace || lvl > obslog.LevelError {
		return State{}, ErrLevel
	}
	if lvl == obslog.LevelTrace && !s.trace {
		return State{}, ErrTrace
	}
	if minutes < 1 || minutes > maxMinutes {
		return State{}, ErrMinutes
	}
	if _, err := s.l.SetLevel(lvl, time.Duration(minutes)*time.Minute, by); err != nil {
		if errors.Is(err, obslog.ErrBy) {
			return State{}, ErrBy
		}
		return State{}, ErrMinutes
	}
	return s.State(), nil
}

func byOr(by string) string {
	if by == "" {
		return "owner"
	}
	return by
}

// Close ends the log (the level file stays for the next start in this boot).
func (s *Svc) Close() {
	s.core.Close()
	if s.run != nil {
		_ = s.run.Close()
	}
}

// The verbs every control socket offers to nmbd (brief C-03c 3.2).
const (
	VerbGet   = "log.get"
	VerbLevel = "log.level"
)

// VerbTail reads the newest lines of the service's ring (the owner's Logs page).
const VerbTail = "log.tail"

// VerbPurge clears the service's in-memory log ring buffer.
const VerbPurge = "log.purge"

// IsVerb reports whether v is one of the baseline log inspection verbs (get, level, tail).
func IsVerb(v string) bool {
	return v == VerbGet || v == VerbLevel || v == VerbTail
}

// Tail limits: lines per answer; the search text.
const (
	TailMax = 500
	QMax    = 64
)

// Purge clears the service's own log items (default ScopeAll); nil Svc answers "unsupported".
func (s *Svc) Purge(scope string) ([]obslog.Cleared, string) {
	if s == nil {
		return nil, "unsupported"
	}
	if scope == "" {
		scope = obslog.ScopeAll
	}
	c, err := s.l.Purge(scope)
	if err != nil {
		return nil, "invalid"
	}
	return c, ""
}

// Tail answers log.tail: the newest lines (or those after the cursor) at or above minLevel
// ("" or "all": every level), whose text holds q. The lines were scrubbed when written.
func (s *Svc) Tail(minLevel, q string, limit int, after json.RawMessage) (*obslog.Page, string) {
	if s == nil {
		return nil, "unsupported"
	}
	f := obslog.Filter{Limit: limit}
	if limit < 0 || limit > TailMax || len(q) > QMax {
		return nil, "invalid"
	}
	if limit == 0 {
		f.Limit = 200
	}
	if minLevel != "" && minLevel != "all" {
		l, ok := obslog.ParseLevel(minLevel)
		if !ok {
			return nil, "invalid"
		}
		f.MinLevel, f.LevelSet = l, true
	}
	for i := 0; i < len(q); i++ {
		if q[i] < 0x20 || q[i] == 0x7f {
			return nil, "invalid"
		}
	}
	f.Q = q
	if len(after) > 0 {
		var c obslog.Cursor
		if json.Unmarshal(after, &c) != nil {
			return nil, "invalid"
		}
		f.After = &c
	}
	p := s.core.Tail(f)
	return &p, ""
}

// Answer runs a log verb: the State, or a refusal code (invalid, not_allowed). A nil Svc answers
// "unsupported" (the service started without its structured log).
func (s *Svc) Answer(verb, level string, minutes, maxMinutes int, by string) (*State, string) {
	if s == nil {
		return nil, "unsupported"
	}
	switch verb {
	case VerbGet:
		st := s.State()
		return &st, ""
	case VerbLevel:
		st, err := s.Set(level, minutes, maxMinutes, by)
		switch {
		case err == nil:
			return &st, ""
		case errors.Is(err, ErrTrace):
			return nil, "not_allowed"
		default:
			return nil, "invalid"
		}
	}
	return nil, "invalid"
}

// TextWriter is an io.Writer for code that prints text lines (the services' fmt.Fprintf to
// stderr): each line becomes one info entry, the service's own prefix removed.
func (s *Svc) TextWriter(prefix string) io.Writer { return textWriter{s: s, prefix: prefix} }

type textWriter struct {
	s      *Svc
	prefix string
}

func (w textWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line = strings.TrimPrefix(line, w.prefix); line != "" {
			w.s.Logf("%s", line)
		}
	}
	return len(p), nil
}

// OnJournal reports whether f is the journal stream systemd named in $JOURNAL_STREAM (the
// services' supervisor stream; brief F-04c 3.5.1).
func OnJournal(f *os.File) bool { return obslog.JournalMatches(os.Getenv("JOURNAL_STREAM"), f) }
