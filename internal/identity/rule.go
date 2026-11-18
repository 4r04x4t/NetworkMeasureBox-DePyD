// Package identity keeps the box's permanent random id, STATE/identity/box_uid (F-04a 3.12,
// F-04c 3.9.3 and T-FILE-5; brief C-01 3.5): it takes the id from the native file, else from
// Python's file, else makes one, in that order, and never replaces a file it cannot read.
package identity

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// The forms of an id (F04c-R15, F-04c 3.9.3): "nmb-" and 10-40 characters in all; a generated
// id is nmb-xxxx-xxxx-xxxx from the 31-character alphabet without 0, o, 1, l and i
// (collector/client.py@ad3758c:58).
const (
	Prefix       = "nmb-"
	Alphabet     = "abcdefghjkmnpqrstuvwxyz23456789"
	minLen       = 10
	maxLen       = 40
	groups       = 3
	groupLen     = 4
	MaxFileBytes = 64 // the reading limit of either file (brief 3.5 step 3)
)

// The reasons of box_uid_replaced (codes.json list box_uid_replaced_reason).
const (
	ReasonFormat  = "format"
	ReasonLength  = "length"
	ReasonCharset = "charset"
)

// CheckNative applies the native rule to the text of a file (surrounding white space removed,
// as Python's strip did): "" when accepted, else the reason. The prefix is checked first, then
// the characters (ASCII letters, digits and "-"), then the length; so an id Python accepted by
// its character count with a non-ASCII letter is refused for its charset (O-F04-040, B22).
func CheckNative(id string) string {
	switch {
	case !strings.HasPrefix(id, Prefix):
		return ReasonFormat
	case strings.TrimFunc(id, isIDChar) != "":
		return ReasonCharset
	case len(id) < minLen || len(id) > maxLen:
		return ReasonLength
	}
	return ""
}

func isIDChar(r rune) bool {
	return r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// PythonAccepts is Python's own rule (collector/client.py@ad3758c:65): starts with "nmb-" and
// is 10-40 characters long. Only for reports: the native rule decides.
func PythonAccepts(id string) bool {
	n := utf8.RuneCountInString(id)
	return strings.HasPrefix(id, Prefix) && n >= minLen && n <= maxLen
}

// IDText is the id in a file's text: the text with surrounding white space removed. A file that
// is not valid UTF-8 has no id text (its charset is refused).
func IDText(data []byte) string {
	return strings.TrimSpace(strings.ToValidUTF8(string(data), "�"))
}

// Generate draws a new id from r (crypto/rand.Reader in the box) without modulo bias: a byte
// counts only below 248, the largest multiple of 31.
func Generate(r io.Reader) (string, error) {
	limit := 256 - 256%len(Alphabet)
	var raw []byte
	buf := make([]byte, 2*groups*groupLen)
	for len(raw) < groups*groupLen {
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", fmt.Errorf("box id: random source: %w", err)
		}
		for _, b := range buf {
			if int(b) < limit && len(raw) < groups*groupLen {
				raw = append(raw, Alphabet[int(b)%len(Alphabet)])
			}
		}
	}
	parts := make([]string, groups)
	for i := range parts {
		parts[i] = string(raw[i*groupLen : (i+1)*groupLen])
	}
	return Prefix + strings.Join(parts, "-"), nil
}
