package iperf3

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/speed/iperf3/fakeserver"
	"nmb/internal/speed/iperf3/proto"
)

// fixedUpload makes the fake report exactly perStream received bytes over 0..1 s per stream.
func fixedUpload(perStream uint64) func(*proto.Results) {
	return func(r *proto.Results) {
		for i := range r.Streams {
			r.Streams[i].Bytes, r.Streams[i].StartTime, r.Streams[i].EndTime = perStream, 0, 1
		}
	}
}

// T-09, KF-0228, N5: the upload rate is the server's received bytes over the server's receiving
// time, not what this side sent.
func TestUploadRateIsTheReceiversCount(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{Results: fixedUpload(1_000_000)})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionUp, 2))
	if res.Reason != "" || res.UpBps == nil {
		t.Fatalf("reason %q, up %v; record %s", res.Reason, res.UpBps, res.RawJSON)
	}
	if want := 2 * 1_000_000 * 8.0; *res.UpBps != want {
		t.Errorf("up = %v, want %v (server's received bytes over its time)", *res.UpBps, want)
	}
	if res.DownBps != nil {
		t.Errorf("an upload-only run has a download value %v (REQ-CL-0350)", *res.DownBps)
	}
	var got uint64
	for _, n := range srv.Seen(1)[0].Received {
		got += n
	}
	if res.Usage.BytesUp < got {
		t.Errorf("bytes up %d < %d the server received: this side's count is wrong (M-05)", res.Usage.BytesUp, got)
	}
}

// T-09 (download), T-14: the download rate is this side's received bytes in its own window; no
// RTT and no window for a download; the retransmits are the server's.
func TestDownloadRateAndItsValues(t *testing.T) {
	srv := startServer(t)
	const per = 256 << 10
	srv.Push(fakeserver.Script{DownBytes: per})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionDown, 3))
	if res.Reason != "" || res.DownBps == nil {
		t.Fatalf("reason %q; record %s", res.Reason, res.RawJSON)
	}
	if *res.DownBps <= 0 || *res.DownBps > 3*per*8 {
		t.Errorf("down = %v, want in (0, %d] for 1 s", *res.DownBps, 3*per*8)
	}
	if res.UpLoadedMs != nil || res.TCPWindow != nil || res.UpBps != nil {
		t.Errorf("download row with upload values: %+v", res)
	}
	if res.Retrans == nil || *res.Retrans != 6 {
		t.Errorf("retransmits = %v, want the server's 3 x 2", res.Retrans)
	}
	if res.Usage.BytesDown != 3*per {
		t.Errorf("bytes down = %d, want %d", res.Usage.BytesDown, 3*per)
	}
}

// T-14, KF-0127, REQ-CL-0198: upload values come from TCP_INFO only: the loaded latency is the
// mean smoothed RTT, the window the largest cwnd x MSS; ping, jitter, loss stay empty.
func TestUploadTCPInfoValues(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{Results: fixedUpload(500_000)})
	clk := newClock()
	req := request(clk, srv, speed.DirectionUp, 2)
	req.Plan.Duration = 3 * time.Second
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req)
	if res.Reason != "" {
		t.Fatalf("reason %q; %s", res.Reason, res.RawJSON)
	}
	if res.UpLoadedMs == nil || *res.UpLoadedMs != 5 {
		t.Errorf("loaded latency = %v, want 5 ms", res.UpLoadedMs)
	}
	if res.TCPWindow == nil || *res.TCPWindow != "max cwnd 14 KB" {
		t.Errorf("window = %v, want max cwnd 14 KB", res.TCPWindow)
	}
	if res.Retrans == nil || *res.Retrans != 6 {
		t.Errorf("retransmits = %v, want 2 x 3", res.Retrans)
	}
	if strings.Contains(string(res.RawJSON), "loss") || strings.Contains(string(res.RawJSON), "jitter") {
		t.Errorf("a TCP record names loss or jitter: %s", res.RawJSON)
	}
}

// T-14, N4: without TCP_INFO the upload's RTT, window and retransmits are absent, never 0.
func TestNoTCPInfoMeansNoValue(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{Results: fixedUpload(500_000)})
	e := newEngine(t, DefaultLimits(), nil)
	e.deps.TCPInfo = func(any) (client.TCPInfo, bool) { return client.TCPInfo{}, false }
	clk := newClock()
	res := runDriven(t, context.Background(), e, clk, request(clk, srv, speed.DirectionUp, 1))
	if res.UpBps == nil || res.UpLoadedMs != nil || res.TCPWindow != nil || res.Retrans != nil {
		t.Errorf("up %v, rtt %v, window %v, retrans %v: want a rate and nothing else", res.UpBps, res.UpLoadedMs, res.TCPWindow, res.Retrans)
	}
	var seen map[string]any
	if err := json.Unmarshal(srv.Seen(1)[0].ClientResults, &seen); err != nil || seen["sender_has_retransmits"] != 0.0 {
		t.Errorf("client results %s: sender_has_retransmits must be 0 without TCP_INFO", srv.Seen(1)[0].ClientResults)
	}
}

// T-12, T-03, Q1, Q2, REQ-CT-0007: the parameters are upstream's members, omit 0, no
// congestion member, the own identity as client_version, the cookie upstream's form.
func TestParametersOnTheWire(t *testing.T) {
	srv := startServer(t)
	clk := newClock()
	runDriven(t, context.Background(), newEngine(t, RouterLimits(), nil), clk, request(clk, srv, speed.DirectionDown, 4))
	seen := srv.Seen(1)
	if len(seen) != 1 {
		t.Fatalf("%d tests seen", len(seen))
	}
	want := `{"tcp":true,"omit":0,"time":1,"num":0,"blockcount":0,"parallel":4,"reverse":true,"len":32768,"client_version":"` + testIdentity + `"}`
	if string(seen[0].ParamsRaw) != want {
		t.Errorf("params\n got %s\nwant %s", seen[0].ParamsRaw, want)
	}
	if !seen[0].CookieOK {
		t.Errorf("cookie not of upstream's form")
	}
	if errs := srv.Errors(); len(errs) > 0 {
		t.Errorf("the fake saw protocol errors: %v", errs)
	}
}

// T-13, REQ-CL-0139, N13: directions_run lists only what ran; the record claims no method.
func TestDirectionsRun(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10, Act: &fakeserver.Act{At: fakeserver.AtCookie, Error: i32(proto.ErrAuthTest)}})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	rec := decodeRecord(t, res)
	if len(rec.DirectionsRun) != 0 {
		t.Errorf("directions_run = %v after a refusal before the streams", rec.DirectionsRun)
	}
	for _, bad := range []string{"RFC", "2544", "6349"} {
		if strings.Contains(string(res.RawJSON), bad) {
			t.Errorf("record claims a method (%s): %s", bad, res.RawJSON)
		}
	}
}

// T-15, T-16, N2, REQ-CL-0352: a busy server is server_busy with no values and no refusal.
func TestBusyIsNotARefusal(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{Busy: true})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionDown, 1))
	if res.Reason != speed.ReasonServerBusy || res.Refused != nil {
		t.Errorf("reason %q refused %+v, want server_busy without a refusal", res.Reason, res.Refused)
	}
	noValues(t, res)
}

// T-15: unreachable is classified by the socket error, with no values and no refusal.
func TestUnreachable(t *testing.T) {
	srv := startServer(t)
	port := srv.Port()
	srv.Close()
	clk := newClock()
	req := request(clk, srv, speed.DirectionUp, 1)
	req.Target.Port = port
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req)
	if res.Reason != speed.ReasonServerUnreachable || res.Refused != nil {
		t.Errorf("reason %q refused %+v", res.Reason, res.Refused)
	}
	noValues(t, res)
}
