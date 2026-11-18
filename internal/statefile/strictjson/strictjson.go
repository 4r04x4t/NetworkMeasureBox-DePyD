// Package strictjson checks that bytes from another process or from a file are one strict JSON
// value before anything decodes them (F-04c 3.9.1 "strict parse", 3.10.1 IPC frames; F-04.md 1.3
// point 1, the I-JSON profile of RFC 7493): valid UTF-8, exactly one value, no duplicate member
// names, nesting bounded, and every integer within ±(2^53 − 1). encoding/json alone accepts
// duplicate names (the last wins), replaces invalid UTF-8 and reads any integer, so a reader
// would see another value than a strict reader of the same bytes (the C code base later).
// encoding/json also matches member names without regard to case, so Decode (Check, then a
// decode by exact member names) is the one way input from another process or a file is read
// into Go values.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxSafeInt is the largest integer JSON carries as a number (F-04c 3.1 point 5); a larger value
// is written as a decimal string.
const MaxSafeInt = 1<<53 - 1

// DefaultDepth is the nesting limit of Check: objects and arrays inside each other.
const DefaultDepth = 32

// ErrNotStrict is the error every refusal wraps.
var ErrNotStrict = errors.New("not strict JSON")

// frame is one open object or array.
type frame struct {
	object  bool
	wantKey bool
	keys    map[string]struct{}
}

// Check reports whether data is one strict JSON value, nested at most maxDepth levels.
func Check(data []byte, maxDepth int) error {
	if !utf8.Valid(data) {
		return fmt.Errorf("%w: not UTF-8", ErrNotStrict)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var stack []*frame
	values := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if err := finish(values, len(stack)); err != nil {
				return err
			}
			return checkSurrogates(data)
		}
		if err != nil {
			return syntaxError(err)
		}
		if len(stack) == 0 {
			values++
		}
		if values > 1 {
			return fmt.Errorf("%w: more than one value", ErrNotStrict)
		}
		if err := step(&stack, tok, maxDepth); err != nil {
			return err
		}
	}
}

// syntaxError says where the syntax broke, never with what: encoding/json's text quotes the
// byte it found ("invalid character 'h' ..."), which is a piece of the input (a file's
// content, a peer's frame) and must not reach a log line.
func syntaxError(err error) error {
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Errorf("%w: syntax error at byte %d", ErrNotStrict, se.Offset)
	}
	return fmt.Errorf("%w: incomplete value", ErrNotStrict)
}

func finish(values, open int) error {
	if values != 1 || open != 0 {
		return fmt.Errorf("%w: no complete value", ErrNotStrict)
	}
	return nil
}

// step takes one token: a member name, a value, or the start or end of an object or array.
func step(stack *[]*frame, tok json.Token, maxDepth int) error {
	if n := len(*stack); n > 0 && (*stack)[n-1].object && (*stack)[n-1].wantKey {
		return memberName(stack, tok)
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' || t == '[' {
			if len(*stack) >= maxDepth {
				return fmt.Errorf("%w: nested deeper than %d", ErrNotStrict, maxDepth)
			}
			*stack = append(*stack, &frame{object: t == '{', wantKey: t == '{', keys: map[string]struct{}{}})
			return nil
		}
		*stack = (*stack)[:len(*stack)-1]
	case json.Number:
		if err := checkNumber(t); err != nil {
			return err
		}
	}
	valueDone(*stack)
	return nil
}

// memberName takes the token where an object expects a member name or its end.
func memberName(stack *[]*frame, tok json.Token) error {
	top := (*stack)[len(*stack)-1]
	if d, ok := tok.(json.Delim); ok && d == '}' {
		*stack = (*stack)[:len(*stack)-1]
		valueDone(*stack)
		return nil
	}
	name, ok := tok.(string)
	if !ok {
		return fmt.Errorf("%w: member name expected", ErrNotStrict)
	}
	if _, dup := top.keys[name]; dup {
		return fmt.Errorf("%w: duplicate member name", ErrNotStrict)
	}
	top.keys[name] = struct{}{}
	top.wantKey = false
	return nil
}

// valueDone marks that the enclosing object, if any, now expects its next member name.
func valueDone(stack []*frame) {
	if n := len(stack); n > 0 && stack[n-1].object {
		stack[n-1].wantKey = true
	}
}

// checkNumber refuses an integer outside ±(2^53 − 1). Numbers with a fraction or an exponent are
// binary64 values and pass.
func checkNumber(n json.Number) error {
	s := string(n)
	if strings.ContainsAny(s, ".eE") {
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v > MaxSafeInt || v < -MaxSafeInt {
		return fmt.Errorf("%w: integer outside ±(2^53 − 1)", ErrNotStrict)
	}
	return nil
}

// errLone is the refusal of an escaped lone surrogate.
var errLone = fmt.Errorf("%w: lone surrogate", ErrNotStrict)

// checkSurrogates refuses an escaped lone surrogate ("\ud800" without its low half, or a low
// half alone), which encoding/json would turn into U+FFFD. It runs after the syntax check, so
// every backslash starts an escape inside a string.
func checkSurrogates(data []byte) error {
	high := false // a high surrogate escape waits for its low half
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			if high {
				return errLone
			}
			continue
		}
		u, isU := escapedUnit(data, i)
		var ok bool
		if high, ok = surrogateStep(high, u, isU); !ok {
			return errLone
		}
		if isU {
			i += 5
		} else {
			i++
		}
	}
	if high {
		return errLone
	}
	return nil
}

// surrogateStep takes one escape: the new "waiting for a low half" state, and false for a lone
// surrogate.
func surrogateStep(high bool, u uint16, isU bool) (bool, bool) {
	isHigh := isU && u >= 0xd800 && u <= 0xdbff
	isLow := isU && u >= 0xdc00 && u <= 0xdfff
	switch {
	case high:
		return false, isLow
	case isLow:
		return false, false
	}
	return isHigh, true
}

// escapedUnit reads the escape at data[i] ("\\"): the code unit of a "\uXXXX" escape.
func escapedUnit(data []byte, i int) (uint16, bool) {
	if i+5 >= len(data) || data[i+1] != 'u' {
		return 0, false
	}
	v, err := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
	if err != nil {
		return 0, false
	}
	return uint16(v), true
}
