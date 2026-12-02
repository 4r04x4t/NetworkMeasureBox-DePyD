package value

import "strings"

// The User-Agent grammar of RFC 9110 10.1.5 (product *( RWS ( product / comment ) )), the check
// C-05's useragent.ParseCustom will own (brief 3.9); until C-05 exists the store uses this one.

const (
	uaMaxBytes   = 512
	uaMaxNesting = 8
)

// ValidUserAgent reports whether s is a custom User-Agent of 1-512 printable ASCII bytes in the
// RFC 9110 grammar, without leading or trailing space.
func ValidUserAgent(s string) bool {
	if s == "" || len(s) > uaMaxBytes || strings.TrimSpace(s) != s || !printableASCII(s, true) {
		return false
	}
	first := true
	for s != "" {
		var ok bool
		if s[0] == '(' {
			if first {
				return false // the first element is a product
			}
			s, ok = comment(s)
		} else {
			s, ok = product(s)
		}
		if !ok {
			return false
		}
		first = false
		rest := strings.TrimLeft(s, " \t")
		if rest != "" && rest == s {
			return false // elements are separated by white space
		}
		s = rest
	}
	return true
}

// tchar of RFC 9110 5.6.2.
func tchar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
}

func token(s string) (string, bool) {
	i := 0
	for i < len(s) && tchar(s[i]) {
		i++
	}
	return s[i:], i > 0
}

func product(s string) (string, bool) {
	s, ok := token(s)
	if !ok {
		return s, false
	}
	if strings.HasPrefix(s, "/") {
		return token(s[1:])
	}
	return s, true
}

// comment takes a parenthesised comment with nesting and quoted pairs.
func comment(s string) (string, bool) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			depth++
			if depth > uaMaxNesting {
				return s, false
			}
		case ')':
			depth--
			if depth == 0 {
				return s[i+1:], true
			}
		}
	}
	return s, false
}
