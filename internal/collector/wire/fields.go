package wire

// The members of every object of protocol 1 are tables (tables.go; spec/api/collector.json
// "objects", compared member by member by TestTablesMatchSpec). A decoder has no rule that is
// not in a table or in one of the row rules of rows.go.

// Kind says what a decoded Value holds.
type Kind uint8

// The kinds of a Value. Null is "not sent, sent as null, or not usable" (brief S-13 5.2).
const (
	Null Kind = iota
	Int
	Real
	Text
	rawKind // internal: the value is read later, from scanner.rawPos
)

// Value is one decoded member. B points into the decoder's scratch memory and is valid until the
// next row is read from the same body.
type Value struct {
	Kind Kind
	I    int64
	F    float64
	B    []byte
}

type ftype uint8

const (
	tInt  ftype = iota // integer in min..max; a fraction is cut toward zero first
	tReal              // number in 0..fmax
	tText              // text of at most limit bytes
	tCode              // one of codes
	tIP                // an address literal, or ""
	tBool              // true is 1, false is 0
	tRaw               // read later: corrections[].value, diagnostics.markdown
	tUID               // box_uid
	tFlag              // a consent flag; sub is its number
	tISP               // the object isp
	tDiag              // the object diagnostics
	tList              // a list of rows; sub is the kind
)

type field struct {
	name     string
	typ      ftype
	min, max int64
	fmax     float64
	limit    int
	codes    []string
	sub      int
	nullOK   bool // tList: null reads as an empty list
	whole    bool // tInt: a value with a fraction fails instead of being cut
}

func fInt(name string, lo, hi int64) field { return field{name: name, typ: tInt, min: lo, max: hi} }
func fReal(name string, hi float64) field  { return field{name: name, typ: tReal, fmax: hi} }
func fText(name string, limit int) field   { return field{name: name, typ: tText, limit: limit} }
func fCode(name string, c []string) field  { return field{name: name, typ: tCode, codes: c} }
func fIP(name string) field                { return field{name: name, typ: tIP} }
func fList(name string, kind int) field    { return field{name: name, typ: tList, sub: kind} }
func fFlag(name string, n int) field       { return field{name: name, typ: tFlag, sub: n} }
func fOther(name string, t ftype) field    { return field{name: name, typ: t} }
func fID(name string) field                { return fInt(name, 1, maxID) }
func fMs(name string) field                { return fInt(name, 0, maxID) }
func fUs(name string) field                { return fInt(name, 0, maxUs) }
func fCount(name string) field             { return fInt(name, 0, maxCount) }

// lookup is the index of the member called name in tab, -1 when the table has none.
func lookup(tab []field, name []byte) int {
	for k := range tab {
		if tab[k].name == string(name) {
			return k
		}
	}
	return -1
}

// codeKnown says whether b is a code of the list, byte for byte.
func codeKnown(list []string, b []byte) bool {
	for _, c := range list {
		if c == string(b) {
			return true
		}
	}
	return false
}
