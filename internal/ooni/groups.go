//go:build !router

package ooni

import (
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// The test groups the owner chooses (Python's groups of `ooniprobe run`), each mapped to the
// miniooni experiments it runs, in order. performance (ndt, dash) is not offered: the speed
// engines measure throughput, and M-Lab publishes the IP address.
const (
	GroupWebsites      = "websites"
	GroupIM            = "im"
	GroupMiddlebox     = "middlebox"
	GroupCircumvention = "circumvention"
	// TargetMax bounds the owner's own URL for the websites group.
	TargetMax = 2048
)

// Experiments are a group's miniooni experiments; false: no such group.
func Experiments(group string) ([]string, bool) {
	switch group {
	case GroupWebsites:
		return []string{"web_connectivity"}, true
	case GroupIM:
		return []string{"whatsapp", "telegram", "signal", "facebook_messenger"}, true
	case GroupMiddlebox:
		return []string{"http_invalid_request_line", "http_header_field_manipulation"}, true
	case GroupCircumvention:
		return []string{"tor", "psiphon"}, true
	}
	return nil, false
}

// Groups lists the groups in the page's order; ScheduledGroups are the weekly run's (the
// circumvention group only when the owner starts it).
func Groups() []string {
	return []string{GroupWebsites, GroupIM, GroupMiddlebox, GroupCircumvention}
}

// ScheduledGroups are the groups of a scheduled run.
func ScheduledGroups() []string { return []string{GroupWebsites, GroupIM, GroupMiddlebox} }

// KnownExperiment reports an experiment of one of the groups.
func KnownExperiment(name string) bool {
	for _, g := range Groups() {
		if e, _ := Experiments(g); slices.Contains(e, name) {
			return true
		}
	}
	return false
}

var errTarget = errors.New("ooni: target URL refused")

// ValidTarget is Python's validate_target_url (probe/ooni.py 479-507) made stricter: the
// owner's URL for web_connectivity, or "" for OONI's own test list. Refused: an argument
// (a leading "-"), spaces, control, quote and shell characters, anything but printable ASCII,
// a scheme other than http/https, user info, a missing host, loopback, private, link-local,
// unspecified, multicast and reserved addresses, a number-only host that is not a plain
// address (127.1, 2130706433), and local names (localhost, .local, .internal, .localhost,
// .home.arpa, a name without a dot). A URL without a scheme gets https://. A public name that
// resolves to a private address is not caught here (as in Python): the test only fetches it.
func ValidTarget(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if !plainTarget(s) {
		return "", errTarget
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		if strings.Contains(s, "://") {
			return "", errTarget
		}
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" {
		return "", errTarget
	}
	if !publicHost(strings.ToLower(u.Hostname())) {
		return "", errTarget
	}
	return u.String(), nil
}

// plainTarget: within TargetMax, no leading "-", only printable ASCII without quote and shell
// characters.
func plainTarget(s string) bool {
	if len(s) > TargetMax || strings.HasPrefix(s, "-") || strings.ContainsAny(s, "'\"`$<>|;&\\{}") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func publicHost(h string) bool {
	if h == "" {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		a = a.Unmap()
		return a.Zone() == "" && a.IsGlobalUnicast() && !a.IsPrivate() && !reserved(a)
	}
	h = strings.TrimSuffix(h, ".")
	last := h[strings.LastIndexByte(h, '.')+1:]
	if strings.Contains(h, ":") || strings.HasPrefix(last, "0x") || strings.Trim(last, "0123456789") == "" {
		return false // 127.1, 0x7f.1, 2130706433: a numeric last label is read as an address (WHATWG)
	}
	if !strings.Contains(h, ".") || h == "localhost" {
		return false
	}
	for _, sfx := range []string{".local", ".internal", ".localhost", ".home.arpa", ".lan"} {
		if strings.HasSuffix(h, sfx) {
			return false
		}
	}
	return true
}

// reserved: IPv4 240.0.0.0/4 and 100.64.0.0/10 (shared), IPv6 outside 2000::/3 (Python's
// is_reserved and is_private together).
func reserved(a netip.Addr) bool {
	for _, p := range []string{"240.0.0.0/4", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "0.0.0.0/8"} {
		if netip.MustParsePrefix(p).Contains(a) {
			return true
		}
	}
	return a.Is6() && !netip.MustParsePrefix("2000::/3").Contains(a)
}
