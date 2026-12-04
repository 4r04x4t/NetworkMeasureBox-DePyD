//go:build !router

package ookla

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/speed"
)

const (
	noServerOut = `{"type":"log","timestamp":"2026-12-04T09:32:35Z","message":"Configuration - No servers defined (NoServersException)","level":"error"}`
	connectOut  = `{"type":"log","timestamp":"2026-12-04T09:32:35Z","message":"Error: [0] Couldn't connect to server (Network is down)","level":"error"}`
	resolveOut  = `{"type":"log","timestamp":"2026-12-04T09:32:35Z","message":"Configuration - Couldn't resolve host name (HostNotFoundException)","level":"error"}`
	lineOut     = `{"type":"log","timestamp":"2026-12-04T09:32:35Z","message":"Error: Failed to resolve host name","level":"error"}`
)

// foEngine is an engine whose program answers per server id from outs (missing: the golden result).
func foEngine(t *testing.T, chosen uint32, fb []uint32, auto bool, outs map[uint32]Output) (*Engine, *[]uint32, *[]Report) {
	t.Helper()
	var asked []uint32
	var reports []Report
	in := Install{Path: "/x/speedtest", Version: testVersion, Archive: [32]byte{7}, SHA256: [32]byte{1}}
	e, err := New(Deps{Install: in, Acceptance: accepted(in), ServerID: chosen, Fallback: fb, FallbackAuto: auto,
		Addrs:  func(string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil },
		Report: func(r Report) { reports = append(reports, r) },
		Exec: func(_ context.Context, _ string, id uint32) Output {
			asked = append(asked, id)
			if o, ok := outs[id]; ok {
				return o
			}
			return Output{Exit: 0, Stdout: []byte(golden)}
		}})
	if err != nil {
		t.Fatal(err)
	}
	return e, &asked, &reports
}

func foRun(t *testing.T, e *Engine) speed.Result {
	t.Helper()
	res, err := e.Run(context.Background(), speed.Request{Clock: nmbclock.New(nil, nil), Budget: speed.Budget{Decided: true, Unlimited: true},
		Link: speed.Link{Name: "eth9"}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestFailoverNextThenAuto(t *testing.T) {
	gone := Output{Exit: 2, Stdout: []byte(noServerOut)}
	e, asked, reports := foEngine(t, 111, []uint32{222, 333}, true, map[uint32]Output{111: gone, 222: {Exit: 2, Stderr: []byte(connectOut)}})
	res := foRun(t, e)
	if !slices.Equal(*asked, []uint32{111, 222, 333}) || res.Reason != "" {
		t.Fatalf("asked %v reason %q", *asked, res.Reason)
	}
	var rec map[string]any
	_ = json.Unmarshal(res.RawJSON, &rec)
	if rec["fallback_from"] != 111.0 || rec["fallback_reason"] != string(ClassServerNotFound) || len(rec["tries"].([]any)) != 3 {
		t.Fatalf("record %v", rec)
	}
	if from, why, used, ok := FallbackOf(res.RawJSON); !ok || from != 111 || why != ClassServerNotFound || used == nil || *used != 4242 {
		t.Fatalf("FallbackOf %d %s %v %v", from, why, used, ok)
	}
	if len(*reports) != 1 || len((*reports)[0].Tries) != 3 || !(*reports)[0].Measured {
		t.Fatalf("reports %+v", *reports)
	}
}

func TestFailoverAutoAfterList(t *testing.T) {
	gone := Output{Exit: 2, Stdout: []byte(noServerOut)}
	e, asked, _ := foEngine(t, 111, nil, true, map[uint32]Output{111: gone})
	if res := foRun(t, e); !slices.Equal(*asked, []uint32{111, 0}) || res.Reason != "" {
		t.Fatalf("asked %v %q", *asked, res.Reason)
	}
	e, asked, _ = foEngine(t, 111, nil, false, map[uint32]Output{111: gone})
	if res := foRun(t, e); !slices.Equal(*asked, []uint32{111}) || res.Reason != ReasonServerNotFound {
		t.Fatalf("no auto: asked %v %q", *asked, res.Reason)
	}
}

// A failure of the line, Ookla's own configuration, a refusal, a cancel or our deadline is no
// reason to try another server; never more than MaxTries starts; no fixed id: one start.
func TestFailoverOnlyServerSide(t *testing.T) {
	for name, o := range map[string]Output{
		"line": {Exit: 2, Stdout: []byte(lineOut)}, "config": {Exit: 2, Stdout: []byte(resolveOut)},
		"refused": {Exit: 173, Stderr: []byte(limitPlain)}, "timeout": {Exit: -1, TimedOut: true}, "cancel": {Exit: -1, Cancelled: true},
		"start": {Exit: -1, StartFailed: true},
	} {
		e, asked, _ := foEngine(t, 111, []uint32{222}, true, map[uint32]Output{111: o})
		foRun(t, e)
		if !slices.Equal(*asked, []uint32{111}) {
			t.Errorf("%s: asked %v", name, *asked)
		}
	}
	gone := Output{Exit: 2, Stdout: []byte(noServerOut)}
	e, asked, _ := foEngine(t, 111, []uint32{222, 333, 444, 555}, true, map[uint32]Output{111: gone, 222: gone, 333: gone, 444: gone})
	if res := foRun(t, e); len(*asked) != MaxTries || res.Reason != ReasonServerNotFound {
		t.Fatalf("asked %v %q", *asked, res.Reason)
	}
	e, asked, _ = foEngine(t, 0, []uint32{222}, true, map[uint32]Output{0: gone})
	if foRun(t, e); !slices.Equal(*asked, []uint32{0}) {
		t.Fatalf("auto run: %v", *asked)
	}
	e, asked, _ = foEngine(t, 111, []uint32{111, 0, 2147483648 - 1, 222}, false, map[uint32]Output{111: gone, 2147483647: gone})
	if foRun(t, e); !slices.Equal(*asked, []uint32{111, 2147483647, 222}) {
		t.Fatalf("list cleaned: %v", *asked)
	}
}
