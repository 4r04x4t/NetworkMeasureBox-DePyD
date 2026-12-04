//go:build !router

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
)

// Limits of the login (brief S-13 5.8 and 6.2).
const (
	User         = "admin"
	cacheFor     = 5 * time.Minute // a verified Basic value is remembered this long
	cacheMax     = 64
	freeFailures = 5
	failWindow   = 15 * time.Minute
	firstLock    = time.Minute
	maxLock      = 15 * time.Minute
	hashSlots    = 2
	slotWait     = 5 * time.Second
	maxAddresses = 4096
	maxHeader    = 512
)

// Result is the outcome of one check.
type Result uint8

// The outcomes.
const (
	OK         Result = iota
	Denied            // no or a wrong login: 401 with the challenge
	Locked            // too many failures from the address: 429
	Busy              // no hash slot within slotWait: 503
	NoPassword        // collector.json holds no admin password: 503
)

type failures struct {
	n     int
	first clock.Mono
	until clock.Mono
	lock  time.Duration
}

// Gate checks the Authorization header of a page request.
type Gate struct {
	clk   clock.Clock
	mu    sync.Mutex
	cache map[[sha256.Size]byte]clock.Mono
	fails map[string]*failures
	slots chan struct{}
}

// NewGate makes a gate on clk (the monotonic clock times every window).
func NewGate(clk clock.Clock) *Gate {
	return &Gate{clk: clk, cache: map[[sha256.Size]byte]clock.Mono{}, fails: map[string]*failures{},
		slots: make(chan struct{}, hashSlots)}
}

// Check answers one request from the address key with the header's value, against the stored
// hash. The cache key covers the stored hash too, so a new password ends every cached login.
func (g *Gate) Check(ctx context.Context, addr, header, stored string) (Result, time.Duration) {
	if stored == "" {
		return NoPassword, 0
	}
	if wait := g.locked(addr); wait > 0 {
		return Locked, wait
	}
	sum := sha256.Sum256([]byte(stored + "\x00" + header))
	if g.cached(sum) {
		return OK, 0
	}
	pw, ok := basicPassword(header)
	if !ok {
		g.failed(addr)
		return Denied, 0
	}
	defer clear(pw)
	if !g.take(ctx) {
		return Busy, 0
	}
	good := Verify(stored, pw)
	<-g.slots
	if !good {
		g.failed(addr)
		return Denied, 0
	}
	g.remember(addr, sum)
	return OK, 0
}

// basicPassword reads "Basic base64(admin:password)"; any other user is no login.
func basicPassword(h string) ([]byte, bool) {
	const p = "Basic "
	if len(h) <= len(p) || len(h) > maxHeader || h[:len(p)] != p {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(h[len(p):])
	if err != nil {
		return nil, false
	}
	user, pw, found := strings.Cut(string(raw), ":")
	clear(raw)
	if !found || user != User || pw == "" {
		return nil, false
	}
	return []byte(pw), true
}

func (g *Gate) take(ctx context.Context) bool {
	ctx, cancel := g.clk.WithTimeout(ctx, slotWait)
	defer cancel()
	select {
	case g.slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (g *Gate) cached(sum [sha256.Size]byte) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, ok := g.cache[sum]
	if ok && g.clk.Mono().Sub(at) < cacheFor {
		return true
	}
	delete(g.cache, sum)
	return false
}

func (g *Gate) remember(addr string, sum [sha256.Size]byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.cache) >= cacheMax {
		clear(g.cache)
	}
	g.cache[sum] = g.clk.Mono()
	delete(g.fails, addr)
}

// locked is how long the address must still wait (0: it may try).
func (g *Gate) locked(addr string) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.fails[addr]
	if !ok {
		return 0
	}
	if left := f.until.Sub(g.clk.Mono()); left > 0 {
		return left
	}
	return 0
}

// failed counts a failure: the fifth within failWindow locks the address for a minute, each
// further one doubles the lock up to maxLock.
func (g *Gate) failed(addr string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.clk.Mono()
	f, ok := g.fails[addr]
	if !ok || (f.n < freeFailures && now.Sub(f.first) >= failWindow) {
		if len(g.fails) >= maxAddresses {
			g.forget(now)
		}
		f = &failures{first: now}
		g.fails[addr] = f
	}
	f.n++
	if f.n < freeFailures {
		return
	}
	f.lock = min(max(2*f.lock, firstLock), maxLock)
	f.until = now.Add(f.lock)
}

// forget drops the entries whose window and lock have passed; when none has, all of them (the
// table never grows past maxAddresses).
func (g *Gate) forget(now clock.Mono) {
	for k, f := range g.fails {
		if now.Sub(f.first) >= failWindow && now.Sub(f.until) >= 0 {
			delete(g.fails, k)
		}
	}
	if len(g.fails) >= maxAddresses {
		clear(g.fails)
	}
}
