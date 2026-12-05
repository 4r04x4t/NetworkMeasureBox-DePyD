//go:build !router

package logstore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

// The pages' view of the stored lines (brief 7.2): newest first, filtered by the level and
// component members a line has at its top. A line is shown as text, escaped by the page.

// tailBytes is how much of the end of one day file is read for the page.
const tailBytes = 4 << 20

// Line is one stored line with its day.
type Line struct {
	Day   string // YYYYMMDD
	Level string
	Comp  string
	Text  string
}

// Filter picks lines by level and component; "" takes every one.
type Filter struct {
	Level, Comp string
}

// Read gives at most limit lines of the box, newest first, from the end of each day file.
func (s *Store) Read(uid string, f Filter, limit int) ([]Line, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.scan()
	if err != nil {
		return nil, err
	}
	var days []string
	for _, d := range all {
		if d.box == uid {
			days = append(days, d.name)
		}
	}
	slices.Sort(days)
	var out []Line
	for i := len(days) - 1; i >= 0 && len(out) < limit; i-- {
		got, err := s.tail(uid, days[i], f, limit-len(out))
		if err != nil {
			return out, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// tail reads the last lines of one day file, newest first.
func (s *Store) tail(uid, name string, f Filter, limit int) ([]Line, error) {
	file, err := s.root.Open(uid + "/" + name)
	if err != nil {
		return nil, fmt.Errorf("logstore: open: %w", err)
	}
	defer func() { _ = file.Close() }()
	fi, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("logstore: stat: %w", err)
	}
	from := max(fi.Size()-tailBytes, 0)
	buf := make([]byte, fi.Size()-from)
	if _, err := file.ReadAt(buf, from); err != nil && err != io.EOF {
		return nil, fmt.Errorf("logstore: read: %w", err)
	}
	if from > 0 { // the first line was cut by the window
		if at := bytes.IndexByte(buf, '\n'); at >= 0 {
			buf = buf[at+1:]
		}
	}
	lines := bytes.Split(bytes.TrimSuffix(buf, []byte("\n")), []byte("\n"))
	day := strings.TrimSuffix(name, suffix)
	var out []Line
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		if len(lines[i]) == 0 {
			continue
		}
		var top struct {
			Level string `json:"level"`
			Comp  string `json:"comp"`
		}
		_ = json.Unmarshal(lines[i], &top) // a member that is not a string stays ""
		if (f.Level == "" || f.Level == top.Level) && (f.Comp == "" || f.Comp == top.Comp) {
			out = append(out, Line{Day: day, Level: top.Level, Comp: top.Comp, Text: string(lines[i])})
		}
	}
	return out, nil
}
