package outage

import (
	"encoding/json"
	"errors"

	"nmb/internal/clock"
	"nmb/internal/statefile/strictjson"
)

// The state file of the open outage (brief M02A-R14, R15; M-02 brief 3.6, 3.10, 7):
// {"format":1,"outages":[entry...]}, at most MaxEntries entries and MaxStateBytes bytes. The
// detector writes at most one entry (one outage is open at a time) and reads as many as the
// format allows. It is an outside input (on the router: a file on a removable stick): strict
// JSON, every value in its range, anything else is no file.
const (
	StateName     = "open_outages.json"
	StateFormat   = 1
	MaxEntries    = 32 // M-02 names 64; 64 entries of this form do not fit MaxStateBytes
	MaxStateBytes = 16 << 10
	maxSafe       = 1<<53 - 1
	bootIDLen     = 8
)

// Entry is one open outage.
type Entry struct {
	StartTS int64 `json:"start_ts"`
	// LastTS is the wall send time of the last proven loss.
	LastTS int64 `json:"last_ts"`
	// Boot is the boot id's first 8 hex digits, StartBootMs and LastBootMs the two times on
	// that boot's clock; "": the boot was not known.
	Boot           string `json:"boot"`
	StartBootMs    int64  `json:"start_boot_ms"`
	LastBootMs     int64  `json:"last_boot_ms"`
	Cause          string `json:"cause"`
	Clock          string `json:"clock,omitempty"`
	LostTimeout    int64  `json:"lost_timeout"`
	LostUnsendable int64  `json:"lost_unsendable"`
	NotMeasured    int64  `json:"not_measured"`
}

// State is the file.
type State struct {
	Format  int     `json:"format"`
	Outages []Entry `json:"outages"`
}

// ErrState is a state file that is not of its format.
var ErrState = errors.New("outage: bad state file")

// ParseState reads a state file.
func ParseState(data []byte) (State, error) {
	var s State
	if len(data) > MaxStateBytes || strictjson.Decode(data, &s, strictjson.IgnoreUnknown) != nil ||
		s.Format != StateFormat || len(s.Outages) > MaxEntries {
		return State{}, ErrState
	}
	for _, e := range s.Outages {
		if !e.valid() {
			return State{}, ErrState
		}
	}
	return s, nil
}

func inRange(n ...int64) bool {
	for _, v := range n {
		if v < 0 || v > maxSafe {
			return false
		}
	}
	return true
}

func (e Entry) valid() bool {
	if !inRange(e.StartTS, e.LastTS, e.StartBootMs, e.LastBootMs, e.LostTimeout, e.LostUnsendable, e.NotMeasured) ||
		e.LastTS < e.StartTS || e.LastBootMs < e.StartBootMs {
		return false
	}
	if e.Cause != CauseAllLost && e.Cause != CauseGatewayAnswers || e.Clock != "" && e.Clock != ClockUnsynced {
		return false
	}
	if e.Boot == "" {
		return e.StartBootMs == 0 && e.LastBootMs == 0
	}
	for i := 0; i < len(e.Boot); i++ {
		if c := e.Boot[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return len(e.Boot) == bootIDLen
}

// Encode is the file's content.
func (s State) Encode() []byte {
	s.Format = StateFormat
	if s.Outages == nil {
		s.Outages = []Entry{}
	}
	b, _ := json.Marshal(&s) // cannot fail: integers and strings only
	return append(b, '\n')
}

// Entry is the open outage as the state file holds it.
func (d *Detector) Entry() (Entry, bool) {
	if !d.open {
		return d.held.entry, d.held.active // an ended outage stays in the file until its row is made
	}
	e := Entry{StartTS: d.cur.StartTS, LastTS: max(d.lastWall, d.cur.StartTS), Cause: d.cur.Cause, Clock: d.cur.Clock,
		LostTimeout: d.book.timeouts, LostUnsendable: d.book.refused, NotMeasured: d.cur.NotMeasured}
	if d.cfg.BootOK && len(d.cfg.RefBoot.Boot) == bootIDLen && d.startBoot >= 0 {
		e.Boot, e.StartBootMs, e.LastBootMs = d.cfg.RefBoot.Boot, d.startBoot, max(d.lastBoot, d.startBoot)
	}
	return e, true
}

// SetClock notes on the open outage that the wall clock was not synchronised at its start.
func (d *Detector) SetClock(code string) {
	if d.open {
		d.cur.Clock = code
	}
}

// row is the entry as a row without an end.
func (e Entry) row() Row {
	return Row{StartTS: e.StartTS, Cause: e.Cause, Clock: e.Clock, LostTimeout: e.LostTimeout,
		LostUnsendable: e.LostUnsendable, NotMeasured: e.NotMeasured}
}

// stoppedRow ends the entry at its last proven loss: on the boot clock when the boot was
// known, else by the wall clock.
func (e Entry) stoppedRow() Row {
	row := e.row()
	row.End = EndProbeStopped
	row.DurationMs, row.DurationSrc, row.EndTS = e.span(), SrcWall, e.LastTS
	if e.Boot != "" {
		row.DurationSrc, row.EndTS = SrcBoot, e.StartTS+row.DurationMs
	}
	return row
}

// Resume takes the state file of the run before, once, before the first result (brief
// M02A-R15). Only the newest entry counts (one outage is open at a time, and the daemon writes
// one): the others are not rows, and their number is returned for the log (extra), as is the
// newest when it is shorter than the threshold. The entry is
// carried on when it is of this boot and its last proven loss is at most ResumeMax old: the
// outage is then open again, and stays so only if every deciding target is lost once before
// one answers. Otherwise it ends at its last proven loss: a stop of the probe is never outage
// time.
func (d *Detector) Resume(s State) (ev Event, ok bool, extra int) {
	if len(s.Outages) == 0 {
		return Event{}, false, 0
	}
	e := s.Outages[0]
	for _, o := range s.Outages[1:] {
		if o.StartTS >= e.StartTS {
			e = o
		}
	}
	e = e.capped(d.cfg.MaxGap.Milliseconds())
	if e.span() < d.cfg.Threshold.Milliseconds() {
		return Event{}, false, len(s.Outages) // no outage is shorter than the threshold: not one of ours
	}
	if !d.carry(e) {
		return Event{Kind: Closed, Row: e.stoppedRow()}, true, len(s.Outages) - 1
	}
	d.open, d.resumed, d.pending = true, true, true
	d.cur = e.row()
	d.cur.Resumed = true
	// the entry's losses; those of this run are added from the moment it is carried on
	d.book = booking{timeouts: e.LostTimeout, refused: e.LostUnsendable}
	d.shadow = shadow{has: true}
	d.startBoot, d.lastWall, d.lastBoot = e.StartBootMs, e.LastTS, e.LastBootMs
	d.counts.Outages++
	return Event{Kind: Resumed, Row: d.cur}, true, len(s.Outages) - 1
}

// span is the entry's proven length: on the boot clock when the boot was known, else the wall's.
func (e Entry) span() int64 {
	if e.Boot != "" {
		return e.LastBootMs - e.StartBootMs
	}
	return e.LastTS - e.StartTS
}

// capped bounds the entry's length by what its own counters can prove: an outage has a
// proven loss at least every gapMs (a longer hole ends it), and ResumeMax more for a restart
// it was carried over. An entry that claims more (a file somebody wrote: the stick is a
// removable medium) keeps its last proven loss and starts as late as its counters allow.
func (e Entry) capped(gapMs int64) Entry {
	lost := e.LostTimeout + e.LostUnsendable
	if gapMs <= 0 || lost > (maxSafe-ResumeMax.Milliseconds())/gapMs {
		return e // counters so large that they bound nothing
	}
	most := lost*gapMs + ResumeMax.Milliseconds()
	if e.Boot != "" && e.LastBootMs-e.StartBootMs > most {
		e.StartBootMs = e.LastBootMs - most
	}
	if e.LastTS-e.StartTS > most {
		e.StartTS = e.LastTS - most
	}
	return e
}

// carry: the entry is of this boot and fresh enough.
func (d *Detector) carry(e Entry) bool {
	age, ok := clock.Age(clock.BootStamp{Boot: e.Boot, Ms: e.LastBootMs}, d.cfg.RefBoot)
	return !d.open && d.cfg.BootOK && e.valid() && ok && age <= ResumeMax
}
