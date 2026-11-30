package log

import "strings"

// Level is a log level of F-04c 3.3: the numbers are the order used for filtering (the levels of
// log/slog for debug, info, warn and error, with trace and crit added below and above).
type Level int8

// The levels.
const (
	LevelTrace Level = -8
	LevelDebug Level = -4
	LevelInfo  Level = 0
	LevelWarn  Level = 4
	LevelError Level = 8
	LevelCrit  Level = 12
)

// levelRow is one row of spec/log/levels.json.
type levelRow struct {
	level    Level
	code     string // the record name (lower case)
	config   string // the written configuration name (F-04a 3.5.14)
	pyName   string // Python's name in the compatibility view (F-04c 3.6.6)
	pyNumber int    // Python's number
	priority int    // the sd-daemon priority of the journal prefix (F-04c 3.6.5)
}

func levelRows() []levelRow {
	return []levelRow{
		{LevelTrace, "trace", "TRACE", "TRACE", 5, 7},
		{LevelDebug, "debug", "DEBUG", "DEBUG", 10, 7},
		{LevelInfo, "info", "INFO", "INFO", 20, 6},
		{LevelWarn, "warn", "WARNING", "WARNING", 30, 4},
		{LevelError, "error", "ERROR", "ERROR", 40, 3},
		{LevelCrit, "crit", "CRITICAL", "CRITICAL", 50, 2},
	}
}

func (l Level) row() (levelRow, bool) {
	for _, r := range levelRows() {
		if r.level == l {
			return r, true
		}
	}
	return levelRow{}, false
}

// Levels lists every level, lowest first.
func Levels() []Level {
	rows := levelRows()
	out := make([]Level, len(rows))
	for i, r := range rows {
		out[i] = r.level
	}
	return out
}

// String is the record name of the level (trace, debug, info, warn, error, crit); "" for a value
// that is no level.
func (l Level) String() string {
	r, _ := l.row()
	return r.code
}

// Valid reports whether l is one of the six levels.
func (l Level) Valid() bool {
	_, ok := l.row()
	return ok
}

// ConfigName is the name the configuration writes back (F-04a 3.5.14: upper case, WARNING and
// CRITICAL for the aliases).
func (l Level) ConfigName() string {
	r, _ := l.row()
	return r.config
}

// PythonName and PythonNumber are the level of the compatibility view (F-04c 3.3, 3.6.6).
func (l Level) PythonName() string {
	r, _ := l.row()
	return r.pyName
}

// PythonNumber is Python's level number (TRACE 5 … CRITICAL 50).
func (l Level) PythonNumber() int {
	r, _ := l.row()
	return r.pyNumber
}

// Priority is the sd-daemon priority of the journal prefix "<N>" (F-04c 3.6.5) and the RFC 5424
// severity of the remote sink (brief 3.5.5).
func (l Level) Priority() int {
	r, ok := l.row()
	if !ok {
		return 7
	}
	return r.priority
}

// ParseLevel reads a record name exactly (lower case), as the IPC verbs carry it.
func ParseLevel(s string) (Level, bool) {
	for _, r := range levelRows() {
		if r.code == s {
			return r.level, true
		}
	}
	return LevelInfo, false
}

// ConfigNote says how a configuration level name was read.
type ConfigNote string

// The notes. An alias of request B22 is written back under its canonical name and the change is
// logged once (brief 3.2, O-F04-299).
const (
	ConfigExact   ConfigNote = "exact"   // one of F-04a's names, any case
	ConfigAlias   ConfigNote = "alias"   // WARN, CRIT: F-04a's own aliases
	ConfigPython  ConfigNote = "python"  // FATAL, NOTSET: what Python ran (B22, accepted 2026-11-12)
	ConfigInvalid ConfigNote = "invalid" // anything else: info and one warn (F-04c 3.6.2)
)

// configAliases are the alias names of the configuration, upper case.
func configAliases() map[string]struct {
	level Level
	note  ConfigNote
} {
	return map[string]struct {
		level Level
		note  ConfigNote
	}{
		"WARN":   {LevelWarn, ConfigAlias},
		"CRIT":   {LevelCrit, ConfigAlias},
		"FATAL":  {LevelCrit, ConfigPython},
		"NOTSET": {LevelTrace, ConfigPython},
	}
}

// ParseConfigLevel reads [logging] level and remote_level (F-04a 3.5.14, F-04c 3.3): any ASCII case of
// TRACE, DEBUG, INFO, WARNING, ERROR, CRITICAL, the aliases WARN and CRIT, and Python's FATAL
// (= CRITICAL) and NOTSET (= TRACE, which lets every record through as Python's 0 did). Anything
// else, the empty text included, is info with ConfigInvalid. Python turns CRIT into DEBUG (no
// logging.CRIT, fallback DEBUG; devlog.py@ad3758c:296-300, PF-34); here it is crit.
func ParseConfigLevel(s string) (Level, ConfigNote) {
	up, ok := upperASCII(strings.Trim(s, " \t"))
	if !ok {
		return LevelInfo, ConfigInvalid
	}
	for _, r := range levelRows() {
		if r.config == up {
			return r.level, ConfigExact
		}
	}
	if a, ok := configAliases()[up]; ok {
		return a.level, a.note
	}
	return LevelInfo, ConfigInvalid
}

// upperASCII folds ASCII letters only, so both code bases read a name alike (C's toupper); a
// name with any other byte is no level name (Unicode folding would read "warn\u0131ng" as
// WARNING, as Python's str.upper does).
func upperASCII(s string) (string, bool) {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z':
			b[i] = c - 'a' + 'A'
		case c < 0x21 || c > 0x7e:
			return "", false
		}
	}
	return string(b), true
}

// FilterAll is the filter-only name ALL of F-04c 3.3 (every level).
const FilterAll = "ALL"
