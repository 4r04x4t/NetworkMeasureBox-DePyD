//go:build !router

package cloudflare

import (
	"context"
	"crypto/sha256"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
)

// T-M06-01 (REQ-CL-0430): the window is the measured 6 s; only its bytes count; the rate is
// the exact integer of window bytes over the window.
func TestFixedWindow(t *testing.T) {
	b := newBed(t)
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	res := b.run(req)
	d := raw(t, res)["download"].(map[string]any)
	wn, wb := uint64(d["window_ns"].(float64)), uint64(d["window_bytes"].(float64))
	if wn < uint64(minWindow) || wn > uint64(6500*time.Millisecond) { // measured: the fake clock steps 100 ms
		t.Fatalf("window %d ns", wn)
	}
	var all uint64
	for _, s := range d["stream"].([]any) {
		all += uint64(s.(map[string]any)["bytes"].(float64))
	}
	if wb == 0 || wb >= all {
		t.Fatalf("window bytes %d of %d read: warm-up or tail counted", wb, all)
	}
	if *res.DownBps != float64(Rate(wb, wn)) {
		t.Fatalf("rate %v, want %d", *res.DownBps, Rate(wb, wn))
	}
}

// T-M06-25 (REQ-RM-0025, REQ-RM-1445): exact integer rate up to and past 10 Gbit/s; the
// overflow boundaries of the plain 64-bit form.
func TestRateExact(t *testing.T) {
	cases := []struct{ bytes, ns, want uint64 }{
		{7_500_000_000, 6_000_000_000, 10_000_000_000},
		{1_152_921_504, 6_000_000_000, 1_537_228_672},
		{1_152_921_505, 6_000_000_000, 1_537_228_673},
		{2_305_843_009, 6_000_000_000, 3_074_457_345},
		{2_305_843_010, 6_000_000_000, 3_074_457_346},
		{6_000_000_000, 5_999_999_999, 8_000_000_001},
		{5 << 30, 6_000_000_000, 7_158_278_826},
	}
	for _, c := range cases {
		if got := Rate(c.bytes, c.ns); got != c.want {
			t.Errorf("Rate(%d, %d) = %d, want %d", c.bytes, c.ns, got, c.want)
		}
	}
	if Rate(1, 0) != 0 {
		t.Error("zero window")
	}
	if !impossible(1_050_000_001, 1_000_000_000) || impossible(1_050_000_000, 1_000_000_000) {
		t.Error("1.05 bound")
	}
}

// T-M06-16 (REQ-CL-0442, KF-0072, NF-11): a rate above 1.05 × the link: no value, cause
// impossible_result, the figure in raw.
func TestImpossibleResult(t *testing.T) {
	b := newBed(t)
	req := b.request()
	req.Link.SpeedBps = 1000
	res := b.run(req)
	if res.Reason != speed.ReasonImpossibleResult || res.DownBps != nil || res.UpBps != nil {
		t.Fatalf("reason %q %v %v", res.Reason, res.DownBps, res.UpBps)
	}
	m := raw(t, res)
	if imp := m["impossible_bps"].(map[string]any); imp["download"] == nil {
		t.Fatalf("figure not kept: %v", imp)
	}
	if e, _ := m["error"].(string); !strings.Contains(e, "impossible_result: download ") || !strings.Contains(e, "link 1000 bit/s") {
		t.Fatalf("error text %q", e)
	}
	if !strings.Contains(strings.Join(b.logged(), ","), "cloudflare_impossible_result:download") {
		t.Fatalf("not logged: %v", b.logged())
	}
}

// T-M06-07 (M06-R2, NF-1, D3): 20 idle samples 80 ms apart, timed after resolution: a slow
// resolver does not enter them, a 30 ms connect does.
func TestIdleLatency(t *testing.T) {
	b := newBed(t)
	b.deps.Resolve = func(ctx context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{edge4}, b.clk.Sleep(ctx, 700*time.Millisecond)
	}
	b.step = 10 * time.Millisecond
	b.net.delay = 30 * time.Millisecond
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	m := raw(t, b.run(req))
	idle := m["latency_idle_ms"].([]any)
	if len(idle) != idleSamples {
		t.Fatalf("%d idle samples", len(idle))
	}
	for _, v := range idle {
		if v.(float64) != 30 {
			t.Fatalf("idle sample %v ms, want 30 (DNS or wait included?)", v)
		}
	}
	if m["ping_us"] != float64(30000) || m["jitter_us"] != float64(0) {
		t.Fatalf("ping %v jitter %v", m["ping_us"], m["jitter_us"])
	}
	times := b.net.times[1 : 1+idleSamples] // dial 0 is the metadata connection
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < 30*time.Millisecond+idleInterval || gap > 200*time.Millisecond {
			t.Fatalf("idle spacing %v", gap)
		}
	}
}

// T-M06-12 (REQ-CL-0197): one sample gives ping and NULL jitter; none gives NULL both.
func TestJitterNeedsTwo(t *testing.T) {
	if median(nil) != nil || jitter(nil) != nil || jitter([]float64{5}) != nil || *median([]float64{5}) != 5 {
		t.Fatal("one or no sample")
	}
	if *jitter([]float64{10, 14, 11}) != 3.5 || *median([]float64{4, 1, 3, 2}) != 2.5 {
		t.Fatal("jitter or median")
	}
}

// T-M06-10, T-M06-13 (REQ-CL-0140, KF-0126, M06-R3, NF-2): loaded samples are those started
// inside the window only; probes before it are not loaded; no sample is NULL, never idle.
func TestLoadedWindowOnly(t *testing.T) {
	b := newBed(t)
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	m := raw(t, b.run(req))
	d := m["download"].(map[string]any)
	n := len(d["latency_loaded_ms"].([]any))
	// probes every 0.5 s from t0: at most the 12 starting at 2.0 .. 7.5 are inside; the 4
	// before the window never count.
	if n != 12 {
		t.Fatalf("%d loaded samples, want the 12 inside the window", n)
	}
	if m["up_loaded_lat_ms"] != nil {
		t.Fatalf("upload not run but loaded latency %v", m["up_loaded_lat_ms"])
	}
	var l loaded
	if median(l.samples) != nil {
		t.Fatal("no sample gave a value")
	}
}

// T-M06-29 (REQ-CL-0196, KF-0125): the grade from the sampled directions only.
func TestGradeFromSampledOnly(t *testing.T) {
	b := newBed(t)
	var calls int
	var gotUp *float64
	b.deps.Grade = func(idle, down, up *float64) (*string, *float64) {
		calls++
		gotUp = up
		g := "A"
		return &g, nil
	}
	req := b.request()
	req.Plan.Direction = speed.DirectionDown
	m := raw(t, b.run(req))
	if calls != 1 || gotUp != nil || m["bufferbloat_grade"] != "A" {
		t.Fatalf("calls %d up %v grade %v", calls, gotUp, m["bufferbloat_grade"])
	}
}

// T-M06-11 (REQ-CL-0140, KF-0070, NF-11): a direction not measured is NULL, never 0, and raw
// has no 0 figure for it.
func TestUnmeasuredIsNull(t *testing.T) {
	b := newBed(t)
	b.net.fail = func(n int) bool { return n > 1+idleSamples } // metadata and idle only
	res := b.run(b.request())
	if res.DownBps != nil || res.UpBps != nil || res.Reason != ReasonConnectFailed {
		t.Fatalf("reason %q %v %v", res.Reason, res.DownBps, res.UpBps)
	}
	d := raw(t, res)["download"].(map[string]any)
	if _, ok := d["window_ns"]; ok && d["window_ns"] != float64(0) {
		t.Fatalf("window figure %v", d["window_ns"])
	}
	if strings.Contains(string(res.RawJSON), `"window_bytes":0`) && d["window_ns"] != float64(0) {
		t.Fatal("0 written for a missing figure")
	}
}

// T-M06-18 (M06-R13, D5, KF-0224): every upload answer is an error and its connection is
// closed, so the upload streams lose their connections: partial, download kept, upload NULL,
// its cause in raw; never ok.
func TestPartialRun(t *testing.T) {
	b := newBed(t)
	b.tune = func(e *Engine) { e.down, e.up = []int{64 << 10}, []int{64 << 10} }
	b.edge.answer = func(rq fakeReq, _ int) (string, bool, bool) {
		return "HTTP/1.1 500 Internal Server Error", rq.Target == "/__up", true
	}
	res := b.run(b.request())
	if res.Reason != speed.ReasonPartial || res.DownBps == nil || res.UpBps != nil {
		t.Fatalf("reason %q %v %v", res.Reason, res.DownBps, res.UpBps)
	}
	fd := raw(t, res)["failed_direction"].(map[string]any)
	if fd["direction"] != "upload" || fd["cause"] != string(ReasonStreamLoss) {
		t.Fatalf("failed_direction %v", fd)
	}
}

// T-M06-17 (M06-R4, D1, NF-3): a 429 with Retry-After on the upload fails the whole run as
// refused, no speed value although the download finished, no retry.
func TestRefusalEndsRun(t *testing.T) {
	for _, c := range []struct {
		name, head string
		retry      time.Duration
	}{
		{"429 retry-after", "HTTP/1.1 429 Too Many Requests\r\nRetry-After: 120", 120 * time.Second},
		{"403", "HTTP/1.1 403 Forbidden", 0},
		{"challenge", "HTTP/1.1 200 OK\r\ncf-mitigated: challenge", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBed(t)
			b.tune = func(e *Engine) { e.down, e.up = []int{100_000, 2 << 20}, []int{100_000, 2 << 20} }
			b.deps.Grade = func(_, _, _ *float64) (*string, *float64) { g, d := "A", 1.0; return &g, &d }
			b.edge.answer = func(rq fakeReq, _ int) (string, bool, bool) {
				return c.head, rq.Target == "/__up", false
			}
			res := b.run(b.request())
			if res.Reason != speed.ReasonServerRefused || res.DownBps != nil || res.UpBps != nil || res.Refused == nil {
				t.Fatalf("reason %q %v %v %v", res.Reason, res.DownBps, res.UpBps, res.Refused)
			}
			if res.Refused.RetryAfter != c.retry || res.Refused.Phase != "upload" {
				t.Fatalf("refusal %+v", res.Refused)
			}
			// B2: refused = failed with no values, in raw too (the download had finished)
			m := raw(t, res)
			assertAbsent(t, m, "down_loaded_lat_ms", "bufferbloat_grade", "bufferbloat_delta_ms", "ping_us", "jitter_us")
			if d, ok := m["download"].(map[string]any); ok && (d["window_bytes"] != nil || d["window_ns"] != nil || d["latency_loaded_ms"] != nil) {
				t.Fatalf("refused run keeps window figures %v", d)
			}
			if ups := paths(b.edge.requests(), "/__up"); len(ups) > streams {
				t.Fatalf("%d upload requests: retried after a refusal", len(ups))
			}
		})
	}
}

// Refusal at the metadata step: nothing else is asked.
func TestRefusalAtMetadata(t *testing.T) {
	b := newBed(t)
	b.edge.answer = func(rq fakeReq, _ int) (string, bool, bool) { return "HTTP/1.1 429 Too Many", true, false }
	res := b.run(b.request())
	if res.Reason != speed.ReasonServerRefused || len(b.edge.requests()) != 1 {
		t.Fatalf("reason %q, %d requests", res.Reason, len(b.edge.requests()))
	}
}

// T-M06-15 (REQ-CL-0431, KF-0286, M06-R6, M06-R9, NF-8): a dropped stream reconnects; the drop
// is an info event with its exact class, counted in raw.
func TestDropReconnects(t *testing.T) {
	b := newBed(t)
	b.step = 20 * time.Millisecond // slow hosts (QEMU): less fake time passes during a real handshake
	b.edge.cut = func(conn, req int) int64 {
		if conn == 2+idleSamples && req == 1 { // the first download stream's 1 MB answer
			return 100 << 10
		}
		return -1
	}
	res := b.run(b.request())
	m := raw(t, res)
	if m["streams_dropped"] != float64(1) {
		t.Fatalf("streams_dropped %v", m["streams_dropped"])
	}
	found := false
	for _, s := range m["download"].(map[string]any)["stream"].([]any) {
		ds, _ := s.(map[string]any)["drops"].([]any)
		for _, d := range ds {
			dm := d.(map[string]any)
			found = dm["class"] == "unexpected_eof" && dm["reconnected"] == true
		}
	}
	if !found || !strings.Contains(strings.Join(b.logged(), ","), "cloudflare_stream_dropped:unexpected_eof") {
		t.Fatalf("drop not recorded: %s %v", res.RawJSON, b.logged())
	}
	if res.Reason != "" {
		t.Fatalf("a quick reconnect failed the run: %q", res.Reason)
	}
}

// T-M06-20 (M06-R7, KF-0230, KF-0294): the budget stops the phase; Decided false refuses.
func TestBudget(t *testing.T) {
	b := newBed(t)
	req := b.request()
	req.Budget = speed.Budget{Decided: true, MaxBytes: 3 << 20}
	res := b.run(req)
	if res.Reason != speed.ReasonDataBudget || res.DownBps != nil {
		t.Fatalf("reason %q", res.Reason)
	}
	inflight := uint64(raw(t, res)["bytes_down_inflight_max"].(float64))
	if u := res.Usage.BytesDown + res.Usage.BytesUp; u+inflight < 3<<20 || u > 16<<20 {
		t.Fatalf("usage %d past the bound", u)
	}
	b2 := newBed(t)
	req = b2.request()
	req.Budget = speed.Budget{}
	if res := b2.run(req); res.Reason != speed.ReasonBudgetUndecided || len(b2.net.dialed()) != 0 {
		t.Fatalf("undecided: %q, %d dials", res.Reason, len(b2.net.dialed()))
	}
}

// T-M06-19 (M06-R10, NF-13): a cancel ends the run at once, no values, no goroutine left.
func TestCancelPrompt(t *testing.T) {
	before := runtime.NumGoroutine()
	b := newBed(t)
	ctx, cancel := context.WithCancel(context.Background())
	b.edge.answer = func(rq fakeReq, _ int) (string, bool, bool) {
		if strings.HasPrefix(rq.Target, "/__down?bytes=1") {
			go cancel()
		}
		return "", false, false
	}
	start := time.Now()
	res := b.runCtx(ctx, b.request())
	if time.Since(start) > 5*time.Second || res.Reason != speed.ReasonCancelled || res.DownBps != nil {
		t.Fatalf("reason %q after %v", res.Reason, time.Since(start))
	}
	_ = b.edge.ln.Close()
	b.edge.wg.Wait()
	for i := 0; i < 100 && runtime.NumGoroutine() > before+2; i++ {
		time.Sleep(10 * time.Millisecond) // real wait for exiting goroutines only
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		buf := make([]byte, 1<<16)
		t.Fatalf("%d goroutines left (before %d)\n%s", n, before, buf[:runtime.Stack(buf, true)])
	}
}

// T-M06-24: an unknown CA is tls_failed; never an unchecked connection.
func TestCertificateChecked(t *testing.T) {
	b := newBed(t)
	b.deps.Roots = newCA(t).pool
	if res := b.run(b.request()); res.Reason != ReasonTLSFailed {
		t.Fatalf("reason %q", res.Reason)
	}
}

// T-M06-09 (REQ-NH-0009, NF-5): no aligned 4 KiB block of the upload bodies repeats in a run;
// two runs differ.
func TestUploadRandom(t *testing.T) {
	seen := map[[32]byte]bool{}
	var firsts [][32]byte
	for run := byte(1); run <= 2; run++ {
		b := newBed(t)
		b.deps.Random = seeded(run)
		req := b.request()
		req.Plan.Direction = speed.DirectionUp
		b.run(req)
		ups := paths(b.edge.requests(), "/__up")
		for i, rq := range ups {
			if h, ok := markBlocks(t, seen, rq.Data, run, i); ok && i == 0 {
				firsts = append(firsts, h)
			}
		}
	}
	if len(firsts) != 2 || firsts[0] == firsts[1] {
		t.Fatal("two runs sent the same data")
	}
}

// assertAbsent fails if the raw record keeps any of the keys.
func assertAbsent(t *testing.T, m map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if m[k] != nil {
			t.Fatalf("refused run keeps %s = %v", k, m[k])
		}
	}
}

// markBlocks records the hash of every aligned 4 KiB block of one upload body, failing on a
// repeat, and returns the first block's hash (ok false when the body has no full block).
func markBlocks(t *testing.T, seen map[[32]byte]bool, data []byte, run byte, body int) ([32]byte, bool) {
	t.Helper()
	var first [32]byte
	for off := 0; off+4096 <= len(data); off += 4096 {
		h := sha256.Sum256(data[off : off+4096])
		if seen[h] {
			t.Fatalf("run %d body %d block %d repeats", run, body, off/4096)
		}
		seen[h] = true
		if off == 0 {
			first = h
		}
	}
	return first, len(data) >= 4096
}
