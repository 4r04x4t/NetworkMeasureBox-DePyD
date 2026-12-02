// Package bottest holds the reserved values of the Telegram bot's tests (package RT-BOT-1,
// brief section 7): a fake token of the schema's form, built from parts so that no token-shaped
// text stands in a source file, and the two chat ids. Only tests import it.
package bottest

import "strings"

// The reserved chat ids of the tests.
const (
	ChatA int64 = 4242
	ChatB int64 = 4243
)

// tokenID and the parts of the key: no real bot has this token.
const (
	tokenID  = "4242"
	keyHead  = "TESTONLY-not-a-real-"
	keyTail  = "bot-token_"
	keyFill  = "z"
	keyFills = 8
)

// TokenKey is the secret half of the fake token.
func TokenKey() string { return keyHead + keyTail + strings.Repeat(keyFill, keyFills) }

// Token is the fake token.
func Token() string { return tokenID + ":" + TokenKey() }

// OtherToken is a second fake token (a changed secret).
func OtherToken() string {
	return tokenID + "1:" + strings.ToUpper(keyTail) + keyHead + strings.Repeat("y", keyFills)
}

// Needles are the texts no output of the bot may hold: the tokens, the key and the halves of
// the key (each at least 8 bytes).
func Needles() []string {
	k := TokenKey()
	return []string{Token(), k, k[:len(k)/2], k[len(k)/2:], keyHead, OtherToken(), strings.ToUpper(keyTail)}
}

// Leak returns the first needle found in text, or "".
func Leak(text string) string {
	for _, n := range Needles() {
		if strings.Contains(text, n) {
			return n
		}
	}
	return ""
}

// TokenLine is the secret file's line for a token.
func TokenLine(token string) string { return "token" + " = " + token + "\n" }

// SecretFile is a secret file's text with the fake token and the given further lines.
func SecretFile(lines ...string) string {
	text := TokenLine(Token())
	for _, l := range lines {
		text += l + "\n"
	}
	return text
}
