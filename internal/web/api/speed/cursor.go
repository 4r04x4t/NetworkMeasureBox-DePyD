//go:build !router

package speed

import (
	"encoding/base64"
	"strconv"
	"strings"

	"nmb/internal/export"
)

// The cursor of speed.results (brief 4.2, B2): base64url without padding (RFC 4648 section 5)
// of "v1.<ts>.<id>". On the file store the id alone orders (ids grow by one per row; the ts is
// not monotonic in id on a box without a real-time clock), so ts is carried and ignored. C-02's
// pager will use v2 with the key (ts, id) in its order; a v1 cursor then is 400 pattern (N4).

const (
	cursorVersion = "v1" // the file store's (id order)
	cursorV2      = "v2" // the history database's (S-02x): a v1 cursor is refused, the list starts again
	maxSafe       = 1<<53 - 1
)

// cursorChars is the query field's rule: the base64url alphabet only.
func cursorChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// encodeCursor is the cursor of key.
// The ts is ignored for ordering in v1, so one out of 0..2^53-1 is written as its bound.
func encodeCursor(v string, k export.Key) string {
	text := v + "." + strconv.FormatInt(min(max(k.TS, 0), maxSafe), 10) + "." + strconv.FormatInt(k.ID, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(text))
}

// parseCursor reads a cursor; false for anything that is not exactly one encodeCursor gives.
func parseCursor(v, s string) (export.Key, bool) {
	if s == "" || len(s) > maxCursor || !cursorChars(s) {
		return export.Key{}, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return export.Key{}, false
	}
	parts := strings.Split(string(raw), ".")
	if len(parts) != 3 || parts[0] != v {
		return export.Key{}, false
	}
	ts, ok1 := number(parts[1], 0)
	id, ok2 := number(parts[2], 1)
	k := export.Key{TS: ts, ID: id, Valid: true}
	if !ok1 || !ok2 || encodeCursor(v, k) != s {
		return export.Key{}, false
	}
	return k, true
}

// number is a decimal integer in least..2^53-1 without sign or leading zero.
func number(s string, least int64) (int64, bool) {
	if s == "" || len(s) > 16 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= least && n <= maxSafe
}
