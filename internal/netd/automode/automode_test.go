package automode

import (
	"slices"
	"testing"
	"time"

	"nmb/internal/testbed/clock"
)

func newClock() *clock.FakeClock { return clock.New(time.Unix(1700000000, 0), time.UTC) }

type step struct {
	after   time.Duration // clock advance before the step
	current string
	obs     Obs
	mode    string
	reason  string
	uplink  string
}

type decideCase struct {
	name  string
	steps []step
}

func decideCases() []decideCase {
	cable := Obs{Carrier: true, WAN: "eth0"}
	lease := Obs{Carrier: true, Lease: true, WAN: "eth0", Wired: []string{"eth0", "eth1", "eth2"}}
	offer := Obs{Carrier: true, Offer: true, WAN: "eth0"}
	pado := Obs{Carrier: true, PADO: true, PPPoELogin: true, WAN: "eth0"}
	padoNoLogin := Obs{Carrier: true, PADO: true, WAN: "eth0"}
	usb := Obs{Carrier: true, USB: true, WAN: "eth0"}
	return []decideCase{
		{"lease is standalone", []step{{0, Standalone, lease, Standalone, ReasonLease, ""}}},
		{"offer in router mode is standalone at once", []step{{0, Router, offer, Standalone, ReasonOffer, ""}}},
		{"no router waits 90 s", []step{
			{0, Standalone, cable, Standalone, ReasonWaiting, ""},
			{89 * time.Second, Standalone, cable, Standalone, ReasonWaiting, ""},
			{time.Second, Standalone, cable, Router, ReasonNoRouter, ""}}},
		{"no cable after 90 s", []step{
			{0, Standalone, Obs{}, Standalone, ReasonWaiting, ""},
			{RouterMissing, Standalone, Obs{}, Router, ReasonNoCable, ""}}},
		{"rebooting router keeps standalone", []step{
			{0, Standalone, lease, Standalone, ReasonLease, ""},
			{10 * time.Second, Standalone, cable, Standalone, ReasonWaiting, ""},
			{80 * time.Second, Standalone, cable, Standalone, ReasonWaiting, ""},
			{5 * time.Second, Standalone, lease, Standalone, ReasonLease, ""},
			{80 * time.Second, Standalone, cable, Standalone, ReasonWaiting, ""}}},
		{"static internet stays standalone", []step{
			{0, Standalone, Obs{Carrier: true, Internet: true}, Standalone, ReasonInternet, ""},
			{time.Hour, Standalone, Obs{Carrier: true, Internet: true}, Standalone, ReasonInternet, ""}}},
		{"PADO with login is router at once", []step{{0, Standalone, pado, Router, ReasonPPPoE, UplinkPPPoE}}},
		{"PADO without login waits", []step{{0, Standalone, padoNoLogin, Standalone, ReasonWaiting, ""}}},
		{"router mode keeps PPPoE", []step{
			{0, Standalone, pado, Router, ReasonPPPoE, UplinkPPPoE},
			{time.Minute, Router, cable, Router, ReasonStay, UplinkPPPoE}}},
		{"USB tethering in router mode", []step{
			{0, Standalone, usb, Standalone, ReasonWaiting, ""},
			{RouterMissing, Standalone, usb, Router, ReasonNoRouter, UplinkUSB}}},
		{"router comes back", []step{
			{0, Router, cable, Router, ReasonStay, ""},
			{time.Minute, Router, offer, Standalone, ReasonOffer, ""},
			{time.Second, Standalone, cable, Standalone, ReasonWaiting, ""}}},
	}
}

func TestDecideTable(t *testing.T) {
	for _, c := range decideCases() {
		t.Run(c.name, func(t *testing.T) { runSteps(t, c.steps) })
	}
}

func runSteps(t *testing.T, steps []step) {
	t.Helper()
	clk, e := newClock(), &Engine{}
	for i, s := range steps {
		clk.Advance(s.after)
		d := e.Decide(clk.Mono(), s.current, s.obs)
		if d.Mode != s.mode || d.Reason != s.reason || d.Uplink != s.uplink {
			t.Fatalf("step %d: %+v, want %s %s %q", i, d, s.mode, s.reason, s.uplink)
		}
	}
}

func TestPassthroughAndWait(t *testing.T) {
	clk, e := newClock(), &Engine{}
	d := e.Decide(clk.Mono(), Standalone, Obs{Lease: true, WAN: "eth0", Wired: []string{"eth0", "eth1", "eth2"}})
	if !slices.Equal(d.Passthrough, []string{"eth1", "eth2"}) {
		t.Fatalf("%+v", d)
	}
	e.Decide(clk.Mono(), Standalone, Obs{Carrier: true})
	clk.Advance(30*time.Second + 500*time.Millisecond)
	if d := e.Decide(clk.Mono(), Standalone, Obs{Carrier: true}); d.WaitS != 60 {
		t.Fatalf("wait %+v", d)
	}
}

// The hard safety rule: a DHCP answer on the WAN port never gives router mode (the box would
// serve DHCP into another server's network), whatever came before.
func TestNeverRouterBesideAnotherServer(t *testing.T) {
	clk, e := newClock(), &Engine{}
	e.Decide(clk.Mono(), Standalone, Obs{})
	clk.Advance(time.Hour)
	for _, cur := range []string{Standalone, Router} {
		for _, o := range []Obs{{Offer: true}, {Offer: true, PADO: true, PPPoELogin: true, USB: true}, {Lease: true, PADO: true, PPPoELogin: true}} {
			if d := e.Decide(clk.Mono(), cur, o); d.Mode != Standalone {
				t.Fatalf("%s %+v: %+v", cur, o, d)
			}
		}
	}
}

func TestProbeDue(t *testing.T) {
	clk := newClock()
	last := clk.Mono()
	clk.Advance(ProbeEvery - time.Second)
	now := clk.Mono()
	for _, c := range []struct {
		never, plugged, carrier, lease, want bool
	}{
		{false, false, true, false, false},
		{true, false, true, false, true},
		{false, true, true, false, true},
		{true, true, false, false, false},
		{true, true, true, true, false},
	} {
		if got := ProbeDue(now, last, c.never, c.plugged, c.carrier, c.lease); got != c.want {
			t.Fatalf("%+v: %v", c, got)
		}
	}
	clk.Advance(time.Second)
	if !ProbeDue(clk.Mono(), last, false, false, true, false) {
		t.Fatal("not due after ProbeEvery")
	}
	o := Obs{Carrier: true, PPPoELogin: true}
	if PPPoEDue(clk.Mono(), last, false, false, true, o) {
		t.Fatal("answered server asked before PPPoEProbeEvery")
	}
	if !PPPoEDue(clk.Mono(), last, false, false, false, o) {
		t.Fatal("unanswered server not asked after ProbeEvery")
	}
	if PPPoEDue(clk.Mono(), last, true, true, false, Obs{Carrier: true}) {
		t.Fatal("asked without a login")
	}
}

// obsOf spreads one fuzz byte over the observation's flags (the top bit is the clock's).
func obsOf(b byte) Obs {
	return Obs{Carrier: b&1 != 0, Lease: b&2 != 0, Offer: b&4 != 0, Internet: b&8 != 0, PADO: b&16 != 0, PPPoELogin: b&32 != 0, USB: b&64 != 0}
}

// badDecision names what is wrong with a decision: router mode while a router is seen, a mode
// outside the two, no reason, or router mode without a missing router (PPPoE aside).
func badDecision(d Decision, cur string, router bool, missingFrom int) string {
	switch {
	case router && d.Mode != Standalone:
		return "router seen"
	case d.Mode != Standalone && d.Mode != Router:
		return "mode " + d.Mode
	case d.Reason == "":
		return "no reason"
	case d.Mode == Router && cur == Standalone && d.Reason != ReasonPPPoE && missingFrom < 0:
		return "router mode without a missing router"
	}
	return ""
}

func FuzzDecide(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{0xff, 0x80, 0x10, 0x01})
	f.Fuzz(func(t *testing.T, in []byte) {
		clk, e := newClock(), &Engine{}
		cur, missingFrom := Standalone, -1
		for i, b := range in {
			o := obsOf(b)
			if b&128 != 0 {
				clk.Advance(45 * time.Second)
			}
			d := e.Decide(clk.Mono(), cur, o)
			router := o.Lease || o.Offer
			if why := badDecision(d, cur, router, missingFrom); why != "" {
				t.Fatalf("step %d: %s, %+v", i, why, d)
			}
			if router || (o.Internet && cur == Standalone) {
				missingFrom = -1
			} else if missingFrom < 0 {
				missingFrom = i
			}
			cur = d.Mode
		}
	})
}
