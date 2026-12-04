//go:build !router

package cloudflare

import (
	"bufio"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
)

// Limits of the metadata values (brief 4.1).
const (
	maxPlace   = 64
	maxASN     = 10
	maxTrace   = 4 << 10
	maxTimings = 16
)

// meta is what the edge says of itself and of the client (brief 4.1). Empty is "unknown".
type meta struct {
	Colo     string
	RayColo  string
	ClientIP netip.Addr
	ASN      string
	City     string
	Country  string
}

// first is the first present value of names (case-insensitive: fields are kept lower case).
func (h head) first(names ...string) string {
	for _, n := range names {
		if v, ok := h.fields[n]; ok {
			return v
		}
	}
	return ""
}

// parseMeta reads the metadata headers: unprefixed names first, then cf-meta-; anything that
// fails its check is unknown, never guessed (T-M06-03).
func parseMeta(h head) meta {
	m := meta{Colo: colo(h.first("colo", "cf-meta-colo"))}
	if a, err := netip.ParseAddr(h.first("cf-meta-ip")); err == nil && a.Zone() == "" {
		m.ClientIP = a.Unmap()
	}
	if asn := h.first("asn", "cf-meta-asn"); len(asn) <= maxASN && digits(asn) {
		m.ASN = asn
	}
	m.City = place(h.first("city", "cf-meta-city"))
	m.Country = place(h.first("country", "cf-meta-country"))
	if ray := h.first("cf-ray"); ray != "" {
		if i := strings.LastIndexByte(ray, '-'); i >= 0 {
			m.RayColo = colo(ray[i+1:])
		}
	}
	return m
}

// colo is a 3- or 4-letter upper-case code, else "".
func colo(s string) string {
	if len(s) < 3 || len(s) > 4 {
		return ""
	}
	for _, c := range s {
		if c < 'A' || c > 'Z' {
			return ""
		}
	}
	return s
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// place is a printable value of at most maxPlace bytes, else "".
func place(s string) string {
	if len(s) > maxPlace {
		return ""
	}
	for _, c := range s {
		if !unicode.IsPrint(c) {
			return ""
		}
	}
	return s
}

// parseTrace reads /cdn-cgi/trace lines key=value (at most maxTrace bytes) for colo and ip.
func parseTrace(body []byte) (coloCode string, ip netip.Addr) {
	if len(body) > maxTrace {
		body = body[:maxTrace]
	}
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "colo":
			coloCode = colo(v)
		case "ip":
			if a, err := netip.ParseAddr(v); err == nil && a.Zone() == "" {
				ip = a.Unmap()
			}
		}
	}
	return coloCode, ip
}

// timing is the parsed server-timing: the server time in ms (cfRequestDuration, else the sum
// of cfSpeed* durations), and the cfL4 fields (raw record only, undocumented).
type timing struct {
	ServerMs *float64
	L4       map[string]string
}

// parseTiming reads server-timing values: entries "name;dur=<ms>;desc=..." separated by commas.
// Numbers must be finite and in 0..60000 ms; at most maxTimings entries and L4 fields.
func parseTiming(values []string) timing {
	var acc timingAcc
	n := 0
	for _, v := range values {
		for _, entry := range strings.Split(v, ",") {
			if n++; n > maxTimings {
				return acc.finish()
			}
			acc.add(entry)
		}
	}
	return acc.finish()
}

// timingAcc collects the server-timing entries of one response.
type timingAcc struct {
	t                timing
	sum, req         float64
	haveSum, haveReq bool
}

// add takes one "name;param=value..." entry.
func (a *timingAcc) add(entry string) {
	name, params := splitEntry(entry)
	switch {
	case name == "cfL4":
		a.t.L4 = l4(params["desc"])
	case name == "cfRequestDuration":
		a.req, a.haveReq = dur(params["dur"])
	case strings.HasPrefix(name, "cfSpeed"):
		if d, ok := dur(params["dur"]); ok {
			a.sum, a.haveSum = a.sum+d, true
		}
	}
}

// finish picks cfRequestDuration if present, else the cfSpeed* sum.
func (a *timingAcc) finish() timing {
	t := a.t
	switch {
	case a.haveReq:
		t.ServerMs = &a.req
	case a.haveSum:
		t.ServerMs = &a.sum
	}
	return t
}

func splitEntry(entry string) (string, map[string]string) {
	parts := strings.Split(strings.TrimSpace(entry), ";")
	params := map[string]string{}
	for _, p := range parts[1:] {
		if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok && len(params) < maxTimings {
			params[k] = strings.Trim(v, `"`)
		}
	}
	return strings.TrimSpace(parts[0]), params
}

func dur(s string) (float64, bool) {
	d, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(d) || d < 0 || d > 60000 {
		return 0, false
	}
	return d, true
}

// l4 reads "?proto=TCP&rtt=..&..." into at most maxTimings fields of short printable values.
func l4(desc string) map[string]string {
	desc = strings.TrimPrefix(desc, "?")
	out := map[string]string{}
	for _, kv := range strings.Split(desc, "&") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || len(out) >= maxTimings || len(k) > 32 || len(v) > 32 || place(k) == "" || place(v) != v {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
