// Package msg makes the texts the bot sends (package RT-BOT-1, brief 5.4, 5.7, B-R21, B-R22):
// one language per box, plain text, times in UTC and named so, neutral wording (what was
// measured, no conclusion). A message is built from a text of texts.json and from values this
// program made itself: the box's name from the root-only file, times, durations and rates as
// numbers, and nmbd's codes shown through the tables of texts.json. A code the table does not
// know is shown as the code (it has a code's form, or the watcher left it out); no other text
// of a status record or of Telegram can be part of a message. A value that was not measured is
// left out, never shown as 0.
package msg

import (
	_ "embed" // the texts
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot/watch"
)

//go:embed texts.json
var texts []byte

// MaxBytes is the longest message (brief 5.5); a test holds every text below it.
const MaxBytes = 1024

// timeLayout is how a time is written; the texts name the zone (UTC).
const timeLayout = "2006-01-02 15:04:05"

// ErrLanguage is returned for a language that has no texts.
var ErrLanguage = errors.New("msg: no texts for the language")

// Texts are the texts of one language with the box's name.
type Texts struct {
	name string
	t    map[string]string
}

// Load takes the texts of language; name is what messages call the box.
func Load(language, name string) (*Texts, error) {
	all, err := tables()
	if err != nil || all[language] == nil {
		return nil, ErrLanguage
	}
	return &Texts{name: name, t: all[language]}, nil
}

// tables decodes the embedded texts: language, then key.
func tables() (map[string]map[string]string, error) {
	var all map[string]map[string]string
	if err := json.Unmarshal(texts, &all); err != nil {
		return nil, err
	}
	return all, nil
}

// fill puts the values into the text of key. Every "{word}" of pairs is replaced once over;
// a value is never read again for another placeholder.
func (x *Texts) fill(key string, pairs ...string) string {
	return strings.NewReplacer(append([]string{"{name}", x.name}, pairs...)...).Replace(x.t[key])
}

// Check is the fixed test message of --check.
func (x *Texts) Check() string { return x.fill("check") }

// Event is the message of ev; "" for a kind that has none.
func (x *Texts) Event(ev watch.Event) string {
	switch ev.Kind {
	case watch.OutageStart:
		if !ev.TimesKnown {
			return x.fill("outage_start_notime", "{cause}", x.detail("cause.", ev.Cause))
		}
		return x.fill("outage_start", "{time}", stamp(ev.Start), "{cause}", x.detail("cause.", ev.Cause))
	case watch.OutageEnd:
		if !ev.TimesKnown {
			return x.fill("outage_end_notime", "{duration}", x.duration(ev.Duration), "{cause}", x.detail("cause.", ev.Cause))
		}
		return x.fill("outage_end", "{start}", stamp(ev.Start), "{end}", stamp(ev.End()), "{duration}", x.duration(ev.Duration),
			"{cause}", x.detail("cause.", ev.Cause))
	case watch.OutageMany:
		n := strconv.Itoa(ev.Count)
		if !ev.TimesKnown {
			return x.fill("outage_many_notime", "{n}", n, "{total}", x.duration(ev.Duration))
		}
		return x.fill("outage_many", "{n}", n, "{first}", stamp(ev.Start), "{last}", stamp(ev.Last), "{total}", x.duration(ev.Duration))
	case watch.Speed:
		return x.speed(ev)
	}
	return ""
}

// speed is the message of a speed result: the rates that were measured, or that it did not
// complete and why.
func (x *Texts) speed(ev watch.Event) string {
	switch {
	case ev.Status != watch.StatusOK:
		return x.fill("speed_failed", "{reason}", x.detail("reason.", ev.Reason))
	case ev.Down != nil && ev.Up != nil:
		return x.fill("speed_both", "{down}", mbit(*ev.Down), "{up}", mbit(*ev.Up))
	case ev.Down != nil:
		return x.fill("speed_down", "{down}", mbit(*ev.Down))
	case ev.Up != nil:
		return x.fill("speed_up", "{up}", mbit(*ev.Up))
	}
	return x.fill("speed_norate")
}

// detail is " (text)" for a code: the table's text, or the code itself when the table does not
// know it; "" for no code and for a text that has not a code's form.
func (x *Texts) detail(table, code string) string {
	if !watch.Code(code) {
		return ""
	}
	text, ok := x.t[table+code]
	if !ok {
		text = code
	}
	return strings.NewReplacer("{text}", text).Replace(x.t["detail"])
}

// stamp writes a time in UTC.
func stamp(t time.Time) string { return t.UTC().Format(timeLayout) }

// duration writes a length in hours, minutes and seconds (whole seconds, rounded; the seconds
// are left out from one hour on).
func (x *Texts) duration(d time.Duration) string {
	s := int64(d.Round(time.Second) / time.Second)
	h, m, sec := s/3600, s%3600/60, s%60
	var parts []string
	if h > 0 {
		parts = append(parts, strconv.FormatInt(h, 10)+" "+x.t["unit_h"])
	}
	if m > 0 || h > 0 {
		parts = append(parts, strconv.FormatInt(m, 10)+" "+x.t["unit_min"])
	}
	if h == 0 {
		parts = append(parts, strconv.FormatInt(sec, 10)+" "+x.t["unit_s"])
	}
	return strings.Join(parts, " ")
}

// mbit writes a rate given in bit/s as Mbit/s with three significant digits below 100.
func mbit(bps int64) string {
	v := float64(bps) / 1e6
	switch {
	case v >= 100:
		return strconv.FormatFloat(v, 'f', 0, 64)
	case v >= 10:
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}
