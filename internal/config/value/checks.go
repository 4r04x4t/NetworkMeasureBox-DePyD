package value

import (
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"nmb/internal/config/schema"
)

// The row checks of keys.json ("checks") that a value alone decides. Checks that need a fact of
// the running box (country_data, wifi_country's database, addon_installed, zone_known,
// remote_log_target, matches_provider, ula's other ranges) are the store's or their owners' and
// are not decided here: run-time facts are never guessed.

// Codes of the row checks.
const (
	CodeWeak = "weak_value"
)

// WeakValues are the values never accepted as a password (spec/config/weak-values.json; a test
// compares the two).
func WeakValues() []string { return []string{"NetworkMeasureBox123"} }

// Limits of the row checks.
const (
	passMinChars = 12
	passMaxChars = 256
	nameMaxBytes = 64
)

func rowChecks() map[string]func(string) (string, string) {
	return map[string]func(string) (string, string){
		"not_weak":              notWeak,
		"characters_12_256":     charCount,
		"no_surrounding_space":  textRule(func(s string) bool { return strings.TrimSpace(s) == s }, CodeType),
		"no_double_quote":       textRule(func(s string) bool { return !strings.Contains(s, `"`) }, CodeType),
		"printable_ascii":       textRule(func(s string) bool { return printableASCII(s, true) }, CodeType),
		"name_chars":            textRule(nameChars, CodeType),
		"addon_id":              textRule(addonID, CodeType),
		"zone_chars":            textRule(zoneChars, CodeType),
		"country_alpha2":        upperLetters,
		"wifi_country":          wifiCountry,
		"unicast_host":          addrRule(unicastHost, CodeRange),
		"private_v4":            addrRule(func(a netip.Addr) bool { return a.Is4() && a.IsPrivate() }, CodeRange),
		"not_network_address":   prefixRule(func(p netip.Prefix) bool { return p.Addr() != p.Masked().Addr() }),
		"not_broadcast_address": prefixRule(notBroadcast),
		"network_address_24":    textRule(func(s string) bool { return strings.HasSuffix(s, ".0") }, CodeType),
	}
}

// applyChecks runs the row's checks on a value its type accepted; "" is never checked (the row
// says whether "" is allowed).
func applyChecks(k schema.Key, r Result) Result {
	if !r.OK || r.Text == "" {
		return r
	}
	all := rowChecks()
	for _, name := range k.Checks {
		f, ok := all[name]
		if !ok {
			continue // a run-time check: the store's or the owner's
		}
		text, code := f(r.Text)
		if code != "" {
			return fail(code)
		}
		r.Text = text
	}
	return r
}

func textRule(ok func(string) bool, code string) func(string) (string, string) {
	return func(s string) (string, string) {
		if !ok(s) {
			return s, code
		}
		return s, ""
	}
}

func notWeak(s string) (string, string) {
	for _, w := range WeakValues() {
		if s == w {
			return s, CodeWeak
		}
	}
	return s, ""
}

// charCount counts characters as Python's len does (code points).
func charCount(s string) (string, string) {
	if n := utf8.RuneCountInString(s); n < passMinChars || n > passMaxChars {
		return s, CodeLength
	}
	return s, ""
}

// nameChars: [A-Za-z0-9._-]{1,64} (O-F04-144).
func nameChars(s string) bool {
	if s == "" || len(s) > nameMaxBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// addonID: lower-case letters, digits and "-", starting with a letter.
func addonID(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// zoneChars: an IANA zone name's characters.
func zoneChars(s string) bool {
	if strings.HasPrefix(s, "/") || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("/_+-", c) >= 0) {
			return false
		}
	}
	return true
}

func upperLetters(s string) (string, string) {
	if len(s) != 2 || !lettersOnly(strings.ToLower(s)) {
		return s, CodeType
	}
	return strings.ToUpper(s), ""
}

// wifiCountry: "00" or two letters, written in upper case; whether the regulatory database has
// the code is a run-time fact (REQ-CL-0027).
func wifiCountry(s string) (string, string) {
	if s == "00" {
		return s, ""
	}
	return upperLetters(s)
}

func addrRule(ok func(netip.Addr) bool, code string) func(string) (string, string) {
	return func(s string) (string, string) {
		text, _, _ := strings.Cut(s, "/") // the address of a CIDR in interface form
		a, err := netip.ParseAddr(text)
		if err != nil || !ok(a) {
			return s, code
		}
		return s, ""
	}
}

// unicastHost: a unicast address a host may have (not unspecified, loopback, multicast,
// link-local or the limited broadcast).
func unicastHost(a netip.Addr) bool {
	bcast := netip.AddrFrom4([4]byte{255, 255, 255, 255})
	return !(a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a == bcast)
}

func prefixRule(ok func(netip.Prefix) bool) func(string) (string, string) {
	return func(s string) (string, string) {
		p, err := netip.ParsePrefix(s)
		if err != nil || !ok(p) {
			return s, CodeType
		}
		return s, ""
	}
}

func notBroadcast(p netip.Prefix) bool {
	if !p.Addr().Is4() || p.Bits() >= 31 {
		return true
	}
	b := p.Addr().As4()
	host := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	mask := uint32(1)<<(32-p.Bits()) - 1
	return host&mask != mask
}

// Lease limits of dnsmasq (O-F04-131): at least 2 minutes, at most a year, at most 10 digits.
const (
	leaseMinSeconds = 120
	leaseMaxSeconds = 365 * 24 * 3600
	leaseMaxDigits  = 10
)

// checkLease: "infinite" or digits with an optional unit s, m, h, d, w; written in lower case.
func checkLease(_ schema.Key, s string) Result {
	s = strings.ToLower(s)
	if s == "infinite" {
		return good(s)
	}
	units := map[byte]int64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400, 'w': 604800}
	body, mult := s, int64(1)
	if m, ok := units[s[len(s)-1]]; ok {
		body, mult = s[:len(s)-1], m
	}
	if body == "" || strings.Trim(body, "0123456789") != "" {
		return fail(CodeType)
	}
	if len(body) > leaseMaxDigits {
		return fail(CodeRange)
	}
	n, err := strconv.ParseInt(body, 10, 64)
	if err != nil || n*mult < leaseMinSeconds || n*mult > leaseMaxSeconds {
		return fail(CodeRange)
	}
	return good(s)
}

// checkTime: RFC 3339 with an offset is written UTC; a zone-less Python ISO time is kept as
// written (O-F04-147).
func checkTime(_ schema.Key, s string) Result {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return good(t.UTC().Format(time.RFC3339Nano))
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999"} {
		if _, err := time.Parse(layout, s); err == nil {
			return good(s)
		}
	}
	return fail(CodeType)
}
