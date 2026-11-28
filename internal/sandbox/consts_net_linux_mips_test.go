package sandbox

import (
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// netAsk runs one call with three ruled arguments (the rest all ones) through the router's own
// generated program.
func netAsk(t *testing.T, prog []sockFilter, nr uint32, a0, a1, a2 uint64) uint32 {
	t.Helper()
	ones := ^uint64(0)
	return run(t, prog, call{arch: auditArch, nr: nr, args: [seccompArgs]uint64{a0, a1, a2, ones, ones, ones}})
}

// SPD1-R1, R2 constants: the mips values the rules are written with, pinned against the kernel
// table and golang.org/x/sys/unix (on mips SOCK_DGRAM is 1 and SOCK_STREAM 2).
func TestMipsNetConstants(t *testing.T) {
	const nrSocket, nrSetsockopt, nrSendto, nrRecvfrom, nrRecvmsg = 4183, 4181, 4180, 4176, 4177
	tbl := sysnumTable(t)
	for name, nr := range map[string]uint32{"socket": nrSocket, "setsockopt": nrSetsockopt, "sendto": nrSendto,
		"recvfrom": nrRecvfrom, "recvmsg": nrRecvmsg} {
		if tbl[name] != nr {
			t.Errorf("%s: table %d, want %d", name, tbl[name], nr)
		}
	}
	if syscall.SYS_SETSOCKOPT != nrSetsockopt || syscall.SYS_SOCKET != nrSocket {
		t.Fatal("syscall numbers are not the o32 ones")
	}
	pins := []struct {
		name      string
		got, want int
	}{
		{"SOCK_STREAM", syscall.SOCK_STREAM, 2}, {"SOCK_DGRAM", syscall.SOCK_DGRAM, 1},
		{"SOCK_NONBLOCK", syscall.SOCK_NONBLOCK, 0x80}, {"SOCK_CLOEXEC", syscall.SOCK_CLOEXEC, 0x80000},
		{"AF_INET", syscall.AF_INET, unix.AF_INET}, {"AF_INET6", syscall.AF_INET6, unix.AF_INET6},
		{"SOL_SOCKET", syscall.SOL_SOCKET, 0xffff}, {"SO_BINDTODEVICE", syscall.SO_BINDTODEVICE, unix.SO_BINDTODEVICE},
		{"SO_RCVBUF", syscall.SO_RCVBUF, unix.SO_RCVBUF}, {"SO_SNDBUF", syscall.SO_SNDBUF, unix.SO_SNDBUF},
		{"SO_BROADCAST", syscall.SO_BROADCAST, unix.SO_BROADCAST}, {"SO_KEEPALIVE", syscall.SO_KEEPALIVE, unix.SO_KEEPALIVE},
		{"SO_REUSEADDR", syscall.SO_REUSEADDR, unix.SO_REUSEADDR},
		{"TCP_NODELAY", syscall.TCP_NODELAY, unix.TCP_NODELAY}, {"TCP_KEEPIDLE", syscall.TCP_KEEPIDLE, unix.TCP_KEEPIDLE},
		{"TCP_KEEPINTVL", syscall.TCP_KEEPINTVL, unix.TCP_KEEPINTVL}, {"TCP_KEEPCNT", syscall.TCP_KEEPCNT, unix.TCP_KEEPCNT},
		{"IPV6_V6ONLY", syscall.IPV6_V6ONLY, unix.IPV6_V6ONLY}, {"IPPROTO_TCP", syscall.IPPROTO_TCP, 6},
		{"IPPROTO_IPV6", syscall.IPPROTO_IPV6, 41},
	}
	for _, p := range pins {
		if p.got != p.want {
			t.Errorf("%s = %#x, want %#x", p.name, p.got, p.want)
		}
	}
}

// SPD1-R1: socket allows AF_UNIX in any form, AF_INET and AF_INET6 as TCP (protocol 0 or
// IPPROTO_TCP) and as UDP (protocol 0), with SOCK_NONBLOCK and SOCK_CLOEXEC beside the type;
// every other form is EPERM. Only the low 32 bits are looked at (o32 has no upper half).
func TestMipsNetSocketRules(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	const in4, in6, stream, dgram, raw = syscall.AF_INET, syscall.AF_INET6, syscall.SOCK_STREAM, syscall.SOCK_DGRAM, syscall.SOCK_RAW
	const flags = syscall.SOCK_NONBLOCK | syscall.SOCK_CLOEXEC
	allowed := [][3]uint64{
		{in4, stream | flags, 0}, {in4, stream | flags, syscall.IPPROTO_TCP}, {in4, dgram | flags, 0},
		{in6, stream | flags, 0}, {in6, stream | flags, syscall.IPPROTO_TCP}, {in6, dgram | flags, 0},
		{in4, stream, 0}, {in6, dgram | syscall.SOCK_CLOEXEC, 0},
		{syscall.AF_UNIX, stream | flags, 0}, {syscall.AF_UNIX, ^uint64(0), ^uint64(0)},
		{in4, dgram | flags, syscall.IPPROTO_ICMP}, // M-01's echo socket (TestMipsEchoSocketRules)
	}
	for _, a := range allowed {
		if got := netAsk(t, prog, syscall.SYS_SOCKET, a[0], a[1], a[2]); got != seccompRetAllow {
			t.Errorf("socket(%#x, %#x, %#x): %#x, want allow", a[0], a[1], a[2], got)
		}
	}
	refused := [][3]uint64{
		{in4, raw, 0}, {in4, raw | flags, syscall.IPPROTO_ICMP}, {in6, raw, 58}, {in4, raw, syscall.IPPROTO_RAW},
		{in4, dgram, syscall.IPPROTO_UDP}, {in6, dgram, 58}, {in4, stream, syscall.IPPROTO_UDP},
		{in4, stream, 132}, {in4, syscall.SOCK_SEQPACKET, 0}, {in4, stream | 0x40, 0}, {in4, ^uint64(0), 0},
		{in4 | 1<<8, stream, 0},
		{syscall.AF_PACKET, dgram, 0}, {syscall.AF_NETLINK, dgram, 0}, {syscall.AF_NETLINK, raw, 0}, {0, stream, 0},
	}
	for _, a := range refused {
		if got := netAsk(t, prog, syscall.SYS_SOCKET, a[0], a[1], a[2]); got != retEPERM {
			t.Errorf("socket(%#x, %#x, %#x): %#x, want EPERM", a[0], a[1], a[2], got)
		}
	}
}

// SPD1-R2: setsockopt allows the ten level/option pairs of Go's net package and NET-min, and since
// RT-WEB-1 SO_REUSEADDR (the web port's listener), on any descriptor, and refuses every other pair.
func TestMipsNetSockoptRules(t *testing.T) {
	prog := mustBuild(t, filterSpec())
	const sol, tcp, ip6 = syscall.SOL_SOCKET, syscall.IPPROTO_TCP, syscall.IPPROTO_IPV6
	allowed := [][2]uint64{{sol, syscall.SO_BINDTODEVICE}, {sol, syscall.SO_RCVBUF}, {sol, syscall.SO_SNDBUF},
		{sol, syscall.SO_BROADCAST}, {sol, syscall.SO_KEEPALIVE}, {sol, syscall.SO_REUSEADDR}, {tcp, syscall.TCP_NODELAY}, {tcp, syscall.TCP_KEEPIDLE},
		{tcp, syscall.TCP_KEEPINTVL}, {tcp, syscall.TCP_KEEPCNT}, {ip6, syscall.IPV6_V6ONLY}}
	for _, fd := range []uint64{0, 3, ^uint64(0)} {
		for _, lo := range allowed {
			if got := netAsk(t, prog, syscall.SYS_SETSOCKOPT, fd, lo[0], lo[1]); got != seccompRetAllow {
				t.Errorf("setsockopt(%#x, %#x, %#x): %#x, want allow", fd, lo[0], lo[1], got)
			}
		}
	}
	refused := [][2]uint64{{sol, syscall.SO_RCVBUFFORCE}, {sol, syscall.SO_SNDBUFFORCE}, {sol, unix.SO_MARK},
		{sol, syscall.SO_PRIORITY}, {sol, syscall.SO_ATTACH_FILTER}, {sol, unix.SO_REUSEPORT},
		{sol, syscall.SO_DEBUG}, {sol, syscall.SO_LINGER}, {sol, 0},
		{syscall.IPPROTO_IP, syscall.IP_TOS}, {syscall.IPPROTO_IP, syscall.IP_HDRINCL}, {syscall.IPPROTO_IP, syscall.IP_TTL},
		{tcp, syscall.SO_RCVBUF}, {tcp, unix.TCP_CONGESTION}, {tcp, unix.TCP_MD5SIG}, {ip6, syscall.IPV6_UNICAST_HOPS},
		{0, syscall.SO_BINDTODEVICE}, {sol, syscall.SO_BINDTODEVICE | 1<<8}, {syscall.SOL_PACKET, 1},
	}
	for _, lo := range refused {
		if got := netAsk(t, prog, syscall.SYS_SETSOCKOPT, 3, lo[0], lo[1]); got != retEPERM {
			t.Errorf("setsockopt(3, %#x, %#x): %#x, want EPERM", lo[0], lo[1], got)
		}
	}
}

// SPD1-R3: the three datagram calls (and fstatfs64, F6) are allowed whatever their arguments are;
// the other message calls and shutdown stay refused (also in TestMipsFilter's neverAllowed). This
// does not keep nmbd from serving on the network: bind, listen and accept4 are unruled for any
// socket (the filter cannot read their address); the residual risk is in allow_linux_mips.txt.
func TestMipsNetMessageCalls(t *testing.T) {
	tbl := sysnumTable(t)
	prog := mustBuild(t, filterSpec())
	for _, name := range netCalls {
		for _, a := range []uint64{0, 5, ^uint64(0)} {
			if got := netAsk(t, prog, tbl[name], a, a, a); got != seccompRetAllow {
				t.Errorf("%s(%#x): %#x, want allow", name, a, got)
			}
		}
	}
	for _, name := range []string{"sendmsg", "sendmmsg", "recvmmsg", "shutdown", "socketpair", "accept"} {
		if got := netAsk(t, prog, tbl[name], 3, 0, 0); got != retEPERM {
			t.Errorf("%s: %#x, want EPERM", name, got)
		}
	}
}
