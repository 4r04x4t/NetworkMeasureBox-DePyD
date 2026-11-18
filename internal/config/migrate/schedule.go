package migrate

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ScheduleWords is the conversion table of spec/config/migrate-schedule.json (F-04a 3.11.5):
// Python's suffix words of speed/scheduler.py@ad3758c:72 and :96, the prefix word, the longest
// number (O-F04-187 d) and the minute words Python read as seconds because they end in "s"
// (its trailing-s rule, :76-77).
type ScheduleWords struct {
	Every           string
	Seconds         []string
	Minutes         []string
	PythonTrailingS []string
	MaxDigits       int
}

// DefaultScheduleWords is the table as built in; TestScheduleWordsMatchSpec compares it with
// spec/config/migrate-schedule.json.
func DefaultScheduleWords() ScheduleWords {
	return ScheduleWords{
		Every: "every",
		Seconds: []string{"s", "sec", "secs", "second", "seconds", "mp", "masodperc", "másodperc", "másodpercenként",
			"masodpercenkent"},
		Minutes:         []string{"m", "min", "mins", "minute", "minutes", "perc", "percenként", "percenkent"},
		PythonTrailingS: []string{"minutes"},
		MaxDigits:       6,
	}
}

// Field limits of the cron texts the conversion writes.
const (
	maxStep    = 59 // */N in the second and minute fields
	maxHours   = 23 // 0 */h in the hour field
	perMinute  = 60
	cronHourly = "0 * * * *"
	cronMinute = "* * * * *"
)

// Conversion is the result of one schedule text: converted (New is the cron text) or refused.
type Conversion struct {
	Old, New     string
	Converted    bool
	Rounded      bool   // Python's result was rounded (90 min ran hourly)
	PythonReadAs string // "seconds" where Python's trailing-s rule read minute words as seconds
	PythonRan    string // the cron text Python ran, where it differs from New or New is absent
}

// form is the parsed shorthand: a prefix, a number and a suffix word (any may be absent).
type form struct {
	every, star bool
	n           int
	word        string
}

// ConvertSchedule converts a Python schedule text that the cron type of F-04a 3.3 refuses (the
// store asks the type first, O-F04-187 a). The forms: optional "every" or "*/", spaces, ASCII
// digits, spaces, one suffix word of the table, any case; a bare number; "*/N". The result is
// the cron text Python ran (scheduler.py@ad3758c:64-138 with its field matcher), except for the
// trailing-s words, which follow the word (decision Q1). A number 0, "every N" without a word
// and every other text are refused; PythonRan then says what Python ran where the form is one of
// the table's.
func (w ScheduleWords) ConvertSchedule(text string) Conversion {
	c := Conversion{Old: text}
	f, ok := w.parse(strings.ToLower(strings.TrimSpace(text)))
	if !ok {
		return c
	}
	switch {
	case slices.Contains(w.Seconds, f.word):
		c.New, c.Rounded = seconds(f.n)
		if f.n == 0 {
			c.New, c.PythonRan = "", "*/1 * * * * *" // Python's max(1, val)
		}
	case slices.Contains(w.Minutes, f.word) || (f.word == "" && !f.star && !f.every):
		c.New, c.Rounded = minutes(f.n)
		if f.n == 0 {
			c.New, c.PythonRan = "", cronMinute // Python wrote */0, which its matcher widened
		}
		if slices.Contains(w.PythonTrailingS, f.word) {
			c.PythonReadAs = pythonReadAsSeconds
			c.PythonRan, _ = seconds(f.n)
			if f.n == 0 {
				c.PythonRan = "*/1 * * * * *"
			}
		}
	case f.star:
		c.New, c.Rounded, c.PythonRan = starMinutes(f.n)
	default: // "every N" without a word: Python's fallback
		c.PythonRan = cronHourly
	}
	c.Converted = c.New != ""
	return c
}

// parse reads the forms of ConvertSchedule from lower-cased, trimmed text.
func (w ScheduleWords) parse(s string) (form, bool) {
	var f form
	if rest, ok := strings.CutPrefix(s, w.Every); ok {
		f.every, s = true, rest
	} else if rest, ok := strings.CutPrefix(s, "*/"); ok {
		f.star, s = true, rest
	}
	s = strings.TrimLeft(s, " \t")
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 || end > w.MaxDigits {
		return f, false
	}
	n, err := strconv.Atoi(s[:end])
	if err != nil {
		return f, false
	}
	f.n, f.word = n, strings.TrimLeft(s[end:], " \t")
	if f.word != "" && !slices.Contains(w.Seconds, f.word) && !slices.Contains(w.Minutes, f.word) {
		return f, false
	}
	return f, true
}

// seconds is Python's seconds branch: N < 60 every N seconds; else whole minutes, then hours.
func seconds(n int) (string, bool) {
	if n < perMinute {
		return fmt.Sprintf("*/%d * * * * *", max(1, n)), false
	}
	m := n / perMinute
	if m <= maxStep {
		return fmt.Sprintf("*/%d * * * *", m), n%perMinute != 0
	}
	h := min(maxHours, m/perMinute)
	return fmt.Sprintf("0 */%d * * *", h), n%perMinute != 0 || m%perMinute != 0 || m/perMinute > maxHours
}

// minutes is Python's minutes branch (and its bare number): N <= 59 every N minutes; else
// every ⌊N/60⌋ hours, at most 23.
func minutes(n int) (string, bool) {
	if n <= maxStep {
		return fmt.Sprintf("*/%d * * * *", n), false
	}
	h := min(maxHours, n/perMinute)
	return fmt.Sprintf("0 */%d * * *", h), n%perMinute != 0 || n/perMinute > maxHours
}

// starMinutes is Python's one-part "*/N" form, written "*/N * * * *": its matcher runs a step
// above 59 only at minute 0 (hourly) and widens */0 to every minute.
func starMinutes(n int) (newText string, rounded bool, pythonRan string) {
	switch {
	case n == 0:
		return "", false, cronMinute
	case n > maxStep:
		return cronHourly, true, ""
	}
	return fmt.Sprintf("*/%d * * * *", n), false, ""
}

// ScheduleNotice is the notice of one converted or refused key (F-04a 3.11.5 with B24's
// python_ran): schedule_converted {old, new, rounded?, python_read_as?, python_ran?} or
// shorthand_refused {old, default: the default in effect, python_ran?} (the details of
// codes.json). The Python text is outside input: old shows it escaped and bounded (shownText).
func ScheduleNotice(key string, c Conversion, defaultText string) Notice {
	old := shownText(c.Old)
	n := Notice{Code: CodeScheduleConverted, Key: key, Params: map[string]string{"old": old, "new": c.New}}
	if !c.Converted {
		n.Code = CodeShorthandRefused
		n.Params = map[string]string{"old": old, "default": defaultText}
	}
	if c.Rounded {
		n.Params["rounded"] = paramTrue
	}
	if c.PythonReadAs != "" {
		n.Params["python_read_as"] = c.PythonReadAs
	}
	if c.PythonRan != "" {
		n.Params["python_ran"] = c.PythonRan
	}
	return n
}
