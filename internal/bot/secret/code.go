package secret

import (
	"strconv"
	"strings"
)

// Pairing codes (package BOT-LIVE): the web page shows the owner a one-time code; only the
// person who sends exactly that code to the bot in a private chat can be paired, and the owner
// still confirms.
const (
	// CodeLen is the code's length; CodeAlphabet (31 signs, no 0/O, 1/I/L) gives about 39 bits.
	CodeLen      = 8
	CodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

// CodeOK reports a code of CodeLen signs of CodeAlphabet.
func CodeOK(code string) bool {
	if len(code) != CodeLen {
		return false
	}
	for i := range len(code) {
		if !strings.ContainsRune(CodeAlphabet, rune(code[i])) {
			return false
		}
	}
	return true
}

// Tail is the last 4 digits of a chat id: what the web page and /users show of a chat, never
// the whole id (package BOT-LIVE).
func Tail(id int64) string {
	s := strconv.FormatInt(id, 10)
	for len(s) < 4 {
		s = "0" + s
	}
	return s[len(s)-4:]
}
