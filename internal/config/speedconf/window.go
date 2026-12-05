package speedconf

// Window is a daily time window in minutes of the day (package M-04b, brief M-04b R9): from
// Start up to, not including, End; a window whose End is before its Start passes midnight. The
// zero value is no window.
type Window struct {
	Set        bool
	Start, End int
}

// minutesPerDay bounds a minute of the day.
const minutesPerDay = 24 * 60

// windowLen is the one form of a window: HH:MM-HH:MM.
const windowLen = len("00:00-00:00")

// ParseWindow reads "HH:MM-HH:MM" (two ASCII digits each, 00:00 to 23:59, the two ends
// different); "" is no window. Anything else is refused with the code type or range: nothing is
// trimmed, widened or guessed.
func ParseWindow(s string) (Window, error) {
	if s == "" {
		return Window{}, nil
	}
	if len(s) != windowLen || s[5] != '-' {
		return Window{}, codeType
	}
	start, err := minuteOf(s[:5])
	if err != nil {
		return Window{}, err
	}
	end, err := minuteOf(s[6:])
	if err != nil {
		return Window{}, err
	}
	if start == end {
		return Window{}, codeRange // a whole day or nothing: neither is said by it
	}
	return Window{Set: true, Start: start, End: end}, nil
}

// minuteOf reads "HH:MM".
func minuteOf(s string) (int, error) {
	if s[2] != ':' || !allDigits(s[:2]) || !allDigits(s[3:]) {
		return 0, codeType
	}
	h, m := int(s[0]-'0')*10+int(s[1]-'0'), int(s[3]-'0')*10+int(s[4]-'0')
	if h > 23 || m > 59 {
		return 0, codeRange
	}
	return h*60 + m, nil
}

// Holds reports whether the minute of the day lies in the window. A minute outside the day is
// in no window.
func (w Window) Holds(minute int) bool {
	switch {
	case !w.Set || minute < 0 || minute >= minutesPerDay:
		return false
	case w.Start < w.End:
		return minute >= w.Start && minute < w.End
	}
	return minute >= w.Start || minute < w.End
}
