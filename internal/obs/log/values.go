package log

import "strings"

// Limits of a line (F-04c 3.6.1, 3.12; spec/log/limits.json).
const (
	LineMax   = 16 << 10 // the whole line, "\n" included
	MsgMax    = 1 << 10
	ValuesMax = 8 << 10 // the whole values object
	ErrMax    = 2 << 10
	StackMax  = 8 << 10
	StrMax    = 2 << 10 // one Str value inside values
	givenMax  = 64      // values.event_given
	refusedMx = 200     // values.refused_field (the names, comma-joined)
)

// Keys the logger alone writes into values (brief 3.1.3); a caller's field with one of them is
// refused like a secret-named field.
const (
	keyRepeated   = "repeated"
	keyRefused    = "refused_field"
	keyWithheld   = "withheld"
	keyEventGiven = "event_given"
)

func reservedKey(k string) bool {
	return k == keyRepeated || k == keyRefused || k == keyWithheld || k == keyEventGiven
}

// member is one encoded member of values: "key":value. n is the encoded bytes the text rule
// removed inside it (a cut Str value); full is the member's length before that cut.
type member struct {
	enc  []byte
	n    int
	full int
}

func newMember(enc []byte, n int) member {
	full := len(enc)
	if n > 0 {
		full += n - len(cutMarker(n))
	}
	return member{enc: enc, n: n, full: full}
}

// valuesPrep turns the caller's fields into encoded members: free text scrubbed once per field,
// refused names and reserved keys left out by name, each Str cut as a text field (2 KiB), at most
// one level of nesting.
type valuesPrep struct {
	scrub   *textScrub
	refused []string
	ev      int64 // the top-level ev, when hasEv
	hasEv   bool
}

func (p *valuesPrep) members(fs []Field, nested bool) []member {
	out := make([]member, 0, len(fs))
	for _, f := range fs {
		if f.kind == kindEv && !nested {
			p.ev, p.hasEv = f.num, true
			continue
		}
		if f.kind == kindSkip || f.kind == kindEv || f.kind == kindGroup && nested {
			continue
		}
		if !keyOK(f.key) || reservedKey(f.key) || p.scrub.refused(f.key) {
			p.refuse(f.key)
			continue
		}
		if m, ok := p.member(f); ok {
			out = append(out, m)
		}
	}
	return out
}

func (p *valuesPrep) refuse(key string) {
	if len(key) > 32 {
		key = key[:32]
	}
	p.refused = append(p.refused, key)
}

func (p *valuesPrep) member(f Field) (member, bool) {
	b := make([]byte, 0, len(f.key)+16)
	b = append(b, '"')
	b = append(b, f.key...)
	b = append(b, '"', ':')
	switch f.kind {
	case kindStr:
		text, ok := p.scrub.text(f.str)
		if !ok {
			return member{}, false
		}
		enc, n := cutText(escapedString(text), StrMax)
		return newMember(appendQuoted(b, enc), n), true
	case kindCode, kindIface:
		b = appendQuoted(b, escapedString(f.str))
	case kindInt:
		b = appendInt(b, f.num)
	case kindUint:
		b = appendUint(b, f.unum)
	case kindBool:
		b = append(b, boolText(f.num != 0)...)
	case kindGroup:
		inner := p.members(f.group, true)
		m := newMember(appendObject(b, inner), 0)
		for _, x := range inner {
			m.n += x.n
			m.full += x.full - len(x.enc)
		}
		return m, true
	}
	return newMember(b, 0), true
}

// own returns the logger's own members, written before the caller's so that the value rule,
// which drops members from the last back, keeps them longest.
func (p *valuesPrep) own(given string, hasGiven bool, repeated int64) []member {
	var out []member
	if repeated > 0 {
		out = append(out, member{enc: appendInt([]byte(`"`+keyRepeated+`":`), repeated)})
	}
	if p.scrub.withheld > 0 {
		out = append(out, member{enc: appendInt([]byte(`"`+keyWithheld+`":`), int64(p.scrub.withheld))})
	}
	if len(p.refused) > 0 {
		names, _ := cutText(escapedString(strings.Join(p.refused, ",")), refusedMx)
		out = append(out, member{enc: appendQuoted([]byte(`"`+keyRefused+`":`), names)})
	}
	if hasGiven {
		enc, _ := cutText(escapedString(given), givenMax)
		out = append(out, member{enc: appendQuoted([]byte(`"`+keyEventGiven+`":`), enc)})
	}
	return out
}

func appendQuoted(dst, enc []byte) []byte {
	dst = append(dst, '"')
	dst = append(dst, enc...)
	return append(dst, '"')
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// objectLen is the encoded length of an object of these members.
func objectLen(ms []member) int {
	n := 2
	for i, m := range ms {
		if i > 0 {
			n++
		}
		n += len(m.enc)
	}
	return n
}

func appendObject(dst []byte, ms []member) []byte {
	dst = append(dst, '{')
	for i, m := range ms {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, m.enc...)
	}
	return append(dst, '}')
}

// valuesLen is the encoded length of the values object of own and caller members.
func valuesLen(own, ms []member) int {
	n := objectLen(own) + objectLen(ms) - 2
	if len(own) > 0 && len(ms) > 0 {
		n++
	}
	return n
}

// fitMembers drops caller members from the last back until the values object is at most limit
// bytes (brief 3.1.9: no marker inside the object); the logger's own members stay. It returns the
// members kept and the encoded bytes removed: each dropped member as it was before any text cut,
// with its separating comma.
func fitMembers(own, ms []member, limit int) ([]member, int) {
	removed := 0
	for len(ms) > 0 && valuesLen(own, ms) > limit {
		removed += ms[len(ms)-1].full + 1
		ms = ms[:len(ms)-1]
	}
	if len(ms) == 0 && len(own) == 0 && removed > 0 {
		removed-- // the last member had no comma
	}
	return ms, removed
}

// keptCut is the text-rule removal inside the members that stay.
func keptCut(ms []member) int {
	n := 0
	for _, m := range ms {
		n += m.n
	}
	return n
}
