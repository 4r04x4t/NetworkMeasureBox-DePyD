package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// T-COLS-PING/SPEED/OUTAGE/EVENT. REQ-RE-0295, REQ-RE-0296, REQ-CL-0008, REQ-CL-0014,
// REQ-CL-0015, REQ-CL-0191, REQ-RM-0199, REQ-WP-0109, KF-0289, KF-0261: the column lists are the
// frozen lists of spec/vectors/export/columns.json; the first 27 speed columns are the old ones
// and every later fact is appended.
func TestREQRE0295_REQRE0296_ColumnVectors(t *testing.T) {
	lists := map[string][]string{"ping": PingColumns(), "speed": SpeedColumns(), "outages": OutageColumns(),
		"events": EventColumns()}
	for _, v := range loadVectors(t, "columns", "columns", 4) {
		var in struct{ Kind string }
		var want struct {
			Columns []string
			Count   int
			Old     int
		}
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		got := lists[in.Kind]
		if !slices.Equal(got, want.Columns) || len(got) != want.Count {
			t.Errorf("%s: columns %q, want %q", v.ID, got, want.Columns)
		}
		if in.Kind == "speed" && want.Old != OldSpeedColumns {
			t.Errorf("old speed columns: %d, want %d", OldSpeedColumns, want.Old)
		}
		delete(lists, in.Kind)
	}
	if len(lists) != 0 {
		t.Errorf("no vector for %v", lists)
	}
	old := []string{"timestamp_iso", "timestamp_ms", "trigger", "status", "engine", "colo", "connection_type",
		"client_ip", "client_ipv6", "isp_name", "down_mbps", "up_mbps", "down_pct_of_offered", "up_pct_of_offered", "ping_ms",
		"jitter_ms", "loss_pct", "bufferbloat_grade", "bufferbloat_delta_ms", "down_loaded_lat_ms", "up_loaded_lat_ms",
		"server_id", "server_name", "server_host", "server_location", "result_url", "error"}
	if !slices.Equal(SpeedColumns()[:OldSpeedColumns], old) {
		t.Error("the first 27 speed columns moved (tests/test_csv_exports.py@7b7b05b:15-19)")
	}
}

type speedInput struct {
	Row         speedstore.Row
	ISPName     string   `json:"isp_name"`
	BoxID       string   `json:"box_id"`
	OfferedDown int64    `json:"offered_down_bps"`
	OfferedUp   int64    `json:"offered_up_bps"`
	LocalHosts  []string `json:"local_hosts"`
	SetupKnown  bool     `json:"setup_known"`
}

func (in speedInput) options() Options {
	o := Options{ISPName: in.ISPName, BoxID: in.BoxID,
		Contract: statuscode.Contract{OfferedDown: in.OfferedDown, OfferedUp: in.OfferedUp},
		IsLocal:  func(host string) bool { return slices.Contains(in.LocalHosts, host) }}
	if in.SetupKnown {
		o.Setup = &Setup{Known: pythonSetupCodes}
	}
	return o
}

// oneRow runs a whole export of one row and returns the header and the row's line.
func oneRow(t *testing.T, header []string, run func(*bytes.Buffer) error) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(&out); err != nil {
		t.Fatal(err)
	}
	ls := lines(t, out.String())
	if len(ls) != 2 || ls[0] != strings.Join(header, ",") {
		t.Fatalf("output %q: want the header and one row", out.String())
	}
	rec, err := csv.NewReader(strings.NewReader(ls[1])).Read()
	if err != nil || len(rec) != len(header) {
		t.Fatalf("row %q: %d cells, %v; want %d", ls[1], len(rec), err, len(header))
	}
	return ls[1]
}

// T-COLS-SPEED, T-MISSING, T-ISP, Phase 0 comparison. REQ-RE-0296, REQ-CL-0008, REQ-CL-0014,
// REQ-CL-0202, REQ-RM-1153, REQ-RE-0298, REQ-RM-0199, KF-0407, KF-0070, KF-0034, KF-0107,
// KF-0128, KF-0289, KF-0411: speed rows as spec/vectors/export/speed-row.json has them; the
// vectors captured from Python name each cell that differs.
func TestREQRE0296_KF0407_SpeedRowVectors(t *testing.T) {
	for _, v := range loadVectors(t, "speed-row", "speed_row", 13) {
		var in speedInput
		var want struct{ Line string }
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		got := oneRow(t, SpeedColumns(), func(out *bytes.Buffer) error {
			return WriteSpeed(context.Background(), out, pagerOf(in.Row), in.options())
		})
		if got != want.Line {
			t.Errorf("%s:\n got %s\nwant %s", v.ID, got, want.Line)
		}
	}
}

// T-MISSING. KF-0407, KF-0070, REQ-CL-0202: for every status that is not a completed test (and
// not a partial error) no measured column is written, whatever the row stores.
func TestKF0407_KF0070_NoValuesOfARowThatMeasuredNothing(t *testing.T) {
	cols := SpeedColumns()
	measured := []string{"down_mbps", "up_mbps", "down_pct_of_offered", "up_pct_of_offered", "ping_ms", "jitter_ms", "loss_pct",
		"bufferbloat_grade", "bufferbloat_delta_ms", "down_loaded_lat_ms", "up_loaded_lat_ms"}
	o := Options{Contract: statuscode.Contract{OfferedDown: 1_000_000, OfferedUp: 1_000_000}}
	for _, status := range []string{"skipped_busy", "error", "", "OK", "unknown"} {
		r := speedstore.Row{ID: 1, TS: 1, Trigger: "schedule", Status: status, Engine: "ookla", DownBps: ptr(int64(0)),
			UpBps: ptr(int64(5)), PingUs: ptr(int64(0)), JitterUs: ptr(int64(0)), LossPct: ptr(0.0),
			BufferbloatGrade: ptr("A"), BufferbloatDeltaMs: ptr(0.0), DownLoadedLatMs: ptr(0.0), UpLoadedLatMs: ptr(0.0),
			ReasonCode: ptr("busy")}
		line := oneRow(t, cols, func(out *bytes.Buffer) error { return WriteSpeed(context.Background(), out, pagerOf(r), o) })
		rec, _ := csv.NewReader(strings.NewReader(line)).Read()
		for _, name := range measured {
			if cell := rec[slices.Index(cols, name)]; cell != "" {
				t.Errorf("status %q: %s = %q, want empty", status, name, cell)
			}
		}
	}
}

// KF-0261, KF-0289 (stated gap): the stored facts that have no column yet are listed here, so a
// new column is a decision (appended, never inserted), not an accident. raw_json is exported
// only through servers_all.
func TestKF0261_StoredFactsWithoutAColumnAreListed(t *testing.T) {
	notExported := []string{"raw_json", "reason_code", "engine_version", "bytes_down", "bytes_up", "streams_down",
		"streams_up", "ip_version", "gate_visible", "gate_peak_kbps", "cpu_peak_pct", "client_ip_checked_ts",
		"connection_type_source", "isp_name_source", "user_agent_custom"}
	renamed := map[string]string{"id": "row_id", "ts": "timestamp_ms", "down_bps": "down_mbps", "up_bps": "up_mbps",
		"ping_us": "ping_ms", "jitter_us": "jitter_ms", "cycle_ts": "cycle_time_iso", "duration_ms": "duration_s",
		"box_uid": "box_id", "isp_name": "isp_seen"}
	cols := SpeedColumns()
	for _, stored := range speedstore.Columns() {
		name := stored
		if r, ok := renamed[stored]; ok {
			name = r
		}
		if slices.Contains(cols, name) == slices.Contains(notExported, stored) {
			t.Errorf("stored column %s: exported and listed as not exported must differ", stored)
		}
	}
}

type pingInput struct {
	Row struct {
		TS       int64
		TargetID *int64 `json:"target_id"`
		Addr     string
		Label    string
		Role     string
		Sent     int64
		Lost     int64
		Min      *int64 `json:"rtt_min_us"`
		Avg      *int64 `json:"rtt_avg_us"`
		P95      *int64 `json:"rtt_p95_us"`
		Max      *int64 `json:"rtt_max_us"`
		Jitter   *int64 `json:"jitter_us"`
	}
}

// T-COLS-PING, T-MISSING, Phase 0 comparison. REQ-CL-0014, REQ-CL-0151, REQ-CL-0152,
// REQ-RM-1153, REQ-RE-0298, KF-0484, KF-0111, KF-0034, KF-0359, KF-0414: ping rows as
// spec/vectors/export/ping-row.json has them (the target's role is a column; a minute without a
// ping sent has no loss; the address is the one stored with the row's target).
func TestREQCL0152_KF0484_PingRowVectors(t *testing.T) {
	for _, v := range loadVectors(t, "ping-row", "ping_row", 7) {
		var in pingInput
		var want struct{ Line string }
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		r := in.Row
		m := PingMinute{TS: r.TS, TargetID: r.TargetID, Addr: r.Addr, Label: r.Label, Role: r.Role, Sent: r.Sent, Lost: r.Lost,
			RTTMin: r.Min, RTTAvg: r.Avg, RTTP95: r.P95, RTTMax: r.Max, Jitter: r.Jitter}
		got := oneRow(t, PingColumns(), func(out *bytes.Buffer) error {
			return WritePing(context.Background(), out, pagerOf(m), Options{})
		})
		if got != want.Line {
			t.Errorf("%s:\n got %s\nwant %s", v.ID, got, want.Line)
		}
	}
}

// T-COLS-EVENT. REQ-CL-0015, REQ-CL-0018, KF-0129, KF-0035: event rows as
// spec/vectors/export/event-row.json has them.
func TestREQCL0015_EventRowVectors(t *testing.T) {
	for _, v := range loadVectors(t, "event-row", "event_row", 3) {
		var in struct{ Row Event }
		var want struct{ Line string }
		decode(t, v.ID, v.Input, &in)
		decode(t, v.ID, v.Expect.Output, &want)
		got := oneRow(t, EventColumns(), func(out *bytes.Buffer) error {
			return WriteEvents(context.Background(), out, pagerOf(in.Row))
		})
		if got != want.Line {
			t.Errorf("%s:\n got %s\nwant %s", v.ID, got, want.Line)
		}
	}
}

type setupInput struct {
	History []struct {
		TS      int64
		Mode    string
		Uplink  string
		ISPPath string `json:"isp_path"`
		Source  string
	}
	Minute int64 `json:"minute_ms"`
}

// T-SETUP. REQ-RM-0199, KF-0355: the setup codes of a ping minute from a fake of C-11's
// history; a change and back inside one minute is "changed" (spec/vectors/export/setup-minute.json).
func TestREQRM0199_KF0355_SetupMinuteVectors(t *testing.T) {
	for _, v := range loadVectors(t, "setup-minute", "setup_minute", 8) {
		var in setupInput
		decode(t, v.ID, v.Input, &in)
		var want map[string]string
		decode(t, v.ID, v.Expect.Output, &want)
		s := &Setup{Known: pythonSetupCodes}
		for _, h := range in.History {
			s.History = append(s.History, SetupPoint{TS: h.TS, SetupCodes: SetupCodes{h.Mode, h.Uplink, h.ISPPath, h.Source}})
		}
		line := oneRow(t, PingColumns(), func(out *bytes.Buffer) error {
			return WritePing(context.Background(), out, pagerOf(PingMinute{TS: in.Minute, Sent: 1}), Options{Setup: s})
		})
		rec, _ := csv.NewReader(strings.NewReader(line)).Read()
		got := map[string]string{"mode": rec[15], "uplink": rec[16], "isp_path": rec[17], "source": rec[18]}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", v.ID, got, want)
		}
	}
}

// T-SETUP. REQ-RM-0199: before C-11 gives its code lists the setup cells are empty, never
// today's setup or an unchecked code; a history that is not sorted is refused; the last minute
// of all time does not overflow.
func TestREQRM0199_SetupEdges(t *testing.T) {
	a := SetupCodes{"mode_a", "ethernet", "direct_public", "recorded"}
	for _, s := range []*Setup{nil, {}, {History: []SetupPoint{{TS: 0, SetupCodes: a}}}} {
		if got := s.minute(60_000); got != (SetupCodes{}) {
			t.Errorf("setup %+v: %+v, want empty cells", s, got)
		}
		if got := s.label(a); got != (SetupCodes{}) {
			t.Errorf("setup %+v: label %+v, want empty", s, got)
		}
	}
	unsorted := &Setup{Known: pythonSetupCodes, History: []SetupPoint{{TS: 9}, {TS: 3}}}
	err := WritePing(context.Background(), &bytes.Buffer{}, pagerOf[PingMinute](), Options{Setup: unsorted})
	if !errors.Is(err, ErrSetupOrder) {
		t.Errorf("unsorted history: %v", err)
	}
	s := &Setup{Known: pythonSetupCodes, History: []SetupPoint{{TS: 0, SetupCodes: a}, {TS: math.MaxInt64, SetupCodes: SetupCodes{Mode: "mode_b", Source: "recorded"}}}}
	if got := s.minute(math.MaxInt64 - 5); got.Source != SourceChanged {
		t.Errorf("minute at the end of time: %+v", got)
	}
	if got := s.minute(math.MinInt64); got != (SetupCodes{}) {
		t.Errorf("minute before all history: %+v", got)
	}
}

// serversAll reads only what it must (REQ-CL-0008): bounds and odd shapes give an empty cell.
func TestREQCL0008_ServersAllBounds(t *testing.T) {
	row := func(raw string) *speedstore.Row { return &speedstore.Row{Engine: "fastcom", RawJSON: &raw} }
	for _, raw := range []string{"", "null", "[]", "{", `{"servers":{"host":"a.example"}}`, `{"servers":"a.example"}`,
		`{"servers":[{"host":5}]}`, `{"servers":[{"host":"` + strings.Repeat("a", 256) + `"}]}`,
		`{"servers":[{"host":"a.example"}],"pad":"` + strings.Repeat("x", maxRawBytes) + `"}`} {
		if got := serversAll(row(raw)); got != "" {
			t.Errorf("raw %.40q: %q, want empty", raw, got)
		}
	}
	many := `{"servers":[` + strings.Repeat(`{"host":"h.example"},`, 99) + `{"host":"h.example"}]}`
	if got := strings.Count(serversAll(row(many)), "h.example"); got != maxServers {
		t.Errorf("%d hosts, want the cap %d", got, maxServers)
	}
	if got := serversAll(&speedstore.Row{Engine: "fastcom"}); got != "" {
		t.Errorf("no raw data: %q", got)
	}
}

// FuzzServersAll: any stored raw data gives a bounded list of hosts and never panics.
func FuzzServersAll(f *testing.F) {
	f.Add(`{"servers":[{"host":"a.example"},{"host":"b.example"}]}`)
	f.Add(`{"servers":[1,null,{"host":null},[[[[]]]]]}`)
	f.Add(`[`)
	f.Fuzz(func(t *testing.T, raw string) {
		got := serversAll(&speedstore.Row{Engine: "fastcom", RawJSON: &raw})
		if n := len(strings.Split(got, " ")); n > maxServers || len(got) > maxServers*(maxServerHost+1) {
			t.Fatalf("%d hosts, %d bytes", n, len(got))
		}
	})
}
