//go:build !router

// Package dyndns is the dynamic DNS updater of the general build (brief GAPS 2; Python
// nmb/netd/duckdns.py): one HTTPS GET to DuckDNS or dynv6 each interval and on request, with the
// owner's domain and token. The token is a secret: it is in the request's address only, which is
// never logged, returned or put in an error; a transport error is reduced to a code.
//
// The public address sent is the owner's custom one when set; otherwise none, and the provider
// takes the request's source address (no third-party "what is my address" service is asked).
package dyndns

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// The providers and their update addresses.
const (
	ProviderDuckDNS = "duckdns"
	ProviderDynv6   = "dynv6"
	duckURL         = "https://www.duckdns.org/update"
	dynv6URL        = "https://dynv6.com/api/update"
	duckSuffix      = ".duckdns.org"
	maxDomain       = 253
	maxDynv6Token   = 128
)

// The results (states are data, never text).
const (
	ResultOK            = "ok"
	ResultNoChange      = "nochange"
	ResultRefused       = "refused"
	ResultUnreachable   = "unreachable"
	ResultBadAnswer     = "bad_answer"
	ResultNotConfigured = "not_configured"
	ResultOff           = "off"
)

// Settings are the duckdns.* keys.
type Settings struct {
	Enabled     bool
	Provider    string
	Domain      string
	Token       string
	IntervalMin int64
	CustomIP    string // IPv4 or ""
	CustomIPv6  string // IPv6 or ""
	IPv6Mode    string // auto, custom, none
}

// Ready reports whether an update can be sent: provider, domain and token valid together.
func (s Settings) Ready() bool {
	return ValidDomain(s.Provider, s.Domain) && ValidToken(s.Provider, s.Token)
}

// ValidToken is the token's form for its provider: DuckDNS a UUID (8-4-4-4-12 hex), dynv6 1-128
// of A-Z a-z 0-9 _ -.
func ValidToken(provider, t string) bool {
	switch provider {
	case ProviderDuckDNS:
		return uuid(t)
	case ProviderDynv6:
		return t != "" && len(t) <= maxDynv6Token && strings.Trim(t, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") == ""
	}
	return false
}

func uuid(t string) bool {
	if len(t) != 36 {
		return false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// ValidDomain checks the form: for DuckDNS one label (a trailing ".duckdns.org" allowed), for dynv6 a DNS name of
// at least two labels; lower-case letters, digits and "-" only.
func ValidDomain(provider, d string) bool {
	switch provider {
	case ProviderDuckDNS:
		return label(strings.TrimSuffix(d, duckSuffix))
	case ProviderDynv6:
		parts := strings.Split(d, ".")
		if len(d) > maxDomain || len(parts) < 2 {
			return false
		}
		for _, p := range parts {
			if !label(p) {
				return false
			}
		}
		return true
	}
	return false
}

func label(s string) bool {
	if s == "" || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	return strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// FQDN is the name the update keeps current.
func (s Settings) FQDN() string {
	if s.Provider == ProviderDuckDNS {
		return strings.TrimSuffix(s.Domain, duckSuffix) + duckSuffix
	}
	return s.Domain
}

// addrs are the addresses sent: the custom IPv4 when valid, the custom IPv6 only in mode custom.
func (s Settings) addrs() (v4, v6 string) {
	if a, err := netip.ParseAddr(s.CustomIP); err == nil && a.Is4() {
		v4 = a.String()
	}
	if a, err := netip.ParseAddr(s.CustomIPv6); err == nil && a.Is6() && !a.Is4In6() && s.IPv6Mode == "custom" {
		v6 = a.String()
	}
	return v4, v6
}

// RequestURL is the update's address (it holds the token: never log it). False when the settings
// are not Ready.
func RequestURL(s Settings) (string, bool) {
	if !s.Ready() {
		return "", false
	}
	v4, v6 := s.addrs()
	q := url.Values{}
	base := duckURL
	if s.Provider == ProviderDuckDNS {
		q.Set("domains", strings.TrimSuffix(s.Domain, duckSuffix))
		q.Set("token", s.Token)
		q.Set("verbose", "true")
		setIf(q, "ip", v4)
		setIf(q, "ipv6", v6)
	} else {
		base = dynv6URL
		q.Set("zone", s.Domain)
		q.Set("token", s.Token)
		q.Set("ipv4", "auto")
		if v4 != "" {
			q.Set("ipv4", v4)
		}
		setIf(q, "ipv6", v6)
	}
	return base + "?" + q.Encode(), true
}

func setIf(q url.Values, k, v string) {
	if v != "" {
		q.Set(k, v)
	}
}

// ParseAnswer reads the provider's answer: status code and body (at most MaxAnswer bytes read).
// It returns the result and, for DuckDNS, the address the provider reports ("" if none).
func ParseAnswer(provider string, status int, body []byte) (string, string) {
	text := strings.TrimSpace(string(body))
	if provider == ProviderDynv6 {
		return parseDynv6(status, text), ""
	}
	return parseDuckDNS(status, text)
}

// parseDynv6 reads dynv6's answer: the status and the start of the text.
func parseDynv6(status int, text string) string {
	switch {
	case status == 200 && strings.HasPrefix(text, "addresses updated"):
		return ResultOK
	case status == 200 && strings.HasPrefix(text, "addresses unchanged"):
		return ResultNoChange
	case status == 401 || status == 403 || status == 404:
		return ResultRefused
	}
	return ResultBadAnswer
}

// parseDuckDNS reads DuckDNS's verbose answer: OK or KO, the IPv4 address, then NOCHANGE or UPDATED.
func parseDuckDNS(status int, text string) (string, string) {
	if status != 200 {
		return ResultBadAnswer, ""
	}
	lines := strings.Split(text, "\n")
	switch strings.TrimSpace(lines[0]) {
	case "OK":
	case "KO":
		return ResultRefused, ""
	default:
		return ResultBadAnswer, ""
	}
	ip := ""
	if len(lines) > 1 {
		if a, err := netip.ParseAddr(strings.TrimSpace(lines[1])); err == nil && a.Is4() {
			ip = a.String()
		}
	}
	if len(lines) > 3 && strings.TrimSpace(lines[3]) == "NOCHANGE" {
		return ResultNoChange, ip
	}
	return ResultOK, ip
}

// Defaults are the keys' defaults (spec/config/keys.json).
func Defaults() Settings {
	return Settings{Provider: ProviderDuckDNS, IntervalMin: 10, IPv6Mode: "auto"}
}

// The interval's range (duckdns.update_interval_min).
const (
	MinInterval = 1
	MaxInterval = 1440
)

// Apply sets every valid value of m (key names without "duckdns.") over s; an invalid one is left
// out, so a bad line never changes the setting. Token and domain are taken as text here: Ready
// checks them against the provider.
func Apply(s Settings, m map[string]string) Settings {
	for k, v := range m {
		s = applyOne(s, k, strings.TrimSpace(v))
	}
	return s
}

func applyOne(s Settings, k, v string) Settings {
	switch k {
	case "enabled":
		if v == "true" || v == "false" {
			s.Enabled = v == "true"
		}
	case "provider":
		if v == ProviderDuckDNS || v == ProviderDynv6 {
			s.Provider = v
		}
	case "update_interval_min":
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= MinInterval && n <= MaxInterval {
			s.IntervalMin = n
		}
	default:
		s = applyText(s, k, v)
	}
	return s
}

func applyText(s Settings, k, v string) Settings {
	switch k {
	case "domain":
		if v == "" || len(v) <= maxDomain && strings.Trim(v, "abcdefghijklmnopqrstuvwxyz0123456789.-") == "" {
			s.Domain = v
		}
	case "token":
		if len(v) <= maxDynv6Token && strings.Trim(v, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") == "" {
			s.Token = v
		}
	default:
		s = applyAddr(s, k, v)
	}
	return s
}

func applyAddr(s Settings, k, v string) Settings {
	a, err := netip.ParseAddr(v)
	switch k {
	case "custom_ip":
		if v == "" || err == nil && a.Is4() {
			s.CustomIP = v
		}
	case "custom_ipv6":
		if v == "" || err == nil && a.Is6() && !a.Is4In6() && a.Zone() == "" {
			s.CustomIPv6 = v
		}
	case "ipv6_mode":
		if v == "auto" || v == "custom" || v == "none" {
			s.IPv6Mode = v
		}
	}
	return s
}

// Values are s as key = value text (key names without "duckdns.").
func (s Settings) Values() map[string]string {
	return map[string]string{"enabled": strconv.FormatBool(s.Enabled), "provider": s.Provider, "domain": s.Domain,
		"token": s.Token, "update_interval_min": strconv.FormatInt(s.IntervalMin, 10), "custom_ip": s.CustomIP,
		"custom_ipv6": s.CustomIPv6, "ipv6_mode": s.IPv6Mode}
}
