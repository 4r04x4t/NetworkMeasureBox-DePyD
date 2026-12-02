package wire

// Adopted from the independent verifier's tests of S-13a (branch verify/S-13a at 92dff3f), split
// and cleaned for the gate. The generator and the model of the differential test against encoding/json.

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

type dgen struct {
	r       *vRand
	special bool // the rendering holds NaN / Infinity / -Infinity
	names   []string
}

func (g *dgen) ws() string {
	switch g.r.Intn(12) {
	case 0:
		return " "
	case 1:
		return "\n"
	case 2:
		return "\t \r\n"
	case 3:
		if g.r.Intn(40) == 0 {
			return []string{"\f", "\v", "\xc2\xa0", "\xef\xbb\xbf", "\x00", "//c\n", "/**/"}[g.r.Intn(7)]
		}
	}
	return ""
}

var dPieces = []string{
	"a", "b", "id", "ts", "value", "name", " ", "x y", "0", "nmb-", "\xc3\xa9", "\xe6\xb8\xac", "\xf0\x9f\x98\x80", "\x7f", "\xc2\x80", "\xe2\x80\xa8", "\xef\xbf\xbd",
	`\n`, `\"`, `\\`, `\/`, `\b`, `\f`, `\r`, `\t`, `\u0041`, `\u00e9`, `\u00E9`, `\u0000`, `\u001f`, `\u007f`, `\u0085`, `\ufffd`, `\uFFFF`,
	`\ud83d\ude00`, `\uD83D\uDE00`, `\ud800\udc00`, `\udbff\udfff`,
}

var dOdd = []string{ // valid JSON, but the decoded text is not what was written
	`\ud800`, `\udc00`, `\ud800\ud800`, `\udc00\ud800`, `\ud83d\u0041`, `\ud83dx`, "\xff", "\xc0\x80", "\xe2\x82", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\x80",
}

var dBad = []string{"\x00", "\x1f", "\n", "\t", `\x`, `\u12`, `\u12G4`, `\U0041`, `\`, `\a`, `\'`, `\ud800\u`, `"`}

func (g *dgen) str(maxPieces int) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for n := g.r.Intn(maxPieces + 1); n > 0; n-- {
		switch k := g.r.Intn(100); {
		case k < 80:
			sb.WriteString(dPieces[g.r.Intn(len(dPieces))])
		case k < 97:
			sb.WriteString(dOdd[g.r.Intn(len(dOdd))])
		case k < 98:
			sb.WriteString(dBad[g.r.Intn(len(dBad))])
		default:
			sb.WriteString(strings.Repeat("n", g.r.Intn(70)))
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

func (g *dgen) name() string {
	if len(g.names) > 0 && g.r.Intn(12) == 0 {
		return g.names[g.r.Intn(len(g.names))] // a repeat: perhaps a duplicate in this object
	}
	var s string
	switch g.r.Intn(10) {
	case 0:
		s = `"` + strings.Repeat("n", 60+g.r.Intn(8)) + `"`
	case 1:
		s = `"` + strings.Repeat("\xc3\xa9", 30+g.r.Intn(4)) + `"`
	case 2:
		s = `"` + strings.Repeat(`\ud800`, 20+g.r.Intn(3)) + `"`
	case 3, 4:
		s = g.str(3)
	default:
		s = `"k` + strconv.Itoa(g.r.Intn(60)) + `"`
	}
	g.names = append(g.names, s)
	if len(g.names) > 40 {
		g.names = g.names[1:]
	}
	return s
}

func (g *dgen) number() string {
	if g.r.Intn(60) == 0 {
		return []string{"01", "+1", ".5", "5.", "1e", "1e+", "-", "0x10", "1_0", "--1", "1.2.3", "1e1.5", "Inf", "nan", "-NaN", "+Infinity", "00", "-01", "1E", "2.e3"}[g.r.Intn(20)]
	}
	if g.r.Intn(12) == 0 {
		return []string{"0", "-0", "0.0", "-0.0", "1e400", "-1e400", "1e-400", "9007199254740991", "9007199254740992", "9223372036854775807",
			"9223372036854775808", "18446744073709551616", "1e19", "0.1e2", "100", "100.0000000000000001", "99.99999999999999999999999",
			"0e99999999999999", "1e-99999999999999", "1E+2", "12.50", "4.9e-324", "2.5e-324", "1.7976931348623157e308", "1.7976931348623159e308",
			strings.Repeat("9", 39), strings.Repeat("9", 40), strings.Repeat("9", 41), "0." + strings.Repeat("0", 37) + "1", "0." + strings.Repeat("0", 38) + "1"}[g.r.Intn(30)]
	}
	return randNumberText(g.r)
}

func (g *dgen) value(depth int) string {
	k := g.r.Intn(100)
	if depth >= 11 {
		k = 50 + g.r.Intn(50)
	}
	switch {
	case k < 22:
		var sb strings.Builder
		sb.WriteString("{" + g.ws())
		n := g.r.Intn(5)
		if g.r.Intn(30) == 0 {
			n = 30 + g.r.Intn(6)
		}
		for i := 0; i < n; i++ {
			if i > 0 {
				sb.WriteString(g.ws() + "," + g.ws())
			}
			sb.WriteString(g.name() + g.ws() + ":" + g.ws() + g.value(depth+1))
		}
		if n > 0 && g.r.Intn(80) == 0 {
			sb.WriteString(",")
		}
		sb.WriteString(g.ws() + "}")
		return sb.String()
	case k < 40:
		var sb strings.Builder
		sb.WriteString("[" + g.ws())
		n := g.r.Intn(4)
		for i := 0; i < n; i++ {
			if i > 0 {
				sb.WriteString(g.ws() + "," + g.ws())
			}
			sb.WriteString(g.value(depth + 1))
		}
		sb.WriteString(g.ws() + "]")
		return sb.String()
	case k < 60:
		return g.str(6)
	case k < 80:
		return g.number()
	case k < 84:
		g.special = true
		return []string{"NaN", "Infinity", "-Infinity"}[g.r.Intn(3)]
	case k < 85:
		return []string{"True", "None", "undefined", "nul", "truee", "'a'", "tru", "NULL"}[g.r.Intn(8)]
	}
	return []string{"true", "false", "null"}[g.r.Intn(3)]
}

// nullified replaces the three non-finite tokens outside strings by null.
func nullified(b []byte) []byte {
	var out []byte
	in := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if in {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == '"' {
				in = false
			}
			continue
		}
		switch {
		case c == '"':
			in = true
			out = append(out, c)
		case bytes.HasPrefix(b[i:], []byte("-Infinity")):
			out = append(out, "null"...)
			i += 8
		case bytes.HasPrefix(b[i:], []byte("Infinity")):
			out = append(out, "null"...)
			i += 7
		case bytes.HasPrefix(b[i:], []byte("NaN")):
			out = append(out, "null"...)
			i += 2
		default:
			out = append(out, c)
		}
	}
	return out
}

// boundsModel walks one valid JSON value with encoding/json's tokenizer and notes the bounds
// it breaks: an independent model of the scanner's limits.
type boundsModel struct {
	viol map[string]bool
	st   []boundsFrame
}

type boundsFrame struct {
	obj, key bool
	names    map[string]bool
}

func boundsOf(v []byte) map[string]bool {
	m := &boundsModel{viol: map[string]bool{}}
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if err != nil {
			return m.viol
		}
		if d, ok := tok.(json.Delim); ok {
			m.delim(d)
		} else {
			m.scalar(tok)
		}
	}
}

func (m *boundsModel) delim(d json.Delim) {
	if d == '{' || d == '[' {
		m.st = append(m.st, boundsFrame{obj: d == '{', key: true, names: map[string]bool{}})
		if len(m.st) > skipDepth {
			m.viol["nesting_too_deep"] = true
		}
		return
	}
	m.st = m.st[:len(m.st)-1]
	if len(m.st) > 0 && m.st[len(m.st)-1].obj {
		m.st[len(m.st)-1].key = true
	}
}

func (m *boundsModel) scalar(tok json.Token) {
	if len(m.st) == 0 || !m.st[len(m.st)-1].obj {
		return
	}
	top := &m.st[len(m.st)-1]
	name, isName := tok.(string)
	if !top.key || !isName {
		top.key = true
		return
	}
	top.key = false
	if len(name) > maxNameBytes {
		m.viol["member_name_too_long"] = true
	}
	if top.names[name] {
		m.viol["duplicate_member"] = true
	}
	top.names[name] = true
	if len(top.names) > maxUnknown {
		m.viol["too_many_unknown_members"] = true
	}
}

// cleanCut is the text rule, written again: control characters to U+FFFD, then cut at a rune boundary.
func cleanCut(s string, limit int) string {
	var out []byte
	for _, r := range s {
		if (r < 0x20 && r != '\t' && r != '\n') || (r >= 0x7f && r <= 0x9f) {
			r = 0xfffd
		}
		if len(out)+utf8.RuneLen(r) > limit {
			break
		}
		out = utf8.AppendRune(out, r)
	}
	return string(out)
}
