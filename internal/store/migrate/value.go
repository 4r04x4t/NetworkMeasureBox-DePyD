// Package migrate holds the parts of the migration from a Python database (brief C-02 2.9,
// 2.10) that need no database driver: the value model of a SQLite cell as Python's sqlite3
// returns it, Python's str() of those values (pyrepr), Python's round(x, 2), and the correction
// passes A, B and C ported as pure functions. The driver binding, detection and steps 1-6 are
// C-02a/C-02c work that waits for the driver (go.mod).
package migrate

import (
	"errors"
	"math"
	"strconv"
)

// Kind is the storage class of one cell as Python's sqlite3 hands it over.
type Kind uint8

// Kinds; Null is the zero value, so an absent cell reads as NULL.
const (
	Null Kind = iota
	Int
	Float
	Text
)

// Value is one cell. Only the field of its Kind is meaningful.
type Value struct {
	K Kind
	I int64
	F float64
	S string
}

// NullV is a NULL cell.
func NullV() Value { return Value{} }

// IntV is an INTEGER cell.
func IntV(i int64) Value { return Value{K: Int, I: i} }

// FloatV is a REAL cell.
func FloatV(f float64) Value { return Value{K: Float, F: f} }

// TextV is a TEXT cell.
func TextV(s string) Value { return Value{K: Text, S: s} }

// IsNull reports a NULL cell.
func (v Value) IsNull() bool { return v.K == Null }

// ErrNotNumber is Python's TypeError where a rule does arithmetic on a cell that is not a number
// (a text in a numeric column, which SQLite's dynamic typing allows). Python aborts the whole pass;
// the port returns the error so the migration step can fail with its code.
var ErrNotNumber = errors.New("migrate: arithmetic on a value that is not a number")

// Truthy is Python's bool(): NULL, 0, 0.0 and the empty text are false.
func (v Value) Truthy() bool {
	switch v.K {
	case Int:
		return v.I != 0
	case Float:
		return v.F != 0
	case Text:
		return v.S != ""
	}
	return false
}

// Equal is Python's == between two cells: numbers compare by exact value across int and float,
// text by bytes, NULL only with NULL, and a number never equals a text.
func Equal(a, b Value) bool {
	switch {
	case a.K == Null || b.K == Null:
		return a.K == b.K
	case a.K == Text || b.K == Text:
		return a.K == b.K && a.S == b.S
	case a.K == Int && b.K == Int:
		return a.I == b.I
	case a.K == Float && b.K == Float:
		return a.F == b.F
	case a.K == Int:
		return intEqFloat(a.I, b.F)
	}
	return intEqFloat(b.I, a.F)
}

// twoTo63 is 2^63 as a float64, the first float outside int64.
const twoTo63 = 9223372036854775808.0

// intEqFloat compares exactly, as Python does (no rounding of the int to a float).
func intEqFloat(i int64, f float64) bool {
	if f != math.Trunc(f) || f < -twoTo63 || f >= twoTo63 {
		return false
	}
	return int64(f) == i
}

// Float64 is Python's float() of a number cell (int converted first, as in int / float).
func (v Value) Float64() (float64, error) {
	switch v.K {
	case Int:
		return float64(v.I), nil
	case Float:
		return v.F, nil
	}
	return 0, ErrNotNumber
}

// Str is Python's str() of a cell; ok is false for NULL, which the store keeps as NULL.
func (v Value) Str() (s string, ok bool) {
	switch v.K {
	case Int:
		return strconv.FormatInt(v.I, 10), true
	case Float:
		return PyRepr(v.F), true
	case Text:
		return v.S, true
	}
	return "", false
}

// Row is one speedtest row by column name; an absent column reads as NULL.
type Row map[string]Value

// Has is Python's `field in row.keys()`.
func (r Row) Has(field string) bool { _, ok := r[field]; return ok }
