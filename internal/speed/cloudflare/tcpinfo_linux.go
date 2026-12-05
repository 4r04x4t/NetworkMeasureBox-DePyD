//go:build !router && linux && !386

package cloudflare

import (
	"syscall"
	"unsafe"
)

// tcpInfoRaw is struct tcp_info up to tcpi_rcv_wnd (offset 232). syscall.TCPInfo is its first
// 104 bytes; every later member is naturally aligned, so one layout on 32- and 64-bit; host
// byte order as the kernel writes it.
type tcpInfoRaw struct {
	base                                             syscall.TCPInfo
	PacingRate, MaxPacingRate, BytesAcked, BytesRecv uint64 // 104..135
	SegsOut, SegsIn, NotsentBytes, MinRTT            uint32 // 136..151
	DataSegsIn, DataSegsOut                          uint32 // 152..159
	DeliveryRate, BusyTime, RwndLimited, SndbufLim   uint64 // 160..191
	Delivered, DeliveredCE                           uint32 // 192..199
	BytesSent, BytesRetrans                          uint64 // 200..215
	DsackDups, ReordSeen, RcvOoopack, SndWnd         uint32 // 216..231
	RcvWnd                                           uint32 // 232..235
	_                                                uint32
}

// Offsets of the ends of the optional fields.
const (
	endAcked  = 136
	endSent   = 216
	endRcvWnd = 236
)

// readTCPInfo reads TCP_INFO with getsockopt(2) through the connection's raw descriptor; a
// connection that is no syscall.Conn, or a refused call, gives false (not measured).
func readTCPInfo(conn any) (TCPInfo, bool) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return TCPInfo{}, false
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return TCPInfo{}, false
	}
	var x tcpInfoRaw
	n := uint32(unsafe.Sizeof(x)) // #nosec G103 G115 -- fixed small struct
	var errno syscall.Errno
	cerr := raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.IPPROTO_TCP, syscall.TCP_INFO,
			uintptr(unsafe.Pointer(&x)), uintptr(unsafe.Pointer(&n)), 0) // #nosec G103 -- getsockopt(2) fills the struct through its address
	})
	if cerr != nil || errno != 0 {
		return TCPInfo{}, false
	}
	return convert(&x, n), true
}

func convert(x *tcpInfoRaw, n uint32) TCPInfo {
	out := TCPInfo{RTTus: x.base.Rtt, Retrans: x.base.Total_retrans, Lost: x.base.Lost}
	if n >= endAcked {
		out.BytesAcked, out.BytesReceived, out.HasAcked = x.BytesAcked, x.BytesRecv, true
	}
	if n >= endSent {
		out.BytesSent, out.BytesRetrans, out.HasSent = x.BytesSent, x.BytesRetrans, true
	}
	if n >= endRcvWnd {
		out.RcvWnd, out.HasRcvWnd = x.RcvWnd, true
	}
	return out
}

// readOutQ reads SIOCOUTQ (TIOCOUTQ on a socket): bytes written but not yet acknowledged.
func readOutQ(conn any) (uint64, bool) {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return 0, false
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var n int32
	var errno syscall.Errno
	cerr := raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCOUTQ, uintptr(unsafe.Pointer(&n))) // #nosec G103 -- ioctl(2) writes the count through its address
	})
	if cerr != nil || errno != 0 || n < 0 {
		return 0, false
	}
	return uint64(n), true
}
