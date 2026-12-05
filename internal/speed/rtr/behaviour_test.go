//go:build !router

package rtr

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
)

// T-08-03, T-08-28 (REQ-RM-0061, REQ-PP-0082, REQ-CT-0007, D4, D10, F-M08-09): the control
// bodies field by field, the own identity, no browser header.
func TestControlBodies(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.run(b.request())
	s := b.ctl.got("settings")[0]
	tr := b.ctl.got("testRequest")[0]
	rs := b.ctl.got("result")[0]
	want := map[string]map[string]any{
		"settings": {"name": "RMBT", "type": "DESKTOP", "platform": "LINUX", "product": "NetworkMeasureBox",
			"terms_and_conditions_accepted": true, "terms_and_conditions_accepted_version": 231018.0, "_ua": testUA},
		"testRequest": {"client": "RMBT", "version": "0.9", "type": "DESKTOP", "product": "NetworkMeasureBox",
			"protocol_version": "ipv4", "softwareVersion": testUA, "_ua": testUA},
		"result": {"client_name": "RMBT", "product": "NetworkMeasureBox", "network_type": 98.0, "client_version": "1.2.0",
			"client_software_version": testUA, "test_status": "0"},
	}
	for path, body := range map[string]map[string]any{"settings": s, "testRequest": tr, "result": rs} {
		for k, v := range want[path] {
			if body[k] != v {
				t.Errorf("%s %s = %v, want %v", path, k, body[k], v)
			}
		}
		for _, h := range []string{"Origin", "Referer", "Sec-Fetch", "Accept-Language"} {
			if strings.Contains(body["_headers"].(string), h) {
				t.Errorf("%s sends %s", path, h)
			}
		}
	}
	if _, ok := tr["user_loop_mode"]; ok {
		t.Error("a person's run sends loop fields")
	}
	if rs["test_ping_shortest"] != 1_000_000.0 || rs["test_speed_download"].(float64) <= 0 || rs["client_uuid"] != b.ctl.uuid {
		t.Errorf("result body %v", rs)
	}
}

// T-08-03 loop mode (D1, brief 4.1 step 2): a scheduled run carries user_loop_mode and
// loopmode_info with max_delay in whole minutes and the series id of the previous answer.
func TestLoopMode(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.cfg.IntervalMin = 30
	req := b.request()
	req.Trigger = speed.TriggerScheduled
	b.run(req)
	b.run(req)
	bodies := b.ctl.got("testRequest")
	first, second := bodies[0]["loopmode_info"].(map[string]any), bodies[1]["loopmode_info"].(map[string]any)
	if bodies[0]["user_loop_mode"] != true || first["max_delay"] != 30.0 || first["test_counter"] != 1.0 || first["loop_uuid"] != nil {
		t.Fatalf("first %v", bodies[0])
	}
	if second["test_counter"] != 2.0 || second["loop_uuid"] != b.ctl.params["loop_uuid"] {
		t.Fatalf("second %v", second)
	}
}

// T-08-04, T-08-21 (REQ-RM-0062, brief 3.4 #1): RMBThttp sends the upgrade, RMBT reads the
// greeting first (the fake fails on a GET); RMBTws, empty or unknown is refused before any test
// connection.
func TestServerTypes(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.srv.upgrade = false
	b.ctl.params["test_server_type"] = "RMBT"
	if res := b.run(b.request()); res.Reason != "" || b.srv.violation != "" {
		t.Fatalf("RMBT: %v %s", res.Reason, b.srv.violation)
	}
	for _, typ := range []string{"RMBTws", "", "QoS"} {
		b := newBed(t)
		b.accept()
		b.ctl.params["test_server_type"] = typ
		if res := b.run(b.request()); res.Reason != ReasonBadParameters || b.net.count("rmbt.test") != 0 {
			t.Fatalf("%q: %v", typ, res.Reason)
		}
	}
}

// T-08-08, T-08-13 part (REQ-TS-0250, REQ-CL-0302, KF-0171, M08-R3): the UUID is stored once in
// the service's own state file and sent again by the next run.
func TestUUIDKept(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.run(b.request())
	b.run(b.request())
	if got, _ := b.st.Read("rmbt-control.test.uuid"); strings.TrimSpace(string(got)) != b.ctl.uuid {
		t.Fatalf("stored %q", got)
	}
	s := b.ctl.got("settings")
	if s[0]["uuid"] != nil || s[1]["uuid"] != b.ctl.uuid {
		t.Fatalf("settings uuids %v %v", s[0]["uuid"], s[1]["uuid"])
	}
}

// T-08-10 (D3, M08-R8, REQ-CL-0138, KF-0109, KF-0224): upload lost → partial, download and
// ping kept, upload none, no submission; T-08-15: one testRequest, no second test.
func TestPartialRun(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.srv.failPut = true
	res := b.run(b.request())
	m := rec(t, res)
	if res.Reason != speed.ReasonPartial || res.DownBps == nil || res.UpBps != nil || m["ping_us"] == nil ||
		m["failed"] != "rtr_phase_failed:pretest_up" || m["submitted"] != false || m["result_url"] != nil {
		t.Fatalf("partial %+v %v", res, m)
	}
	if len(b.ctl.got("result")) != 0 || len(b.ctl.got("testRequest")) != 1 {
		t.Fatal("a partial run was submitted or retried")
	}
}

// T-08-11 (D7, REQ-CL-0195, REQ-CL-0314, KF-0030, KF-0124): ping_us is the median of the
// server times, the minimum and median in the record, jitter the mean absolute change.
func TestPingFigures(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.srv.pingNS = []int64{3_000_000, 1_000_000, 2_000_000, 6_000_000}
	res := b.run(b.request())
	m := rec(t, res)
	p := m["ping"].(map[string]any)
	n := int(p["count"].(float64))
	srv := p["server_ns"].([]any)
	if n < 10 || len(srv) != n || p["min_ms"] != 1.0 {
		t.Fatalf("ping %v", p)
	}
	// 20 pings of the 4-cycle: median of {1,2,3,6} x5 = 2.5 ms; mean |Δ| of 3,1,2,6,... = 2.42 ms
	if m["ping_us"] != 2500.0 || m["jitter_us"] == nil || m["loss_pct"] != nil {
		t.Fatalf("ping_us %v jitter %v", m["ping_us"], m["jitter_us"])
	}
}

// T-08-11 one ping → jitter absent; T-08-17: a long line ends the run without growing memory.
func TestJitterAndLongLine(t *testing.T) {
	if _, ok := jitter([]int64{5}); ok {
		t.Fatal("jitter of one ping")
	}
	if j, ok := jitter([]int64{1000, 3000, 2000}); !ok || j != 2 {
		t.Fatalf("jitter %d", j)
	}
	b := newBed(t)
	b.accept()
	b.srv.longLine = true
	if res := b.run(b.request()); res.Reason != ReasonProtocol || res.DownBps != nil {
		t.Fatalf("long line: %v", res.Reason)
	}
	b = newBed(t)
	b.accept()
	b.srv.badChunk = true
	if res := b.run(b.request()); res.Reason != ReasonProtocol {
		t.Fatalf("chunk size: %v", res.Reason)
	}
}

// T-08-12 (REQ-CL-0284, KF-0161, M08-R6): a failed bound dial fails the run with the reason and
// is never tried again over another route.
func TestNoUnboundRetry(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.net.fail["control.test:443"] = true
	res := b.run(b.request())
	if res.Reason != ReasonControlUnreachable || b.net.count("control.test") != 1 || len(b.net.dials) != 1 {
		t.Fatalf("%v dials %v", res.Reason, b.net.dials)
	}
	b = newBed(t)
	b.accept()
	b.net.fail["rmbt.test:443"] = true
	if res := b.run(b.request()); res.Reason != ReasonConnectFailed || b.net.count("rmbt.test") != 3 {
		t.Fatalf("%v dials %v", res.Reason, b.net.dials)
	}
}

// T-08-14 (KF-0038): a failed submission keeps the row ok with no link.
func TestSubmitFailedNoLink(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.ctl.status["result"] = 500
	res := b.run(b.request())
	m := rec(t, res)
	if res.Reason != "" || m["submitted"] != false || m["result_url"] != nil || m["submit_status"] != 500.0 {
		t.Fatalf("%v %v", res.Reason, m)
	}
}

// T-08-16 (P1, KF-0271): a certificate without the test server's name fails closed; an IP
// literal must be in the IP SANs.
func TestTLSName(t *testing.T) {
	for addr, want := range map[string]speed.Reason{"other.test": ReasonTLSFailed, "192.0.2.11": ReasonTLSFailed,
		"192.0.2.10": ""} {
		b := newBed(t)
		b.accept()
		b.ctl.params["test_server_address"] = addr
		if res := b.run(b.request()); res.Reason != want {
			t.Errorf("%s: %v", addr, res.Reason)
		}
	}
}

// T-08-18 (P5, D9): parameters out of range and an unencrypted server are refused before any
// test connection.
func TestBadParameters(t *testing.T) {
	cases := map[string]any{"test_server_port": "70000", "test_duration": "31", "test_numthreads": "0",
		"test_wait": "1000", "test_server_encryption": false, "test_token": "a b", "open_test_uuid": "x"}
	cases2 := map[string]any{"test_numthreads": "50", "test_duration": "-1", "test_server_port": "abc"}
	for _, set := range []map[string]any{cases, cases2} {
		for k, v := range set {
			b := newBed(t)
			b.accept()
			b.ctl.params[k] = v
			if res := b.run(b.request()); res.Reason != ReasonBadParameters || b.net.count("rmbt.test") != 0 {
				t.Errorf("%s=%v: %v", k, v, res.Reason)
			}
		}
	}
}

// T-08-19 (P6, KF-0275): neither the client UUID nor the test token appears in the record or
// the log codes.
func TestNoSecretsInRecord(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.ctl.status["result"] = 500
	res := b.run(b.request())
	all := string(res.RawJSON) + strings.Join(b.logs, " ")
	for _, s := range []string{b.ctl.uuid, b.ctl.params["test_token"].(string), b.ctl.params["loop_uuid"].(string)} {
		if strings.Contains(all, s) {
			t.Fatalf("secret %q in %s", s, all)
		}
	}
}

// T-08-22 (D5, M08-R10, F-M08-01): without consent no traffic at all; a raised terms version
// stops before the test request; withdraw deletes the service's files; another service has
// its own consent and UUID.
func TestTermsGate(t *testing.T) {
	b := newBed(t)
	if res := b.run(b.request()); res.Reason != ReasonTermsNotAccepted || !res.NoRow || len(b.net.dials) != 0 {
		t.Fatalf("no consent: %v %v", res.Reason, b.net.dials)
	}
	b.accept()
	b.ctl.terms++
	if res := b.run(b.request()); res.Reason != ReasonTermsChanged || len(b.ctl.got("testRequest")) != 0 {
		t.Fatalf("terms changed: %v", res.Reason)
	}
	b.ctl.terms--
	b.run(b.request())
	if err := Withdraw(b.st, testControl); err != nil || len(b.st.files) != 0 {
		t.Fatalf("withdraw %v %v", err, b.st.files)
	}
	b.accept()
	b.cfg.ControlURL = "https://control-b.test"
	b.net.to["control-b.test:443"] = b.net.to["control.test:443"]
	if res := b.run(b.request()); res.Reason != ReasonTermsNotAccepted || b.net.count("control-b.test") != 0 {
		t.Fatalf("service B used A's consent: %v", res.Reason)
	}
}

// T-08-23 (F-M08-06): the full test_wait is waited on the clock before any test connection.
func TestWaitHonoured(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.ctl.params["test_wait"] = "5"
	done := make(chan speed.Result, 1)
	go func() { done <- b.run(b.request()) }()
	if err := b.clk.BlockUntilWaiters(1, 0); err != nil {
		t.Fatal(err)
	}
	if b.net.count("rmbt.test") != 0 {
		t.Fatal("connected before the wait")
	}
	b.clk.Advance(5 * time.Second)
	if res := <-done; res.Reason != "" {
		t.Fatalf("after the wait: %v", res.Reason)
	}
}

// T-08-40 (D2, D13, M08-R9, KF-0226): 429/403 and RTR's refusal text are a refusal with
// Retry-After as given (no cut); other error texts are no refusal.
func TestRefusals(t *testing.T) {
	type c struct {
		path, retry, text string
		status            int
		wantRetry         time.Duration
	}
	for _, k := range []c{{path: "settings", status: 429}, {path: "testRequest", status: 429, retry: "120", wantRetry: 120 * time.Second},
		{path: "settings", status: 403, retry: "200000", wantRetry: 200000 * time.Second}, {path: "result", status: 429, retry: "soon"},
		{path: "testRequest", text: refusedText}} {
		b := newBed(t)
		b.accept()
		b.ctl.status[k.path], b.ctl.retryAfter, b.ctl.errText[k.path] = k.status, k.retry, k.text
		res := b.run(b.request())
		if res.Reason != ReasonRefused || res.Refused == nil || res.Refused.RetryAfter != k.wantRetry || res.DownBps != nil {
			t.Errorf("%+v: %v %+v", k, res.Reason, res.Refused)
		}
		if len(b.ctl.got("testRequest")) > 1 {
			t.Errorf("%+v retried", k)
		}
	}
	b := newBed(t)
	b.accept()
	b.ctl.errText["testRequest"] = "ERROR_DB"
	if res := b.run(b.request()); res.Reason != ReasonControlError || res.Refused != nil {
		t.Fatalf("other text: %v", res.Reason)
	}
}

// Budget (brief 5, D12): undecided refuses at once; a limited budget stops the run at its bytes
// with no value; the bytes moved are reported.
func TestBudget(t *testing.T) {
	b := newBed(t)
	b.accept()
	req := b.request()
	req.Budget = speed.Budget{}
	if res := b.run(req); res.Reason != speed.ReasonBudgetUndecided || len(b.net.dials) != 0 {
		t.Fatalf("undecided: %v", res.Reason)
	}
	req.Budget = speed.Budget{Decided: true, MaxBytes: 200 << 10}
	res := b.run(req)
	if res.Reason != speed.ReasonDataBudget || res.DownBps != nil || res.Usage.BytesDown == 0 {
		t.Fatalf("limited: %v %+v", res.Reason, res.Usage)
	}
	if e, ok := Estimate(1e9, 1e9, 7*time.Second); !ok || e < 3_600_000_000 || e > 3_800_000_000 {
		t.Fatalf("estimate %d", e)
	}
	if _, ok := Estimate(0, 1e9, 7*time.Second); ok {
		t.Fatal("estimate without a rate")
	}
}

// Cancel: a person's cancel ends the run with no values.
func TestCancel(t *testing.T) {
	b := newBed(t)
	b.accept()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := b.engine().Run(ctx, b.request())
	if err != nil || res.Reason != speed.ReasonCancelled || res.DownBps != nil {
		t.Fatalf("%v %v", res.Reason, err)
	}
}

// ParseControlURL (brief 4.5, 11): only https://<host>[:<port>].
func TestControlURL(t *testing.T) {
	good := map[string]string{"https://c01.example": "c01.example", "https://a.example:8443": "a.example_8443"}
	for u, id := range good {
		if s, err := ParseControlURL(u); err != nil || s.ID != id {
			t.Errorf("%s: %v %v", u, s, err)
		}
	}
	for _, u := range []string{"http://a.example", "https://a.example/x", "https://u@a.example", "https://A.example",
		"https://a.example:0", "https://192.0.2.4", "https://a.example?x", "https://localhost", "https://a..example",
		"https://a.example:443x", "https://" + strings.Repeat("a", 101) + ".example"} {
		if _, err := ParseControlURL(u); !errors.Is(err, ErrControlURL) {
			t.Errorf("%s accepted", u)
		}
	}
}

var _ net.Conn
