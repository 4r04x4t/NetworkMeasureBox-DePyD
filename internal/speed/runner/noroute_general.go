//go:build !router

package runner

import (
	"errors"

	"nmb/internal/speed"
)

// ErrNoRoute is a Resolve answer for a name whose addresses are all of a family the box has no
// default route for (an IPv6-only server on a box without IPv6; LOGFIX 7c): not a DNS failure.
var ErrNoRoute = errors.New("runner: the server has no address of a routed family")

// ReasonNoRoute is the row reason of ErrNoRoute.
const ReasonNoRoute = reasonNoRoute

// lookupReason is the row reason of a failed lookup.
func lookupReason(err error) speed.Reason {
	if errors.Is(err, ErrNoRoute) {
		return ReasonNoRoute
	}
	return speed.ReasonDNSFailed
}
