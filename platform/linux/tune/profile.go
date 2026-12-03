package tune

import (
	"errors"
	"strings"

	"nmb/platform"
)

// Setting is one sysctl of a profile.
type Setting struct {
	Name  Name
	Value string
}

// Memory profiles (config system.memory_profile after its auto choice; brief N-01 3.10: the
// values of Python's two profiles, kernel.py@ad3758c:88-172).
const (
	MemoryLow      = "low"      // up to 512 MiB of RAM
	MemoryStandard = "standard" // more
)

func s(path, v string) Setting { return Setting{Name: Name{Path: path}, Value: v} }

// Required is the part every base gets (brief N-01 3.10): routes through a link without carrier
// are not used, for IPv4 and IPv6 (setting all is enough, 1.5).
func Required() []Setting {
	return []Setting{
		s("net/ipv4/conf/all/ignore_routes_with_linkdown", "1"),
		s("net/ipv6/conf/all/ignore_routes_with_linkdown", "1"),
	}
}

// Basic is the net.* part of a general-purpose base (Q-O17, brief default): queueing, TCP and
// socket buffers by memory profile, ARP flux on conf/all. busy_poll, busy_read and the vm.* keys
// are the full profile's (not here). congestion is the kernel's tcp_available_congestion_control
// list: bbr only when listed, else the key is left alone (no module is loaded for it).
func Basic(memory string, congestion string) []Setting {
	low := memory == MemoryLow
	pick := func(l, h string) string {
		if low {
			return l
		}
		return h
	}
	out := []Setting{
		s("net/core/default_qdisc", "fq"),
		s("net/core/rmem_max", pick("4194304", "67108864")), s("net/core/wmem_max", pick("4194304", "67108864")),
		s("net/core/rmem_default", pick("262144", "1048576")), s("net/core/wmem_default", pick("262144", "1048576")),
		s("net/core/optmem_max", pick("262144", "2097152")),
		s("net/core/netdev_max_backlog", pick("5000", "250000")), s("net/core/somaxconn", pick("2048", "65535")),
		s("net/core/rps_sock_flow_entries", pick("4096", "32768")),
		s("net/ipv4/tcp_rmem", pick("4096 65536 4194304", "4096 1048576 67108864")),
		s("net/ipv4/tcp_wmem", pick("4096 65536 4194304", "4096 1048576 67108864")),
		s("net/ipv4/tcp_slow_start_after_idle", "0"), s("net/ipv4/tcp_window_scaling", "1"),
		s("net/ipv4/tcp_timestamps", "1"), s("net/ipv4/tcp_sack", "1"), s("net/ipv4/tcp_dsack", "1"),
		s("net/ipv4/tcp_adv_win_scale", "1"), s("net/ipv4/tcp_tw_reuse", "1"), s("net/ipv4/tcp_fin_timeout", "15"),
		s("net/ipv4/tcp_max_syn_backlog", pick("4096", "3240000")), s("net/ipv4/tcp_mtu_probing", "1"),
		s("net/ipv4/tcp_fastopen", "3"), s("net/ipv4/tcp_notsent_lowat", "16384"),
		s("net/ipv4/conf/all/arp_ignore", "1"), s("net/ipv4/conf/all/arp_announce", "2"),
	}
	if strings.Contains(" "+normalize(congestion)+" ", " bbr ") {
		out = append(out, s("net/ipv4/tcp_congestion_control", "bbr"))
	}
	return out
}

// Failure is one setting that could not be applied, with the platform error code.
type Failure struct {
	Name Name
	Code string
}

// Applied is what TuneApply did: the settings it changed and those that failed.
type Applied struct {
	Changed []Result
	Failed  []Failure
}

// Apply writes every setting that differs (F-04d 4.2 TuneApply). One failure does not stop the
// others; a setting already at its value is neither changed nor failed.
func (s *Sysctl) Apply(profile []Setting) Applied {
	out := Applied{Changed: []Result{}, Failed: []Failure{}}
	for _, st := range profile {
		r, err := s.Set(st.Name, st.Value)
		if err != nil {
			out.Failed = append(out.Failed, Failure{Name: st.Name, Code: codeOf(err)})
			continue
		}
		if r.Changed {
			out.Changed = append(out.Changed, r)
		}
	}
	return out
}

func codeOf(err error) string {
	var pe *platform.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return "internal"
}
