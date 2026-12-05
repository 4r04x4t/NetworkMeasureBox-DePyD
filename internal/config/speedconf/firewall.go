//go:build !router

package speedconf

import (
	"bytes"
	"io"
	"strconv"
	"strings"
)

// FirewallEnforce reads [firewall] enforce of root's file (spec/config/keys.json
// firewall.enforce, bool, default false; brief N-02b). Anything that is not a plain true or
// false (or a file that cannot be read) is false with a code: the firewall then changes
// nothing, which never locks anyone out (the key's own fail-safe direction).
func FirewallEnforce(src Source) (bool, string) {
	f, state, _ := openConf(src)
	switch {
	case state == StateMissing:
		return false, ""
	case f == nil || state != StateOK:
		return false, TrustedUnreadable
	}
	defer func() { _ = f.Close() }()
	value, found, code := scanKey(io.LimitReader(f, maxFileBytes), "firewall", "enforce")
	if code != "" || !found {
		return false, code
	}
	switch strings.ToLower(value) {
	case "true", "yes", "on", "1":
		return true, ""
	case "false", "no", "off", "0":
		return false, ""
	}
	return false, "bad_value"
}

// Flood are the [firewall] flood bounds (SEC-FLOOD). A key that is missing or does not read
// keeps its default; a number outside the key's range is clamped into it (the reader never
// refuses the flood table: a bad bound must not take the protection away).
type Flood struct {
	Protect, HostFilter                           bool
	SynPerSource, SynTotal, EchoRate, ConnsPerSrc uint32
}

// FirewallFlood reads the flood keys of root's file.
func FirewallFlood(src Source) Flood {
	out := Flood{Protect: true, SynPerSource: 100, SynTotal: 2000, EchoRate: 10, ConnsPerSrc: 300}
	f, state, _ := openConf(src)
	if f == nil || state != StateOK {
		return out
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxFileBytes))
	if err != nil {
		return out
	}
	get := func(key string) (string, bool) {
		v, found, code := scanKey(bytes.NewReader(b), "firewall", key)
		return strings.TrimSpace(v), found && code == ""
	}
	boolOf := func(key string, p *bool) {
		if v, ok := get(key); ok {
			switch strings.ToLower(v) {
			case "true", "yes", "on", "1":
				*p = true
			case "false", "no", "off", "0":
				*p = false
			}
		}
	}
	intOf := func(key string, lo, hi uint64, p *uint32) {
		if v, ok := get(key); ok {
			if n, err := strconv.ParseUint(v, 10, 32); err == nil {
				*p = uint32(min(max(n, lo), hi)) // #nosec G115 -- clamped below 2^32
			}
		}
	}
	boolOf("flood_protect", &out.Protect)
	boolOf("host_filter", &out.HostFilter)
	intOf("syn_per_source", 10, 100000, &out.SynPerSource)
	intOf("syn_total", 100, 1000000, &out.SynTotal)
	intOf("echo_per_second", 1, 10000, &out.EchoRate)
	intOf("forward_conns_per_source", 10, 100000, &out.ConnsPerSrc)
	return out
}
