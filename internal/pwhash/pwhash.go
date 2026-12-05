// Package pwhash is the one password hash of the box (brief C-01 5.1; O-F04-184, B25):
// PBKDF2-HMAC-SHA256 (RFC 8018 5.2) in PHC string form,
//
//	$pbkdf2-sha256$i=<iterations>$<salt>$<key>
//
// with salt and key in standard base64 without padding. Hash uses 600,000 iterations, a 16-byte
// salt and a 32-byte key; Verify refuses parameters out of bounds before any work, so its cost is
// bounded on any input, and compares in constant time. C-01's migration and S-01 use it.
//
// Verify-time budget. Brief C-01 3.10 fixes the accepted range at 100,000 to 10,000,000
// iterations, so a hash S-01 makes with more rounds on a fast target still verifies. The cost
// grows linearly: BenchmarkVerify600k gives the per-target figure (on a 4-core x86-64 PC under load about
// 0.8 s; on the Pi 4 well under 2 s per brief 5.6; on a MIPS 24Kc router roughly 20-40 times
// the Pi's). At the upper bound a single verify can take minutes on MIPS. So a caller must (a)
// verify only hashes the box itself stored, never a PHC string from a request, (b) run Verify
// off any request deadline and rate-limit login attempts (S-01), and (c) on slow targets make
// hashes with Iterations or fewer. The bound is the brief's; lowering it is a brief change.
package pwhash

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"strconv"
	"strings"
)

// Parameters and bounds (O-F04-184; brief 3.10: i 100,000-10,000,000). S-01 may raise Iterations.
const (
	ID            = "pbkdf2-sha256"
	Iterations    = 600_000
	MinIterations = 100_000
	MaxIterations = 10_000_000
	SaltLen       = 16
	MinSaltLen    = 16
	MaxSaltLen    = 64
	KeyLen        = 32
	// MaxLen is the phc type's limit (F-04a 3.3).
	MaxLen = 256
)

// The errors of Parse and Verify. They never hold the input.
var (
	ErrFormat = errors.New("pwhash: not a pbkdf2-sha256 PHC string")
	ErrBounds = errors.New("pwhash: parameters out of bounds")
)

var b64 = base64.RawStdEncoding

// Params is a parsed hash.
type Params struct {
	Iterations int
	Salt, Key  []byte
}

// Hash derives a new hash of password with a fresh salt from rand.
func Hash(password string, rand io.Reader) (string, error) {
	salt := make([]byte, SaltLen)
	if _, err := io.ReadFull(rand, salt); err != nil {
		return "", err
	}
	return HashWith(password, salt, Iterations)
}

// HashWith derives the hash of password with the given salt and iterations (within bounds).
func HashWith(password string, salt []byte, iterations int) (string, error) {
	if !inBounds(iterations, len(salt), KeyLen) {
		return "", ErrBounds
	}
	key, err := derive(password, salt, iterations, KeyLen)
	if err != nil {
		return "", err
	}
	return Format(Params{Iterations: iterations, Salt: salt, Key: key}), nil
}

// Format writes p in PHC form.
func Format(p Params) string {
	return "$" + ID + "$i=" + strconv.Itoa(p.Iterations) + "$" + b64.EncodeToString(p.Salt) + "$" + b64.EncodeToString(p.Key)
}

// Parse reads a PHC string and checks its bounds; it does no key derivation.
func Parse(phc string) (Params, error) {
	if len(phc) > MaxLen {
		return Params{}, ErrFormat
	}
	parts := strings.Split(phc, "$")
	if len(parts) != 5 || parts[0] != "" || parts[1] != ID || !strings.HasPrefix(parts[2], "i=") {
		return Params{}, ErrFormat
	}
	iter, ok := parseIterations(parts[2][2:])
	salt, okSalt := canonicalB64(parts[3])
	key, okKey := canonicalB64(parts[4])
	if !ok || !okSalt || !okKey {
		return Params{}, ErrFormat
	}
	if !inBounds(iter, len(salt), len(key)) {
		return Params{}, ErrBounds
	}
	return Params{Iterations: iter, Salt: salt, Key: key}, nil
}

// parseIterations reads 1-9 decimal digits without a leading zero.
func parseIterations(digits string) (int, bool) {
	if digits == "" || len(digits) > 9 || strings.Trim(digits, "0123456789") != "" || digits[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

// canonicalB64 decodes standard base64 without padding, only in its canonical form (the decoder
// skips \r and \n and Strict refuses only non-zero padding bits).
func canonicalB64(s string) ([]byte, bool) {
	b, err := b64.Strict().DecodeString(s)
	return b, err == nil && b64.EncodeToString(b) == s
}

// Verify reports whether password matches phc. A malformed or out-of-bounds string is an error
// and costs no derivation.
func Verify(password, phc string) (bool, error) { return verify(derive, password, phc) }

// verify is Verify with the derivation given (FuzzPHC counts its calls).
func verify(deriveKey func(string, []byte, int, int) ([]byte, error), password, phc string) (bool, error) {
	p, err := Parse(phc)
	if err != nil {
		return false, err
	}
	got, err := deriveKey(password, p.Salt, p.Iterations, len(p.Key))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, p.Key) == 1, nil
}

func inBounds(iter, saltLen, keyLen int) bool {
	return iter >= MinIterations && iter <= MaxIterations &&
		saltLen >= MinSaltLen && saltLen <= MaxSaltLen && keyLen == KeyLen
}

// derive is PBKDF2-HMAC-SHA256 without bounds (the known-answer tests use small counts).
func derive(password string, salt []byte, iterations, keyLen int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iterations, keyLen)
}
