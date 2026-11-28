//go:build linux

package client

import (
	"syscall"
	"time"
	"unsafe"
)

// readTCPInfo reads TCP_INFO of a connection with getsockopt(2). syscall has the struct
// (syscall.TCPInfo: only 8- and 32-bit members, so one layout on every architecture, the first
// 104 bytes of the kernel's struct tcp_info) but no reader; golang.org/x/sys is a test-only module
// (docs/DEPENDENCIES.md), so the call is issued here. A connection that is not a syscall.Conn,
// or a refused call, gives false: the values are then not measured.
func readTCPInfo(conn any) (TCPInfo, bool) {
	var ti syscall.TCPInfo
	if !getsockopt(conn, syscall.TCP_INFO, unsafe.Pointer(&ti), unsafe.Sizeof(ti)) { // #nosec G103 -- getsockopt(2) fills the struct through its address
		return TCPInfo{}, false
	}
	return TCPInfo{RTT: time.Duration(ti.Rtt) * time.Microsecond, RcvRTT: time.Duration(ti.Rcv_rtt) * time.Microsecond, SndCwnd: ti.Snd_cwnd, SndMSS: ti.Snd_mss,
		TotalRetrans: ti.Total_retrans}, true
}

// congestionName reads TCP_CONGESTION, the algorithm the kernel uses on the connection.
func congestionName(conn any) string {
	// TCP_CA_NAME_MAX of the kernel.
	var name [16]byte

	if !getsockopt(conn, syscall.TCP_CONGESTION, unsafe.Pointer(&name[0]), uintptr(len(name))) { // #nosec G103 -- getsockopt(2) fills the buffer through its address
		return ""
	}
	for i, c := range name {
		if c == 0 {
			return string(name[:i])
		}
	}
	return string(name[:])
}

// getsockopt runs getsockopt(fd, IPPROTO_TCP, opt, p, &size) on the connection's descriptor.
func getsockopt(conn any, opt int, p unsafe.Pointer, size uintptr) bool {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return false
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return false
	}
	var errno syscall.Errno
	n := uint32(size) // #nosec G115 -- the sizes are the small fixed buffers above
	cerr := raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.IPPROTO_TCP, uintptr(opt),
			uintptr(p), uintptr(unsafe.Pointer(&n)), 0) // #nosec G103 -- getsockopt(2) writes the length back through its address
	})
	return cerr == nil && errno == 0
}
