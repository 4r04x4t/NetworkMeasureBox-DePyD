//go:build !router

package store

import (
	"strings"
	"testing"

	sq "github.com/ncruces/go-sqlite3"

	"nmb/internal/collector/wire"
)

const (
	now = int64(1_800_000_000_000)
	uid = "nmb-abcd-efgh-jkmn"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func parse(t *testing.T, body string) *wire.Ingest {
	t.Helper()
	in, ref := wire.ParseIngest([]byte(body), wire.Options{Limits: wire.IngestLimits(), NowMs: now})
	if ref != wire.RefNone {
		t.Fatalf("ParseIngest: %s", ref.Code())
	}
	return in
}

func who(token string, maxBoxes int64) Who {
	return Who{Token: token, MaxBoxes: maxBoxes, Source: "192.0.2.1", NowMs: now}
}

func ingest(t *testing.T, s *Store, w Who, body string) (wire.Added, wire.Refusal) {
	t.Helper()
	a, ref, err := s.Ingest(w, parse(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return a, ref
}

const first = `{"box_uid": "` + uid + `", "box_name": "Shop", "case_id": "C-1",
  "speedtests": [{"id": 1, "ts": 1799999000000, "engine": "rtr", "down_bps": 90000000},
                 {"id": 2, "ts": 1799999100000, "engine": "ookla", "down_bps": 95000000}],
  "ping_hours": [{"hour": 1799996400000, "target": "192.0.2.53", "sent": 60, "lost": 1}]}`

func TestIngestStoresAndRepeatAddsNothing(t *testing.T) {
	s := open(t)
	a, ref := ingest(t, s, who("t1", 1), first)
	if ref != wire.RefNone || a.Speedtests != 2 || a.PingHours != 1 {
		t.Fatalf("first upload: %+v %s", a, ref.Code())
	}
	a, ref = ingest(t, s, who("t1", 1), first)
	if ref != wire.RefNone || a.Speedtests != 0 {
		t.Fatalf("repeat: %+v %s, want nothing added", a, ref.Code())
	}
	if n, _, _ := s.one("SELECT count(*) FROM speedtest"); n != 2 {
		t.Errorf("speedtest rows %d, want 2", n)
	}
	if n, _, _ := s.one("SELECT count(*) FROM upload_log WHERE box_uid = ?", uid); n != 2 {
		t.Errorf("upload records %d, want 2", n)
	}
	if n, _, _ := s.one("SELECT count(*) FROM speedtest WHERE received = ? AND upload_id IS NOT NULL", now); n != 2 {
		t.Errorf("rows with receipt time and upload %d, want 2", n)
	}
}

func TestBindingToFirstToken(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), first)
	if _, ref := ingest(t, s, who("t2", 1), first); ref != wire.RefOtherToken {
		t.Errorf("other token: %s, want other_token", ref.Code())
	}
	// an orphaned box (a Python row without a token name) is refused to everyone
	if _, err := s.exec("UPDATE box SET token_name = NULL"); err != nil {
		t.Fatal(err)
	}
	if _, ref := ingest(t, s, who("t1", 1), first); ref != wire.RefOtherToken {
		t.Errorf("orphaned box: %s, want other_token", ref.Code())
	}
}

func TestBoxLimitOfToken(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), first)
	other := strings.Replace(first, uid, "nmb-zzzz-zzzz-zzzz", 1)
	if _, ref := ingest(t, s, who("t1", 1), other); ref != wire.RefBoxLimit {
		t.Errorf("second box on a one-box token: %s, want box_limit", ref.Code())
	}
	if _, ref := ingest(t, s, who("t1", 0), other); ref != wire.RefNone {
		t.Errorf("token without a limit: %s", ref.Code())
	}
}

func TestRowCapRefusesButKeepsBoxRow(t *testing.T) {
	s := open(t)
	s.Limits.SpeedPerBox = 3
	ingest(t, s, who("t1", 1), first)
	withdraw := strings.Replace(first, `"case_id": "C-1",`, `"case_id": "C-1", "share_diagnostics": false, "allow_remote_control": true,`, 1)
	withdraw = strings.ReplaceAll(withdraw, `"id": 1,`, `"id": 7,`)
	withdraw = strings.ReplaceAll(withdraw, `"id": 2,`, `"id": 8,`)
	a, ref := ingest(t, s, who("t1", 1), withdraw)
	if ref != wire.RefStorageBox || a != (wire.Added{}) {
		t.Fatalf("over the cap: %+v %s, want storage_limit_box", a, ref.Code())
	}
	if n, _, _ := s.one("SELECT remote_allowed FROM box WHERE box_uid = ?", uid); n != 1 {
		t.Error("the box row's consent was not updated with a 507")
	}
	if n, _, _ := s.one("SELECT count(*) FROM speedtest"); n != 2 {
		t.Errorf("rows %d after a 507, want 2", n)
	}
}

func TestCorrectionsOnlyOwnRows(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), first)
	ingest(t, s, who("t2", 1), strings.Replace(first, uid, "nmb-zzzz-zzzz-zzzz", 1))
	fix := `{"box_uid": "` + uid + `", "corrections": [{"cid": 1, "id": 1, "field": "down_bps", "value": "11.0"},
	  {"cid": 2, "id": 2, "field": "ts", "value": "5"}]}`
	a, ref := ingest(t, s, who("t1", 1), fix)
	if ref != wire.RefNone || a.Corrected != 1 {
		t.Fatalf("corrections: %+v %s, want one applied", a, ref.Code())
	}
	if v, _, _ := s.one("SELECT down_bps FROM speedtest WHERE box_uid = ? AND src_id = 1", uid); v != 11 {
		t.Errorf("own row down_bps %d, want 11", v)
	}
	if v, _, _ := s.one("SELECT down_bps FROM speedtest WHERE box_uid = 'nmb-zzzz-zzzz-zzzz' AND src_id = 1"); v != 90000000 {
		t.Errorf("another box's row changed to %d", v)
	}
}

func TestEventsAndReportOnlyWithConsentAndWindow(t *testing.T) {
	s := open(t)
	body := `{"box_uid": "` + uid + `", "share_diagnostics": SHARE,
	  "events": [{"id": 1, "ts": 1799999000000, "severity": "warn", "source": "probe", "kind": "x", "detail": "d"}],
	  "diagnostics": {"ts": 1799999000000, "markdown": "# r"}}`
	a, _ := ingest(t, s, who("t1", 1), strings.Replace(body, "SHARE", "false", 1))
	if a.Events != 0 || a.Diagnostics != 0 {
		t.Fatalf("without consent: %+v", a)
	}
	a, _ = ingest(t, s, who("t1", 1), strings.Replace(body, "SHARE", "true", 1))
	if a.Events != 1 || a.Diagnostics != 1 {
		t.Fatalf("with consent: %+v", a)
	}
	again := strings.Replace(strings.Replace(body, "SHARE", "true", 1), `"ts": 1799999000000, "markdown"`, `"ts": 1799999500000, "markdown"`, 1)
	if a, _ = ingest(t, s, who("t1", 1), again); a.Diagnostics != 0 {
		t.Errorf("a second report inside the window was stored")
	}
}

func TestPollHandsOutAndRefuses(t *testing.T) {
	s := open(t)
	ingest(t, s, who("t1", 1), first)
	for _, args := range []string{`{"engine": "rtr"}`, `{"engine": "rm -rf"}`} {
		if _, err := s.exec("INSERT INTO command (box_uid, created, kind, args) VALUES (?, ?, 'speedtest', ?)", uid, now, args); err != nil {
			t.Fatal(err)
		}
	}
	poll := func(w Who, allow bool) ([]wire.Command, wire.Refusal) {
		body := `{"box_uid": "` + uid + `", "allow_remote_control": ` + map[bool]string{true: "true", false: "false"}[allow] + `}`
		p, ref := wire.ParsePoll([]byte(body), wire.Options{Limits: wire.PollLimits(), NowMs: now})
		if ref != wire.RefNone {
			t.Fatal(ref.Code())
		}
		c, ref, err := s.Poll(w, p)
		if err != nil {
			t.Fatal(err)
		}
		return c, ref
	}
	if _, ref := poll(who("t2", 1), true); ref != wire.RefOtherToken {
		t.Errorf("poll with another token: %s", ref.Code())
	}
	cmds, _ := poll(who("t1", 1), true)
	if len(cmds) != 1 || cmds[0].Engine != "rtr" {
		t.Fatalf("handed out %+v, want only the rtr command", cmds)
	}
	if st, _, _ := s.text("SELECT state FROM command WHERE args LIKE '%rm%'"); st != "refused" {
		t.Errorf("a command outside the list is %q, want refused", st)
	}
	if _, err := s.exec("INSERT INTO command (box_uid, created, kind, args) VALUES (?, ?, 'upload', '{}')", uid, now); err != nil {
		t.Fatal(err)
	}
	if cmds, _ = poll(who("t1", 1), false); len(cmds) != 0 {
		t.Error("commands handed out with remote control off")
	}
	if n, _, _ := s.one("SELECT count(*) FROM command WHERE state = 'queued'"); n != 0 {
		t.Error("queued commands not refused with remote control off")
	}
}

func TestSpeedColumnsMatchWire(t *testing.T) {
	cols := strings.Split(speedColumns, ", ")
	if len(cols) != wire.NumSpeedFields {
		t.Fatalf("%d columns, wire has %d", len(cols), wire.NumSpeedFields)
	}
	for i, c := range cols {
		want := wire.SpeedFieldName(i)
		if i == wire.SpID {
			want = "src_id"
		}
		if c != want {
			t.Errorf("column %d is %s, wire member %s", i, c, want)
		}
	}
}

// TestPythonDatabaseOpens: a database made by the Python server (its seven tables, without the
// later and the native columns) opens, gets the columns, and its rows stay.
func TestPythonDatabaseOpens(t *testing.T) {
	dir := t.TempDir()
	c, err := sq.Open(dir + "/" + FileName)
	if err != nil {
		t.Fatal(err)
	}
	py := strings.NewReplacer(", diagnostics_shared INTEGER DEFAULT 0,\n    remote_allowed INTEGER DEFAULT 0", "",
		", server_ip TEXT,\n    uplink_kind TEXT, isp_path TEXT, setup_source TEXT", "").Replace(schema)
	py = py[:strings.Index(py, "CREATE TABLE IF NOT EXISTS collector_meta")]
	if err := c.Exec(py + "INSERT INTO box (box_uid, token_name) VALUES ('" + uid + "', 'old');"); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open(python database) = %v", err)
	}
	defer func() { _ = s.Close() }()
	if _, ref := ingest(t, s, who("old", 0), first); ref != wire.RefNone {
		t.Fatalf("upload to the Python box with its token: %s", ref.Code())
	}
}
