package host

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"sync"
	"testing"

	"nmb/internal/testbed/reserved"
)

// Made-up secrets (5.2.3, O-F04-203): "test-token-" and secretLen characters drawn from
// madeUpChars by a generator seeded from the test's name, so each test has its own values and a
// failing run gives the same ones again. The alphabet has no vowels and no look-alike characters,
// so the random part does not spell words of the fixed vocabulary (key names, event kinds,
// "admin"). A leak is any secretWindow characters of the random part, in any letter case: a
// truncated or reformatted secret is caught too.
const (
	secretLen    = 16
	madeUpChars  = "bcdfghjkmnpqrstvwxz23456789"
	secretWindow = 8
)

// SecretSet holds the made-up secrets of one test and the places to search for them (5.2.3;
// REQ-CT-0017). A secret found in a watched place fails the test; the masking itself is C-04's.
type SecretSet struct {
	tb      testing.TB
	mu      sync.Mutex
	rnd     *rand.Rand
	tokens  []string
	watched []watch
}

type watch struct {
	name string
	read func() []byte
}

// Secrets returns the secret set of a test. At cleanup every watched place is searched.
func Secrets(t testing.TB) *SecretSet {
	t.Helper()
	h := fnv.New64a()
	_, _ = h.Write([]byte(t.Name()))
	s := &SecretSet{tb: t, rnd: rand.New(rand.NewPCG(h.Sum64(), uint64(secretLen)))} // #nosec G404 -- made-up test values, reproducible on purpose
	t.Cleanup(s.checkWatched)
	return s
}

// New returns a fresh made-up secret ("test-token-" and 16 random characters), never a real
// value: the prefix says it is made up (reserved.TokenPrefix).
func (s *SecretSet) New() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := make([]byte, secretLen)
	for i := range b {
		b[i] = madeUpChars[s.rnd.IntN(len(madeUpChars))]
	}
	tok := reserved.TokenPrefix + string(b)
	s.tokens = append(s.tokens, tok)
	return tok
}

// Check fails the test when a secret of the set, or any secretWindow characters of its random
// part in any letter case, appears in data. place names where data came from (a log, an event, an
// error text). Only the secret's number is printed, never the secret.
func (s *SecretSet) Check(place string, data []byte) bool {
	s.tb.Helper()
	s.mu.Lock()
	tokens := append([]string(nil), s.tokens...)
	s.mu.Unlock()
	lower := bytes.ToLower(data)
	clean := true
	for i, tok := range tokens {
		if leaked(lower, tok[len(reserved.TokenPrefix):]) {
			s.tb.Errorf("host.Secrets: secret #%d appears in %s", i+1, place)
			clean = false
		}
	}
	return clean
}

// leaked reports whether any secretWindow characters of part appear in data (both lower case).
func leaked(data []byte, part string) bool {
	for i := 0; i+secretWindow <= len(part); i++ {
		if bytes.Contains(data, []byte(part[i:i+secretWindow])) {
			return true
		}
	}
	return false
}

// CheckError checks an error's text.
func (s *SecretSet) CheckError(place string, err error) bool {
	s.tb.Helper()
	if err == nil {
		return true
	}
	return s.Check(place, []byte(err.Error()))
}

// Watch searches the bytes read returns at the test's cleanup (a captured log, a bundle).
func (s *SecretSet) Watch(place string, read func() []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watched = append(s.watched, watch{name: place, read: read})
}

// WatchBuffer watches a buffer.
func (s *SecretSet) WatchBuffer(place string, b *bytes.Buffer) {
	s.Watch(place, func() []byte { return b.Bytes() })
}

func (s *SecretSet) checkWatched() {
	s.mu.Lock()
	ws := append([]watch(nil), s.watched...)
	s.mu.Unlock()
	for _, w := range ws {
		s.Check(fmt.Sprintf("%s (watched)", w.name), w.read())
	}
}
