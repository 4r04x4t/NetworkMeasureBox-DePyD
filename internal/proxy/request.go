//go:build !router

package proxy

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// HeaderMax bounds the request head (request line and headers).
const HeaderMax = 8 << 10

// Request is a parsed CONNECT head.
type Request struct {
	Host string // a DNS name or an address literal (no brackets)
	Port uint16
	User string
	Pass string
	Auth bool // a Basic Proxy-Authorization header was there
}

// Refusals of the head, each one HTTP status.
var (
	ErrTooLarge  = errors.New("proxy: head too large")   // 431
	ErrMethod    = errors.New("proxy: not CONNECT")      // 405
	ErrBadTarget = errors.New("proxy: bad target")       // 400
	ErrBadHead   = errors.New("proxy: bad request head") // 400
)

// ReadHead reads the head up to CRLFCRLF (split across reads is fine), at most HeaderMax bytes.
func ReadHead(r *bufio.Reader) ([]byte, error) {
	var head []byte
	for {
		line, err := r.ReadSlice('\n')
		head = append(head, line...)
		if len(head) > HeaderMax {
			return nil, ErrTooLarge
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if bytes.Equal(line, []byte("\r\n")) || bytes.Equal(line, []byte("\n")) {
			return head, nil
		}
	}
}

// ParseHead parses a CONNECT head (RFC 9110 9.3.6: the target is authority form host:port).
func ParseHead(head []byte) (Request, error) {
	lines := strings.Split(strings.TrimRight(string(head), "\r\n"), "\n")
	parts := strings.Split(strings.TrimRight(lines[0], "\r"), " ")
	if len(parts) != 3 || !strings.HasPrefix(parts[2], "HTTP/1.") {
		return Request{}, ErrBadHead
	}
	if parts[0] != "CONNECT" {
		return Request{}, ErrMethod
	}
	var r Request
	host, port, ok := splitTarget(parts[1])
	if !ok {
		return Request{}, ErrBadTarget
	}
	r.Host, r.Port = host, port
	seen := false
	for _, l := range lines[1:] {
		l = strings.TrimRight(l, "\r")
		k, v, ok := strings.Cut(l, ":")
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return Request{}, ErrBadHead
		}
		if strings.EqualFold(k, "Proxy-Authorization") {
			if seen {
				return Request{}, ErrBadHead // two credentials: refused, not guessed
			}
			seen = true
			r.User, r.Pass, r.Auth = basic(strings.TrimSpace(v))
		}
	}
	return r, nil
}

func basic(v string) (string, string, bool) {
	scheme, cred, ok := strings.Cut(v, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cred))
	if err != nil || len(b) > 512 {
		return "", "", false
	}
	u, p, ok := strings.Cut(string(b), ":")
	return u, p, ok
}

func splitTarget(t string) (string, uint16, bool) {
	var host, ps string
	if strings.HasPrefix(t, "[") {
		end := strings.Index(t, "]")
		if end < 0 || !strings.HasPrefix(t[end+1:], ":") {
			return "", 0, false
		}
		host, ps = t[1:end], t[end+2:]
		if a, err := netip.ParseAddr(host); err != nil || !a.Is6() || a.Zone() != "" {
			return "", 0, false
		}
	} else {
		i := strings.LastIndex(t, ":")
		if i < 0 {
			return "", 0, false
		}
		host, ps = t[:i], t[i+1:]
		if _, err := netip.ParseAddr(host); err != nil && !hostOK(host) {
			return "", 0, false
		}
	}
	p, err := strconv.ParseUint(ps, 10, 16)
	if err != nil || p == 0 || ps[0] == '0' || ps[0] == '+' {
		return "", 0, false
	}
	return strings.ToLower(strings.TrimSuffix(host, ".")), uint16(p), true
}

// hostOK is a DNS name: labels of letters, digits and hyphens, 1..63 each, 253 in all.
func hostOK(h string) bool {
	h = strings.TrimSuffix(h, ".")
	if h == "" || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if !labelOK(l) {
			return false
		}
	}
	return true
}

// labelOK: 1..63 letters, digits, hyphens and underscores, not starting or ending '-'.
func labelOK(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := range len(l) {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
