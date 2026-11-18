package schema

import (
	"crypto/subtle"
	"fmt"
	"log/slog"
)

// Text forms of a secret (C01-R04): only whether it is set ever leaves through a text path.
const (
	secretSet   = "set"
	secretUnset = "unset"
)

// Secret holds the value of a key of class secret (C01-R04). Every fmt verb, slog, encoding/json
// and encoding.TextMarshaler path gives "set" or "unset"; only Reveal gives the value. The value
// is held by a closure: fmt's raw printing of a struct that holds a Secret in an unexported field
// (where it cannot call Format, and where a bad verb prints the field by reflection) can show a
// function's address only, never the text. A Secret is not comparable with ==; use Equal.
type Secret struct{ reveal func() string }

// NewSecret wraps a value; "" is an unset secret.
func NewSecret(v string) Secret {
	if v == "" {
		return Secret{}
	}
	return Secret{reveal: func() string { return v }}
}

// IsSet reports whether a value is stored.
func (s Secret) IsSet() bool { return s.reveal != nil }

// Reveal returns the value: the one explicit accessor.
func (s Secret) Reveal() string {
	if s.reveal == nil {
		return ""
	}
	return s.reveal()
}

// Equal compares two secrets in constant time for equal lengths.
func (s Secret) Equal(o Secret) bool {
	return subtle.ConstantTimeCompare([]byte(s.Reveal()), []byte(o.Reveal())) == 1
}

// String gives "set" or "unset".
func (s Secret) String() string {
	if s.IsSet() {
		return secretSet
	}
	return secretUnset
}

// GoString is the %#v form.
func (s Secret) GoString() string { return "schema.Secret(" + s.String() + ")" }

// Format writes the text form for every verb and flag.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(s.String())) }

// LogValue is the slog form.
func (s Secret) LogValue() slog.Value { return slog.StringValue(s.String()) }

// MarshalText gives the text form.
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// MarshalJSON gives the text form as a JSON string.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + s.String() + `"`), nil }

// OptInt is an integer setting that may be "not set" (F-04a: int[a..b] or "", and the
// alternatives of an int key such as server_id's auto): never 0 as a stand-in (honest data).
type OptInt struct {
	Value int64
	Set   bool
}
