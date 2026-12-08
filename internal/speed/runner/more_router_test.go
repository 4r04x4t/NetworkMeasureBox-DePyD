//go:build router

package runner

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/speed"
	"nmb/internal/speed/budget"
)

// withLibre remakes the fixture's runner with a LibreSpeed maker that counts its runs and a
// Settle that counts its calls.
func withLibre(t *testing.T, f *fixture) (ran, settles *int) {
	t.Helper()
	f.r.Close()
	ran, settles = new(int), new(int)
	e := &libreFake{}
	e.set(func(context.Context, speed.Request) speed.Result { *ran++; return okResult() })
	maker := &EngineMaker{Code: "librespeed", Version: "m17.1",
		Make:   func(speedconf.Settings) (speed.Engine, error) { return e, nil },
		Bounds: func(speedconf.Settings) (time.Duration, uint64) { return time.Minute, 1 << 20 }}
	r, err := New(Options{Clock: f.clk, Engine: f.eng, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings,
		Links: f.links, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute,
		Dial:           func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") },
		GeneralOptions: GeneralOptions{HTTP: maker, Settle: func(context.Context) { *settles++ }}})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	return ran, settles
}

// Fault 6 (RTFIX3): a person's job runs only the engines of mixed_engines: librespeed alone runs
// LibreSpeed, not the iPerf3 servers, after one settle.
func TestRouterPersonRunsOnlyTheMixedEngines(t *testing.T) {
	f := newFixture(t)
	f.edit(func(s *speedconf.Settings) { s.Speedtest.MixedEngines = []string{"librespeed"} })
	ran, settles := withLibre(t, f)
	f.person()
	rows := f.rows()
	if len(rows) != 1 || rows[0].Engine != "librespeed" || *ran != 1 || *settles != 1 {
		t.Fatalf("rows %+v ran %d settles %d", rows, *ran, *settles)
	}
}

// Cloudflare and fast.com are not on the router (owner decision 2026-12-08): a list of only
// them is refused as not configured, and no engine runs.
func TestRouterPersonBrokeredOnlyIsNotConfigured(t *testing.T) {
	f := newFixture(t)
	f.edit(func(s *speedconf.Settings) { s.Speedtest.MixedEngines = []string{"cloudflare", "fastcom"} })
	ran, _ := withLibre(t, f)
	if _, _, err := f.r.SubmitFrom(budget.OriginWeb); !errors.Is(err, ErrNotConfigured) || *ran != 0 {
		t.Fatalf("err %v ran %d", err, *ran)
	}
}
