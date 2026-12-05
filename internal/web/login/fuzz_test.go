package login

import (
	"bytes"
	"testing"
)

// FuzzParseHash: the file parser never panics, and what it takes formats back to the same line.
func FuzzParseHash(f *testing.F) {
	h, _ := NewHash([]byte("correct horse battery"), minIterations, (&seq{}).read)
	f.Add(h.Format())
	f.Add([]byte("pbkdf2-sha256$40000$$"))
	f.Add([]byte("pbkdf2-sha256$99999999999999999999$AAAA$AAAA\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		h, err := ParseHash(b)
		if err != nil {
			return
		}
		if !bytes.Equal(bytes.TrimSuffix(b, []byte("\n")), bytes.TrimSuffix(h.Format(), []byte("\n"))) {
			t.Fatalf("%q formats as %q", b, h.Format())
		}
	})
}

// FuzzReadPassword: the stdin reader never panics and takes only what its rules allow.
func FuzzReadPassword(f *testing.F) {
	f.Add([]byte("correct horse battery\n"))
	f.Add([]byte("a\nb"))
	f.Fuzz(func(t *testing.T, b []byte) {
		pw, reason := ReadPassword(bytes.NewReader(b))
		if reason != "" {
			return
		}
		if len(pw) < MinPassword || len(pw) > MaxPassword || bytes.ContainsAny(pw, "\x00\n\r") {
			t.Fatalf("%q taken as %q", b, pw)
		}
	})
}
