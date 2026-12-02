package logclient

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	obslog "nmb/internal/obs/log"
)

// Compat is a record in the Python shape of /api/dev/logs and nmb-cli logs --json
// (devlog.py@ad3758c:88-102, tui/logs.py@ad3758c:9-16; F-04c 3.6.6) with the native fields
// beside it.
type Compat struct {
	ID       int64           `json:"id"`
	TS       int64           `json:"ts"`
	TSISO    string          `json:"ts_iso"`
	Level    string          `json:"level"`
	LevelNo  int             `json:"level_no"`
	Logger   string          `json:"logger"`
	Func     string          `json:"func"`
	Line     int             `json:"line"`
	Filename string          `json:"filename"`
	Thread   string          `json:"thread"`
	Message  string          `json:"message"`
	Exc      *string         `json:"exc"`
	Event    string          `json:"event"`
	Values   json.RawMessage `json:"values,omitempty"`
	Boot     string          `json:"boot"`
	PID      int             `json:"pid"`
	Seq      int64           `json:"seq"`
	Cursor   obslog.Cursor   `json:"cursor"`
}

// isoLayout is ts_iso: the box's local time with its UTC offset (Python left the offset out,
// a Changed entry of F-04c 3.6.6).
const isoLayout = "2006-01-02 15:04:05.000-07:00"

// line is what the conversion reads of a line.
type line struct {
	Time   string          `json:"time"`
	Level  string          `json:"level"`
	Comp   string          `json:"comp"`
	Sub    string          `json:"sub"`
	Event  string          `json:"event"`
	Msg    string          `json:"msg"`
	Values json.RawMessage `json:"values"`
	Err    *string         `json:"err"`
	Stack  *string         `json:"stack"`
	Boot   string          `json:"boot"`
	PID    int             `json:"pid"`
	Seq    int64           `json:"seq"`
	Src    string          `json:"src"`
}

// ErrLine is the answer for a record that is not a line of the log.
var ErrLine = errors.New("logclient: not a log line")

// ToCompat converts one merged record; loc is the box's zone (Clock.Location), id the record's id
// in the API's map.
func ToCompat(r Record, id int64, loc *time.Location) (Compat, error) {
	var l line
	if err := json.Unmarshal(r.Raw, &l); err != nil {
		return Compat{}, ErrLine
	}
	t, err := time.Parse(time.RFC3339Nano, l.Time)
	lvl, ok := obslog.ParseLevel(l.Level)
	if err != nil || !ok {
		return Compat{}, ErrLine
	}
	logger := "nmb." + l.Comp
	if l.Sub != "" {
		logger += "." + l.Sub
	}
	c := Compat{ID: id, TS: t.UnixMilli(), TSISO: t.In(loc).Format(isoLayout), Level: lvl.PythonName(),
		LevelNo: lvl.PythonNumber(), Logger: logger, Filename: filename(l.Src), Message: l.Msg, Event: l.Event,
		Values: l.Values, Boot: l.Boot, PID: l.PID, Seq: l.Seq,
		Cursor: obslog.Cursor{Boot: l.Boot, PID: l.PID, Seq: l.Seq}}
	if c.Message == "" {
		c.Message = l.Event // F-04c 3.6.6: the event when msg is empty
	}
	c.Exc = exc(l.Err, l.Stack)
	return c, nil
}

// filename is the file of src (file.go:line), else "".
func filename(src string) string {
	if i := strings.LastIndexByte(src, ':'); i >= 0 {
		src = src[:i]
	}
	if i := strings.LastIndexByte(src, '/'); i >= 0 {
		src = src[i+1:]
	}
	return src
}

// exc is err and stack, one under the other; null when the line has neither.
func exc(err, stack *string) *string {
	var parts []string
	if err != nil {
		parts = append(parts, *err)
	}
	if stack != nil {
		parts = append(parts, *stack)
	}
	if len(parts) == 0 {
		return nil
	}
	s := strings.Join(parts, "\n")
	return &s
}
