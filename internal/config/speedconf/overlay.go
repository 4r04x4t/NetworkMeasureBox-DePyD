package speedconf

import (
	"bytes"
	"errors"

	"nmb/internal/statefile"
)

// The web page's override (package RT-WEB-2, brief D2): the values a logged-in owner set from the
// page live in a small file of the daemon's own on the data stick, never in root's nmb.conf. It
// is read over root's values only when root's file allows it ([web] actions = all), and it is
// taken whole or not at all: every key one of the table's eight, every value passing the web's
// checks, no line the dialect dropped, no continued value. The file is untrusted at every read
// (vfat has no owners; the stick can be edited in another machine). This package never writes it.

// OverrideFile is the override's name in the stick's folder; MaxOverrideBytes its largest size.
const (
	OverrideFile     = "web-settings.conf"
	MaxOverrideBytes = 1024
)

// The states of the override (the record's web_settings).
const (
	OverrideOff     = "off"      // root's file does not allow settings from the page: not read
	OverrideNoStick = "no_stick" // the data stick is not mounted: root's values hold
	OverrideNone    = "none"     // no file: nothing was set from the page
	OverrideApplied = "applied"  // read whole and applied
	OverrideRefused = "refused"  // there, and ignored whole: Code says why
)

// CodeOversized refuses an override over MaxOverrideBytes.
const CodeOversized = "oversized"

// Override says what became of the override in one read.
type Override struct {
	// State is one of the Override* states; "" when no overlay was asked for.
	State string
	// Code is why a refused override was refused: a reader's code or a statefile reason.
	Code string
	// File and Web have one bit per key of the table (in its order): set in root's file with a
	// valid value, and set by the applied override.
	File, Web uint8
}

// ErrNoStick is what an Overlay's Read returns when the data stick is not mounted.
var ErrNoStick = errors.New("speedconf: the data stick is not mounted")

// Overlay is where the override is read from and the limits its values are checked against.
type Overlay struct {
	// Read gives the file's bytes: ErrNoStick without the stick, an error of statefile's reason
	// missing without the file, any other error for a file that is refused (a link, a folder,
	// more than one link, too large).
	Read   func() ([]byte, error)
	Limits WebLimits
}

// ReadMerged reads root's file as Read does and then the override over it (brief D2).
func ReadMerged(src Source, ov Overlay) Settings {
	table := newKeyTable()
	return merge(read(src, table), ov, table)
}

// Merge applies the overlay to settings that Read gave.
func Merge(s Settings, ov Overlay) Settings { return merge(s, ov, newKeyTable()) }

func merge(s Settings, ov Overlay, table keyTable) Settings {
	s.Override.State, s.Override.Code, s.Override.Web = OverrideOff, "", 0
	if s.State != StateOK || s.Web.Actions != ActionsAll || ov.Read == nil {
		return s
	}
	raw, err := ov.Read()
	switch {
	case errors.Is(err, ErrNoStick):
		s.Override.State = OverrideNoStick
	case err != nil && statefile.ReasonOf(err) == statefile.ReasonMissing:
		s.Override.State = OverrideNone
	case err != nil:
		s.Override.State, s.Override.Code = OverrideRefused, string(statefile.ReasonOf(err))
		if s.Override.Code == "" {
			s.Override.Code = string(statefile.ReasonIO)
		}
	default:
		t := newWebTable(ov.Limits, table)
		values, code := t.Parse(raw)
		if code != "" {
			s.Override.State, s.Override.Code = OverrideRefused, code
			break
		}
		s.Override.State = OverrideApplied
		t.apply(&s, values)
	}
	s.Sum = mixSum(s.Sum, s.Override.State, raw)
	return s
}

// mixSum mixes the override's state and bytes into the file's sum, so that "the settings read
// the same twice" (the schedule's settle) covers a half-written override too.
func mixSum(sum uint64, state string, raw []byte) uint64 {
	d := document{sum: sum}
	d.hash([]byte(state))
	d.hash(raw)
	return d.sum
}

// Parse reads an override file whole: the values by form field, or the code that refuses it.
func (t *WebTable) Parse(raw []byte) (map[string]string, string) {
	if len(raw) > MaxOverrideBytes {
		return nil, CodeOversized
	}
	doc, err := parseWith(bytes.NewReader(raw), map[string]bool{"iperf": true, "speedtest": true}, MaxOverrideBytes, true)
	switch {
	case err != nil:
		return nil, CodeOversized
	case doc.lost != nil:
		return nil, doc.lost.Code
	case len(doc.issues) > 0:
		return nil, doc.issues[0].Code
	}
	values := map[string]string{}
	for section, keys := range doc.keys {
		for key, e := range keys {
			r, i := t.find(func(r webRow) bool { return r.name == section+"."+key })
			if i < 0 {
				return nil, CodeUnknownKey
			}
			if e.multiline {
				return nil, CodeMultiline
			}
			canon, code := r.checked(e.value)
			if code != "" {
				return nil, code
			}
			values[r.form] = canon
		}
	}
	return values, ""
}

// apply sets checked values over s and marks their bits.
func (t *WebTable) apply(s *Settings, values map[string]string) {
	for i, r := range t.rows {
		if v, ok := values[r.form]; ok {
			if _, err := r.apply(s, v, r.row); err == nil { // checked already: no error
				s.Override.Web |= 1 << i
			}
		}
	}
}
