// Package tune is the generic Linux backend of platform Tune, first part (F-04d 4.2; brief
// N-01 3.10, 5.1, part N-01c): checked sysctl reads and writes over /proc/sys from an
// allow-list, and the tuning profiles netd applies (required and basic, both net.* only). A key
// outside the allow-list is invalid; every write is read back and reported as {old, new,
// changed}; TuneApply writes only what differs and returns {changed, failed}, so a second run
// changes nothing (KF-0155) and one unknown key never hides the others (NF-N01-10).
//
// Not here: the vm.* keys and the full profile (root action tune-system), ethtool link settings
// and steering (later parts of N-01c), per-link apply on link_new (N-01d).
package tune

import (
	"strconv"
	"strings"
)

// Kind is how a value is checked.
type Kind int

// The value kinds.
const (
	KindInt    Kind = iota // one integer in [Min, Max]
	KindTriple             // three integers "min default max", each in [Min, Max], ascending
	KindWord               // one of Words
)

// Key is one allowed sysctl (spec/platform/sysctl.json). Path is relative to /proc/sys with '/'
// separators; a per-link key has "{link}" in place of the link's name.
type Key struct {
	Path     string
	Kind     Kind
	Min, Max int64
	Words    []string
	// VM: a vm.* key, written only by the root action tune-system (F-04d 4.10.4).
	VM bool
}

// PerLink reports a per-link template.
func (k Key) PerLink() bool { return strings.Contains(k.Path, "{link}") }

// keys is the allow-list. No key the firewall owns (ip_forward, forwarding, rp_filter: N-02,
// F04d-R12) and no ping_group_range (M-01's, O-F04-378) is here.
func keys() []Key {
	b := func(p string) Key { return Key{Path: p, Kind: KindInt, Min: 0, Max: 1} }
	n := func(p string, lo, hi int64) Key { return Key{Path: p, Kind: KindInt, Min: lo, Max: hi} }
	const big = 1 << 31
	return []Key{
		b("net/ipv4/conf/all/ignore_routes_with_linkdown"),
		b("net/ipv6/conf/all/ignore_routes_with_linkdown"),
		b("net/ipv4/conf/{link}/ignore_routes_with_linkdown"),
		b("net/ipv6/conf/{link}/ignore_routes_with_linkdown"),
		// read only: no word is accepted for a write (netd reads it before choosing bbr)
		{Path: "net/ipv4/tcp_available_congestion_control", Kind: KindWord},
		{Path: "net/core/default_qdisc", Kind: KindWord, Words: []string{"fq", "fq_codel", "pfifo_fast", "cake"}},
		{Path: "net/ipv4/tcp_congestion_control", Kind: KindWord, Words: []string{"bbr", "cubic", "reno"}},
		n("net/core/rmem_max", 4096, big), n("net/core/wmem_max", 4096, big),
		n("net/core/rmem_default", 4096, big), n("net/core/wmem_default", 4096, big),
		n("net/core/optmem_max", 4096, big),
		n("net/core/netdev_max_backlog", 1, 1<<20), n("net/core/somaxconn", 1, 65535),
		n("net/core/rps_sock_flow_entries", 0, 1<<20),
		{Path: "net/ipv4/tcp_rmem", Kind: KindTriple, Min: 4096, Max: big},
		{Path: "net/ipv4/tcp_wmem", Kind: KindTriple, Min: 4096, Max: big},
		b("net/ipv4/tcp_slow_start_after_idle"), b("net/ipv4/tcp_window_scaling"), b("net/ipv4/tcp_timestamps"),
		b("net/ipv4/tcp_sack"), b("net/ipv4/tcp_dsack"), n("net/ipv4/tcp_adv_win_scale", -31, 31),
		n("net/ipv4/tcp_tw_reuse", 0, 2), n("net/ipv4/tcp_fin_timeout", 1, 120),
		n("net/ipv4/tcp_max_syn_backlog", 128, 1<<22), n("net/ipv4/tcp_mtu_probing", 0, 2),
		n("net/ipv4/tcp_fastopen", 0, 3), n("net/ipv4/tcp_notsent_lowat", 1, big),
		n("net/ipv4/conf/all/arp_ignore", 0, 8), n("net/ipv4/conf/all/arp_announce", 0, 2),
		n("net/ipv6/conf/{link}/accept_ra", 0, 2), b("net/ipv6/conf/{link}/autoconf"),
		n("net/core/busy_poll", 0, 1000), n("net/core/busy_read", 0, 1000),
		{Path: "vm/swappiness", Kind: KindInt, Min: 0, Max: 200, VM: true},
		{Path: "vm/vfs_cache_pressure", Kind: KindInt, Min: 0, Max: 1000, VM: true},
		{Path: "vm/min_free_kbytes", Kind: KindInt, Min: 1024, Max: 1 << 20, VM: true},
	}
}

// lookup finds the key of a path or template.
func lookup(path string) (Key, bool) {
	for _, k := range keys() {
		if k.Path == path {
			return k, true
		}
	}
	return Key{}, false
}

// normalize turns a value into the kernel's canonical form for comparison: fields separated by
// one space.
func normalize(v string) string { return strings.Join(strings.Fields(v), " ") }

// check validates a value for the key and returns it normalized.
func (k Key) check(v string) (string, bool) {
	v = normalize(v)
	switch k.Kind {
	case KindWord:
		for _, w := range k.Words {
			if v == w {
				return v, true
			}
		}
		return "", false
	case KindTriple:
		f := strings.Fields(v)
		if len(f) != 3 {
			return "", false
		}
		var prev int64
		for i, s := range f {
			x, ok := k.inRange(s)
			if !ok || (i > 0 && x < prev) {
				return "", false
			}
			prev = x
		}
		return v, true
	}
	_, ok := k.inRange(v)
	return v, ok
}

func (k Key) inRange(s string) (int64, bool) {
	x, err := strconv.ParseInt(s, 10, 64)
	return x, err == nil && x >= k.Min && x <= k.Max
}
