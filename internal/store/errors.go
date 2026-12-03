package store

import "errors"

// The typed errors of F-04b 3.14; the API part maps them to 5xx and 4xx answers.
var (
	ErrUnavailable = errors.New("store: unavailable")
	ErrInvalid     = errors.New("store: invalid")
	ErrFull        = errors.New("store: full")
	ErrRefused     = errors.New("store: refused")
)

// Error carries one of the typed errors, a code of spec/codes/db_error (brief 2.13) or a field
// name, and the cause. Code is a code, never text for the owner.
type Error struct {
	Kind error
	Code string
	Err  error
}

func (e *Error) Error() string {
	s := e.Kind.Error()
	if e.Code != "" {
		s += ": " + e.Code
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

// Unwrap gives both the kind and the cause to errors.Is and errors.As.
func (e *Error) Unwrap() []error {
	if e.Err == nil {
		return []error{e.Kind}
	}
	return []error{e.Kind, e.Err}
}

// Invalid is an ErrInvalid for one field or rule.
func Invalid(code string) error { return &Error{Kind: ErrInvalid, Code: code} }

// Refused is an ErrRefused with its code.
func Refused(code string, err error) error { return &Error{Kind: ErrRefused, Code: code, Err: err} }

// Unavailable is an ErrUnavailable with its cause.
func Unavailable(code string, err error) error {
	return &Error{Kind: ErrUnavailable, Code: code, Err: err}
}
