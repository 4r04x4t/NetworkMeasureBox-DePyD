package routerd

import (
	"bytes"
	"encoding/json"
	"strconv"

	"nmb/internal/clock"
	"nmb/internal/redact"
	"nmb/internal/status"
)

// What "nmbd --status" prints (brief RT-1043b 3.5, B-R24). The keys are data, never translated.
//
// Plain: one "key: value" line each, in this order: daemon (the state, or unknown), reason
// (only when unknown), then, for a known record, age_ms, errors (how many, and their codes),
// last_restart, the members of details in the daemon's order, and details_dropped when
// members were left out. JSON: {"known": bool, "reason"?: code, "record"?: {...},
// "details_dropped"?: n}, one line. A record that is not known is not printed at all.
//
// Nothing of the daemon's answer reaches the output as it came: every text goes through the
// scrubber (with its key, as the log lines do), every character outside printable ASCII
// becomes "?", and every value is cut to maxValueBytes. A member of details that is not a text, a
// whole number or a truth value, has no member name, comes a second time, or comes after
// maxDetailMembers is left out and counted.

const (
	// maxValueBytes bounds one printed value.
	maxValueBytes = 128
	// maxDetailMembers bounds the members of details that are printed (a bound of this client's
	// output; the record itself may hold status.MaxMembers). The daemon of RT-1043b2 sent 18 and
	// the bound was 64; M-02a raised it to 96. With the probe at its four targets (34), the outage
	// engine (8), the speed foundation (12), the runner (13) and the schedule (up to 19: its state,
	// the next try, the last outcome and thirteen skip counters) the daemon can send about 104
	// (package M-04b round 2, F5; TestRecordFitsTheClient counts it).
	maxDetailMembers = 128
	// maxErrorCodes bounds the error codes on the plain errors line.
	maxErrorCodes = 6
	cutMark       = "[cut]"
	stateUnknown  = "unknown"
)

// shown is an answer made safe to print.
type shown struct {
	known   bool
	reason  string
	rec     status.Record // every text cleaned; details is in members
	ageMs   int64
	hasAge  bool
	members []kv
	dropped int64
}

// cleaner makes the daemon's texts safe for a terminal.
type cleaner struct{ scrub *redact.Scrubber }

// text scrubs a value together with its key, replaces every character that is not printable
// ASCII (a broken UTF-8 sequence too) by one "?", and cuts.
func (c cleaner) text(key, value string) string {
	scrubbed := scrubPair(c.scrub, key, value)
	out := make([]byte, 0, len(scrubbed))
	for _, r := range scrubbed {
		if r < 0x20 || r > 0x7e {
			r = '?'
		}
		out = append(out, byte(r))
	}
	if len(out) > maxValueBytes {
		out = append(out[:maxValueBytes-len(cutMark)], cutMark...)
	}
	return string(out)
}

// newShown judges nothing itself: it takes the view of status.Get and cleans what is printed.
func newShown(v status.View, now clock.BootStamp, nowOK bool, scrub *redact.Scrubber) shown {
	c := cleaner{scrub: scrub}
	if !v.Known {
		reason := string(v.Reason)
		if reason == "" {
			reason = string(status.ReasonInvalid)
		}
		return shown{reason: c.text("reason", reason)}
	}
	s := shown{known: true, rec: c.record(v.Record)}
	if age, ok := clock.Age(clock.BootStamp{Boot: v.Record.Boot, Ms: v.Record.AsOfMono}, now); ok && nowOK {
		s.ageMs, s.hasAge = age.Milliseconds(), true
	}
	s.members, s.dropped = c.details(v.Record.Details)
	return s
}

// record is the record with every text cleaned.
func (c cleaner) record(r status.Record) status.Record {
	out := r
	out.Details = nil
	out.Format = c.text("format", r.Format)
	out.Component = c.text("component", r.Component)
	out.State = status.State(c.text("state", string(r.State)))
	out.Boot = c.text("boot", r.Boot)
	out.Version = c.text("version", r.Version)
	out.Level = c.text("level", r.Level)
	out.LastRestart.Reason = c.text("reason", r.LastRestart.Reason)
	out.Errors = make([]status.ErrorItem, 0, len(r.Errors))
	for _, e := range r.Errors {
		out.Errors = append(out.Errors, status.ErrorItem{Code: c.text("code", e.Code), SinceTS: e.SinceTS})
	}
	return out
}

// details reads the members of details in their order and cleans them.
func (c cleaner) details(raw json.RawMessage) (members []kv, dropped int64) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, 1
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		var value any
		if err != nil || !isKey || dec.Decode(&value) != nil {
			return members, dropped + 1
		}
		v, ok := c.value(key, value)
		if !ok || !validKey(key) || seen[key] || len(members) >= maxDetailMembers {
			dropped++
			continue
		}
		seen[key] = true
		members = append(members, kv{key, v})
	}
	return members, dropped
}

// value is a member's value as it is printed: a text, a whole number or a truth value.
func (c cleaner) value(key string, v any) (any, bool) {
	switch x := v.(type) {
	case string:
		return c.text(key, x), true
	case bool:
		return x, true
	case json.Number:
		n, err := strconv.ParseInt(string(x), 10, 64)
		return n, err == nil
	}
	return nil, false
}

// bytes is the answer as it is written.
func (s shown) bytes(asJSON bool) []byte {
	if asJSON {
		return s.json()
	}
	return s.plain()
}

// plain is the answer as lines.
func (s shown) plain() []byte {
	var b []byte
	line := func(key, value string) { b = append(append(append(append(b, key...), ": "...), value...), '\n') }
	if !s.known {
		line("daemon", stateUnknown)
		line("reason", s.reason)
		return b
	}
	line("daemon", string(s.rec.State))
	if s.hasAge {
		line("age_ms", strconv.FormatInt(s.ageMs, 10))
	}
	errs := strconv.Itoa(len(s.rec.Errors))
	for i, e := range s.rec.Errors {
		if i == maxErrorCodes {
			break
		}
		errs += " " + e.Code
	}
	line("errors", errs)
	line("last_restart", s.rec.LastRestart.Reason)
	for _, m := range s.members {
		line(m.k, plainValue(m.v))
	}
	if s.dropped > 0 {
		line("details_dropped", strconv.FormatInt(s.dropped, 10))
	}
	return b
}

// plainValue is a cleaned member value as text.
func plainValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

// json is the answer as one JSON object and a line feed.
func (s shown) json() []byte {
	b := appendMember(nil, '{', "known", s.known)
	if !s.known {
		b = appendMember(b, ',', "reason", s.reason)
		return append(b, '}', '\n')
	}
	b = s.appendRecord(append(b, `,"record":`...))
	if s.dropped > 0 {
		b = appendMember(b, ',', "details_dropped", s.dropped)
	}
	return append(b, '}', '\n')
}

// appendRecord appends the record in the member order of F-04c 3.10.4.
func (s shown) appendRecord(b []byte) []byte {
	r := s.rec
	b = appendMember(b, '{', "format", r.Format)
	b = appendMember(b, ',', "component", r.Component)
	b = appendMember(b, ',', "state", string(r.State))
	b = appendMember(b, ',', "seq", r.Seq)
	b = appendMember(b, ',', "as_of_ts", r.AsOfTS)
	b = appendMember(b, ',', "as_of_mono", r.AsOfMono)
	b = appendMember(b, ',', "boot", r.Boot)
	b = appendMember(b, ',', "max_age_ms", r.MaxAgeMs)
	if r.Version != "" {
		b = appendMember(b, ',', "version", r.Version)
	}
	b = appendMember(b, ',', "level", r.Level)
	if r.LevelUntilTS != nil {
		b = appendMember(b, ',', "level_until_ts", *r.LevelUntilTS)
	}
	b = append(b, `,"last_restart":`...)
	b = appendMember(b, '{', "reason", r.LastRestart.Reason)
	b = appendMember(b, ',', "ts", r.LastRestart.TS)
	b = append(b, `},"errors":[`...)
	for i, e := range r.Errors {
		sep := byte('{')
		if i > 0 {
			b = append(b, ',')
		}
		b = appendMember(b, sep, "code", e.Code)
		b = appendMember(b, ',', "since_ts", e.SinceTS)
		b = append(b, '}')
	}
	b = appendValues(append(b, `],"details":`...), s.members)
	if r.DetailsCut {
		b = appendMember(b, ',', "details_cut", true)
	}
	return append(b, '}')
}
