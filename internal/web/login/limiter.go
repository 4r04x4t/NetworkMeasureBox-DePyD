package login

import (
	"net/netip"
	"time"
)

// The login's limits (brief S-01r D4), on the monotonic clock: every time here is the time since
// the login was made (Login.now), so the arithmetic is plain integers. Per source (an IPv6
// address by its /64): after freeTries failures each next try waits firstWait, doubled up to
// maxWait; a success or forgetAfter without a failure clears it. Global: one hash at a time, at
// least hashSpacing between hashes, and after globalFailures failures within globalWindow from
// all sources, a pause of globalPause. A refused try does not hash.

const (
	freeTries      = 3
	firstWait      = 2 * time.Second
	maxWait        = 15 * time.Minute
	forgetAfter    = time.Hour
	maxSources     = 32
	hashSpacing    = time.Second
	globalFailures = 20
	globalWindow   = 10 * time.Minute
	globalPause    = 60 * time.Second
)

// sourceID is a source's address as 16 bytes (an IPv4 address in its mapped form), an IPv6
// address cut to its /64.
type sourceID [16]byte

type source struct {
	key      sourceID
	failures int
	until    time.Duration // no try before this
	last     time.Duration // the last failure
}

type limiter struct {
	sources   [maxSources]source
	n         int
	fails     [globalFailures]time.Duration // ring of the last failures of all sources
	failAt    int
	failCount int
	pause     time.Duration // no hash before this (global)
	lastHash  time.Duration
	hashed    bool // lastHash is set
	hashing   bool
}

// sourceKey: an IPv4 address alone, an IPv6 address by its /64.
func sourceKey(a netip.Addr) sourceID {
	k := sourceID(a.As16())
	if !a.Unmap().Is4() {
		clear(k[8:])
	}
	return k
}

// wait is how long the source must still wait at now (0: it may try), and whether that is a
// lockout (per source or the global pause) rather than the spacing of hashes (busy).
func (l *limiter) wait(key sourceID, now time.Duration) (time.Duration, bool) {
	if s := l.find(key, now); s != nil && now < s.until {
		return s.until - now, true
	}
	if now < l.pause {
		return l.pause - now, true
	}
	if l.hashing {
		return hashSpacing, false
	}
	if l.hashed && now-l.lastHash < hashSpacing {
		return hashSpacing - (now - l.lastHash), false
	}
	return 0, false
}

// find is the source's entry, or nil; an entry forgotten by now is cleared.
func (l *limiter) find(key sourceID, now time.Duration) *source {
	for i := range l.n {
		s := &l.sources[i]
		if s.key != key {
			continue
		}
		if now-s.last >= forgetAfter && now >= s.until {
			l.drop(i)
			return nil
		}
		return s
	}
	return nil
}

func (l *limiter) drop(i int) {
	l.n--
	l.sources[i] = l.sources[l.n]
	l.sources[l.n] = source{}
}

// failed counts a failure of the source at now and sets its next wait and the global pause.
func (l *limiter) failed(key sourceID, now time.Duration) {
	s := l.find(key, now)
	if s == nil {
		s = l.slot()
		*s = source{key: key}
	}
	s.failures++
	s.last = now
	if s.failures >= freeTries {
		wait := maxWait
		if shift := s.failures - freeTries; shift < 10 {
			wait = min(firstWait<<shift, maxWait)
		}
		s.until = now + wait
	}
	l.fails[l.failAt] = now
	l.failAt = (l.failAt + 1) % globalFailures
	l.failCount = min(l.failCount+1, globalFailures)
	// the oldest of the last globalFailures failures is the one at failAt now
	if l.failCount == globalFailures && now-l.fails[l.failAt] < globalWindow {
		l.pause = now + globalPause
	}
}

// slot is a free entry, or the one whose last failure is oldest.
func (l *limiter) slot() *source {
	if l.n < maxSources {
		l.n++
		return &l.sources[l.n-1]
	}
	old := 0
	for i := range l.sources {
		if l.sources[i].last < l.sources[old].last {
			old = i
		}
	}
	return &l.sources[old]
}

// succeeded clears the source.
func (l *limiter) succeeded(key sourceID) {
	for i := range l.n {
		if l.sources[i].key == key {
			l.drop(i)
			return
		}
	}
}
