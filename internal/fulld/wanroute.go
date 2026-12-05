//go:build !router

package fulld

import (
	"io"
	"os"

	"nmb/internal/netx"
)

// readProcRoute is the kernel's IPv4 route table for the gateway's WAN counters (package GAPS-4),
// at most 64 KiB.
func readProcRoute() ([]byte, error) {
	f, err := os.Open(netx.SystemSources().Route)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, 64<<10))
}
