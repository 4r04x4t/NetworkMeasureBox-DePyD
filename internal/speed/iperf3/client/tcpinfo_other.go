//go:build !linux

package client

// readTCPInfo: TCP_INFO is read on Linux only; elsewhere the values are not measured.
func readTCPInfo(any) (TCPInfo, bool) { return TCPInfo{}, false }

// congestionName: not read outside Linux.
func congestionName(any) string { return "" }
