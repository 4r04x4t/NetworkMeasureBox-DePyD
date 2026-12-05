//go:build !router

package proxy

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/pwhash"
)

// Lockout: after FailMax failures from one address, LockFor of 407 without a check.
const (
	FailMax   = 5
	LockFor   = 60 * time.Second
	lockSlots = 1024
)

// Credentials are the stored user and password hash (PHC); the service cannot run without them.
type Credentials struct {
	User string
	Hash string
}

// Check compares the user in constant time and verifies the password against the hash.
func (c Credentials) Check(user, pass string) bool {
	if c.User == "" || c.Hash == "" {
		return false
	}
	a, b := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(c.User))
	userOK := subtle.ConstantTimeCompare(a[:], b[:]) == 1
	ok, err := pwhash.Verify(pass, c.Hash) // always run: the time does not tell a wrong user
	return userOK && ok && err == nil
}

// checker caches the digest of the last good user and password for the stored hash, so a
// browser that opens many tunnels costs one slow hash, not one per tunnel. The cache is a
// SHA-256 of a random key and the pair, compared in constant time; it ends with the hash.
type checker struct {
	mu   sync.Mutex
	hash string
	good [32]byte
	set  bool
	key  [32]byte
}

func (k *checker) digest(user, pass string) [32]byte {
	h := sha256.New()
	_, _ = h.Write(k.key[:])
	_, _ = h.Write([]byte(user))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(pass))
	var d [32]byte
	copy(d[:], h.Sum(nil))
	return d
}

func (k *checker) check(c Credentials, user, pass string, random func([]byte) error) bool {
	k.mu.Lock()
	if k.hash != c.Hash {
		k.hash, k.set = c.Hash, false
		if random == nil || random(k.key[:]) != nil {
			k.key = [32]byte{}
		}
	}
	d := k.digest(user, pass)
	if k.set && subtle.ConstantTimeCompare(d[:], k.good[:]) == 1 {
		k.mu.Unlock()
		return true
	}
	k.mu.Unlock()
	if !c.Check(user, pass) {
		return false
	}
	k.mu.Lock()
	if k.hash == c.Hash {
		k.good, k.set = d, true
	}
	k.mu.Unlock()
	return true
}

type failState struct {
	n     int
	until time.Time
}

// lockout counts failures per client address (bounded; the oldest is dropped).
type lockout struct {
	mu sync.Mutex
	m  map[netip.Addr]failState
}

func (l *lockout) locked(a netip.Addr, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.m[a]
	return ok && now.Before(f.until)
}

func (l *lockout) fail(a netip.Addr, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[netip.Addr]failState{}
	}
	if len(l.m) >= lockSlots {
		for k, v := range l.m {
			if !now.Before(v.until) {
				delete(l.m, k)
			}
		}
		if len(l.m) >= lockSlots {
			clear(l.m)
		}
	}
	f := l.m[a]
	if !now.Before(f.until) && f.n >= FailMax {
		f.n = 0
	}
	f.n++
	if f.n >= FailMax {
		f.until = now.Add(LockFor)
	}
	l.m[a] = f
}

func (l *lockout) ok(a netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, a)
}
