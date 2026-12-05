//go:build !router

package store

import (
	"strconv"
	"testing"

	"nmb/internal/collector/wire"
)

// speedWith is one speed row of id with an engine and a download.
func speedWith(id int, engine string, down int) string {
	return `{"box_uid": "` + uid + `", "speedtests": [{"id": ` + strconv.Itoa(id) + `, "ts": 1799999000000, "engine": "` +
		engine + `", "down_bps": ` + strconv.Itoa(down) + `}]}`
}

func pingWith(sent int) string {
	return `{"box_uid": "` + uid + `", "ping_hours": [{"hour": 1799996400000, "target": "192.0.2.53", "sent": ` +
		strconv.Itoa(sent) + `, "lost": 1}]}`
}

// T-COL-04: an identical repeat is ignored; a row under a stored id with other content is kept
// in row_conflict, the stored row unchanged, the answer 200 with nothing added; the upload
// record counts it.
func TestConflictKeptNotDropped(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedWith(7, "rtr", 90))
	if a, ref := ingest(t, s, who("t1", 1), speedWith(7, "rtr", 90)); ref != wire.RefNone || a.Speedtests != 0 {
		t.Fatalf("repeat: %+v %s", a, ref.Code())
	}
	if n := count(t, s, "SELECT count(*) FROM row_conflict"); n != 0 {
		t.Fatalf("a repeat kept as a conflict: %d", n)
	}
	if a, ref := ingest(t, s, who("t1", 1), speedWith(7, "ookla", 50)); ref != wire.RefNone || a.Speedtests != 0 {
		t.Fatalf("conflict: %+v %s", a, ref.Code())
	}
	if n := count(t, s, "SELECT count(*) FROM row_conflict WHERE kind = 'speedtest' AND src_id = 7 AND json_extract(row, '$[4]') = 'ookla'"); n != 1 {
		t.Fatalf("conflict rows %d", n)
	}
	if n := count(t, s, "SELECT count(*) FROM speedtest WHERE src_id = 7 AND engine = 'rtr' AND down_bps = 90"); n != 1 {
		t.Fatal("the stored row changed")
	}
	if n := count(t, s, "SELECT id_conflicts FROM upload_log ORDER BY id DESC LIMIT 1"); n != 1 {
		t.Fatalf("upload record id_conflicts %d", n)
	}
	if n, err := s.Conflicts(uid); err != nil || n != 1 {
		t.Fatalf("Conflicts %d %v", n, err)
	}
}

// T-COL-04, forged ids first: a forged upload takes ids, the real rows wait as conflicts;
// removing the forged upload moves the real rows into place.
func TestForgedFirstThenRemove(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedWith(7, "forged", 1))
	ingest(t, s, who("t1", 1), speedWith(7, "rtr", 90))
	r, err := s.RemoveUploads(uid, []int64{1}, true)
	if err != nil || r.Rows[0] != 1 || r.Restored != 1 || count(t, s, "SELECT count(*) FROM row_conflict") != 1 {
		t.Fatalf("dry run %+v %v", r, err)
	}
	if r, err = s.RemoveUploads(uid, []int64{1}, false); err != nil || r.Restored != 1 {
		t.Fatalf("remove %+v %v", r, err)
	}
	if n := count(t, s, "SELECT count(*) FROM speedtest WHERE src_id = 7 AND engine = 'rtr' AND down_bps = 90 AND upload_id = 2"); n != 1 {
		t.Fatal("the real row is not in place")
	}
	if n := count(t, s, "SELECT count(*) FROM row_conflict"); n != 0 {
		t.Fatalf("conflicts left %d", n)
	}
}

// T-COL-04: a ping hour replaced with other values keeps its earlier version, which comes back
// when the replacing upload is removed; an equal hour keeps nothing.
func TestPingHourVersionComesBack(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), pingWith(60))
	ingest(t, s, who("t1", 1), pingWith(60))
	if n := count(t, s, "SELECT count(*) FROM row_conflict"); n != 0 {
		t.Fatalf("an equal hour kept: %d", n)
	}
	ingest(t, s, who("t1", 1), pingWith(5))
	if n := count(t, s, "SELECT ping_replaced FROM upload_log WHERE id = 3"); n != 1 {
		t.Fatalf("ping_replaced %d", n)
	}
	if _, err := s.RemoveUploads(uid, []int64{3}, false); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, "SELECT sent FROM ping_hour"); n != 60 {
		t.Fatalf("hour after remove: sent %d", n)
	}
}

// T-COL-04: row-swap exchanges the stored row with its conflict; without one it is refused;
// a ping hour is not swapped.
func TestSwapRow(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedWith(7, "rtr", 90))
	if err := s.SwapRow(uid, KindSpeedtest, 7); err != ErrNoConflict {
		t.Fatalf("no conflict: %v", err)
	}
	ingest(t, s, who("t1", 1), speedWith(7, "ookla", 50))
	if err := s.SwapRow(uid, KindPingHour, 7); err != ErrNoConflict {
		t.Fatalf("ping hour: %v", err)
	}
	if err := s.SwapRow(uid, KindSpeedtest, 7); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, "SELECT count(*) FROM speedtest WHERE src_id = 7 AND engine = 'ookla' AND upload_id = 2"); n != 1 {
		t.Fatal("the conflict is not the stored row")
	}
	if n := count(t, s, "SELECT count(*) FROM row_conflict WHERE json_extract(row, '$[4]') = 'rtr' AND upload_id = 1"); n != 1 {
		t.Fatal("the stored row is not the conflict")
	}
}

// T-COL-04: a body that would pass the side table's cap is refused with 507; nothing of it is
// kept, the upload record says why.
func TestConflictCap507(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedWith(7, "rtr", 90))
	fill := "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < " + strconv.Itoa(MaxConflictsPerBox) +
		") INSERT INTO row_conflict (box_uid, kind, src_id, row) SELECT '" + uid + "', 'event', i, '[]' FROM n"
	if err := s.c.Exec(fill); err != nil {
		t.Fatal(err)
	}
	if _, ref := ingest(t, s, who("t1", 1), speedWith(7, "ookla", 50)); ref != wire.RefConflictLimit {
		t.Fatalf("refusal %s", ref.Code())
	}
	if n := count(t, s, "SELECT count(*) FROM row_conflict"); n != MaxConflictsPerBox {
		t.Fatalf("conflicts %d", n)
	}
	if n := count(t, s, "SELECT count(*) FROM upload_log WHERE refusal = 'conflict_limit_box'"); n != 1 {
		t.Fatal("the upload record does not say why")
	}
	if a, ref := ingest(t, s, who("t1", 1), speedWith(8, "rtr", 90)); ref != wire.RefNone || a.Speedtests != 1 {
		t.Fatalf("a new id at the cap: %+v %s", a, ref.Code())
	}
}
