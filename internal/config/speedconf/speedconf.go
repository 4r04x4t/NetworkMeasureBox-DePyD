// Package speedconf is CFG-min of package SPD-1 (brief SPD-1 R5-R7, D4): a read-only reader of
// the speed keys of nmb.conf ([iperf], the interval and limit keys of [speedtest], [data_cap]),
// each typed by its row of internal/config/schema. It is a subset of C-01's reader (F-04a 3.1-3.4)
// for the router until C-01 is built: it never writes, creates or locks anything, and it reads
// no other key.
package speedconf

import (
	"errors"
	"io"
	"slices"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/statefile"
)

// State says where the values came from (F-04a 3.4.2).
type State string

// The states.
const (
	StateOK         State = "ok"         // the file was read
	StateMissing    State = "missing"    // no file (or no folder): every default
	StateUnreadable State = "unreadable" // the file is there but refused: defaults with the failsafe values
)

// Issue codes of the reader (F-04a 3.9.1); a value's own codes are those of types.go.
const (
	CodeLineTooLong        = "line_too_long"
	CodeEncoding           = "encoding"
	CodeIgnoredLine        = "ignored_line"
	CodeHeaderTrailingText = "header_trailing_text"
	CodeDuplicateKey       = "duplicate_key"
	CodeMultiline          = "multiline"
	CodeUnknownKey         = "unknown_key"
	CodeItemDropped        = "item_dropped"
	// CodeSectionName: a header names one of this reader's sections in another case or with
	// spaces inside the brackets; the dialect reads it as another section (Settings.Lost only).
	CodeSectionName = "section_name"
)

// Issue is one finding of a read: where, and its code. It never carries the value.
type Issue struct {
	Section string `json:"section"`
	Key     string `json:"key,omitempty"`
	Line    int    `json:"line,omitempty"`
	Code    string `json:"code"`
}

// Iperf is the [iperf] keys this reader takes (schedule_cron is the runner's, not read here).
type Iperf struct {
	Enabled, AutomatedEnabled, Reverse, Bidir, ServerEnabled bool
	TargetHost                                               string // "" = not set
	TargetPort, ServerPort, Duration, Parallel               int64
	Protocol                                                 schema.IperfProtocol
	AutoDirection                                            schema.IperfAutoDirection
	ExtraServers                                             []string
}

// Speedtest is the interval and limit keys of [speedtest].
type Speedtest struct {
	Iperf3IntervalMin, OoklaIntervalMin, CloudflareIntervalMin, FastcomIntervalMin, RTRIntervalMin int64
	DailyDataLimitMB                                                                               float64 // 0 = none
	// The schedule's keys (package M-04b): the mode, the quiet window and the jitter in percent
	// of the interval.
	ScheduleMode      schema.SpeedtestScheduleMode
	ScheduleQuiet     Window
	ScheduleJitterPct int64
	// The engines of a scheduled run (package M-17): one engine or "all", and the engines of
	// "all" in the order written.
	AutomatedEngine schema.SpeedtestAutomatedEngine
	MixedEngines    []string
	LibreSpeed      LibreSpeed
}

// DataCap is every key of [data_cap].
type DataCap struct {
	Period                                                schema.DataCapPeriod
	ResetDay                                              int64
	WiredMB, WifiMB, USBMB, LAGMB                         schema.OptInt // not Set = no number
	DecisionWired, DecisionWifi, DecisionUSB, DecisionLAG string        // "", "cap" or "unlimited"
	ByType                                                map[string]int64
}

// ISP is the key of [isp] this reader takes (package M-04a): the declared line type, "" when not
// declared.
type ISP struct {
	ConnectionType string
}

// Web is the keys of [web] this reader takes. Enabled (package RT-WEB-1 round 2): whether the
// owner asked for the router's web port. It is true only when the file itself sets enabled to a
// true word: the schema's default (true) is the full build's, and the router keeps the port
// closed by default (owner, 2026-11-28). A missing, unreadable or invalid value is false (fail
// closed). Asking is not opening: the daemon also needs a login (routerd.WebDeps.Login).
//
// Actions (package RT-WEB-2, brief D1) is root's switch for what the page may do: ActionsOff,
// ActionsTest (start and stop tests) or ActionsAll (also the eight speed settings). It is read
// from root's file only. Without the key it is ActionsAll (owner question Q1, the brief's
// default); another word than the three is off, and ActionsBad says so. While Enabled is false,
// or the file was not read, it is off.
type Web struct {
	Enabled    bool
	Actions    string
	ActionsBad bool
}

// The keys of Web (spec/config/keys.json web.enabled, type bool; web.actions has no row yet:
// brief RT-WEB-2 section 9, item 3).
const (
	webSection = "web"
	webKey     = "enabled"
	actionsKey = "actions"
)

// The words of [web] actions.
const (
	ActionsOff  = "off"
	ActionsTest = "test"
	ActionsAll  = "all"
)

// ActionWords are the three words of [web] actions.
func ActionWords() []string { return []string{ActionsOff, ActionsTest, ActionsAll} }

// Telegram is what this reader takes of [telegram] (package RT-BOT-1, brief D2): whether the
// owner switched the router's bot on. As Web.Enabled it is true only when the file itself sets
// enabled to a true word (the schema's default is false; a missing, unreadable or invalid value
// is false). The token and the chat ids are not settings of this file on the router (nmbd's
// user reads it): SecretKeys says that the file names token or allowed_chat_ids all the same,
// so that the bot can warn; their values are never kept by this reader.
type Telegram struct {
	Enabled    bool
	SecretKeys bool
}

// The keys of [telegram] this reader looks at (spec/config/keys.json telegram.enabled, type
// bool; telegram.token and telegram.allowed_chat_ids by name only).
const (
	telegramSection = "telegram"
	telegramKey     = webKey
)

// aloneSection: a section of which the key enabled alone is kept.
func aloneSection(section string) bool {
	return section == webSection || section == telegramSection
}

// telegramSecretKey: a key of [telegram] whose value belongs in the bot's root-only file.
func telegramSecretKey(key string) bool { return key == "token" || key == "allowed_chat_ids" }

// keptAlone: a key the dialect keeps of a section that is not one of the speed sections: of
// [web] enabled and actions, of [telegram] enabled.
func keptAlone(section, key string) bool {
	if section == webSection {
		return key == webKey || key == actionsKey
	}
	return section == telegramSection && key == telegramKey
}

// Settings is one read.
type Settings struct {
	State State
	// Reason is the statefile reason of an unreadable file ("" otherwise).
	Reason    string
	Iperf     Iperf
	Speedtest Speedtest
	DataCap   DataCap
	ISP       ISP
	Web       Web
	Telegram  Telegram
	// Override is what became of the web page's own values (overlay.go); its State is "" when no
	// overlay was asked for (Read).
	Override Override
	Issues   []Issue
	// Lost is the first line anywhere in the file that the dialect dropped (too long, not UTF-8,
	// no delimiter, a broken header, an option before the first header), a header of one of this
	// reader's sections in another spelling, or such a header swallowed as a continued value;
	// nil: none. What such a line was meant to set is not known: the values of this read may be
	// defaults the owner did not mean (package M-04b round 2). Its Key is always "".
	Lost *Issue
	// Sum is the FNV-1a hash of the file's bytes as read (0 without a readable file): two reads
	// with the same State, Reason and Sum read the same file.
	Sum uint64
}

// Source says where the file is: the folder's path (from the profile's path constant) and the
// user that must own the folder and the file (root: the file is edited by SSH as root). The
// file's name is FileName; only this package names it (spec/files/openers.json).
type Source struct {
	Folder string
	Owner  uint32
}

// FileName is the settings file's name (F-04a 3.1; spec/files/openers.json lists this package as
// a reader).
const FileName = "nmb.conf"

// connectionTypes is the key whose words name the members of by_type.
const connectionTypes = "isp.connection_type"

// maxFileBytes: a larger file is unreadable (F-04a 3.1).
const maxFileBytes = 1 << 20

// Read reads the speed keys. It never fails: what cannot be read gives the defaults and says so.
// The file is read as a stream (round 2, F7): its bytes are never held whole.
func Read(src Source) Settings { return read(src, newKeyTable()) }

func read(src Source, table keyTable) Settings {
	f, state, reason := openConf(src)
	if f == nil {
		return decode(nil, state, reason, table)
	}
	defer func() { _ = f.Close() }()
	doc, err := parse(io.LimitReader(f, maxFileBytes+1), wantedSections())
	switch {
	case errors.Is(err, errTooBig):
		return decode(nil, StateUnreadable, string(statefile.ReasonOversized), table)
	case err != nil:
		return decode(nil, StateUnreadable, string(statefile.ReasonIO), table)
	}
	return decode(doc, StateOK, "", table)
}

// CodeNoRow marks a key of this reader that the schema lacks or whose default does not parse: a
// build fault the tests catch; the key keeps its zero value.
const CodeNoRow = "no_schema_row"

// decode types the wanted keys of data over the defaults (or the failsafe values).
func decode(doc *document, state State, reason string, table keyTable) Settings {
	s := Settings{State: state, Reason: reason, Web: Web{Actions: ActionsOff}}
	var types []string
	if k, ok := table.Lookup(connectionTypes); ok {
		types = k.Allowed
	}
	fields := fieldTable(types)
	for _, f := range fields {
		k, ok := table.Lookup(f.name)
		text, _ := k.Effective()
		if state == StateUnreadable {
			text, _ = k.FailsafeValue()
		}
		if !ok {
			s.Issues = append(s.Issues, Issue{Section: f.name, Code: CodeNoRow})
			continue
		}
		if _, err := f.apply(&s, text, k); err != nil {
			s.Issues = append(s.Issues, Issue{Section: k.Section, Key: k.Key, Code: CodeNoRow})
		}
	}
	if state != StateOK || doc == nil {
		return s
	}
	s.Lost, s.Sum = doc.lost, doc.sum
	s.Issues = append(s.Issues, doc.issues...)
	s.Issues = append(s.Issues, applyWeb(&s, doc)...)
	s.Issues = append(s.Issues, applyTelegram(&s, doc)...)
	s.Issues = append(s.Issues, applyDocument(&s, doc, fields, table)...)
	return s
}

// applyWeb sets Web from the file only; no default of the schema is applied (see Web). The keys'
// rows are not linked (the router build's size): enabled is a bool word, as the schema's type
// says, actions one of ActionWords. The [web] entry is taken out of doc, so the speed keys' pass
// never sees it.
func applyWeb(s *Settings, doc *document) []Issue {
	e, act := doc.keys[webSection][webKey], doc.keys[webSection][actionsKey]
	delete(doc.keys, webSection)
	var issues []Issue
	if e != nil {
		f := boolField(webSection+"."+webKey, func(s *Settings) *bool { return &s.Web.Enabled })
		issues = setValue(s, f, schema.Key{Section: webSection, Key: webKey}, e)
	}
	switch {
	case !s.Web.Enabled:
	case act == nil:
		s.Web.Actions = ActionsAll
	case !act.multiline && (strings.EqualFold(act.value, ActionsAll) || strings.EqualFold(act.value, ActionsTest) || strings.EqualFold(act.value, ActionsOff)):
		s.Web.Actions = strings.ToLower(act.value)
	default:
		s.Web.ActionsBad = true
		issues = append(issues, Issue{Section: webSection, Key: actionsKey, Line: act.line, Code: string(codeEnum)})
	}
	return issues
}

// applyTelegram sets Telegram from the file only, as applyWeb does for Web.
func applyTelegram(s *Settings, doc *document) []Issue {
	s.Telegram.SecretKeys = doc.telegramSecret
	e := doc.keys[telegramSection][telegramKey]
	delete(doc.keys, telegramSection)
	if e == nil {
		return nil
	}
	f := boolField(telegramSection+"."+telegramKey, func(s *Settings) *bool { return &s.Telegram.Enabled })
	return setValue(s, f, schema.Key{Section: telegramSection, Key: telegramKey}, e)
}

// applyDocument sets every wanted key the file has, and reports the keys it does not take.
func applyDocument(s *Settings, doc *document, fields []field, table keyTable) []Issue {
	var issues []Issue
	for _, section := range sortedKeys(doc.keys) {
		keys := doc.keys[section]
		for _, key := range sortedKeys(keys) {
			issues = append(issues, applyKey(s, section, key, keys[key], fields, table)...)
		}
	}
	return issues
}

// applyKey sets one key of the file: one of this reader's, a known key of another reader (C-01,
// M-04: left alone), or an unknown key (reported).
func applyKey(s *Settings, section, key string, e *entry, fields []field, table keyTable) []Issue {
	name := section + "." + key
	k, own := table.Lookup(name)
	i := slices.IndexFunc(fields, func(f field) bool { return f.name == name })
	switch {
	case i >= 0 && own:
		issues := setValue(s, fields[i], k, e)
		if at := slices.Index(webNames(), name); at >= 0 && len(issues) == 0 {
			s.Override.File |= 1 << at
		}
		return issues
	case !table.Known(name):
		return []Issue{{Section: section, Key: key, Line: e.line, Code: CodeUnknownKey}}
	}
	return nil
}

// setValue checks one value; an invalid one keeps the default and is reported with its code.
func setValue(s *Settings, f field, k schema.Key, e *entry) []Issue {
	at := Issue{Section: k.Section, Key: k.Key, Line: e.line}
	switch {
	case e.multiline:
		at.Code = CodeMultiline
		return []Issue{at}
	case !noControl(e.value):
		at.Code = string(codeType)
		return []Issue{at}
	}
	dropped, err := f.apply(s, e.value, k)
	if err != nil {
		at.Code = codeOf(err)
		return []Issue{at}
	}
	if dropped > 0 {
		return []Issue{{Section: k.Section, Key: k.Key, Line: e.line, Code: CodeItemDropped}} // one per key
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
