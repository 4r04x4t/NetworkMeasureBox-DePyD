package link

import (
	"testing"

	"nmb/internal/testbed/netns"
	"nmb/internal/testbed/tier"
	"nmb/platform/linux/tune"
)

// T-N01-58: StartTune and LinkTune on a real kernel namespace, idempotent on the second run.
func TestTuneInNamespace(t *testing.T) {
	tier.Need(t, tier.Netns, tier.Feature("box"))
	netns.Run(t, func(b *netns.Bed) {
		err := b.Node("a").Do(func() error {
			s, err := tune.Open(tune.ProcSys)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			first, failed := StartTune(s, tune.MemoryLow)
			if failed {
				t.Errorf("required failed: %+v", first.Failed)
			}
			if again, _ := StartTune(s, tune.MemoryLow); len(again.Changed) != 0 {
				t.Errorf("second start changed %+v", again.Changed)
			}
			if a := LinkTune(s, "lo"); len(a.Failed) != 0 {
				t.Errorf("per link: %+v", a.Failed)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
