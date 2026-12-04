//go:build !router

package fulld

import (
	"nmb/internal/clock"
	"nmb/internal/web/api/terms"
)

// rtrTerms is the RTR card's parts (slice 2 of TERMS).
func (p Places) rtrTerms(rtrState, clock.Clock) terms.RTRDeps { return terms.RTRDeps{} }
