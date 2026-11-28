//go:build !linux

package client

// readTCPInfo: TCP_INFO is read on Linux only; elsewhere the values are not measured.
func readTCPInfo(any) (TCPInfo, bool) { return TCPInfo{}, false }

// congestionName: not read outside Linux.
func congestionName(any) string { return "" }

// sockRecvBuf: SO_RCVBUF is set and read on Linux only.
func sockRecvBuf(any, int) (int, bool) { return 0, false }
