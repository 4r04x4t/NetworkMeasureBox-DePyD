package speedconf

import (
	"bytes"
	"errors"

	"nmb/internal/statefile"
)

// The web page's override (package RT-WEB-2, brief D2): the values a logged-in owner set from the
// page live in a small file of the daemon's own on the data stick, never in root's nmb.conf. It
// is read over root's values only when root's file allows it ([web] actions = all), and it is
// taken whole or not at all: every key one of the table's nine, every value passing the web's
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
	_ [0]func() // not comparable: no equality code is generated for it (the router build's size)
	// State is one of the Override* states; "" when no overlay was asked for.
	State string
	// Code is why a refused override was refused: a reader's code or a statefile reason.
	Code string
	// File and Web have one bit per key of the table (in its order): set in root's file with a
	// valid value, and set by the applied override.
	File, Web uint16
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

// ReadMerged reads root's file as Read does and then the override over it (brief D2). Every call
// parses both files; a daemon that reads at every action uses a Reader (reader.go).
func ReadMerged(src Source, ov Overlay) Settings {
	table := newKeyTable()
	return merge(read(src, table, maxLineBytes), ov, newWebTable(ov.Limits, table))
}

// Merge applies the overlay to settings that Read gave.
func Merge(s Settings, ov Overlay) Settings { return merge(s, ov, NewWebTable(ov.Limits)) }

// wantsOverride: root's file was read and allows settings from the page; otherwise the override
// is not read at all.
//
//go:noinline
func wantsOverride(s *Settings, ov Overlay) bool {
	return s.State == StateOK && s.Web.Actions == ActionsAll && ov.Read != nil
}

func merge(s Settings, ov Overlay, t *WebTable) Settings {
	state, code := OverrideOff, ""
	var raw []byte
	if wantsOverride(&s, ov) {
		var err error
		raw, err = ov.Read()
		state, code = overrideRead(err)
	}
	applyOverride(&s, state, code, raw, t)
	return s
}

// overrideRead says what a read of the override gave: OverrideNoStick, OverrideNone, or
// OverrideRefused with the read's reason; "" when its bytes are there to be parsed.
func overrideRead(err error) (state, code string) {
	switch {
	case err == nil:
		return "", ""
	case errors.Is(err, ErrNoStick):
		return OverrideNoStick, ""
	}
	switch code = string(statefile.ReasonOf(err)); code {
	case string(statefile.ReasonMissing):
		return OverrideNone, ""
	case "":
		code = string(statefile.ReasonIO)
	}
	return OverrideRefused, code
}

// applyOverride puts the override over s: state and code are overrideRead's (or OverrideOff: it
// was not read), raw the file's bytes when state is "". The file is taken whole or not at all.
// The sum of settings whose override was read covers its state and bytes.
func applyOverride(s *Settings, state, code string, raw []byte, t *WebTable) {
	s.Override.State, s.Override.Code, s.Override.Web = state, code, 0
	if state == OverrideOff {
		return
	}
	if state == "" {
		vals, set, refused := t.Parse(raw)
		s.Override.State, s.Override.Code = OverrideRefused, refused
		if refused == "" {
			s.Override.State = OverrideApplied
			t.apply(s, vals, set)
		}
	}
	s.Sum = mixSum(s.Sum, s.Override.State, raw)
}

// mixSum mixes the override's state and bytes into the file's sum, so that "the settings read
// the same twice" (the schedule's settle) covers a half-written override too.
func mixSum(sum uint64, state string, raw []byte) uint64 {
	d := document{sum: sum}
	d.hash([]byte(state))
	d.hash(raw)
	return d.sum
}

// Parse reads an override file whole: the canonical values at the rows' places with one bit for
// each that is set, or the code that refuses the file.
func (t *WebTable) Parse(raw []byte) (vals []string, set uint16, code string) {
	if len(raw) > MaxOverrideBytes {
		return nil, 0, CodeOversized
	}
	// the line buffer is the file's size: no line of it is longer
	doc, err := parseWith(bytes.NewReader(raw), map[string]bool{"iperf": true, "speedtest": true}, len(raw), true)
	switch {
	case err != nil:
		return nil, 0, CodeOversized
	case doc.lost != nil:
		return nil, 0, doc.lost.Code
	case len(doc.issues) > 0:
		return nil, 0, doc.issues[0].Code
	}
	vals = make([]string, len(t.rows))
	for section, keys := range doc.keys {
		for key, e := range keys {
			if code = t.take(vals, &set, section+"."+key, e); code != "" {
				return nil, 0, code
			}
		}
	}
	return vals, set, ""
}

// take checks one key of the override and keeps its canonical value at its row's place.
func (t *WebTable) take(vals []string, set *uint16, name string, e *entry) string {
	i := webPlace(name)
	switch {
	case i < 0 || i >= len(t.rows):
		return CodeUnknownKey
	case e.multiline:
		return CodeMultiline
	}
	canon, code := t.rows[i].checked(e.value)
	vals[i], *set = canon, *set|1<<i
	return code
}

// apply sets checked values over s and marks their bits.
func (t *WebTable) apply(s *Settings, vals []string, set uint16) {
	for i := range t.rows {
		if set>>i&1 == 0 {
			continue
		}
		if _, err := t.rows[i].apply(s, vals[i], t.rows[i].row); err == nil { // checked already: no error
			s.Override.Web |= 1 << i
		}
	}
}
