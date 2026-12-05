//go:build !router

package store

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"nmb/internal/collector/wire"
)

func speedBody(box string, ids ...int) string {
	b := `{"box_uid": "` + box + `", "share_diagnostics": true, "speedtests": [`
	for i, id := range ids {
		if i > 0 {
			b += ","
		}
		b += `{"id": ` + strconv.Itoa(id) + `, "ts": ` + strconv.FormatInt(1799999000000+int64(id), 10) + `, "engine": "rtr"}`
	}
	return b + `], "events": [{"id": 1, "ts": 1799999000000, "kind": "outage"}]}`
}

func count(t *testing.T, s *Store, sql string) int64 {
	t.Helper()
	n, _, err := s.one(sql)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTokenQuotaRefuses507(t *testing.T) {
	s := open(t)
	s.Limits.Imported.SpeedPerBox = 3
	const other = "nmb-abcd-efgh-jkmp"
	if _, ref := ingest(t, s, who("py", 0), speedBody(uid, 1, 2)); ref != wire.RefNone {
		t.Fatal(ref.Code())
	}
	if _, ref := ingest(t, s, who("py", 0), speedBody(other, 1, 2)); ref != wire.RefStorageToken {
		t.Fatalf("over the token's storage: %s, want storage_limit_token", ref.Code())
	}
	if n := count(t, s, "SELECT count(*) FROM speedtest"); n != 2 {
		t.Fatalf("%d rows stored, want 2 (nothing of the refused body)", n)
	}
	if _, ref := ingest(t, s, who("other", 1), speedBody("nmb-abcd-efgh-jkmq", 1, 2)); ref != wire.RefNone {
		t.Fatalf("another token: %s", ref.Code())
	}
}

func TestWithdrawnConsentDeletesAfter24h(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedBody(uid, 1))
	if n := count(t, s, "SELECT count(*) FROM event"); n != 1 {
		t.Fatalf("events %d", n)
	}
	ingest(t, s, who("t1", 1), `{"box_uid": "`+uid+`", "share_diagnostics": false}`)
	if p, _ := s.DeleteWithdrawn(now + WithdrawDelay - 1); p.Events != 0 {
		t.Fatal("deleted before 24 h")
	}
	if p, err := s.DeleteWithdrawn(now + WithdrawDelay); err != nil || p.Events != 1 {
		t.Fatalf("after 24 h: %+v %v", p, err)
	}
	ingest(t, s, who("t1", 1), speedBody(uid, 2))
	ingest(t, s, who("t1", 1), `{"box_uid": "`+uid+`", "share_diagnostics": false}`)
	ingest(t, s, who("t1", 1), `{"box_uid": "`+uid+`", "share_diagnostics": true}`)
	if p, _ := s.DeleteWithdrawn(now + 2*WithdrawDelay); p.Events != 0 {
		t.Fatal("a consent given again did not keep the events")
	}
}

func TestPruneByTsOrReceived(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedBody(uid, 1, 2))
	if _, err := s.exec("UPDATE speedtest SET ts = NULL WHERE src_id = 2"); err != nil {
		t.Fatal(err)
	}
	p, err := s.Prune(now + 1)
	if err != nil || p.Speedtests != 2 {
		t.Fatalf("%+v %v: both rows are older (one by received)", p, err)
	}
	if p, _ := s.Prune(0); p.Speedtests != 0 {
		t.Fatal("pruned again")
	}
}

// --keep-days prunes a waiting conflict by the age of the row it shadows, and keeps a newer one.
func TestPruneTakesConflicts(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedWith(7, "rtr", 90))
	ingest(t, s, who("t1", 1), speedWith(7, "ookla", 50))
	ingest(t, s, who("t1", 1), pingWith(60))
	ingest(t, s, who("t1", 1), pingWith(61))
	if n := count(t, s, "SELECT count(*) FROM row_conflict"); n != 2 {
		t.Fatalf("conflicts %d", n)
	}
	if p, err := s.Prune(1799996400000); err != nil || p.Conflicts != 0 {
		t.Fatalf("pruned a conflict newer than the cutoff: %+v %v", p, err)
	}
	p, err := s.Prune(1799999000001)
	if err != nil || p.Conflicts != 2 || count(t, s, "SELECT count(*) FROM row_conflict") != 0 {
		t.Fatalf("%+v %v: the conflicts stay after their rows went", p, err)
	}
}

func TestRebindRefusesLimitAndUnknown(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedBody(uid, 1))
	ingest(t, s, who("t2", 1), speedBody("nmb-abcd-efgh-jkmp", 1))
	if err := s.Rebind(uid, "t2", 1); !errors.Is(err, ErrBoxLimit) {
		t.Fatalf("over the limit: %v", err)
	}
	if err := s.Rebind("nmb-zzzz-zzzz-zzzz", "t2", 0); !errors.Is(err, ErrNoBox) {
		t.Fatalf("unknown box: %v", err)
	}
	if err := s.Rebind(uid, "t2", 2); err != nil {
		t.Fatal(err)
	}
	if _, ref := ingest(t, s, who("t1", 1), speedBody(uid, 9)); ref != wire.RefOtherToken {
		t.Fatalf("old token after rebind: %s", ref.Code())
	}
}

func TestRemoveUploadsAndDryRun(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedBody(uid, 1))
	ingest(t, s, who("t1", 1), speedBody(uid, 2, 3))
	r, err := s.RemoveUploads(uid, []int64{2}, true)
	if err != nil || r.Rows[0] != 2 || count(t, s, "SELECT count(*) FROM speedtest") != 3 {
		t.Fatalf("dry run: %+v %v", r, err)
	}
	if _, err := s.RemoveUploads(uid, []int64{2}, false); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, "SELECT count(*) FROM speedtest"); n != 1 {
		t.Fatalf("%d rows left, want 1", n)
	}
	if _, err := s.RemoveUploads("nmb-abcd-efgh-jkmp", []int64{1}, false); !errors.Is(err, ErrNoUploads) {
		t.Fatalf("another box's upload: %v", err)
	}
}

func TestDeleteBoxCompactAndBackup(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), speedBody(uid, 1, 2))
	dst := filepath.Join(t.TempDir(), "copy.db")
	if err := s.Backup(dst); err != nil {
		t.Fatal(err)
	}
	if err := s.Backup(dst); err == nil {
		t.Fatal("backup over an existing file")
	}
	if n, err := s.DeleteBox(uid); err != nil || n < 4 {
		t.Fatalf("delete: %d %v", n, err)
	}
	if err := s.Compact(); err != nil {
		t.Fatal(err)
	}
	if count(t, s, "SELECT count(*) FROM speedtest")+count(t, s, "SELECT count(*) FROM box") != 0 {
		t.Fatal("rows left")
	}
	if _, err := s.DeleteBox(uid); !errors.Is(err, ErrNoBox) {
		t.Fatal("deleted twice")
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o600 || fi.Size() == 0 {
		t.Fatalf("backup file: %v %v", fi, err)
	}
}

// S-13 9.4: uploads chosen by source address and receipt time; removed ones are not chosen
// again; a selection that names nothing is refused.
func TestUploadsMatchingByAddressAndTime(t *testing.T) {
	s := open(t)
	a, b := who("t1", 1), who("t1", 1)
	b.Source, b.NowMs = "198.51.100.7", now+60_000
	ingest(t, s, a, speedBody(uid, 1))
	ingest(t, s, b, speedBody(uid, 2, 3))
	ids, err := s.UploadsMatching(uid, UploadSelect{Address: "198.51.100.7", Until: now + 120_000})
	if err != nil || len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("by address: %v %v", ids, err)
	}
	if ids, err := s.UploadsMatching(uid, UploadSelect{Since: now + 1, Until: now + 120_000}); err != nil || len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("by time: %v %v", ids, err)
	}
	if all, err := s.UploadsMatching(uid, UploadSelect{Until: now + 120_000}); err != nil || len(all) != 2 {
		t.Fatalf("all: %v %v", all, err)
	}
	if _, err := s.RemoveUploads(uid, ids, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UploadsMatching(uid, UploadSelect{Address: "198.51.100.7", Until: now + 120_000}); !errors.Is(err, ErrNoUploads) {
		t.Fatalf("a removed upload chosen again: %v", err)
	}
	if _, err := s.UploadsMatching("nmb-abcd-efgh-jkmp", UploadSelect{Until: now + 120_000}); !errors.Is(err, ErrNoUploads) {
		t.Fatalf("another box: %v", err)
	}
}
