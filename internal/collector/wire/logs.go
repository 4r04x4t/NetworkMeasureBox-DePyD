package wire

import "unicode/utf8"

// The log and audit intake of native boxes (brief S-13 section 7, accepted as B-1 on
// 2026-12-05; spec/api/collector-logs.json). A Python box never sends this body; it is
// decoded by the same scanner as protocol 1 and under the same rules (no encoding/json, linear
// time, nothing of the body in an answer).

// PathLogs is the route of the intake.
const PathLogs = "/api/logs"

// Limits of a logs body (brief 7.1, 7.3 †).
const (
	MaxLogsBody   = 1 << 20
	MaxLogLines   = 500
	MaxLogLine    = 16_384 // spec/log/limits.json line_bytes
	ChainIDLen    = 32     // the audit chain id: 128 random bits as lower-case hex (F-04c 3.8.2, B-1)
	AuditHashLen  = 64
	logLevelBytes = 16
	logCompBytes  = 32
)

// The two kinds of a logs body.
const (
	LogKindLog   = "log"
	LogKindAudit = "audit"
)

var logKinds = []string{LogKindLog, LogKindAudit}

// LogKinds are the kinds a logs body may name (a copy).
func LogKinds() []string { return append([]string(nil), logKinds...) }

// The members of the body, by index.
const (
	lgProtocol = iota
	lgBoxUID
	lgShare
	lgKind
	lgChain
	lgFirstSeq
	lgDropped
	lgLines
	numLogsFields
)

func logsFields() []field {
	return []field{
		lgProtocol: {name: "protocol", typ: tInt, min: 1, max: 1, whole: true},
		lgBoxUID:   fOther("box_uid", tUID),
		lgShare:    fFlag("share_diagnostics", 0),
		lgKind:     fCode("kind", logKinds),
		lgChain:    fText("chain", ChainIDLen+1),
		lgFirstSeq: {name: "first_seq", typ: tInt, min: 1, max: maxID, whole: true},
		lgDropped:  {name: "dropped", typ: tInt, min: 0, max: maxID, whole: true},
		lgLines:    fOther("lines", tList),
	}
}

// The members of one line the server reads (brief 7.2); everything else is skipped unread.
const (
	lnSeq = iota
	lnPrev
	lnHash
	lnLevel
	lnComp
	numLineFields
)

func lineFields() []field {
	return []field{
		lnSeq:   {name: "seq", typ: tInt, min: 1, max: maxID, whole: true},
		lnPrev:  fText("prev", AuditHashLen+1),
		lnHash:  fText("hash", AuditHashLen+1),
		lnLevel: fText("level", logLevelBytes),
		lnComp:  fText("comp", logCompBytes),
	}
}

// LineMeta is what the server reads of one line: the chain members of an audit record, the
// level and component of a log line for the page's filters. Absent is "".
type LineMeta struct {
	Seq         int64 // 0: absent
	Prev, Hash  string
	Level, Comp string
}

// Logs is a decoded logs body. The lines are the decoded strings, byte for byte as the box
// wrote them.
type Logs struct {
	sc       scanner
	BoxUID   string
	Shared   bool
	Kind     string
	Chain    string // "" for a log body
	FirstSeq int64
	Dropped  int64
	buf      []byte
	ends     []int
	meta     []LineMeta
	vals     [numLogsFields]Value
	tmp      [2*(AuditHashLen+1) + logLevelBytes + logCompBytes]byte
}

// Lines is the number of lines.
func (l *Logs) Lines() int { return len(l.ends) }

// Line is line i; it points into the decoder and is valid until the next body.
func (l *Logs) Line(i int) []byte {
	start := 0
	if i > 0 {
		start = l.ends[i-1]
	}
	return l.buf[start:l.ends[i]]
}

// Meta is what was read of line i.
func (l *Logs) Meta(i int) LineMeta { return l.meta[i] }

// LastSeq is the seq of the body's last line.
func (l *Logs) LastSeq() int64 { return l.FirstSeq + int64(len(l.ends)) - 1 }

// ParseLogs decodes a whole logs body. The refusal order: framing and grammar (the protocol 1
// refusals), box_uid, the members' shape, each line (invalid_line), then consent (not_shared).
func ParseLogs(data []byte) (*Logs, Refusal) {
	l := &Logs{}
	if r := l.parse(data); r != RefNone {
		return nil, r
	}
	return l, RefNone
}

func (l *Logs) parse(data []byte) Refusal {
	switch {
	case len(data) == 0:
		return RefEmptyBody
	case len(data) > MaxLogsBody:
		return RefBodyTooLarge
	case !utf8.Valid(data):
		return RefInvalidJSON // a line's bytes must arrive unchanged, so none is ever replaced
	}
	l.sc.b = data
	l.buf = make([]byte, 0, len(data))
	l.sc.ws()
	if l.sc.peek() != '{' {
		return l.notAnObject()
	}
	if r := l.top(); r != RefNone {
		return r
	}
	l.sc.ws()
	if l.sc.i != len(data) {
		return RefInvalidJSON
	}
	if r := l.head(); r != RefNone {
		return r
	}
	if r := l.checkLines(); r != RefNone {
		return r
	}
	if !l.Shared {
		return RefNotShared
	}
	return RefNone
}

func (l *Logs) notAnObject() Refusal {
	if r := l.sc.skip(1, skipDepth); r != RefNone {
		return r
	}
	l.sc.ws()
	if l.sc.i != len(l.sc.b) {
		return RefInvalidJSON
	}
	return RefNotObject
}

// top reads the body object member by member.
func (l *Logs) top() Refusal {
	tab := logsFields()
	var o objState
	if r := l.sc.open(&o, 1); r != RefNone {
		return r
	}
	for {
		done, r := l.sc.member(&o)
		if done || r != RefNone {
			return r
		}
		if r := l.member(tab, &o); r != RefNone {
			return r
		}
	}
}

func (l *Logs) member(tab []field, o *objState) Refusal {
	idx := lookup(tab, l.sc.name[:l.sc.nameLen])
	if idx < 0 {
		return l.sc.unknown(o, skipDepth)
	}
	if r := o.mark(idx); r != RefNone {
		return r
	}
	switch idx {
	case lgBoxUID:
		return l.boxUID()
	case lgShare:
		return l.share()
	case lgLines:
		return l.lines()
	}
	v, _, _, r := l.sc.value(&tab[idx], 1, l.tmp[:0])
	if v.Kind == Text {
		l.vals[idx] = Value{Kind: Text, B: []byte(string(v.B))}
	} else {
		l.vals[idx] = v
	}
	return r
}

func (l *Logs) boxUID() Refusal {
	if l.sc.peek() != '"' {
		return l.sc.skip(2, skipDepth)
	}
	var uid [maxUIDBytes + 1]byte
	out := textOut{dst: uid[:0], left: len(uid)}
	if r := l.sc.str(&out); r != RefNone {
		return r
	}
	if !out.cut && BoxUIDValid(out.dst) {
		l.BoxUID = string(out.dst)
	}
	return RefNone
}

// share: only the JSON value true is consent (rule value.flag).
func (l *Logs) share() Refusal {
	if l.sc.peek() == 't' {
		r := l.sc.word("true")
		l.Shared = r == RefNone
		return r
	}
	return l.sc.skip(2, skipDepth)
}

// lines reads the list of strings into buf; anything but a string in it is a wrong shape.
func (l *Logs) lines() Refusal {
	if l.sc.peek() != '[' {
		if r := l.sc.skip(2, skipDepth); r != RefNone {
			return r
		}
		return RefShape
	}
	l.sc.i++
	more := false
	for {
		done, r := l.sc.element(&more)
		if done || r != RefNone {
			return r
		}
		if len(l.ends) == MaxLogLines {
			return RefTooManyRows
		}
		if l.sc.peek() != '"' {
			if r := l.sc.skip(3, skipDepth); r != RefNone {
				return r
			}
			return RefShape
		}
		start := len(l.buf)
		out := textOut{dst: l.buf, left: MaxLogLine}
		if r := l.sc.str(&out); r != RefNone {
			return r
		}
		if out.cut || len(out.dst) == start {
			return RefBadLine
		}
		l.buf = out.dst
		l.ends = append(l.ends, len(l.buf))
	}
}

// head checks the body's members after the scan.
func (l *Logs) head() Refusal {
	v := &l.vals
	switch {
	case v[lgProtocol].Kind != Int:
		return RefProtocol
	case l.BoxUID == "":
		return RefBoxUID
	case v[lgKind].Kind != Text || v[lgFirstSeq].Kind != Int || len(l.ends) == 0:
		return RefShape
	}
	l.Kind, l.FirstSeq = string(v[lgKind].B), v[lgFirstSeq].I
	if v[lgDropped].Kind == Int {
		l.Dropped = v[lgDropped].I
	}
	if l.LastSeq() > maxID {
		return RefShape
	}
	if l.Kind == LogKindAudit {
		if v[lgChain].Kind != Text || !ChainIDValid(v[lgChain].B) {
			return RefShape
		}
		l.Chain = string(v[lgChain].B)
	}
	return RefNone
}

// checkLines checks each line: one JSON object on one line within the scanner's rules, and for
// an audit record the chain members with seq in its place.
func (l *Logs) checkLines() Refusal {
	l.meta = make([]LineMeta, len(l.ends))
	body := l.sc.b
	defer func() { l.sc.b = body }()
	for i := range l.ends {
		m, ok := l.readLine(l.Line(i))
		audit := l.Kind == LogKindAudit
		if !ok || audit && (m.Seq != l.FirstSeq+int64(i) || !hexOf(m.Prev, AuditHashLen) || !hexOf(m.Hash, AuditHashLen)) {
			return RefBadLine
		}
		l.meta[i] = m
	}
	return RefNone
}

// readLine runs the scanner over one line and reads its few members.
func (l *Logs) readLine(line []byte) (LineMeta, bool) {
	for _, c := range line {
		if c < 0x20 { // a stored line is one line of a .jsonl file
			return LineMeta{}, false
		}
	}
	l.sc.b, l.sc.i = line, 0
	if l.sc.peek() != '{' {
		return LineMeta{}, false
	}
	var vals [numLineFields]Value
	if _, r := l.sc.object(lineFields(), 1, vals[:], l.tmp[:0], nil); r != RefNone {
		return LineMeta{}, false
	}
	l.sc.ws()
	if l.sc.i != len(line) || nonFinite(line) {
		return LineMeta{}, false
	}
	m := LineMeta{Prev: textOf(vals[lnPrev]), Hash: textOf(vals[lnHash]), Level: textOf(vals[lnLevel]),
		Comp: textOf(vals[lnComp])}
	if vals[lnSeq].Kind == Int {
		m.Seq = vals[lnSeq].I
	}
	return m, true
}

// nonFinite reports a NaN, Infinity or -Infinity token in a line the scanner took (it takes
// them from a Python box's body; a log line is strict JSON). Outside strings only these tokens
// hold an 'N' or an 'I'.
func nonFinite(line []byte) bool {
	in := false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case in && c == '\\':
			i++
		case c == '"':
			in = !in
		case !in && (c == 'N' || c == 'I'):
			return true
		}
	}
	return false
}

func textOf(v Value) string {
	if v.Kind != Text {
		return ""
	}
	return string(v.B)
}

// ChainIDValid reports whether b is exactly ChainIDLen lower-case hex digits.
func ChainIDValid(b []byte) bool { return hexOf(string(b), ChainIDLen) }

func hexOf(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
