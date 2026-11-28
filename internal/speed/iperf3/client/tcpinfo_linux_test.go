//go:build linux

package client

import (
	"testing"
	"unsafe"
)

// struct tcp_info puts tcpi_min_rtt at byte 148 on every architecture (include/uapi/linux/tcp.h).
func TestTCPInfoMinLayout(t *testing.T) {
	var x tcpInfoMin
	if off, size := unsafe.Offsetof(x.MinRTT), unsafe.Sizeof(x); off != 148 || size != 152 {
		t.Fatalf("min_rtt at %d, size %d; want 148, 152", off, size)
	}
}
