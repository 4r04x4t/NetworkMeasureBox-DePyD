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

func state(s proto.State) *proto.State { return &s }

func rawByte(b byte) *byte { return &b }

// refusalCase is one vector of T-45: what the server does as one upstream version sends it, and
// what the row and the refusal must be.
type refusalCase struct {
	name     string
	act      fakeserver.Act
	reason   speed.Reason
	phase    string
	refused  bool
	probable bool
	code     int32
	errno    bool // the record carries the errno
}

func refusalCases() []refusalCase {
	return []refusalCase{
		// 3.21/3.22: 27 and 37 with errno, from cleanup_server right after the parameters.
		{"3.22 total rate after params", fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(27), Errno: i32(0)}, speed.ReasonServerRefused, client.PhaseAfterParams, true, false, 27, true},
		{"3.22 max duration after params", fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(37), Errno: i32(0)}, speed.ReasonServerRefused, client.PhaseAfterParams, true, false, 37, true},
		// 3.20: 37 with errno from iperf_exchange_parameters (commit c81f853).
		{"3.20 max duration after params", fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(37), Errno: i32(22)}, speed.ReasonServerRefused, client.PhaseAfterParams, true, false, 37, true},
		// 3.21/3.22: 27 during the run.
		{"3.22 total rate during the run", fakeserver.Act{At: fakeserver.AtRunning, Error: i32(27), Errno: i32(0)}, speed.ReasonServerRefused, client.PhaseRunning, true, false, 27, true},
		// 3.21/3.22 authentication refusal: a close after the parameters, or a stale number.
		{"3.22 auth close after params", fakeserver.Act{At: fakeserver.AtAfterParams, Close: true}, speed.ReasonControlClosed, client.PhaseAfterParams, true, true, 0, false},
		{"3.22 stale number after params", fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(106), Errno: i32(104)}, speed.ReasonServerError, client.PhaseAfterParams, true, true, 106, true},
		// 3.16-3.18: 142 with only the number, then a close; 3.19/3.20: 142 with errno.
		{"3.16 auth number only", fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(142)}, speed.ReasonServerRefused, client.PhaseAfterParams, true, false, 142, false},
		{"3.20 auth with errno", fakeserver.Act{At: fakeserver.AtAfterParams, Error: i32(142), Errno: i32(0)}, speed.ReasonServerRefused, client.PhaseAfterParams, true, false, 142, true},
		// Not refusals: the guard timer, a close or a stop during the run, an unknown byte.
		{"server error 160 during the run", fakeserver.Act{At: fakeserver.AtRunning, Error: i32(160), Errno: i32(0)}, speed.ReasonServerError, client.PhaseRunning, false, false, 0, true},
		{"close during the run (3.16 rate limit)", fakeserver.Act{At: fakeserver.AtRunning, Close: true}, speed.ReasonControlClosed, client.PhaseRunning, false, false, 0, false},
		{"SERVER_TERMINATE during the run", fakeserver.Act{At: fakeserver.AtRunning, State: state(proto.ServerTerminate)}, speed.ReasonServerTerminated, client.PhaseRunning, false, false, 0, false},
		{"close in the streams phase", fakeserver.Act{At: fakeserver.AtStreams, Close: true}, speed.ReasonControlClosed, client.PhaseStreams, false, false, 0, false},
		{"unknown state byte", fakeserver.Act{At: fakeserver.AtCookie, RawByte: rawByte(3)}, speed.ReasonProtocolError, client.PhaseCookie, false, false, 0, false},
		{"close before the results", fakeserver.Act{At: fakeserver.AtResults, Close: true}, speed.ReasonControlClosed, client.PhaseResults, false, false, 0, false},
		{"close before the end", fakeserver.Act{At: fakeserver.AtEnd, Close: true}, speed.ReasonControlClosed, client.PhaseEnd, false, false, 0, false},
	}
}

// T-45, Orchestrator 2026-11-11 (refusal pause), REQ-CT-0004: every refusal form of the upstream
// versions, its row (no values, never a lower speed) and its Refused; the non-refusals report
// none.
func TestRefusalForms(t *testing.T) {
	for _, tc := range refusalCases() {
		t.Run(tc.name, func(t *testing.T) {
			srv := startServer(t)
			act := tc.act
			srv.Push(fakeserver.Script{Act: &act})
			clk := newClock()
			res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionUp, 1))
			if res.Reason != tc.reason || res.Up == nil || res.Up.Phase != tc.phase {
				t.Fatalf("reason %q outcome %+v, want %q in %s", res.Reason, res.Up, tc.reason, tc.phase)
			}
			noValues(t, res)
			checkRefused(t, res, tc, srv.Port())
			tr := decodeRecord(t, res).Tries[0]
			if (tr.ServerErrno != nil) != tc.errno || (tc.code != 0 && (tr.ServerError == nil || *tr.ServerError != tc.code)) {
				t.Errorf("record server_error %v errno %v", tr.ServerError, tr.ServerErrno)
			}
		})
	}
}

func checkRefused(t *testing.T, res speed.Result, tc refusalCase, port uint16) {
	t.Helper()
	if !tc.refused {
		if res.Refused != nil {
			t.Errorf("refused %+v on a failure that is no refusal", res.Refused)
		}
		return
	}
	want := speed.Refused{Service: "iperf3:" + address("127.0.0.1", port), Probable: tc.probable, Code: tc.code, Phase: tc.phase}
	if res.Refused == nil || *res.Refused != want {
		t.Errorf("refused %+v, want %+v", res.Refused, want)
	}
}

// T-45 (e), T-11: a probable refusal of the upload ends "both" without the retry too.
func TestProbableRefusalNotRetried(t *testing.T) {
	srv := startServer(t)
	srv.Push(fakeserver.Script{DownBytes: 64 << 10})
	srv.Push(fakeserver.Script{Act: closeAt(fakeserver.AtAfterParams)})
	clk := newClock()
	res := runDriven(t, context.Background(), newEngine(t, DefaultLimits(), nil), clk, request(clk, srv, speed.DirectionBoth, 1))
	if got := tryDirections(decodeRecord(t, res)); !equalStrings(got, []string{"down:", "up:control_closed"}) {
		t.Errorf("tries %v", got)
	}
	if res.Reason != speed.ReasonPartial || res.Refused == nil || !res.Refused.Probable {
		t.Errorf("reason %q refused %+v", res.Reason, res.Refused)
	}
}

// T-05, KF-0278: the server's results are bounded and checked: not an object, wrong stream ids,
// a length over the limit, a zero length.
func TestServerResultsChecked(t *testing.T) {
	cases := map[string]fakeserver.Script{
		"not an object": {RawFrame: []byte(`[1,2]`)},
		"wrong ids": {Results: func(r *proto.Results) {
			r.Streams[0].ID = 2
		}},
		"missing stream": {Results: func(r *proto.Results) { r.Streams = r.Streams[:0] }},
		"over the limit": {FrameLen: 64<<10 + 1},
		"a 2 GiB claim":  {FrameLen: 1 << 31},
		"bad number":     {RawFrame: []byte(`{"cpu_util_total":0,"cpu_util_user":0,"cpu_util_system":0,"sender_has_retransmits":-1,"streams":[{"id":1,"bytes":-5,"retransmits":-1,"jitter":0,"errors":0,"packets":0}]}`)},
	}
	for name, sc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := startServer(t)
			srv.Push(sc)
			clk := newClock()
			res := runDriven(t, context.Background(), newEngine(t, RouterLimits(), nil), clk, request(clk, srv, speed.DirectionUp, 1))
			if res.Reason != speed.ReasonProtocolError || res.Up.Phase != client.PhaseResults {
				t.Errorf("reason %q outcome %+v", res.Reason, res.Up)
			}
			noValues(t, res)
		})
	}
}

// Phase deadline (brief M-09 3.2): a server that holds after the parameters ends the run as a
// timeout after 10 s of the injected clock, with no values.
func TestPhaseDeadline(t *testing.T) {
	srv := startServer(t)
	holding := make(chan struct{})
	srv.Push(fakeserver.Script{Act: &fakeserver.Act{At: fakeserver.AtAfterParams, Hold: true, Holding: holding}})
	clk := newClock()
	e := newEngine(t, DefaultLimits(), nil)
	done := make(chan speed.Result, 1)
	go func() {
		res, _ := e.Run(context.Background(), request(clk, srv, speed.DirectionUp, 1))
		done <- res
	}()
	<-holding
	if err := clk.BlockUntilPending(2, 5*time.Second); err != nil {
		t.Fatalf("the client never waits: %v", err)
	}
	clk.Advance(client.PhaseWait - time.Second)
	select {
	case res := <-done:
		t.Fatalf("ended before the deadline: %q", res.Reason)
	default:
	}
	clk.Advance(time.Second)
	res := <-done
	if res.Reason != speed.ReasonTimeout || res.Up.Phase != client.PhaseAfterParams {
		t.Errorf("reason %q outcome %+v", res.Reason, res.Up)
	}
	noValues(t, res)
}
