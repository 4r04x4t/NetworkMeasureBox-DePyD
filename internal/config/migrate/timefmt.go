package migrate

import "time"

// The layouts of Python's datetime.isoformat() without an offset (server.py@ad3758c:1576): with
// and without microseconds.
const (
	pythonLocalLayout       = "2006-01-02T15:04:05"
	pythonLocalLayoutMicros = "2006-01-02T15:04:05.000000"
)

// ZonelessPythonTime reports whether text is a time Python wrote in local time without a zone
// (O-F04-147): valid on read as a time of unknown offset, shown as written with the notice
// time_zone_unknown, never converted. The time type of F-04a 3.3 (with an offset) is the
// reader's; this is only the migration's extra form. It parses without a location, so no zone of
// the machine is read.
func ZonelessPythonTime(text string) bool {
	for _, layout := range []string{pythonLocalLayout, pythonLocalLayoutMicros} {
		if len(text) != len(layout) {
			continue
		}
		if _, err := time.Parse(layout, text); err == nil {
			return true
		}
	}
	return false
}

// TimeZoneNotice is the notice of a zone-less time; the key's text is plain.
func TimeZoneNotice(key string) Notice {
	return Notice{Code: CodeTimeZoneUnknown, Key: key, Params: map[string]string{}}
}
