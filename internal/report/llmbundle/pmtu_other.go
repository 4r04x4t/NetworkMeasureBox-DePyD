//go:build !linux && !router

package llmbundle

import (
	"context"
	"errors"
	"net/netip"

	"nmb/internal/clock"
)

// PMTU needs Linux's ICMP echo socket with its error queue.
func PMTU(context.Context, clock.Clock, netip.Addr) (PMTUResult, error) {
	return PMTUResult{}, errors.New("path MTU: Linux only")
}
