//go:build !router

package chat

import (
	_ "embed" // the texts
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"nmb/internal/bot/secret"
	"nmb/internal/bot/tgapi"
	"nmb/internal/bot/watch"
)

// texts.json holds every text a person sees in the eleven languages of the bot (C-06's list,
// the same as the router bot's: internal/bot/secret.Languages). A test holds every language to
// the same keys and placeholders.
//
//go:embed texts.json
var textsJSON []byte

// Unknown is how a value that was not measured is shown (never 0).
const Unknown = "--"

// timeLayout is how a time is written; the help text names the zone (UTC).
const timeLayout = "2006-01-02 15:04"

// ErrLanguage means the language has no texts.
var ErrLanguage = errors.New("chat: no texts for the language")

// Texts are one language's texts with the box's name.
type Texts struct {
	name string
	lang string
	t    map[string]string
}

// LoadTexts takes the texts of language; name is what messages call the box.
func LoadTexts(language, name string) (*Texts, error) {
	all, err := allTexts()
	if err != nil || all[language] == nil {
		return nil, ErrLanguage
	}
	return &Texts{name: name, lang: language, t: all[language]}, nil
}

func allTexts() (map[string]map[string]string, error) {
	var all map[string]map[string]string
	if err := json.Unmarshal(textsJSON, &all); err != nil {
		return nil, err
	}
	return all, nil
}

// fill puts the values into the text of key, each placeholder replaced once over.
func (x *Texts) fill(key string, pairs ...string) string {
	return strings.NewReplacer(append([]string{"{name}", x.name}, pairs...)...).Replace(x.t[key])
}

// detail is " (text)" for a code: the table's text, or the code itself; "" for no code.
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

// at is " (time)" for a known time, "" for an unknown one.
func (x *Texts) at(t time.Time, known bool) string {
	if !known {
		return ""
	}
	return strings.NewReplacer("{time}", stamp(t)).Replace(x.t["at"])
}

// stamp writes a time in UTC.
func stamp(t time.Time) string { return t.UTC().Format(timeLayout) }

// duration writes a length in hours, minutes and seconds (the seconds left out from one hour).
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

// mbit writes a rate in bit/s as Mbit/s; Unknown for nil.
func mbit(bps *int64) string {
	if bps == nil {
		return Unknown
	}
	v := float64(*bps) / 1e6
	switch {
	case v >= 100:
		return strconv.FormatFloat(v, 'f', 0, 64)
	case v >= 10:
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// millis writes microseconds as milliseconds with one decimal; Unknown for nil. A measured 0
// is "0.0".
func millis(us *int64) string {
	if us == nil {
		return Unknown
	}
	return strconv.FormatFloat(float64(*us)/1000, 'f', 1, 64)
}

// menu is the buttons of /help and /menu.
func (x *Texts) menu() tgapi.Keyboard {
	return tgapi.Keyboard{
		{x.button("btn.status", "/status"), x.button("btn.ping", "/ping")},
		{x.button("btn.results", "/results"), x.button("btn.outages", "/outages")},
		{x.button("btn.test", "/test"), x.button("btn.lang", "/lang")},
	}
}

// pingKeys are Python's buttons under /ping.
func (x *Texts) pingKeys() tgapi.Keyboard {
	return tgapi.Keyboard{
		{x.button("btn.refresh", "/ping"), x.button("btn.test", "/test")},
		{x.button("btn.status", "/status"), x.button("btn.menu", "/menu")},
	}
}

func (x *Texts) button(key, data string) tgapi.Button {
	return tgapi.Button{Text: x.t[key], Data: data}
}

// languageNames are the languages in their own words (the buttons of /lang).
func languageNames() map[string]string {
	return map[string]string{"en": "English", "hu": "Magyar", "de": "Deutsch", "fr": "Français",
		"uk": "Українська", "es": "Español", "it": "Italiano", "pt": "Português", "pt_br": "Português (Brasil)",
		"ro": "Română", "zh": "中文"}
}

// languageName is a language in its own words.
func languageName(code string) string {
	if n, ok := languageNames()[code]; ok {
		return n
	}
	return code
}

// langKeys are the language buttons, two in a row, in the order of secret.Languages.
func langKeys() tgapi.Keyboard {
	var kb tgapi.Keyboard
	var row []tgapi.Button
	for _, code := range secret.Languages() {
		row = append(row, tgapi.Button{Text: languageName(code), Data: "/lang " + code})
		if len(row) == 2 {
			kb, row = append(kb, row), nil
		}
	}
	if len(row) > 0 {
		kb = append(kb, row)
	}
	return kb
}
