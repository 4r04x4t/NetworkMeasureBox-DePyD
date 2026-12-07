//go:build router

package runner

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// libreFake is the HTTP engine of the router's tests: it dials the name it was given.
type libreFake struct{ fakeEngine }

func (e *libreFake) Code() string { return "librespeed" }

// withHTTP remakes the fixture's runner with the router's HTTP engine (RTPARITY); dialed records
// the addresses the runner's dialer was asked for after resolving.
func withHTTP(t *testing.T, f *fixture, e *libreFake, makeErr error) *[]string {
	t.Helper()
	f.r.Close()
	var dialed []string
	maker := &EngineMaker{Code: "librespeed", Version: "m17.1",
		Make: func(speedconf.Settings) (speed.Engine, error) {
			if makeErr != nil {
				return nil, makeErr
			}
			return e, nil
		},
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return 30 * time.Second, 1 << 20 }}
	r, err := New(Options{Clock: f.clk, Engine: f.eng, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings,
		Links: f.links, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute,
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			return nil, errors.New("no dial")
		},
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host == "fra.example" {
				return []netip.Addr{netip.MustParseAddr("192.0.2.50")}, nil
			}
			return nil, errors.New("nxdomain")
		},
		GeneralOptions: GeneralOptions{HTTP: maker}})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	return &dialed
}

// A person's job runs iPerf3, then LibreSpeed, each with its own engine code and version; the
// HTTP engine's dial goes to the resolved address.
func TestRouterPersonRunsLibreSpeedAfterIperf(t *testing.T) {
	f := newFixture(t)
	e := &libreFake{}
	e.set(func(ctx context.Context, req speed.Request) speed.Result {
		_, _ = req.Dial(ctx, "tcp", "fra.example:80")
		_, _ = req.Dial(ctx, "tcp", "gone.example:80")
		return okResult()
	})
	dialed := withHTTP(t, f, e, nil)
	f.person()
	rows := f.rows()
	if len(rows) != 2 || rows[0].Engine == rows[1].Engine {
		t.Fatalf("rows %+v", rows)
	}
	var libre int
	for _, r := range rows {
		if r.Engine == "librespeed" {
			libre++
			if str(r.EngineVersion) != "m17.1" {
				t.Errorf("version %q", str(r.EngineVersion))
			}
		}
	}
	if libre != 1 || len(*dialed) != 1 || (*dialed)[0] != "192.0.2.50:80" {
		t.Fatalf("librespeed rows %d, dialed %v", libre, *dialed)
	}
}

// With no iPerf3 server a person's job still runs LibreSpeed; a Make error is an error row.
func TestRouterLibreSpeedAlone(t *testing.T) {
	f := newFixture(t)
	f.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost, c.Iperf.ExtraServers = "", nil })
	withHTTP(t, f, &libreFake{}, nil)
	f.person()
	if rows := f.rows(); len(rows) != 1 || rows[0].Engine != "librespeed" {
		t.Fatalf("rows %+v", rows)
	}
	g := newFixture(t)
	g.edit(func(c *speedconf.Settings) { c.Iperf.TargetHost, c.Iperf.ExtraServers = "", nil })
	withHTTP(t, g, &libreFake{}, errors.New("bad"))
	g.person()
	if rows := g.rows(); len(rows) != 1 || rows[0].Engine != "librespeed" || str(rows[0].ReasonCode) != "engine_config" {
		t.Fatalf("rows %+v", rows)
	}
}

// The schedule stays iPerf3 only: LibreSpeed is not in a scheduled job.
func TestRouterScheduleNoLibreSpeed(t *testing.T) {
	f := newFixture(t)
	e := &libreFake{}
	withHTTP(t, f, e, nil)
	if f.r.extraFor(&job{origin: budget.OriginScheduled}, f.settings()) {
		t.Fatal("scheduled job runs LibreSpeed")
	}
	if len(e.calls()) != 0 {
		t.Fatal("ran")
	}
}
