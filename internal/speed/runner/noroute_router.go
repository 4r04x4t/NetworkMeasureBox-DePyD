//go:build router

package runner

import "nmb/internal/speed"

// lookupReason: the router's resolver has no route classes; a failed lookup is dns_failed.
func lookupReason(error) speed.Reason { return speed.ReasonDNSFailed }
