//go:build !router

package cloudflare

// TCPInfo is the part of the kernel's struct tcp_info the engine reads (brief 4.2 steps 4, 7).
// Each Has* says the kernel wrote the field (older kernels write a shorter struct).
type TCPInfo struct {
	BytesAcked    uint64 // tcpi_bytes_acked (4.1+)
	BytesReceived uint64 // tcpi_bytes_received (4.1+)
	BytesSent     uint64 // tcpi_bytes_sent (4.19+), retransmissions included
	BytesRetrans  uint64
	RcvWnd        uint32 // tcpi_rcv_wnd (5.x+)
	RTTus         uint32
	Retrans       uint32 // tcpi_total_retrans
	Lost          uint32
	HasAcked      bool
	HasSent       bool
	HasRcvWnd     bool
}
