//go:build !router

package maint

import (
	"errors"
	"strconv"
	"strings"
)

// The kernel tuning allow-list: each key with its value grammar. Only these keys are ever read or
// written, as /proc/sys/<key with dots as slashes>; values are written in their one canonical
// spelling. The tuning is for the runtime only: nothing is written under /etc, so a reboot
// gives the base's values back (the backup is then dropped by the helper).

type rule struct {
	min, max int64    // integer keys: the range; count 3: each of the three
	count    int      // 1 or 3 numbers
	words    []string // word keys: the allowed words
}

func rules() map[string]rule {
	buf := rule{min: 212992, max: 64 << 20, count: 1}
	triple := rule{min: 4096, max: 64 << 20, count: 3}
	return map[string]rule{
		"net.core.rmem_max":                  buf,
		"net.core.wmem_max":                  buf,
		"net.core.rmem_default":              buf,
		"net.core.wmem_default":              buf,
		"net.core.netdev_max_backlog":        {min: 1000, max: 65536, count: 1},
		"net.ipv4.tcp_rmem":                  triple,
		"net.ipv4.tcp_wmem":                  triple,
		"net.ipv4.tcp_mtu_probing":           {min: 0, max: 2, count: 1},
		"net.ipv4.tcp_slow_start_after_idle": {min: 0, max: 1, count: 1},
		"net.ipv4.tcp_notsent_lowat":         {min: 16384, max: 4 << 20, count: 1},
		"net.ipv4.tcp_no_metrics_save":       {min: 0, max: 1, count: 1},
		"net.ipv4.tcp_ecn":                   {min: 0, max: 2, count: 1},
		"net.ipv4.tcp_congestion_control":    {words: []string{"cubic", "bbr", "reno"}},
		"net.core.default_qdisc":             {words: []string{"fq", "fq_codel", "pfifo_fast"}},
	}
}

// SysctlKeys is the allow-list, sorted.
func SysctlKeys() []string {
	r := rules()
	m := make(map[string]string, len(r))
	for k := range r {
		m[k] = ""
	}
	return sortedKeys(m)
}

// ErrSysctl is a key outside the list or a value outside its grammar.
var ErrSysctl = errors.New("maint: sysctl key or value refused")

// MaxSysctl is the most keys one request may change.
const MaxSysctl = 16

// CheckSysctl holds every key and value against the allow-list.
func CheckSysctl(m map[string]string) error {
	if len(m) > MaxSysctl {
		return ErrSysctl
	}
	r := rules()
	for k, v := range m {
		ru, ok := r[k]
		if !ok || !ru.valid(v) {
			return ErrSysctl
		}
	}
	return nil
}

func (r rule) valid(v string) bool {
	if r.words != nil {
		for _, w := range r.words {
			if v == w {
				return true
			}
		}
		return false
	}
	parts := strings.Split(v, " ")
	if len(parts) != r.count {
		return false
	}
	prev := int64(-1)
	for _, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != p || n < r.min || n > r.max || n < prev {
			return false
		}
		prev = n
	}
	return true
}

// Canon is the kernel's spelling of a value read from /proc/sys (tabs and runs of spaces become
// one space, the line end goes), so a read value compares with an allow-listed one.
func Canon(v string) string { return strings.Join(strings.Fields(v), " ") }

// ProcPath is /proc/sys/<key> for an allow-listed key ("" for any other).
func ProcPath(key string) string {
	if _, ok := rules()[key]; !ok {
		return ""
	}
	return "/proc/sys/" + strings.ReplaceAll(key, ".", "/")
}

// Measuring is the proposed tuning for speed tests on fast lines (larger socket buffers, the
// fair queue with BBR when the kernel has it). The page offers it; the owner may change values.
func Measuring() map[string]string {
	return map[string]string{
		"net.core.rmem_max":                  "33554432",
		"net.core.wmem_max":                  "33554432",
		"net.ipv4.tcp_rmem":                  "4096 131072 33554432",
		"net.ipv4.tcp_wmem":                  "4096 65536 33554432",
		"net.core.netdev_max_backlog":        "16384",
		"net.ipv4.tcp_mtu_probing":           "1",
		"net.ipv4.tcp_slow_start_after_idle": "0",
		"net.core.default_qdisc":             "fq",
		"net.ipv4.tcp_congestion_control":    "bbr",
	}
}
