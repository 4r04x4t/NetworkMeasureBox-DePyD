package login

import (
	"encoding/hex"
	"time"

	"nmb/internal/web/login/pbkdf2"
)

// Sessions (brief S-01r 4.3): a fixed table; a slot keeps the SHA-256 of the token, never the
// token, so a memory dump gives no live cookie. Every lookup looks at every slot.

const (
	// MaxSessions is the table's size; a new session over it ends the oldest.
	MaxSessions = 8
	// IdleExpiry ends a session not used for this long; AbsoluteExpiry ends it after this long.
	IdleExpiry     = 30 * time.Minute
	AbsoluteExpiry = 12 * time.Hour
	// TokenLen is the token's length in bytes (hex in the cookie: twice as many characters).
	TokenLen = 32
)

type slot struct {
	used    bool
	sum     [pbkdf2.Size]byte
	created time.Duration // since the login was made (Login.now)
	last    time.Duration
}

type table struct {
	slots [MaxSessions]slot
}

// tokenSum parses a cookie value (exactly 2*TokenLen lower-case hex digits) into its digest.
func tokenSum(token string) ([pbkdf2.Size]byte, bool) {
	var raw [TokenLen]byte
	if len(token) != 2*TokenLen || !lowerHex(token) {
		return [pbkdf2.Size]byte{}, false
	}
	if _, err := hex.Decode(raw[:], []byte(token)); err != nil {
		return [pbkdf2.Size]byte{}, false
	}
	return pbkdf2.Sum256(raw[:]), true
}

func lowerHex(s string) bool {
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s *slot) live(now time.Duration) bool {
	return s.used && now-s.last < IdleExpiry && now-s.created < AbsoluteExpiry
}

// find is the slot of sum that is live at now, or -1; every slot is compared.
func (t *table) find(sum [pbkdf2.Size]byte, now time.Duration) int {
	at := -1
	for i := range t.slots {
		s := &t.slots[i]
		match := pbkdf2.Equal(s.sum[:], sum[:])
		if !s.live(now) {
			if s.used {
				*s = slot{}
			}
			continue
		}
		if match {
			at = i
		}
	}
	return at
}

// add stores sum in a free slot, or in the oldest one when none is free.
func (t *table) add(sum [pbkdf2.Size]byte, now time.Duration) {
	at := 0
	for i := range t.slots {
		s := &t.slots[i]
		if !s.live(now) {
			at = i
			break
		}
		if s.created < t.slots[at].created {
			at = i
		}
	}
	t.slots[at] = slot{used: true, sum: sum, created: now, last: now}
}

func (t *table) clearAll() { t.slots = [MaxSessions]slot{} }

func (t *table) count(now time.Duration) int {
	n := 0
	for i := range t.slots {
		if t.slots[i].live(now) {
			n++
		}
	}
	return n
}
