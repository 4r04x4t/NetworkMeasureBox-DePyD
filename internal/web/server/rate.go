//go:build !router

package server

import (
	"crypto/sha256"
	"net/netip"
	"sync"
	"time"
)

// Rate limits (F-04e 4.11) on the injected monotonic clock. Each class is one bounded table of
// keys (a session, or a client address for requests without one); a table that is full drops
// the key that was used longest ago. The login's own limit (class l) is the login package's.
//
// A key's state is one time (the "theoretical arrival time" of the generic cell rate
// algorithm): a request is taken when that time is at most burst-1 intervals ahead of now.

// Rate classes of a route (column Rate of F-04e 4.17). The class s (stream) is the stream's
// own count of open streams (stream.go); h (heavy) and u (upload) are not built yet. Register
// refuses a route that names h, s or u.
const (
	RateLogin  = "l"
	RateRead   = "r"
	RateAction = "a"
	RatePublic = "p"
)

const (
	maxRateKeys    = 4096
	readInterval   = time.Second / 20 // 20 requests a second
	readBurst      = 40
	actionInterval = time.Second / 2 // 2 a second
	actionBurst    = 5
	publicInterval = time.Second // 60 a minute
	publicBurst    = 60
)

// rateKey is a session (the SHA-256 of its cookie value, never the value) or an address.
type rateKey struct {
	session bool
	id      [sha256.Size]byte
}

func sessionKey(cookie string) rateKey {
	return rateKey{session: true, id: sha256.Sum256([]byte(cookie))}
}

func addrKey(a netip.Addr) rateKey {
	var k rateKey
	b := a.As16()
	copy(k.id[:], b[:])
	return k
}

type rateTable struct {
	mu       sync.Mutex
	interval time.Duration
	burst    int64
	next     map[rateKey]time.Duration // the earliest time of the key's next cell
}

func newRateTable(interval time.Duration, burst int64) *rateTable {
	return &rateTable{interval: interval, burst: burst, next: map[rateKey]time.Duration{}}
}

// take counts one request of key at now (time since the server was made). When the key is over
// its limit it returns false and how long to wait.
func (t *rateTable) take(key rateKey, now time.Duration) (bool, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, known := t.next[key]
	if !known || at < now {
		at = now
	}
	if ahead := at - now; ahead > t.interval*time.Duration(t.burst-1) {
		return false, ahead - t.interval*time.Duration(t.burst-1)
	}
	if !known && len(t.next) >= maxRateKeys {
		t.dropOldest()
	}
	t.next[key] = at + t.interval
	return true, 0
}

// dropOldest removes the key with the earliest time. Called with mu held.
func (t *rateTable) dropOldest() {
	var oldest rateKey
	first := true
	for k, at := range t.next {
		if first || at < t.next[oldest] {
			oldest, first = k, false
		}
	}
	delete(t.next, oldest)
}

func (t *rateTable) size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.next)
}

// rates are the tables of the classes this step builds.
type rates struct {
	read, action, public *rateTable
}

func newRates() rates {
	return rates{
		read:   newRateTable(readInterval, readBurst),
		action: newRateTable(actionInterval, actionBurst),
		public: newRateTable(publicInterval, publicBurst),
	}
}

// check applies a route's class to one request: nil when it may run.
func (r rates) check(class string, key rateKey, now time.Duration) *Error {
	var t *rateTable
	switch class {
	case RateRead:
		t = r.read
	case RateAction:
		t = r.action
	case RatePublic:
		t = r.public
		if key.session {
			t = r.read
		}
	default: // RateLogin: the login package limits it; RateStream: the stream counts its slots
		return nil
	}
	ok, wait := t.take(key, now)
	if ok {
		return nil
	}
	return &Error{Code: CodeRateLimited, Detail: "too many requests", RetryAfterS: ceilSeconds(wait)}
}

func ceilSeconds(d time.Duration) int64 {
	return int64((d + time.Second - 1) / time.Second)
}
