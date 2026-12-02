package export

import (
	"errors"
	"math"
	"sort"
)

// SetupCodes are the four setup codes of a row or a moment (roadmap 4.29); "" is unknown.
type SetupCodes struct{ Mode, Uplink, ISPPath, Source string }

// SetupColumn names one of the four code lists.
type SetupColumn uint8

// The setup columns.
const (
	SetupMode SetupColumn = iota + 1
	SetupUplink
	SetupISPPath
	SetupSource
)

// SetupPoint is one row of the setup history (table network_state): from TS on, the setup was
// SetupCodes.
type SetupPoint struct {
	TS int64
	SetupCodes
}

// Setup is what C-11 gives an export: its code lists and the recorded history of the range.
// Without it (nil, or Known nil) every setup cell that needs it is empty: never today's setup
// (csv_export.py@7b7b05b:7-11, REQ-RM-0199).
type Setup struct {
	// Known reports whether code is in the code list of col (F-04b 3.4). A code that is not is
	// written as empty, never as a near one.
	Known func(col SetupColumn, code string) bool
	// History holds the history rows up to the end of the range plus one minute, sorted by TS
	// (rows of the same TS in their stored order).
	History []SetupPoint
}

// ErrSetupOrder is returned for a setup history that is not sorted by time.
var ErrSetupOrder = errors.New("export: setup history is not sorted by time")

// SourceChanged is the setup_source of a minute in which the recorded setup changed.
const SourceChanged = "changed"

func (s *Setup) check() error {
	if s == nil {
		return nil
	}
	ok := sort.SliceIsSorted(s.History, func(i, j int) bool { return s.History[i].TS < s.History[j].TS })
	if !ok {
		return ErrSetupOrder
	}
	return nil
}

// label keeps each code only when it is a known code of its list.
func (s *Setup) label(c SetupCodes) SetupCodes {
	if s == nil || s.Known == nil {
		return SetupCodes{}
	}
	keep := func(col SetupColumn, code string) string {
		if code != "" && s.Known(col, code) {
			return code
		}
		return ""
	}
	return SetupCodes{
		Mode: keep(SetupMode, c.Mode), Uplink: keep(SetupUplink, c.Uplink),
		ISPPath: keep(SetupISPPath, c.ISPPath), Source: keep(SetupSource, c.Source),
	}
}

// minute gives the setup codes of the ping minute [ts, ts + 1 min): the setup in force at ts,
// and source "changed" when any history row inside the minute holds another setup. Python
// compared only the first and the last millisecond, so a change and back inside one minute was
// missed (KF-0355).
func (s *Setup) minute(ts int64) SetupCodes {
	if s == nil || s.Known == nil {
		return SetupCodes{}
	}
	h := s.History
	next := sort.Search(len(h), func(i int) bool { return h[i].TS > ts })
	if next == 0 {
		return SetupCodes{} // nothing recorded yet at this minute
	}
	first := s.label(h[next-1].SetupCodes)
	if h[next-1].Source == "" {
		return first
	}
	end := int64(math.MaxInt64)
	if ts <= math.MaxInt64-msPerMinute {
		end = ts + msPerMinute - 1
	}
	for i := next; i < len(h) && h[i].TS <= end; i++ {
		if c := s.label(h[i].SetupCodes); c.Mode != first.Mode || c.Uplink != first.Uplink || c.ISPPath != first.ISPPath {
			first.Source = SourceChanged
			break
		}
	}
	return first
}
