// Package librespeed is the LibreSpeed speed test engine of the general native build (package
// M-17, brief docs/briefs/M-17.md): server list (built-in table, the public servers.php list
// with a bounded cached fetch, the owner's servers), choice by TCP connect time, then HTTP ping,
// download (GET garbage.php) and upload (POST empty.php) in a fixed window, over HTTPS with a
// verified certificate, or plain HTTP only for a server that declares it.
package librespeed

import (
	"errors"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Server is one LibreSpeed backend.
type Server struct {
	ID      int    // list id; 0 for the owner's servers
	Name    string // list name ("City, Country (Sponsor)"); "own server" for the owner's
	Sponsor string
	Host    string // DNS name or address, no brackets
	Port    uint16 // 0 = scheme default
	HTTPS   bool   // https offered
	HTTPOK  bool   // plain http offered (declared, or probed for the built-in table)
	Base    string // absolute path of the backend, "/" at least
	DL      string // relative paths
	UL      string
	Ping    string
	GetIP   string
	Own     bool
}

// Field bounds (brief M-17 3.2).
const (
	maxPath  = 128
	maxName  = 64
	maxURL   = 512
	maxField = 256
)

var errBadServer = errors.New("librespeed: server entry not allowed")

// ParseServerURL reads a server base URL: https://, http:// or scheme-relative // (then
// https). No userinfo, query or fragment; the path keeps the allowed characters. A list entry
// (own false) must name a public host; the owner's own may name a LAN host.
func ParseServerURL(raw string, own bool) (Server, error) {
	if raw == "" || len(raw) > maxURL || !asciiVisible(raw) {
		return Server{}, errBadServer
	}
	u, err := parseBare(raw)
	if err != nil {
		return Server{}, err
	}
	s := Server{HTTPS: u.Scheme == "https", HTTPOK: u.Scheme == "http", Own: own}
	if !s.HTTPS && !s.HTTPOK {
		return Server{}, errBadServer
	}
	if s.Host, s.Port, err = hostPort(u, own); err != nil {
		return Server{}, err
	}
	s.Base = "/" + strings.Trim(u.Path, "/")
	if !goodPath(strings.TrimPrefix(s.Base, "/"), true) {
		return Server{}, errBadServer
	}
	return s, nil
}

// parseBare parses a URL without userinfo, query or fragment; "//" means https.
func parseBare(raw string) (*url.URL, error) {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	if strings.ContainsAny(raw, "?#") {
		return nil, errBadServer
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" {
		return nil, errBadServer
	}
	return u, nil
}

// hostPort checks the host and port of u.
func hostPort(u *url.URL, own bool) (string, uint16, error) {
	host, ps := u.Hostname(), u.Port()
	var port uint16
	if ps != "" || strings.HasSuffix(u.Host, ":") {
		v, err := strconv.Atoi(ps)
		if err != nil || v < 1 || v > 65535 {
			return "", 0, errBadServer
		}
		port = uint16(v) // #nosec G115 -- bounded above
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" || !addrAllowed(addr, own) {
			return "", 0, errBadServer
		}
		return addr.String(), port, nil
	}
	if !dnsName(host) || (!own && localName(host)) {
		return "", 0, errBadServer
	}
	return strings.ToLower(host), port, nil
}

// addrAllowed: list entries only public unicast; the owner's also private and link-local.
func addrAllowed(a netip.Addr, own bool) bool {
	a = a.Unmap()
	if a.IsUnspecified() || a.IsMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	if own {
		return true
	}
	return !a.IsLoopback() && !a.IsPrivate() && !a.IsLinkLocalUnicast() && a.IsGlobalUnicast()
}

func localName(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
		!strings.Contains(h, ".")
}

// dnsName says whether h is a DNS name of letters, digits, '-' and '.' labels (1..63 each).
func dnsName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range []byte(label) {
			if !isAlnum(c) && c != '-' {
				return false
			}
		}
	}
	return true
}

func isAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// goodPath says whether p uses only [A-Za-z0-9._~/-], has no "..", is relative and at most
// maxPath bytes. empty tells whether "" is allowed (a base path may be empty).
func goodPath(p string, empty bool) bool {
	if p == "" {
		return empty
	}
	if len(p) > maxPath || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return false
	}
	for _, c := range []byte(p) {
		if !isAlnum(c) && !strings.ContainsRune("._~/-", rune(c)) {
			return false
		}
	}
	return true
}

// goodText says whether a name is printable UTF-8 of at most maxName runes.
func goodText(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxName {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return false
		}
	}
	return true
}

func asciiVisible(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// target is the request target of a relative endpoint path.
func (s Server) target(rel string) string { return path.Join(s.Base, rel) }

// hostHeader is the Host header value and dial address.
func (s Server) hostHeader(https bool) (header, address string) {
	h := s.Host
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}
	port := s.Port
	def := uint16(80)
	if https {
		def = 443
	}
	if port == 0 {
		port = def
	}
	address = h + ":" + strconv.Itoa(int(port))
	if port == def {
		return h, address
	}
	return address, address
}

// key is the server's identity for choice and logs: host and port.
func (s Server) key() string { _, a := s.hostHeader(s.HTTPS); return a }

// location is the place part of a list name ("Frankfurt, Germany (Clouvider)" -> "Frankfurt,
// Germany"), "" when the name has no sponsor part.
func (s Server) location() string {
	i := strings.LastIndex(s.Name, " (")
	if i <= 0 || !strings.HasSuffix(s.Name, ")") || s.Own {
		return ""
	}
	return s.Name[:i]
}
