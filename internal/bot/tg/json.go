package tg

import (
	"errors"
	"strconv"
	"unicode/utf8"
)

// A small strict JSON walker for Telegram's answers (brief D1, 5.6): no reflection, no value
// kept that the caller did not ask for. It checks the syntax of the whole text, bounds the
// nesting, and hands each scalar to the visitor with its path; an array is one path step "[]".
// Text values longer than maxKeep bytes are checked and not kept.

const (
	// maxDepth is the deepest nesting read (brief 5.6: deeper than 8 is a bad answer).
	maxDepth = 8
	// maxKeep is how many bytes of a name or a text value are kept.
	maxKeep   = 64
	arrayStep = "[]"
)

// errJSON is every refusal of the walker: the answer is a bad answer, and nothing of it is
// said.
var errJSON = errors.New("tg: bad json")

// kind is the kind of a scalar.
type kind byte

const (
	kindNull kind = iota
	kindBool
	kindInt   // a whole number inside int64
	kindFloat // a number with a fraction or an exponent
	kindText
)

// scalar is one value handed to the visitor.
type scalar struct {
	kind kind
	b    bool
	n    int64
	text string // at most maxKeep bytes; cut marks a longer one
	cut  bool
}

// visitor gets the walker's events. element is called before each element of an array.
type visitor interface {
	element(path []string)
	value(path []string, v scalar) error
}

// walker is the state of one read.
type walker struct {
	data []byte
	pos  int
	path []string
	v    visitor
}

// walk reads data as one JSON value and nothing else.
func walk(data []byte, v visitor) error {
	w := &walker{data: data, v: v}
	if err := w.any(0); err != nil {
		return err
	}
	w.space()
	if w.pos != len(w.data) {
		return errJSON
	}
	return nil
}

func (w *walker) space() {
	for w.pos < len(w.data) {
		switch w.data[w.pos] {
		case ' ', '\t', '\n', '\r':
			w.pos++
		default:
			return
		}
	}
}

// peek is the next byte after white space, or 0 at the end.
func (w *walker) peek() byte {
	w.space()
	if w.pos >= len(w.data) {
		return 0
	}
	return w.data[w.pos]
}

func (w *walker) any(depth int) error {
	switch c := w.peek(); {
	case c == '{':
		return w.object(depth + 1)
	case c == '[':
		return w.array(depth + 1)
	case c == '"':
		text, cut, err := w.text()
		if err != nil {
			return err
		}
		return w.v.value(w.path, scalar{kind: kindText, text: text, cut: cut})
	case c == '-' || (c >= '0' && c <= '9'):
		return w.number()
	}
	return w.word()
}

// word reads true, false or null.
func (w *walker) word() error {
	for word, v := range map[string]scalar{"true": {kind: kindBool, b: true}, "false": {kind: kindBool}, "null": {kind: kindNull}} {
		if len(w.data)-w.pos >= len(word) && string(w.data[w.pos:w.pos+len(word)]) == word {
			w.pos += len(word)
			return w.v.value(w.path, v)
		}
	}
	return errJSON
}

func (w *walker) object(depth int) error {
	if depth > maxDepth {
		return errJSON
	}
	w.pos++ // {
	if w.peek() == '}' {
		w.pos++
		return nil
	}
	for {
		if w.peek() != '"' {
			return errJSON
		}
		name, cut, err := w.text()
		if err != nil {
			return err
		}
		if cut {
			name = "" // a name too long to be one that is asked for
		}
		if w.peek() != ':' {
			return errJSON
		}
		w.pos++
		w.path = append(w.path, name)
		err = w.any(depth)
		w.path = w.path[:len(w.path)-1]
		if err != nil {
			return err
		}
		if done, err := w.next('}'); done || err != nil {
			return err
		}
	}
}

func (w *walker) array(depth int) error {
	if depth > maxDepth {
		return errJSON
	}
	w.pos++ // [
	if w.peek() == ']' {
		w.pos++
		return nil
	}
	w.path = append(w.path, arrayStep)
	defer func() { w.path = w.path[:len(w.path)-1] }()
	for {
		w.v.element(w.path)
		if err := w.any(depth); err != nil {
			return err
		}
		if done, err := w.next(']'); done || err != nil {
			return err
		}
	}
}

// next reads a comma (more follows) or the closing byte (done).
func (w *walker) next(closing byte) (done bool, err error) {
	switch w.peek() {
	case ',':
		w.pos++
		return false, nil
	case closing:
		w.pos++
		return true, nil
	}
	return false, errJSON
}

// number reads a JSON number. A whole number must fit int64 (brief 5.6).
func (w *walker) number() error {
	start := w.pos
	if w.data[w.pos] == '-' {
		w.pos++
	}
	digits := w.digits()
	if digits == 0 || (digits > 1 && w.data[w.pos-digits] == '0') {
		return errJSON
	}
	whole, err := w.fraction()
	if err != nil {
		return err
	}
	if !whole {
		return w.v.value(w.path, scalar{kind: kindFloat})
	}
	n, err := strconv.ParseInt(string(w.data[start:w.pos]), 10, 64)
	if err != nil {
		return errJSON
	}
	return w.v.value(w.path, scalar{kind: kindInt, n: n})
}

// fraction skips a number's fraction and exponent; whole says that it had neither.
func (w *walker) fraction() (whole bool, err error) {
	whole = true
	if w.pos < len(w.data) && w.data[w.pos] == '.' {
		w.pos++
		if whole = false; w.digits() == 0 {
			return false, errJSON
		}
	}
	if w.pos < len(w.data) && (w.data[w.pos] == 'e' || w.data[w.pos] == 'E') {
		w.pos++
		if w.pos < len(w.data) && (w.data[w.pos] == '+' || w.data[w.pos] == '-') {
			w.pos++
		}
		if whole = false; w.digits() == 0 {
			return false, errJSON
		}
	}
	return whole, nil
}

// digits skips decimal digits and returns how many there were.
func (w *walker) digits() int {
	start := w.pos
	for w.pos < len(w.data) && w.data[w.pos] >= '0' && w.data[w.pos] <= '9' {
		w.pos++
	}
	return w.pos - start
}

// text reads a JSON string. It keeps at most maxKeep bytes of it (cut says that there were
// more); escapes are checked, and a \u escape is kept as the character it names.
func (w *walker) text() (text string, cut bool, err error) {
	w.pos++ // the opening quote
	var keep []byte
	for w.pos < len(w.data) {
		c := w.data[w.pos]
		switch {
		case c == '"':
			w.pos++
			if !utf8.Valid(keep) {
				return "", false, errJSON
			}
			return string(keep), cut, nil
		case c < 0x20:
			return "", false, errJSON
		case c == '\\':
			r, err := w.escape()
			if err != nil {
				return "", false, err
			}
			keep, cut = kept(keep, cut, utf8.AppendRune(nil, r))
		default:
			r, size := utf8.DecodeRune(w.data[w.pos:])
			if r == utf8.RuneError && size == 1 {
				return "", false, errJSON
			}
			keep, cut = kept(keep, cut, w.data[w.pos:w.pos+size])
			w.pos += size
		}
	}
	return "", false, errJSON
}

// kept appends one character to keep unless that would pass maxKeep bytes.
func kept(keep []byte, cut bool, char []byte) ([]byte, bool) {
	if cut || len(keep)+len(char) > maxKeep {
		return keep, true
	}
	return append(keep, char...), false
}

// escape reads one escape sequence at the backslash.
func (w *walker) escape() (rune, error) {
	if w.pos+1 >= len(w.data) {
		return 0, errJSON
	}
	c := w.data[w.pos+1]
	w.pos += 2
	simple := map[byte]rune{'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t'}
	if r, ok := simple[c]; ok {
		return r, nil
	}
	if c != 'u' || w.pos+4 > len(w.data) {
		return 0, errJSON
	}
	n, err := strconv.ParseUint(string(w.data[w.pos:w.pos+4]), 16, 16)
	if err != nil {
		return 0, errJSON
	}
	w.pos += 4
	r := rune(n)
	if utf8.ValidRune(r) {
		return r, nil
	}
	return utf8.RuneError, nil // half of a surrogate pair: not a character of its own
}
