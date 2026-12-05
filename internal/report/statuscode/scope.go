package statuscode

import (
	"math/bits"
	"strings"

	"nmb/internal/speedstore"
)

// Scope says what a speed test measured: the ISP's line or the local network.
type Scope string

// The scopes (status_codes.py@ad3758c:25-38).
const (
	ScopeInternet Scope = "internet"
	ScopeLAN      Scope = "lan"
)

// IsLocal is C-05's address rule (KF-0315: one table), passed in: true for an address of the
// local network. It gets the bare host text and must refuse anything that is no address.
type IsLocal func(host string) bool

// Length caps of the stored texts (brief 6).
const (
	maxIfaceLen = 15
	maxHostLen  = 255
)

const (
	sourceLocal = "local"
	engineIperf = "iperf3"
)

// ScopeOf gives the row's scope: lan when the client address source is local, or for an iPerf3
// test against a server with a local address ("host:port" split; a bare IPv6 address kept;
// "[v6]:port" unbracketed). A nil isLocal judges no address local.
func ScopeOf(r speedstore.Row, isLocal IsLocal) Scope {
	if r.ClientIPSource != nil && *r.ClientIPSource == sourceLocal {
		return ScopeLAN
	}
	if r.Engine != engineIperf || r.ServerHost == nil || isLocal == nil {
		return ScopeInternet
	}
	host := hostOf(*r.ServerHost)
	if host != "" && isLocal(host) {
		return ScopeLAN
	}
	return ScopeInternet
}

// hostOf strips the port of a stored server host, as Python does, and the brackets of
// "[v6]:port" (Python left those in and so never saw such a host as local).
func hostOf(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxHostLen {
		return ""
	}
	if strings.HasPrefix(s, "[") {
		if i := strings.IndexByte(s, ']'); i > 0 {
			return s[1:i]
		}
		return ""
	}
	if strings.Count(s, ":") == 1 {
		s, _, _ = strings.Cut(s, ":")
	}
	return s
}

// wifiPrefixes are Python's interface name prefixes (status_codes.py@ad3758c:21); wwan (mobile)
// is never Wi-Fi.
func wifiPrefixes() [6]string { return [...]string{"wlan", "wlp", "wl", "ath", "ra", "mlan"} }

// IsWiFiIface reports whether the interface name is a Wi-Fi interface by name (owner question
// Q3: no stored wireless flag exists yet, so the name rule decides).
func IsWiFiIface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" || len(n) > maxIfaceLen || strings.HasPrefix(n, "wwan") {
		return false
	}
	for _, p := range wifiPrefixes() {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// mulLess reports a*b < c*d exactly (128-bit products).
func mulLess(a, b, c, d uint64) bool {
	h1, l1 := bits.Mul64(a, b)
	h2, l2 := bits.Mul64(c, d)
	return h1 < h2 || (h1 == h2 && l1 < l2)
}

// u64 returns a non-negative value as unsigned; callers pass only values checked >= 0.
func u64(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}
