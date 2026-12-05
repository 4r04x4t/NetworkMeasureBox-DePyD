//go:build !router

package status

import (
	"context"
	"encoding/json"
	"errors"
	"nmb/internal/testbed/tier"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"nmb/internal/probe/outage"
	"nmb/internal/speed/runner"
	"nmb/internal/speedstore"
	"nmb/internal/web/server"
)

// S02-R01, REQ-RM-0048, KF-0243: requests read the built bytes only; the sources are polled by
// the view, and figures.Compute (its outage-list read) runs once a minute, never per request.
func TestS02a_StatusRequestsDoNoWork(t *testing.T) {
	b := newBed(t, 3, true)
	b.rows.add(okRow(1))
	b.view.Step()
	before := b.c.total()
	for range 1000 {
		b.status()
	}
	if got := b.c.total(); got != before {
		t.Fatalf("1000 requests made %d source calls", got-before)
	}
	o0 := b.c.outages
	for range 120 {
		b.step()
	}
	if n := b.c.outages - o0; n != 2 {
		t.Fatalf("figures computed %d times in two minutes, want 2", n)
	}
}

// pythonOnly are members of Python's /api/status this build has no source for: they must be
// absent, never invented (4.7; F-04e new fault 7 latest_script; KF-0244 wifi_psk_*).
func pythonOnly() []string {
	return []string{"latest_script", "wifi_psk_set", "wifi_psk_weak", "live_traffic", "port_checks", "chart_svg",
		"public_ip", "isp", "contract", "default_password_active", "password_initial", "latest_per_engine", "clients"}
}

// allowed is every member status.get answers on the general build.
func allowed() []string {
	return []string{"system_info", "is_measuring", "ping", "uptime_pct", "outages_count", "total_outage_sec",
		"target_stats", "latest_speedtest", "speed_tests", "scheduler_status", "line"}
}

// checkEmptyIsNull: exactly the allow-listed members, every unknown null, no speed tests.
func checkEmptyIsNull(t *testing.T, m map[string]any) {
	t.Helper()
	for k := range m {
		if !slices.Contains(allowed(), k) {
			t.Fatalf("member %q is not one this build serves", k)
		}
	}
	for _, k := range allowed() {
		if _, ok := m[k]; !ok {
			t.Fatalf("member %q missing", k)
		}
	}
	for _, k := range []string{"uptime_pct", "outages_count", "total_outage_sec", "target_stats", "latest_speedtest"} {
		if m[k] != nil {
			t.Fatalf("%s = %v, want null", k, m[k])
		}
	}
	ping := m["ping"].(map[string]any)
	for _, k := range []string{"loss_pct", "avg_rtt_ms", "p95_rtt_ms", "jitter_ms"} {
		if v, ok := ping[k]; !ok || v != nil {
			t.Fatalf("ping.%s = %v (present %v), want null", k, v, ok)
		}
	}
	if l := m["line"].(map[string]any); l["state"] != "unknown" || l["since_ts"] != nil {
		t.Fatalf("line %v", l)
	}
	if s, ok := m["speed_tests"].([]any); !ok || len(s) != 0 {
		t.Fatalf("speed_tests of an empty store: %v", m["speed_tests"])
	}
}

// S02-R02, REQ-RM-1146, KF-0027, KF-0104: empty stores and no feed: every unknown is null,
// nothing outside the allow-list, no 100 % from nothing.
func TestS02a_UnknownIsNull(t *testing.T) {
	b := newBed(t, 0, false)
	b.view.Step()
	checkEmptyIsNull(t, b.status())
	// With targets but no minute measured yet: targets listed, figures null.
	b2 := newBed(t, 2, true)
	b2.view.Step()
	m2 := b2.status()
	if m2["uptime_pct"] != nil || m2["ping"].(map[string]any)["loss_pct"] != nil {
		t.Fatalf("figures from nothing: %v", m2)
	}
	ts := m2["target_stats"].([]any)
	if len(ts) != 2 || ts[0].(map[string]any)["sent"] != nil || ts[0].(map[string]any)["loss_pct"] != nil {
		t.Fatalf("target_stats without minutes: %v", ts)
	}
}

// S02-R03, REQ-TS-0146, REQ-CL-0357, KF-0196: a failed test in history, odd rows and a store
// that cannot be read never fail the answer.
func TestS02a_FailedRowsAndBrokenStore(t *testing.T) {
	b := newBed(t, 1, true)
	neg := int64(-5)
	odd := statusRow(2, "error")
	odd.DownBps = &neg
	reason := "iperf_unreachable"
	odd.ReasonCode = &reason
	b.rows.add(okRow(1), odd, statusRow(3, "skipped_busy"), speedstore.Row{TS: 4, Status: "weird"})
	b.view.Step()
	m := b.status()
	tests := m["speed_tests"].([]any)
	if len(tests) != 2 || tests[0].(map[string]any)["status"] != "error" || tests[0].(map[string]any)["reason_code"] != reason {
		t.Fatalf("speed_tests %v", tests)
	}
	if l := m["latest_speedtest"].(map[string]any); l["id"].(float64) != 1 {
		t.Fatalf("latest_speedtest %v", l)
	}
	b.rows.mu.Lock()
	b.rows.err = errors.New("read: input/output error")
	b.rows.mu.Unlock()
	b.rows.add(okRow(5)) // the id moves: the view reads again and fails
	b.step()
	m = b.status()
	if m["speed_tests"] != nil || m["latest_speedtest"] != nil {
		t.Fatalf("broken store: %v %v", m["speed_tests"], m["latest_speedtest"])
	}
	if strings.Contains(string(b.get("/api/status").body), "input/output") {
		t.Fatal("error text in the answer")
	}
}

// T-STAT-1: a failed test in history answers; unknowns null; no invented script; no Wi-Fi key
// members; setup codes pass through on rows, system_info.setup absent.
func TestS02a_TSTAT1(t *testing.T) {
	b := newBed(t, 1, true)
	r := statusRow(1, "error")
	src := "auto"
	r.SetupSource = &src
	b.rows.add(r)
	b.view.Step()
	m := b.status()
	for _, k := range pythonOnly() {
		if _, ok := m[k]; ok {
			t.Fatalf("member %q present", k)
		}
	}
	if m["latest_speedtest"] != nil {
		t.Fatal("a failed row became latest_speedtest")
	}
	if row := m["speed_tests"].([]any)[0].(map[string]any); row["setup_source"] != "auto" {
		t.Fatalf("setup_source not passed through: %v", row)
	}
}

// R23: system_info.setup is absent until C-11.
func TestS02a_SetupAbsentUntilC11(t *testing.T) {
	b := newBed(t, 0, false)
	b.view.Step()
	si := b.status()["system_info"].(map[string]any)
	if _, ok := si["setup"]; ok {
		t.Fatalf("setup present: %v", si)
	}
}

// T-VTXT-2: firmware_version is the version text given at the start, or null.
func TestS02a_VersionText(t *testing.T) {
	b := newBed(t, 0, false)
	b.view.Step()
	built := float64(b.clk.Wall().UnixMilli())
	si := b.status()["system_info"].(map[string]any)
	if si["firmware_version"] != "0.4.0-test" || si["device_model"] != "Raspberry Pi 4 Model B" {
		t.Fatalf("system_info %v", si)
	}
	if si["system_time_ms"].(float64) != built {
		t.Fatalf("system_time_ms %v", si["system_time_ms"])
	}
	v, _ := New(Deps{Clock: b.clk, Health: func() string { return server.HealthOK }})
	v.Step()
	var o struct {
		SystemInfo map[string]any `json:"system_info"`
	}
	if err := json.Unmarshal(v.Bytes(), &o); err != nil || o.SystemInfo["firmware_version"] != nil ||
		o.SystemInfo["device_model"] != nil {
		t.Fatalf("unknown version: %s", v.Bytes())
	}
}

// S02-R04 (A1): since_ts is the wall ms of the poll that saw the change, unchanged while the
// state stays, null while unknown since the start.
func TestS02a_LineSince(t *testing.T) {
	b := newBed(t, 1, true)
	line := func() (string, any) {
		l := b.status()["line"].(map[string]any)
		return l["state"].(string), l["since_ts"]
	}
	b.pr.line = outage.LineUnknown
	b.view.Step()
	b.step()
	if s, since := line(); s != "unknown" || since != nil {
		t.Fatalf("unknown at start: %s %v", s, since)
	}
	for _, st := range []string{outage.LineUp, outage.LineLosing, outage.LineDown} {
		b.pr.line = st
		b.step()
		at := float64(b.clk.Wall().UnixMilli())
		b.step()
		b.step()
		if s, since := line(); s != st || since != at {
			t.Fatalf("%s: got %s since %v, want since %v", st, s, since, at)
		}
	}
	b.pr.line = "bogus"
	b.step()
	at := float64(b.clk.Wall().UnixMilli())
	if s, since := line(); s != "unknown" || since != at {
		t.Fatalf("unknown after known: %s %v", s, since)
	}
}

// S02-R05: the topic gives exactly the route's bytes, only when they change.
func TestS02a_TopicIsStatusGet(t *testing.T) {
	b := newBed(t, 1, true)
	b.view.Step()
	got := make(chan json.RawMessage, 16)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); b.view.watch(ctx, func(v json.RawMessage) { got <- v }) }()
	first := <-got
	if string(first) != string(b.get("/api/status").body) {
		t.Fatalf("topic %s\nroute %s", first, b.get("/api/status").body)
	}
	for range 5 { // nothing moves within the minute: no rebuild, no value
		b.step()
	}
	// The watcher sends in order: an unchanged object sent again would be the next value below,
	// before the changed one, and fail its check.
	b.st = runner.Status{Running: true, JobID: 3}
	b.step()
	select {
	case v := <-got:
		if string(v) != string(b.get("/api/status").body) || !strings.Contains(string(v), `"is_measuring":true`) {
			t.Fatalf("changed value %s", v)
		}
	case <-tier.RealDeadline(t, 5*time.Second).Done():
		t.Fatal("no value after a change")
	}
	cancel()
	<-done
	// The name status is this area's: S-01g-3's component-record topic cannot take it too.
	if err := b.srv.RegisterTopic(server.Topic{Name: TopicName, Watch: func(context.Context, func(json.RawMessage)) {}}); err == nil {
		t.Fatal("a second status topic was accepted")
	}
}

// 4.1: 503 unavailable only while health is starting and nothing is built; afterwards never.
func TestS02a_503OnlyWhileStarting(t *testing.T) {
	b := newBed(t, 0, false)
	b.health = server.HealthStarting
	if a := b.get("/api/status"); a.status != 503 || !strings.Contains(string(a.body), `"unavailable"`) {
		t.Fatalf("starting, not built: %d %s", a.status, a.body)
	}
	b.health = server.HealthOK
	if a := b.get("/api/status"); a.status != 200 {
		t.Fatalf("ok, not built: %d %s", a.status, a.body)
	}
	b.health = server.HealthStarting
	if a := b.get("/api/status"); a.status != 200 {
		t.Fatalf("starting after the first build: %d", a.status)
	}
}

// The ping members come from R-01's figures over the collected minutes; outages count.
func TestS02a_FiguresFromMinutes(t *testing.T) {
	b := newBed(t, 2, true)
	b.pr.line = outage.LineUp
	b.view.Step()
	for range 3 {
		b.clk.Advance(time.Minute)
		b.pr.tick(b.clk.Wall().UnixMilli(), 60, 3, 10_000)
		b.view.Step()
	}
	m := b.status()
	ping := m["ping"].(map[string]any)
	if ping["loss_pct"] != 5.0 || ping["avg_rtt_ms"] != 10.0 || ping["jitter_ms"] != 0.1 {
		t.Fatalf("ping %v", ping)
	}
	ts := m["target_stats"].([]any)
	t0 := ts[0].(map[string]any)
	if len(ts) != 2 || t0["sent"] != 180.0 || t0["lost"] != 9.0 || t0["addr"] != "192.0.2.1" || t0["target_id"] != 1.0 {
		t.Fatalf("target_stats %v", ts)
	}
	if m["uptime_pct"] == nil || m["outages_count"] != 0.0 {
		t.Fatalf("availability %v %v", m["uptime_pct"], m["outages_count"])
	}
	// A minute seen again is not counted twice.
	b.step()
	b.clk.Advance(time.Minute)
	b.view.Step()
	if t0 := b.status()["target_stats"].([]any)[0].(map[string]any); t0["sent"] != 180.0 {
		t.Fatalf("minute counted twice: %v", t0)
	}
}

// 4.5: the object stays under the stream's 64 KiB limit with 16 targets and 10 full rows.
func TestS02a_SizeWithSixteenTargets(t *testing.T) {
	b := newBed(t, 16, true)
	long := strings.Repeat("x", 255)
	for i := range 12 {
		r := okRow(int64(i))
		r.ServerName, r.ServerHost, r.ServerLocation, r.ResultURL = &long, &long, &long, &long
		b.rows.add(r)
	}
	b.clk.Advance(time.Minute)
	b.pr.tick(b.clk.Wall().UnixMilli(), 60, 1, 12_345)
	b.view.Step()
	if n := len(b.view.Bytes()); n > 64<<10 || n == 0 {
		t.Fatalf("object %d bytes", n)
	}
	if got := len(b.status()["speed_tests"].([]any)); got != speedTestsShown {
		t.Fatalf("%d speed_tests", got)
	}
}

// The view's Run builds at once and keeps stepping until its context ends.
func TestS02a_RunBuildsAndStops(t *testing.T) {
	b := newBed(t, 0, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); b.view.Run(ctx) }()
	for hung := tier.RealDeadline(t, 5*time.Second); b.view.Bytes() == nil && hung.Err() == nil; {
		runtime.Gosched()
	}
	if b.view.Bytes() == nil {
		t.Fatal("Run did not build")
	}
	cancel()
	<-done
}

// S02-R21, T-CONF-3 (status part): the row equals F-04e 4.17 (copied until routes.json, P5).
func TestS02_RoutesMatchTable(t *testing.T) {
	b := newBed(t, 0, false)
	want := server.RouteInfo{ID: "status.get", Method: "GET", Pattern: "/api/status", Role: "O", Rate: "r"}
	n := 0
	for _, r := range b.srv.Routes() {
		if strings.HasPrefix(r.ID, "status.") {
			n++
			if r != want {
				t.Fatalf("row %+v, want %+v", r, want)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d status rows", n)
	}
	b.view.Step()
	if a := b.get("/api/status?lang=de"); a.status != 200 {
		t.Fatalf("?lang refused: %d %s", a.status, a.body)
	}
	b.cookie = strings.Repeat("A", 43)
	if a := b.get("/api/status"); a.status != 401 {
		t.Fatalf("without a session: %d", a.status)
	}
}

// S02-R20 (status part): no raw output, box id, error text or session token in the answer.
func TestS02_NoSecretInAnyAnswer(t *testing.T) {
	b := newBed(t, 0, false)
	blob, uid, text := `{"secret":"raw-engine"}`, "box-uid-77", "dial tcp: secret-host refused"
	r := statusRow(1, "error")
	r.RawJSON, r.BoxUID, r.Error = &blob, &uid, &text
	ok := okRow(2)
	ok.RawJSON = &blob
	b.rows.add(r, ok)
	b.view.Step()
	s := string(b.get("/api/status").body)
	for _, bad := range []string{b.cookie, "raw-engine", "box-uid-77", "secret-host", `"raw_json"`, `"box_uid"`, `"error":`} {
		if strings.Contains(s, bad) {
			t.Fatalf("%q in %s", bad, s)
		}
	}
}
