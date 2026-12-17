//go:build !router

package fulld

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"nmb/internal/config/speedconf"
	"nmb/internal/probe/engine"
	"nmb/internal/probe/minute"
	"nmb/internal/report/dossier"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/probe/outage"
	"nmb/internal/probe/result"
	"nmb/internal/speedstore"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	fakeclock "nmb/internal/testbed/clock"
	"nmb/internal/web/api/status"
)

// The probe's outcomes reach the store as raw samples: answered with its RTT in µs, lost
// without one, not-measured not at all; the store computes the minute.
func TestHistorySamplesIntoStore(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	targets := []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}
	h, err := NewHistory(t.Context(), st, clk, targets)
	if err != nil {
		t.Fatal(err)
	}
	ms := t0.UnixMilli()
	h.RTT(0, ms, 1500*time.Microsecond)
	h.Sample(result.Result{Target: 0, Outcome: result.Answered, TxWallMs: ms})
	h.Sample(result.Result{Target: 0, Outcome: result.LostTimeout, TxWallMs: ms + 500})
	h.Sample(result.Result{Target: 1, Outcome: result.NotMeasured, TxWallMs: ms})
	h.Sample(result.Result{Target: 7, Outcome: result.Answered, TxWallMs: ms})
	h.Close(time.Minute)
	p, err := st.Samples(t.Context(), store.None[int64](), t0, t0.Add(time.Minute), "", 10)
	if err != nil || len(p.Rows) != 2 {
		t.Fatalf("stored %d samples, %v", len(p.Rows), err)
	}
	if v, ok := p.Rows[0].RTTus.Get(); !ok || v != 1500 || p.Rows[1].RTTus.Set() {
		t.Fatalf("rows %+v", p.Rows)
	}
	if n, _ := st.Rollup(t.Context(), t0.Add(2*time.Minute)); n != 1 {
		t.Fatalf("rolled %d minutes", n)
	}
}

// An outage the engine opens and closes is one stored row with its end and duration; a row left
// open by a run before is found again and closed, never stored twice.
func TestHistoryOutages(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	targets := []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	row := outage.Row{StartTS: t0.UnixMilli(), Cause: outage.CauseAllLost}
	h, _ := NewHistory(t.Context(), st, clk, targets)
	h.Outage(outage.Event{Kind: outage.Opened, Row: row})
	h.Close(time.Minute)
	h2, err := NewHistory(t.Context(), st, clk, targets) // a restart: the engine resumes the row
	if err != nil {
		t.Fatal(err)
	}
	h2.Outage(outage.Event{Kind: outage.Resumed, Row: row})
	row.EndTS, row.DurationMs, row.DurationSrc = row.StartTS+90_000, 90_000, outage.SrcMono
	h2.Outage(outage.Event{Kind: outage.Closed, Row: row})
	h2.Close(time.Minute)
	p, err := st.Outages(t.Context(), t0.Add(-time.Hour), t0.Add(time.Hour), "", 10)
	if err != nil || len(p.Rows) != 1 {
		t.Fatalf("%d rows %v", len(p.Rows), err)
	}
	o := p.Rows[0]
	if d, ok := o.DurationMS.Get(); !ok || d != 90_000 || !o.End.Set() || o.CauseCode.Or("") != outage.CauseAllLost {
		t.Fatalf("row %+v", o)
	}
}

// A speed-test row the result store accepted reaches the history with its values; an absent
// value stays absent.
func TestHistorySpeedRow(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, _ := NewHistory(t.Context(), st, clk, nil)
	down, ping, gate := int64(94_000_000), int64(12_500), int64(1)
	h.Speed(speedstore.Row{ID: 7, TS: t0.UnixMilli(), Trigger: "manual", Status: "ok", Engine: "librespeed",
		DownBps: &down, PingUs: &ping, GateVisible: &gate})
	h.Close(time.Minute)
	rows, err := st.SpeedtestsSince(t.Context(), 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%d rows %v", len(rows), err)
	}
	r := rows[0]
	h.db = st
	if got, more, ok := h.Rows(0, 10); !ok || more || len(got) != 1 || got[0].ID != r.ID || *got[0].DownBps != down {
		t.Fatalf("verb rows %+v %v %v", got, more, ok)
	}
	if r.DownBps.Or(0) != down || r.PingUs.Or(0) != ping || r.UpBps.Set() || !r.GateVisible.Or(false) || r.Engine != "librespeed" {
		t.Fatalf("row %+v", r)
	}
}

// The file history is imported once below the floor: a minute line, a closed outage and a
// speed row; a second Import adds nothing; a line at or above the floor is left out.
func TestHistoryImportOnce(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 30, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	root := t.TempDir()
	db, files := filepath.Join(root, "db"), filepath.Join(root, "nmbd")
	for _, d := range []string{db, files} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	addr := netip.MustParseAddr("192.0.2.1")
	writeImportFiles(t, files, t0, addr)
	st, err := sqlite.Open(sqlite.Options{Dir: db, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, err := NewHistory(t.Context(), st, clk, []netip.Addr{addr})
	if err != nil {
		t.Fatal(err)
	}
	h.db, h.files = st, files
	down := int64(5e7)
	rows := []speedstore.Row{{ID: 1, TS: t0.Add(-30 * time.Minute).UnixMilli(), Trigger: "schedule", Status: "ok", Engine: "librespeed", DownBps: &down}}
	h.Import(rows)
	h.imports.Wait()
	h.Import(rows)
	h.Close(time.Minute)
	mins, err := st.Minutes(t.Context(), time.Time{}, t0.Add(time.Hour), store.Some(h.ids[0]), "", 100)
	if err != nil || len(mins.Rows) != 1 {
		t.Fatalf("minutes %+v %v", mins, err)
	}
	sp, _ := st.SpeedtestsSince(t.Context(), 0, 10)
	outs, _ := st.Outages(t.Context(), time.Time{}, t0, "", 10)
	if len(sp) != 1 || len(outs.Rows) != 1 {
		t.Fatalf("speed %d outages %d", len(sp), len(outs.Rows))
	}
	if ok, _ := st.Imported(t.Context()); !ok {
		t.Fatal("no import row")
	}
}

// writeImportFiles writes the file history: a minute file with a line an hour before t0, one
// at t0 and garbage, and an outage list with one closed outage two hours before t0.
func writeImportFiles(t *testing.T, files string, t0 time.Time, addr netip.Addr) {
	t.Helper()
	old, now := t0.Add(-time.Hour).Unix()/60*60, t0.Unix()/60*60
	line := func(min int64) string {
		var s minute.Summary
		s.Minute, s.Sent, s.HasRTT, s.Min, s.Avg, s.Max, s.P95 = min/60, 120, true, 900, 1000, 1500, 1400
		return string(minute.AppendLine(nil, s, addr))
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(files, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("pm-20261203T09.txt", minute.Header+"\n"+line(old)+line(now)+"garbage\n")
	write("outages-2026-12.txt", outage.ListHeader+"\n"+`{"start_ts":`+strconv.FormatInt(t0.Add(-2*time.Hour).UnixMilli(), 10)+
		`,"end_ts":`+strconv.FormatInt(t0.Add(-2*time.Hour+time.Minute).UnixMilli(), 10)+`,"duration_ms":60000,"duration_src":"mono","cause":"all_targets_lost","lost_timeout":1,"lost_unsendable":0}`+"\n")
}

// --results and --outages read the persistent copy read-only while the daemon is stopped.
func TestOfflineResults(t *testing.T) {
	root := t.TempDir()
	p := Places{RunRoot: filepath.Join(root, "run"), StateRoot: filepath.Join(root, "state")}
	for _, d := range []string{p.RunRoot, p.StateRoot} {
		if err := os.MkdirAll(filepath.Join(d, historyFolder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	st, err := sqlite.Open(sqlite.Options{Dir: filepath.Join(p.RunRoot, historyFolder),
		PersistDir: filepath.Join(p.StateRoot, historyFolder), Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddSpeedtest(t.Context(), speedRow(speedstore.Row{TS: t0.UnixMilli(), Trigger: "manual", Status: "ok", Engine: "librespeed"})); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if p.offline(false)(&b) {
		t.Fatal("read while the store runs")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if !p.offline(false)(&b) || !strings.Contains(b.String(), `"engine":"librespeed"`) {
		t.Fatalf("results %q", b.String())
	}
	b.Reset()
	if !p.offline(true)(&b) || b.Len() != 0 {
		t.Fatalf("outages %q", b.String())
	}
}

// The status view's window reads the database's minutes (ids as the probe's index + 1) and
// the outages that reach into it, the open one included.
func TestStatusWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clk := fakeclock.New(t0, nil)
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(sqlite.Options{Dir: dir, Profile: sqlite.Profiles["low"], Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	h, err := NewHistory(t.Context(), st, clk, []netip.Addr{a, b})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(time.Minute)
	h.db = st
	_, err = st.ImportFiles(t.Context(), sqlite.Import{Floor: t0, Minutes: []sqlite.ImportMinute{
		{TargetID: h.ids[1], TS: t0.Add(-2 * time.Minute), Sent: 120, Lost: 1, RTTAvg: store.Some[int64](900)}},
		Outages: []store.Outage{{Start: t0.Add(-48 * time.Hour), End: store.Some(t0.Add(-47 * time.Hour)), CauseCode: store.Some("all_targets_lost")},
			{Start: t0.Add(-time.Hour), End: store.Some(t0.Add(-59 * time.Minute)), CauseCode: store.Some("all_targets_lost")}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.OpenOutage(t.Context(), t0.Add(-time.Minute), "all_targets_lost", store.Setup{}); err != nil {
		t.Fatal(err)
	}
	mins, outs, ok := statusWindow(h)(t0.Add(-24*time.Hour).UnixMilli(), t0.UnixMilli())
	if !ok || len(mins) != 1 || mins[0].Target != 2 || !mins[0].RTTAvg.OK || len(outs) != 2 || outs[1].EndTS != 0 {
		t.Fatalf("ok %v mins %+v outs %+v", ok, mins, outs)
	}
}

func TestMbpsToBps(t *testing.T) {
	for s, want := range map[string]int64{"100": 100_000_000, "0.5": 500_000, "12.25": 12_250_000, "": 0, "-1": 0, "0": 0,
		"1e3": 0, "abc": 0, "0.0000001": 0, "99999999999999": 0} {
		if got := mbpsToBps(s); got != want {
			t.Errorf("%q: %d, want %d", s, got, want)
		}
	}
}

// The dossier's rows come from the store; the CSV files are R-02's writers over the same rows.
func TestReportFromStore(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	st := newStoreAt(t, t0)
	tg, err := st.EnsureTarget(t.Context(), "192.0.2.1", "one", historyRole)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportFiles(t.Context(), sqlite.Import{Floor: t0, Minutes: []sqlite.ImportMinute{
		{TargetID: tg.ID, TS: t0.Add(-2 * time.Hour), Sent: 120, Lost: 2, RTTAvg: store.Some[int64](12000)},
		{TargetID: tg.ID, TS: t0.Add(-time.Hour), Sent: 120, RTTAvg: store.Some[int64](11000)}},
		Outages: []store.Outage{{Start: t0.Add(-90 * time.Minute), End: store.Some(t0.Add(-89 * time.Minute)),
			CauseCode: store.Some("all_targets_lost")}},
		Speeds: []store.Speedtest{speedRow(speedstore.Row{TS: t0.Add(-30 * time.Minute).UnixMilli(), Trigger: "manual", Status: "ok", Engine: "librespeed"})}}); err != nil {
		t.Fatal(err)
	}
	src := speedconf.Source{Folder: t.TempDir(), Owner: uint32(os.Getuid())} // #nosec G115 -- small test values; a Linux uid fits uint32
	start, end := t0.Add(-24*time.Hour).UnixMilli(), t0.UnixMilli()
	d, err := loadDossier(t.Context(), st, ispConf{src: src}, start, end, end)
	if err != nil || len(d.Minutes) != 2 || len(d.Speed) != 1 || len(d.Targets) < 1 {
		t.Fatalf("%+v %v", d, err)
	}
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dossier.Render(t.Context(), cat, "hu", d); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind, mark string
		lines      int
	}{{"ping", "", 3}, {"speed", "", 2}, {"outages", ",isp,", 2}} {
		var b bytes.Buffer
		if err := writeCSV(t.Context(), st, ispConf{src: src}, c.kind, start, end, &b); err != nil ||
			strings.Count(b.String(), "\n") != c.lines || !strings.Contains(b.String(), c.mark) {
			t.Fatalf("%s csv %v\n%s", c.kind, err, b.String())
		}
	}
}

func TestSelectHistoryProfile(t *testing.T) {
	cases := []struct {
		setting string
		ram     uint64
		want    string
	}{
		{"low", 4 << 30, "low"},
		{" LOW ", 4 << 30, "low"},
		{"standard", 256 << 20, "standard"},
		{"performance", 256 << 20, "performance"},
		{"auto", 256 << 20, "low"},
		{"auto", 512 << 20, "low"},
		{"auto", 4 << 30, "standard"},
		{"auto", 0, "standard"},
		{"", 512 << 20, "low"},
		{"unknown", 4 << 30, "standard"},
	}
	for _, tc := range cases {
		got := selectHistoryProfile(tc.setting, tc.ram)
		if got.Name != tc.want {
			t.Errorf("selectHistoryProfile(%q, %d) = %q, want %q", tc.setting, tc.ram, got.Name, tc.want)
		}
	}
}

func newTestHistoryAt(t *testing.T, t0 time.Time) (*sqlite.Store, *History, netip.Addr, *fakeclock.FakeClock) {
	t.Helper()
	clk := fakeclock.New(t0, nil)
	st := newStoreAt(t, t0)
	a := netip.MustParseAddr("192.0.2.1")
	h, err := NewHistory(t.Context(), st, clk, []netip.Addr{a})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(time.Minute) })
	h.db = st
	return st, h, a, clk
}

func TestStatusWindowOver64Outages(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	st, h, a, clk := newTestHistoryAt(t, t0)
	outs := make([]store.Outage, 80)
	for i := range outs {
		s := t0.Add(-20*time.Hour + time.Duration(i)*2*time.Minute)
		outs[i] = store.Outage{Start: s, End: store.Some(s.Add(20 * time.Second)), CauseCode: store.Some("all_targets_lost")}
	}
	mins := []sqlite.ImportMinute{{TargetID: h.ids[0], TS: t0.Add(-2 * time.Minute), Sent: 120, RTTAvg: store.Some[int64](5000)}}
	if _, err := st.ImportFiles(t.Context(), sqlite.Import{Floor: t0, Minutes: mins, Outages: outs}); err != nil {
		t.Fatal(err)
	}
	v, err := status.New(status.Deps{Clock: clk, Health: func() string { return "ok" }, Window: statusWindow(h)})
	if err != nil {
		t.Fatal(err)
	}
	v.Attach(status.Feed{Line: func() string { return outage.LineUp }, Probe: func() []engine.TargetReading { return []engine.TargetReading{{Addr: a}} }})
	v.Step()
	var body map[string]any
	if err := json.Unmarshal(v.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["outages_count"] != 80.0 || body["uptime_pct"] == nil || body["total_outage_sec"] == nil {
		t.Fatalf("got count=%v uptime=%v total=%v", body["outages_count"], body["uptime_pct"], body["total_outage_sec"])
	}
}

func TestStatusLineSinceFromHistory(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	wall := t0.UnixMilli()
	st1, h1, _, _ := newTestHistoryAt(t, t0)
	if _, err := st1.OpenOutage(t.Context(), t0.Add(-10*time.Minute), "all_targets_lost", store.Setup{}); err != nil {
		t.Fatal(err)
	}
	if got, ok := statusLineSince(h1)(outage.LineDown, wall); !ok || got != t0.Add(-10*time.Minute).UnixMilli() {
		t.Fatalf("open outage down since = %d %v", got, ok)
	}
	st2, h2, _, _ := newTestHistoryAt(t, t0)
	recentMin := sqlite.ImportMinute{TargetID: h2.ids[0], TS: t0.Add(-2 * time.Minute), Sent: 120}
	closed := store.Outage{Start: t0.Add(-2 * time.Hour), End: store.Some(t0.Add(-118 * time.Minute)), CauseCode: store.Some("all_targets_lost")}
	if _, err := st2.ImportFiles(t.Context(), sqlite.Import{Floor: t0, Minutes: []sqlite.ImportMinute{recentMin}, Outages: []store.Outage{closed}}); err != nil {
		t.Fatal(err)
	}
	if got, ok := statusLineSince(h2)(outage.LineUp, wall); !ok || got != t0.Add(-118*time.Minute).UnixMilli() {
		t.Fatalf("closed outage up since = %d %v", got, ok)
	}
	st3, h3, _, _ := newTestHistoryAt(t, t0)
	early := sqlite.ImportMinute{TargetID: h3.ids[0], TS: t0.Add(-3 * time.Hour), Sent: 120}
	late := sqlite.ImportMinute{TargetID: h3.ids[0], TS: t0.Add(-1 * time.Minute), Sent: 120}
	if _, err := st3.ImportFiles(t.Context(), sqlite.Import{Floor: t0, Minutes: []sqlite.ImportMinute{early, late}}); err != nil {
		t.Fatal(err)
	}
	if got, ok := statusLineSince(h3)(outage.LineUp, wall); !ok || got != t0.Add(-3*time.Hour).UnixMilli() {
		t.Fatalf("no-outage earliest minute up since = %d %v", got, ok)
	}
	_, h4, _, _ := newTestHistoryAt(t, t0)
	if _, ok := statusLineSince(h4)(outage.LineUp, wall); ok {
		t.Fatal("stale history without recent minute should not seed since_ts")
	}
}
