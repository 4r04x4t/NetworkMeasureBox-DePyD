package export

// Independent verifier tests of R-02a (branch verify/R-02-behaviour, round 1), taken in by fix
// round 1 as passing checks. Made-up data only. The stepPager keys go down: the event export is
// newest first (fix of R02-B4/VS-1), so each case breaks only the one rule it names.

import (
	"bytes"
	"context"
	"encoding/csv"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"nmb/internal/report/statuscode"
	"nmb/internal/speedstore"
)

// hostileTexts are texts an outside server or a planted stick line could store.
func hostileTexts() []string {
	return []string{"", "=1+1", "+1", "-1", "@SUM(A1)", "\t=1", "\r=1", "\n=1", "  =1", " \t =1", "＝1", "＋1",
		"－1", "＠1", "a,b", "a;b", "a\"b", "\"", "\"\"", "a\r\nb", "\r\n", "x\n=1", "\x00", "\xff\xfe=1", "\x1b[31m",
		" =1", " @x", "\u0085=1", "--", "---", " -- ", "'", "'=1", " ", "  ", "x ", " x", "=", "-", "0x1F", "1e5",
		strings.Repeat("=", 300), "\",=1\r\n=2", "a\x7fb", "café", "日本", "\U0001F600", "=\xc3", "\xc3=1", "\xe2\x80"}
}

// readAll parses a whole export with a standard reader; every record must have the header's
// number of cells and the output must hold no bare CR or LF inside a record.
func readAll(t *testing.T, out string, cols int) [][]string {
	t.Helper()
	if !utf8.ValidString(out) {
		t.Fatalf("output is not UTF-8")
	}
	for _, line := range lines(t, out) {
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("a record holds a line break: %q", line)
		}
	}
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = cols
	rec, err := r.ReadAll()
	if err != nil {
		t.Fatalf("a standard reader refuses the export: %v", err)
	}
	if len(rec) != len(lines(t, out)) {
		t.Fatalf("%d records in %d lines", len(rec), len(lines(t, out)))
	}
	return rec
}

func startsFormulaCell(cell string) bool {
	c := strings.TrimLeft(cell, " ")
	r, _ := utf8.DecodeRuneInString(c)
	return cell != "--" && c != "" && strings.ContainsRune("=+-@\t\r\n＝＋－＠", r)
}

// REQ-CL-0018, REQ-RE-0009, KF-0129 through the real encoders: every text member of every row
// kind filled with every hostile text. Each record keeps the header's cell count, no text cell
// starts a formula, no cell holds a control character.
func TestVerify_HostileTextInEveryTextColumn(t *testing.T) {
	for _, h := range hostileTexts() {
		hostileSpeed(t, h)
		hostilePing(t, h)
		hostileEvents(t, h)
	}
}

// anyCode is a Known that accepts everything: the worst C-11 could do.
func anyCode(SetupColumn, string) bool { return true }

// badCell: a cell that starts a formula or holds a control character.
func badCell(cell string) bool {
	return startsFormulaCell(cell) || strings.IndexFunc(cell, isControl) >= 0
}

func hostileSpeed(t *testing.T, h string) {
	t.Helper()
	speedText := []string{"trigger", "status", "engine", "colo", "connection_type", "client_ip", "client_ipv6", "isp_name",
		"bufferbloat_grade", "server_name", "server_host", "server_location", "result_url", "error", "bound_iface",
		"bound_ip", "tcp_window", "box_id", "nmb_version", "box_mode", "client_ip_source", "server_ip", "servers_all",
		"uplink_kind", "isp_path", "setup_source", "isp_seen"}
	cols := SpeedColumns()
	raw := `{"servers":[{"host":` + jsonString(h) + `},{"host":"b.example"}]}`
	rows := []speedstore.Row{
		{ID: 1, TS: 1, Trigger: h, Status: "ok", Engine: h, Colo: &h, ConnectionType: &h, ClientIP: &h, ClientIPv6: &h,
			BufferbloatGrade: &h, ServerName: &h, ServerHost: &h, ServerLocation: &h, ResultURL: &h, Error: &h, BoundIface: &h,
			BoundIP: &h, TCPWindow: &h, BoxUID: &h, NMBVersion: &h, BoxMode: &h, ClientIPSource: &h, ServerIP: &h,
			UplinkKind: &h, ISPPath: &h, SetupSource: &h, ISPName: &h},
		{ID: 2, TS: 2, Trigger: "web", Status: h, Engine: "fastcom", RawJSON: &raw},
	}
	o := Options{ISPName: h, BoxID: h, Setup: &Setup{Known: anyCode}}
	var out bytes.Buffer
	if err := WriteSpeed(context.Background(), &out, pagerOf(rows...), o); err != nil {
		t.Fatal(err)
	}
	for _, rec := range readAll(t, out.String(), len(cols))[1:] {
		for _, name := range speedText {
			if cell := rec[slices.Index(cols, name)]; badCell(cell) {
				t.Errorf("speed %s of %q: cell %q", name, h, cell)
			}
		}
	}
}

func hostilePing(t *testing.T, h string) {
	t.Helper()
	var out bytes.Buffer
	m := PingMinute{TS: 60_000, Addr: h, Label: h, Role: h, Sent: 1}
	hist := []SetupPoint{{TS: 0, SetupCodes: SetupCodes{h, h, h, h}}}
	if err := WritePing(context.Background(), &out, pagerOf(m), Options{Setup: &Setup{Known: anyCode, History: hist}}); err != nil {
		t.Fatal(err)
	}
	for _, rec := range readAll(t, out.String(), len(PingColumns()))[1:] {
		for _, i := range []int{3, 4, 13, 14, 15, 16, 17, 18} {
			if badCell(rec[i]) {
				t.Errorf("ping column %d of %q: cell %q", i, h, rec[i])
			}
		}
	}
}

func hostileEvents(t *testing.T, h string) {
	t.Helper()
	var out bytes.Buffer
	if err := WriteEvents(context.Background(), &out, pagerOf(Event{ID: 1, TS: 1, Severity: h, Source: h, Kind: h, Detail: h})); err != nil {
		t.Fatal(err)
	}
	for _, rec := range readAll(t, out.String(), len(EventColumns()))[1:] {
		for _, cell := range rec[3:] {
			if badCell(cell) {
				t.Errorf("event cell of %q: %q", h, cell)
			}
		}
	}
}

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range strings.ToValidUTF8(s, "�") {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte("0123456789abcdef"[r>>4])
			b.WriteByte("0123456789abcdef"[r&15])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// randInt picks int64 values of every size, a third of them from the edges.
func randInt(rng *rand.Rand) func() int64 {
	edge := []int64{math.MinInt64, math.MinInt64 + 1, -1, 0, 1, 4, 5, 49, 50, 4999, 5000, 9999, 10_000, 1<<31 - 1, 1 << 31,
		1 << 32, 1<<53 + 1, math.MaxInt64 - 5000, math.MaxInt64}
	return func() int64 {
		if rng.Intn(3) == 0 {
			return edge[rng.Intn(len(edge))]
		}
		return rng.Int63() >> uint(rng.Intn(63)) * int64(1-2*rng.Intn(2))
	}
}

// randFloat picks float64 edge values.
func randFloat(rng *rand.Rand) func() *float64 {
	edge := []float64{math.NaN(), math.Inf(1), math.Inf(-1), math.Copysign(0, -1), 0, 1e-320, 5e-324, 1e21, -1e300,
		math.MaxFloat64, 0.1 + 0.2, -0.5, 100}
	return func() *float64 {
		v := edge[rng.Intn(len(edge))]
		return &v
	}
}

// Random stored numbers of every size in every numeric member: the number cells stay plain
// decimals (or empty), the row keeps its cell count (REQ-RM-1153, KF-0414, also 32-bit).
func TestVerify_RandomNumbersStayPlainCells(t *testing.T) {
	rng := rand.New(rand.NewSource(20261202)) // #nosec G404 -- a fixed seed so the test repeats; no secret
	pick, pf := randInt(rng), randFloat(rng)
	cols := SpeedColumns()
	numeric := []string{"timestamp_ms", "down_mbps", "up_mbps", "down_pct_of_offered", "up_pct_of_offered", "ping_ms",
		"jitter_ms", "loss_pct", "bufferbloat_delta_ms", "down_loaded_lat_ms", "up_loaded_lat_ms", "server_id", "row_id",
		"duration_s", "retransmits"}
	var rows []speedstore.Row
	for range 3000 {
		rows = append(rows, speedstore.Row{ID: pick(), TS: pick(), Status: "ok", Engine: "ookla", ServerID: ptr(pick()),
			DownBps: ptr(pick()), UpBps: ptr(pick()), PingUs: ptr(pick()), JitterUs: ptr(pick()), LossPct: pf(),
			BufferbloatDeltaMs: pf(), DownLoadedLatMs: pf(), UpLoadedLatMs: pf(), CycleTS: ptr(pick()),
			DurationMs: ptr(pick()), Retransmits: ptr(pick())})
	}
	var out bytes.Buffer
	o := Options{Contract: statuscode.Contract{OfferedDown: pick(), OfferedUp: 1}}
	if err := WriteSpeed(context.Background(), &out, pagerOf(rows...), o); err != nil {
		t.Fatal(err)
	}
	rec := readAll(t, out.String(), len(cols))
	if len(rec) != len(rows)+1 {
		t.Fatalf("%d records", len(rec))
	}
	for _, r := range rec[1:] {
		for _, name := range numeric {
			if c := r[slices.Index(cols, name)]; !numberCell.MatchString(c) || strings.HasPrefix(c, "-0.0") || c == "-0" {
				t.Errorf("%s = %q", name, c)
			}
		}
		for _, name := range []string{"timestamp_iso", "cycle_time_iso"} {
			if c := r[slices.Index(cols, name)]; c != "" && !isoCell.MatchString(c) {
				t.Errorf("%s = %q", name, c)
			}
		}
	}
}

// The ping minutes of TestVerify_RandomNumbersStayPlainCells: plain number cells, and a loss
// figure only for a minute that can have one.
func TestVerify_RandomPingNumbersStayPlainCells(t *testing.T) {
	pick := randInt(rand.New(rand.NewSource(20261203))) // #nosec G404 -- a fixed seed so the test repeats; no secret
	var out bytes.Buffer
	var mins []PingMinute
	for range 3000 {
		mins = append(mins, PingMinute{TS: pick(), TargetID: ptr(pick()), Sent: pick(), Lost: pick(), RTTMin: ptr(pick()),
			RTTAvg: ptr(pick()), RTTP95: ptr(pick()), RTTMax: ptr(pick()), Jitter: ptr(pick())})
	}
	if err := WritePing(context.Background(), &out, pagerOf(mins...), Options{}); err != nil {
		t.Fatal(err)
	}
	for i, r := range readAll(t, out.String(), len(PingColumns()))[1:] {
		for _, c := range r[5:13] {
			if !numberCell.MatchString(c) {
				t.Errorf("ping number cell %q", c)
			}
		}
		m := mins[i]
		if loss := r[7]; loss != "" && (m.Sent <= 0 || m.Lost < 0 || m.Lost > m.Sent) {
			t.Errorf("sent %d lost %d has a loss figure %q", m.Sent, m.Lost, loss)
		}
	}
}

// speedCell writes one speed row and returns the cell of the named column.
func speedCell(t *testing.T, r speedstore.Row, o Options, name string) string {
	t.Helper()
	cols := SpeedColumns()
	var out bytes.Buffer
	if err := WriteSpeed(context.Background(), &out, pagerOf(r), o); err != nil {
		t.Fatal(err)
	}
	return readAll(t, out.String(), len(cols))[1][slices.Index(cols, name)]
}

// REQ-RM-1153, REQ-RE-0298, REQ-CL-0202, KF-0407, KF-0107: the meaning of the measured cells,
// stated by column name and not by a whole line.
func TestVerify_MeasuredZeroMissingAndLAN(t *testing.T) {
	cell := func(r speedstore.Row, o Options, name string) string { t.Helper(); return speedCell(t, r, o, name) }
	contract := Options{ISPName: "Example ISP", Contract: statuscode.Contract{OfferedDown: 100_000_000, OfferedUp: 50_000_000}}
	zero := speedstore.Row{ID: 1, TS: 1, Status: "ok", Engine: "ookla", DownBps: ptr(int64(0)), UpBps: ptr(int64(0)),
		PingUs: ptr(int64(0)), JitterUs: ptr(int64(0)), LossPct: ptr(0.0)}
	for name, want := range map[string]string{"down_mbps": "0.00", "up_mbps": "0.00", "ping_ms": "0.00", "jitter_ms": "0.00",
		"loss_pct": "0", "down_pct_of_offered": "0.0", "up_pct_of_offered": "0.0", "isp_name": "Example ISP",
		"bufferbloat_delta_ms": "", "server_id": "", "retransmits": "", "duration_s": "", "cycle_time_iso": ""} {
		if got := cell(zero, contract, name); got != want {
			t.Errorf("measured zero: %s = %q, want %q", name, got, want)
		}
	}
	missing := speedstore.Row{ID: 1, TS: 1, Status: "ok", Engine: "ookla"}
	for _, name := range []string{"down_mbps", "up_mbps", "ping_ms", "jitter_ms", "loss_pct", "down_pct_of_offered", "up_pct_of_offered"} {
		if got := cell(missing, contract, name); got != "" {
			t.Errorf("not measured: %s = %q, want empty", name, got)
		}
	}
	// no contract speed set: nothing is shared, and no ISP is made up
	half := speedstore.Row{ID: 1, TS: 1, Status: "ok", Engine: "ookla", DownBps: ptr(int64(50_000_000)), UpBps: ptr(int64(50_000_000))}
	for _, name := range []string{"down_pct_of_offered", "up_pct_of_offered", "isp_name", "isp_seen", "box_id"} {
		if got := cell(half, Options{}, name); got != "" {
			t.Errorf("no settings: %s = %q, want empty", name, got)
		}
	}
	if got := cell(half, contract, "down_pct_of_offered"); got != "50.0" {
		t.Errorf("half the offered speed: %q", got)
	}
	if got := cell(half, contract, "up_pct_of_offered"); got != "100.0" {
		t.Errorf("the offered upload: %q", got)
	}
}

// REQ-CL-0202, KF-0107: a LAN test (client address source local, or iPerf3 against a local
// server) has the ISP cell LAN and no share of the offered speed.
func TestVerify_LANTestCells(t *testing.T) {
	cell := func(r speedstore.Row, o Options, name string) string { t.Helper(); return speedCell(t, r, o, name) }
	contract := Options{ISPName: "Example ISP", Contract: statuscode.Contract{OfferedDown: 100_000_000, OfferedUp: 50_000_000}}
	half := speedstore.Row{ID: 1, TS: 1, Status: "ok", Engine: "ookla", DownBps: ptr(int64(50_000_000)), UpBps: ptr(int64(50_000_000))}
	lanA := half
	lanA.ClientIPSource = ptr("local")
	lanB := half
	lanB.Engine, lanB.ServerHost = "iperf3", ptr("192.0.2.10:5201")
	local := contract
	local.IsLocal = func(h string) bool { return h == "192.0.2.10" }
	for i, c := range []struct {
		r speedstore.Row
		o Options
	}{{lanA, contract}, {lanB, local}} {
		if isp, d, u, m := cell(c.r, c.o, "isp_name"), cell(c.r, c.o, "down_pct_of_offered"), cell(c.r, c.o, "up_pct_of_offered"),
			cell(c.r, c.o, "down_mbps"); isp != "LAN" || d != "" || u != "" || m != "50.00" {
			t.Errorf("LAN test %d: isp %q, shares %q %q, down %q", i, isp, d, u, m)
		}
	}
	if got := cell(lanB, contract, "isp_name"); got != "Example ISP" {
		t.Errorf("iPerf3 against a host no rule calls local: isp %q", got)
	}
}
