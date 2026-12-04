//go:build !router

package serve

import (
	"nmb/internal/clock"

	"net/netip"
	"sync"
	"time"
)

// Per-client rate limit and source check (package SEC-FLOOD). One token bucket per client
// address: Rate queries a second, Burst at once; a query over it is dropped and counted (never
// answered, so a spoofed source gains nothing). The table is bounded: when it is full, buckets
// idle for a second or more are dropped; when none are, a new client shares one overflow bucket.

// DefaultQPS is the default rate per client; the burst is twice the rate.
const (
	DefaultQPS  = 200
	maxClients  = 4096
	minQPS      = 10
	maxQPS      = 100000
	bucketSweep = time.Second
)

// ClientLimit is the buckets; safe for concurrent use. A nil *ClientLimit allows everything.
type ClientLimit struct {
	mu       sync.Mutex
	rate     float64
	burst    float64
	buckets  map[netip.Addr]*bucket
	overflow bucket
	base     clock.Mono
}

type bucket struct {
	tokens float64
	at     time.Duration
}

// NewClientLimit makes the buckets for qps (clamped to 10..100000).
func NewClientLimit(qps int) *ClientLimit {
	qps = min(max(qps, minQPS), maxQPS)
	return &ClientLimit{rate: float64(qps), burst: float64(2 * qps), buckets: map[netip.Addr]*bucket{}}
}

// Allow takes one token of a's bucket at now (a monotonic time).
func (l *ClientLimit) Allow(a netip.Addr, now time.Duration) bool {
	if l == nil {
		return true
	}
	a = a.Unmap()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[a]
	if b == nil {
		if len(l.buckets) >= maxClients {
			l.sweep(now)
		}
		if len(l.buckets) >= maxClients {
			b = &l.overflow
		} else {
			b = &bucket{tokens: l.burst, at: now}
			l.buckets[a] = b
		}
	}
	if d := now - b.at; d > 0 {
		b.tokens = min(l.burst, b.tokens+d.Seconds()*l.rate)
		b.at = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sweep drops buckets idle for bucketSweep or more; a dropped client only gets a fresh burst,
// the same as a new client.
func (l *ClientLimit) sweep(now time.Duration) {
	for a, b := range l.buckets {
		if now-b.at >= bucketSweep {
			delete(l.buckets, a)
		}
	}
}

// admit is the source check and the bucket of one query from from: false drops it.
func (h *Handler) admit(from netip.Addr) bool {
	if h.Allowed != nil && !h.Allowed(from.Unmap()) {
		h.Stats.Foreign.Add(1)
		return false
	}
	if h.Limit != nil && !h.Limit.Allow(from, h.Limit.since(h.Clock.Mono())) {
		h.Stats.Limited.Add(1)
		return false
	}
	return true
}

// since is now as a duration from the first call.
func (l *ClientLimit) since(now clock.Mono) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.base.IsZero() {
		l.base = now
	}
	return now.Sub(l.base)
}

// SetRate changes the rate (clamped); the buckets keep their tokens up to the new burst.
func (l *ClientLimit) SetRate(qps int) {
	if l == nil {
		return
	}
	qps = min(max(qps, minQPS), maxQPS)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rate, l.burst = float64(qps), float64(2*qps)
}
