//go:build !router

package server

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"nmb/internal/clock"
)

// maxKeys bounds every per-key table: an attacker with many addresses cannot grow it without
// end. A full table first drops its expired entries; a key that still finds no room is not
// counted (the lock-out and rate rules then fall back to the token ceilings and the budgets).
const maxKeys = 65_536

// budget is a counted resource (bytes of bodies in memory, decode slots, drains) that a
// request takes before it goes on and gives back after; waiting ends with the context.
type budget struct {
	mu   sync.Mutex
	cap  int64
	used int64
	wake chan struct{}
}

func newBudget(capacity int64) *budget {
	return &budget{cap: capacity, wake: make(chan struct{})}
}

// take waits until n fits; false when ctx ends first or n can never fit.
func (b *budget) take(ctx context.Context, n int64) bool {
	if n > b.cap {
		return false
	}
	for {
		b.mu.Lock()
		if b.used+n <= b.cap {
			b.used += n
			b.mu.Unlock()
			return true
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return false
		}
	}
}

func (b *budget) give(n int64) {
	b.mu.Lock()
	b.used -= n
	close(b.wake)
	b.wake = make(chan struct{})
	b.mu.Unlock()
}

// windows counts events per key in fixed windows on the monotonic clock.
type windows struct {
	clk    clock.Clock
	length time.Duration
	mu     sync.Mutex
	m      map[string]*window
}

type window struct {
	start clock.Mono
	n     int64
	until clock.Mono // a lock-out's end; zero when none
}

func newWindows(clk clock.Clock, length time.Duration) *windows {
	return &windows{clk: clk, length: length, m: map[string]*window{}}
}

// add counts one event and gives the count in the current window.
func (ws *windows) add(key string) int64 {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w := ws.get(key)
	if w == nil {
		return 0
	}
	w.n++
	return w.n
}

// get is the key's current window. The caller holds mu.
func (ws *windows) get(key string) *window {
	now := ws.clk.Mono()
	w, ok := ws.m[key]
	if ok && now.Sub(w.start) < ws.length {
		return w
	}
	if !ok && len(ws.m) >= maxKeys && !ws.prune(now) {
		return nil
	}
	w = &window{start: now, until: wOrZero(w)}
	ws.m[key] = w
	return w
}

func wOrZero(w *window) clock.Mono {
	if w == nil {
		return clock.Mono{}
	}
	return w.until
}

func (ws *windows) prune(now clock.Mono) bool {
	for k, w := range ws.m {
		if now.Sub(w.start) >= ws.length && (w.until.IsZero() || !now.Before(w.until)) {
			delete(ws.m, k)
		}
	}
	return len(ws.m) < maxKeys
}

// lock starts a lock-out of the key for d.
func (ws *windows) lock(key string, d time.Duration) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if w := ws.get(key); w != nil {
		w.until = ws.clk.Mono().Add(d)
	}
}

// locked says whether the key is in a lock-out.
func (ws *windows) locked(key string) bool {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	w, ok := ws.m[key]
	return ok && !w.until.IsZero() && ws.clk.Mono().Before(w.until)
}

// gauges counts requests in flight per key.
type gauges struct {
	mu sync.Mutex
	m  map[string]int64
}

func (g *gauges) enter(key string, limit int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]int64{}
	}
	if g.m[key] >= limit {
		return false
	}
	g.m[key]++
	return true
}

func (g *gauges) leave(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m[key]--; g.m[key] <= 0 {
		delete(g.m, key)
	}
}

// addrKey counts an IPv4 address by itself and an IPv6 address by its /64 (brief 5.8).
func addrKey(a netip.Addr) string {
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return a.String()
	}
	return p.String()
}
