package iperf3

import (
	"context"
	"testing"
	"time"

	"nmb/internal/speed"
	"nmb/internal/speed/iperf3/client"
	"nmb/internal/speed/iperf3/fakeserver"
	"nmb/internal/speed/iperf3/proto"
)

func closeAt(at string) *fakeserver.Act { return &fakeserver.Act{At: at, Close: true} }

func tryDirections(rec record) []string {
	var out []string
	for _, t := range rec.Tries {
		out = append(out, t.Direction+":"+t.Reason)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// T-11, REQ-CL-0079, -0107: "both" is one row: download first, a 3-s pause, then the upload.
func TestBothIsOneRowDownloadFirst(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 128 << 10})
	srv.Push(fakeserver.Script{Results: fixedUpload(250_000)})
	clk := newClock()
	start := clk.Mono()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	if res.Reason != "" || res.DownBps == nil || res.UpBps == nil {
		t.Fatalf("reason %q down %v up %v; %s", res.Reason, res.DownBps, res.UpBps, res.RawJSON)
	}
	rec := decodeRecord(t, res)
	if got := tryDirections(rec); !equalStrings(got, []string{"down:", "up:"}) {
		t.Errorf("tries %v, want download then upload", got)
	}
	if !equalStrings(rec.DirectionsRun, []string{"down", "up"}) {
		t.Errorf("directions_run %v", rec.DirectionsRun)
	}
	if el := clk.Mono().Sub(start); el < 2*time.Second+PauseBeforeUpload {
		t.Errorf("elapsed %v: no 3-s pause between the directions", el)
	}
}

// T-11: a failed upload is tried once more after 8 s; the second success makes the row ok.
func TestFailedUploadIsRetriedOnce(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	srv.Push(fakeserver.Script{Act: closeAt(fakeserver.AtRunning)})
	srv.Push(fakeserver.Script{Results: fixedUpload(250_000)})
	clk := newClock()
	start := clk.Mono()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	rec := decodeRecord(t, res)
	if res.Reason != "" || res.UpBps == nil {
		t.Fatalf("reason %q; tries %v", res.Reason, tryDirections(rec))
	}
	if got := tryDirections(rec); !equalStrings(got, []string{"down:", "up:control_closed", "up:"}) {
		t.Errorf("tries %v", got)
	}
	if el := clk.Mono().Sub(start); el < PauseBeforeUpload+PauseBeforeRetry {
		t.Errorf("elapsed %v: no 8-s pause before the retry", el)
	}
}

// T-11, KF-0224: both upload tries failed: partial, the download kept, the upload NULL with its
// own reason, never ok.
func TestBothUploadsFailedIsPartial(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	srv.Push(fakeserver.Script{Act: closeAt(fakeserver.AtRunning)})
	srv.Push(fakeserver.Script{Act: closeAt(fakeserver.AtResults)})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	if res.Reason != speed.ReasonPartial || res.DownBps == nil || res.UpBps != nil {
		t.Fatalf("reason %q down %v up %v", res.Reason, res.DownBps, res.UpBps)
	}
	if res.Up == nil || res.Up.Measured || res.Up.Reason != speed.ReasonControlClosed || res.Up.Phase != client.PhaseResults {
		t.Errorf("upload outcome %+v", res.Up)
	}
	if !res.Down.Measured {
		t.Errorf("download outcome %+v", res.Down)
	}
}

// T-11, T-45 (f): a refused upload ends "both" without the retry: partial, Refused reported.
func TestRefusedUploadIsNotRetried(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	srv.Push(fakeserver.Script{Act: &fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(proto.ErrTotalRate), Errno: i32(0)}})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	rec := decodeRecord(t, res)
	if got := tryDirections(rec); !equalStrings(got, []string{"down:", "up:server_refused"}) {
		t.Errorf("tries %v: no retry after a refusal", got)
	}
	if res.Reason != speed.ReasonPartial || res.Refused == nil || res.Refused.Code != proto.ErrTotalRate || res.Refused.Probable {
		t.Errorf("reason %q refused %+v", res.Reason, res.Refused)
	}
}

// T-11: a refused download means no upload; the row is the download's refusal with no values.
func TestRefusedDownloadMeansNoUpload(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{Act: &fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(proto.ErrMaxDuration), Errno: i32(0)}})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	if res.Reason != speed.ReasonServerRefused || res.Up != nil || srv.Accepted() != 1 {
		t.Errorf("reason %q up %+v accepted %d", res.Reason, res.Up, srv.Accepted())
	}
	noValues(t, res)
}

// T-11: download measured and upload without data (the server counted nothing) is partial with
// that reason.
func TestUploadWithoutDataIsPartial(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	srv.Push(fakeserver.Script{Results: fixedUpload(0)})
	srv.Push(fakeserver.Script{Results: fixedUpload(0)})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	if res.Reason != speed.ReasonPartial || res.Up == nil || res.Up.Reason != speed.ReasonNoData {
		t.Errorf("reason %q up %+v", res.Reason, res.Up)
	}
}

// T-47, Q6: busy on every port of a listed range: the first port and at most two further ones.
func TestBusyRangeTriesTwoFurtherPorts(t *testing.T) {
	srvs := consecutiveServers(t, 4)
	for _, s := range srvs {
		s.Push(fakeserver.Script{Busy: true})
	}
	clk := newClock()
	req := request(clk, srvs[0], speed.DirectionDown, 1)
	req.Target.RangeLast = srvs[3].Port()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req)
	if res.Reason != speed.ReasonServerBusy {
		t.Errorf("reason %q", res.Reason)
	}
	got := []int64{srvs[0].Accepted(), srvs[1].Accepted(), srvs[2].Accepted(), srvs[3].Accepted()}
	if got[0] != 1 || got[1] != 1 || got[2] != 1 || got[3] != 0 {
		t.Errorf("connections per port %v, want 1 1 1 0", got)
	}
}

// T-47: busy on the first port, free on the next: one row from the next port.
func TestBusyThenFreePort(t *testing.T) {
	srvs := consecutiveServers(t, 2)
	srvs[0].Push(fakeserver.Script{Busy: true})
	srvs[1].Push(fakeserver.Script{DownBytes: 64 << 10})
	clk := newClock()
	req := request(clk, srvs[0], speed.DirectionDown, 1)
	req.Target.RangeLast = srvs[1].Port()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, req)
	if res.Reason != "" || res.ServerPort != srvs[1].Port() {
		t.Errorf("reason %q port %d, want the second port", res.Reason, res.ServerPort)
	}
}

// T-47: a single port gets no further try.
func TestBusySinglePortNoFurtherTry(t *testing.T) {
	srvs := consecutiveServers(t, 2)
	srvs[0].Push(fakeserver.Script{Busy: true})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srvs[0], speed.DirectionDown, 1))
	if res.Reason != speed.ReasonServerBusy || srvs[1].Accepted() != 0 {
		t.Errorf("reason %q, next port got %d connections", res.Reason, srvs[1].Accepted())
	}
}
