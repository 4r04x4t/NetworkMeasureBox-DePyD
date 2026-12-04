//go:build !router

package svc

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"nmb/internal/adblock/serve"
)

// LANFile is what nmb-netd publishes while router mode runs: the LAN link and the box's address
// on it (world-readable, written by netd only). Its absence means no trusted LAN: no listener.
const LANFile = "/run/nmb-netd/lan.json"

// LAN is the published LAN.
type LAN struct {
	Link string `json:"link"`
	Addr string `json:"addr"` // the box's address with its prefix
	// The owner's upstream choice (nmb-netd's dnsplan.go): Upstreams for dns_mode custom (none:
	// the line's resolvers), Fallback when none of them is usable (none: no fallback).
	Upstreams []string `json:"upstreams,omitempty"`
	Fallback  []string `json:"fallback,omitempty"`
	// Segments are more LAN segments the forwarder serves (the box's Wi-Fi access point), each
	// with its link and the box's address on it.
	Segments []Segment `json:"segments,omitempty"`
}

// Segment is one more LAN segment.
type Segment struct {
	Link string `json:"link"`
	Addr string `json:"addr"`
	Role string `json:"role,omitempty"` // "guest": served, but never sees the owner's local records (G4a)
}

// MaxSegments bounds the file's segments.
const MaxSegments = 4

// segmentOK is the check of a published link and address.
func segmentOK(link, addr string) bool {
	if link == "" || len(link) > 15 {
		return false
	}
	p, err := netip.ParsePrefix(addr)
	return err == nil && p.Addr().Is4() && !p.Addr().IsLoopback() && !p.Addr().IsUnspecified()
}

// ExtraSegments are the file's checked segments other than the LAN (a bad list is no list).
func (l LAN) ExtraSegments() []LAN {
	if len(l.Segments) > MaxSegments {
		return nil
	}
	var out []LAN
	for _, sg := range l.Segments {
		if !segmentOK(sg.Link, sg.Addr) || sg.Link == l.Link {
			return nil
		}
		out = append(out, LAN{Link: sg.Link, Addr: sg.Addr})
	}
	return out
}

// maxUpstreams bounds each list of the file.
const maxUpstreams = 8

// addrs parses a list of the file; a bad or long list is no list.
func addrs(ss []string) []netip.Addr {
	if len(ss) > maxUpstreams {
		return nil
	}
	var out []netip.Addr
	for _, s := range ss {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return nil
		}
		out = append(out, a)
	}
	return out
}

// UpstreamAddrs and FallbackAddrs are the file's checked lists.
func (l LAN) UpstreamAddrs() []netip.Addr { return addrs(l.Upstreams) }

// FallbackAddrs is the fallback list.
func (l LAN) FallbackAddrs() []netip.Addr { return addrs(l.Fallback) }

// ReadLAN reads the file as untrusted input.
func ReadLAN(path string) (LAN, bool) {
	b, err := readFile(path, 4096)
	var l LAN
	if err != nil || json.Unmarshal(b, &l) != nil || !segmentOK(l.Link, l.Addr) {
		return LAN{}, false
	}
	return l, true
}

// listeners are the sockets on the current LAN.
type listeners struct {
	mu     sync.Mutex
	lan    LAN
	udp    *net.UDPConn
	tcp    *net.TCPListener
	cancel context.CancelFunc
	wg     sync.WaitGroup
	err    bool
}

// follow makes the sockets match want: closed when there is no LAN, moved when it changed.
func (ls *listeners) follow(ctx context.Context, want LAN, ok bool, h *serve.Handler) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ok && ls.udp != nil && ls.lan.Link == want.Link && ls.lan.Addr == want.Addr {
		return
	}
	ls.closeLocked()
	if !ok {
		ls.err = false
		return
	}
	udp, tcp, err := bind(ctx, want)
	if err != nil {
		ls.err = true
		return
	}
	lctx, cancel := context.WithCancel(ctx)
	ls.lan, ls.udp, ls.tcp, ls.cancel, ls.err = want, udp, tcp, cancel, false
	ls.wg.Add(2)
	go func() { defer ls.wg.Done(); h.UDP(lctx, udp) }()
	go func() { defer ls.wg.Done(); h.TCP(lctx, tcp) }()
}

func (ls *listeners) closeLocked() {
	if ls.udp == nil {
		return
	}
	ls.cancel()
	_ = ls.udp.Close()
	_ = ls.tcp.Close()
	ls.wg.Wait()
	ls.udp, ls.tcp, ls.lan = nil, nil, LAN{}
}

func (ls *listeners) close() {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.closeLocked()
}

// where gives the listening link and address ("" when none) and whether binding failed.
func (ls *listeners) where() (LAN, bool) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.lan, ls.err
}

// bind opens UDP and TCP port 53 on the LAN address, bound to the LAN link: never the wildcard
// address, never SO_REUSEPORT (brief N-12 4.1.1).
func bind(ctx context.Context, l LAN) (*net.UDPConn, *net.TCPListener, error) {
	p, _ := netip.ParsePrefix(l.Addr)
	at := netip.AddrPortFrom(p.Addr(), 53).String()
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) { serr = unix.BindToDevice(int(fd), l.Link) }); err != nil { // #nosec G115 -- a descriptor
			return err
		}
		return serr
	}}
	pc, err := lc.ListenPacket(ctx, "udp4", at)
	if err != nil {
		return nil, nil, err
	}
	tl, err := lc.Listen(ctx, "tcp4", at)
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	return pc.(*net.UDPConn), tl.(*net.TCPListener), nil
}
