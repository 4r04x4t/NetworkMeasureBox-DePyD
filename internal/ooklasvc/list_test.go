//go:build !router

package ooklasvc

import (
	"context"
	nmbclock "nmb/internal/clock"
	"sync/atomic"
	"testing"
	"time"

	"nmb/internal/speed/ookla"
	tclock "nmb/internal/testbed/clock"
)

const listOut = `{"type":"serverList","timestamp":"2026-12-04T08:46:25Z","servers":[` +
	`{"id":2265,"host":"speedtest.example.test","port":8080,"name":"SzemerNet","location":"Szeged","country":"Hungary"},` +
	`{"id":47964,"host":"s.example.test","port":8080,"name":"WiNext","location":"Szeged","country":"Hungary"}]}`

// AUTO follow-up: the list is one program run at most a minute, a good list is kept an hour,
// a list never runs beside a test, and a run's request may not carry list members.
func TestServerList(t *testing.T) {
	clk := tclock.New(nmbclock.New(nil, nil).Wall(), time.UTC) // the socket deadlines are wall times: start at the real one
	var runs atomic.Int32
	var out atomic.Value
	out.Store(ookla.Output{Exit: 1})
	b := newSvc(t, self(), nil, func(s *Server) {
		s.Clock = clk
		s.Servers = func(context.Context) ookla.Output { runs.Add(1); return out.Load().(ookla.Output) }
	})
	list := ServerList(b.dial)
	if _, code, err := list(context.Background()); err == nil || code != "" {
		t.Fatalf("a failed run gave %q %v", code, err)
	}
	if _, code, _ := list(context.Background()); code != "rate_limited" || runs.Load() != 1 {
		t.Fatalf("second ask within the minute: %q, runs %d", code, runs.Load())
	}
	clk.Advance(61 * time.Second)
	out.Store(ookla.Output{Exit: 0, Stdout: []byte(listOut)})
	got, code, err := list(context.Background())
	if err != nil || code != "" || len(got) != 2 || got[0].ID != 2265 || got[0].Sponsor != "SzemerNet" || got[0].Distance != nil {
		t.Fatalf("%+v %q %v", got, code, err)
	}
	clk.Advance(59 * time.Minute)
	if got, _, _ = list(context.Background()); len(got) != 2 || runs.Load() != 2 {
		t.Fatalf("cached list: runs %d", runs.Load())
	}
	clk.Advance(2 * time.Minute)
	b.s.busy.Lock() // a test runs
	if _, code, _ = list(context.Background()); code != "busy" {
		t.Fatalf("beside a test: %q", code)
	}
	b.s.busy.Unlock()
	listRefusesArgs(t, b)
}

// listRefusesArgs: the list op takes neither a server id nor an interface.
func listRefusesArgs(t *testing.T, b *svcBed) {
	t.Helper()
	if r := rawAsk(t, b, `{"op":"servers","server_id":5}`); r.Refused != "bad_request" {
		t.Fatalf("list with a server id: %+v", r)
	}
	if r := rawAsk(t, b, `{"op":"servers","iface":"eth0"}`); r.Refused != "bad_request" {
		t.Fatalf("list with an interface: %+v", r)
	}
}
