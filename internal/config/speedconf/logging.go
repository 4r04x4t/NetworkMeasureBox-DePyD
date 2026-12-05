//go:build !router

package speedconf

import (
	"io"
	"strconv"
	"strings"
)

// DebugTTLMin reads [logging] debug_ttl_min (1..1440, default 60; brief C-03c): the longest a
// raised log level may last. A missing, unreadable or out-of-range value gives the default.
func DebugTTLMin(src Source) int {
	const def = 60
	f, state, _ := openConf(src)
	if f == nil || state != StateOK {
		return def
	}
	defer func() { _ = f.Close() }()
	value, found, code := scanKey(io.LimitReader(f, maxFileBytes), "logging", "debug_ttl_min")
	if code != "" || !found {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < 1 || n > 1440 {
		return def
	}
	return n
}
