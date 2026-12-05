//go:build !router

// Package cache keeps upstream answers for the DNS blocker (brief N-12 4.5.4, N12-R4): one whole
// message per key, no longer than its own TTL (negative answers: the SOA's, RFC 2308 5), capped
// by cache_ttl_max, TTLs counted down when served, bounded by entries and bytes (LRU).
package cache

import (
	"container/list"
	"sync"
	"time"

	"github.com/miekg/dns"

	"nmb/internal/clock"
)

// Bounds (brief N-12 4.5.4).
const (
	MaxEntries = 10000
	MaxBytes   = 8 << 20
)

// Key is what makes two questions the same answer.
type Key struct {
	Name        string // lower case
	Type, Class uint16
	RD, CD, AD  bool
	EDNS, DO    bool
}

type entry struct {
	key    Key
	wire   []byte
	stored clock.Mono
	ttl    time.Duration
}

// Cache is safe for concurrent use.
type Cache struct {
	Clock  clock.Clock
	MaxTTL time.Duration // 0: no cache

	mu    sync.Mutex
	order *list.List // front: most recently used
	byKey map[Key]*list.Element
	bytes int
}

// Put keeps a copy of answer m when the rules allow it.
func (c *Cache) Put(k Key, m *dns.Msg) {
	ttl := Lifetime(m)
	if c.MaxTTL <= 0 || ttl <= 0 {
		return
	}
	ttl = min(ttl, c.MaxTTL)
	w, err := m.Pack()
	if err != nil || len(w) > MaxBytes/64 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey == nil {
		c.order, c.byKey = list.New(), map[Key]*list.Element{}
	}
	c.drop(k)
	c.byKey[k] = c.order.PushFront(&entry{key: k, wire: w, stored: c.Clock.Mono(), ttl: ttl})
	c.bytes += len(w)
	for c.order.Len() > MaxEntries || c.bytes > MaxBytes {
		c.drop(c.order.Back().Value.(*entry).key)
	}
}

func (c *Cache) drop(k Key) {
	if el, ok := c.byKey[k]; ok {
		c.bytes -= len(el.Value.(*entry).wire)
		c.order.Remove(el)
		delete(c.byKey, k)
	}
}

// Get gives a fresh copy with every TTL lowered by its age; false when absent or expired
// (an entry with less than 1 s left is gone).
func (c *Cache) Get(k Key) (*dns.Msg, bool) {
	c.mu.Lock()
	el, ok := c.byKey[k]
	if !ok {
		c.mu.Unlock()
		return nil, false
	}
	e := el.Value.(*entry)
	age := c.Clock.Mono().Sub(e.stored)
	if e.ttl-age < time.Second {
		c.drop(k)
		c.mu.Unlock()
		return nil, false
	}
	c.order.MoveToFront(el)
	w := e.wire
	c.mu.Unlock()
	m := new(dns.Msg)
	if m.Unpack(w) != nil {
		return nil, false
	}
	lower(m, uint32(age/time.Second)) // #nosec G115 -- age is below the TTL cap of a day
	return m, true
}

// Len is the number of entries.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.order == nil {
		return 0
	}
	return c.order.Len()
}

func lower(m *dns.Msg, by uint32) {
	for _, sec := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range sec {
			if h := rr.Header(); h.Rrtype != dns.TypeOPT {
				h.Ttl -= min(h.Ttl, by)
			}
		}
	}
}

// Lifetime is how long m may be kept: only NOERROR and NXDOMAIN without TC; the smallest TTL of
// the answer and authority records; a negative answer (NXDOMAIN, or NOERROR without answers)
// lives min(SOA TTL, SOA MINIMUM) and is not kept without a SOA. 0: not kept.
func Lifetime(m *dns.Msg) time.Duration {
	if m.Truncated || (m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError) {
		return 0
	}
	if m.Rcode == dns.RcodeNameError || len(m.Answer) == 0 {
		for _, rr := range m.Ns {
			if soa, ok := rr.(*dns.SOA); ok {
				return time.Duration(min(soa.Hdr.Ttl, soa.Minttl)) * time.Second
			}
		}
		return 0
	}
	least := ^uint32(0)
	for _, sec := range [][]dns.RR{m.Answer, m.Ns} {
		for _, rr := range sec {
			least = min(least, rr.Header().Ttl)
		}
	}
	return time.Duration(least) * time.Second
}
