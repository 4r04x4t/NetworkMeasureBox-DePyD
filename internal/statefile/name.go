package statefile

import (
	"encoding/hex"
	"strconv"
)

// Name limits (the named type file_name of spec/types.json, F-04e 4.6.4: 1-128 of
// A-Z a-z 0-9 . _ -, not starting with "."), and the parts of a temporary name (brief 3.11.4).
const (
	MaxNameBytes   = 128
	tempStemMax    = 64
	tempRandBytes  = 8 // 16 hex digits
	tempPIDDigits  = 10
	tempSuffix     = ".tmp"
	tempHexDigits  = 2 * tempRandBytes
	minTempNameLen = 1 + 1 + 1 + 1 + 1 + tempHexDigits + len(tempSuffix)
)

// ValidName reports whether s is one name of the register's grammar: 1 to 128 bytes of
// A-Z a-z 0-9 . _ -, not starting with ".". So it never holds "/" and is never "." or "..", and
// it can never be a temporary name, which starts with ".".
func ValidName(s string) bool {
	if len(s) == 0 || len(s) > MaxNameBytes || s[0] == '.' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !nameByte(s[i]) {
			return false
		}
	}
	return true
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
}

// stemByte is a byte the sweep pattern allows in the stem of a temporary name.
func stemByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
}

// tempName is ".<stem>.<pid>.<16 hex>.tmp" for a valid name (brief 3.11.4). The stem is the
// name in lower case, cut to 64 bytes, so that every temporary name this library makes matches
// the sweep pattern ^\.[a-z0-9_.-]{1,64}\.[0-9]{1,10}\.[0-9a-f]{16}\.tmp$ (the register's names
// may hold upper-case letters and be up to 128 bytes long; the pid and the random part keep the
// name unique).
func tempName(name string, pid int, rnd [tempRandBytes]byte) string {
	stem := make([]byte, 0, tempStemMax)
	for i := 0; i < len(name) && len(stem) < tempStemMax; i++ {
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		stem = append(stem, c)
	}
	return "." + string(stem) + "." + strconv.Itoa(pid) + "." + hex.EncodeToString(rnd[:]) + tempSuffix
}

// isTempName reports whether s matches ^\.[a-z0-9_.-]{1,64}\.[0-9]{1,10}\.[0-9a-f]{16}\.tmp$,
// read from the right: the pid holds no dot, so it is the last dot-separated part before the
// random part (FuzzTempName compares this with the regular expression).
func isTempName(s string) bool {
	if len(s) < minTempNameLen || s[0] != '.' || s[len(s)-len(tempSuffix):] != tempSuffix {
		return false
	}
	rest := s[1 : len(s)-len(tempSuffix)]
	hexAt := len(rest) - tempHexDigits
	if hexAt < 1 || rest[hexAt-1] != '.' || !lowerHex(rest[hexAt:]) {
		return false
	}
	rest = rest[:hexAt-1]
	dot := lastDot(rest)
	if dot < 1 {
		return false
	}
	pid, stem := rest[dot+1:], rest[:dot]
	return len(pid) >= 1 && len(pid) <= tempPIDDigits && digits(pid) && len(stem) <= tempStemMax && stemOK(stem)
}

func lastDot(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '.' {
			return i
		}
	}
	return -1
}

func lowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func stemOK(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !stemByte(s[i]) {
			return false
		}
	}
	return true
}
