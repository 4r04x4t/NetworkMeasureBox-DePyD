package wire

// replacement is U+FFFD as it is stored: no byte of a body grows to more than these three.
const replacement = "\ufffd"

// Ingest is an /api/ingest body that passed the validating pass. The lists are read through the
// iterators; every Value and row they give is valid until the next row is read from this body.
// The body's bytes must not change while the Ingest is in use, and an Ingest must not be copied
// (it points into itself).
type Ingest struct {
	b body

	BoxUID     string
	BoxName    Value // text(80)
	CaseID     Value // text(80)
	AppVersion Value // text(40)
	SentAt     Value // ms; the Python server does not read it
	ISP        [NumISPFields]Value

	ShareDiagnostics   bool // only the JSON value true is consent
	AllowRemoteControl bool

	Diagnostics   DiagState
	DiagnosticsTS int64 // valid for DiagOK and DiagFuture
}

// DiagState says what the body's diagnostics member holds.
type DiagState uint8

// The states of the report. Only DiagOK is stored (brief S-13 5.2).
const (
	DiagAbsent DiagState = iota // no member
	DiagOK                      // a time and a text
	DiagNoTS                    // the time is missing or not usable
	DiagNoText                  // markdown is missing or not a JSON string
	DiagFuture                  // the time is more than FutureMs ahead of the server's clock
)

// SpeedRow is one decoded element of speedtests; Vals[SpID] is always an Int.
type SpeedRow struct{ Vals [NumSpeedFields]Value }

// PingHour is one decoded element of ping_hours; hour and target are always there.
type PingHour struct{ Vals [NumPingFields]Value }

// Event is one decoded element of events; Vals[EvID] is always an Int.
type Event struct{ Vals [NumEventFields]Value }

// Correction is one decoded element of corrections that may be applied: member Field (an index
// of SpeedRow.Vals, never SpID or SpTS) of the box's own row ID gets Value, NULL included.
type Correction struct {
	CID   Value // the box's cursor; the server does not need it
	ID    int64
	Field int
	Value Value
}

// ParseIngest checks a whole /api/ingest body (rules of spec/api/collector.json) and decodes the
// body's own members. A Refusal other than RefNone is the answer to send; nothing was decoded.
func ParseIngest(data []byte, opt Options) (*Ingest, Refusal) {
	in := &Ingest{}
	if r := in.Parse(data, opt); r != RefNone {
		return nil, r
	}
	return in, RefNone
}

// Parse is ParseIngest into an Ingest that is used again, so that a server allocates the
// decoder's state once per decode slot and not once per body. Everything of the body read
// before is cleared first; after a refusal the Ingest holds nothing.
func (in *Ingest) Parse(data []byte, opt Options) Refusal {
	in.clear()
	r := in.parse(data, opt)
	if r != RefNone {
		in.clear()
	}
	return r
}

// clear empties the decoder; only the count of bodies goes on, so that an iterator made for an
// earlier body is known as such.
func (in *Ingest) clear() {
	gen := in.b.gen + 1
	*in = Ingest{}
	in.b.gen = gen
}

func (in *Ingest) parse(data []byte, opt Options) Refusal {
	b := &in.b
	if r := b.parse(data, ingestFields, opt); r != RefNone {
		return r
	}
	if b.has(inProtocol) && b.head[inProtocol].Kind != Int {
		return RefProtocol
	}
	if !b.uidOK {
		return RefBoxUID
	}
	in.BoxUID = string(b.uid[:b.uidLen])
	in.BoxName, in.CaseID = b.head[inBoxName], b.head[inCaseID]
	in.AppVersion, in.SentAt = b.head[inAppVersion], b.head[inSentAt]
	in.ISP = b.isp
	in.ShareDiagnostics, in.AllowRemoteControl = b.flags[flagShare], b.flags[flagRemote]
	in.Diagnostics, in.DiagnosticsTS = b.diag, b.diagTS
	return RefNone
}

// Stats are the counts of the validating pass.
func (in *Ingest) Stats() *Stats { return &in.b.stats }

// SpeedIter walks speedtests.
type SpeedIter struct{ it listIter }

// Speedtests starts at the first speed row.
func (in *Ingest) Speedtests() SpeedIter { return SpeedIter{in.b.iter(KindSpeed)} }

// Next decodes the next stored row into row; false at the end.
func (s *SpeedIter) Next(row *SpeedRow) bool {
	if !s.it.next() {
		return false
	}
	copy(row.Vals[:], s.it.b.vals[:])
	return true
}

// Complete reports, after Next returned false, that the whole list was walked: every element
// the validating pass counted was passed. The server checks it before it commits; false means
// the body or the decoder was changed under the iterator and the rows read are not all rows.
func (s *SpeedIter) Complete() bool { return s.it.complete() }

// PingIter walks ping_hours.
type PingIter struct{ it listIter }

// PingHours starts at the first ping hour.
func (in *Ingest) PingHours() PingIter { return PingIter{in.b.iter(KindPing)} }

// Next decodes the next stored row into row; false at the end.
func (p *PingIter) Next(row *PingHour) bool {
	if !p.it.next() {
		return false
	}
	copy(row.Vals[:], p.it.b.vals[:])
	return true
}

// Complete reports, after Next returned false, that the whole list was walked: every element
// the validating pass counted was passed. The server checks it before it commits; false means
// the body or the decoder was changed under the iterator and the rows read are not all rows.
func (p *PingIter) Complete() bool { return p.it.complete() }

// EventIter walks events.
type EventIter struct{ it listIter }

// Events starts at the first event. The caller stores them only with ShareDiagnostics.
func (in *Ingest) Events() EventIter { return EventIter{in.b.iter(KindEvent)} }

// Next decodes the next stored row into row; false at the end.
func (e *EventIter) Next(row *Event) bool {
	if !e.it.next() {
		return false
	}
	copy(row.Vals[:], e.it.b.vals[:])
	return true
}

// Complete reports, after Next returned false, that the whole list was walked: every element
// the validating pass counted was passed. The server checks it before it commits; false means
// the body or the decoder was changed under the iterator and the rows read are not all rows.
func (e *EventIter) Complete() bool { return e.it.complete() }

// CorrectionIter walks corrections.
type CorrectionIter struct{ it listIter }

// Corrections starts at the first correction.
func (in *Ingest) Corrections() CorrectionIter { return CorrectionIter{in.b.iter(KindCorrection)} }

// Next decodes the next correction to apply into c; false at the end.
func (ci *CorrectionIter) Next(c *Correction) bool {
	if !ci.it.next() {
		return false
	}
	b := ci.it.b
	*c = Correction{CID: b.vals[coCID], ID: b.vals[coID].I, Field: b.corrField, Value: b.vals[coValue]}
	return true
}

// Complete reports, after Next returned false, that the whole list was walked: every element
// the validating pass counted was passed. The server checks it before it commits; false means
// the body or the decoder was changed under the iterator and the rows read are not all rows.
func (ci *CorrectionIter) Complete() bool { return ci.it.complete() }

// diagnostics is the validating pass over the diagnostics member.
func (b *body) diagnostics() Refusal {
	if b.sc.peek() != '{' {
		return b.wrongShape()
	}
	var vals [numDiagFields]Value
	_, r := b.sc.object(diagFields, 2, vals[:], nil, nil)
	if r != RefNone {
		return r
	}
	ts := vals[diTS]
	b.diagPos, b.diagTS = b.sc.rawPos, ts.I
	switch {
	case vals[diMarkdown].Kind != rawKind || b.sc.b[b.diagPos] != '"':
		b.diag = DiagNoText
	case ts.Kind != Int:
		b.diag = DiagNoTS
	case b.future(ts.I):
		b.diag = DiagFuture
	default:
		b.diag = DiagOK
	}
	b.diagLen = b.markdownLen()
	return RefNone
}

// markdownLen is the length of the markdown string in the body, 0 when there is none.
func (b *body) markdownLen() int {
	if b.diag == DiagNoText {
		return 0
	}
	save := b.sc.i
	b.sc.i = b.diagPos
	_ = b.sc.str(&textOut{})
	n := b.sc.i - b.diagPos
	b.sc.i = save
	return n
}

// Markdown appends the report's text to dst, cut to MaxMarkdown bytes at a UTF-8 boundary, with
// the text rule applied. With dst nil it allocates once: three times the text's length in the
// body (a byte that becomes U+FFFD grows to three), never more than MaxMarkdown. It gives nil
// when the body has no report text.
func (in *Ingest) Markdown(dst []byte) []byte {
	b := &in.b
	if b.diag == DiagAbsent || b.diag == DiagNoText {
		return nil
	}
	if dst == nil {
		dst = make([]byte, 0, min(len(replacement)*b.diagLen, MaxMarkdown))
	}
	out := textOut{dst: dst, left: MaxMarkdown, clean: true}
	save := b.sc.i
	b.sc.i = b.diagPos
	_ = b.sc.str(&out)
	b.sc.i = save
	return out.dst
}
