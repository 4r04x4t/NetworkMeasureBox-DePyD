package bot

import (
	"io"
	"strconv"
	"sync"
	"time"

	"nmb/internal/clock"
)

// The bot's log lines (brief 5.3): one JSON object per line on stdout, as nmbd's, which procd
// sends to the system log. A line holds an event code, a level and values that are codes or
// counts. There is no free text in a line: a value that is not a code is written as
// "invalid", so no token, chat id, message text or error text of another program can be
// logged, whatever a caller hands in.
//
// At most 30 lines are written in any 60 seconds. A line equal to the one written before it
// within 60 seconds is not written but counted, and the count is on the next line that
// differs ("repeats"). Lines over the cap are dropped and counted ("dropped" on a later line).

// Component is the bot's component code (F-04c 3.2).
const Component = "bot"

// Events of the bot's lines.
const (
	EventStart      = "bot_start"
	EventStop       = "bot_stop"
	EventRefused    = "bot_refused_no_secret"
	EventSecretConf = "bot_secret_in_conf"
	EventState      = "bot_state"
	EventSent       = "bot_sent"
	EventDropped    = "bot_dropped"
	EventPanic      = "bot_panic"
	EventStartFail  = "bot_start_failed"
)

// Levels.
const (
	LevelInfo = "info"
	LevelWarn = "warn"
	LevelErr  = "error"
)

const (
	logWindow   = 60 * time.Second
	logCap      = 30
	maxCodeLen  = 48
	invalidCode = "invalid"
	timeLayout  = "2006-01-02T15:04:05Z"
)

// Value is one value of a line: a code (Code) or a count (Count).
type Value struct {
	Key   string
	Code  string
	Count int64
	isNum bool
}

// Code is a code value.
func Code(key, code string) Value { return Value{Key: key, Code: code} }

// Count is a count value.
func Count(key string, n int64) Value { return Value{Key: key, Count: n, isNum: true} }

// Logger writes the lines.
type Logger struct {
	mu      sync.Mutex
	w       io.Writer
	clk     clock.Clock
	pid     int
	written []clock.Mono // the times of the lines of the last window
	last    string       // the last line's content without its time
	lastAt  clock.Mono
	repeats int64
	dropped int64
	seq     int64
}

// NewLogger makes a logger on w.
func NewLogger(w io.Writer, clk clock.Clock, pid int) *Logger {
	return &Logger{w: w, clk: clk, pid: pid}
}

// Emit writes one line, or counts it.
func (l *Logger) Emit(level, event string, values ...Value) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clk.Mono()
	body := content(level, event, values)
	if body == l.last && now.Sub(l.lastAt) < logWindow {
		l.repeats++
		return
	}
	for len(l.written) > 0 && now.Sub(l.written[0]) >= logWindow {
		l.written = l.written[1:]
	}
	if len(l.written) >= logCap {
		l.dropped++
		return
	}
	l.seq++
	line := append([]byte(`{"time":"`), l.clk.Wall().UTC().Format(timeLayout)...)
	line = append(append(line, `",`...), body...)
	line = appendCount(appendCount(line, "pid", int64(l.pid)), "seq", l.seq)
	if l.repeats > 0 {
		line = appendCount(line, "repeats", l.repeats)
	}
	if l.dropped > 0 {
		line = appendCount(line, "dropped", l.dropped)
	}
	line = append(line, '}', '\n')
	if _, err := l.w.Write(line); err != nil {
		l.dropped++ // stdout takes nothing: the line is lost, and the next one says so
		return
	}
	l.written = append(l.written, now)
	l.last, l.lastAt, l.repeats, l.dropped = body, now, 0, 0
}

// content is the line without its time, pid and counts: what makes two lines equal.
func content(level, event string, values []Value) string {
	b := []byte(`"level":"` + safe(level) + `","comp":"` + Component + `","event":"` + safe(event) + `"`)
	if len(values) > 0 {
		b = append(b, `,"values":{`...)
		for i, v := range values {
			if i > 0 {
				b = append(b, ',')
			}
			b = append(b, '"')
			b = append(b, safe(v.Key)...)
			b = append(b, `":`...)
			if v.isNum {
				b = strconv.AppendInt(b, v.Count, 10)
			} else {
				b = append(append(append(b, '"'), safe(v.Code)...), '"')
			}
		}
		b = append(b, '}')
	}
	return string(b)
}

func appendCount(b []byte, key string, n int64) []byte {
	b = append(append(append(b, `,"`...), key...), `":`...)
	return strconv.AppendInt(b, n, 10)
}

// safe is s when it is a code (lower-case letters, digits, "_", at most 48 bytes, a letter
// first), else "invalid".
func safe(s string) string {
	if len(s) == 0 || len(s) > maxCodeLen || s[0] < 'a' || s[0] > 'z' {
		return invalidCode
	}
	for i := 1; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return invalidCode
		}
	}
	return s
}
