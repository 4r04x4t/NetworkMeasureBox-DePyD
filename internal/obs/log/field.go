package log

import (
	"strconv"
	"strings"
	"time"
)

// fieldKind is the type of a value (brief 3.1.3: typed fields, one level of nesting at most).
type fieldKind uint8

const (
	kindSkip  fieldKind = iota // an unknown optional value: absent (3.1 point 3)
	kindStr                    // free text: scrubbed, cut to 2 KiB
	kindInt                    // int64; beyond ±(2^53 − 1) a decimal string
	kindUint                   // uint64; beyond 2^53 − 1 a decimal string
	kindBool                   // true or false
	kindCode                   // a code of the grammar codeOK: not free text, not scrubbed
	kindIface                  // an interface name (allowed in a line, F-04c 3.6.7)
	kindGroup                  // an object of fields, one level deep
	kindEv                     // the top-level ev: the id of the event this line reports
)

// Field is one typed value of a line's values object.
type Field struct {
	key   string
	kind  fieldKind
	str   string
	num   int64
	unum  uint64
	group []Field
}

// maxSafeInt is 2^53 − 1: the largest integer a JSON number holds exactly (F-04c 3.1 point 5).
const maxSafeInt = 1<<53 - 1

// Str is a free-text value. It is scrubbed and cut like a text field (2 KiB).
func Str(key, v string) Field { return Field{key: key, kind: kindStr, str: v} }

// Int is an integer value.
func Int(key string, v int64) Field { return Field{key: key, kind: kindInt, num: v} }

// Uint is an unsigned integer value (counters, byte totals).
func Uint(key string, v uint64) Field { return Field{key: key, kind: kindUint, unum: v} }

// Bool is a true or false value.
func Bool(key string, v bool) Field {
	f := Field{key: key, kind: kindBool}
	if v {
		f.num = 1
	}
	return f
}

// Dur is a duration in milliseconds (the key's suffix _ms is the caller's naming).
func Dur(key string, d time.Duration) Field { return Int(key, d.Milliseconds()) }

// TS is a UTC time in milliseconds since 1970 (F-04c 3.1 point 2).
func TS(key string, t time.Time) Field { return Int(key, t.UnixMilli()) }

// Code is a code value (a state, a reason): [a-z0-9][a-z0-9_.:-]{0,63}. A value outside that
// grammar is written as free text (scrubbed), never as a code.
func Code(key, v string) Field {
	if !codeOK(v) {
		return Str(key, v)
	}
	return Field{key: key, kind: kindCode, str: v}
}

// Iface is an interface name ([A-Za-z0-9_.:@-]{1,15}, the kernel's IFNAMSIZ); another value is
// written as free text.
func Iface(key, v string) Field {
	if !ifaceOK(v) {
		return Str(key, v)
	}
	return Field{key: key, kind: kindIface, str: v}
}

// Group is an object of fields, one level deep: a group inside a group is left out.
func Group(key string, fs ...Field) Field { return Field{key: key, kind: kindGroup, group: fs} }

// Ev sets the line's top-level ev: the id of the event the line reports (F-04c 3.6.1).
func Ev(id int64) Field { return Field{kind: kindEv, num: id} }

// Maybe is f when the value is known and an absent field otherwise: an unknown optional value
// is left out, never written as 0 (F-04c 3.1 point 3, REQ-CL-0154).
func Maybe(f Field, known bool) Field {
	if !known {
		return Field{kind: kindSkip}
	}
	return f
}

// Character sets of the grammars (F-04c 3.2, 3.6.1).
const (
	setLower  = "abcdefghijklmnopqrstuvwxyz"
	setDigits = "0123456789"
	setHex    = "0123456789abcdef"
	setUpper  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

// grammarOK reports whether s has minLen to maxLen bytes, its first in first and every other in
// rest.
func grammarOK(s string, minLen, maxLen int, first, rest string) bool {
	if len(s) < minLen || len(s) > maxLen || strings.IndexByte(first, s[0]) < 0 {
		return false
	}
	for i := 1; i < len(s); i++ {
		if strings.IndexByte(rest, s[i]) < 0 {
			return false
		}
	}
	return true
}

// keyOK is the grammar of a values key: [a-z][a-z0-9_]{0,31} (F-04c 3.6.1).
func keyOK(s string) bool { return grammarOK(s, 1, 32, setLower, setLower+setDigits+"_") }

// codeOK is the grammar of a Code value: [a-z0-9][a-z0-9_.:-]{0,63}.
func codeOK(s string) bool {
	return grammarOK(s, 1, 64, setLower+setDigits, setLower+setDigits+"_.:-")
}

// ifaceOK is an interface name: [A-Za-z0-9_.:@-]{1,15}.
func ifaceOK(s string) bool {
	set := setLower + setUpper + setDigits + "_.:@-"
	return grammarOK(s, 1, 15, set, set)
}

// appendInt writes an integer: a JSON number below 2^53, a decimal string beyond (F-04c 3.1
// point 5).
func appendInt(dst []byte, v int64) []byte {
	if v > maxSafeInt || v < -maxSafeInt {
		dst = append(dst, '"')
		dst = strconv.AppendInt(dst, v, 10)
		return append(dst, '"')
	}
	return strconv.AppendInt(dst, v, 10)
}

func appendUint(dst []byte, v uint64) []byte {
	if v > maxSafeInt {
		dst = append(dst, '"')
		dst = strconv.AppendUint(dst, v, 10)
		return append(dst, '"')
	}
	return strconv.AppendUint(dst, v, 10)
}
