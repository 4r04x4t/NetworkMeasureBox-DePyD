//go:build !router

package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"nmb/internal/collector/wire"
)

// T-COL-70..75 at the store (brief S-13 7.1, 7.3): the gapless stream, the link check, a repeat
// taken only byte for byte, both versions kept, a forged-first stream, new chains and their cap,
// the side table's cap, the record cap, and audit-rotate.

const (
	chainA = "00112233445566778899aabbccddeeff"
	chainB = "ffeeddccbbaa99887766554433221100"
)

// records makes seq from..to of a sealed chain; note varies the content (a forger's version).
func records(t *testing.T, from, to int64, note string) []string {
	t.Helper()
	prev, out := wire.ZeroHash, []string{}
	for seq := int64(1); seq <= to; seq++ {
		line := `{"seq":` + strconv.FormatInt(seq, 10) + `,"ts":1800000000000,"boot":"0a0b0c0d","actor":"box",` +
			`"actor_kind":"box","action":"check","values":{"result":"` + note + `"},"prev":"` + prev + `","hash":""}`
		sealed, ok := wire.SealAudit([]byte(line))
		if !ok {
			t.Fatal("seal")
		}
		var m struct{ Hash string }
		_ = json.Unmarshal(sealed, &m)
		prev = m.Hash
		if seq >= from {
			out = append(out, string(sealed))
		}
	}
	return out
}

func auditBody(t *testing.T, chain string, first int64, lines []string) *wire.Logs {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"protocol": 1, "box_uid": uid, "share_diagnostics": true, "kind": "audit",
		"chain": chain, "first_seq": first, "lines": lines})
	l, ref := wire.ParseLogs(b)
	if ref != wire.RefNone {
		t.Fatalf("ParseLogs: %s", ref.Code())
	}
	return l
}

func post(t *testing.T, s *Store, w Who, chain string, first int64, lines []string) (AuditResult, wire.Refusal) {
	t.Helper()
	res, ref, err := s.Audit(w, auditBody(t, chain, first, lines))
	if err != nil {
		t.Fatal(err)
	}
	return res, ref
}

func TestAuditGaplessLinkedAndRepeat(t *testing.T) {
	s := open(t)
	w := who("t1", 1)
	all := records(t, 1, 5, "ok")
	if res, ref := post(t, s, w, chainA, 1, all[:3]); ref != wire.RefNone || res.Acked != 3 || res.Stored != 3 || !res.NewChain {
		t.Fatalf("first: %+v %s", res, ref.Code())
	}
	if res, ref := post(t, s, w, chainA, 5, all[4:]); ref != wire.RefSequenceGap || res.Acked != 3 {
		t.Fatalf("gap: %+v %s", res, ref.Code())
	}
	if res, ref := post(t, s, w, chainA, 2, all[1:]); ref != wire.RefNone || res.Acked != 5 || res.Stored != 2 {
		t.Fatalf("identical repeat then new: %+v %s", res, ref.Code())
	}
	var stored string
	stored, _, _ = s.text("SELECT line FROM audit WHERE seq = 4")
	if stored != all[3] {
		t.Fatal("a record was not stored byte for byte")
	}
}

func TestAuditLinkBroken409(t *testing.T) {
	s := open(t)
	w := who("t1", 1)
	post(t, s, w, chainA, 1, records(t, 1, 2, "ok"))
	other := records(t, 3, 3, "forged") // links to another chain's seq 2
	if res, ref := post(t, s, w, chainA, 3, other); ref != wire.RefAuditConflict || res.Acked != 2 {
		t.Fatalf("%+v %s", res, ref.Code())
	}
	if n := count(t, s, "SELECT count(*) FROM audit_conflict"); n != 1 {
		t.Fatalf("conflicts kept: %d", n)
	}
	// the chain stays in conflict: even the real next record is refused until audit-rotate
	if _, ref := post(t, s, w, chainA, 3, records(t, 3, 3, "ok")); ref != wire.RefAuditConflict {
		t.Fatalf("after a conflict: %s", ref.Code())
	}
}

// T-COL-72: a party with the token posts forged records first; the real box's records conflict,
// both versions are kept with their source addresses, and audit-rotate lets the box start over.
func TestAuditForgedFirst(t *testing.T) {
	s := open(t)
	forger := who("t1", 1)
	forger.Source = "198.51.100.66"
	post(t, s, forger, chainA, 1, records(t, 1, 3, "forged"))
	real := records(t, 1, 3, "ok")
	if res, ref := post(t, s, who("t1", 1), chainA, 1, real); ref != wire.RefAuditConflict || res.Acked != 3 {
		t.Fatalf("%+v %s", res, ref.Code())
	}
	confl, err := s.AuditConflicts(uid)
	if err != nil || len(confl) != 3 || confl[0].Source != "192.0.2.1" || confl[0].StoredSource.Text != "198.51.100.66" {
		t.Fatalf("%+v %v", confl, err)
	}
	if n, err := s.AuditRotate(uid, now+1); err != nil || n != 1 {
		t.Fatalf("rotate %d %v", n, err)
	}
	if res, ref := post(t, s, who("t1", 1), chainA, 1, real); ref != wire.RefNone || res.Stored != 3 || !res.NewChain {
		t.Fatalf("after rotate: %+v %s", res, ref.Code())
	}
	if n := count(t, s, "SELECT count(*) FROM audit"); n != 6 {
		t.Fatalf("records kept: %d, want both versions", n)
	}
}

func TestAuditChainsAndLimit(t *testing.T) {
	s := open(t)
	w := who("t1", 1)
	for i := 0; i < MaxAuditChains; i++ {
		chain := strings.Repeat(strconv.Itoa(i), 32)
		if res, ref := post(t, s, w, chain, 1, records(t, 1, 1, "ok")); ref != wire.RefNone || !res.NewChain {
			t.Fatalf("chain %d: %s", i, ref.Code())
		}
	}
	if _, ref := post(t, s, w, chainB, 1, records(t, 1, 1, "ok")); ref != wire.RefChainLimit {
		t.Fatalf("ninth chain: %s", ref.Code())
	}
	chains, _ := s.AuditChains(uid)
	if len(chains) != MaxAuditChains || chains[0].Closed != 0 || chains[1].Closed == 0 {
		t.Fatalf("chains %+v", chains)
	}
	// the older chain is closed: its next record is a conflict
	if _, ref := post(t, s, w, strings.Repeat("0", 32), 2, records(t, 2, 2, "ok")); ref != wire.RefAuditConflict {
		t.Fatalf("closed chain: %s", ref.Code())
	}
	nt, err := s.AuditNotables(now-1, 100)
	if err != nil || len(nt) != MaxAuditChains {
		t.Fatalf("notables %d %v", len(nt), err)
	}
}

// A chain opened past seq 1 (the box's earlier records were taken by another collector) takes
// its first record without a prev to check, then links.
func TestAuditChainOpenedLate(t *testing.T) {
	s := open(t)
	recs := records(t, 40, 42, "ok")
	if res, ref := post(t, s, who("t1", 1), chainA, 40, recs); ref != wire.RefNone || res.Acked != 42 {
		t.Fatalf("%+v %s", res, ref.Code())
	}
	if _, ref := post(t, s, who("t1", 1), chainA, 39, records(t, 39, 39, "ok")); ref != wire.RefAuditConflict {
		t.Fatalf("below the chain's first: %s", ref.Code())
	}
}

func TestAuditConflictCapAndFull(t *testing.T) {
	s := open(t)
	w := who("t1", 1)
	post(t, s, w, chainA, 1, records(t, 1, 1, "ok"))
	fill := "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < " + strconv.Itoa(MaxAuditConflicts) +
		") INSERT INTO audit_conflict (box_uid, chain, seq, received, line) SELECT '" + uid + "', 'x', i, 0, '{}' FROM n"
	if err := s.c.Exec(fill); err != nil {
		t.Fatal(err)
	}
	if _, ref := post(t, s, w, chainA, 1, records(t, 1, 1, "forged")); ref != wire.RefAuditConflictLimit {
		t.Fatalf("conflict cap: %s", ref.Code())
	}
	if n := count(t, s, "SELECT refused FROM audit_chain"); n != 1 {
		t.Fatalf("refused records not counted: %d", n)
	}
	s2 := open(t)
	post(t, s2, w, chainA, 1, records(t, 1, 1, "ok"))
	fill = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < " + strconv.Itoa(MaxAuditRecords-1) +
		") INSERT INTO audit (box_uid, chain, rotated, seq, received, line) SELECT '" + uid + "', 'old', 1, i, 0, '{}' FROM n"
	if err := s2.c.Exec(fill); err != nil {
		t.Fatal(err)
	}
	if _, ref := post(t, s2, w, chainA, 2, records(t, 2, 2, "ok")); ref != wire.RefAuditFull {
		t.Fatalf("record cap: %s", ref.Code())
	}
	if n := count(t, s2, "SELECT count(*) FROM audit"); n != MaxAuditRecords {
		t.Fatalf("records %d: something was dropped or added", n)
	}
}

func TestAuditBindingAndBoxDelete(t *testing.T) {
	s := open(t)
	post(t, s, who("t1", 1), chainA, 1, records(t, 1, 1, "ok"))
	if _, ref := post(t, s, who("t2", 1), chainA, 2, records(t, 2, 2, "ok")); ref != wire.RefOtherToken {
		t.Fatalf("other token: %s", ref.Code())
	}
	if _, err := s.DeleteBox(uid); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []string{"audit", "audit_chain", "audit_conflict"} {
		if n := count(t, s, "SELECT count(*) FROM "+tb); n != 0 {
			t.Errorf("%s keeps %d rows after box-delete", tb, n)
		}
	}
}
