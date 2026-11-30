package config

import (
	"slices"
	"strings"

	"nmb/internal/config/ini"
	"nmb/internal/config/migrate"
	"nmb/internal/config/schema"
	"nmb/internal/config/value"
)

// Issue is one finding of a load or a save (F-04a 3.9.1): the key ("section.key", or the
// section alone, or ""), the code, the 1-based line (0: none) and the code's severity. It never
// holds a value.
type Issue struct {
	Key      string
	Code     string
	Line     int
	Severity string
	Details  map[string]any
}

// Codes of the loader beside the reader's and the value checks' (spec/config/codes.json).
const (
	codeUnknownKey     = "unknown_key"
	codeUnknownSection = "unknown_section"
)

// Origin says who wrote the file (migrate.Origin): the user agent rule of F-04a 3.5.8 differs.
type Origin = migrate.Origin

// The origins.
const (
	OriginPython = migrate.OriginPython
	OriginNative = migrate.OriginNative
)

// Values is the effective value of every active key in canonical text; a key without a value
// (a generated key not yet made, F-04a 3.5.27) is absent, never "" or 0 (honest data).
type Values map[string]string

// loaded is the result of reading one file text.
type loaded struct {
	values           Values
	issues           []Issue
	doc              *ini.Doc
	userAgentIgnored string // the status field user_agent_mode_ignored
	// contractUnconfirmed: the [isp] example placeholders are unchanged and unanswered (3.11)
	contractUnconfirmed bool
}

// severity is the code's severity from the table; an unknown code counts as an error.
func severity(tab *schema.Table, code string) string {
	if c, ok := tab.Code(code); ok {
		return c.Severity
	}
	return "error"
}

func (l *loaded) add(tab *schema.Table, key, code string, line int, details map[string]any) {
	l.issues = append(l.issues, Issue{Key: key, Code: code, Line: line, Severity: severity(tab, code), Details: details})
}

// load types every key of text (F-04a 3.4.1): an invalid value gives the default and one issue,
// the file text stays; unknown names are reported; aliases, removed and compat-ignored keys are
// read as F-04a 3.11.2-3.11.3 say; the reader never fails and nothing is written.
func load(tab *schema.Table, text []byte, origin Origin) *loaded {
	l := &loaded{values: defaults(tab, false), doc: ini.Parse(text)}
	for _, is := range l.doc.Issues() {
		key := is.Section
		if is.Key != "" {
			key += "." + is.Key
		}
		l.add(tab, key, is.Code, is.Line, nil)
	}
	raw, lines := l.known(tab)
	report := migrate.ClassifyKeys(tab, raw)
	for _, k := range tab.Keys() {
		if k.Status != schema.StatusActive || k.Name == migrate.KeyUserAgent {
			continue
		}
		text, ok := report.Effective(raw, k.Name)
		if !ok {
			if k.DefaultRule == defaultGenerated {
				l.add(tab, k.Name, codeGeneratedMissing, 0, nil) // its feature stays off (3.5.27)
			}
			continue
		}
		line := lines[k.Name]
		if alias, used := report.AliasUsed[k.Name]; used {
			line = lines[alias]
		}
		l.typed(tab, k, text, line)
	}
	l.userAgent(tab, raw, lines[migrate.KeyUserAgent], origin)
	slices.SortStableFunc(l.issues, func(a, b Issue) int { return a.Line - b.Line })
	return l
}

// known collects the texts and lines of the keys the table knows, and reports unknown names.
func (l *loaded) known(tab *schema.Table) (migrate.Values, map[string]int) {
	raw, lines := migrate.Values{}, map[string]int{}
	for _, sec := range l.doc.Sections() {
		if _, ok := tab.Section(sec); !ok {
			l.add(tab, sec, codeUnknownSection, firstLine(l.doc, sec), nil)
			continue
		}
		for _, o := range l.doc.Options(sec) {
			name := o.Section + "." + o.Key
			if _, ok := tab.Lookup(name); !ok {
				l.add(tab, name, codeUnknownKey, o.Line, nil)
				continue
			}
			raw[name], lines[name] = o.Value, o.Line
		}
	}
	return raw, lines
}

// typed checks one value; an invalid one keeps the default.
func (l *loaded) typed(tab *schema.Table, k schema.Key, text string, line int) {
	if strings.TrimSpace(text) == KeepMark {
		l.add(tab, k.Name, codeKeepMark, line, nil) // the mark is never a value (F-04a 3.6)
		return
	}
	r := value.Check(k, text)
	if k.DefaultRule == defaultGenerated && text == "" {
		l.add(tab, k.Name, codeGeneratedMissing, line, nil) // a generated key left empty (3.5.27)
		return
	}
	if !r.OK && k.Type == "cron" {
		if c := migrate.DefaultScheduleWords().ConvertSchedule(text); c.Converted {
			l.values[k.Name] = c.New // read as the cron text Python ran; the migration save writes it
			l.add(tab, k.Name, migrate.ScheduleNotice(k.Name, c, k.Default).Code, line, nil)
			return
		}
	}
	for _, p := range r.Problems {
		l.add(tab, k.Name, p.Code, line, p.Details)
	}
	if r.OK {
		l.values[k.Name] = r.Text
	}
}

// userAgent applies F-04a 3.5.8: the custom agent counts only as the rule says.
func (l *loaded) userAgent(tab *schema.Table, raw migrate.Values, line int, origin Origin) {
	if v, ok := raw.Get(migrate.KeyUserAgent); ok && strings.TrimSpace(v) == KeepMark {
		l.add(tab, migrate.KeyUserAgent, codeKeepMark, line, nil) // the mark is never a value (3.6)
		delete(raw, migrate.KeyUserAgent)
	}
	r := migrate.ResolveUserAgent(raw, origin, value.ValidUserAgent)
	l.userAgentIgnored = r.ModeIgnored
	for _, code := range r.Issues {
		l.add(tab, migrate.KeyUserAgent, code, line, nil)
	}
	l.values[migrate.KeyUserAgent] = r.Custom
}

// defaults are the effective values of a missing file, or of an unreadable one (failsafe).
func defaults(tab *schema.Table, failsafe bool) Values {
	v := Values{}
	for _, k := range tab.Keys() {
		if k.Status != schema.StatusActive {
			continue
		}
		get := k.Effective
		if failsafe {
			get = k.FailsafeValue
		}
		if d, ok := get(); ok {
			v[k.Name] = d
		}
	}
	return v
}

func firstLine(d *ini.Doc, section string) int {
	line := 0
	for _, o := range d.Options(section) {
		if line == 0 || o.Line < line {
			line = o.Line
		}
	}
	return line
}
