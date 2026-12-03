//go:build !router

package speedconf

import (
	"io"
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
