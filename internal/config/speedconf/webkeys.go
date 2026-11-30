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

// WebLimits are the limits of the build's engine and network code that narrow the web's ranges.
type WebLimits struct {
	// MaxDuration (seconds) and MaxStreams are the engine's: a larger value in the settings would
	// make it refuse every test.
	MaxDuration, MaxStreams int64
	// Names: the build resolves server names; without it only an IP literal is taken.
	Names bool
}

// The web's own refusal codes of a value, beside those of types.go.
const (
	codeNameNotResolved errCode = "name_not_resolved" // a name, and this build resolves none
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
	webMaxDailyMB  = 1e8
	directionField = "direction"
)

// webRow is one row: the form's field, the key, the web's check (it returns the canonical text)
// and how the effective value is read back.
type webRow struct {
	form, name string
	check      func(text string, k schema.Key) (string, error)
	get        func(s *Settings) string
	// lo and hi are the range shown to the page (hi 0: no range)
	lo, hi float64
	// what the table keeps of the schema: the row, the typed setter, and whether the value is
	// personal data (the schema's class)
	row      schema.Key
	apply    func(s *Settings, text string, k schema.Key) (int, error)
	personal bool
}

// webNames are the keys of the table, in its order (the bit positions of Override.File and Web).
func webNames() []string {
	return []string{"iperf.target_host", "iperf.target_port", "iperf.duration", "iperf.parallel", "iperf.auto_direction",
		"iperf.automated_enabled", "speedtest.iperf3_interval_min", "speedtest.daily_data_limit_mb"}
}

// webRows is the table of brief D3, in the order of webNames.
func webRows(lim WebLimits) []webRow {
	num := func(n int64) string { return strconv.FormatInt(n, 10) }
	names := webNames()
	return []webRow{
		{form: "server", name: names[0], check: webHost(lim.Names), get: func(s *Settings) string { return s.Iperf.TargetHost }},
		{form: "port", name: names[1], check: webInt(1, 65535), lo: 1, hi: 65535, get: func(s *Settings) string { return num(s.Iperf.TargetPort) }},
		{form: "duration", name: names[2], check: webInt(webMinDuration, lim.MaxDuration), lo: webMinDuration, hi: float64(lim.MaxDuration),
			get: func(s *Settings) string { return num(s.Iperf.Duration) }},
		{form: "streams", name: names[3], check: webInt(1, lim.MaxStreams), lo: 1, hi: float64(lim.MaxStreams),
			get: func(s *Settings) string { return num(s.Iperf.Parallel) }},
		{form: directionField, name: names[4], check: parseEnum, get: func(s *Settings) string { return string(s.Iperf.AutoDirection) }},
		{form: "schedule", name: names[5], check: webBool, get: func(s *Settings) string { return strconv.FormatBool(s.Iperf.AutomatedEnabled) }},
		{form: "interval", name: names[6], check: webInt(webMinInterval, webMaxInterval), lo: webMinInterval, hi: webMaxInterval,
			get: func(s *Settings) string { return num(s.Speedtest.Iperf3IntervalMin) }},
		{form: "daily_cap", name: names[7], check: webFloat, hi: webMaxDailyMB,
			get: func(s *Settings) string { return floatText(s.Speedtest.DailyDataLimitMB) }},
	}
}

func floatText(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

func webInt(lo, hi int64) func(string, schema.Key) (string, error) {
	return func(text string, k schema.Key) (string, error) {
		n, err := parseInt(text, k)
		if err != nil {
			return "", err
		}
		if n < lo || n > hi {
			return "", codeRange
		}
		return strconv.FormatInt(n, 10), nil
	}
}

func webBool(text string, _ schema.Key) (string, error) {
	v, err := parseBool(text)
	return strconv.FormatBool(v), err
}

func webFloat(text string, k schema.Key) (string, error) {
	f, err := parseFloat(text, k)
	if err != nil {
		return "", err
	}
	if f < 0 || f > webMaxDailyMB {
		return "", codeRange
	}
	return floatText(f), nil
}

// webHost: an IP literal without a zone that a test may be aimed at; a name only where the build
// resolves names.
func webHost(names bool) func(string, schema.Key) (string, error) {
	return func(text string, _ schema.Key) (string, error) {
		ip, err := netip.ParseAddr(text)
		if err != nil {
			h, herr := parseHost(text)
			switch {
			case herr != nil:
				return "", herr
			case !names:
				return "", codeNameNotResolved
			}
			return h, nil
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
	t := &WebTable{}
	for _, r := range webRows(lim) {
		k, ok := table.Lookup(r.name)
		i := slices.IndexFunc(fields, func(f field) bool { return f.name == r.name })
		if !ok || i < 0 {
			return &WebTable{}
		}
		r.row, r.apply, r.personal = k, fields[i].apply, k.Class != "plain"
		t.rows = append(t.rows, r)
	}
	return t
}

// Fields are the form's field names, in the table's order.
func (t *WebTable) Fields() []string {
	out := make([]string, 0, len(t.rows))
	for _, r := range t.rows {
		out = append(out, r.form)
	}
	return out
}

func (t *WebTable) find(match func(webRow) bool) (webRow, int) {
	i := slices.IndexFunc(t.rows, match)
	if i < 0 {
		return webRow{}, -1
	}
	return t.rows[i], i
}

// Check checks one value of the form. It returns the value's canonical text, or the code that
// refuses it ("" when it passes).
func (t *WebTable) Check(form, text string) (canon, code string) {
	r, i := t.find(func(r webRow) bool { return r.form == form })
	if i < 0 {
		return "", CodeUnknownField
	}
	return r.checked(text)
}

// checked runs the three checks of one value.
func (r webRow) checked(text string) (string, string) {
	if !noControl(text) || len(text) > maxHostLen+1 {
		return "", string(codeType)
	}
	canon, err := r.check(text, r.row)
	if err != nil {
		return "", codeOf(err)
	}
	var scratch Settings
	if _, err := r.apply(&scratch, canon, r.row); err != nil {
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
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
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

// View is every field's effective value in s, with its source and range.
func (t *WebTable) View(s *Settings) []WebValue {
	out := make([]WebValue, 0, len(t.rows))
	for i, r := range t.rows {
		v := WebValue{Field: r.form, Value: r.get(s), Source: SourceDefault, Min: r.lo, Max: r.hi, Options: r.row.Allowed, Locked: t.Locked(r.form, s)}
		bit := uint8(1) << i
		if s.Override.Web&bit != 0 {
			v.Source = SourceWeb
		} else if s.Override.File&bit != 0 {
			v.Source = SourceFile
		}
		if r.row.Type == "bool" {
			v.Options = []string{"true", "false"}
		}
		out = append(out, v)
	}
	return out
}

// Locked reports whether root's file fixes the field: the direction while bidir is true (the
// runner then measures both ways at once whatever auto_direction says).
func (t *WebTable) Locked(form string, s *Settings) bool {
	return form == directionField && s.Iperf.Bidir
}

// Personal reports whether the field's value is personal data (the schema's class): its value is
// never written to a log line.
func (t *WebTable) Personal(form string) bool {
	for _, r := range t.rows {
		if r.form == form {
			return r.personal
		}
	}
	return true
}

// Encode writes values (form field to canonical text) as the override file: the nmb.conf
// dialect, the sections and keys in the table's order.
func (t *WebTable) Encode(values map[string]string) []byte {
	var b strings.Builder
	section := ""
	for _, r := range t.rows {
		v, ok := values[r.form]
		if !ok {
			continue
		}
		if r.row.Section != section {
			section = r.row.Section
			b.WriteString("[" + section + "]\n")
		}
		b.WriteString(r.row.Key + " = " + v + "\n")
	}
	return []byte(b.String())
}
