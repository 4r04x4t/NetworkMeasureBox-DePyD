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

type codeFake struct {
	fakeEngine
	code string
}

func (e *codeFake) Code() string { return e.code }

// A person's job runs the brokered engines whose code is in speedtest.mixed_engines (default:
// cloudflare, not fastcom), down only, with the server's name and location on the row.
func TestRouterPersonRunsBrokeredEnginesOfMixedList(t *testing.T) {
	f := newFixture(t)
	f.r.Close()
	var plans []speed.Plan
	maker := func(code string) *EngineMaker {
		e := &codeFake{code: code}
		e.set(func(_ context.Context, req speed.Request) speed.Result {
			plans = append(plans, req.Plan)
			res := okResult()
			res.ServerName, res.ServerLocation = "Cloudflare", "BUD"
			return res
		})
		return &EngineMaker{Code: code, Version: "router-broker-1", Direction: speed.DirectionDown,
			Make:   func(speedconf.Settings) (speed.Engine, error) { return e, nil },
			Bounds: func(speedconf.Settings) (time.Duration, uint64) { return time.Minute, 1 << 20 }}
	}
	r, err := New(Options{Clock: f.clk, Engine: f.eng, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings,
		Links: f.links, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute,
		Dial:           func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") },
		GeneralOptions: GeneralOptions{More: []*EngineMaker{maker("cloudflare"), maker("fastcom")}}})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	f.person()
	var cf int
	for _, row := range f.rows() {
		switch row.Engine {
		case "fastcom":
			t.Errorf("fastcom ran though not in mixed_engines")
		case "cloudflare":
			cf++
			if str(row.ServerName) != "Cloudflare" || str(row.ServerLocation) != "BUD" || str(row.EngineVersion) != "router-broker-1" {
				t.Errorf("row %+v", row)
			}
		}
	}
	if cf != 1 || len(plans) != 1 || plans[0].Direction != speed.DirectionDown {
		t.Fatalf("cloudflare rows %d plans %+v", cf, plans)
	}
}

// Fault 6 (RTFIX3): mixed_engines = cloudflare runs Cloudflare alone, not iPerf3 and LibreSpeed
// before it, and the runner settles once before the further engine.
func TestRouterPersonRunsOnlyTheMixedEngines(t *testing.T) {
	f := newFixture(t)
	f.r.Close()
	f.edit(func(s *speedconf.Settings) { s.Speedtest.MixedEngines = []string{"cloudflare"} })
	ran := map[string]int{}
	maker := func(code string) *EngineMaker {
		e := &codeFake{code: code}
		e.set(func(context.Context, speed.Request) speed.Result { ran[code]++; return okResult() })
		return &EngineMaker{Code: code, Version: "v", Direction: speed.DirectionDown,
			Make:   func(speedconf.Settings) (speed.Engine, error) { return e, nil },
			Bounds: func(speedconf.Settings) (time.Duration, uint64) { return time.Minute, 1 << 20 }}
	}
	settles := 0
	r, err := New(Options{Clock: f.clk, Engine: f.eng, EngineVersion: "m09a.1", Store: f.store, Settings: f.settings,
		Links: f.links, Line: f.lineState, Synced: f.synced, FirstDelay: time.Minute,
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") },
		GeneralOptions: GeneralOptions{HTTP: maker("librespeed"), More: []*EngineMaker{maker("cloudflare"), maker("fastcom")},
			Settle: func(context.Context) { settles++ }}})
	if err != nil {
		t.Fatal(err)
	}
	f.r = r
	t.Cleanup(r.Close)
	f.person()
	rows := f.rows()
	if len(rows) != 1 || rows[0].Engine != "cloudflare" || ran["librespeed"] != 0 || ran["cloudflare"] != 1 || settles != 1 {
		t.Fatalf("rows %+v ran %v settles %d", rows, ran, settles)
	}
}

// A person's job with none of the router's engines in mixed_engines is refused as not configured.
func TestRouterPersonNothingMixedIsNotConfigured(t *testing.T) {
	f := newFixture(t)
	f.edit(func(s *speedconf.Settings) { s.Speedtest.MixedEngines = []string{"ookla"} })
	if _, _, err := f.r.SubmitFrom(budget.OriginWeb); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err %v", err)
	}
}
