// Package secret is the Telegram bot's root-only file (package RT-BOT-1, brief D2): the token,
// the listed chat ids and the bot's few settings, entered on standard input only and read by
// the bot as root before it drops its privileges.
//
// The token is held in a type whose every print method gives the mask. Its bytes are read in
// one place only, AppendPath, which the Telegram client calls to build the request line.
package secret

import (
	"fmt"
	"io"
)

// Masked is what every print of a Token gives.
const Masked = "[REDACTED_SECRET]"

// Limits of the token's form (spec/config: telegram_token, F-04a round 5):
// <1-20 digits>:<30-64 of A-Z a-z 0-9 _ ->.
const (
	tokenIDMax   = 20
	tokenKeyMin  = 30
	tokenKeyMax  = 64
	tokenDivider = ':'
)

// Token is the bot token. The zero value is no token. The bytes sit behind a function value, so a
// struct that holds a Token in an unexported field and is printed whole (fmt then walks it by
// reflection, past the print methods) shows an address, not
// the bytes; printed by itself it shows the mask.
type Token struct{ box func() *[]byte }

// NewToken copies text into a Token when it has the token's form.
func NewToken(text []byte) (Token, bool) {
	if !tokenForm(text) {
		return Token{}, false
	}
	b := append([]byte(nil), text...)
	return Token{box: func() *[]byte { return &b }}, true
}

// tokenForm: digits, a colon, 30 to 64 key characters.
func tokenForm(b []byte) bool {
	i := 0
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	if i == 0 || i > tokenIDMax || i >= len(b) || b[i] != tokenDivider {
		return false
	}
	key := b[i+1:]
	return len(key) >= tokenKeyMin && len(key) <= tokenKeyMax && keyChars(key)
}

// keyChars: every byte is one of A-Z a-z 0-9 _ -.
func keyChars(key []byte) bool {
	for _, c := range key {
		letter := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		if !letter && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// Set reports whether the token holds a value.
func (t Token) Set() bool { return t.box != nil && len(*t.box()) > 0 }

// AppendPath appends the token's bytes to dst. It is the one place the bytes are read: the
// Telegram client's request line (internal/bot/tg); a source test keeps it the only caller.
func (t Token) AppendPath(dst []byte) []byte {
	if t.box == nil {
		return dst
	}
	return append(dst, *t.box()...)
}

// Wipe overwrites the token's bytes; every copy of the Token is empty afterwards.
func (t Token) Wipe() {
	if t.box != nil {
		b := t.box()
		clear(*b)
		*b = (*b)[:0]
	}
}

// String is the mask.
func (t Token) String() string { return Masked }

// GoString is the mask (%#v).
func (t Token) GoString() string { return Masked }

// Format writes the mask for every verb and flag.
func (t Token) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, Masked) }

// MarshalText is the mask (encoding/json and others).
func (t Token) MarshalText() ([]byte, error) { return []byte(Masked), nil }
