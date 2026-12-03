package dhcpd

import (
	"net/netip"
	"sync"
	"time"
)

// Limits of the pool.
const (
	MaxLeases   = 4096
	offerHold   = time.Minute
	declineHold = 10 * time.Minute
	maxScan     = 1 << 16
)

// Lease is one client's address. Expires zero: infinite.
type Lease struct {
	MAC     [6]byte
	IP      netip.Addr
	Expires time.Time
	Offered bool   // offered, not yet requested
	Host    string // the client's host name (option 12), cleaned
}

// Pool hands out start..end of the LAN's subnet; the box's own address is never given.
type Pool struct {
	Start, End, Self netip.Addr
	Lease            time.Duration
	Now              func() time.Time

	mu       sync.Mutex
	byMAC    map[[6]byte]*Lease
	byIP     map[netip.Addr]*Lease
	declined map[netip.Addr]time.Time
}

func (p *Pool) init() {
	if p.byMAC == nil {
		p.byMAC, p.byIP, p.declined = map[[6]byte]*Lease{}, map[netip.Addr]*Lease{}, map[netip.Addr]time.Time{}
	}
}

func (p *Pool) inRange(a netip.Addr) bool {
	return a.Is4() && !a.Less(p.Start) && !p.End.Less(a) && a != p.Self
}

func (p *Pool) live(l *Lease, now time.Time) bool {
	return l.Expires.IsZero() || now.Before(l.Expires)
}

func (p *Pool) free(a netip.Addr, mac [6]byte, now time.Time) bool {
	if !p.inRange(a) {
		return false
	}
	if t, ok := p.declined[a]; ok && now.Before(t) {
		return false
	}
	l := p.byIP[a]
	return l == nil || l.MAC == mac || !p.live(l, now)
}

func (p *Pool) set(mac [6]byte, a netip.Addr, until time.Time, offered bool) *Lease {
	host := ""
	if old := p.byMAC[mac]; old != nil {
		delete(p.byIP, old.IP)
		host = old.Host
	}
	if other := p.byIP[a]; other != nil {
		delete(p.byMAC, other.MAC)
	}
	l := &Lease{MAC: mac, IP: a, Expires: until, Offered: offered, Host: host}
	p.byMAC[mac], p.byIP[a] = l, l
	return l
}

// Offer picks an address for mac: its own lease, the requested one when free, else the first
// free one. false: the pool is full.
func (p *Pool) Offer(mac [6]byte, req netip.Addr) (netip.Addr, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	now := p.Now()
	a, ok := p.pick(mac, req, now)
	if !ok {
		return netip.Addr{}, false
	}
	if l := p.byMAC[mac]; l != nil && l.IP == a && !l.Offered {
		return a, true // a committed lease stays as it is
	}
	_ = p.set(mac, a, now.Add(offerHold), true)
	return a, true
}

func (p *Pool) pick(mac [6]byte, req netip.Addr, now time.Time) (netip.Addr, bool) {
	if l := p.byMAC[mac]; l != nil && p.free(l.IP, mac, now) {
		return l.IP, true
	}
	if req.IsValid() && p.free(req, mac, now) {
		return req, true
	}
	if len(p.byMAC) >= MaxLeases {
		p.sweep(now)
		if len(p.byMAC) >= MaxLeases {
			return netip.Addr{}, false
		}
	}
	a := p.Start
	for i := 0; i < maxScan && a.IsValid() && !p.End.Less(a); i, a = i+1, a.Next() {
		if p.free(a, mac, now) {
			return a, true
		}
	}
	return netip.Addr{}, false
}

func (p *Pool) sweep(now time.Time) {
	for mac, l := range p.byMAC {
		if !p.live(l, now) {
			delete(p.byMAC, mac)
			delete(p.byIP, l.IP)
		}
	}
}

// Commit gives mac the address a for the lease time; false (a NAK) when a is not the pool's or
// another client holds it. host, when not empty, is the client's name for the owner's page.
func (p *Pool) Commit(mac [6]byte, a netip.Addr, host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	now := p.Now()
	if !p.free(a, mac, now) {
		return false
	}
	if _, known := p.byMAC[mac]; !known && len(p.byMAC) >= MaxLeases {
		p.sweep(now)
		if len(p.byMAC) >= MaxLeases {
			return false
		}
	}
	var until time.Time
	if p.Lease > 0 {
		until = now.Add(p.Lease)
	}
	l := p.set(mac, a, until, false)
	if host != "" {
		l.Host = host
	}
	return true
}

// Release ends mac's lease of a.
func (p *Pool) Release(mac [6]byte, a netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	if l := p.byMAC[mac]; l != nil && l.IP == a {
		delete(p.byMAC, mac)
		delete(p.byIP, a)
	}
}

// Decline keeps a out of the pool for a while (a client found it in use).
func (p *Pool) Decline(mac [6]byte, a netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	if l := p.byMAC[mac]; l == nil || l.IP != a {
		return
	}
	delete(p.byMAC, mac)
	delete(p.byIP, a)
	p.declined[a] = p.Now().Add(declineHold)
}

// Leases is a copy of the committed, live leases.
func (p *Pool) Leases() []Lease {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	now := p.Now()
	var out []Lease
	for _, l := range p.byMAC {
		if !l.Offered && p.live(l, now) {
			out = append(out, *l)
		}
	}
	return out
}

// Restore takes leases kept across a restart; ones outside the pool or expired are dropped.
func (p *Pool) Restore(ls []Lease) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.init()
	now := p.Now()
	for _, l := range ls {
		if len(p.byMAC) < MaxLeases && p.free(l.IP, l.MAC, now) && p.live(&l, now) {
			p.set(l.MAC, l.IP, l.Expires, false).Host = cleanHost([]byte(l.Host))
		}
	}
}
