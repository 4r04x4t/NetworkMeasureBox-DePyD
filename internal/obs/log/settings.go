package log

import "time"

// Settings are the [logging] keys of F-04a 3.5.14 as C-01 hands them over (typed and checked by
// C-01). Every key applies live through C-01's change notice (B11, accepted 2026-11-12): there is
// no log process to restart. remote_target and remote_level are applied by internal/obs/remote,
// whose sink P-10's wiring rebuilds and gives to SetRemote; file_path is compat-ignored (the log
// location comes from the path table).
type Settings struct {
	Level          string
	FileEnabled    bool
	MaxBytes       int64
	BackupCount    int
	ConsoleEnabled bool
	DebugTTLMin    int
	RemoteTarget   string
	RemoteLevel    string
}

// Key ranges of F-04a 3.5.14.
const (
	maxBytesMin    = 64 << 10
	maxBytesMax    = 64 << 20
	backupCountMax = 10
	debugTTLMinMax = 1440
)

// DefaultSettings are F-04a's defaults (REQ-CL-0248: 5 MiB with 2 copies; REQ-CL-0429: INFO).
func DefaultSettings() Settings {
	return Settings{Level: "INFO", FileEnabled: true, MaxBytes: 5 << 20, BackupCount: 2,
		ConsoleEnabled: true, DebugTTLMin: 60, RemoteLevel: "INFO"}
}

// normalised replaces a value outside its range by its default (C-01 checked them already; this
// is the library's own guard, never a silent widening).
func (s Settings) normalised() Settings {
	d := DefaultSettings()
	if s.MaxBytes < maxBytesMin || s.MaxBytes > maxBytesMax {
		s.MaxBytes = d.MaxBytes
	}
	if s.BackupCount < 0 || s.BackupCount > backupCountMax {
		s.BackupCount = d.BackupCount
	}
	if s.DebugTTLMin < 1 || s.DebugTTLMin > debugTTLMinMax {
		s.DebugTTLMin = d.DebugTTLMin
	}
	return s
}

// defaultTTL is the end of a run-time level when the caller names none ([logging]
// debug_ttl_min, O-F04-328).
func (s Settings) defaultTTL() time.Duration { return time.Duration(s.DebugTTLMin) * time.Minute }

// Apply applies changed [logging] keys at once to every component of the process (B11).
func (c *Core) Apply(s Settings) {
	s = s.normalised()
	c.settings.Store(&s)
	lvl, note := ParseConfigLevel(s.Level)
	c.mu.Lock()
	states := append([]*compState(nil), c.order...)
	c.mu.Unlock()
	for _, st := range states {
		st.level.configure(lvl)
		if st.file != nil {
			st.file.reconfigure(st.fileConf(s))
		}
	}
	c.noteLevel(s.Level, lvl, note)
}

// noteLevel writes the line of a level name that was replaced (F-04c 3.6.2: an invalid value
// gives info and one warn config.invalid_value) or read through an alias of Python (B22: FATAL,
// NOTSET, with a notice; written back under the canonical name by C-01).
func (c *Core) noteLevel(given string, used Level, note ConfigNote) {
	l := c.logState.logger()
	switch note {
	case ConfigInvalid:
		l.Warn("config.invalid_value", "an invalid log level was replaced by its default",
			Code("key", "logging.level"), Str("given", given), Str("used", used.ConfigName()))
	case ConfigPython:
		l.Warn("config.level_alias", "a level name of the Python version was read under its native name",
			Code("key", "logging.level"), Str("given", given), Str("used", used.ConfigName()))
	}
}

// levelNote is the provisional answer to owner question Q1 (brief 9): a configured DEBUG or
// TRACE (it may come from Python's developer route, which saved DEBUG by default) is kept, and
// the status says so once, with the advice to use the timed switch; nothing changes silently.
func levelNote(conf Level) string {
	if conf <= LevelDebug {
		return "debug_configured"
	}
	return ""
}
