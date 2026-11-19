package statefile

import (
	"os"
	"path/filepath"
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
)

// The halves of T-C03-76, T-C03-45 and T-C03-78 that need a second real user run in the namespace
// tier on F-06b's netns.Users: the bed's uid 0 holds CAP_CHOWN over its user namespace, so files
// and folders it hands to uid 1 are owned by another real user of the kernel. Unit stand-ins:
// TestPrimitiveRefusesPlantedEntries/other-owner, TestUnsafeRootsRefused, TestWriteGivesTheRuleOwner,
// TestAppendGivesTheRuleOwner.

// T-C03-76 and T-C03-45: a file and a folder of another real owner are refused wrong_owner;
// T-C03-78: root writing a file for another real user (F-04c 3.9.4) gives it that owner, and the
// strict read of the same rule takes it.
func TestOwnerOfAnotherRealUser(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"), tier.Feature("users"))
	netns.Run(t, func(b *netns.Bed) {
		f := newFixture(t)
		if err := f.dir.WriteAtomic("theirs.json", []byte("{}"), fileRule()); err != nil {
			t.Fatal(err)
		}
		if err := os.Lchown(filepath.Join(f.path, "theirs.json"), 1, 1); err != nil {
			t.Fatal(err)
		}
		_, err := f.dir.Read("theirs.json", fileRule())
		wantReason(t, err, ReasonWrongOwner)

		other := FileRule{UID: 1, GID: AnyGroup, Mode: 0o644, MaxBytes: 64}
		if err := f.dir.WriteAtomic("given.json", []byte("{}"), other); err != nil {
			t.Fatalf("root writing for uid 1: %v", err)
		}
		if st := stat(t, filepath.Join(f.path, "given.json")); st.Uid != 1 {
			t.Fatalf("the written file is owned by %d, want 1", st.Uid)
		}
		if data, err := f.dir.Read("given.json", other); err != nil || string(data) != "{}" {
			t.Fatalf("the strict read of the rule's owner: %q %v", data, err)
		}

		if err := os.Mkdir(filepath.Join(f.path, "..", "foreign"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Lchown(filepath.Join(f.path, "..", "foreign"), 1, 1); err != nil {
			t.Fatal(err)
		}
		_, err = f.root.Sub("foreign", compRule())
		wantReason(t, err, ReasonWrongOwner)
	}, netns.Users(2))
}
