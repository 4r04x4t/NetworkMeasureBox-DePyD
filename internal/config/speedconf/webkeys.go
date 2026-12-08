package speedconf

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"nmb/internal/config/schema"
)

// The speed keys the web page may set (package RT-WEB-2, brief D3): one table, each row bound to
// its generated schema row. A value from the web passes three checks: the web's own form and
// range (never wider than the schema's), the engine's limits, and then the same typed check the
// file's value passes. Nothing is clamped: a value outside is refused with a code.

// WebLimits are the limits of the build's engine that narrow the web's ranges: a larger duration
// (seconds) or stream count in the settings would make the engine refuse every test.
//
// A server from the web is an IP literal in every build (fix round 2, finding 13): a name is
// refused name_not_resolved, because a name can resolve to the box itself or to another address
// at every test, and nothing here could check that. A build with a resolver that wants names
// from the page must check the resolved address where it resolves.
type WebLimits struct {
	MaxDuration, MaxStreams int64
	// Engines: the table has the engine switches (mixed_engines, package RTUI2), the router's
	// page. The general build leaves it out: its own settings pages write that key.
	Engines bool
}

// The web's own refusal codes of a value, beside those of types.go.
const (
	codeNameNotResolved errCode = "name_not_resolved" // a name: only an IP literal is taken
	codeAddressRefused  errCode = "address_refused"   // loopback, unspecified, link-local, multicast
	// CodeLockedByFile: root's file fixes what this field would change (bidir = true).
	CodeLockedByFile = "locked_by_file"
	// CodeUnknownField: not a field of the table.
	CodeUnknownField = "unknown_field"
)

// The web's own ranges (brief D3).
const (
	webMinDuration = 3
	webMinInterval = 15 // under 15 minutes is root's to set; the schema's 0 (60 min) is not offered
	webMaxInterval = 10080
	webMaxDailyMB  = 100000000
)

// The kinds of a row's value.
const (
	webKindHost = iota
	webKindInt
	webKindEnum
	webKindBool
	webKindFloat
	// webKindList: words of the row's schema, each once, parted by "," (package RTUI2: the
	// engines of a person's test; the page shows one switch per word it offers)
	webKindList
)

// The rows' places in the table (the bit positions of Override.File and Web).
const (
	webServer = iota
	webPort
	webDuration
	webStreams
	webDirection
	webSchedule
	webInterval
	webDailyCap
	webMixed
	webCount
)

// webSpec is one row as brief D3 writes it: the form's field, the key, the kind of its value and
// the range of a number from the web (hi 0: no range).
type webSpec struct {
	_          [0]func() // not comparable: no equality code is generated for it (the router build's size)
	form, name string
	kind       int
	lo, hi     int64
}

// webSpecs is the table of brief D3, in the order of the places above; the engine's two limits
// are set by newWebTable.
func webSpecs() [webCount]webSpec {
	return [webCount]webSpec{
		webServer:    {form: "server", name: "iperf.target_host", kind: webKindHost},
		webPort:      {form: "port", name: "iperf.target_port", kind: webKindInt, lo: 1, hi: 65535},
		webDuration:  {form: "duration", name: "iperf.duration", kind: webKindInt, lo: webMinDuration},
		webStreams:   {form: "streams", name: "iperf.parallel", kind: webKindInt, lo: 1},
		webDirection: {form: "direction", name: "iperf.auto_direction", kind: webKindEnum},
		webSchedule:  {form: "schedule", name: "iperf.automated_enabled", kind: webKindBool},
		webInterval:  {form: "interval", name: "speedtest.iperf3_interval_min", kind: webKindInt, lo: webMinInterval, hi: webMaxInterval},
		webDailyCap:  {form: "daily_cap", name: "speedtest.daily_data_limit_mb", kind: webKindFloat, hi: webMaxDailyMB},
		webMixed:     {form: "mixed_engines", name: "speedtest.mixed_engines", kind: webKindList},
	}
}

// webPlace is the place of a key in the table, or -1.
func webPlace(name string) int {
	specs := webSpecs()
	for i := range specs {
		if specs[i].name == name {
			return i
		}
	}
	return -1
}

// webRow is a row with what the table keeps of the schema: the row, the typed setter, and
// whether the value is personal data (the schema's class).
type webRow struct {
	webSpec
	row      schema.Key
	apply    func(s *Settings, text string, k schema.Key) (int, error)
	personal bool
}

// webGet is the effective value of the row at place i, as the text its check gives.
func webGet(i int, s *Settings) string {
	var n int64
	switch i {
	case webServer:
		return s.Iperf.TargetHost
	case webDirection:
		return string(s.Iperf.AutoDirection)
	case webSchedule:
		return strconv.FormatBool(s.Iperf.AutomatedEnabled)
	case webDailyCap:
		return floatText(s.Speedtest.DailyDataLimitMB)
	case webMixed:
		return strings.Join(s.Speedtest.MixedEngines, ",")
	case webPort:
		n = s.Iperf.TargetPort
	case webDuration:
		n = s.Iperf.Duration
	case webStreams:
		n = s.Iperf.Parallel
	case webInterval:
		n = s.Speedtest.Iperf3IntervalMin
	}
	return strconv.FormatInt(n, 10)
}

// floatText is the shortest text that gives f back (through AppendFloat, which the build links
// already). A negative zero is written as 0, so a value has one canonical text only (D3).
func floatText(f float64) string {
	if f == 0 {
		f = 0 // true for -0 too; the assignment drops the sign
	}
	return string(strconv.AppendFloat(nil, f, 'g', -1, 64))
}

// check is the web's own check of a value: its canonical text, or the refusal.
func (r *webRow) check(text string) (string, error) {
	switch r.kind {
	case webKindHost:
		return webHost(text)
	case webKindBool:
		v, err := parseBool(text)
		return strconv.FormatBool(v), err
	case webKindFloat:
		f, err := parseFloat(text, r.row)
		if err == nil && (f < 0 || f > float64(r.hi)) {
			err = codeRange
		}
		return floatText(f), err
	case webKindList:
		return webList(text, r.row.Allowed)
	case webKindInt:
		n, err := parseInt(text, r.row)
		if err == nil && (n < r.lo || n > r.hi) {
			err = codeRange
		}
		return strconv.FormatInt(n, 10), err
	}
	return parseEnum(text, r.row)
}

// webHost: an IP literal without a zone that a test may be aimed at. A name is refused, also one
// that names the box itself (localhost): see WebLimits.
func webHost(text string) (string, error) {
	ip, err := netip.ParseAddr(text)
	if err != nil {
		if _, err = parseHost(text); err == nil {
			err = codeNameNotResolved
		}
		return "", err
	}
	ip = ip.Unmap()
	switch {
	case ip.Zone() != "":
		return "", codeType
	case ip.IsLoopback(), ip.IsUnspecified(), ip.IsLinkLocalUnicast(), ip.IsMulticast():
		return "", codeAddressRefused
	}
	return ip.String(), nil
}

// webList: one or more words of allowed, each once, parted by "," and nothing else. Unlike the
// file (whose unknown words are dropped), the page's value is refused whole on a word it cannot
// take, so what the page shows is what is kept.
func webList(text string, allowed []string) (string, error) {
	words := strings.Split(text, ",")
	for i, w := range words {
		if !slices.Contains(allowed, w) {
			return "", codeEnum
		}
		if slices.Contains(words[:i], w) {
			return "", codeEnum
		}
	}
	return text, nil
}

// WebTable is the table with its schema rows; NewWebTable makes it once.
type WebTable struct {
	rows []webRow
}

// NewWebTable binds every row to its schema row and typed setter. A row the schema lacks is a
// build fault (TestWebKeysAreSchemaRows): the table is then empty, so every field is unknown (the
// rows' places are the bits of Override.File and Web, so none may be left out).
func NewWebTable(lim WebLimits) *WebTable { return newWebTable(lim, newKeyTable()) }

func newWebTable(lim WebLimits, table keyTable) *WebTable {
	fields := fieldTable(nil)
	specs := webSpecs()
	specs[webDuration].hi, specs[webStreams].hi = lim.MaxDuration, lim.MaxStreams
	count := webCount
	if !lim.Engines {
		count = webMixed // the last row
	}
	t := &WebTable{rows: make([]webRow, count)}
	for i := range t.rows {
		r, ok := &t.rows[i], false
		r.webSpec = specs[i]
		r.row, ok = table.Lookup(r.name)
		at := slices.IndexFunc(fields, func(f field) bool { return f.name == r.name })
		if !ok || at < 0 {
			return &WebTable{}
		}
		r.apply, r.personal = fields[at].apply, r.row.Class != "plain"
	}
	return t
}

// Fields are the form's field names, in the table's order.
func (t *WebTable) Fields() []string {
	out := make([]string, len(t.rows))
	for i := range t.rows {
		out[i] = t.rows[i].form
	}
	return out
}

// place is the place of a form's field in the table, or -1.
func (t *WebTable) place(form string) int {
	for i := range t.rows {
		if t.rows[i].form == form {
			return i
		}
	}
	return -1
}

// Check checks one value of the form. It returns the value's canonical text, or the code that
// refuses it ("" when it passes).
func (t *WebTable) Check(form, text string) (canon, code string) {
	i := t.place(form)
	if i < 0 {
		return "", CodeUnknownField
	}
	return t.rows[i].checked(text)
}

// checked runs the three checks of one value.
func (r *webRow) checked(text string) (string, string) {
	if !noControl(text) || len(text) > maxHostLen+1 {
		return "", string(codeType)
	}
	canon, err := r.check(text)
	if err == nil {
		var scratch Settings
		_, err = r.apply(&scratch, canon, r.row)
	}
	if err != nil {
		return "", codeOf(err)
	}
	return canon, ""
}

// WebValue is one field as the page shows it.
type WebValue struct {
	Field string `json:"field"`
	// Value is the effective value's text ("" for a server that is not set).
	Value string `json:"value"`
	// Source is where it comes from: file (root's nmb.conf), web (the page's override) or default.
	Source string `json:"source"`
	// Min and Max are the range of a number from the web (no Max: no range; no Min with a Max:
	// from 0); Options the words of a choice.
	Min     int64    `json:"min,omitempty"`
	Max     int64    `json:"max,omitempty"`
	Options []string `json:"options,omitempty"`
	// Locked: root's file fixes this field (bidir = true fixes the direction).
	Locked bool `json:"locked,omitempty"`
}

// The sources of a value.
const (
	SourceFile    = "file"
	SourceWeb     = "web"
	SourceDefault = "default"
)

// View is every field's effective value in s, with its source and range, in the table's order. The
// options are a copy: the rows are static data that no caller may change.
func (t *WebTable) View(s *Settings) []WebValue {
	out := make([]WebValue, len(t.rows))
	for i := range t.rows {
		r, v := &t.rows[i], &out[i]
		v.Field, v.Value, v.Source, v.Min, v.Max, v.Options = r.form, webGet(i, s), SourceDefault, r.lo, r.hi, slices.Clone(r.row.Allowed)
		v.Locked = t.Locked(r.form, s)
		if s.Override.Web>>i&1 != 0 {
			v.Source = SourceWeb
		} else if s.Override.File>>i&1 != 0 {
			v.Source = SourceFile
		}
		if r.kind == webKindBool {
			v.Options = []string{"true", "false"}
		}
	}
	return out
}

// Locked reports whether root's file fixes the field: the direction while bidir is true (the
// runner then measures both ways at once whatever auto_direction says).
func (t *WebTable) Locked(form string, s *Settings) bool {
	return s.Iperf.Bidir && t.place(form) == webDirection
}

// Personal reports whether the field's value is personal data (the schema's class): its value is
// never written to a log line. A field that is not of the table counts as personal.
func (t *WebTable) Personal(form string) bool {
	i := t.place(form)
	return i < 0 || t.rows[i].personal
}

// Encode writes the values of view (a View, changed or not) whose source is the web as the
// override file: the nmb.conf dialect, the sections and keys in the table's order.
//
//go:noinline
func (t *WebTable) Encode(view []WebValue) []byte {
	out, section := "", ""
	for i := range min(len(t.rows), len(view)) {
		k := &t.rows[i].row
		if view[i].Source != SourceWeb {
			continue
		}
		if k.Section != section {
			section = k.Section
			out += "[" + section + "]\n"
		}
		out += k.Key + " = " + view[i].Value + "\n"
	}
	return []byte(out)
}
