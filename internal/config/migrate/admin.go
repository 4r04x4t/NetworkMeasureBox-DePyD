package migrate

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// The keys of the admin password step (F-04a 3.11.4).
const (
	KeyAdminPlain = "web.admin_password"      // the legacy plain line (class secret)
	KeyAdminHash  = "web.admin_password_hash" // the PHC hash
)

// unusableLen is the length of the value that replaces the plain line on a native password
// change while the Python version may still be put back (3.11.4): nobody can log in with it.
const unusableLen = 48

// maxPlainBytes is the limit of the plain line in keys.json (str(128)).
const maxPlainBytes = 128

// keepMark is the mark of F-04a 3.6: a stored value equal to it is invalid on read.
const keepMark = "__KEEP_CURRENT__"

// The issue codes of a plain value the reader refuses (codes.json, F-04a 3.9.1).
const (
	CodeKeepMark    = "keep_mark"
	CodeLength      = "length"
	CodeMultiline   = "multiline"
	CodeControlChar = "control_char"
	CodeEncoding    = "encoding"
)

// AdminHashNeeded is the first migration write of 3.11.4: a plain admin_password the reader
// accepts and no hash. The store hashes the plain value with pwhash (C-01a, B25) in its
// migration save; while Python writes nmb.conf it derives the hash in memory instead (brief
// 3.10, O-F04-183). A plain value the reader refuses (PlainPasswordIssue) is never hashed: the
// mark or a broken line would become a known login, so the hash stays missing and the
// generated_missing recovery of 3.4.2 applies (fail closed).
func AdminHashNeeded(v Values) bool {
	plain, hasPlain := v.Get(KeyAdminPlain)
	hash, _ := v.Get(KeyAdminHash)
	return hasPlain && plain != "" && hash == "" && PlainPasswordIssue(plain) == ""
}

// PlainPasswordIssue checks a plain admin_password text as the reader does (F-04a 3.3 str(128),
// 3.6): "" when valid, else the issue code. Empty is valid here (it needs no hash).
func PlainPasswordIssue(plain string) string {
	switch {
	case !utf8.ValidString(plain):
		return CodeEncoding
	case strings.ContainsAny(plain, "\r\n"):
		return CodeMultiline
	case strings.ContainsFunc(plain, isControl):
		return CodeControlChar
	case len(plain) > maxPlainBytes:
		return CodeLength
	case strings.TrimSpace(plain) == keepMark:
		return CodeKeepMark
	}
	return ""
}

// isControl is the control character set of F-04a 3.3: U+0000-U+001F and U+007F-U+009F.
func isControl(r rune) bool { return r <= 0x1f || (r >= 0x7f && r <= 0x9f) }

// UnusablePassword draws the 48-character value of 3.11.4 from r (the system random source in
// the store, crypto/rand.Reader), letters and digits without modulo bias. It is a secret: the
// store writes it once and never shows, logs or keeps it.
func UnusablePassword(r io.Reader) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	return drawFrom(r, alphabet, unusableLen)
}

// drawFrom draws n characters of alphabet (at most 256 characters) from r by rejection: a byte
// counts only below the largest multiple of the alphabet's length, so every character is
// equally likely.
func drawFrom(r io.Reader, alphabet string, n int) (string, error) {
	limit := 256 - 256%len(alphabet)
	out := make([]byte, 0, n)
	buf := make([]byte, 2*n)
	for len(out) < n {
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", fmt.Errorf("random source: %w", err)
		}
		for _, b := range buf {
			if int(b) < limit && len(out) < n {
				out = append(out, alphabet[int(b)%len(alphabet)])
			}
		}
	}
	return string(out), nil
}
