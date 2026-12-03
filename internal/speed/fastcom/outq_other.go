//go:build !router && !linux

package fastcom

import "net"

// outq is not available off Linux: uploads count the written bytes, marked in the record.
func outq(net.Conn) (uint64, bool) { return 0, false }
