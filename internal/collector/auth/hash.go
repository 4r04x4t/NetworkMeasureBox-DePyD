//go:build !router

// Package auth is the collector owner's login (brief S-13 4.6, 5.8, 6.2): the admin password
// kept in collector.json as the Python server's "pbkdf2$<salt>$<key>" (PBKDF2-HMAC-SHA256,
// 200,000 rounds, 16-byte salt, 32-byte key, standard base64 with padding), so a Python
// collector's password works here and a password set here works in Python again; HTTP Basic as
// the Python pages use it (user "admin"), with a short cache of verified credentials, a limit
// per address and a bound on the hashes at once.
//
// The password is never logged, never in an error text and never kept beyond one check.
package auth

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"strings"
)

// The hash's form (Python's _hash_secret).
const (
	Rounds   = 200_000
	saltLen  = 16
	keyLen   = 32
	prefix   = "pbkdf2"
	maxStore = 200 // a stored hash longer than this is not one
)

// Password rules (brief 6.2): at least 10 characters as Python, at most 128 bytes, no control
// characters.
const (
	MinPassword = 10
	MaxPassword = 128
)

// Errors of a new password; they name the rule, never the value.
var (
	ErrShort   = errors.New("the password needs at least 10 characters")
	ErrLong    = errors.New("the password may have at most 128 bytes")
	ErrControl = errors.New("the password may not hold control characters")
)

// CheckNew applies the password rules.
func CheckNew(pw []byte) error {
	switch {
	case len(pw) > MaxPassword:
		return ErrLong
	case len([]rune(string(pw))) < MinPassword:
		return ErrShort
	}
	for _, r := range string(pw) {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ErrControl
		}
	}
	return nil
}

// NewHash makes the stored form of pw with a fresh salt from random.
func NewHash(pw []byte, random io.Reader) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(random, salt); err != nil {
		return "", errors.New("auth: random source failed")
	}
	return hashWith(pw, salt)
}

func hashWith(pw, salt []byte) (string, error) {
	key, err := pbkdf2.Key(sha256.New, string(pw), salt, Rounds, keyLen)
	if err != nil {
		return "", errors.New("auth: pbkdf2 failed")
	}
	enc := base64.StdEncoding
	return prefix + "$" + enc.EncodeToString(salt) + "$" + enc.EncodeToString(key), nil
}

// ParseStored splits a stored hash into its salt; false for anything that is not the Python
// form (then no password can match, as in Python).
func ParseStored(stored string) ([]byte, bool) {
	if stored == "" || len(stored) > maxStore {
		return nil, false
	}
	parts := strings.Split(stored, "$")
	if len(parts) != 3 || parts[0] != prefix {
		return nil, false
	}
	salt, err := base64.StdEncoding.Strict().DecodeString(parts[1])
	if err != nil || len(salt) == 0 {
		return nil, false
	}
	key, err := base64.StdEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(key) != keyLen {
		return nil, false
	}
	return salt, true
}

// Verify hashes pw with the stored salt and compares the whole text in constant time, as
// Python's _check_secret does. A password outside the lengths is not hashed.
func Verify(stored string, pw []byte) bool {
	salt, ok := ParseStored(stored)
	if !ok || len(pw) == 0 || len(pw) > MaxPassword {
		return false
	}
	got, err := hashWith(pw, salt)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(stored)) == 1
}
