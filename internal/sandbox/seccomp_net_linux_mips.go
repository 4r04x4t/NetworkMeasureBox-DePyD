package sandbox

import "syscall"

// SPD-1 (brief SPD-1 R1, R2; D1): the network sockets and socket options of the speed engines.
// What Go's net package (go1.27.4) does on Linux, and nothing beside it:
//   - socket(family, type|SOCK_NONBLOCK|SOCK_CLOEXEC, 0) for a dial, and the IPv6 probe's
//     socket(AF_INET6, SOCK_STREAM, IPPROTO_TCP) (src/net/sock_cloexec.go, ipsock_posix.go);
//   - IPV6_V6ONLY on every AF_INET6 socket, SO_BROADCAST on every datagram socket (its error
//     ends a UDP dial), TCP_NODELAY and the keep-alive options on every TCP connection
//     (src/net/sockopt_linux.go, tcpsockopt_unix.go, sockopt_posix.go);
//   - SO_RCVBUF and SO_SNDBUF (SetReadBuffer, SetWriteBuffer), and SO_BINDTODEVICE, which
//     NET-min (internal/netx) sets once on a fresh socket when a link is pinned: unprivileged on
//     kernel 5.10 while the socket is not bound to a device yet (net/core/sock.c,
//     sock_bindtoindex_locked), so CAP_NET_RAW is never needed for it (nmbd holds no capability).
//
// Raw, packet and netlink sockets, every other protocol and every other option stay EPERM. bind,
// listen and accept4 stay unruled (their address is a pointer), so an inet socket could be bound
// and listened on: the residual risk named in allow_linux_mips.txt.
const (
	netSocketTypeArg   = 1 // socket(domain, type, protocol)
	netSocketProtoArg  = 2
	netSockoptLevelArg = 1 // setsockopt(fd, level, optname, optval, optlen)
	netSockoptNameArg  = 2
	// netSocketTypeFlags may stand beside the type; every other bit of the argument decides.
	netSocketTypeFlags = syscall.SOCK_NONBLOCK | syscall.SOCK_CLOEXEC
)

// netSocketAlts: AF_INET and AF_INET6, each as a TCP socket (protocol 0 or IPPROTO_TCP) and as a
// UDP socket (protocol 0).
func netSocketAlts() [][]argCond {
	sock := func(domain, typ, proto uint32) []argCond {
		return []argCond{equal(socketDomainArg, domain),
			{arg: netSocketTypeArg, mask: ^uint32(netSocketTypeFlags), value: typ},
			equal(netSocketProtoArg, proto)}
	}
	var out [][]argCond
	for _, domain := range []uint32{syscall.AF_INET, syscall.AF_INET6} {
		out = append(out,
			sock(domain, syscall.SOCK_STREAM, 0),
			sock(domain, syscall.SOCK_STREAM, syscall.IPPROTO_TCP),
			sock(domain, syscall.SOCK_DGRAM, 0))
	}
	return out
}

// netSockoptAlts: the levels and option names of the speed engines' sockets.
func netSockoptAlts() [][]argCond {
	opt := func(level, name uint32) []argCond {
		return []argCond{equal(netSockoptLevelArg, level), equal(netSockoptNameArg, name)}
	}
	return [][]argCond{
		opt(syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE),
		opt(syscall.SOL_SOCKET, syscall.SO_RCVBUF),
		opt(syscall.SOL_SOCKET, syscall.SO_SNDBUF),
		opt(syscall.SOL_SOCKET, syscall.SO_BROADCAST),
		opt(syscall.SOL_SOCKET, syscall.SO_KEEPALIVE),
		// RT-WEB-1: Go's net sets it on every listening socket and gives up the listen when it is
		// refused; it lets the web port be bound again right after a restart
		opt(syscall.SOL_SOCKET, syscall.SO_REUSEADDR),
		opt(syscall.IPPROTO_TCP, syscall.TCP_NODELAY),
		opt(syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE),
		opt(syscall.IPPROTO_TCP, syscall.TCP_KEEPINTVL),
		opt(syscall.IPPROTO_TCP, syscall.TCP_KEEPCNT),
		opt(syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY),
	}
}
