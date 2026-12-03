//go:build !router && (!linux || 386)

package cloudflare

// readTCPInfo: no TCP_INFO outside Linux and on linux/386 (getsockopt goes through socketcall); the wrapper counts are used.
func readTCPInfo(any) (TCPInfo, bool) { return TCPInfo{}, false }
