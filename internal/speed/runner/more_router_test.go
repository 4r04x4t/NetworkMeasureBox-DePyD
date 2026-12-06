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
		Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no dial") },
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
