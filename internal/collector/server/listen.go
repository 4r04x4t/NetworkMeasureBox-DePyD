//go:build !router

package server

import (
	"crypto/tls"
	"net"
	"net/netip"
	"sync"
)

// Connection limits (brief 5.8).
const (
	MaxConns        = 512
	MaxConnsPerAddr = 32
)

// limitListener closes a new connection at once when the listener holds MaxConns, or its
// address (/32, /64) holds MaxConnsPerAddr. Loopback peers (a proxy) count only in the total.
type limitListener struct {
	net.Listener
	mu    sync.Mutex
	total int
	per   map[string]int
}

// LimitListener wraps l with the connection limits.
func LimitListener(l net.Listener) net.Listener {
	return &limitListener{Listener: l, per: map[string]int{}}
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		key := connKey(c)
		if l.enter(key) {
			return &limitConn{Conn: c, l: l, key: key}, nil
		}
		_ = c.Close()
	}
}

func connKey(c net.Conn) string {
	ap, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil || ap.Addr().Unmap().IsLoopback() {
		return ""
	}
	return addrKey(ap.Addr())
}

func (l *limitListener) enter(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= MaxConns || key != "" && l.per[key] >= MaxConnsPerAddr {
		return false
	}
	l.total++
	if key != "" {
		l.per[key]++
	}
	return true
}

func (l *limitListener) leave(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total--
	if key == "" {
		return
	}
	if l.per[key]--; l.per[key] <= 0 {
		delete(l.per, key)
	}
}

type limitConn struct {
	net.Conn
	l    *limitListener
	key  string
	once sync.Once
}

func (c *limitConn) Close() error {
	c.once.Do(func() { c.l.leave(c.key) })
	return c.Conn.Close()
}

// TLSConfig is the server's TLS: 1.2 or newer, Go's default suites, only http/1.1.
func TLSConfig(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"http/1.1"},
	}
}
