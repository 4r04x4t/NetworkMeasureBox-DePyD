package ipc

import (
	"testing"

	"nmb/internal/testbed/tier"
)

// The halves of T-IPC-2 and T-C03-83 that need two real users (F-04c section 6 runs T-IPC-2 in
// the integration tier) are declared here so every run reports them as not run (NMB-NOT-RUN,
// tier netns, feature users) instead of leaving them only in the notes (review round 2, contract
// minor 1, security minor 1). They need F-06b's netns.Users, which is not on this branch; a netns
// test is tier.Need and one netns.Run (hermeticcheck), so they are written when F-06b is merged.
// Until then the unit-tier stand-ins prove the same comparisons with an expected uid that is not
// the test user's.

// T-IPC-2 with two real users: a peer of another uid than a verb's callers is refused, and the
// components are those of its SO_PEERCRED uid. Stand-ins: TestCallerAllowList,
// TestPeerResolvedFromCredentials.
func TestPeerCheckWithTwoRealUsers(t *testing.T) {
	tier.NotRun(t, tier.TierNetns, "users", tier.ReasonTierNotInRun,
		"two real users need F-06b's netns.Users (not on this branch); unit stand-ins TestCallerAllowList, TestPeerResolvedFromCredentials")
}

// T-C03-83 with an impostor of another real uid: its socket refused by the owner check through
// the handle, and one swapped in after the check refused by SO_PEERCRED. Stand-ins:
// TestClientChecksTheServersUser, TestBridgeSocketOwnedByTheInitSystem.
func TestImpostorOfAnotherRealUser(t *testing.T) {
	tier.NotRun(t, tier.TierNetns, "users", tier.ReasonTierNotInRun,
		"an impostor of another real uid needs F-06b's netns.Users (not on this branch); unit stand-ins TestClientChecksTheServersUser, TestBridgeSocketOwnedByTheInitSystem")
}
