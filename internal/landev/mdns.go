//go:build !router

package landev

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"sync"
	"time"

	"nmb/internal/clock"
)

// mDNS names of LAN devices (package G2b, OPENS-1 item 4): the box only listens to the LAN's
// multicast DNS answers (RFC 6762) and keeps, per IPv4 address, the .local name a host announced
// for itself: an A record whose address is the packet's own source. It never asks, answers or
// repeats anything.
const (
	MaxMDNSNames = 256           // the cache's bound (the list shows at most MaxDevices)
	maxMDNSTTL   = 2 * time.Hour // a longer announced lifetime is cut to this
	maxJumps     = 16            // name compression pointers followed in one name
	maxRecords   = 64            // records read from one packet
	dnsHeader    = 12
	typeA        = 1
	classIN      = 1
	mdnsSuffix   = ".local"
)

// MDNSName is one name a host announced for its own address.
type MDNSName struct {
	Addr netip.Addr
	Name string        // without ".local"
	TTL  time.Duration // 0: the host withdrew it
}

// ParseMDNS reads the self-announced A records of an mDNS response from src. A query, a
// malformed packet or a record for another address gives nothing.
func ParseMDNS(b []byte, src netip.Addr) []MDNSName {
	if len(b) < dnsHeader || b[2]&0x80 == 0 || !src.Is4() {
		return nil
	}
	qd, an := int(binary.BigEndian.Uint16(b[4:])), int(binary.BigEndian.Uint16(b[6:]))
	ns, ar := int(binary.BigEndian.Uint16(b[8:])), int(binary.BigEndian.Uint16(b[10:]))
	off := dnsHeader
	for range qd {
		var ok bool
		if _, off, ok = readName(b, off); !ok || off+4 > len(b) {
			return nil
		}
		off += 4
	}
	var out []MDNSName
	for i := 0; i < min(an+ns+ar, maxRecords); i++ {
		r, next, ok := readRecord(b, off)
		if !ok {
			break
		}
		off = next
		if n, ok := r.selfName(src); ok {
			out = append(out, n)
		}
	}
	return out
}

type record struct {
	name       string
	typ, class uint16
	ttl        uint32
	data       []byte
}

func readRecord(b []byte, off int) (record, int, bool) {
	name, off, ok := readName(b, off)
	if !ok || off+10 > len(b) {
		return record{}, 0, false
	}
	r := record{name: name, typ: binary.BigEndian.Uint16(b[off:]), class: binary.BigEndian.Uint16(b[off+2:]) & 0x7fff,
		ttl: binary.BigEndian.Uint32(b[off+4:])}
	n := int(binary.BigEndian.Uint16(b[off+8:]))
	off += 10
	if off+n > len(b) {
		return record{}, 0, false
	}
	r.data = b[off : off+n]
	return r, off + n, true
}

// selfName: an IN A record of a .local name for src itself.
func (r record) selfName(src netip.Addr) (MDNSName, bool) {
	if r.typ != typeA || r.class != classIN || len(r.data) != 4 || netip.AddrFrom4([4]byte(r.data)) != src {
		return MDNSName{}, false
	}
	if len(r.name) <= len(mdnsSuffix) || !strings.EqualFold(r.name[len(r.name)-len(mdnsSuffix):], mdnsSuffix) {
		return MDNSName{}, false
	}
	host := r.name[:len(r.name)-len(mdnsSuffix)]
	if !hostChars(host) {
		return MDNSName{}, false
	}
	return MDNSName{Addr: src, Name: clip(host), TTL: min(time.Duration(r.ttl)*time.Second, maxMDNSTTL)}, true
}

// hostChars: letters, digits, '-', '_' and '.' only (no space, no control, no markup).
func hostChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// readName reads a (compressed) name at off; next is the offset after it in the packet.
func readName(b []byte, off int) (name string, next int, ok bool) {
	var sb strings.Builder
	next, jumps := -1, 0
	for {
		if off >= len(b) {
			return "", 0, false
		}
		l := int(b[off])
		switch {
		case l == 0:
			if next < 0 {
				next = off + 1
			}
			return sb.String(), next, sb.Len() <= 255
		case l&0xc0 == 0xc0:
			if off+1 >= len(b) || jumps == maxJumps {
				return "", 0, false
			}
			if next < 0 {
				next = off + 2
			}
			off, jumps = int(binary.BigEndian.Uint16(b[off:])&0x3fff), jumps+1
		case l&0xc0 != 0 || off+1+l > len(b) || sb.Len()+l > 255:
			return "", 0, false
		default:
			if sb.Len() > 0 {
				sb.WriteByte('.')
			}
			sb.Write(b[off+1 : off+1+l])
			off += 1 + l
		}
	}
}

// MDNSCache keeps the newest name per address for its lifetime, at most MaxMDNSNames; when full,
// the name that ends first goes. Safe for several goroutines.
type MDNSCache struct {
	mu sync.Mutex
	m  map[netip.Addr]mdnsEntry
}

type mdnsEntry struct {
	name  string
	until clock.Mono
}

// Put takes the names of one packet at now.
func (c *MDNSCache) Put(names []MDNSName, now clock.Mono) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[netip.Addr]mdnsEntry{}
	}
	for _, n := range names {
		if n.TTL <= 0 {
			delete(c.m, n.Addr)
			continue
		}
		if _, ok := c.m[n.Addr]; !ok && len(c.m) >= MaxMDNSNames {
			c.dropFirstLocked(now)
		}
		c.m[n.Addr] = mdnsEntry{name: n.Name, until: now.Add(n.TTL)}
	}
}

// dropFirstLocked removes the expired names, else the one that ends first.
func (c *MDNSCache) dropFirstLocked(now clock.Mono) {
	var first netip.Addr
	var end clock.Mono
	for a, e := range c.m {
		if now.Sub(e.until) >= 0 {
			delete(c.m, a)
			continue
		}
		if !first.IsValid() || e.until.Sub(end) < 0 {
			first, end = a, e.until
		}
	}
	if len(c.m) >= MaxMDNSNames {
		delete(c.m, first)
	}
}

// AddNames names the devices that have no name yet from names, marked with source.
func (l *List) AddNames(names map[netip.Addr]string, source string) {
	for i := range l.Devices {
		d := &l.Devices[i]
		if a, err := netip.ParseAddr(d.IP); err == nil && d.Name == "" && names[a] != "" {
			d.Name, d.Source = names[a], source
		}
	}
}

// Names are the names alive at now.
func (c *MDNSCache) Names(now clock.Mono) map[netip.Addr]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[netip.Addr]string{}
	for a, e := range c.m {
		if now.Sub(e.until) < 0 {
			out[a] = e.name
		}
	}
	return out
}
