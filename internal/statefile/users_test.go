package statefile

import (
	"testing"

	"nmb/internal/testbed/tier"
)

// The halves of T-C03-76, T-C03-45 and T-C03-78 that need a second real user are declared here so
// every run reports them as not run (NMB-NOT-RUN, tier netns, feature users) instead of leaving
// them only in the notes (review round 2, contract minor 1, security minor 1). They need F-06b's
// netns.Users, which is not on this branch, and are written when F-06b is merged; the unit-tier
// stand-ins prove the same comparisons with an expected uid that is not the test user's, and the
// owner a root writer gives through the system-call seam.

// T-C03-76 and T-C03-45 with a file and a folder of another real owner (refused wrong_owner), and
// T-C03-78 with root writing a file for another real user (F-04c 3.9.4: fchown to the rule's
// owner, then the strict read of the same rule takes it). Stand-ins:
// TestPrimitiveRefusesPlantedEntries/other-owner, TestUnsafeRootsRefused, TestWriteGivesTheRuleOwner,
// TestAppendGivesTheRuleOwner.
func TestOwnerOfAnotherRealUser(t *testing.T) {
	tier.NotRun(t, tier.TierNetns, "users", tier.ReasonTierNotInRun,
		"a second real user needs F-06b's netns.Users (not on this branch); unit stand-ins TestPrimitiveRefusesPlantedEntries/other-owner, TestWriteGivesTheRuleOwner")
}
