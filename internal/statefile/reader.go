package statefile

import (
	"slices"
	"sync"
)

// Events and levels of the "absent" lines (brief 3.11.4; O-F04-345). The component's logger
// writes each notice as a line with the repeat suppression of brief 3.1.5.
const (
	EventAbsent  = "state_file_absent"
	EventPresent = "state_file_present"
	LevelInfo    = "info"
	LevelWarn    = "warn"
	// maxTracked bounds the files one Reader remembers; past it the oldest state is forgotten
	// (its next change of state is reported again).
	maxTracked = 1024
)

// Notice is one "absent" line: a file whose state changed from present to absent, from absent to
// present, or from one reason of absence to another. File is the folder label and the name.
type Notice struct {
	Event  string
	Level  string
	File   string
	Reason Reason // empty when the file is present again
}

// Reader is a strict reader that reports changes of a file's state, never one line per read: the
// first read of an absent file gives one notice, then only a change does (a file that disappears
// and comes back gives two). A missing file whose row says absent_normal is an info notice; every
// other absence is warn.
type Reader struct {
	notify func(Notice)

	mu    sync.Mutex
	state map[string]Reason // "" = present
	order []string
}

// NewReader returns a reader that hands each notice to notify (the component's logger).
func NewReader(notify func(Notice)) *Reader {
	return &Reader{notify: notify, state: map[string]Reason{}}
}

// Read is Dir.Read with the notice of a change.
func (r *Reader) Read(d *Dir, name string, rule FileRule) ([]byte, error) {
	data, err := d.Read(name, rule)
	r.note(d.file(name), rule.AbsentNormal, err)
	return data, err
}

// ReadJSON is Dir.ReadJSON with the notice of a change.
func (r *Reader) ReadJSON(d *Dir, name string, rule FileRule, v any) error {
	err := d.ReadJSON(name, rule, v)
	r.note(d.file(name), rule.AbsentNormal, err)
	return err
}

// note records the outcome of one read and reports a change. Errors that say nothing about
// the file (a bad name or rule, a closed folder) are not states of the file and are not noted.
func (r *Reader) note(file string, absentNormal bool, err error) {
	reason := ReasonOf(err)
	if err != nil && !slices.Contains(AbsentReasons(), reason) {
		return
	}
	n, changed := r.change(file, reason)
	if !changed || r.notify == nil {
		return
	}
	if reason == "" {
		n.Event, n.Level = EventPresent, LevelInfo
	} else if reason == ReasonMissing && absentNormal {
		n.Event, n.Level = EventAbsent, LevelInfo
	} else {
		n.Event, n.Level = EventAbsent, LevelWarn
	}
	r.notify(n)
}

// change stores the new state and reports whether it differs from the last one. A first read of
// a present file is no change.
func (r *Reader) change(file string, reason Reason) (Notice, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, known := r.state[file]
	if known && prev == reason || !known && reason == "" {
		if !known {
			r.remember(file, reason)
		}
		return Notice{}, false
	}
	if !known {
		r.remember(file, reason)
	} else {
		r.state[file] = reason
	}
	return Notice{File: file, Reason: reason}, true
}

func (r *Reader) remember(file string, reason Reason) {
	if len(r.order) >= maxTracked {
		delete(r.state, r.order[0])
		r.order = r.order[1:]
	}
	r.state[file] = reason
	r.order = append(r.order, file)
}
