//go:build !router

package store

import (
	"testing"

	"nmb/internal/collector/wire"
)

// Q-3 (brief S-13 6.4): audit records are kept 365 days; a rotated stream follows the same rule
// and its row goes when its records are gone; a current stream keeps its row and still links.
func TestPruneAuditRetention(t *testing.T) {
	const day = int64(86_400_000)
	s := open(t)
	old := who("t1", 1)
	all := records(t, 1, 4, "ok")
	if _, ref := post(t, s, old, chainA, 1, all[:2]); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, err := s.AuditRotate(uid, now+1); err != nil {
		t.Fatal(err)
	}
	if _, ref := post(t, s, old, chainB, 1, records(t, 1, 1, "ok")); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	later := old
	later.NowMs = now + 400*day
	if _, ref := post(t, s, later, chainB, 2, records(t, 2, 2, "ok")); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	p, err := s.PruneAudit(later.NowMs - 365*day)
	if err != nil || p.Records != 3 || p.Streams != 1 {
		t.Fatalf("pruned %+v %v", p, err)
	}
	chains, _ := s.AuditChains(uid)
	if len(chains) != 1 || chains[0].Chain != chainB || chains[0].LastSeq != 2 {
		t.Fatalf("chains left %+v", chains)
	}
	if _, ref := post(t, s, later, chainB, 3, records(t, 3, 3, "ok")); ref != wire.RefNone {
		t.Fatalf("current stream no longer links: %s", ref.Code())
	}
}
